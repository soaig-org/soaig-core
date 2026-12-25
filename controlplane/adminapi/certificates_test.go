package adminapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

const onThisMachine = "http://localhost:8001"

func upload(certificate, key string) string {
	body, _ := json.Marshal(map[string]string{"certificate": certificate, "private_key": key})
	return string(body)
}

// withKeys gives an encryption key to the store.
func withKeys(t *testing.T, s *store.Store) {
	t.Helper()
	keys, err := keyring.Parse(keyring.Generate())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseKeys(t.Context(), keys); err != nil {
		t.Fatal(err)
	}
}

func TestCertificates(t *testing.T) {
	c, s := newClient(t)
	const list, item = "/v1/workspaces/shop/certificates", onThisMachine + "/v1/workspaces/shop/certificates/main"
	c.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.test","*.shop.test"]}`, http.StatusCreated)
	certificate, key := testcert.New(t, time.Now().AddDate(0, 1, 0), "shop.test", "other.test")

	if answer := c.do("GET", list, "", http.StatusOK); answer["available"] != false {
		t.Errorf("got %v", answer)
	}
	if code := c.code(c.do("PUT", item, upload(certificate, key), http.StatusConflict)); code != "no_encryption_key" {
		t.Errorf("got %s", code)
	}
	withKeys(t, s)

	saved := c.do("PUT", item, upload(certificate, key), http.StatusOK)
	if fmt.Sprintf("%v %v %v %v", saved["hosts"], saved["names"], saved["issuer"], saved["readable"]) != "[shop.test] [shop.test other.test] Test CA true" {
		t.Errorf("got %v", saved)
	}
	answer := c.do("GET", list, "", http.StatusOK)
	if got := names(answer); answer["available"] != true || len(got) != 1 || got[0] != "main" {
		t.Errorf("got %v", answer)
	}
	if content := fmt.Sprint(saved, answer, c.do("GET", "/v1/audit", "", http.StatusOK)); strings.Contains(content, "PRIVATE") {
		t.Error("the private key is shown")
	}

	c.do("DELETE", item, "", http.StatusNoContent)
	c.do("DELETE", item, "", http.StatusNotFound)
	c.do("GET", "/v1/workspaces/none/certificates", "", http.StatusNotFound)
	c.do("PUT", onThisMachine+"/v1/workspaces/none/certificates/main", upload(certificate, key), http.StatusNotFound)
	c.do("DELETE", "/v1/workspaces/none/certificates/main", "", http.StatusNotFound)
}

func TestWrongCertificates(t *testing.T) {
	c, s := newClient(t)
	withKeys(t, s)
	c.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.test"]}`, http.StatusCreated)
	later := time.Now().AddDate(0, 1, 0)
	certificate, key := testcert.New(t, later, "shop.test")
	other, otherKey := testcert.New(t, later, "other.test")
	expired, expiredKey := testcert.New(t, time.Now().Add(-time.Hour), "shop.test")
	for name, test := range map[string]struct {
		path, body string
		field      any
		message    string
	}{
		"name":         {"shop/certificates/a%20b", upload(certificate, key), "name", "valid name"},
		"unknown":      {"shop/certificates/main", `{"chain":""}`, nil, "unknown field"},
		"no text":      {"shop/certificates/main", upload("", key), "certificate", "in PEM"},
		"expired":      {"shop/certificates/main", upload(expired, expiredKey), "certificate", "expired"},
		"other host":   {"shop/certificates/main", upload(other, otherKey), "certificate", "names no host"},
		"every host":   {"default/certificates/main", upload(certificate, key), "certificate", "workspace with hosts"},
		"other key":    {"shop/certificates/main", upload(certificate, otherKey), "private_key", "is not the one"},
		"missing key":  {"shop/certificates/main", upload(certificate, ""), "private_key", "in PEM"},
		"not a string": {"shop/certificates/main", `{"certificate":1}`, nil, "cannot unmarshal"},
	} {
		answer := c.do("PUT", onThisMachine+"/v1/workspaces/"+test.path, test.body, http.StatusUnprocessableEntity)
		problem := answer["error"].(map[string]any)["problems"].([]any)[0].(map[string]any)
		if problem["path"] != test.field || !strings.Contains(problem["message"].(string), test.message) {
			t.Errorf("%s: got %v", name, problem)
		}
	}
}

