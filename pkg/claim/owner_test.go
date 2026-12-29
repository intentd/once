package claim

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/metadata"
	metadatafake "k8s.io/client-go/metadata/fake"
	k8stesting "k8s.io/client-go/testing"
)

// types is what the fake cluster's discovery lists: built-ins, a custom
// resource in two groups, and a cluster-scoped one.
func discoverable() []*metav1.APIResourceList {
	r := func(name, kind string, namespaced bool, short ...string) metav1.APIResource {
		return metav1.APIResource{Name: name, SingularName: strings.ToLower(kind), Kind: kind, Namespaced: namespaced, ShortNames: short}
	}
	return []*metav1.APIResourceList{
		{GroupVersion: "v1", APIResources: []metav1.APIResource{
			r("configmaps", "ConfigMap", true, "cm"), r("secrets", "Secret", true), r("namespaces", "Namespace", false, "ns"),
			{Name: "configmaps/status", Kind: "ConfigMap"},
		}},
		{GroupVersion: "apps/v1", APIResources: []metav1.APIResource{r("deployments", "Deployment", true, "deploy")}},
		{GroupVersion: "argoproj.io/v1alpha1", APIResources: []metav1.APIResource{r("rollouts", "Rollout", true, "ro")}},
		{GroupVersion: "example.com/v1", APIResources: []metav1.APIResource{r("rollouts", "Rollout", true), r("configmaps", "ConfigMap", true)}},
	}
}

// object is the metadata of an object in shop.
func object(apiVersion, kind, name, uid string) *metav1.PartialObjectMetadata {
	return &metav1.PartialObjectMetadata{
		TypeMeta:   metav1.TypeMeta{APIVersion: apiVersion, Kind: kind},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop", UID: types.UID(uid)},
	}
}

func metadataOf(objects ...runtime.Object) *metadatafake.FakeMetadataClient {
	s := metadatafake.NewTestScheme()
	_ = metav1.AddMetaToScheme(s)
	return metadatafake.NewSimpleMetadataClient(s, objects...)
}

func configMap(name, uid string) runtime.Object { return object("v1", "ConfigMap", name, uid) }

// cluster is a fake cluster that knows the discoverable types.
func cluster() *fake.Clientset {
	cs := fake.NewClientset()
	cs.Resources = discoverable()
	return cs
}

// owned is local with an owner.
func owned(cs kubernetes.Interface, md metadata.Interface, pod, owner string) *Local {
	l := local(cs, pod)
	l.Owner, l.Metadata = owner, md
	return l
}

func ownersOf(t *testing.T, cs kubernetes.Interface) []metav1.OwnerReference {
	t.Helper()
	lease, err := cs.CoordinationV1().Leases("shop").Get(context.Background(), "once-migrate", metav1.GetOptions{})
	require.NoError(t, err)
	return lease.OwnerReferences
}

func ref(name, uid string) []metav1.OwnerReference {
	return []metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: name, UID: types.UID(uid)}}
}

// A new Lease has its owner, and keeps it when the claim ends.
func TestOwner_NewLease(t *testing.T) {
	ctx := context.Background()
	cs, md := cluster(), metadataOf(configMap("env", "1"))
	a, err := owned(cs, md, "pod-a", "configmap/env").Claim(ctx, "migrate", "v1", "", nil)
	require.NoError(t, err)
	assert.Equal(t, ref("env", "1"), ownersOf(t, cs))
	require.NoError(t, owned(cs, md, "pod-a", "configmap/env").Done(ctx, "migrate", "v1", a.Token))
	assert.Equal(t, ref("env", "1"), ownersOf(t, cs))
}

// A Lease made without an owner gets one, even when the task is skipped:
// done, running elsewhere, or given up.
func TestOwner_ExistingLease(t *testing.T) {
	zero := 0
	for name, end := range map[string]func(*Local, string) error{
		"done":    func(l *Local, token string) error { return l.Done(context.Background(), "migrate", "v1", token) },
		"running": func(*Local, string) error { return nil },
		"gave up": func(l *Local, token string) error { return l.Fail(context.Background(), "migrate", "v1", token) },
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			cs, md := cluster(), metadataOf(configMap("env", "1"))
			a, err := local(cs, "pod-a").Claim(ctx, "migrate", "v1", "", &zero)
			require.NoError(t, err)
			require.NoError(t, end(local(cs, "pod-a"), a.Token))
			assert.Empty(t, ownersOf(t, cs))

			b, err := owned(cs, md, "pod-b", "configmap/env").Claim(ctx, "migrate", "v1", "", &zero)
			require.NoError(t, err)
			assert.False(t, b.Run)
			assert.Equal(t, ref("env", "1"), ownersOf(t, cs))

			// Without an owner, the one it has stays.
			_, err = local(cs, "pod-c").Claim(ctx, "migrate", "v1", "", &zero)
			require.NoError(t, err)
			assert.Equal(t, ref("env", "1"), ownersOf(t, cs))
		})
	}
}

