package app_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/cli/app"
	"github.com/soaig-org/soaig-core/internal/testkube"
)

func certsInCluster(t *testing.T, api *testkube.API, options ...string) result {
	t.Helper()
	host, port, err := net.SplitHostPort(api.Server)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	environment := map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}
	args := append([]string{"kubernetes-certs", "--name", "x", "--account-dir", api.AccountDir, "--host", "x-control-plane"}, options...)
	return run(t, environment, "", args...)
}

func TestKubernetesCerts(t *testing.T) {
	api := testkube.New(t)
	certsInCluster(t, api).want(t, 0, "")
	first := api.Data("secrets/x-control-plane-tls")
	trust := api.Data("configmaps/x-gateway-trust")
	if len(first) != 6 || len(trust) != 2 || !strings.Contains(trust["signing.pub"].(string), "PUBLIC KEY") {
		t.Fatalf("control plane: %d files, gateways: %v", len(first), trust)
	}

	// A renewal changes the certificate, not the authority that gateways trust.
	certsInCluster(t, api).want(t, 0, "")
	second := api.Data("secrets/x-control-plane-tls")
	if first["tls.crt"] == second["tls.crt"] {
		t.Error("the certificate is not renewed")
	}
	if first["signing.key"] != second["signing.key"] || trust["ca.crt"] != api.Data("configmaps/x-gateway-trust")["ca.crt"] {
		t.Error("the authority was replaced")
	}

	certsInCluster(t, api, "--days", "90").want(t, 0, "")
	content, _ := base64.StdEncoding.DecodeString(api.Data("secrets/x-control-plane-tls")["tls.crt"].(string))
	block, _ := pem.Decode(content)
	if block == nil {
		t.Fatalf("no certificate in %q", content)
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil || time.Until(certificate.NotAfter).Round(time.Hour) != 90*24*time.Hour {
		t.Errorf("%v, %v", certificate, err)
	}
}

// The administrator revokes with a copy of the authority, and puts it back.
func TestKubernetesCertsPublishTheRevokedOnes(t *testing.T) {
	dir := t.TempDir()
	run(t, nil, "", "certs", "--dir", dir, "--data-plane", "node").want(t, 0, "")
	run(t, nil, "", "certs", "--dir", dir, "--revoke", "node").want(t, 0, "")
	authority := map[string]any{}
	for _, file := range []string{"ca.crt", "ca.key", "signing.key", "signing.pub", "crl.pem"} {
		content, err := os.ReadFile(filepath.Join(dir, "authority", file))
		if err != nil {
			t.Fatal(err)
		}
		authority[file] = base64.StdEncoding.EncodeToString(content)
	}
	api := testkube.New(t)
	api.Put("secrets/x-authority", authority)
	certsInCluster(t, api).want(t, 0, "")
	if got := api.Data("secrets/x-control-plane-tls"); got["crl.pem"] != authority["crl.pem"] {
		t.Errorf("got %v", got["crl.pem"])
	}
}

// The administrator changes the signing key of the authority, and only puts this file back.
func TestKubernetesCertsPublishTheSigningKeys(t *testing.T) {
	const authority = "secrets/x-authority"
	api := testkube.New(t)
	certsInCluster(t, api).want(t, 0, "")
	file := filepath.Join(t.TempDir(), "signing.key")
	content, _ := base64.StdEncoding.DecodeString(api.Data(authority)["signing.key"].(string))
	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		args []string
		keys int
	}{{[]string{"rotate-signing-key", file}, 2}, {[]string{"rotate-signing-key", "--finish", file}, 1}} {
		run(t, nil, "", step.args...).want(t, 0, "")
		changed := maps.Clone(api.Data(authority))
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		changed["signing.key"] = base64.StdEncoding.EncodeToString(content)
		api.Put(authority, changed)
		certsInCluster(t, api).want(t, 0, "")
		trust := api.Data("configmaps/x-gateway-trust")["signing.pub"].(string)
		if strings.Count(trust, "BEGIN PUBLIC KEY") != step.keys || api.Data("secrets/x-control-plane-tls")["signing.key"] != changed["signing.key"] {
			t.Errorf("%v: %s", step.args, trust)
		}
	}
	run(t, nil, "", "rotate-signing-key").want(t, 2, "Usage:")
	run(t, nil, "", "rotate-signing-key", "/nowhere").want(t, 1, "/nowhere")
}

