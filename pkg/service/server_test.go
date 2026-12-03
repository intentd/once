package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/intentd/once/pkg/claim"
	"github.com/intentd/once/pkg/service"
)

// reviews is a TokenReview on a fake cluster that answers as the API server
// would: who says which caller a token is, and false for a token it refuses.
func reviews(who func(token string) (service.Caller, bool)) service.TokenReview {
	cs := fake.NewClientset()
	cs.PrependReactor("create", "tokenreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		token := a.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview).Spec.Token
		c, ok := who(token)
		if !ok {
			return true, &authenticationv1.TokenReview{}, nil
		}
		user := authenticationv1.UserInfo{Username: "system:serviceaccount:" + c.Namespace + ":app"}
		if c.Pod != "" {
			user.Extra = map[string]authenticationv1.ExtraValue{"authentication.kubernetes.io/pod-name": {c.Pod}}
		}
		return true, &authenticationv1.TokenReview{Status: authenticationv1.TokenReviewStatus{Authenticated: true, User: user}}, nil
	})
	return service.TokenReview{CS: cs}
}

// tokens is reviews that knows a few tokens by heart.
func tokens(known map[string]service.Caller) service.TokenReview {
	return reviews(func(token string) (service.Caller, bool) {
		c, ok := known[token]
		return c, ok
	})
}

// newServer is once on a fake cluster, and a client for each caller.
func newServer(t *testing.T) func(token string) *service.Client {
	t.Helper()
	s := &service.Server{
		Store:   claim.New(fake.NewClientset(), 30*time.Second),
		Auth:    tokens(map[string]service.Caller{"pod-a": {Namespace: "shop", Pod: "pod-a"}, "pod-b": {Namespace: "shop", Pod: "pod-b"}, "other": {Namespace: "blog", Pod: "x"}}),
		TTL:     30 * time.Second,
		MaxWait: time.Second,
		Poll:    10 * time.Millisecond,
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return func(token string) *service.Client {
		return &service.Client{URL: ts.URL, Token: func() (string, error) { return token, nil }}
	}
}

// One caller runs it, told how often to renew; the other is told it's
// running, then done.
func TestServer_Claim(t *testing.T) {
	ctx := context.Background()
	as := newServer(t)

	a, err := as("pod-a").Claim(ctx, "migrate", "v42", "", nil)
	require.NoError(t, err)
	assert.True(t, a.Run)
	assert.Equal(t, "pod-a", a.Holder, "the holder is the token's pod")
	assert.Equal(t, "10s", a.RenewEvery)

	b, err := as("pod-b").Claim(ctx, "migrate", "v42", "", nil)
	require.NoError(t, err)
	assert.False(t, b.Run)
	assert.Equal(t, claim.Running, b.State)

	require.NoError(t, as("pod-a").Renew(ctx, "migrate", "v42", a.Token))
	require.NoError(t, as("pod-a").Done(ctx, "migrate", "v42", a.Token))

	got, err := as("pod-b").Get(ctx, "migrate", "v42", 0)
	require.NoError(t, err)
	assert.Equal(t, claim.Done, got.State)
}

// A wait returns as soon as the work is done.
func TestServer_Wait(t *testing.T) {
	ctx := context.Background()
	as := newServer(t)
	a, err := as("pod-a").Claim(ctx, "migrate", "v42", "", nil)
	require.NoError(t, err)

	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = as("pod-a").Done(ctx, "migrate", "v42", a.Token)
	}()
	start := time.Now()
	got, err := as("pod-b").Get(ctx, "migrate", "v42", 5*time.Second)
	require.NoError(t, err)
	assert.Equal(t, claim.Done, got.State)
	assert.Less(t, time.Since(start), time.Second, "it returned when the work was done, not after the wait")
}

// Another's token can't finish the claim; another namespace doesn't see it.
func TestServer_Holders(t *testing.T) {
	ctx := context.Background()
	as := newServer(t)
	a, err := as("pod-a").Claim(ctx, "migrate", "v42", "", nil)
	require.NoError(t, err)

	assert.ErrorIs(t, as("pod-b").Done(ctx, "migrate", "v42", "not-the-token"), service.ErrNotHolder)

	other, err := as("other").Claim(ctx, "migrate", "v42", "", nil)
	require.NoError(t, err)
	assert.True(t, other.Run, "blog's migrate is its own claim")
	_ = a
}

// No token, or a bad one: 401.
func TestServer_Unauthenticated(t *testing.T) {
	as := newServer(t)
	_, err := as("nobody").Claim(context.Background(), "migrate", "v42", "", nil)
	assert.ErrorContains(t, err, "401")

	res, err := http.Get(as("pod-a").URL + "/healthz")
	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, res.StatusCode, "health needs no token")
}

// Without a version, once works it out from the caller's pod: two replicas
// of one release share it, so only one runs the work.
func TestServer_VersionFromPod(t *testing.T) {
	ctx := context.Background()
	replica := func(name string) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop"},
			Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "shop:v42"}}},
		}
	}
	cs := fake.NewClientset(replica("pod-a"), replica("pod-b"))
	s := &service.Server{
		Store:    claim.New(cs, 30*time.Second),
		Auth:     tokens(map[string]service.Caller{"pod-a": {Namespace: "shop", Pod: "pod-a"}, "pod-b": {Namespace: "shop", Pod: "pod-b"}, "nopod": {Namespace: "shop"}}),
		TTL:      30 * time.Second,
		MaxWait:  time.Second,
		Poll:     10 * time.Millisecond,
		Versions: &claim.PodVersions{CS: cs},
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	as := func(token string) *service.Client {
		return &service.Client{URL: ts.URL, Token: func() (string, error) { return token, nil }}
	}

	a, err := as("pod-a").Claim(ctx, "migrate", "", "", nil)
	require.NoError(t, err)
	assert.True(t, a.Run)
	assert.Regexp(t, `^img-`, a.Version, "the version once worked out")

	b, err := as("pod-b").Claim(ctx, "migrate", "", "", nil)
	require.NoError(t, err)
	assert.False(t, b.Run, "the same release: pod-a runs it")
	assert.Equal(t, a.Version, b.Version)

	require.NoError(t, as("pod-a").Done(ctx, "migrate", a.Version, a.Token))

	_, err = as("nopod").Claim(ctx, "migrate", "", "", nil)
	assert.ErrorContains(t, err, "version: required", "a token with no pod must give a version")
}

// With Namespaces set, a caller from any other namespace is refused, before
// once touches anything.
func TestServer_OnlyItsNamespaces(t *testing.T) {
	ctx := context.Background()
	s := &service.Server{
		Store:      claim.New(fake.NewClientset(), 30*time.Second),
		Auth:       tokens(map[string]service.Caller{"shop": {Namespace: "shop", Pod: "a"}, "blog": {Namespace: "blog", Pod: "b"}}),
		TTL:        30 * time.Second,
		MaxWait:    time.Second,
		Poll:       10 * time.Millisecond,
		Namespaces: []string{"shop"},
	}
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	as := func(token string) *service.Client {
		return &service.Client{URL: ts.URL, Token: func() (string, error) { return token, nil }}
	}

	r, err := as("shop").Claim(ctx, "migrate", "v1", "", nil)
	require.NoError(t, err)
	assert.True(t, r.Run)

	_, err = as("blog").Claim(ctx, "migrate", "v1", "", nil)
	assert.ErrorContains(t, err, "403")
	assert.ErrorContains(t, err, "doesn't serve namespace blog")
}
