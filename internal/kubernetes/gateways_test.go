package kubernetes_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/testkube"
)

func TestLabelSelector(t *testing.T) {
	labels := map[string]string{"team": "sales", "empty": ""}
	for selector, want := range map[string]bool{
		`{}`:                               true,
		`{"matchLabels":{"team":"sales"}}`: true,
		`{"matchLabels":{"team":"money"}}`: false,
		`{"matchLabels":{"other":""}}`:     false,
		`{"matchLabels":{"team":"sales"},"matchExpressions":[{"key":"team","operator":"NotIn","values":["sales"]}]}`: false,
		`{"matchExpressions":[{"key":"team","operator":"In","values":["money","sales"]}]}`:                           true,
		`{"matchExpressions":[{"key":"other","operator":"In","values":[""]}]}`:                                       false,
		`{"matchExpressions":[{"key":"other","operator":"NotIn","values":[""]}]}`:                                    true,
		`{"matchExpressions":[{"key":"empty","operator":"Exists"}]}`:                                                 true,
		`{"matchExpressions":[{"key":"empty","operator":"DoesNotExist"}]}`:                                           false,
		`{"matchExpressions":[{"key":"team","operator":"Unknown"}]}`:                                                 false,
	} {
		var s kubernetes.LabelSelector
		if err := json.Unmarshal([]byte(selector), &s); err != nil {
			t.Fatal(err)
		}
		if got := s.Matches(labels); got != want {
			t.Errorf("%s: got %v", selector, got)
		}
	}
}

func TestWriteStatuses(t *testing.T) {
	const group = "/apis/gateway.networking.k8s.io/v1/"
	api := testkube.New(t)
	c := client(t, api)
	object := kubernetes.Meta{Namespace: "shop", Name: "main", ResourceVersion: "7"}
	for path, test := range map[string]struct {
		write func() error
		want  string
	}{
		"gatewayclasses/main": {
			func() error { return c.WriteGatewayClassStatus(t.Context(), object, kubernetes.GatewayClassStatus{}) },
			`{"apiVersion":"gateway.networking.k8s.io/v1","kind":"GatewayClass","metadata":{"name":"main","resourceVersion":"7"},"status":{"conditions":null,"supportedFeatures":null}}`,
		},
		"namespaces/shop/gateways/main": {
			func() error { return c.WriteGatewayStatus(t.Context(), object, kubernetes.GatewayStatus{}) },
			`{"apiVersion":"gateway.networking.k8s.io/v1","kind":"Gateway","metadata":{"name":"main","resourceVersion":"7"},"status":{"addresses":null,"conditions":null,"listeners":null}}`,
		},
		"namespaces/shop/httproutes/main": {
			func() error { return c.WriteHTTPRouteStatus(t.Context(), object, kubernetes.HTTPRouteStatus{}) },
			`{"apiVersion":"gateway.networking.k8s.io/v1","kind":"HTTPRoute","metadata":{"name":"main","resourceVersion":"7"},"status":{"parents":null}}`,
		},
	} {
		api.Handle("PATCH", group+path+"/status", http.NotFound)
		if err := test.write(); !kubernetes.IsMissing(err) || kubernetes.IsConflict(err) {
			t.Errorf("%s: got %v", path, err)
		}
		var sent string
		api.Handle("PATCH", group+path+"/status", func(w http.ResponseWriter, r *http.Request) {
			content, _ := io.ReadAll(r.Body)
			sent = string(content)
			http.Error(w, "", http.StatusConflict)
		})
		if err := test.write(); !kubernetes.IsConflict(err) || sent != test.want {
			t.Errorf("%s: got %v, %s", path, err, sent)
		}
	}
	if kubernetes.IsMissing(errors.New("x")) {
		t.Error("any error is a missing object")
	}
}
