package claim

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// State is where a claim's work stands.
type State string

const (
	// Running: someone is doing the work now.
	Running State = "running"
	// Done: the work finished; nobody needs to run it for this version.
	Done State = "done"
	// Failed: the last try failed; the next caller runs it again.
	Failed State = "failed"
)

// Key names a piece of work: its namespace (the caller's), its name, and
// the version it runs for. A new version runs it again.
type Key struct {
	Namespace, Name, Version string
}

// Claimant is someone asking to run a piece of work: which work (Key), and
// who is asking (Holder, usually the caller's pod name). The holder's name
// is what the Lease records as its holderIdentity.
type Claimant struct {
	Key
	Holder string
	// BackoffLimit is how many retries a failed attempt gets, as a Job's
	// backoffLimit: 0 is none. Nil is no limit, as when it isn't set. A
	// failure and a crash (the holder stopped checking in) both count.
	BackoffLimit *int
	// Owner, when set, becomes the Lease's owner, so Kubernetes deletes the
	// Lease when that object is deleted. Nil leaves the Lease's owner as it
	// is.
	Owner *metav1.OwnerReference
}

// Ticket is what the winner of a claim holds while it runs the work: which
// work (Key), and the secret token Claim gave it, which proves the claim is
// its own. Renew, Done and Fail take it.
type Ticket struct {
	Key
	Token string
}

// Result is what a caller is told.
type Result struct {
	// Run is true for the one caller that should do the work now.
	Run bool `json:"run"`
	// Token is the runner's secret, for Renew, Done and Fail (see Ticket).
	// Only set when Run.
	Token string `json:"token,omitempty"`
	// State is where the work stands.
	State State `json:"state"`
	// Holder is who is running it (or ran it last).
	Holder string `json:"holder,omitempty"`
	// At is when the state last changed.
	At time.Time `json:"at"`
	// Version is the version the claim is for: the caller's, or the one
	// worked out from its pod.
	Version string `json:"version"`
	// RenewEvery is how often the runner checks in. Only set when Run.
	RenewEvery string `json:"renewEvery,omitempty"`
	// Attempts is how many times the claim was taken for this version,
	// this caller's included when Run.
	Attempts int `json:"attempts,omitempty"`
	// GaveUp is set when the work failed and has used up its retries
	// (Claimant.BackoffLimit): nobody runs it again for this version.
	GaveUp bool `json:"gaveUp,omitempty"`
}

// The annotations on a claim's Lease.
const (
	annotationVersion = "once.intentd.dev/version"
	annotationState   = "once.intentd.dev/state"
	annotationToken   = "once.intentd.dev/token-sha256"
	// annotationAttempts is how many times the claim was taken for its
	// version: each try, failed, crashed or running.
	annotationAttempts = "once.intentd.dev/attempts"
	// annotationGaveUp marks a claim whose retries are used up, so only the
	// first caller to find it writes the GaveUp event.
	annotationGaveUp = "once.intentd.dev/gave-up"
	// annotationDone is the versions whose task finished, newest last (a
	// JSON list, the last doneVersions of them): a pod of an older release
	// that restarts mid-rollout finds its version done, and skips it.
	annotationDone = "once.intentd.dev/done"
)

// Labels are on every Lease once makes, so they can be found.
var Labels = map[string]string{"app.kubernetes.io/managed-by": "once"}

// ErrNotHolder is returned when a token doesn't match the claim: the caller
// isn't (or is no longer) the one running it.
var ErrNotHolder = errors.New("not the holder of this claim")

// Store keeps claims as Leases.
type Store struct {
	cs kubernetes.Interface
	// events is whether the Store writes events on the Lease: who claimed,
	// took over, finished, failed or gave up. On unless WithoutEvents.
	events bool
	// TTL is how long a running claim lasts without a renewal: a holder
	// that dies is replaced after it.
	ttl time.Duration
	now func() time.Time
}

// New is a Store on cs, whose running claims expire after ttl without a
// renewal.
func New(cs kubernetes.Interface, ttl time.Duration) *Store {
	return &Store{cs: cs, ttl: ttl, now: time.Now, events: true}
}

