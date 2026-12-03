package claim

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
)

// replica is a pod of one release of shop.
func replica(name string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "shop:v42"}}},
	}
}

// local is the pod's own Claims, on a fake cluster shared by its replicas.
func local(cs kubernetes.Interface, pod string) *Local {
	return &Local{
		Store: New(cs, 30*time.Second), Namespace: "shop", Pod: pod,
		TTL: 30 * time.Second, Poll: 10 * time.Millisecond, Versions: PodVersions{CS: cs},
	}
}

// Two replicas keep their own claim: one runs it, the other is told it's
// running; both use the version their images make.
func TestLocal(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset(replica("pod-a"), replica("pod-b"))

	a, err := local(cs, "pod-a").Claim(ctx, "migrate", "", "", nil)
	require.NoError(t, err)
	assert.True(t, a.Run)
	assert.Equal(t, "pod-a", a.Holder)
	assert.Regexp(t, `^img-`, a.Version)
	assert.Equal(t, "10s", a.RenewEvery)

	b, err := local(cs, "pod-b").Claim(ctx, "migrate", "", "", nil)
	require.NoError(t, err)
	assert.False(t, b.Run)
	assert.Equal(t, a.Version, b.Version, "the same release, the same version")

	require.NoError(t, local(cs, "pod-a").Renew(ctx, "migrate", a.Version, a.Token))
	require.NoError(t, local(cs, "pod-a").Done(ctx, "migrate", a.Version, a.Token))
	got, err := local(cs, "pod-b").Get(ctx, "migrate", a.Version, 0)
	require.NoError(t, err)
	assert.Equal(t, Done, got.State)
}

// A wait returns as soon as the work is done.
func TestLocal_Wait(t *testing.T) {
	ctx := context.Background()
	cs := fake.NewClientset(replica("pod-a"), replica("pod-b"))
	a, err := local(cs, "pod-a").Claim(ctx, "migrate", "v1", "", nil)
	require.NoError(t, err)

	go func() {
		time.Sleep(50 * time.Millisecond)
		_ = local(cs, "pod-a").Done(ctx, "migrate", "v1", a.Token)
	}()
	start := time.Now()
	got, err := local(cs, "pod-b").Get(ctx, "migrate", "v1", 5*time.Second)
	require.NoError(t, err)
	assert.Equal(t, Done, got.State)
	assert.Less(t, time.Since(start), time.Second)
}
