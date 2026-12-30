package acmeserver_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-jose/go-jose/v4"
	"github.com/mholt/acmez/v3"
	"github.com/mholt/acmez/v3/acme"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/controlplane/acmeserver"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/pki"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

// place is a control plane with two services, orders and address, that may renew.
type place struct {
	*httptest.Server
	store *store.Store
	eab   map[string]acme.EAB
}

func open(t *testing.T) place {
	t.Helper()
	catalog, err := config.NewCatalog(api.Schemas)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.Context(), testdb.New(t), catalog, pki.SigningKeys{ed25519.NewKeyFromSeed(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	keys, err := keyring.Parse(keyring.Generate())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseKeys(t.Context(), keys); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateServerAuthority(t.Context(), "default", false); err != nil {
		t.Fatal(err)
	}
	p := place{httptest.NewTLSServer(acmeserver.New(s, slog.New(slog.DiscardHandler))), s, map[string]acme.EAB{}}
	t.Cleanup(p.Close)
	for name, host := range map[string]string{"orders": "orders.internal", "address": "192.0.2.7"} {
		p.serve(t, name, host)
		created, secret, err := s.CreateServerRenewal(t.Context(), "default", name)
		if err != nil {
			t.Fatal(err)
		}
		p.eab[name] = acme.EAB{KeyID: created.KeyID, MACKey: base64.RawURLEncoding.EncodeToString(secret)}
	}
	return p
}

func (p place) serve(t *testing.T, name, host string) {
	t.Helper()
	spec := json.RawMessage(`{"protocol":"https","host":"` + host + `"}`)
	if _, err := p.store.Put(t.Context(), config.Entity{Workspace: "default", Kind: config.KindService, Name: name, Spec: spec}); err != nil {
		t.Fatal(err)
	}
}

func newKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// The client of another project obtains a certificate, then renews it.
func TestObtain(t *testing.T) {
	p, ctx := open(t), t.Context()
	for name, host := range map[string]string{"orders": "orders.internal", "address": "192.0.2.7"} {
		client := acmez.Client{Client: &acme.Client{Directory: p.URL + acmeserver.Directory("default", name), HTTPClient: p.Client()}}
		account := acme.Account{PrivateKey: newKey(t), TermsOfServiceAgreed: true}
		if err := account.SetExternalAccountBinding(ctx, client.Client, p.eab[name]); err != nil {
			t.Fatal(err)
		}
		account, err := client.NewAccount(ctx, account)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.GetAccount(ctx, account); err != nil {
			t.Error(err)
		}
		var chain []acme.Certificate
		for range 2 {
			if chain, err = client.ObtainCertificateForSANs(ctx, account, newKey(t), []string{host}); err != nil {
				t.Fatal(err)
			}
		}
		first, rest := pem.Decode(chain[0].ChainPEM)
		leaf, err := x509.ParseCertificate(first.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(rest) {
			t.Fatal("the chain does not hold the authority")
		}
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: host}); err != nil {
			t.Error(err)
		}
	}
	list, err := p.store.ServerCertificates(ctx, "default")
	if err != nil || len(list) != 4 || list[0].CreatedBy != "acme" {
		t.Errorf("%+v, %v", list, err)
	}
}

// caller speaks ACME by hand, to say what a real client never says.
type caller struct {
	t     *testing.T
	place place
	base  string
	key   *ecdsa.PrivateKey
	// account is its address. The requests hold the public key without it.
	account string
	// change is applied to the headers of the next requests.
	change func(headers map[jose.HeaderKey]any)
}

func (p place) caller(t *testing.T, service string) *caller {
	t.Helper()
	return &caller{t: t, place: p, base: p.URL + acmeserver.Path + "default/" + service, key: newKey(t)}
}

func (c *caller) nonce() string {
	c.t.Helper()
	response, err := c.place.Client().Head(c.base + "/nonce")
	if err != nil {
		c.t.Fatal(err)
	}
	_ = response.Body.Close()
	return response.Header.Get("Replay-Nonce")
}

func sign(t *testing.T, algorithm jose.SignatureAlgorithm, key any, embed bool, headers map[jose.HeaderKey]any, payload string) string {
	t.Helper()
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: algorithm, Key: key}, &jose.SignerOptions{EmbedJWK: embed, ExtraHeaders: headers})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := signer.Sign([]byte(payload))
	if err != nil {
		t.Fatal(err)
	}
	return signed.FullSerialize()
}

