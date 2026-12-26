package kubernetes

import (
	"context"
	"encoding/base64"
	"encoding/json"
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

// PodVerifier recognizes pods by their token.
type PodVerifier struct {
	Client *Client
	// Audience must be the one of the tokens: a token issued for another service
	// is refused.
	Audience string
}

// Pod is who presents a token.
type Pod struct {
	// Name is "namespace.pod".
	Name string
	// ServiceAccount is "namespace:name".
	ServiceAccount string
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

// ClaimedAccount is the service account that a token names, empty when it names none.
// Nothing proves it: this only avoids asking Kubernetes about the token of a stranger.
func ClaimedAccount(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return ""
	}
	account, found := strings.CutPrefix(claims.Subject, accountPrefix)
	if !found {
		return ""
	}
	return account
}

// Verify asks Kubernetes whose token it is, and returns the pod. Any doubt, and
// any failure of the API, is an error. The caller decides which accounts it accepts.
func (v *PodVerifier) Verify(ctx context.Context, token string) (Pod, error) {
	review := tokenReview{
		APIVersion: "authentication.k8s.io/v1", Kind: "TokenReview",
		Spec: tokenReviewSpec{Token: token, Audiences: []string{v.Audience}},
	}
	var answer tokenReview
	err := v.Client.call(ctx, http.MethodPost, "/apis/authentication.k8s.io/v1/tokenreviews", review, &answer)
	if err != nil {
		return Pod{}, fmt.Errorf("reviewing the token: %w", err)
	}
	status := answer.Status
	// An API server that ignores audiences leaves them out of its answer.
	if !status.Authenticated || !slices.Contains(status.Audiences, v.Audience) {
		return Pod{}, errors.New("the token is not valid")
	}
	account, ok := strings.CutPrefix(status.User.Username, accountPrefix)
	if !ok {
		return Pod{}, fmt.Errorf("%q is not a service account", status.User.Username)
	}
	pods := status.User.Extra[podNameKey]
	if len(pods) != 1 || pods[0] == "" {
		return Pod{}, errors.New("the token does not belong to a pod")
	}
	namespace, _, _ := strings.Cut(account, ":")
	return Pod{Name: namespace + "." + pods[0], ServiceAccount: account}, nil
}