// A private key is refused when it seems to have crossed a network in clear.
func TestClearText(t *testing.T) {
	h := newHandler(t, fakeStore{}, nil, adminapi.Addresses{TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}})
	for name, test := range map[string]struct {
		peer, host, scheme string
		accepted           bool
	}{
		"network":              {"192.0.2.1:1234", "soaig.test", "", false},
		"claimed HTTPS":        {"192.0.2.1:1234", "soaig.test", "https", false},
		"proxy with HTTPS":     {"10.0.0.1:1234", "soaig.test", "HTTPS", true},
		"proxy in clear":       {"10.0.0.1:1234", "localhost", "http", false},
		"proxy says nothing":   {"10.0.0.1:1234", "soaig.test", "", false},
		"same machine":         {"127.0.0.1:1234", "soaig.test", "", true},
		"same machine, IPv6":   {"[::1]:1234", "soaig.test", "", true},
		"published port":       {"172.17.0.1:1234", "localhost:8001", "", true},
		"published port, IPv4": {"172.17.0.1:1234", "127.0.0.1:8001", "", true},
		"published port, IPv6": {"172.17.0.1:1234", "[::1]:8001", "", true},
		"IPv6, usual port":     {"172.17.0.1:1234", "[::1]", "", true},
	} {
		request := httptest.NewRequest("PUT", "/v1/workspaces/shop/certificates/a%20b", strings.NewReader("{}"))
		request.RemoteAddr, request.Host = test.peer, test.host
		request.Header.Set("Authorization", "Bearer "+token)
		if test.scheme != "" {
			request.Header.Set("X-Forwarded-Proto", test.scheme)
		}
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		if refused := strings.Contains(response.Body.String(), "clear_text"); refused == test.accepted {
			t.Errorf("%s: got %d %s", name, response.Code, response.Body)
		}
	}
}

// keptCertificates is a store whose certificates cannot be read nor saved.
type keptCertificates struct {
	fakeStore
	listError error
}

func (k keptCertificates) Certificates(context.Context, string) ([]store.Certificate, error) {
	return nil, k.listError
}

func (keptCertificates) AutomaticCertificates(context.Context, string) ([]store.AutomaticCertificate, error) {
	return nil, errors.New("broken")
}

func (keptCertificates) DeleteCertificate(context.Context, string, string) error {
	return errors.New("broken")
}

func TestCertificatesWithoutDatabase(t *testing.T) {
	for _, err := range []error{nil, errors.New("broken")} {
		c := client{t: t, handler: handler(t, keptCertificates{listError: err}, nil)}
		c.do("GET", "/v1/workspaces/shop/certificates", "", http.StatusInternalServerError)
	}
	c := client{t: t, handler: handler(t, keptCertificates{}, nil)}
	c.do("DELETE", "/v1/workspaces/shop/certificates/main", "", http.StatusInternalServerError)
}

func TestAutomaticCertificates(t *testing.T) {
	c, s := newClient(t)
	const shop, list = "/v1/workspaces/shop", "/v1/workspaces/shop/certificates"
	c.do("POST", "/v1/workspaces", `{"name":"shop","hosts":["shop.test"]}`, http.StatusCreated)
	for _, test := range []struct{ method, path, body string }{
		{"PUT", shop, `{"automatic_certificates":true}`},
		{"POST", "/v1/workspaces", `{"name":"bank","hosts":["bank.test"],"automatic_certificates":true}`},
	} {
		if code := c.code(c.do(test.method, test.path, test.body, http.StatusConflict)); code != "no_encryption_key" {
			t.Errorf("%s: got %s", test.method, code)
		}
	}
	withKeys(t, s)
	for _, test := range []struct{ method, path, body string }{
		{"PUT", "/v1/workspaces/default", `{"automatic_certificates":true}`},
		{"PUT", shop, `{"hosts":["*.shop.test"],"automatic_certificates":true}`},
		{"POST", "/v1/workspaces", `{"name":"bank","automatic_certificates":true}`},
	} {
		c.do(test.method, test.path, test.body, http.StatusUnprocessableEntity)
	}
	c.do("PUT", "/v1/workspaces/none", `{"automatic_certificates":true}`, http.StatusNotFound)

	if saved := c.do("PUT", shop, `{"automatic_certificates":true}`, http.StatusOK); saved["automatic_certificates"] != true || fmt.Sprint(saved["hosts"]) != "[shop.test]" {
		t.Errorf("got %v", saved)
	}
	if _, err := s.PlanCertificates(t.Context(), "https://authority.test/"); err != nil {
		t.Fatal(err)
	}
	if err := s.PostponeCertificate(t.Context(), "shop.test", "refused", time.Now()); err != nil {
		t.Fatal(err)
	}
	answer := c.do("GET", list, "", http.StatusOK)
	automatic := answer["automatic"].([]any)
	if len(automatic) != 1 || automatic[0].(map[string]any)["host"] != "shop.test" || automatic[0].(map[string]any)["problem"] != "refused" {
		t.Errorf("got %v", answer)
	}
	if saved := c.do("PUT", shop, `{"manager":null}`, http.StatusOK); saved["automatic_certificates"] != true {
		t.Errorf("another setting turns it off: %v", saved)
	}
	if saved := c.do("PUT", shop, `{"automatic_certificates":false}`, http.StatusOK); saved["automatic_certificates"] != false {
		t.Errorf("got %v", saved)
	}
}
