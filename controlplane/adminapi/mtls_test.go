package adminapi_test

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/testcert"
)

func authorities(content string) string {
	quoted, _ := json.Marshal(content)
	return `"client_authorities":` + string(quoted)
}

func message(answer map[string]any) string {
	return fmt.Sprint(answer["error"].(map[string]any)["problems"])
}

func TestClientAuthorities(t *testing.T) {
	c, _ := newClient(t)
	const shop = "/v1/workspaces/shop"
	root := testcert.NewAuthority(t, "Root", nil).PEM
	c.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.test"]}`, http.StatusCreated)
	c.do("PUT", shop+"/services/a", `{"name":"a","host":"a.test"}`, http.StatusOK)

	saved := c.do("PUT", shop, "{"+authorities("# ours\n"+root)+"}", http.StatusOK)
	if saved["client_authorities"] != root || fmt.Sprint(saved["hosts"]) != "[shop.test]" {
		t.Errorf("got %v", saved)
	}
	for _, test := range []struct{ method, path, body, want string }{
		{"PUT", shop, `{"client_authorities":1}`, "must be certificates in PEM"},
		{"PUT", shop, "{" + authorities("x") + "}", "certificates of authorities"},
		// Without hosts, the gateways would not know which certificate to ask.
		{"PUT", shop, `{"hosts":null}`, "needs a workspace with a list of hosts"},
		{"PUT", "/v1/workspaces/default", "{" + authorities(root) + "}", "needs a workspace with a list of hosts"},
		{"POST", "/v1/workspaces", `{"name":"bank",` + authorities(root) + "}", "needs a workspace with a list of hosts"},
	} {
		if got := message(c.do(test.method, test.path, test.body, http.StatusUnprocessableEntity)); !strings.Contains(got, test.want) {
			t.Errorf("%s %s: got %s", test.method, test.body, got)
		}
	}
	c.do("PUT", "/v1/workspaces/none", "{"+authorities(root)+"}", http.StatusNotFound)
	if saved := c.do("PUT", shop, `{"hosts":null,"client_authorities":null}`, http.StatusOK); saved["client_authorities"] != nil {
		t.Errorf("got %v", saved)
	}
	created := c.do("POST", "/v1/workspaces", `{"name":"bank","hosts":["bank.test"],`+authorities("# ours\n"+root)+"}", http.StatusCreated)
	if created["client_authorities"] != root {
		t.Errorf("got %v", created)
	}
}

func TestClientCertificates(t *testing.T) {
	c, s := newClient(t)
	withKeys(t, s)
	const service = "/v1/workspaces/default/services/a"
	const item = onThisMachine + "/v1/workspaces/default/certificates/partner"
	root, later := testcert.NewAuthority(t, "Root", nil), time.Now().AddDate(0, 1, 0)
	client, key := root.Issue(t, later, "gateway", x509.ExtKeyUsageClientAuth)
	server, serverKey := root.Issue(t, later, "gateway", x509.ExtKeyUsageServerAuth)
	document := func(certificate, key, purpose string) string {
		body, _ := json.Marshal(map[string]string{"certificate": certificate, "private_key": key, "purpose": purpose})
		return string(body)
	}
	for _, test := range []struct{ body, want string }{
		{document(client, key, "other"), "must be server or client"},
		{document("x", key, "client"), "in PEM"},
		{document(server, serverKey, "client"), "is not for a client"},
		{document(client, key, "server"), "workspace with hosts"},
	} {
		if got := message(c.do("PUT", item, test.body, http.StatusUnprocessableEntity)); !strings.Contains(got, test.want) {
			t.Errorf("%s: got %s", test.want, got)
		}
	}
	saved := c.do("PUT", item, document(client, key, "client"), http.StatusOK)
	if saved["purpose"] != "client" || fmt.Sprint(saved["hosts"]) != "[]" || saved["readable"] != true {
		t.Errorf("got %v", saved)
	}

	c.do("PUT", service, `{"name":"a","host":"a.test","protocol":"https","client_certificate":"partner"}`, http.StatusOK)
	if code := c.code(c.do("DELETE", item, "", http.StatusConflict)); code != "in_use" {
		t.Errorf("got %s", code)
	}
	c.do("PUT", item, document(client, key, "client"), http.StatusOK)
	c.do("DELETE", service, "", http.StatusNoContent)
	c.do("DELETE", item, "", http.StatusNoContent)
}