// post returns the status with the type of the error, if any, and the document.
func (c *caller) post(path, payload string) (string, map[string]any) {
	c.t.Helper()
	headers := map[jose.HeaderKey]any{"nonce": c.nonce(), "url": c.base + path}
	if c.account != "" {
		headers["kid"] = c.account
	}
	if c.change != nil {
		c.change(headers)
	}
	return c.send(path, "application/jose+json", sign(c.t, jose.ES256, c.key, c.account == "", headers, payload))
}

func (c *caller) send(path, contentType, body string) (string, map[string]any) {
	c.t.Helper()
	response, err := c.place.Client().Post(c.base+path, contentType, strings.NewReader(body))
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	var document map[string]any
	_ = json.Unmarshal(content, &document)
	kind, _ := document["type"].(string)
	if location := response.Header.Get("Location"); location != "" {
		document["location"] = location
	}
	return strings.TrimSpace(response.Status[:3] + " " + strings.TrimPrefix(kind, "urn:ietf:params:acme:error:")), document
}

func (c *caller) expect(what, path, payload, want string) map[string]any {
	c.t.Helper()
	got, document := c.post(path, payload)
	if got != want {
		c.t.Errorf("%s: got %s, want %s: %v", what, got, want, document)
	}
	return document
}

// binding proves that the caller knows a secret, for the public key of another one or its own.
func (c *caller) binding(eab acme.EAB, key *ecdsa.PrivateKey, url string) string {
	c.t.Helper()
	secret, err := base64.RawURLEncoding.DecodeString(eab.MACKey)
	if err != nil {
		c.t.Fatal(err)
	}
	public, err := (&jose.JSONWebKey{Key: &key.PublicKey}).MarshalJSON()
	if err != nil {
		c.t.Fatal(err)
	}
	return `{"externalAccountBinding":` + sign(c.t, jose.HS256, secret, false, map[jose.HeaderKey]any{"kid": eab.KeyID, "url": url}, string(public)) + `}`
}

func (c *caller) register(eab acme.EAB) {
	c.t.Helper()
	c.account = c.expect("register", "/account", c.binding(eab, c.key, c.base+"/account"), "201")["location"].(string)
}

func TestAccounts(t *testing.T) {
	p := open(t)
	c, own := p.caller(t, "orders"), p.eab["orders"]
	address := c.base + "/account"
	c.expect("no secret", "/account", "{}", "403 externalAccountRequired")
	c.expect("not a document", "/account", "x", "400 malformed")
	c.expect("a binding that is not signed", "/account", `{"externalAccountBinding":{}}`, "400 malformed")
	c.expect("an unknown account", "/account", `{"onlyReturnExisting":true}`, "400 accountDoesNotExist")
	for what, binding := range map[string]string{
		"the secret of another service": c.binding(p.eab["address"], c.key, address),
		"a wrong secret":                c.binding(acme.EAB{KeyID: own.KeyID, MACKey: "AAAA" + strings.Repeat("A", 39)}, c.key, address),
		"the key of someone else":       c.binding(own, newKey(t), address),
		"another address":               c.binding(own, c.key, address+"/x"),
	} {
		c.expect(what, "/account", binding, "403 unauthorized")
	}
	c.register(own)
	account := c.account
	c.expect("its account", strings.TrimPrefix(account, c.base), "", "200")
	c.expect("the account of another", "/account/x", "", "400 accountDoesNotExist")
	c.expect("the end of an account", strings.TrimPrefix(account, c.base), `{"status":"deactivated"}`, "403 unauthorized")
	c.expect("a revocation", "/unsupported", "{}", "403 unauthorized")
	c.expect("an account that opens another", "/account", "{}", "400 malformed")
	c.account = ""
	if found := c.expect("again", "/account", `{"onlyReturnExisting":true}`, "200"); found["location"] != account {
		t.Errorf("got %v", found)
	}

	// The account of a service opens nothing in another one.
	other := p.caller(t, "address")
	other.key, other.account = c.key, account
	other.expect("another service", "/orders", "{}", "400 accountDoesNotExist")
	other.account = strings.Replace(account, "/orders/", "/address/", 1)
	other.expect("another service again", "/orders", "{}", "400 accountDoesNotExist")

	c.account = account
	if err := p.store.DeleteServerRenewal(t.Context(), "default", "orders"); err != nil {
		t.Fatal(err)
	}
	c.expect("a withdrawn secret", "/orders", "{}", "400 accountDoesNotExist")
}

