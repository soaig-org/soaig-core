//go:build integration

package integration

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/internal/testcert"
)

const secured = `
services:
  - {name: partner, protocol: https, host: NAME, port: PORT, client_certificate: partner, authorities: ROOT}
  - {name: local, protocol: https, host: NAME, port: PORT, client_certificate: local, authorities: ROOT}
  - {name: nobody, protocol: https, host: NAME, port: PORT, authorities: ROOT}
  - {name: stranger, protocol: https, host: NAME, port: PORT, client_certificate: partner, authorities: OTHER}
  - {name: public, protocol: https, host: NAME, port: PORT, client_certificate: partner}
  - {name: misnamed, protocol: https, host: "ADDRESS", port: PORT, client_certificate: partner, authorities: ROOT}
  - {name: missing, protocol: https, host: NAME, port: PORT, client_certificate: missing, authorities: ROOT}
routes:
  - {name: partner, service: partner, hosts: [HOST], paths: [/partner]}
  - {name: local, service: local, hosts: [HOST], paths: [/local]}
  - {name: nobody, service: nobody, hosts: [HOST], paths: [/nobody]}
  - {name: stranger, service: stranger, hosts: [HOST], paths: [/stranger]}
  - {name: public, service: public, hosts: [HOST], paths: [/public]}
  - {name: misnamed, service: misnamed, hosts: [HOST], paths: [/misnamed]}
  - {name: missing, service: missing, hosts: [HOST], paths: [/missing]}
`

// serveTLS starts a server that answers with the name of the client in its certificate, in
// JSON. It returns its name, its port and its address.
func serveTLS(t *testing.T, authority *testcert.Authority) (name, port, address string) {
	t.Helper()
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	certificate := pair(t, authority, name, x509.ExtKeyUsageServerAuth)
	port, address = listenTLS(t, name, func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &certificate, nil })
	return name, port, address
}

