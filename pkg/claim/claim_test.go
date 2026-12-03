package claim

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// newStore is a Store on a fake cluster, with a clock the test moves.
func newStore(t *testing.T) (*Store, *time.Time) {
	t.Helper()
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	s := New(fake.NewClientset(), 30*time.Second)
	s.now = func() time.Time { return now }
	return s, &now
}

var key = Key{Namespace: "shop", Name: "migrate", Version: "v42"}

// The first caller runs it; the others are told it's running, then done.
func TestClaim_OneRunner(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)

	first, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	assert.True(t, first.Run)
	assert.NotEmpty(t, first.Token)
	assert.Equal(t, Running, first.State)

	second, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-b"})
	require.NoError(t, err)
	assert.False(t, second.Run)
	assert.Empty(t, second.Token)
	assert.Equal(t, Running, second.State)
	assert.Equal(t, "pod-a", second.Holder)

	require.NoError(t, s.Done(ctx, Ticket{Key: key, Token: first.Token}))
	third, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-c"})
	require.NoError(t, err)
	assert.False(t, third.Run, "done: nobody runs it again")
	assert.Equal(t, Done, third.State)
}

// A new version runs it again.
func TestClaim_NewVersion(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	r, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	require.NoError(t, s.Done(ctx, Ticket{Key: key, Token: r.Token}))

	next := key
	next.Version = "v43"
	r, err = s.Claim(ctx, Claimant{Key: next, Holder: "pod-b"})
	require.NoError(t, err)
	assert.True(t, r.Run)

	got, err := s.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, Done, got.State, "v42 finished before: it reads as done, though the Lease is on v43")
}

// A holder that stops renewing is replaced once the TTL passes; one that
// renews keeps it.
func TestClaim_ExpiredHolder(t *testing.T) {
	ctx := context.Background()
	s, now := newStore(t)
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)

	*now = now.Add(20 * time.Second)
	require.NoError(t, s.Renew(ctx, Ticket{Key: key, Token: a.Token}))
	*now = now.Add(20 * time.Second)
	b, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-b"})
	require.NoError(t, err)
	assert.False(t, b.Run, "renewed 20s ago: still pod-a's")

	*now = now.Add(31 * time.Second)
	b, err = s.Claim(ctx, Claimant{Key: key, Holder: "pod-b"})
	require.NoError(t, err)
	assert.True(t, b.Run, "pod-a stopped renewing: pod-b takes over")

	assert.ErrorIs(t, s.Renew(ctx, Ticket{Key: key, Token: a.Token}), ErrNotHolder, "pod-a's token no longer counts")
}

// A failed run is retried by the next caller.
func TestClaim_Failed(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	require.NoError(t, s.Fail(ctx, Ticket{Key: key, Token: a.Token}))

	b, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-b"})
	require.NoError(t, err)
	assert.True(t, b.Run)
}

// Only the holder's token renews or finishes a claim.
func TestClaim_WrongToken(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	_, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	assert.ErrorIs(t, s.Renew(ctx, Ticket{Key: key, Token: "not-the-token"}), ErrNotHolder)
	assert.ErrorIs(t, s.Done(ctx, Ticket{Key: key, Token: "not-the-token"}), ErrNotHolder)
}

// The Lease is named for the work, as a Kubernetes name, and labelled.
func TestLease(t *testing.T) {
	assert.Equal(t, "once-shop-migrate", LeaseName("shop_migrate"))
	ctx := context.Background()
	s, _ := newStore(t)
	_, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	lease, err := s.cs.CoordinationV1().Leases("shop").Get(ctx, "once-migrate", metav1.GetOptions{})
	require.NoError(t, err)
	assert.Equal(t, "once", lease.Labels["app.kubernetes.io/managed-by"])
	assert.NotContains(t, lease.Annotations[annotationToken], "token", "only a hash is stored")
}

// limit is a BackoffLimit of n.
func limit(n int) *int { return &n }

// With a backoff limit of 1, the first try and one retry run; then every
// caller is told it gave up. A new version starts the count again.
func TestClaim_BackoffLimit(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	claim := func(holder string, k Key) Result {
		r, err := s.Claim(ctx, Claimant{Key: k, Holder: holder, BackoffLimit: limit(1)})
		require.NoError(t, err)
		return r
	}

	a := claim("pod-a", key)
	require.True(t, a.Run)
	assert.Equal(t, 1, a.Attempts)
	require.NoError(t, s.Fail(ctx, Ticket{Key: key, Token: a.Token}))

	b := claim("pod-b", key)
	require.True(t, b.Run, "one retry")
	assert.Equal(t, 2, b.Attempts)
	require.NoError(t, s.Fail(ctx, Ticket{Key: key, Token: b.Token}))

	c := claim("pod-c", key)
	assert.False(t, c.Run)
	assert.True(t, c.GaveUp, "the first try and one retry failed")
	assert.Equal(t, Failed, c.State)
	assert.Equal(t, 2, c.Attempts)

	next := key
	next.Version = "v43"
	d := claim("pod-d", next)
	assert.True(t, d.Run, "a new version starts again")
	assert.Equal(t, 1, d.Attempts)
}

// A holder that stops checking in uses up an attempt, as a failure does.
func TestClaim_BackoffLimitCountsCrashes(t *testing.T) {
	ctx := context.Background()
	s, now := newStore(t)
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a", BackoffLimit: limit(0)})
	require.NoError(t, err)
	require.True(t, a.Run)

	*now = now.Add(time.Minute) // pod-a crashed: no check-ins
	b, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-b", BackoffLimit: limit(0)})
	require.NoError(t, err)
	assert.False(t, b.Run)
	assert.True(t, b.GaveUp, "no retries: the crash was the one attempt")
}

