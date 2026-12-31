package adminapi_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

func TestIssueServerCertificates(t *testing.T) {
	admin, s := newClient(t)
	const shop = onThisMachine + "/v1/workspaces/shop"
	const authority, list = shop + "/server-authority", shop + "/server-certificates"
	admin.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.test"]}`, http.StatusCreated)
	editor, viewer := admin.signIn("eve", `"roles":{"shop":"editor"}`), admin.signIn("vic", `"roles":{"shop":"viewer"}`)
	expect := func(want string, answer map[string]any) {
		t.Helper()
		if code := admin.code(answer); code != want {
			t.Errorf("got %s, want %s", code, want)
		}
	}
	if answer := viewer.do("GET", list, "", http.StatusOK); answer["available"] != false || answer["authority"] != nil || answer["used"] != false {
		t.Errorf("got %v", answer)
	}
	expect("no_encryption_key", admin.do("POST", authority, "{}", http.StatusConflict))
	withKeys(t, s)
	editor.do("POST", authority, "{}", http.StatusForbidden)
	admin.do("POST", authority, "[]", http.StatusUnprocessableEntity)
	created := admin.do("POST", authority, "{}", http.StatusCreated)
	expect("already_exists", admin.do("POST", authority, "{}", http.StatusConflict))
	editor.do("POST", shop+"/services", `{"name":"orders","protocol":"https","host":"orders.internal","workspace_authority":true}`, http.StatusCreated)

	viewer.do("POST", list, `{"service":"orders"}`, http.StatusForbidden)
	issued := editor.do("POST", list, `{"service":"orders"}`, http.StatusCreated)
	pair, err := tls.X509KeyPair([]byte(issued["certificate"].(string)), []byte(issued["private_key"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	const renewals = shop + "/server-renewals"
	viewer.do("POST", renewals, `{"service":"orders"}`, http.StatusForbidden)
	given := editor.do("POST", renewals, `{"service":"orders"}`, http.StatusCreated)
	if given["directory"] != "/acme/shop/orders/directory" || len(given["secret"].(string)) != 43 {
		t.Errorf("got %v", given)
	}
	expect("already_exists", editor.do("POST", renewals, `{"service":"orders"}`, http.StatusConflict))
	expect("clear_text", editor.do("POST", "http://soaig.test/v1/workspaces/shop/server-renewals", `{"service":"orders"}`, http.StatusForbidden))
	for _, body := range []string{"[]", "{}"} {
		editor.do("POST", renewals, body, http.StatusUnprocessableEntity)
	}
	if answer := viewer.do("GET", list, "", http.StatusOK); len(answer["renewals"].([]any)) != 1 {
		t.Errorf("got %v", answer)
	}
	viewer.do("DELETE", renewals+"/orders", "", http.StatusForbidden)
	editor.do("DELETE", renewals+"/orders", "", http.StatusNoContent)
	editor.do("DELETE", renewals+"/orders", "", http.StatusNotFound)

	if days := time.Until(pair.Leaf.NotAfter).Hours() / 24; days < 364 || pair.Leaf.VerifyHostname("orders.internal") != nil {
		t.Errorf("it lives for %f days, for %v", days, pair.Leaf.DNSNames)
	}
	if answer := viewer.do("GET", list, "", http.StatusOK); answer["used"] != true || len(answer["items"].([]any)) != 1 || answer["authority"].(map[string]any)["certificate"] != created["certificate"] {
		t.Errorf("got %v", answer)
	}
	for _, body := range []string{"[]", "{}", `{"service":"/"}`, `{"service":"orders","days":366}`, `{"service":"orders","request":"x"}`} {
		editor.do("POST", list, body, http.StatusUnprocessableEntity)
	}
	editor.do("POST", list, `{"service":"other"}`, http.StatusNotFound)
	expect("clear_text", editor.do("POST", "http://soaig.test/v1/workspaces/shop/server-certificates", `{"service":"orders"}`, http.StatusForbidden))

	revoked := list + "/" + issued["serial"].(string)
	viewer.do("DELETE", revoked, "", http.StatusForbidden)
	editor.do("DELETE", revoked, "", http.StatusNoContent)
	editor.do("DELETE", revoked, "", http.StatusNotFound)

	admin.do("DELETE", authority+"/former", "", http.StatusNotFound)
	admin.do("POST", authority, `{"replace":true}`, http.StatusCreated)
	if answer := viewer.do("GET", list, "", http.StatusOK); answer["former"].(map[string]any)["certificate"] != created["certificate"] {
		t.Errorf("got %v", answer)
	}
	expect("former_authority", admin.do("POST", authority, `{"replace":true}`, http.StatusConflict))
	editor.do("DELETE", authority+"/former", "", http.StatusForbidden)
	admin.do("DELETE", authority+"/former", "", http.StatusNoContent)
	expect("in_use", admin.do("DELETE", authority, "", http.StatusConflict))
	editor.do("DELETE", shop+"/services/orders", "", http.StatusNoContent)
	admin.do("DELETE", authority, "", http.StatusNoContent)
	admin.do("GET", "/v1/workspaces/none/server-certificates", "", http.StatusNotFound)
}

func (f fakeStore) ServerAuthorities(context.Context, string) (store.ServerAuthorities, error) {
	return store.ServerAuthorities{}, f.certificatesError
}

func (f fakeStore) ServerCertificates(context.Context, string) ([]store.ServerCertificate, error) {
	return nil, f.listError
}

func (f fakeStore) ServerRenewals(context.Context, string) ([]store.ServerRenewal, error) {
	return nil, f.monthsError
}

func TestServerCertificatesNeedTheStore(t *testing.T) {
	broken := errors.New("broken")
	for _, s := range []fakeStore{{certificatesError: broken}, {listError: broken}, {monthsError: broken}} {
		client{t: t, handler: handler(t, s, nil)}.do("GET", onThisMachine+"/v1/workspaces/default/server-certificates", "", http.StatusInternalServerError)
	}
}
