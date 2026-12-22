package adminapi_test

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
)

func TestAllowedAddresses(t *testing.T) {
	_, s := newClient(t)
	addresses := adminapi.Addresses{
		Allowed:        []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("2001:db8::/32")},
		TrustedProxies: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")},
	}
	h := newHandler(t, s, nil, addresses)
	for _, c := range []struct {
		name, peer string
		forwarded  []string
		allowed    bool
	}{
		{"allowed", "192.0.2.1:1", nil, true},
		{"IPv6", "[2001:db8::1]:1", nil, true},
		{"IPv4 written as IPv6", "[::ffff:192.0.2.1]:1", nil, true},
		{"other", "198.51.100.1:1", nil, false},
		{"header of an unknown proxy", "198.51.100.1:1", []string{"192.0.2.1"}, false},
		{"allowed address that forwards another", "192.0.2.1:1", []string{"198.51.100.1"}, true},
		{"behind a proxy", "10.0.0.1:1", []string{"192.0.2.1"}, true},
		{"behind two proxies", "10.0.0.1:1", []string{"192.0.2.1, 10.0.0.2"}, true},
		{"header in two lines", "10.0.0.1:1", []string{"192.0.2.1", "10.0.0.2"}, true},
		{"forged beginning", "10.0.0.1:1", []string{"192.0.2.1, 198.51.100.1"}, false},
		{"proxy without header", "10.0.0.1:1", nil, false},
		{"not an address", "10.0.0.1:1", []string{"192.0.2.1, unknown"}, false},
		{"unreadable peer", "@", nil, false},
	} {
		for path, probe := range map[string]bool{"/v1/me": false, "/openapi.yaml": false, "/portal/": false, "/healthz": true, "/readyz": true} {
			request := httptest.NewRequest("GET", path, nil)
			request.RemoteAddr = c.peer
			request.Header.Set("Authorization", "Bearer "+token)
			for _, value := range c.forwarded {
				request.Header.Add("X-Forwarded-For", value)
			}
			response := httptest.NewRecorder()
			h.ServeHTTP(response, request)
			want := http.StatusForbidden
			if c.allowed || probe {
				want = http.StatusOK
			}
			if response.Code != want || want == http.StatusForbidden && !strings.Contains(response.Body.String(), "address_not_allowed") {
				t.Errorf("%s, %s: got %d %s", c.name, path, response.Code, response.Body)
			}
		}
	}
}
