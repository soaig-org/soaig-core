package app

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
)

// The port in HTTP often starts first. The one in HTTPS then has to speak HTTP/2 all the same.
func TestAdminServerSpeaksHTTP2OnItsSecondPort(t *testing.T) {
	lent := httptest.NewTLSServer(nil) // for its certificate
	defer lent.Close()
	server := newAdminServer(adminapi.Options{}, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: lent.TLS.Certificates})
	server.Handler = http.NotFoundHandler()
	defer func() { _ = server.Close() }()
	plain, secure := listener(t), listener(t)
	go func() { _ = server.Serve(plain) }()
	get(t, http.DefaultClient, "http://"+plain.Addr().String())
	go func() { _ = server.ServeTLS(secure, "", "") }()

	roots := x509.NewCertPool()
	roots.AddCert(lent.Certificate())
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}}
	defer transport.CloseIdleConnections()
	if response := get(t, &http.Client{Transport: transport}, "https://"+secure.Addr().String()); response.ProtoMajor != 2 {
		t.Errorf("got %s", response.Proto)
	}
}

func TestOnlyInClear(t *testing.T) {
	for name, test := range map[string]struct {
		config Config
		want   bool
	}{
		"every address":    {Config{AdminListen: ":8001"}, true},
		"one address":      {Config{AdminListen: "192.0.2.1:8001", PublicURL: "http://soaig.test"}, true},
		"its own HTTPS":    {Config{AdminListen: ":8001", AdminTLSListen: ":8443"}, false},
		"behind a proxy":   {Config{AdminListen: ":8001", Addresses: adminapi.Addresses{TrustedProxies: []netip.Prefix{{}}}}, false},
		"public address":   {Config{AdminListen: ":8001", PublicURL: "https://soaig.test"}, false},
		"one machine":      {Config{AdminListen: "127.0.0.1:8001"}, false},
		"one machine, too": {Config{AdminListen: "localhost:8001"}, false},
	} {
		if test.config.onlyInClear() != test.want {
			t.Errorf("%s: want %v", name, test.want)
		}
	}
}

func listener(t *testing.T) net.Listener {
	t.Helper()
	opened, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return opened
}

func get(t *testing.T, client *http.Client, url string) *http.Response {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	return response
}
