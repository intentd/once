package claim

import (
	"context"

	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// event writes an event on lease, so kubectl describe lease shows what
// happened to the claim. Best effort: a Role without events: create, or any
// other error, only loses the event.
func (s *Store) event(ctx context.Context, lease *coordinationv1.Lease, kind, reason, message string) {
	if !s.events || lease == nil {
		return
	}
	now := metav1.NewTime(s.now())
	_, _ = s.cs.CoreV1().Events(lease.Namespace).Create(ctx, &corev1.Event{
		// Named as Kubernetes names events: the object, a dot, something unique.
		ObjectMeta: metav1.ObjectMeta{Name: lease.Name + "." + newToken()[:16], Namespace: lease.Namespace},
		InvolvedObject: corev1.ObjectReference{
			APIVersion: "coordination.k8s.io/v1", Kind: "Lease",
			Namespace: lease.Namespace, Name: lease.Name, UID: lease.UID, ResourceVersion: lease.ResourceVersion,
		},
		Type: kind, Reason: reason, Message: message,
		Source:         corev1.EventSource{Component: "once"},
		FirstTimestamp: now, LastTimestamp: now, Count: 1,
	}, metav1.CreateOptions{})
}