// WithoutEvents is s writing no events, for a Role without events: create.
func (s *Store) WithoutEvents() *Store {
	s.events = false
	return s
}

// Claim asks to run the work for key, as holder. The first caller (or the
// first after a new version, a failure, or an expired holder) gets Run and
// a token; the others are told it is running or done.
func (s *Store) Claim(ctx context.Context, c Claimant) (Result, error) {
	// A conflict means another caller changed the Lease at the same time:
	// read it again and decide on what is there now.
	for range 5 {
		r, err := s.claim(ctx, c)
		if apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) {
			continue
		}
		r.Version = c.Version
		if r.Run {
			r.RenewEvery = (s.ttl / 3).String()
		}
		return r, err
	}
	return Result{}, fmt.Errorf("claim %s: too many concurrent changes, try again", LeaseName(c.Name))
}

func (s *Store) claim(ctx context.Context, c Claimant) (Result, error) {
	leases := s.cs.CoordinationV1().Leases(c.Namespace)
	lease, err := leases.Get(ctx, LeaseName(c.Name), metav1.GetOptions{})
	ls := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{
		Name: LeaseName(c.Name), Namespace: c.Namespace, Labels: Labels,
	}}

	if apierrors.IsNotFound(err) {
		token, lease := s.take(ls, c)
		created, err := leases.Create(ctx, lease, metav1.CreateOptions{})
		if err != nil {
			return Result{}, err
		}
		s.event(ctx, created, corev1.EventTypeNormal, "Claimed", fmt.Sprintf("%s runs %s %s (attempt 1)", c.Holder, c.Name, c.Version))
		return s.result(lease, token), nil
	}
	if err != nil {
		return Result{}, err
	}
	if lease.Annotations[annotationVersion] != c.Key.Version && doneBefore(lease, c.Key.Version) {
		// An older release's pod: its version finished; the Lease stays on
		// the newer one.
		return Result{State: Done}, nil
	}
	if !s.mustRun(lease, c.Key) {
		// Done or running: nothing to take, but a Lease made without this
		// owner gets it now.
		if lease, err = s.adopt(ctx, lease, c.Owner); err != nil {
			return Result{}, err
		}
		return s.result(lease, ""), nil
	}
	if s.usedUp(lease, c) {
		if lease.Annotations[annotationGaveUp] != "true" {
			// The first to find the retries used up says so, once.
			l := lease.DeepCopy()
			l.Annotations[annotationGaveUp] = "true"
			l.Annotations[annotationState] = string(Failed)
			if c.Owner != nil {
				l.OwnerReferences = []metav1.OwnerReference{*c.Owner}
			}
			updated, err := leases.Update(ctx, l, metav1.UpdateOptions{})
			if err != nil {
				return Result{}, err
			}
			s.event(ctx, updated, corev1.EventTypeWarning, "GaveUp", fmt.Sprintf(
				"%s %s failed %d time(s), the backoff limit's worth: no more retries until a new version, or this Lease is deleted",
				c.Name, c.Version, attemptsOf(updated)))
			lease = updated
		} else if lease, err = s.adopt(ctx, lease, c.Owner); err != nil {
			return Result{}, err
		}
		r := s.result(lease, "")
		r.State, r.GaveUp = Failed, true
		return r, nil
	}
	tookOver := lease.Annotations[annotationVersion] == c.Key.Version && State(lease.Annotations[annotationState]) == Running
	previous := ""
	if h := lease.Spec.HolderIdentity; h != nil {
		previous = *h
	}
	token, lease := s.take(lease, c)
	updated, err := leases.Update(ctx, lease, metav1.UpdateOptions{})
	if err != nil {
		return Result{}, err
	}
	if tookOver {
		s.event(ctx, updated, corev1.EventTypeWarning, "TookOver", fmt.Sprintf(
			"%s takes over %s %s from %s, which stopped checking in (attempt %d)", c.Holder, c.Name, c.Version, previous, attemptsOf(updated)))
	} else {
		s.event(ctx, updated, corev1.EventTypeNormal, "Claimed", fmt.Sprintf(
			"%s runs %s %s (attempt %d)", c.Holder, c.Name, c.Version, attemptsOf(updated)))
	}
	return s.result(lease, token), nil
}

