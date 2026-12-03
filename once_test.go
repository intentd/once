package once_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/intentd/once"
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

// anyPod is reviews that takes every token as the pod of that name, in
// namespace shop.
func anyPod() service.TokenReview {
	return reviews(func(token string) (service.Caller, bool) {
		return service.Caller{Namespace: "shop", Pod: token}, true
	})
}

func newClient(t *testing.T) func(pod string) *service.Client {
	t.Helper()
	s := &service.Server{Store: claim.New(fake.NewClientset(), 30*time.Second), Auth: anyPod(), TTL: 3 * time.Second, MaxWait: 2 * time.Second, Poll: 10 * time.Millisecond}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return func(pod string) *service.Client {
		return &service.Client{URL: ts.URL, Token: func() (string, error) { return pod, nil }}
	}
}

// Three replicas start together: the command runs once, and every one of
// them ends with 0.
func TestRun_OnceAcrossReplicas(t *testing.T) {
	as := newClient(t)
	marks := filepath.Join(t.TempDir(), "ran")
	var wg sync.WaitGroup
	codes := make([]int, 3)
	for i, pod := range []string{"pod-a", "pod-b", "pod-c"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, err := once.Run(context.Background(), once.Options{
				Client: as(pod), Name: "migrate", Version: "v42",
				Command: []string{"sh", "-c", "echo " + pod + " >> " + marks + "; sleep 0.2"},
				Stdout:  &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Log: &bytes.Buffer{}, Wait: time.Second,
			})
			assert.NoError(t, err)
			codes[i] = code
		}()
	}
	wg.Wait()
	assert.Equal(t, []int{0, 0, 0}, codes)
	data, err := os.ReadFile(marks)
	require.NoError(t, err)
	assert.Len(t, strings.Fields(string(data)), 1, "the command ran once: %q", data)
}

// A failed run exits with the command's code, and the next replica runs it
// again.
func TestRun_FailedIsRetried(t *testing.T) {
	as := newClient(t)
	opts := func(pod, script string) once.Options {
		return once.Options{Client: as(pod), Name: "migrate", Version: "v42", Command: []string{"sh", "-c", script},
			Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Log: &bytes.Buffer{}, Wait: time.Second}
	}
	code, err := once.Run(context.Background(), opts("pod-a", "exit 3"))
	require.NoError(t, err)
	assert.Equal(t, 3, code, "the command's own exit code")

	code, err = once.Run(context.Background(), opts("pod-b", "true"))
	require.NoError(t, err)
	assert.Equal(t, 0, code, "pod-b ran it again, and it worked")

	code, err = once.Run(context.Background(), opts("pod-c", "echo should-not-run; exit 9"))
	require.NoError(t, err)
	assert.Equal(t, 0, code, "done: pod-c doesn't run it")
}

// With --backoff-limit 0, a failed run isn't retried: the next replica
// gives up with an error that says how to start again, through the service
// as well, and without running the command.
func TestRun_BackoffLimit(t *testing.T) {
	as := newClient(t)
	none := 0
	opts := func(pod, script string) once.Options {
		return once.Options{Client: as(pod), Name: "migrate", Version: "v42", BackoffLimit: &none,
			Command: []string{"sh", "-c", script},
			Stdout:  &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Log: &bytes.Buffer{}, Wait: time.Second}
	}
	code, err := once.Run(context.Background(), opts("pod-a", "exit 3"))
	require.NoError(t, err)
	assert.Equal(t, 3, code)

	marker := filepath.Join(t.TempDir(), "ran")
	_, err = once.Run(context.Background(), opts("pod-b", "touch "+marker))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "migrate v42 failed once (backoff limit 0): giving up")
	assert.Contains(t, err.Error(), "delete the Lease once-migrate")
	assert.NoFileExists(t, marker, "pod-b gave up without running it")
}
