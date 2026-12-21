package app_test

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/app"
)

func TestHealthcheck(t *testing.T) {
	status := http.StatusOK
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/readyz" {
			t.Errorf("got %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, listen := range []string{":" + port, "0.0.0.0:" + port, "[::]:" + port, "127.0.0.1:" + port} {
		if err := app.Healthcheck(t.Context(), listen); err != nil {
			t.Errorf("%s: %v", listen, err)
		}
	}

	status = http.StatusServiceUnavailable
	if app.Healthcheck(t.Context(), ":"+port) == nil {
		t.Error("a control plane without database is healthy")
	}
	server.Close()
	if app.Healthcheck(t.Context(), ":"+port) == nil {
		t.Error("a stopped control plane is healthy")
	}
	for _, listen := range []string{"8001", "a b:8001"} {
		if app.Healthcheck(t.Context(), listen) == nil {
			t.Errorf("%q is accepted", listen)
		}
	}
}
