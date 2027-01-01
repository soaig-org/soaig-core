package adminapi_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/internal/marketplace"
)

// market is a folder with a catalog and its packages.
type market struct {
	t       *testing.T
	dir     string
	key     ed25519.PrivateKey
	catalog marketplace.Catalog
}

func newMarket(t *testing.T) *market {
	t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &market{t: t, dir: t.TempDir(), key: key, catalog: marketplace.Catalog{Format: marketplace.Format}}
}

// add publishes a plugin whose only version, or its newest one, has this schema.
func (m *market) add(name, version, repository, schema string) {
	m.t.Helper()
	source := m.t.TempDir()
	for file, content := range map[string]string{
		"plugin.yaml": "name: " + name + "\nversion: " + version + "\nscopes: [global]\nsoaig: \">=0.5.0 <1.0.0\"\n",
		"schema.json": schema, "handler.lua": "return {}",
	} {
		if err := os.WriteFile(filepath.Join(source, file), []byte(content), 0o600); err != nil {
			m.t.Fatal(err)
		}
	}
	content, err := marketplace.Pack(source, name)
	if err != nil {
		m.t.Fatal(err)
	}
	release := marketplace.Release{Name: name, Version: version}
	release.Package = marketplace.Package{Platform: marketplace.AnyPlatform, URL: "https://example.com/" + name + "-" + version + ".tar.gz"}
	release.Sign(content, m.key)
	m.write(path.Base(release.Package.URL), content)

	added := marketplace.Version{Version: version, Soaig: ">=0.5.0 <1.0.0", Packages: []marketplace.Package{release.Package}}
	for i, p := range m.catalog.Plugins {
		if p.Name == name {
			m.catalog.Plugins[i].Versions = append([]marketplace.Version{added}, p.Versions...)
			m.save()
			return
		}
	}
	m.catalog.Plugins = append(m.catalog.Plugins, marketplace.Plugin{Name: name, Repository: repository, Versions: []marketplace.Version{added}})
	m.save()
}

func (m *market) save() {
	content, err := json.Marshal(m.catalog)
	if err != nil {
		m.t.Fatal(err)
	}
	m.write("marketplace.json", content)
}

func (m *market) write(name string, content []byte) {
	if err := os.WriteFile(filepath.Join(m.dir, name), content, 0o600); err != nil {
		m.t.Fatal(err)
	}
}

func (m *market) options(o *adminapi.Options) {
	o.Version, o.Marketplace = "0.6.0", marketplace.Source(m.dir)
	o.MarketplaceKeys = marketplace.Keys{m.key.Public().(ed25519.PublicKey)}
}

const (
	official = "https://github.com/soaig-org/soaig-core"
	someone  = "https://github.com/someone/hello"
	optional = `{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string","default":"hi"}}}`
)

