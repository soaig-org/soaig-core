package app_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/cli/app"
	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/pki"
)

type result struct {
	status         int
	stdout, stderr string
}

func run(t *testing.T, environment map[string]string, stdin string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	status := app.Run(t.Context(), args, app.Env{
		Stdin: strings.NewReader(stdin), Stdout: &stdout, Stderr: &stderr,
		Getenv: func(name string) string { return environment[name] },
	})
	return result{status, stdout.String(), stderr.String()}
}

func (r result) want(t *testing.T, status int, text string) {
	t.Helper()
	if r.status != status || !strings.Contains(r.stdout+r.stderr, text) {
		t.Errorf("got %d, want %d with %q\nstdout: %s\nstderr: %s", r.status, status, text, r.stdout, r.stderr)
	}
}

const example = "../../examples/orders.yaml"

func TestUsage(t *testing.T) {
	run(t, nil, "").want(t, 2, "Usage:")
	run(t, nil, "", "help").want(t, 0, "Usage:")
	run(t, nil, "", "nope").want(t, 2, `unknown command "nope"`)
	for _, args := range [][]string{
		{"version", "x"}, {"key", "x"}, {"validate"}, {"compile"}, {"apply"}, {"apply", "a", "b"}, {"certs"},
		{"join-token"}, {"join-token", "--days", "0", "x"}, {"remove-gateway"},
		{"tools", "x"}, {"certs", "--dir", "x"}, {"certs", "x"}, {"compile", "--nope"},
	} {
		if got := run(t, nil, "", args...); got.status != 2 || got.stderr == "" {
			t.Errorf("%v: %+v", args, got)
		}
	}
	run(t, nil, "", "version").want(t, 0, internal.Version)
	run(t, nil, "", "key").want(t, 0, "sha256: ")
}

func TestTools(t *testing.T) {
	const document = `{"openapi": "3.1.0", "paths": {"/orders/{id}": {"get": {}, "head": {}}, "/x y": {"get": {}}}}`
	got := run(t, nil, document, "tools", "orders", "-")
	got.want(t, 0, "skipped GET /x y: its path")

	const service = "format: soaig/v1\nservices: [{name: orders, host: orders.local}]\n"
	environment := map[string]string{"SOAIG_PLUGINS_DIR": "../../internal/testplugins"}
	run(t, environment, service+got.stdout, "validate", "-").want(t, 0, "valid: 1 services")

	run(t, nil, "swagger: 2", "tools", "orders", "-").want(t, 1, "-: this is a Swagger 2 document")
	run(t, nil, "", "tools", "a b", "-").want(t, 1, "is not the name of a service")
	run(t, nil, "", "tools", "orders", "none.yaml").want(t, 1, "no such file")
}

func TestValidateAndCompile(t *testing.T) {
	run(t, nil, "", "validate", example).want(t, 0, "valid: 1 services, 1 routes, 1 consumers")
	run(t, nil, "format: x", "validate", "-").want(t, 1, "- is not valid:")
	run(t, nil, "", "validate", "none.yaml").want(t, 1, "no such file")
	const dangling = "format: soaig/v1\nroutes: [{name: r, service: none, paths: [/]}]"
	run(t, nil, dangling, "compile", "-").want(t, 1, `service "none" does not exist`)

	output := filepath.Join(t.TempDir(), "snapshot.json")
	run(t, nil, "", "compile", "--output", output, example).want(t, 0, "")
	content, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	printed := run(t, nil, "", "compile", example)
	for _, text := range []string{string(content), printed.stdout} {
		var snapshot struct{ Routes []any }
		if err := json.Unmarshal([]byte(text), &snapshot); err != nil || len(snapshot.Routes) != 1 {
			t.Errorf("%v: %s", err, text)
		}
	}
	run(t, nil, "", "compile", "--output", "/none/x", example).want(t, 1, "no such file")
	run(t, nil, "", "compile", "--output", t.TempDir(), example).want(t, 1, "rename")
}

