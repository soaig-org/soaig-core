package app_test

import (
	"encoding/base64"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/testkube"
)

func certsInCluster(t *testing.T, api *testkube.API) result {
	t.Helper()
	host, port, err := net.SplitHostPort(api.Server)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	environment := map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}
	return run(t, environment, "", "kubernetes-certs", "--name", "x", "--account-dir", api.AccountDir, "--host", "x-control-plane")
}

func TestKubernetesCerts(t *testing.T) {
	api := testkube.New(t)
	certsInCluster(t, api).want(t, 0, "")
	first := api.Data("secrets/x-control-plane-tls")
	trust := api.Data("configmaps/x-gateway-trust")
	if len(first) != 4 || len(trust) != 2 || !strings.Contains(trust["signing.pub"].(string), "PUBLIC KEY") {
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
