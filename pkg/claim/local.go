package claim

import (
	"context"
	"errors"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"
)

// Local is a pod keeping its own claims, as Leases in its own namespace,
// with a small Role: Kubernetes is the whole backend, and nothing else runs.
// It answers the same calls as the service's client, so once.Run works with
// either.
type Local struct {
	Store     *Store
	Namespace string
	// Pod is this pod's name: the claim's holder, and where a missing
	// version is read from.
	Pod string
	// TTL is the store's; a runner renews at a third of it.
	TTL time.Duration
	// Poll is how often a wait reads the claim again.
	Poll time.Duration
	// Versions works out a version from Pod, when none is given.
	Versions PodVersions
	// Owner, as TYPE[.GROUP]/NAME (see ParseOwner), is an object in Namespace
	// that owns the Lease: deleting it deletes the Lease. "" sets no owner.
	Owner string
	// Metadata reads the owner (see Metadata); needed only with Owner.
	Metadata metadata.Interface
}

// NewLocal is Local for the pod name in namespace (once.Pod finds both).
func NewLocal(cs kubernetes.Interface, ttl time.Duration, namespace, pod string) *Local {
	return &Local{
		Store: New(cs, ttl), Namespace: namespace, Pod: pod,
		TTL: ttl, Poll: 2 * time.Second, Versions: PodVersions{CS: cs},
	}
}

// Claim asks to run the work name for version ("": this pod's version), as
// this pod. holder, when set, replaces the pod's name.
func (c *Local) Claim(ctx context.Context, name, version, holder string, backoffLimit *int) (Result, error) {
	if version == "" {
		v, err := c.Versions.Of(ctx, c.Namespace, c.Pod)
		if err != nil {
			return Result{}, err
		}
		version = v
	}
	if holder == "" {
		holder = c.Pod
	}
	claimant := Claimant{Key: c.key(name, version), Holder: holder, BackoffLimit: backoffLimit}
	if c.Owner != "" {
		// Before the claim, so a missing owner never leaves an unowned Lease.
		if c.Metadata == nil {
			return Result{}, errors.New("an owner needs Local.Metadata to read it")
		}
		ref, err := lookupOwner(ctx, c.Store.cs.Discovery(), c.Metadata, c.Namespace, c.Owner)
		if err != nil {
			return Result{}, err
		}
		claimant.Owner = ref
	}
	return c.Store.Claim(ctx, claimant)
}

// Get is where the work stands; with wait > 0 it reads again every Poll
// until the work is no longer running, or wait ends.
func (c *Local) Get(ctx context.Context, name, version string, wait time.Duration) (Result, error) {
	deadline := time.Now().Add(wait)
	for {
		res, err := c.Store.Get(ctx, c.key(name, version))
		if err != nil || res.State != Running || !time.Now().Before(deadline) {
			return res, err
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(c.Poll):
		}
	}
}

// Renew is the holder's check-in.
func (c *Local) Renew(ctx context.Context, name, version, token string) error {
	return c.Store.Renew(ctx, c.ticket(name, version, token))
}

// Done ends the claim: the work succeeded.
func (c *Local) Done(ctx context.Context, name, version, token string) error {
	return c.Store.Done(ctx, c.ticket(name, version, token))
}

// Fail ends the claim: the work failed, and the next pod retries.
func (c *Local) Fail(ctx context.Context, name, version, token string) error {
	return c.Store.Fail(ctx, c.ticket(name, version, token))
}

func (c *Local) key(name, version string) Key {
	return Key{Namespace: c.Namespace, Name: name, Version: version}
}

func (c *Local) ticket(name, version, token string) Ticket {
	return Ticket{Key: c.key(name, version), Token: token}
}
