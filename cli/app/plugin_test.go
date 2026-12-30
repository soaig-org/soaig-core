package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// publish makes a package of a plugin in a folder that holds its catalog.
func publish(t *testing.T, keys, plugin, repository string) string {
	t.Helper()
	dir := t.TempDir()
	packed := run(t, nil, "", "plugin", "pack", "--key", filepath.Join(keys, "control-plane", "signing.key"),
		"--url", "https://example.com/v1/", "--output", dir, plugin)
	packed.want(t, 0, `"url": "https://example.com/v1/hello-0.1.0-any.tar.gz"`)
	version := map[string]any{"version": "0.1.0", "soaig": ">=0.1.0", "packages": []any{json.RawMessage(packed.stdout)}}
	catalog, err := json.Marshal(map[string]any{
		"format":  "soaig-marketplace/v1",
		"plugins": []any{map[string]any{"name": "hello", "repository": repository, "versions": []any{version}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "marketplace.json"), string(catalog))
	return dir
}

func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPlugin(t *testing.T) {
	keys, plugin, installed := t.TempDir(), t.TempDir(), t.TempDir()
	run(t, nil, "", "certs", "--dir", keys, "--host", "cp", "--data-plane", "node").want(t, 0, "")
	writeFile(t, filepath.Join(plugin, "plugin.yaml"), "name: hello\nversion: 0.1.0\nscopes: [global]\nsoaig: \">=0.1.0\"")
	writeFile(t, filepath.Join(plugin, "schema.json"), "{}")
	writeFile(t, filepath.Join(plugin, "handler.lua"), "return {}")
	market := publish(t, keys, plugin, "https://github.com/soaig-org/soaig-core")
	public := filepath.Join(keys, "node", "signing.pub")

	install := func(args ...string) result {
		return run(t, nil, "", append([]string{"plugin", "install", "--from", market, "--dir", installed}, args...)...)
	}
	install("--key", public, "hello").want(t, 0, "installed: hello 0.1.0")
	const file = "format: soaig/v1\nplugins: [{name: p, plugin: hello}]"
	run(t, map[string]string{"SOAIG_PLUGINS_DIR": installed}, file, "validate", "-").want(t, 0, "valid")
	install("--key", public, "hello@0.1.0").want(t, 0, "installed: hello 0.1.0")

	download := func(args ...string) result {
		return run(t, nil, "", append([]string{"plugin", "download", "--from", market, "--key", public}, args...)...)
	}
	copied := filepath.Join(t.TempDir(), "market")
	download("--output", copied).want(t, 0, "downloaded: hello 0.1.0 any")
	run(t, nil, "", "plugin", "install", "--from", copied, "--key", public, "--dir", t.TempDir(), "hello").want(t, 0, "installed: hello 0.1.0")
	download("--output", copied, "hello@0.1.0").want(t, 0, "downloaded: hello 0.1.0 any")
	download("--output", copied, "other").want(t, 1, `no plugin "other"`)
	download().want(t, 1, "--output is required")
	download("--output", copied, "--key", "none").want(t, 1, "none")
	download("--output", copied, "--key", "").want(t, 1, "the signature of the package is not valid")
	download("--output", copied, "--from", installed).want(t, 1, "marketplace.json")
	download("--output", filepath.Join(plugin, "handler.lua")).want(t, 1, "not a directory")

	install("hello").want(t, 1, "the signature of the package is not valid")
	install("--key", "none", "hello").want(t, 1, "none")
	install("--key", public, "other").want(t, 1, `no plugin "other"`)
	install("--key", public, "--from", installed, "hello").want(t, 1, "marketplace.json")
	archive := filepath.Join(market, "hello-0.1.0-any.tar.gz")
	writeFile(t, archive, "x")
	install("--key", public, "hello").want(t, 1, "SHA-256")
	if err := os.Remove(archive); err != nil {
		t.Fatal(err)
	}
	install("--key", public, "hello").want(t, 1, "no such file")
	download("--output", copied).want(t, 1, "no such file")
}

// The Admin API of a control plane before an update, which has other plugins than this
// version of soaigctl.
func TestPluginMissing(t *testing.T) {
	answers := map[string]string{
		"GET /v1/installed-plugins":          `{"items": [{"name": "waves"}]}`,
		"GET /v1/workspaces":                 `{"items": [{"name": "default"}, {"name": "shop"}]}`,
		"GET /v1/workspaces/default/plugins": `{"items": [{"name": "a", "plugin": "waves"}, {"name": "b", "plugin": "sand"}]}`,
		"GET /v1/workspaces/shop/plugins":    `{"items": [{"name": "c", "plugin": "cors"}, {"name": "d", "plugin": "sand"}]}`,
		"PUT /v1/installed-plugins/sand":     `{"name": "sand", "version": "1.2.0"}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.Method+" "+r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
		}
		_, _ = io.WriteString(w, answer)
	}))
	defer server.Close()
	missing := func(args ...string) result {
		environment := map[string]string{"SOAIG_ADMIN_URL": server.URL, "SOAIG_ADMIN_TOKEN": "t"}
		return run(t, environment, "", append([]string{"plugin", "missing"}, args...)...)
	}

	if got := missing(); got.status != 0 || got.stdout != "sand\n" {
		t.Errorf("got %+v", got)
	}
	missing("--install").want(t, 0, "installed: sand 1.2.0")
	missing("x").want(t, 2, "Usage:")
	answers["PUT /v1/installed-plugins/sand"] = "{"
	missing("--install").want(t, 1, "unexpected end")
	for _, lost := range []string{
		"PUT /v1/installed-plugins/sand", "GET /v1/workspaces/default/plugins", "GET /v1/workspaces", "GET /v1/installed-plugins",
	} {
		delete(answers, lost)
		missing("--install").want(t, 1, "answered 500")
	}
}

func TestPluginOfAThirdParty(t *testing.T) {
	keys, plugin := t.TempDir(), t.TempDir()
	run(t, nil, "", "certs", "--dir", keys, "--host", "cp", "--data-plane", "node").want(t, 0, "")
	writeFile(t, filepath.Join(plugin, "plugin.yaml"), "name: hello\nversion: 0.1.0\nsoaig: \">=0.1.0\"")
	writeFile(t, filepath.Join(plugin, "schema.json"), "{}")
	writeFile(t, filepath.Join(plugin, "handler.lua"), "return {}")
	const warning = "Soaig is not responsible for its code"
	for repository, warned := range map[string]bool{
		"https://github.com/soaig-org/soaig-core":    false,
		"https://github.com/soaig-org-x/soaig-hello": true,
		"": true,
	} {
		got := run(t, nil, "", "plugin", "install", "--from", publish(t, keys, plugin, repository),
			"--key", filepath.Join(keys, "node", "signing.pub"), "--dir", t.TempDir(), "hello")
		got.want(t, 0, "installed: hello 0.1.0")
		if strings.Contains(got.stderr, warning) != warned {
			t.Errorf("%q: got %q", repository, got.stderr)
		}
	}
}

func TestPluginPack(t *testing.T) {
	keys, plugin := t.TempDir(), t.TempDir()
	run(t, nil, "", "certs", "--dir", keys, "--host", "cp").want(t, 0, "")
	pack := func(args ...string) result {
		key := filepath.Join(keys, "control-plane", "signing.key")
		return run(t, nil, "", append([]string{"plugin", "pack", "--key", key, "--output", t.TempDir()}, args...)...)
	}
	manifest := filepath.Join(plugin, "plugin.yaml")
	pack(plugin).want(t, 1, "plugin.yaml")
	writeFile(t, manifest, "name: hello")
	pack(plugin).want(t, 1, "needs a name and a version")
	writeFile(t, manifest, "name: hello\nversion: 0.1.0\nsoaig: latest")
	pack(plugin).want(t, 1, "not a condition")
	writeFile(t, manifest, "name: hello\nversion: 0.1.0\nsoaig: \">=90.0.0\"")
	pack("--platform", "linux/arm64", plugin).want(t, 0, "hello-0.1.0-linux-arm64.tar.gz")
	pack("--platform", "windows/amd64", plugin).want(t, 1, "not a platform")
	pack("--output", filepath.Join(plugin, "none"), plugin).want(t, 1, "no such file")
	if err := os.Symlink("/etc/passwd", filepath.Join(plugin, "link")); err != nil {
		t.Fatal(err)
	}
	pack(plugin).want(t, 1, "not a regular file")
	run(t, nil, "", "plugin", "pack", plugin).want(t, 1, "--key is required")
	run(t, nil, "", "plugin", "pack", "--key", "none", plugin).want(t, 1, "none")
	for _, args := range [][]string{{"plugin"}, {"plugin", "x"}, {"plugin", "install"}, {"plugin", "pack"}} {
		run(t, nil, "", args...).want(t, 2, "Usage:")
	}
}
