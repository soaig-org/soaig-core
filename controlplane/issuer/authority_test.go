package issuer_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// authority is the smallest server that speaks ACME: one order at a time, and the
// signatures of the client are not checked. tests/acme.sh uses a real one.
type authority struct {
	*httptest.Server
	t *testing.T

	mu sync.Mutex
	// refusal is the problem of the next orders, if any.
	refusal string
	// window begins the renewal that the authority advises. Zero without advice.
	window time.Time
	// answer is what the gateway of every host says to the control plane.
	answer func(token string) string

	accounts, orders int
	replaced         string
	host             string
	chain            []byte
	key              *ecdsa.PrivateKey
}

func newAuthority(t *testing.T) *authority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := &authority{t: t, key: key}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /directory", a.directory)
	mux.HandleFunc("HEAD /nonce", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /account", a.account)
	mux.HandleFunc("POST /order", a.order)
	mux.HandleFunc("POST /order/1", func(w http.ResponseWriter, _ *http.Request) { a.describeOrder(w, http.StatusOK) })
	mux.HandleFunc("POST /authorization", a.authorization)
	mux.HandleFunc("POST /challenge", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, a.challenge())
	})
	mux.HandleFunc("POST /finalize", a.finalize)
	mux.HandleFunc("POST /certificate", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/pem-certificate-chain")
		_, _ = w.Write(a.chain)
	})
	mux.HandleFunc("GET /renewal/{id}", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, http.StatusOK, map[string]any{"suggestedWindow": map[string]time.Time{"start": a.window, "end": a.window.Add(time.Minute)}})
	})
	a.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("Replay-Nonce", "nonce")
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(a.Close)
	return a
}

// client reaches the authority, and the gateways in place of every host.
func (a *authority) client() *http.Client {
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, a.answer(strings.TrimPrefix(r.URL.Path, "/.well-known/acme-challenge/")))
	}))
	a.t.Cleanup(gateway.Close)
	client := a.Client()
	transport := client.Transport.(*http.Transport)
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		switch address {
		case "unknown.test:80":
			return nil, &net.DNSError{Name: "unknown.test", IsNotFound: true}
		case "far.test:80":
			return nil, io.ErrUnexpectedEOF
		}
		if strings.HasSuffix(address, ":80") {
			address = gateway.Listener.Addr().String()
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return client
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// payload reads what the client signed.
func (a *authority) payload(r *http.Request, into any) {
	var signed struct{ Payload string }
	err := json.NewDecoder(r.Body).Decode(&signed)
	content, _ := base64.RawURLEncoding.DecodeString(signed.Payload)
	if err == nil {
		err = json.Unmarshal(content, into)
	}
	if err != nil {
		a.t.Error(err)
	}
}

func (a *authority) directory(w http.ResponseWriter, _ *http.Request) {
	document := map[string]string{"newNonce": a.URL + "/nonce", "newAccount": a.URL + "/account", "newOrder": a.URL + "/order"}
	if !a.window.IsZero() {
		document["renewalInfo"] = a.URL + "/renewal"
	}
	reply(w, http.StatusOK, document)
}

func (a *authority) account(w http.ResponseWriter, r *http.Request) {
	var wanted struct{ TermsOfServiceAgreed bool }
	if a.payload(r, &wanted); !wanted.TermsOfServiceAgreed {
		a.t.Error("the terms are not accepted")
	}
	a.accounts++
	w.Header().Set("Location", a.URL+"/account/1")
	reply(w, http.StatusCreated, map[string]string{"status": "valid"})
}

func (a *authority) order(w http.ResponseWriter, r *http.Request) {
	if a.refusal != "" {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"type":"urn:ietf:params:acme:error:rejectedIdentifier","detail":%q}`, a.refusal)
		return
	}
	var wanted struct {
		Identifiers []struct{ Value string }
		Replaces    string
	}
	a.payload(r, &wanted)
	a.orders++
	a.host, a.replaced, a.chain = wanted.Identifiers[0].Value, wanted.Replaces, nil
	w.Header().Set("Location", a.URL+"/order/1")
	a.describeOrder(w, http.StatusCreated)
}

func (a *authority) describeOrder(w http.ResponseWriter, status int) {
	order := map[string]any{
		"status": "ready", "identifiers": []map[string]string{{"type": "dns", "value": a.host}},
		"authorizations": []string{a.URL + "/authorization"}, "finalize": a.URL + "/finalize",
	}
	if a.chain != nil {
		order["status"], order["certificate"] = "valid", a.URL+"/certificate"
	}
	reply(w, status, order)
}

func (a *authority) challenge() map[string]string {
	return map[string]string{"type": "http-01", "url": a.URL + "/challenge", "status": "valid", "token": "token"}
}

func (a *authority) authorization(w http.ResponseWriter, _ *http.Request) {
	reply(w, http.StatusOK, map[string]any{
		"status": "valid", "identifier": map[string]string{"type": "dns", "value": a.host}, "challenges": []any{a.challenge()},
	})
}

func (a *authority) finalize(w http.ResponseWriter, r *http.Request) {
	var wanted struct{ CSR string }
	a.payload(r, &wanted)
	der, _ := base64.RawURLEncoding.DecodeString(wanted.CSR)
	request, err := x509.ParseCertificateRequest(der)
	if err != nil {
		a.t.Error(err)
		return
	}
	a.chain = a.sign(request.DNSNames, request.PublicKey, 90*24*time.Hour)
	a.describeOrder(w, http.StatusOK)
}

// sign returns a certificate that began an hour ago.
func (a *authority) sign(hosts []string, public any, life time.Duration) []byte {
	start := time.Now().Add(-time.Hour)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "authority"}, DNSNames: hosts, AuthorityKeyId: []byte("authority"),
		NotBefore: start, NotAfter: start.Add(life),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, a.key)
	if err != nil {
		a.t.Error(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