// mustRun reports whether the caller should take the claim: it is for
// another version, it failed, or its holder stopped renewing.
func (s *Store) mustRun(lease *coordinationv1.Lease, key Key) bool {
	if lease.Annotations[annotationVersion] != key.Version {
		return true
	}
	switch State(lease.Annotations[annotationState]) {
	case Done:
		return false
	case Running:
		return s.expired(lease)
	default:
		return true
	}
}

// usedUp reports whether a claim that must be taken again (it failed, or its
// holder stopped checking in) has had all the retries c allows for its
// version: the first try and BackoffLimit more.
func (s *Store) usedUp(lease *coordinationv1.Lease, c Claimant) bool {
	if c.BackoffLimit == nil || lease.Annotations[annotationVersion] != c.Key.Version {
		return false
	}
	return attemptsOf(lease) > *c.BackoffLimit
}

// attemptsOf is how many times lease's claim was taken for its version.
func attemptsOf(lease *coordinationv1.Lease) int {
	n, _ := strconv.Atoi(lease.Annotations[annotationAttempts])
	return n
}

// expired reports whether a running claim's holder stopped renewing.
func (s *Store) expired(lease *coordinationv1.Lease) bool {
	if lease.Spec.RenewTime == nil {
		return true
	}
	return s.now().After(lease.Spec.RenewTime.Add(s.ttl))
}

// take makes lease the caller's: running, for key's version, held by holder
// with a fresh token, whose hash only is stored.
func (s *Store) take(lease *coordinationv1.Lease, c Claimant) (string, *coordinationv1.Lease) {
	token := newToken()
	now := metav1.NewMicroTime(s.now())
	seconds := int32(s.ttl / time.Second)
	l := lease.DeepCopy()
	if l.Annotations == nil {
		l.Annotations = map[string]string{}
	}
	attempts := 1
	if l.Annotations[annotationVersion] == c.Key.Version {
		attempts = attemptsOf(l) + 1
	}
	l.Annotations[annotationAttempts] = strconv.Itoa(attempts)
	delete(l.Annotations, annotationGaveUp)
	l.Annotations[annotationVersion] = c.Key.Version
	l.Annotations[annotationState] = string(Running)
	l.Annotations[annotationToken] = hash(token)
	l.Spec.HolderIdentity = &c.Holder
	l.Spec.LeaseDurationSeconds = &seconds
	l.Spec.AcquireTime = &now
	l.Spec.RenewTime = &now
	if c.Owner != nil {
		l.OwnerReferences = []metav1.OwnerReference{*c.Owner}
	}
	return token, l
}

// Renew keeps a running claim alive: its holder calls it more often than
// the TTL while the work runs.
func (s *Store) Renew(ctx context.Context, t Ticket) error {
	_, err := s.update(ctx, t, func(l *coordinationv1.Lease) {
		now := metav1.NewMicroTime(s.now())
		l.Spec.RenewTime = &now
	})
	return err
}

// Done ends a running claim: the work succeeded, and nobody runs it again
// for this version.
func (s *Store) Done(ctx context.Context, t Ticket) error {
	return s.finish(ctx, t, Done)
}

// Fail ends a running claim: the work failed, and the next caller runs it
// again.
func (s *Store) Fail(ctx context.Context, t Ticket) error {
	return s.finish(ctx, t, Failed)
}

// finish ends a running claim in state.
func (s *Store) finish(ctx context.Context, t Ticket, state State) error {
	updated, err := s.update(ctx, t, func(l *coordinationv1.Lease) {
		now := metav1.NewMicroTime(s.now())
		l.Annotations[annotationState] = string(state)
		l.Spec.RenewTime = &now
		if state == Done {
			l.Annotations[annotationDone] = withDone(l, t.Version)
		}
	})
	if err != nil {
		return err
	}
	holder := ""
	if h := updated.Spec.HolderIdentity; h != nil {
		holder = *h
	}
	if state == Done {
		s.event(ctx, updated, corev1.EventTypeNormal, "Done", fmt.Sprintf("%s %s done on %s", t.Name, t.Version, holder))
	} else {
		s.event(ctx, updated, corev1.EventTypeWarning, "Failed", fmt.Sprintf(
			"%s %s failed on %s (attempt %d)", t.Name, t.Version, holder, attemptsOf(updated)))
	}
	return nil
}

