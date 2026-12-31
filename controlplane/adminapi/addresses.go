package adminapi

import (
	"net/http"
	"net/netip"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/status"
)

// Addresses tells which clients may reach the API.
type Addresses struct {
	// Allowed is empty when every address may.
	Allowed []netip.Prefix
	// TrustedProxies are believed when they tell the address of their client.
	TrustedProxies []netip.Prefix
}

func contains(prefixes []netip.Prefix, address netip.Addr) bool {
	return slices.ContainsFunc(prefixes, func(p netip.Prefix) bool { return p.Contains(address) })
}

// peerOf is the other end of the connection: a client, or a proxy.
func peerOf(r *http.Request) netip.Addr {
	peer, _ := netip.ParseAddrPort(r.RemoteAddr)
	return peer.Addr().Unmap()
}

// forwardedScheme is the one that a trusted proxy saw, empty when none tells it.
func (a Addresses) forwardedScheme(r *http.Request) string {
	if !contains(a.TrustedProxies, peerOf(r)) {
		return ""
	}
	return r.Header.Get("X-Forwarded-Proto")
}

// client returns the address of the client, which is not valid when a trusted
// proxy gives something else than an address. Each proxy adds the address that it
// sees at the end of X-Forwarded-For: the list is read from there, and anything
// before the first address that is not a trusted proxy may be forged.
func (a Addresses) client(r *http.Request) netip.Addr {
	address := peerOf(r)
	forwarded := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for _, value := range slices.Backward(forwarded) {
		value = strings.TrimSpace(value)
		if value == "" || !contains(a.TrustedProxies, address) {
			break
		}
		previous, _ := netip.ParseAddr(value)
		address = previous.Unmap()
	}
	return address
}

// isOpen tells what the list of addresses does not protect: the probes, and the pages that
// are made for the public.
func isOpen(path string) bool {
	return path == "/healthz" || path == "/readyz" || strings.HasPrefix(path, status.Path)
}

// restrict refuses the clients that are not allowed. Probes stay open: the
// orchestrator calls them from addresses that nobody chooses. So do the status pages.
func (s *server) restrict(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(s.Addresses.Allowed) > 0 && !isOpen(r.URL.Path) && !contains(s.Addresses.Allowed, s.Addresses.client(r)) {
			replyError(w, &apiError{http.StatusForbidden, "address_not_allowed", "This address may not use the Admin API."})
			return
		}
		next.ServeHTTP(w, r)
	})
}
