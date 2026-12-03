package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Caller is who sent a request: its namespace, and its pod when the token
// names one (a projected token does).
type Caller struct {
	Namespace string
	Pod       string
}

// ErrUnauthenticated is a request whose token Kubernetes doesn't accept, or
// that isn't a service account's.
var ErrUnauthenticated = errors.New("not a valid service account token")

// TokenReview asks Kubernetes, through a TokenReview, who a token belongs
// to. Audiences, when set, are what the token must be issued for.
type TokenReview struct {
	CS        kubernetes.Interface
	Audiences []string
}

// podNameKey is where Kubernetes puts a projected token's pod.
const podNameKey = "authentication.kubernetes.io/pod-name"

// Authenticate returns the caller of token, or ErrUnauthenticated.
func (t TokenReview) Authenticate(ctx context.Context, token string) (Caller, error) {
	if token == "" {
		return Caller{}, ErrUnauthenticated
	}
	review, err := t.CS.AuthenticationV1().TokenReviews().Create(ctx, &authenticationv1.TokenReview{
		Spec: authenticationv1.TokenReviewSpec{Token: token, Audiences: t.Audiences},
	}, metav1.CreateOptions{})
	if err != nil {
		return Caller{}, fmt.Errorf("token review: %w", err)
	}
	if !review.Status.Authenticated {
		return Caller{}, ErrUnauthenticated
	}
	// A service account's user is system:serviceaccount:<namespace>:<name>.
	parts := strings.Split(review.Status.User.Username, ":")
	if len(parts) != 4 || parts[0] != "system" || parts[1] != "serviceaccount" {
		return Caller{}, ErrUnauthenticated
	}
	c := Caller{Namespace: parts[2]}
	if pod := review.Status.User.Extra[podNameKey]; len(pod) > 0 {
		c.Pod = pod[0]
	}
	return c, nil
}