// update changes the claim t is for, if t's token is its holder's and it
// is still running for t's version. A conflict means the Lease changed in
// between (another pod setting its owner): it is read again.
func (s *Store) update(ctx context.Context, t Ticket, change func(*coordinationv1.Lease)) (updated *coordinationv1.Lease, err error) {
	for range 5 {
		updated, err = s.tryUpdate(ctx, t, change)
		if !apierrors.IsConflict(err) {
			break
		}
	}
	return updated, err
}

// tryUpdate is one read and write of update.
func (s *Store) tryUpdate(ctx context.Context, t Ticket, change func(*coordinationv1.Lease)) (*coordinationv1.Lease, error) {
	leases := s.cs.CoordinationV1().Leases(t.Namespace)
	lease, err := leases.Get(ctx, LeaseName(t.Name), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if lease.Annotations[annotationVersion] != t.Version ||
		State(lease.Annotations[annotationState]) != Running ||
		lease.Annotations[annotationToken] != hash(t.Token) {
		return nil, ErrNotHolder
	}
	l := lease.DeepCopy()
	change(l)
	return leases.Update(ctx, l, metav1.UpdateOptions{})
}

// Get is where the work for key stands, without claiming it. A claim for
// another version, or none at all, reads as not started: State is empty.
func (s *Store) Get(ctx context.Context, key Key) (Result, error) {
	lease, err := s.cs.CoordinationV1().Leases(key.Namespace).Get(ctx, LeaseName(key.Name), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return Result{}, nil
	}
	if err != nil {
		return Result{}, err
	}
	if lease.Annotations[annotationVersion] != key.Version {
		if doneBefore(lease, key.Version) {
			return Result{State: Done, Version: key.Version}, nil
		}
		return Result{}, nil
	}
	return s.result(lease, ""), nil
}

// doneVersions is how many finished versions a Lease remembers: enough for
// the two releases a rollout has alive, with room to spare.
const doneVersions = 10

// doneOf is the versions whose task finished on lease, newest last.
func doneOf(lease *coordinationv1.Lease) []string {
	var done []string
	_ = json.Unmarshal([]byte(lease.Annotations[annotationDone]), &done)
	return done
}

// doneBefore reports whether version's task finished on lease.
func doneBefore(lease *coordinationv1.Lease, version string) bool {
	return slices.Contains(doneOf(lease), version)
}

// withDone is lease's finished versions with version added last, the
// oldest dropped past doneVersions.
func withDone(lease *coordinationv1.Lease, version string) string {
	done := slices.DeleteFunc(doneOf(lease), func(v string) bool { return v == version })
	done = append(done, version)
	if len(done) > doneVersions {
		done = done[len(done)-doneVersions:]
	}
	b, _ := json.Marshal(done)
	return string(b)
}

// result is what a caller is told about lease; token only for the runner.
func (s *Store) result(lease *coordinationv1.Lease, token string) Result {
	r := Result{Run: token != "", Token: token, State: State(lease.Annotations[annotationState])}
	if h := lease.Spec.HolderIdentity; h != nil {
		r.Holder = *h
	}
	if t := lease.Spec.RenewTime; t != nil {
		r.At = t.Time
	}
	r.Attempts = attemptsOf(lease)
	if r.State == Running && !r.Run && s.expired(lease) {
		// Its holder stopped renewing: the next Claim takes it over.
		r.State = Failed
	}
	return r
}

// LeaseName is the Lease that holds the claim for name: once-<name>, as a
// Kubernetes name.
func LeaseName(name string) string {
	n := strings.Trim(nonName.ReplaceAllString(strings.ToLower("once-"+name), "-"), "-")
	if len(n) > 63 {
		n = strings.TrimRight(n[:63], "-")
	}
	return n
}

var nonName = regexp.MustCompile(`[^a-z0-9-]+`)

// newToken is a random secret for a claim's holder.
func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// hash is token's SHA-256, as stored on the Lease.
func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
