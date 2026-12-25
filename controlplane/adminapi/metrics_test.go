package adminapi_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/releases"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// scrape reads the metrics like Prometheus.
func (c client) scrape() *httptest.ResponseRecorder {
	request := httptest.NewRequest("GET", "/metrics", nil)
	request.Header.Set("Authorization", "Bearer "+c.bearer)
	response := httptest.NewRecorder()
	c.handler.ServeHTTP(response, request)
	return response
}

func versioned(t *testing.T, version string, s fakeStore) client {
	t.Helper()
	h := handlerWith(t, s, func(o *adminapi.Options) {
		o.Version, o.Now = version, func() time.Time { return now }
	})
	return client{t: t, handler: h, bearer: token}
}

func TestGatewaysToUpgrade(t *testing.T) {
	for _, test := range []struct {
		gateway, controlPlane string
		silence               time.Duration
		want                  bool
	}{
		{"0.3.0", "0.4.0", 0, true},
		{"0.9.0", "0.10.0", 0, true},
		{"0.4.0-dev", "0.4.0", 0, true},
		{"0.4.0", "0.4.0", 0, false},
		{"0.5.0", "0.4.0", 0, false},
		{"0.3.0", "0.4.0", time.Minute, false},
		{"", "0.4.0", 0, false},
		{"main", "0.4.0", 0, false},
		{"0.3.0", "main", 0, false},
	} {
		c := versioned(t, test.controlPlane, fakeStore{nodes: []store.DataPlane{{
			Name: "node", AgentVersion: test.gateway, Status: []byte("{}"), LastSeenAt: now.Add(-test.silence),
		}}})
		answer := c.do("GET", "/v1/data-planes", "", http.StatusOK)
		got := answer["items"].([]any)[0].(map[string]any)["upgrade_needed"]
		if got != test.want || answer["control_plane_version"] != test.controlPlane {
			t.Errorf("%+v: got %v", test, answer)
		}
	}
}

func TestNewerRelease(t *testing.T) {
	const url = "https://github.com/soaig-org/soaig-core/releases/tag/v0.5.0"
	h := handlerWith(t, fakeStore{}, func(o *adminapi.Options) {
		o.NewerRelease = func() *releases.Release { return &releases.Release{Version: "0.5.0", URL: url} }
	})
	c := client{t: t, handler: h, bearer: token}
	want := map[string]any{"version": "0.5.0", "url": url}
	if got := c.do("GET", "/v1/data-planes", "", http.StatusOK)["newer_release"]; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}

	got, present := versioned(t, "0.5.0", fakeStore{}).do("GET", "/v1/data-planes", "", http.StatusOK)["newer_release"]
	if got != nil || !present {
		t.Errorf("without a newer release: got %v, %v", got, present)
	}
}

func TestMetrics(t *testing.T) {
	c := versioned(t, "0.4.0", fakeStore{
		clusters: []store.Cluster{{Name: "orders"}, {Name: "payments"}},
		nodes: []store.DataPlane{
			{Name: "alone", AgentVersion: "0.4.0", LastSeenAt: now},
			{Name: "payments.1", Cluster: "payments", AgentVersion: "0.3.0", LastSeenAt: now},
			{Name: "payments.2", Cluster: "payments", AgentVersion: "0.2.0", LastSeenAt: now},
			{Name: "payments.3", Cluster: "payments", AgentVersion: "0.4.0", LastSeenAt: now},
			{Name: "orders.1", Cluster: "orders", AgentVersion: "0.3.0", LastSeenAt: now},
		},
		certificates: []store.HostCertificate{
			{Workspace: "shop", Host: "shop.test", NotAfter: now},
			{Workspace: "shop", Host: "waiting.test", Automatic: true},
		},
	})
	const want = `# HELP soaig_gateways_to_upgrade Online gateways that run an older Soaig than the control plane.
# TYPE soaig_gateways_to_upgrade gauge
soaig_gateways_to_upgrade{cluster=""} 0
soaig_gateways_to_upgrade{cluster="orders"} 1
soaig_gateways_to_upgrade{cluster="payments"} 2
# HELP soaig_certificate_expiry_timestamp_seconds When the certificate of a host of a workspace expires.
# TYPE soaig_certificate_expiry_timestamp_seconds gauge
soaig_certificate_expiry_timestamp_seconds{workspace="shop",host="shop.test"} 1767225600
`
	response := c.scrape()
	if got := response.Body.String(); got != want || response.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" {
		t.Errorf("got %v\n%s", response.Header(), got)
	}
	if response := c.as("wrong").scrape(); response.Code != http.StatusUnauthorized {
		t.Errorf("without a token: got %d", response.Code)
	}
	for _, broken := range []fakeStore{{nodesError: errors.New("broken")}, {certificatesError: errors.New("broken")}} {
		if response := versioned(t, "0.4.0", broken).scrape(); response.Code != http.StatusInternalServerError {
			t.Errorf("without a database: got %d", response.Code)
		}
	}
}
