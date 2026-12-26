package adminapi_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
)

// packed returns the package of a plugin that newMarket would sign.
func packed(t *testing.T, name, version, schema string) string {
	t.Helper()
	m := newMarket(t)
	m.add(name, version, someone, schema)
	content, err := os.ReadFile(filepath.Join(m.dir, name+"-"+version+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestUploadPlugins(t *testing.T) {
	c, s := newClient(t)
	c.handler = handlerWith(t, s, func(o *adminapi.Options) { o.Version = "0.6.0" })
	const uploads = "/v1/installed-plugins"
	c.do("POST", "/v1/workspaces", `{"name":"shop"}`, http.StatusCreated)
	hello := packed(t, "hello", "0.1.0", optional)

	checked := c.do("POST", uploads+"?dry_run=true", hello, http.StatusOK)
	if checked["name"] != "hello" || checked["version"] != "0.1.0" {
		t.Errorf("got %v", checked)
	}
	if left := c.do("GET", uploads, "", http.StatusOK)["items"].([]any); len(left) != 0 {
		t.Errorf("a dry run installs %v", left)
	}

	saved := c.do("POST", uploads+"?workspace=shop", hello, http.StatusOK)
	if saved["uploaded_by"] != "admin-token" || saved["third_party"] != true || len(saved["workspaces"].([]any)) != 1 {
		t.Errorf("got %v", saved)
	}
	const binding = `{"name":"greet","plugin":"hello"}`
	c.do("POST", "/v1/workspaces/default/plugins", binding, http.StatusUnprocessableEntity)
	c.do("POST", "/v1/workspaces/shop/plugins", binding, http.StatusCreated)

	c.do("PUT", uploads+"/hello/workspaces", `{"workspaces":["default"]}`, http.StatusUnprocessableEntity)
	c.do("PUT", uploads+"/hello/workspaces", `{}`, http.StatusUnprocessableEntity)
	c.do("PUT", uploads+"/hello/workspaces", `[]`, http.StatusUnprocessableEntity)
	c.do("PUT", uploads+"/other/workspaces", `{"workspaces":[]}`, http.StatusNotFound)
	if saved = c.do("PUT", uploads+"/hello/workspaces", `{"workspaces":["*"]}`, http.StatusOK); saved["workspaces"] != nil {
		t.Errorf("got %v", saved)
	}
	c.do("POST", "/v1/workspaces/default/plugins", binding, http.StatusCreated)
	if saved = c.do("POST", uploads+"?workspace=*", hello, http.StatusOK); saved["workspaces"] != nil {
		t.Errorf("got %v", saved)
	}

	if taken := c.do("POST", uploads, packed(t, "mock", "9.0.0", "{}"), http.StatusConflict); c.code(taken) != "name_taken" {
		t.Errorf("got %v", taken)
	}
	refused := c.do("POST", uploads, "x", http.StatusUnprocessableEntity)
	if problem := refused["error"].(map[string]any)["problems"].([]any)[0].(map[string]any); problem["path"] != "package" {
		t.Errorf("got %v", problem)
	}
	c.do("POST", uploads, packed(t, "broken", "0.1.0", "["), http.StatusUnprocessableEntity)
	c.do("POST", uploads, strings.Repeat("x", 10<<20+1), http.StatusRequestEntityTooLarge)
}

func TestUploadedPluginHidesTheOtherWorkspaces(t *testing.T) {
	c, s := newClient(t)
	c.handler = handlerWith(t, s, func(o *adminapi.Options) { o.Version = "0.6.0" })
	c.do("POST", "/v1/workspaces", `{"name":"shop"}`, http.StatusCreated)
	c.do("POST", "/v1/installed-plugins?workspace=default&workspace=shop", packed(t, "hello", "0.1.0", optional), http.StatusOK)
	ada := c.signIn("ada", `"roles":{"shop":"viewer"}`)
	items := ada.do("GET", "/v1/installed-plugins", "", http.StatusOK)["items"].([]any)
	if seen := items[0].(map[string]any)["workspaces"].([]any); len(seen) != 1 || seen[0] != "shop" {
		t.Errorf("got %v", seen)
	}
	ada.do("POST", "/v1/installed-plugins", "x", http.StatusForbidden)
	ada.do("PUT", "/v1/installed-plugins/hello/workspaces", `{"workspaces":["*"]}`, http.StatusForbidden)
}
