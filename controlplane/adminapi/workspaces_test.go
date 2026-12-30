package adminapi_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestWorkspaceHosts(t *testing.T) {
	admin, _ := newClient(t)
	created := admin.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.example.com"]}`, http.StatusCreated)
	if hosts := created["hosts"].([]any); len(hosts) != 1 || hosts[0] != "shop.example.com" {
		t.Errorf("%v", created)
	}
	admin.do("POST", "/v1/workspaces", `{"name":"secret","hosts":["secret.example.com"]}`, http.StatusCreated)
	editor := admin.signIn("ada", `"roles":{"shop":"editor"}`)
	if hosts := editor.do("GET", "/v1/workspaces/shop", "", http.StatusOK)["hosts"].([]any); len(hosts) != 1 {
		t.Errorf("an editor does not see the limit: %v", hosts)
	}

	const path = "/v1/workspaces/shop"
	editor.do("POST", path+"/services", `{"name":"s","host":"s"}`, http.StatusCreated)
	editor.do("POST", path+"/routes", `{"name":"r","service":"s","hosts":["shop.example.com"]}`, http.StatusCreated)
	answer := editor.do("PUT", path+"/routes/r", `{"name":"r","service":"s","hosts":["secret.example.com"]}`, http.StatusUnprocessableEntity)
	problem := answer["error"].(map[string]any)["problems"].([]any)[0].(map[string]any)
	if problem["entity"] != "route/r" || problem["path"] != "hosts.0" || strings.Contains(problem["message"].(string), `"secret"`) {
		t.Errorf("%v", problem)
	}

	admin.do("PUT", path, `{"name":"shop","hosts":["shop.example.com","*.shop.example.com"]}`, http.StatusOK)
	admin.do("PUT", path, `{"hosts":[]}`, http.StatusUnprocessableEntity) // the route would lose its host
	if free := admin.do("PUT", path, `{"hosts":null}`, http.StatusOK); free["hosts"] != nil {
		t.Errorf("%v", free)
	}
	admin.do("PUT", "/v1/workspaces/none", `{"hosts":null}`, http.StatusNotFound)
}

func TestWorkspacePlugins(t *testing.T) {
	admin, _ := newClient(t)
	const path = "/v1/workspaces/shop"
	created := admin.do("POST", "/v1/workspaces", `{"name":"shop","plugins":["key-auth"]}`, http.StatusCreated)
	if plugins := created["plugins"].([]any); len(plugins) != 1 || created["hosts"] != nil {
		t.Errorf("%v", created)
	}
	editor := admin.signIn("ada", `"roles":{"shop":"editor"}`)
	if plugins := editor.do("GET", path, "", http.StatusOK)["plugins"].([]any); len(plugins) != 1 {
		t.Errorf("an editor does not see the limit: %v", plugins)
	}
	editor.do("PUT", path, `{"plugins":null}`, http.StatusForbidden)
	editor.do("POST", path+"/plugins", `{"name":"auth","plugin":"key-auth"}`, http.StatusCreated)
	answer := editor.do("POST", path+"/plugins", `{"name":"c","plugin":"correlation-id"}`, http.StatusUnprocessableEntity)
	problem := answer["error"].(map[string]any)["problems"].([]any)[0].(map[string]any)
	if problem["entity"] != "plugin/c" || problem["path"] != "plugin" {
		t.Errorf("%v", problem)
	}
	admin.do("PUT", path, `{"plugins":[]}`, http.StatusUnprocessableEntity) // key-auth is in use

	// What the document does not name stays.
	if saved := admin.do("PUT", path, `{"hosts":["shop.example.com"]}`, http.StatusOK); saved["plugins"] == nil {
		t.Errorf("the plugins lost their limit: %v", saved)
	}
	if saved := admin.do("PUT", path, `{"plugins":null}`, http.StatusOK); saved["hosts"] == nil || saved["plugins"] != nil {
		t.Errorf("%v", saved)
	}
}

func TestInvalidWorkspaceLimits(t *testing.T) {
	c, s := newClient(t)
	for _, body := range []string{
		`{`, `{}`, `{"name":"default"}`, `{"name":"other","hosts":null}`, `{"host":[]}`,
		`{"plugins":"cors"}`, `{"plugins":["none"]}`, `{"plugins":["cors","cors"]}`, `{"plugin":[]}`,
		`{"hosts":"example.com"}`, `{"hosts":["*"]}`, `{"hosts":["https://example.com"]}`,
	} {
		c.do("PUT", "/v1/workspaces/default", body, http.StatusUnprocessableEntity)
	}
	// A misspelled limit must not create a workspace without limit.
	c.do("POST", "/v1/workspaces", `{"name":"a","host":["example.com"]}`, http.StatusUnprocessableEntity)
	c.do("POST", "/v1/workspaces", `{"name":"a","hosts":["*"]}`, http.StatusUnprocessableEntity)
	c.do("POST", "/v1/workspaces", `{"name":"a","plugins":["none"]}`, http.StatusUnprocessableEntity)
	s.Close()
	c.do("PUT", "/v1/workspaces/default", `{"hosts":null}`, http.StatusInternalServerError)
}