func TestSignatures(t *testing.T) {
	p := open(t)
	c := p.caller(t, "orders")
	c.register(p.eab["orders"])
	nonce := c.nonce()
	c.change = func(h map[jose.HeaderKey]any) { h["nonce"] = nonce }
	c.expect("a new nonce", "/orders", "{}", "400 malformed")
	c.expect("the same one", "/orders", "{}", "400 badNonce")
	c.change = func(h map[jose.HeaderKey]any) { h["nonce"] = "x" }
	c.expect("an unknown nonce", "/orders", "{}", "400 badNonce")
	c.change = func(h map[jose.HeaderKey]any) { h["url"] = c.base + "/account" }
	c.expect("another address", "/orders", "{}", "403 unauthorized")
	c.change = nil
	key := c.key
	c.key = newKey(t)
	c.expect("another key", "/orders", "{}", "403 unauthorized")
	c.key = key

	for _, test := range []struct{ what, contentType, body, want string }{
		{"a type", "application/json", "{}", "415 malformed"},
		{"no signature", "application/jose+json", "{}", "400 malformed"},
		{"an algorithm", "application/jose+json", sign(t, jose.HS256, make([]byte, 32), false, nil, "{}"), "400 badSignatureAlgorithm"},
		{"a size", "application/jose+json", strings.Repeat("x", 65<<10), "413 malformed"},
	} {
		if got, _ := c.send("/orders", test.contentType, test.body); got != test.want {
			t.Errorf("%s: got %s, want %s", test.what, got, test.want)
		}
	}
	if got, _ := c.send("/unknown", "text/plain", ""); got != "404 malformed" {
		t.Errorf("got %s", got)
	}
}