func TestInstallPlugins(t *testing.T) {
	c, s := newClient(t)
	m := newMarket(t)
	m.add("hello", "0.1.0", someone, `{"type":"object","additionalProperties":false,"properties":{}}`)
	m.add("hello", "0.2.0", someone, optional)
	m.add("mock", "9.0.0", official, `{"type":"object","additionalProperties":false,"properties":{}}`)
	hello := &m.catalog.Plugins[0]
	hello.Description, hello.Issues, hello.Logo = "Greets everyone.", "https://example.com/issues", "<svg/>"
	hello.Versions[0].Commit, hello.Versions[0].Path = "abc", "plugins/hello"
	hello.Versions[1].Commit, hello.Versions[1].Path, hello.Versions[1].Repository = "def", "hello", "https://github.com/someone/old"
	m.save()
	c.handler = handlerWith(t, s, m.options)
	const binding = `{"name":"greet","plugin":"hello"}`

	c.do("POST", "/v1/workspaces/default/plugins", binding, http.StatusUnprocessableEntity)
	installed := c.do("PUT", "/v1/installed-plugins/hello", `{"version":"0.1.0"}`, http.StatusOK)
	if installed["version"] != "0.1.0" || installed["third_party"] != true {
		t.Errorf("got %v", installed)
	}
	c.do("POST", "/v1/workspaces/default/plugins", binding, http.StatusCreated)

	// The new version adds an option: its default is filled in.
	c.do("PUT", "/v1/installed-plugins/hello", `{}`, http.StatusOK)
	saved := c.do("GET", "/v1/workspaces/default/plugins/greet", "", http.StatusOK)
	if saved["config"].(map[string]any)["text"] != "hi" {
		t.Errorf("got %v", saved)
	}
	// The previous one does not know it: a default goes away, but not what someone chose.
	c.do("PUT", "/v1/installed-plugins/hello", `{"version":"0.1.0"}`, http.StatusOK)
	c.do("PUT", "/v1/installed-plugins/hello", `{}`, http.StatusOK)
	c.do("PUT", "/v1/workspaces/default/plugins/greet", `{"name":"greet","plugin":"hello","config":{"text":"hey"}}`, http.StatusOK)
	refused := c.do("PUT", "/v1/installed-plugins/hello", `{"version":"0.1.0"}`, http.StatusUnprocessableEntity)
	problem := refused["error"].(map[string]any)["problems"].([]any)[0].(map[string]any)
	if problem["entity"] != "default/plugin/greet" {
		t.Errorf("got %v", problem)
	}
	c.do("DELETE", "/v1/installed-plugins/hello", "", http.StatusUnprocessableEntity)

	offered := c.do("GET", "/v1/marketplace", "", http.StatusOK)["items"].([]any)
	if first := offered[0].(map[string]any); first["installed"] != "0.2.0" || len(first["versions"].([]any)) != 2 {
		t.Errorf("got %v", first)
	}
	if first := offered[0].(map[string]any); first["description"] != "Greets everyone." || first["issues"] != "https://example.com/issues" || first["logo"] != "<svg/>" {
		t.Errorf("got %v", first)
	}
	versions := offered[0].(map[string]any)["versions"].([]any)
	for i, want := range []string{someone + "/tree/abc/plugins/hello", "https://github.com/someone/old/tree/def/hello"} {
		if got := versions[i].(map[string]any)["source"]; got != want {
			t.Errorf("source %v instead of %s", got, want)
		}
	}
	if got := offered[1].(map[string]any)["versions"].([]any)[0].(map[string]any); got["source"] != nil {
		t.Errorf("got %v", got)
	}
	if second := offered[1].(map[string]any); second["installed"] != nil || second["third_party"] != false {
		t.Errorf("got %v", second)
	}

	c.do("DELETE", "/v1/workspaces/default/plugins/greet", "", http.StatusNoContent)
	c.do("DELETE", "/v1/installed-plugins/hello", "", http.StatusNoContent)
	c.do("DELETE", "/v1/installed-plugins/hello", "", http.StatusNotFound)
	if left := c.do("GET", "/v1/installed-plugins", "", http.StatusOK)["items"].([]any); len(left) != 0 {
		t.Errorf("got %v", left)
	}
	changes := c.do("GET", "/v1/audit?kind=installed_plugin", "", http.StatusOK)["items"].([]any)
	if len(changes) != 5 {
		t.Errorf("got %d changes: %v", len(changes), changes)
	}

	// A plugin replaces the one of the image, which comes back afterwards.
	c.do("PUT", "/v1/installed-plugins/mock", `{}`, http.StatusOK)
	c.do("PUT", "/v1/workspaces/default", `{"plugins":["mock"]}`, http.StatusOK)
	mock := `{"name":"m","plugin":"mock","config":{"body":"x"}}`
	c.do("POST", "/v1/workspaces/default/plugins", mock, http.StatusUnprocessableEntity)
	c.do("DELETE", "/v1/installed-plugins/mock", "", http.StatusNoContent)
}

func TestPluginWithBrokenSchema(t *testing.T) {
	m := newMarket(t)
	m.add("hello", "0.1.0", someone, "[")
	c, s := newClient(t)
	c.handler = handlerWith(t, s, m.options)
	answer := c.do("PUT", "/v1/installed-plugins/hello", `{}`, http.StatusUnprocessableEntity)
	if problems := answer["error"].(map[string]any)["problems"].([]any); !strings.Contains(problems[0].(map[string]any)["message"].(string), "schema.json") {
		t.Errorf("got %v", problems)
	}
}

