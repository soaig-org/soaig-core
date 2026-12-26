package kubernetes_test

import (
	"encoding/base64"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/testkube"
)

func client(t *testing.T, api *testkube.API) *kubernetes.Client {
	t.Helper()
	c, err := kubernetes.InCluster(api.Server, api.AccountDir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestVerify(t *testing.T) {
	const pod = `"extra":{"authentication.kubernetes.io/pod-name":["gateway-x"]}`
	const audiences = `"authenticated":true,"audiences":["soaig"]`
	api := testkube.New(t)
	verifier := &kubernetes.PodVerifier{Client: client(t, api), Audience: "soaig"}
	api.Review("valid", `{`+audiences+`,"user":{"username":"system:serviceaccount:soaig:gateway",`+pod+`}}`)
	want := kubernetes.Pod{Name: "soaig.gateway-x", ServiceAccount: "soaig:gateway"}
	if got, err := verifier.Verify(t.Context(), "valid"); err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}

	for name, status := range map[string]string{
		"refused by Kubernetes": `{"authenticated":false,"audiences":["soaig"],"user":{"username":"system:serviceaccount:soaig:gateway",` + pod + `}}`,
		"another audience":      `{"authenticated":true,"audiences":["api"],"user":{"username":"system:serviceaccount:soaig:gateway",` + pod + `}}`,
		"no audience":           `{"authenticated":true,"user":{"username":"system:serviceaccount:soaig:gateway",` + pod + `}}`,
		"a user":                `{` + audiences + `,"user":{"username":"soaig:gateway",` + pod + `}}`,
		"no pod":                `{` + audiences + `,"user":{"username":"system:serviceaccount:soaig:gateway"}}`,
		"an empty pod":          `{` + audiences + `,"user":{"username":"system:serviceaccount:soaig:gateway","extra":{"authentication.kubernetes.io/pod-name":[""]}}}`,
	} {
		api.Review("doubtful", status)
		if got, err := verifier.Verify(t.Context(), "doubtful"); err == nil {
			t.Errorf("%s: accepted as %+v", name, got)
		}
	}
}

func TestVerifyRefusesWhenTheAPIFails(t *testing.T) {
	api := testkube.New(t)
	verifier := &kubernetes.PodVerifier{Client: client(t, api), Audience: "soaig"}
	for want, answer := range map[string]http.HandlerFunc{
		"403: not allowed": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"message":"not allowed"}`, http.StatusForbidden)
		},
		"500: no explanation": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "oops", http.StatusInternalServerError) },
		"invalid character":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"unexpected EOF": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, "{")
		},
	} {
		api.Fail(answer)
		if _, err := verifier.Verify(t.Context(), "valid"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want %s", err, want)
		}
	}

	api.Fail(nil)
	verifier.Client = client(t, &testkube.API{Server: "127.0.0.1:1", AccountDir: api.AccountDir})
	if _, err := verifier.Verify(t.Context(), "valid"); err == nil {
		t.Error("an unreachable API accepts a token")
	}
	verifier.Client = client(t, &testkube.API{Server: "\x00", AccountDir: api.AccountDir})
	if _, err := verifier.Verify(t.Context(), "valid"); err == nil {
		t.Error("an invalid address accepts a token")
	}
	verifier.Client = client(t, api)
	if err := os.Remove(filepath.Join(api.AccountDir, "token")); err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.Verify(t.Context(), "valid"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestObjects(t *testing.T) {
	api := testkube.New(t)
	c, ctx := client(t, api), t.Context()
	if files, err := c.Secret(ctx, "s"); files != nil || err != nil {
		t.Errorf("got %v, %v", files, err)
	}
	if err := c.CreateSecret(ctx, "s", map[string][]byte{"key": []byte("one")}); err != nil {
		t.Fatal(err)
	}
	var status *kubernetes.StatusError
	if err := c.CreateSecret(ctx, "s", nil); !errors.As(err, &status) || status.Code != http.StatusConflict {
		t.Errorf("got %v", err)
	}
	if err := c.ApplySecret(ctx, "s", map[string][]byte{"key": []byte("two")}); err != nil {
		t.Fatal(err)
	}
	if files, err := c.Secret(ctx, "s"); err != nil || string(files["key"]) != "two" {
		t.Errorf("got %s, %v", files, err)
	}
	if err := c.ApplyConfigMap(ctx, "m", map[string]string{"key": "value"}); err != nil {
		t.Fatal(err)
	}
	if got := api.Data("configmaps/m"); !maps.Equal(got, map[string]any{"key": "value"}) {
		t.Errorf("got %v", got)
	}
}

func TestInCluster(t *testing.T) {
	environment := map[string]string{"KUBERNETES_SERVICE_HOST": "fd00::1", "KUBERNETES_SERVICE_PORT": "443"}
	if got := kubernetes.Server(func(name string) string { return environment[name] }); got != "[fd00::1]:443" {
		t.Errorf("got %s", got)
	}
	api := testkube.New(t)
	if err := os.Remove(filepath.Join(api.AccountDir, "namespace")); err != nil {
		t.Fatal(err)
	}
	if _, err := kubernetes.InCluster(api.Server, api.AccountDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v", err)
	}
	if err := os.WriteFile(filepath.Join(api.AccountDir, "ca.crt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := kubernetes.InCluster(api.Server, api.AccountDir); err == nil {
		t.Error("an empty authority is accepted")
	}
	if _, err := kubernetes.InCluster(api.Server, t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestClaimedAccount(t *testing.T) {
	token := func(claims string) string {
		return "x." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".x"
	}
	for given, want := range map[string]string{
		token(`{"sub":"system:serviceaccount:soaig:ingress"}`): "soaig:ingress",
		token(`{"sub":"system:admin"}`):                        "",
		token(`{`):                                             "",
		"x.é.x":                                                "",
		"soaig_secret":                                         "",
	} {
		if got := kubernetes.ClaimedAccount(given); got != want {
			t.Errorf("%s: got %q", given, got)
		}
	}
}
