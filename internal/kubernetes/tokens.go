package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// Written by Kubernetes in the review of a token that belongs to a pod.
const (
	accountPrefix = "system:serviceaccount:"
	podNameKey    = "authentication.kubernetes.io/pod-name"
)

// PodVerifier recognizes the pods of some service accounts by their token.
type PodVerifier struct {
	Client *Client
	// Audience must be the one of the tokens: a token issued for another service
	// is refused.
	Audience string
	// ServiceAccounts are the accepted accounts, as "namespace:name".
	ServiceAccounts []string
}

type tokenReview struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Spec       tokenReviewSpec   `json:"spec"`
	Status     tokenReviewStatus `json:"status,omitzero"`
}

type tokenReviewSpec struct {
	Token     string   `json:"token"`
	Audiences []string `json:"audiences"`
}

type tokenReviewStatus struct {
	Authenticated bool     `json:"authenticated"`
	Audiences     []string `json:"audiences"`
	User          struct {
		Username string              `json:"username"`
		Extra    map[string][]string `json:"extra"`
	} `json:"user"`
}

// Verify asks Kubernetes whose token it is, and returns "namespace.pod". Any
// doubt, and any failure of the API, is an error.
func (v *PodVerifier) Verify(ctx context.Context, token string) (string, error) {
	review := tokenReview{
		APIVersion: "authentication.k8s.io/v1", Kind: "TokenReview",
		Spec: tokenReviewSpec{Token: token, Audiences: []string{v.Audience}},
	}
	var answer tokenReview
	err := v.Client.call(ctx, http.MethodPost, "/apis/authentication.k8s.io/v1/tokenreviews", review, &answer)
	if err != nil {
		return "", fmt.Errorf("reviewing the token: %w", err)
	}
	status := answer.Status
	// An API server that ignores audiences leaves them out of its answer.
	if !status.Authenticated || !slices.Contains(status.Audiences, v.Audience) {
		return "", errors.New("the token is not valid")
	}
	account, ok := strings.CutPrefix(status.User.Username, accountPrefix)
	if !ok || !slices.Contains(v.ServiceAccounts, account) {
		return "", fmt.Errorf("%q may not be a data plane", status.User.Username)
	}
	pods := status.User.Extra[podNameKey]
	if len(pods) != 1 || pods[0] == "" {
		return "", errors.New("the token does not belong to a pod")
	}
	namespace, _, _ := strings.Cut(account, ":")
	return namespace + "." + pods[0], nil
}
