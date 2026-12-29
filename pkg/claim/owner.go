package claim

import (
	"context"
	"fmt"
	"slices"
	"strings"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/metadata"
)

// ownerRef is an owner as written: TYPE[.GROUP]/NAME.
type ownerRef struct{ typ, group, name string }

func (o ownerRef) String() string {
	if o.group == "" {
		return o.typ + "/" + o.name
	}
	return o.typ + "." + o.group + "/" + o.name
}

// ParseOwner checks that owner is written as TYPE[.GROUP]/NAME, like
// configmap/shop-env or rollout.argoproj.io/shop. It doesn't ask the
// cluster whether the type exists.
func ParseOwner(owner string) error {
	_, err := parseOwner(owner)
	return err
}

func parseOwner(owner string) (ownerRef, error) {
	full, name, ok := strings.Cut(owner, "/")
	typ, group, dotted := strings.Cut(strings.ToLower(full), ".")
	if !ok || typ == "" || name == "" || strings.Contains(name, "/") || (dotted && group == "") {
		return ownerRef{}, fmt.Errorf("owner %q: want TYPE/NAME or TYPE.GROUP/NAME, like configmap/shop-env or rollout.argoproj.io/shop", owner)
	}
	if group == "" && (typ == "secret" || typ == "secrets") {
		return ownerRef{}, errSecretOwner
	}
	return ownerRef{typ: typ, group: group, name: name}, nil
}

// once never reads a Secret, not even its metadata.
var errSecretOwner = fmt.Errorf("owner: a Secret can't be an owner, as once never reads Secrets")

// ownerType is what a written type stands for in this cluster.
type ownerType struct {
	gvr  schema.GroupVersionResource
	kind string
}

// findType asks the API server's discovery what o's type is. Without a
// group, only Kubernetes' own types count, so installing a custom resource
// can't change what a short name means; the core group wins.
func findType(dc discovery.DiscoveryInterface, o ownerRef) (ownerType, error) {
	// With err, lists may still hold the groups that did answer.
	groups, lists, err := dc.ServerGroupsAndResources()
	preferred := map[string]string{}
	for _, g := range groups {
		preferred[g.Name] = g.PreferredVersion.Version
	}

	found := map[string]ownerType{} // by group
	namespaced := map[string]bool{}
	for _, list := range lists {
		gv, gvErr := schema.ParseGroupVersion(list.GroupVersion)
		if gvErr != nil {
			continue
		}
		if o.group == "" && !scheme.Scheme.IsGroupRegistered(gv.Group) || o.group != "" && o.group != gv.Group {
			continue
		}
		for _, r := range list.APIResources {
			if strings.Contains(r.Name, "/") { // a subresource
				continue
			}
			if o.typ != r.Name && o.typ != r.SingularName && o.typ != strings.ToLower(r.Kind) && !slices.Contains(r.ShortNames, o.typ) {
				continue
			}
			// The group's preferred version, or else the first that has it.
			if _, seen := found[gv.Group]; !seen || gv.Version == preferred[gv.Group] {
				found[gv.Group] = ownerType{gv.WithResource(r.Name), r.Kind}
				namespaced[gv.Group] = r.Namespaced
			}
		}
	}

	if _, core := found[""]; core {
		found = map[string]ownerType{"": found[""]}
	}
	switch len(found) {
	case 0:
		if err != nil {
			return ownerType{}, fmt.Errorf("owner %s: asking the cluster for its types: %w", o, err)
		}
		if o.group == "" {
			return ownerType{}, fmt.Errorf("owner %s: Kubernetes has no type %q; for a custom resource, add its group: TYPE.GROUP/NAME", o, o.typ)
		}
		return ownerType{}, fmt.Errorf("owner %s: the cluster has no type %q in group %s", o, o.typ, o.group)
	case 1:
	default:
		choices := make([]string, 0, len(found))
		for group := range found {
			choices = append(choices, o.typ+"."+group+"/"+o.name)
		}
		slices.Sort(choices)
		return ownerType{}, fmt.Errorf("owner %s is ambiguous: write one of %s", o, strings.Join(choices, ", "))
	}

	var group string
	var t ownerType
	for group, t = range found {
	}
	if group == "" && t.gvr.Resource == "secrets" {
		return ownerType{}, errSecretOwner
	}
	if !namespaced[group] {
		return ownerType{}, fmt.Errorf("owner %s: %s is cluster-scoped, and a Lease's owner must be in its namespace", o, t.kind)
	}
	return t, nil
}

// lookupOwner reads the metadata of owner (TYPE[.GROUP]/NAME) in namespace,
// and returns the reference a Lease holds to it. An owner that can't be read
// is an error.
func lookupOwner(ctx context.Context, dc discovery.DiscoveryInterface, md metadata.Interface, namespace, owner string) (*metav1.OwnerReference, error) {
	o, err := parseOwner(owner)
	if err != nil {
		return nil, err
	}
	t, err := findType(dc, o)
	if err != nil {
		return nil, err
	}
	obj, err := md.Resource(t.gvr).Namespace(namespace).Get(ctx, o.name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("owner %s not found in namespace %s: create it first, or leave out --owner", o, namespace)
	}
	if err != nil {
		return nil, fmt.Errorf("reading owner %s in namespace %s (the Role needs get on %s): %w", o, namespace, t.gvr.GroupResource(), err)
	}
	// No controller or blockOwnerDeletion: the reference is only for
	// garbage collection, and must not hold up deleting the owner.
	return &metav1.OwnerReference{APIVersion: t.gvr.GroupVersion().String(), Kind: t.kind, Name: obj.Name, UID: obj.UID}, nil
}

// ownedBy reports whether owner is lease's one owner.
func ownedBy(lease *coordinationv1.Lease, owner *metav1.OwnerReference) bool {
	refs := lease.OwnerReferences
	return len(refs) == 1 && refs[0].UID == owner.UID
}

// adopt gives an existing Lease its owner, for a claim that is not being
// taken: its task is done, or someone else is running it. A nil owner leaves
// the Lease as it is.
func (s *Store) adopt(ctx context.Context, lease *coordinationv1.Lease, owner *metav1.OwnerReference) (*coordinationv1.Lease, error) {
	if owner == nil || ownedBy(lease, owner) {
		return lease, nil
	}
	l := lease.DeepCopy()
	l.OwnerReferences = []metav1.OwnerReference{*owner}
	updated, err := s.cs.CoordinationV1().Leases(l.Namespace).Update(ctx, l, metav1.UpdateOptions{})
	if err != nil {
		return nil, fmt.Errorf("setting the owner of Lease %s: %w", l.Name, err)
	}
	return updated, nil
}
