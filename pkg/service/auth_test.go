package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authenticationv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// review is a TokenReview on a fake cluster that answers with status.
func review(status authenticationv1.TokenReviewStatus) TokenReview {
	cs := fake.NewClientset()
	cs.PrependReactor("create", "tokenreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &authenticationv1.TokenReview{Status: status}, nil
	})
	return TokenReview{CS: cs}
}

// A service account's token names its namespace, and its pod when
// projected.
func TestTokenReview(t *testing.T) {
	r := review(authenticationv1.TokenReviewStatus{Authenticated: true, User: authenticationv1.UserInfo{
		Username: "system:serviceaccount:shop:api",
		Extra:    map[string]authenticationv1.ExtraValue{podNameKey: {"api-7d9"}},
	}})
	c, err := r.Authenticate(context.Background(), "a-token")
	require.NoError(t, err)
	assert.Equal(t, Caller{Namespace: "shop", Pod: "api-7d9"}, c)
}

// No token, one Kubernetes refuses, or a person's: not a caller.
func TestTokenReview_Refused(t *testing.T) {
	ctx := context.Background()
	_, err := review(authenticationv1.TokenReviewStatus{Authenticated: true}).Authenticate(ctx, "")
	assert.ErrorIs(t, err, ErrUnauthenticated, "no token")

	_, err = review(authenticationv1.TokenReviewStatus{Authenticated: false}).Authenticate(ctx, "t")
	assert.ErrorIs(t, err, ErrUnauthenticated, "refused")

	_, err = review(authenticationv1.TokenReviewStatus{Authenticated: true, User: authenticationv1.UserInfo{Username: "alice@example.com"}}).Authenticate(ctx, "t")
	assert.ErrorIs(t, err, ErrUnauthenticated, "not a service account")
}
