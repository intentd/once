package claim

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// pod is a replica: an init container that runs once, and the app, both on
// image. running is whether its status already shows the init container
// started, with the digest it pulled.
func pod(name, image string, running bool) *corev1.Pod {
	p := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "shop"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "migrate", Image: image}},
			Containers:     []corev1.Container{{Name: "app", Image: image}},
		},
	}
	if running {
		p.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "migrate", ImageID: "docker-pullable://" + image + "@sha256:aaa"}}
	}
	return p
}

// Replicas of one release share a version, whatever their status says at
// the moment they ask; a new image makes a new one.
func TestVersionOf(t *testing.T) {
	a := versionOf(pod("api-1", "shop:v42", true))
	assert.Regexp(t, `^img-[0-9a-f]{12}$`, a)
	assert.Equal(t, a, versionOf(pod("api-2", "shop:v42", true)), "another replica of the same release")
	assert.Equal(t, a, versionOf(pod("api-3", "shop:v42", false)), "a replica whose status hasn't caught up yet")
	assert.NotEqual(t, a, versionOf(pod("api-4", "shop:v43", true)), "a new image")
}
