package adminapi_test

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
)

func TestIssueClientCertificates(t *testing.T) {
	admin, s := newClient(t)
	const shop = onThisMachine + "/v1/workspaces/shop"
	const authority, list = shop + "/client-authority", shop + "/client-certificates"
	admin.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.test"]}`, http.StatusCreated)
	editor, viewer := admin.signIn("eve", `"roles":{"shop":"editor"}`), admin.signIn("vic", `"roles":{"shop":"viewer"}`)

	if answer := viewer.do("GET", list, "", http.StatusOK); answer["available"] != false || answer["authority"] != nil {
		t.Errorf("got %v", answer)
	}
	if code := admin.code(admin.do("POST", authority, "{}", http.StatusConflict)); code != "no_encryption_key" {
		t.Errorf("got %s", code)
	}
	withKeys(t, s)
	editor.do("POST", authority, "{}", http.StatusForbidden)
	admin.do("POST", authority, "[]", http.StatusUnprocessableEntity)
	created := admin.do("POST", authority, "{}", http.StatusCreated)
	if code := admin.code(admin.do("POST", authority, "{}", http.StatusConflict)); code != "already_exists" {
		t.Errorf("got %s", code)
	}

	viewer.do("POST", list, `{"name":"partner"}`, http.StatusForbidden)
	issued := editor.do("POST", list, `{"name":"partner"}`, http.StatusCreated)
	pair, err := tls.X509KeyPair([]byte(issued["certificate"].(string)), []byte(issued["private_key"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	if days := time.Until(pair.Leaf.NotAfter).Hours() / 24; days < 89 || days > 90 {
		t.Errorf("it lives for %f days", days)
	}
	if answer := viewer.do("GET", list, "", http.StatusOK); fmt.Sprint(names(answer)) != "[partner]" || answer["authority"].(map[string]any)["certificate"] != created["certificate"] {
		t.Errorf("got %v", answer)
	}

	admin.do("PUT", shop, "{"+authorities(created["certificate"].(string))+"}", http.StatusOK)
	if code := admin.code(admin.do("DELETE", authority, "", http.StatusConflict)); code != "in_use" {
		t.Errorf("got %s", code)
	}
	revoked := list + "/" + issued["serial"].(string)
	viewer.do("DELETE", revoked, "", http.StatusForbidden)
	editor.do("DELETE", revoked, "", http.StatusNoContent)
	editor.do("DELETE", revoked, "", http.StatusNotFound)
	if replaced := admin.do("POST", authority, `{"replace":true}`, http.StatusCreated); replaced["used"] != true {
		t.Errorf("got %v", replaced)
	}
	if got := message(admin.do("PUT", shop, "{"+authorities(created["certificate"].(string))+"}", http.StatusUnprocessableEntity)); !strings.Contains(got, "was replaced or deleted") {
		t.Errorf("got %s", got)
	}
	admin.do("PUT", shop, `{"client_authorities":null}`, http.StatusOK)
	editor.do("DELETE", authority, "", http.StatusForbidden)
	admin.do("DELETE", authority, "", http.StatusNoContent)
	editor.do("POST", list, `{"name":"partner"}`, http.StatusNotFound)
	admin.do("GET", "/v1/workspaces/none/client-certificates", "", http.StatusNotFound)
}

func TestClientsKeepTheirKey(t *testing.T) {
	c, s := newClient(t)
	withKeys(t, s)
	const path = "/v1/workspaces/default/client-certificates"
	c.do("POST", "/v1/workspaces/default/client-authority", "{}", http.StatusCreated)
	_, private := certificates.NewKeyPair()
	block, _ := pem.Decode([]byte(private))
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"name": "a", "days": 1, "request": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}))})
	issued := c.do("POST", path, string(body), http.StatusCreated)
	if _, shown := issued["private_key"]; shown {
		t.Error("the control plane made a key that the client did not ask for")
	}
	if _, err := tls.X509KeyPair([]byte(issued["certificate"].(string)), []byte(private)); err != nil {
		t.Error(err)
	}
	if code := c.code(c.do("POST", "http://soaig.test"+path, `{"name":"a"}`, http.StatusForbidden)); code != "clear_text" {
		t.Errorf("got %s", code)
	}
	for _, body := range []string{"[]", "{}", `{"name":"/"}`, `{"name":"a","days":0}`, `{"name":"a","days":366}`, `{"name":"a","request":"x"}`} {
		c.do("POST", onThisMachine+path, body, http.StatusUnprocessableEntity)
	}
}

func (f fakeStore) ClientAuthority(context.Context, string) (*store.ClientAuthority, error) {
	return nil, f.certificatesError
}

func (f fakeStore) ClientCertificates(context.Context, string) ([]store.ClientCertificate, error) {
	return nil, f.listError
}

func (f fakeStore) IssueClientCertificate(context.Context, string, store.WantedClientCertificate) (store.ClientCertificate, string, error) {
	return store.ClientCertificate{}, "", store.ErrUnreadableAuthority
}

func TestClientCertificatesNeedTheStore(t *testing.T) {
	const path = onThisMachine + "/v1/workspaces/default/client-certificates"
	broken := errors.New("broken")
	for _, s := range []fakeStore{{certificatesError: broken}, {listError: broken}} {
		client{t: t, handler: handler(t, s, nil)}.do("GET", path, "", http.StatusInternalServerError)
	}
	c := client{t: t, handler: handler(t, fakeStore{}, nil)}
	if code := c.code(c.do("POST", path, `{"name":"a"}`, http.StatusConflict)); code != "unreadable_authority" {
		t.Errorf("got %s", code)
	}
}
