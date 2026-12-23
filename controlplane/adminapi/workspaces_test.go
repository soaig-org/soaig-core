package adminapi_test

import (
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

func TestInvalidWorkspaceHosts(t *testing.T) {
	c, s := newClient(t)
	for _, body := range []string{
		`{`, `{}`, `{"name":"default"}`, `{"name":"other","hosts":null}`, `{"host":[]}`,
		`{"hosts":"example.com"}`, `{"hosts":["*"]}`, `{"hosts":["https://example.com"]}`,
	} {
		c.do("PUT", "/v1/workspaces/default", body, http.StatusUnprocessableEntity)
	}
	// A misspelled limit must not create a workspace without limit.
	c.do("POST", "/v1/workspaces", `{"name":"a","host":["example.com"]}`, http.StatusUnprocessableEntity)
	c.do("POST", "/v1/workspaces", `{"name":"a","hosts":["*"]}`, http.StatusUnprocessableEntity)
	s.Close()
	c.do("PUT", "/v1/workspaces/default", `{"hosts":null}`, http.StatusInternalServerError)
}