func TestAdditionalPlugins(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "mine"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"plugin.yaml": "name: mine\nscopes: [global]", "schema.json": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, "mine", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const file = "format: soaig/v1\nplugins: [{name: p, plugin: mine}]"
	run(t, nil, file, "validate", "-").want(t, 1, `unknown plugin "mine"`)
	environment := map[string]string{"SOAIG_PLUGINS_DIR": dir}
	run(t, environment, file, "validate", "-").want(t, 0, "valid")
	if err := os.Remove(filepath.Join(dir, "mine", "schema.json")); err != nil {
		t.Fatal(err)
	}
	run(t, environment, file, "validate", "-").want(t, 1, "schema.json")
}

func TestCerts(t *testing.T) {
	dir := t.TempDir()
	run(t, nil, "", "certs", "--dir", dir, "--host", "cp", "--host", "10.0.0.1", "--data-plane", "node", "--cluster", "payments").want(t, 0, "")
	for _, file := range []string{"control-plane/tls.crt", "node/tls.crt", "payments/tls.crt"} {
		if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
			t.Error(err)
		}
	}
	run(t, nil, "", "certs", "--dir", dir, "--data-plane", "../x").want(t, 1, "not a valid name")
	run(t, nil, "", "certs", "--dir", dir, "--cluster", "a b").want(t, 1, "not a valid name")
	run(t, nil, "", "certs", "--dir", example, "--cluster", "a").want(t, 1, "authority")
	run(t, nil, "", "certs", "--dir", dir, "--data-plane", "control-plane").want(t, 1, "another folder")
	run(t, nil, "", "certs", "--dir", dir, "--cluster", "authority").want(t, 1, "another folder")

	run(t, nil, "", "certs", "--dir", dir, "--revoke", "node", "--data-plane", "node").want(t, 0, "")
	if _, err := os.Stat(filepath.Join(dir, "control-plane", "crl.pem")); err != nil {
		t.Error(err)
	}
	run(t, nil, "", "certs", "--dir", dir, "--revoke", "nobody").want(t, 1, "no certificate")
	run(t, nil, "", "certs", "--dir", dir, "--revoke", "../x").want(t, 1, "not a valid name")
}