func TestRefusedInstallations(t *testing.T) {
	m := newMarket(t)
	m.add("hello", "0.1.0", someone, optional)
	m.add("lost", "0.1.0", someone, optional)
	m.add("changed", "0.1.0", someone, optional)
	m.add("partial", "0.1.0", someone, optional)
	m.catalog.Plugins[3].Versions[0].Packages[0].Platform = "linux/amd64"
	m.catalog.Plugins[0].Versions = append(m.catalog.Plugins[0].Versions, marketplace.Version{Version: "0.0.1", Withdrawn: "It leaks."})
	m.save()
	if err := os.Remove(filepath.Join(m.dir, "lost-0.1.0.tar.gz")); err != nil {
		t.Fatal(err)
	}
	m.write("changed-0.1.0.tar.gz", []byte("x"))
	c := client{t: t, handler: handlerWith(t, fakeStore{}, m.options)}
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"none", `{}`, http.StatusNotFound},
		{"hello", `{"version":"9.9.9"}`, http.StatusUnprocessableEntity},
		{"hello", `{"version":"0.0.1"}`, http.StatusUnprocessableEntity},
		{"hello", `{"other":1}`, http.StatusUnprocessableEntity},
		{"changed", `{}`, http.StatusUnprocessableEntity},
		{"partial", `{"version":"0.1.0"}`, http.StatusUnprocessableEntity},
		{"lost", `{}`, http.StatusBadGateway},
	} {
		answer := c.do("PUT", "/v1/installed-plugins/"+test.name, test.body, test.status)
		if test.status == http.StatusBadGateway && strings.Contains(answer["error"].(map[string]any)["message"].(string), m.dir) {
			t.Error("the answer shows a folder of the control plane")
		}
	}
	versions := c.do("GET", "/v1/marketplace", "", http.StatusOK)["items"].([]any)[0].(map[string]any)["versions"].([]any)
	if versions[1].(map[string]any)["problem"] != "it is withdrawn: It leaks." {
		t.Errorf("got %v", versions)
	}

	m.write("marketplace.json", []byte("{"))
	c.do("GET", "/v1/marketplace", "", http.StatusBadGateway)
	c.do("PUT", "/v1/installed-plugins/hello", `{}`, http.StatusBadGateway)

	c.handler = handlerWith(t, fakeStore{}, func(*adminapi.Options) {})
	if answer := c.do("GET", "/v1/marketplace", "", http.StatusConflict); c.code(answer) != "marketplace_off" {
		t.Errorf("got %v", answer)
	}
}

func TestPluginsWithoutDatabase(t *testing.T) {
	m := newMarket(t)
	m.add("hello", "0.1.0", someone, optional)
	lost := errors.New("connection reset")
	c := client{t: t, handler: handlerWith(t, fakeStore{catalogError: lost, installedError: lost}, m.options)}
	for path, method := range map[string]string{
		"/v1/plugins": "GET", "/v1/marketplace": "GET", "/v1/installed-plugins": "GET",
		"/v1/workspaces": "POST", "/v1/workspaces/default/config": "PUT", "/v1/workspaces/default/services": "POST",
	} {
		c.do(method, path, `{"name":"x"}`, http.StatusInternalServerError)
	}
	c.handler = handlerWith(t, fakeStore{missingError: lost}, m.options)
	c.do("GET", "/v1/installed-plugins", "", http.StatusInternalServerError)
}

func TestMissingPlugins(t *testing.T) {
	c, s := newClient(t)
	missing := map[string][]string{"default": {"waves", "sand"}, "shop": {"sand", "shell"}}
	c.do("POST", "/v1/workspaces", `{"name":"shop"}`, http.StatusCreated)
	c.handler = handlerWith(t, missingStore{Store: s, missing: missing}, func(*adminapi.Options) {})
	names := func(c client) string {
		return fmt.Sprint(c.do("GET", "/v1/installed-plugins", "", http.StatusOK)["missing"])
	}
	if got := names(c); got != "[sand shell waves]" {
		t.Errorf("got %s", got)
	}
	// A user only learns what the workspaces that they read use.
	if got := names(c.signIn("ada", `"roles":{"shop":"viewer"}`)); got != "[sand shell]" {
		t.Errorf("got %s", got)
	}
}

// missingStore is a database after an update that took plugins away.
type missingStore struct {
	adminapi.Store
	missing map[string][]string
}

func (s missingStore) MissingPlugins(context.Context) (map[string][]string, error) {
	return s.missing, nil
}