func TestWithoutEncryptionKey(t *testing.T) {
	p := open(t)
	if err := p.store.UseKeys(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	answer := httptest.NewRecorder()
	acmeserver.New(p.store, slog.New(slog.NewTextHandler(&logs, nil))).ServeHTTP(answer, httptest.NewRequest(http.MethodGet, acmeserver.Directory("default", "orders"), nil))
	if answer.Code != http.StatusServiceUnavailable || logs.Len() > 0 {
		t.Errorf("got %d %s, and a stranger writes in the logs: %s", answer.Code, answer.Body, &logs)
	}
}

func finalize(t *testing.T, names ...string) string {
	t.Helper()
	request, err := acmez.NewCSR(newKey(t), names)
	if err != nil {
		t.Fatal(err)
	}
	return `{"csr":"` + base64.RawURLEncoding.EncodeToString(request.Raw) + `"}`
}

func TestOrders(t *testing.T) {
	p := open(t)
	c := p.caller(t, "orders")
	c.register(p.eab["orders"])
	const wanted = `{"identifiers":[{"type":"dns","value":"orders.internal"}]}`
	for what, identifiers := range map[string]string{
		"another host": `{"type":"dns","value":"other.internal"}`,
		"two hosts":    `{"type":"dns","value":"orders.internal"},{"type":"dns","value":"other.internal"}`,
		"a wildcard":   `{"type":"dns","value":"*.internal"}`,
		"an address":   `{"type":"ip","value":"orders.internal"}`,
	} {
		c.expect(what, "/orders", `{"identifiers":[`+identifiers+`]}`, "403 rejectedIdentifier")
	}
	begin := func() string {
		return strings.TrimPrefix(c.expect("an order", "/orders", wanted, "201")["location"].(string), c.base)
	}
	order := begin()
	if got := c.expect("the order", order, "", "200"); got["status"] != "ready" || got["certificate"] != nil {
		t.Errorf("got %v", got)
	}
	c.expect("a certificate before the end", order+"/certificate", "", "404 malformed")
	for path, payload := range map[string]string{"": "", "/authorization": "", "/finalize": "{}", "/certificate": ""} {
		c.expect("an unknown order", "/orders/x"+path, payload, "404 malformed")
	}
	c.expect("no request", order+"/finalize", "x", "400 malformed")
	c.expect("a wrong request", order+"/finalize", `{"csr":"AAAA"}`, "400 badCSR")
	c.expect("another name", order+"/finalize", finalize(t, "orders.internal", "192.0.2.7"), "400 badCSR")
	if got := c.expect("the end", order+"/finalize", finalize(t, "orders.internal"), "200"); got["status"] != "valid" {
		t.Errorf("got %v", got)
	}
	c.expect("the end again", order+"/finalize", finalize(t, "orders.internal"), "200")
	if list, err := p.store.ServerCertificates(t.Context(), "default"); err != nil || len(list) != 1 {
		t.Errorf("one order gave %+v, %v", list, err)
	}
	if list, err := p.store.ServerRenewals(t.Context(), "default"); err != nil || list[1].LastUsedAt == nil || list[0].LastUsedAt != nil {
		t.Errorf("%+v, %v", list, err)
	}

	order = begin()
	p.serve(t, "orders", "new.internal")
	c.expect("an order for the previous host", order+"/finalize", finalize(t, "orders.internal"), "403 orderNotReady")
	p.serve(t, "orders", "orders.internal")
	if err := p.store.DeleteServerAuthority(t.Context(), "default"); err != nil {
		t.Fatal(err)
	}
	c.expect("without authority", order+"/finalize", finalize(t, "orders.internal"), "404 malformed")
}

func TestTooManyOrders(t *testing.T) {
	p := open(t)
	c := p.caller(t, "orders")
	c.register(p.eab["orders"])
	account := store.RenewalAccount{Workspace: "default", Service: "orders", Thumbprint: c.account[strings.LastIndex(c.account, "/")+1:]}
	for range 50 { // a mistake in the configuration of the client, once corrected, must not count
		if _, err := p.store.CreateRenewalOrder(t.Context(), account, "other.internal"); !errors.Is(err, store.ErrOtherHost) {
			t.Fatalf("got %v", err)
		}
	}
	results := make(chan error)
	for range 60 {
		go func() {
			_, err := p.store.CreateRenewalOrder(t.Context(), account, "orders.internal")
			results <- err
		}()
	}
	accepted := 0
	for range 60 {
		if err := <-results; err == nil {
			accepted++
		} else if !errors.Is(err, store.ErrTooManyOrders) {
			t.Error(err)
		}
	}
	if accepted != 50 {
		t.Errorf("%d orders at the same time were accepted", accepted)
	}
	c.expect("one more", "/orders", `{"identifiers":[{"type":"dns","value":"orders.internal"}]}`, "429 rateLimited")
}

// broken fails like a database that is down, after the nonce.
type broken struct {
	acmeserver.Store
	nonce, account, secret, order bool
}

var errBroken = errors.New("broken")

func (b broken) NewRenewalNonce() (string, error) {
	if b.nonce {
		return "", errBroken
	}
	return b.Store.NewRenewalNonce()
}

func (b broken) RenewalAccountKey(ctx context.Context, a store.RenewalAccount) ([]byte, error) {
	if b.account {
		return nil, errBroken
	}
	return b.Store.RenewalAccountKey(ctx, a)
}

func (b broken) RenewalSecret(ctx context.Context, workspace, service, keyID string) ([]byte, error) {
	if b.secret {
		return nil, errBroken
	}
	return b.Store.RenewalSecret(ctx, workspace, service, keyID)
}

func (b broken) CreateRenewalOrder(ctx context.Context, a store.RenewalAccount, host string) (store.RenewalOrder, error) {
	if b.order {
		return store.RenewalOrder{}, errBroken
	}
	return b.Store.CreateRenewalOrder(ctx, a, host)
}

func TestTheStoreIsNeeded(t *testing.T) {
	p := open(t)
	known := p.caller(t, "orders")
	known.register(p.eab["orders"])
	var logs bytes.Buffer
	call := func(b broken, path, account, payload string) {
		t.Helper()
		b.Store = p.store
		c := *known
		c.account = account
		headers := map[jose.HeaderKey]any{"nonce": c.nonce(), "url": c.base + path}
		if account != "" {
			headers["kid"] = account
		}
		body := sign(t, jose.ES256, c.key, account == "", headers, payload)
		request := httptest.NewRequest(http.MethodPost, c.base+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/jose+json")
		answer := httptest.NewRecorder()
		acmeserver.New(b, slog.New(slog.NewTextHandler(&logs, nil))).ServeHTTP(answer, request)
		if answer.Code != http.StatusInternalServerError || !strings.Contains(answer.Body.String(), "serverInternal") || strings.Contains(answer.Body.String(), "broken") {
			t.Errorf("%s: got %d %s", path, answer.Code, answer.Body)
		}
	}
	call(broken{nonce: true}, "/orders", known.account, "{}")
	call(broken{account: true}, "/orders", known.account, "{}")
	call(broken{account: true}, "/account", "", "{}")
	call(broken{order: true}, "/orders", known.account, `{"identifiers":[{"type":"dns","value":"orders.internal"}]}`)
	binding := known.binding(p.eab["orders"], known.key, known.base+"/account")
	if err := p.store.DeleteServerRenewal(t.Context(), "default", "orders"); err != nil {
		t.Fatal(err)
	}
	call(broken{secret: true}, "/account", "", binding)
	if !strings.Contains(logs.String(), "broken") {
		t.Error("the logs do not say why")
	}
}