// The authority of an older chart has no key to encrypt the database.
func TestKubernetesCertsAddTheEncryptionKey(t *testing.T) {
	const authority, controlPlane = "secrets/x-authority", "secrets/x-control-plane-tls"
	api := testkube.New(t)
	certsInCluster(t, api).want(t, 0, "")
	older := maps.Clone(api.Data(authority))
	delete(older, "encryption.key")
	api.Put(authority, older)
	certsInCluster(t, api).want(t, 0, "")
	saved := api.Data(authority)["encryption.key"]
	if saved == nil || api.Data(controlPlane)["encryption.key"] != saved || api.Data(authority)["ca.key"] != older["ca.key"] {
		t.Errorf("%v", api.Data(authority))
	}

	api.Put(authority, older)
	api.Protect(authority)
	got := certsInCluster(t, api)
	got.want(t, 0, "encryption.key is not saved")
	if api.Data(controlPlane)["encryption.key"] != nil {
		t.Error("the control plane uses a key that is not saved")
	}
}

// An authority near its end lasts longer, once this is saved.
func TestKubernetesCertsExtendTheAuthority(t *testing.T) {
	const authority = "secrets/x-authority"
	api := testkube.New(t)
	certsInCluster(t, api).want(t, 0, "")
	old := maps.Clone(api.Data(authority))
	old["ca.crt"] = nearItsEnd(t, old)
	api.Put(authority, old)
	api.Protect(authority)
	certsInCluster(t, api).want(t, 0, "the next run tries again")
	if api.Data("secrets/x-control-plane-tls")["encryption.key"] == nil {
		t.Error("the control plane lost its key")
	}

	api = testkube.New(t)
	api.Put(authority, old)
	certsInCluster(t, api).want(t, 0, "")
	saved := api.Data(authority)
	if saved["ca.crt"] == old["ca.crt"] || saved["ca.key"] != old["ca.key"] {
		t.Error("the authority is not extended")
	}
}

// nearItsEnd returns the certificate of an authority that ends in a year.
func nearItsEnd(t *testing.T, authority map[string]any) string {
	t.Helper()
	file := func(name string) []byte {
		content, err := base64.StdEncoding.DecodeString(authority[name].(string))
		if err != nil {
			t.Fatal(err)
		}
		return content
	}
	pair, err := tls.X509KeyPair(file("ca.crt"), file("ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	pair.Leaf.NotAfter = time.Now().AddDate(1, 0, 0)
	der, err := x509.CreateCertificate(rand.Reader, pair.Leaf, pair.Leaf, pair.Leaf.PublicKey, pair.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestKubernetesCertsFailures(t *testing.T) {
	run(t, nil, "", "kubernetes-certs", "x").want(t, 2, "Usage:")
	run(t, nil, "", "kubernetes-certs", "--name", "x").want(t, 2, "Usage:")
	run(t, nil, "", "kubernetes-certs", "--name", "x", "--host", "x", "--account-dir", t.TempDir()).want(t, 1, "outside a cluster")

	api := testkube.New(t)
	refuse := func(method string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method == method {
				http.Error(w, `{"message":"forbidden"}`, http.StatusForbidden)
				return
			}
			http.Error(w, `{"message":"none"}`, http.StatusNotFound)
		}
	}
	api.Fail(refuse(http.MethodGet))
	certsInCluster(t, api).want(t, 1, "reading the authority")
	api.Fail(refuse(http.MethodPost))
	certsInCluster(t, api).want(t, 1, "saving the authority")

	// A damaged authority is reported, never replaced.
	api.Fail(nil)
	damaged := base64.StdEncoding.EncodeToString([]byte("damaged"))
	api.Put("secrets/x-authority", map[string]any{"ca.crt": damaged})
	certsInCluster(t, api).want(t, 1, "loading the authority")
	if got := api.Data("secrets/x-authority"); len(got) != 1 || got["ca.crt"] != damaged {
		t.Errorf("got %v", got)
	}
}

func TestIngress(t *testing.T) {
	api := testkube.New(t)
	host, port, err := net.SplitHostPort(api.Server)
	if err != nil {
		t.Fatal(err)
	}
	environment := map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}
	account := []string{"ingress", "--account-dir", api.AccountDir}
	authority := filepath.Join(api.AccountDir, "ca.crt")
	token := filepath.Join(api.AccountDir, "token")

	run(t, environment, "", "ingress", "--unknown").want(t, 2, "")
	run(t, environment, "", "ingress", "--account-dir", t.TempDir()).want(t, 1, "")
	run(t, environment, "", account...).want(t, 1, "")
	run(t, environment, "", append(account, "--token-file", token, "--ca-file", "none")...).want(t, 1, "")
	run(t, environment, "", append(account, "--token-file", token, "--ca-file", token)...).want(t, 1, "")

	// It runs until it is stopped.
	var output bytes.Buffer
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	getenv := func(name string) string { return environment[name] }
	env := app.Env{Stdin: strings.NewReader(""), Stdout: &output, Stderr: io.Discard, Getenv: getenv}
	status := app.Run(ctx, append(account, "--gateway-controller", "soaig.org/x", "--token-file", token, "--ca-file", authority), env)
	if status != 0 || !strings.Contains(output.String(), `"gateway_controller":"soaig.org/x"`) {
		t.Errorf("got %d, %s", status, &output)
	}
}