func TestApply(t *testing.T) {
	var status int
	var answer, query, length string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.Method + " " + r.URL.String() + " " + r.Header.Get("Authorization")
		if length != "" {
			w.Header().Set("Content-Length", length)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	environment := map[string]string{"SOAIG_ADMIN_URL": server.URL + "/", "SOAIG_ADMIN_TOKEN": "secret"}

	status, answer = 200, `{"changes":[{"action":"create","kind":"service","name":"orders"}]}`
	run(t, environment, "", "apply", example).want(t, 0, "create service/orders\n1 changes applied")
	if query != "PUT /v1/workspaces/default/config Bearer secret" {
		t.Error(query)
	}
	const installed = "format: soaig/v1\nworkspace: shop\nplugins: [{name: w, plugin: installed-on-the-control-plane}]"
	run(t, environment, installed, "apply", "-").want(t, 0, "1 changes applied")
	if !strings.HasPrefix(query, "PUT /v1/workspaces/shop/config ") {
		t.Error(query)
	}
	run(t, environment, "", "apply", "--dry-run", example).want(t, 0, "1 changes to apply")
	if !strings.Contains(query, "?dry_run=true") {
		t.Error(query)
	}

	status, answer = 422, `{"error":{"message":"Not valid.","problems":[{"entity":"route/r","message":"is wrong"}]}}`
	run(t, environment, "", "apply", example).want(t, 1, "Not valid.\nroute/r: is wrong")
	answer = `{"error":{"message":"Nope."}}`
	run(t, environment, "", "apply", example).want(t, 1, "Nope.")
	status, answer = 502, "<html>"
	run(t, environment, "", "apply", example).want(t, 1, "502")
	status, answer = 200, "<html>"
	run(t, environment, "", "apply", example).want(t, 1, "invalid character")
	length = "100"
	run(t, environment, "", "apply", example).want(t, 1, "unexpected EOF")
	length = ""

	run(t, environment, "format: x", "apply", "-").want(t, 1, "is not valid")
	run(t, environment, "", "apply", "none.yaml").want(t, 1, "no such file")
	run(t, nil, "", "apply", example).want(t, 1, "SOAIG_ADMIN_TOKEN is not set")
	run(t, map[string]string{"SOAIG_ADMIN_URL": "http://\x00", "SOAIG_ADMIN_TOKEN": "x"}, "", "apply", example).want(t, 1, "invalid")
	server.Close()
	run(t, environment, "", "apply", example).want(t, 1, "refused")
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

func TestBrokenOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"changes":[{}]}`))
	}))
	defer server.Close()
	for _, args := range [][]string{{"version"}, {"key"}, {"validate", example}, {"compile", example}, {"apply", example}} {
		var stderr bytes.Buffer
		status := app.Run(t.Context(), args, app.Env{Stdout: brokenWriter{}, Stderr: &stderr, Getenv: func(name string) string {
			return map[string]string{"SOAIG_ADMIN_URL": server.URL, "SOAIG_ADMIN_TOKEN": "x"}[name]
		}})
		if status != 1 {
			t.Errorf("%v: got %d", args, status)
		}
	}
}

func TestCertificateDays(t *testing.T) {
	dir := t.TempDir()
	run(t, nil, "", "certs", "--dir", dir, "--data-plane", "node", "--cluster", "payments", "--days", "30").want(t, 0, "")
	for _, name := range []string{"node", "payments"} {
		certificate, err := pki.Gateway{Dir: filepath.Join(dir, name)}.Certificate()
		if err != nil {
			t.Fatal(err)
		}
		if left := time.Until(certificate.NotAfter).Round(time.Hour); left != 30*24*time.Hour {
			t.Errorf("%s lasts %s", name, left)
		}
	}
	for _, days := range []string{"0", "-1", "3651", "1y", ""} {
		run(t, nil, "", "certs", "--dir", dir, "--data-plane", "node", "--days", days).want(t, 2, "a number from 1 to 3650")
		run(t, nil, "", "kubernetes-certs", "--name", "x", "--host", "x", "--days", days).want(t, 2, "a number from 1 to 3650")
	}
}

func TestGateways(t *testing.T) {
	status, answer := 201, `{"name":"edge","token":"soaig_join_x"}`
	var query, body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		content, _ := io.ReadAll(r.Body)
		query, body = r.Method+" "+r.URL.String(), string(content)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	environment := map[string]string{"SOAIG_ADMIN_URL": server.URL, "SOAIG_ADMIN_TOKEN": "secret"}

	if got := run(t, environment, "", "join-token", "edge"); got.stdout != "soaig_join_x\n" || query != "POST /v1/join-tokens" || body != `{"name":"edge"}` {
		t.Errorf("%+v, %s %s", got, query, body)
	}
	run(t, environment, "", "join-token", "--cluster", "payments", "--days", "2", "shop").want(t, 0, "soaig_join_x")
	var sent struct {
		Cluster   string    `json:"cluster"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal([]byte(body), &sent); err != nil || sent.Cluster != "payments" || time.Until(sent.ExpiresAt).Round(time.Hour) != 48*time.Hour {
		t.Errorf("%s, %v", body, err)
	}
	answer = "<html>"
	run(t, environment, "", "join-token", "edge").want(t, 1, "invalid character")
	status, answer = 204, ""
	run(t, environment, "", "remove-gateway", "edge").want(t, 0, "edge is removed")
	if query != "DELETE /v1/data-planes/edge" {
		t.Error(query)
	}
	status, answer = 409, `{"error":{"message":"Nope."}}`
	run(t, environment, "", "remove-gateway", "edge").want(t, 1, "Nope.")
	run(t, environment, "", "join-token", "edge").want(t, 1, "Nope.")
}
