package claim

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// PodVersions works out a version from a pod's images, for a caller that
// gives none: every replica of a release has the same images, and a new
// release has new ones.
type PodVersions struct {
	CS kubernetes.Interface
}

// Of is the version of the pod namespace/name: a hash of its containers'
// images as the pod spec writes them. Every replica of a release has the
// same spec from the moment it is created, so they agree; the pod's status
// isn't used, because it lags behind the containers it describes.
func (p PodVersions) Of(ctx context.Context, namespace, name string) (string, error) {
	pod, err := p.CS.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("reading pod %s/%s for its version: %w", namespace, name, err)
	}
	return versionOf(pod), nil
}

// versionOf is pod's version: img- and the first 12 hex digits of the hash
// of its containers' images, each container once, in name order.
func versionOf(pod *corev1.Pod) string {
	var images []string
	for _, c := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
		images = append(images, c.Name+"="+c.Image)
	}
	sort.Strings(images)
	sum := sha256.Sum256([]byte(strings.Join(images, "\n")))
	return "img-" + hex.EncodeToString(sum[:])[:12]
}