// listenTLS starts the same server with the certificate that choose returns.
func listenTLS(t *testing.T, name string, choose func(*tls.ClientHelloInfo) (*tls.Certificate, error)) (port, address string) {
	t.Helper()
	listener, err := tls.Listen("tcp", ":0", &tls.Config{ // #nosec G102 -- the gateway is another container
		GetCertificate: choose, ClientAuth: tls.RequestClientCert, MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var client string
		if shown := r.TLS.PeerCertificates; len(shown) > 0 {
			client = shown[0].Subject.CommonName
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, strconv.Quote(client))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	if _, port, err = net.SplitHostPort(listener.Addr().String()); err != nil {
		t.Fatal(err)
	}
	addresses, err := (&net.Resolver{}).LookupHost(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	return port, addresses[0]
}

func pair(t *testing.T, authority *testcert.Authority, name string, usage x509.ExtKeyUsage) tls.Certificate {
	t.Helper()
	certificate, err := tls.X509KeyPair(issue(t, authority, name, usage))
	if err != nil {
		t.Fatal(err)
	}
	return certificate
}

func issue(t *testing.T, authority *testcert.Authority, name string, usage x509.ExtKeyUsage) (certificate, key []byte) {
	t.Helper()
	first, second := authority.Issue(t, time.Now().Add(24*time.Hour), name, usage)
	return []byte(first), []byte(second)
}

func inJSON(t *testing.T, value any) string {
	t.Helper()
	document, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(document)
}

// The gateway proves to a service who it is, and checks the service with its authorities.
func TestCertificateForAService(t *testing.T) {
	root, other := testcert.NewAuthority(t, "Root", nil), testcert.NewAuthority(t, "Other", nil)
	name, port, address := serveTLS(t, root)
	host := workspace(t, strings.NewReplacer("NAME", name, "PORT", port, "ADDRESS", address,
		"ROOT", inJSON(t, root.PEM), "OTHER", inJSON(t, other.PEM)).Replace(secured))
	workspace := strings.TrimSuffix(host, ".test")

	secret(t, workspace, "unused") // creates the folder, and removes it at the end
	certificate, key := issue(t, root, "from-a-file", x509.ExtKeyUsageClientAuth)
	file := filepath.Join(os.Getenv("SOAIG_SECRETS_DIR"), workspace, "local")
	if err := os.WriteFile(file, append(certificate, key...), 0o644); err != nil { // #nosec G306 -- the gateway is another user
		t.Fatal(err)
	}
	certificate, key = issue(t, root, "from-the-database", x509.ExtKeyUsageClientAuth)
	document := inJSON(t, map[string]string{"certificate": string(certificate), "private_key": string(key), "purpose": "client"})
	headers := map[string]string{"Authorization": "Bearer " + token, "Host": "localhost"}
	const partner = "/certificates/partner"
	if response, body := call(t, "PUT", admin+"/v1/workspaces/"+workspace+partner, document, headers); response.StatusCode != 200 {
		t.Fatalf("got %d %s", response.StatusCode, body)
	}

	answers := map[string]string{
		"/partner": `"from-the-database"`, "/local": `"from-a-file"`, "/nobody": `""`,
	}
	for path, want := range answers {
		eventually(t, "200 "+want, func() string {
			response, body := send(t, host, "GET", path, "", nil)
			return response.Status[:3] + " " + body
		})
	}
	// The connections stay open: one client never uses the one of another.
	for range 20 {
		for path, want := range answers {
			if _, body := send(t, host, "GET", path, "", nil); body != want {
				t.Fatalf("%s: got %q, want %q", path, body, want)
			}
		}
	}
	for path, want := range map[string]int{"/stranger": 502, "/public": 502, "/misnamed": 502, "/missing": 503} {
		if response, body := send(t, host, "GET", path, "", nil); response.StatusCode != want {
			t.Errorf("%s: got %d %s, want %d", path, response.StatusCode, body, want)
		}
	}
	if answer := manage(t, "DELETE", "/v1/workspaces/"+workspace+partner, "", 409); answer["error"].(map[string]any)["code"] != "in_use" {
		t.Errorf("got %v", answer)
	}
}

// visitor calls the gateway in HTTPS, with a connection for the first host, and returns the
// status and the code of the error.
type visitor struct {
	t      *testing.T
	client *http.Client
}

func newVisitor(t *testing.T, name string, sessions tls.ClientSessionCache, certificate tls.Certificate) visitor {
	t.Helper()
	transport := &http.Transport{TLSClientConfig: &tls.Config{ // #nosec G402 -- certificate of the test stack
		ServerName: name, InsecureSkipVerify: true, ClientSessionCache: sessions,
		// Sent even when the gateway asks for one of other authorities.
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &certificate, nil },
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return visitor{t, &http.Client{Transport: transport, Timeout: 20 * time.Second}}
}

func (v visitor) get(host string) string {
	v.t.Helper()
	request, err := http.NewRequestWithContext(v.t.Context(), http.MethodGet, "https://"+os.Getenv("SOAIG_HTTPS_ADDRESS")+"/", nil)
	if err != nil {
		v.t.Fatal(err)
	}
	request.Host = host
	response, err := v.client.Do(request)
	if err != nil {
		return err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	var answer struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	content, err := io.ReadAll(response.Body)
	if err != nil {
		v.t.Fatal(err)
	}
	_ = json.Unmarshal(content, &answer)
	return strings.TrimSpace(response.Status[:3] + " " + answer.Error.Code)
}

// A workspace only answers to the clients that have a certificate of its authorities.
func TestCertificateOfTheClients(t *testing.T) {
	const echoed = "services: [{name: echo, host: echo, port: 8080}]\nroutes: [{name: all, service: echo, hosts: [HOST]}]\n"
	host := workspace(t, echoed)
	const path, open = "/v1/workspaces/testcertificateoftheclients", "open.testcertificateoftheclients.test"
	manage(t, "POST", "/v1/workspaces", `{"name":"openclients"}`, 201)
	t.Cleanup(func() {
		apply(t, "openclients", "services:\nroutes:\n")
		manage(t, "DELETE", "/v1/workspaces/openclients", "", 204)
	})
	apply(t, "openclients", strings.Replace(echoed, "HOST", open, 1))

	root, other := testcert.NewAuthority(t, "Root", nil), testcert.NewAuthority(t, "Other", nil)
	member, stranger := pair(t, root, "member", x509.ExtKeyUsageClientAuth), pair(t, other, "stranger", x509.ExtKeyUsageClientAuth)
	require := func(authority any) {
		manage(t, "PUT", path, inJSON(t, map[string]any{"hosts": []string{host}, "client_authorities": authority}), 200)
		settle(t)
	}
	expect := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %s, want %s", what, got, want)
		}
	}
	before := newVisitor(t, host, nil, member)
	expect("before", before.get(host), "200")
	returning := newVisitor(t, host, tls.NewLRUClientSessionCache(8), member)
	expect("before, with a session", returning.get(host), "200")
	require(root.PEM)

	// Who resumes this session would not be asked for a certificate. Each worker learns it once.
	eventually(t, "200", func() string {
		returning.client.CloseIdleConnections()
		return returning.get(host)
	})

	accepted := newVisitor(t, host, tls.NewLRUClientSessionCache(8), member)
	expect("a member", accepted.get(host), "200")
	expect("a member again", accepted.get(host), "200")
	accepted.client.CloseIdleConnections()
	expect("a member that comes back", accepted.get(host), "200")
	expect("no certificate", newVisitor(t, host, nil, tls.Certificate{}).get(host), "403 client_certificate_required")
	expect("a stranger", newVisitor(t, host, nil, stranger).get(host), "403 client_certificate_refused")
	response, body := send(t, host, "GET", "/", "", nil)
	if response.StatusCode != 403 || !strings.Contains(body, "client_certificate_required") {
		t.Errorf("without TLS: got %d %s", response.StatusCode, body)
	}

	// The other hosts ask for nothing, and give no way in.
	sessions := tls.NewLRUClientSessionCache(8)
	outside := newVisitor(t, open, sessions, member)
	expect("the other host", outside.get(open), "200")
	expect("a connection of the other host", outside.get(host), "421 misdirected_request")
	expect("a connection that began before", before.get(host), "421 misdirected_request")

	require(other.PEM)
	expect("a connection of the previous authorities", accepted.get(host), "421 misdirected_request")
	expect("the new member", newVisitor(t, host, nil, stranger).get(host), "200")
	require(nil)
	expect("after", newVisitor(t, host, nil, tls.Certificate{}).get(host), "200")
}

// A revoked certificate is refused at once, even on a connection that is already open.
func TestRevokedClients(t *testing.T) {
	host := workspace(t, "services: [{name: echo, host: echo, port: 8080}]\nroutes: [{name: all, service: echo, hosts: [HOST]}]\n")
	root := testcert.NewAuthority(t, "Root", nil)
	middle := testcert.NewAuthority(t, "Middle", root)
	enter := func(authority *testcert.Authority, chain string) (visitor, string) {
		certificate, key := issue(t, authority, "client", x509.ExtKeyUsageClientAuth)
		shown, err := tls.X509KeyPair(append(certificate, chain...), key)
		if err != nil {
			t.Fatal(err)
		}
		return newVisitor(t, host, nil, shown), string(certificate)
	}
	revoke := func(lists any) {
		manage(t, "PUT", "/v1/workspaces/"+strings.TrimSuffix(host, ".test"),
			inJSON(t, map[string]any{"hosts": []string{host}, "client_authorities": root.PEM, "client_revocations": lists}), 200)
		settle(t)
	}
	first, certificate := enter(root, "")
	second, _ := enter(root, "")
	distant, _ := enter(middle, middle.PEM)
	expect := func(what string, wants ...string) {
		t.Helper()
		for i, v := range []visitor{first, second, distant} {
			if got := v.get(host); got != wants[i] {
				t.Errorf("%s, client %d: got %s, want %s", what, i, got, wants[i])
			}
		}
	}
	const welcome, refused = "200", "403 client_certificate_refused"
	revoke(nil)
	expect("without a list", welcome, welcome, welcome)
	revoke(root.Revoke(t, certificate))
	expect("a client", refused, welcome, welcome)
	first.client.CloseIdleConnections()
	expect("its next connection", refused, welcome, welcome)
	revoke(root.Revoke(t, middle.PEM))
	expect("an authority", welcome, welcome, refused)
	revoke(nil)
	expect("without a list again", welcome, welcome, welcome)
}

// The control plane signs the certificates of the clients itself, and revokes them.
func TestIssuedClients(t *testing.T) {
	host := workspace(t, "services: [{name: echo, host: echo, port: 8080}]\nroutes: [{name: all, service: echo, hosts: [HOST]}]\n")
	path := "/v1/workspaces/" + strings.TrimSuffix(host, ".test")
	own := testcert.NewAuthority(t, "Own", nil)
	require := func(authorities any) {
		manage(t, "PUT", path, inJSON(t, map[string]any{"hosts": []string{host}, "client_authorities": authorities}), 200)
		settle(t)
	}
	enter := func(name string) (v visitor, serial string) {
		headers := map[string]string{"Authorization": "Bearer " + token, "Host": "localhost"}
		response, body := call(t, "POST", admin+path+"/client-certificates", inJSON(t, map[string]string{"name": name}), headers)
		var issued struct {
			Serial      string `json:"serial"`
			Certificate string `json:"certificate"`
			PrivateKey  string `json:"private_key"`
		}
		if err := json.Unmarshal([]byte(body), &issued); err != nil || response.StatusCode != 201 {
			t.Fatalf("got %d %s", response.StatusCode, body)
		}
		shown, err := tls.X509KeyPair([]byte(issued.Certificate), []byte(issued.PrivateKey))
		if err != nil {
			t.Fatal(err)
		}
		return newVisitor(t, host, nil, shown), issued.Serial
	}
	expect := func(what string, v visitor, want string) {
		t.Helper()
		if got := v.get(host); got != want {
			t.Errorf("%s: got %s, want %s", what, got, want)
		}
	}
	const welcome, refused = "200", "403 client_certificate_refused"
	authority := manage(t, "POST", path+"/client-authority", "{}", 201)["certificate"].(string)
	expect("no certificate, before the check", newVisitor(t, host, nil, tls.Certificate{}), welcome)
	require(own.PEM + authority)

	first, serial := enter("first")
	second, _ := enter("second")
	outside := newVisitor(t, host, nil, pair(t, own, "outside", x509.ExtKeyUsageClientAuth))
	expect("no certificate", newVisitor(t, host, nil, tls.Certificate{}), "403 client_certificate_required")
	expect("a client", first, welcome)
	expect("another client", second, welcome)
	expect("a client of the own authority", outside, welcome)

	manage(t, "DELETE", path+"/client-certificates/"+serial, "", 204)
	settle(t)
	expect("a revoked client", first, refused)
	expect("the other client", second, welcome)
	expect("the client of the own authority", outside, welcome)

	manage(t, "POST", path+"/client-authority", `{"replace":true}`, 201)
	settle(t)
	second.client.CloseIdleConnections()
	expect("a client of the former authority", second, refused)
	refusedAuthorities := inJSON(t, map[string]any{"client_authorities": own.PEM + authority})
	manage(t, "PUT", path, refusedAuthorities, 422)
	expect("a client of the former authority, after an old form", second, refused)
	third, _ := enter("third")
	expect("a client of the next one", third, welcome)
	require(nil)
	manage(t, "DELETE", path+"/client-authority", "", 204)
}

// The control plane signs the certificates of the services too. The gateways follow the
// authority of the workspace, its replacement and what it revoked, for the requests and for
// the health checks.
func TestIssuedServers(t *testing.T) {
	name, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	var shown atomic.Pointer[tls.Certificate]
	stranger := pair(t, testcert.NewAuthority(t, "Other", nil), name, x509.ExtKeyUsageServerAuth)
	shown.Store(&stranger)
	port, address := listenTLS(t, name, func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return shown.Load(), nil })

	host := workspace(t, "services:\nroutes:\n")
	id := strings.TrimSuffix(host, ".test")
	path := "/v1/workspaces/" + id
	manage(t, "POST", path+"/server-authority", "{}", 201)
	trust := func(which string) {
		t.Helper()
		apply(t, id, strings.NewReplacer("NAME", name, "PORT", port, "ADDRESS", address, "HOST", host, "TRUST", which).Replace(`
upstreams:
  - name: servers
    targets: [{host: "ADDRESS", port: PORT}]
    health_check: {protocol: https, interval: 1, healthy_after: 1, unhealthy_after: 1}
services:
  - {name: orders, protocol: https, host: NAME, port: PORT, upstream: servers, TRUST}
routes:
  - {name: orders, service: orders, hosts: [HOST]}
`))
	}
	trust("workspace_authority: true")
	install := func() (serial string) {
		headers := map[string]string{"Authorization": "Bearer " + token, "Host": "localhost"}
		response, body := call(t, "POST", admin+path+"/server-certificates", `{"service":"orders"}`, headers)
		var issued struct {
			Serial      string `json:"serial"`
			Certificate string `json:"certificate"`
			PrivateKey  string `json:"private_key"`
		}
		if err := json.Unmarshal([]byte(body), &issued); err != nil || response.StatusCode != 201 {
			t.Fatalf("got %d %s", response.StatusCode, body)
		}
		certificate, err := tls.X509KeyPair([]byte(issued.Certificate), []byte(issued.PrivateKey))
		if err != nil {
			t.Fatal(err)
		}
		shown.Store(&certificate)
		return issued.Serial
	}
	expect := func(what string, code int, healthy bool) {
		t.Helper()
		eventually(t, strconv.FormatBool(healthy), func() string {
			_, metrics := call(t, "GET", status+"/metrics", "", nil)
			return strconv.FormatBool(strings.Contains(metrics, `soaig_target_healthy{upstream="servers",target="`+address+":"+port+`"} 1`))
		})
		if response, body := send(t, host, "GET", "/", "", nil); response.StatusCode != code {
			t.Errorf("%s: got %d %s, want %d", what, response.StatusCode, body, code)
		}
	}
	expect("the certificate of a stranger", 502, false)
	first := install()
	expect("its own certificate", 200, true)

	manage(t, "POST", path+"/server-authority", `{"replace":true}`, 201)
	settle(t)
	expect("the former authority", 200, true)
	manage(t, "DELETE", path+"/server-certificates/"+first, "", 204)
	settle(t)
	expect("a revoked certificate, on a connection that was open", 502, false)
	former := manage(t, "GET", path+"/server-certificates", "", 200)["former"].(map[string]any)["certificate"]
	named, _ := json.Marshal(former)
	trust("authorities: " + string(named))
	expect("a revoked certificate, when the service names the authority itself", 502, false)
	trust("workspace_authority: true")
	install()
	expect("the next authority", 200, true)
	manage(t, "DELETE", path+"/server-authority/former", "", 204)
	settle(t)
	expect("without the former authority", 200, true)
}