// A newer version's owner replaces the old one, and an older release's pod
// restarting mid-rollout doesn't put the old one back.
func TestOwner_NewVersion(t *testing.T) {
	ctx := context.Background()
	cs, md := cluster(), metadataOf(configMap("env-v1", "1"), configMap("env-v2", "2"))
	a, err := owned(cs, md, "pod-a", "configmap/env-v1").Claim(ctx, "migrate", "v1", "", nil)
	require.NoError(t, err)
	require.NoError(t, local(cs, "pod-a").Done(ctx, "migrate", "v1", a.Token))

	_, err = owned(cs, md, "pod-b", "configmap/env-v2").Claim(ctx, "migrate", "v2", "", nil)
	require.NoError(t, err)
	assert.Equal(t, ref("env-v2", "2"), ownersOf(t, cs))

	old, err := owned(cs, md, "pod-a", "configmap/env-v1").Claim(ctx, "migrate", "v1", "", nil)
	require.NoError(t, err)
	assert.Equal(t, Done, old.State)
	assert.Equal(t, ref("env-v2", "2"), ownersOf(t, cs))
}

// A missing owner is an error that names it, and no Lease is made.
func TestOwner_Missing(t *testing.T) {
	ctx := context.Background()
	cs := cluster()
	_, err := owned(cs, metadataOf(), "pod-a", "configmap/env").Claim(ctx, "migrate", "v1", "", nil)
	require.ErrorContains(t, err, "owner configmap/env not found in namespace shop")
	_, err = cs.CoordinationV1().Leases("shop").Get(ctx, "once-migrate", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))
}

// Any namespaced type can own a Lease, written as kubectl writes it.
func TestOwner_Types(t *testing.T) {
	md := metadataOf(
		configMap("x", "1"),
		object("apps/v1", "Deployment", "x", "2"),
		object("argoproj.io/v1alpha1", "Rollout", "x", "3"),
	)
	for owner, want := range map[string]string{
		"configmap/x":            "v1 ConfigMap",
		"cm/x":                   "v1 ConfigMap",
		"deploy/x":               "apps/v1 Deployment",
		"Deployment.apps/x":      "apps/v1 Deployment",
		"rollout.argoproj.io/x":  "argoproj.io/v1alpha1 Rollout",
		"rollouts.argoproj.io/x": "argoproj.io/v1alpha1 Rollout",
	} {
		ref, err := lookupOwner(context.Background(), cluster().Discovery(), md, "shop", owner)
		require.NoError(t, err, owner)
		assert.Equal(t, want, ref.APIVersion+" "+ref.Kind, owner)
	}
	for owner, want := range map[string]string{
		"rollout/x":            "for a custom resource, add its group",
		"widget.argoproj.io/x": "no type \"widget\" in group argoproj.io",
		"namespace/x":          "cluster-scoped",
		"secrets/x":            "never reads Secrets",
	} {
		_, err := lookupOwner(context.Background(), cluster().Discovery(), md, "shop", owner)
		assert.ErrorContains(t, err, want, owner)
	}
}

// The runner's Done survives a change to the Lease in between, as another
// pod setting the owner makes.
func TestOwner_DoneAfterConflict(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset()
	a, err := local(cs, "pod-a").Claim(ctx, "migrate", "v1", "", nil)
	require.NoError(t, err)

	conflicted := false
	cs.PrependReactor("update", "leases", func(k8stesting.Action) (bool, runtime.Object, error) {
		if conflicted {
			return false, nil, nil
		}
		conflicted = true
		return true, nil, apierrors.NewConflict(coordinationv1.Resource("leases"), "once-migrate", assert.AnError)
	})
	require.NoError(t, local(cs, "pod-a").Done(ctx, "migrate", "v1", a.Token))
	assert.True(t, conflicted)
}

func TestParseOwner(t *testing.T) {
	for _, good := range []string{"configmap/env", "Deployment.apps/shop", "rollout.argoproj.io/shop"} {
		assert.NoError(t, ParseOwner(good), good)
	}
	for _, bad := range []string{"", "env", "configmap/", "/env", "configmap./env", "secret/env", "configmap/a/b"} {
		assert.Error(t, ParseOwner(bad), bad)
	}
}