// No backoff limit, the default: it is retried however many times it fails.
func TestClaim_NoBackoffLimit(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	for i := range 10 {
		r, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod"})
		require.NoError(t, err)
		require.True(t, r.Run, "attempt %d", i+1)
		assert.Equal(t, i+1, r.Attempts)
		require.NoError(t, s.Fail(ctx, Ticket{Key: key, Token: r.Token}))
	}
}

// A task that finished is done, whatever the limit: it never gives up.
func TestClaim_BackoffLimitLeavesDoneAlone(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a", BackoffLimit: limit(0)})
	require.NoError(t, err)
	require.NoError(t, s.Done(ctx, Ticket{Key: key, Token: a.Token}))
	b, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-b", BackoffLimit: limit(0)})
	require.NoError(t, err)
	assert.Equal(t, Done, b.State)
	assert.False(t, b.GaveUp)
}

// reasons is the reasons of the events on the claim's Lease, in no order (a
// fake cluster lists them by name; a real one orders them by time).
func reasons(t *testing.T, s *Store) []string {
	t.Helper()
	list, err := s.cs.CoreV1().Events(key.Namespace).List(context.Background(), metav1.ListOptions{})
	require.NoError(t, err)
	var out []string
	for _, e := range list.Items {
		require.Equal(t, "Lease", e.InvolvedObject.Kind)
		require.Equal(t, LeaseName(key.Name), e.InvolvedObject.Name)
		out = append(out, e.Reason)
	}
	return out
}

// Each moment a claim changes is an event on its Lease: claimed, failed,
// taken over after a crash, done.
func TestClaim_Events(t *testing.T) {
	ctx := context.Background()
	s, now := newStore(t)
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	require.NoError(t, s.Fail(ctx, Ticket{Key: key, Token: a.Token}))

	b, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-b"})
	require.NoError(t, err)
	require.True(t, b.Run)
	*now = now.Add(time.Minute) // pod-b crashed

	c, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-c"})
	require.NoError(t, err)
	require.NoError(t, s.Done(ctx, Ticket{Key: key, Token: c.Token}))

	assert.ElementsMatch(t, []string{"Claimed", "Failed", "Claimed", "TookOver", "Done"}, reasons(t, s))
}

// GaveUp is written once, however many callers find the retries used up.
func TestClaim_GaveUpOnce(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a", BackoffLimit: limit(0)})
	require.NoError(t, err)
	require.NoError(t, s.Fail(ctx, Ticket{Key: key, Token: a.Token}))
	for _, pod := range []string{"pod-b", "pod-c", "pod-d"} {
		r, err := s.Claim(ctx, Claimant{Key: key, Holder: pod, BackoffLimit: limit(0)})
		require.NoError(t, err)
		require.True(t, r.GaveUp)
	}
	assert.ElementsMatch(t, []string{"Claimed", "Failed", "GaveUp"}, reasons(t, s), "GaveUp once, not three times")
}

// WithoutEvents writes none, for a Role without events: create.
func TestClaim_WithoutEvents(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	s.WithoutEvents()
	a, err := s.Claim(ctx, Claimant{Key: key, Holder: "pod-a"})
	require.NoError(t, err)
	require.NoError(t, s.Done(ctx, Ticket{Key: key, Token: a.Token}))
	assert.Empty(t, reasons(t, s))
}

// Mid-rollout, a pod of the older release restarts after the newer one's
// task finished: its version finished before, so it skips the task, and the
// Lease stays on the newer version.
func TestClaim_OlderVersionFinishedBefore(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	v42, v43 := key, key
	v43.Version = "v43"
	for _, k := range []Key{v42, v43} {
		r, err := s.Claim(ctx, Claimant{Key: k, Holder: "pod-" + k.Version})
		require.NoError(t, err)
		require.True(t, r.Run)
		require.NoError(t, s.Done(ctx, Ticket{Key: k, Token: r.Token}))
	}

	old, err := s.Claim(ctx, Claimant{Key: v42, Holder: "old-pod"})
	require.NoError(t, err)
	assert.False(t, old.Run, "v42 finished before: an old pod doesn't run it again")
	assert.Equal(t, Done, old.State)

	got, err := s.Get(ctx, v42)
	require.NoError(t, err)
	assert.Equal(t, Done, got.State)

	now, err := s.Claim(ctx, Claimant{Key: v43, Holder: "new-pod"})
	require.NoError(t, err)
	assert.False(t, now.Run, "the Lease stayed on v43, done")
	assert.Equal(t, Done, now.State)
}

// A Lease remembers the last finished versions, not every one.
func TestClaim_DoneVersionsAreBounded(t *testing.T) {
	ctx := context.Background()
	s, _ := newStore(t)
	for i := range doneVersions + 2 {
		k := key
		k.Version = fmt.Sprintf("v%d", i)
		r, err := s.Claim(ctx, Claimant{Key: k, Holder: "pod"})
		require.NoError(t, err)
		require.NoError(t, s.Done(ctx, Ticket{Key: k, Token: r.Token}))
	}
	lease, err := s.cs.CoordinationV1().Leases(key.Namespace).Get(ctx, LeaseName(key.Name), metav1.GetOptions{})
	require.NoError(t, err)
	done := doneOf(lease)
	assert.Len(t, done, doneVersions)
	assert.Equal(t, fmt.Sprintf("v%d", doneVersions+1), done[len(done)-1], "newest last")
	assert.NotContains(t, done, "v0", "the oldest dropped")
}