func TestWorkspaceManager(t *testing.T) {
	admin, _ := newClient(t)
	const path = "/v1/workspaces/shop"
	admin.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.example.com"]}`, http.StatusCreated)
	admin.signIn("ada", `"first_name":"Ada","email":"ada@example.com"`)
	if saved := admin.do("PUT", path, `{"manager":"ada"}`, http.StatusOK); saved["manager"] != "ada" || saved["hosts"] == nil {
		t.Errorf("%v", saved)
	}

	// Who reads the workspace can write to the manager, without reading the accounts.
	viewer := admin.signIn("bob", `"roles":{"shop":"viewer"}`)
	profile, _ := viewer.do("GET", path, "", http.StatusOK)["manager_profile"].(map[string]any)
	if profile["email"] != "ada@example.com" || profile["first_name"] != "Ada" {
		t.Errorf("%v", profile)
	}
	viewer.do("GET", "/v1/users/ada", "", http.StatusForbidden)
	admin.signIn("eve", `"roles":{"shop":"editor"}`).do("PUT", path, `{"manager":"eve"}`, http.StatusForbidden)
	// To be the manager gives no right.
	admin.open("ada", goodPassword).do("GET", path, "", http.StatusNotFound)

	for _, body := range []string{`{"manager":"nobody"}`, `{"manager":""}`, `{"manager":["ada"]}`} {
		admin.do("PUT", path, body, http.StatusUnprocessableEntity)
	}
	admin.do("POST", "/v1/workspaces", `{"name":"bank","manager":"nobody"}`, http.StatusUnprocessableEntity)
	if saved := admin.do("PUT", path, `{"manager":null}`, http.StatusOK); saved["manager"] != nil || saved["manager_profile"] != nil {
		t.Errorf("%v", saved)
	}
}

func TestWorkspaceType(t *testing.T) {
	admin, _ := newClient(t)
	const path = "/v1/workspaces/shop"
	if created := admin.do("POST", "/v1/workspaces", `{"name":"shop","type":"production"}`, http.StatusCreated); created["type"] != "production" {
		t.Errorf("%v", created)
	}
	if created := admin.do("POST", "/v1/workspaces", `{"name":"bank"}`, http.StatusCreated); created["type"] != nil {
		t.Errorf("a type that nobody chose: %v", created)
	}
	editor := admin.signIn("ada", `"roles":{"shop":"editor"}`)
	if read := editor.do("GET", path, "", http.StatusOK); read["type"] != "production" {
		t.Errorf("an editor does not see the type: %v", read)
	}
	editor.do("PUT", path, `{"type":"non-production"}`, http.StatusForbidden)

	if saved := admin.do("PUT", path, `{"hosts":["shop.example.com"]}`, http.StatusOK); saved["type"] != "production" {
		t.Errorf("the type changed alone: %v", saved)
	}
	if saved := admin.do("PUT", path, `{"type":"non-production"}`, http.StatusOK); saved["type"] != "non-production" || saved["hosts"] == nil {
		t.Errorf("%v", saved)
	}
	for _, body := range []string{`{"type":"staging"}`, `{"type":""}`, `{"type":true}`} {
		admin.do("PUT", path, body, http.StatusUnprocessableEntity)
	}
	admin.do("POST", "/v1/workspaces", `{"name":"other","type":"staging"}`, http.StatusUnprocessableEntity)
	if saved := admin.do("PUT", path, `{"type":null}`, http.StatusOK); saved["type"] != nil {
		t.Errorf("%v", saved)
	}
}

func TestAuditKeepsTheFormerSettings(t *testing.T) {
	c, _ := newClient(t)
	c.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["former.test"]}`, http.StatusCreated)
	c.do("PUT", "/v1/workspaces/shop", `{"hosts":["new.test"]}`, http.StatusOK)
	entry := c.do("GET", "/v1/audit?workspace=shop", "", http.StatusOK)["items"].([]any)[0].(map[string]any)
	before, after := entry["before"].(map[string]any), entry["after"].(map[string]any)
	if fmt.Sprint(before["hosts"]) != "[former.test]" || fmt.Sprint(after["hosts"]) != "[new.test]" {
		t.Errorf("before %v, after %v", before["hosts"], after["hosts"])
	}
}
