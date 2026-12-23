package adminapi

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// An IPv6 client changes its address at will in a network of this size.
const clientBitsIPv6 = 64

// bannedClient names a client in a workspace.
type bannedClient struct {
	Workspace string `json:"workspace"`
	Address   string `json:"address"`
}

// ban is written by dataplane/soaig/bans.lua.
type ban struct {
	bannedClient
	Route      string   `json:"route"`
	Attacks    int      `json:"attacks"`
	Refusals   int      `json:"refusals,omitempty"`
	AbuseScore *int     `json:"abuse_score,omitempty"`
	Bans       int      `json:"bans"`
	BannedAt   unixTime `json:"banned_at"`
	ExpiresAt  unixTime `json:"expires_at"`
}

// currentBans returns the bans that the gateways report, without the ones that were
// lifted since: a report may be 10 seconds old. The gateways also remember the bans of a
// workspace that was deleted, until they end.
func (s *server) currentBans(r *http.Request) (map[bannedClient]ban, error) {
	lifted, err := s.Store.LiftedBans(r.Context())
	if err != nil {
		return nil, err
	}
	workspaces, err := s.Store.Workspaces(r.Context())
	if err != nil {
		return nil, err
	}
	exists := func(name string) bool {
		return slices.ContainsFunc(workspaces, func(workspace store.Workspace) bool { return workspace.Name == name })
	}
	liftedAt := map[bannedClient]int64{}
	for _, l := range lifted {
		liftedAt[bannedClient{l.Workspace, l.Address}] = l.LiftedAt
	}
	bans := map[bannedClient]ban{}
	err = s.joinReports(r, s.Store.Bans, func(latest store.Report, allowed func(string) bool) error {
		var report []ban
		if err := json.Unmarshal(latest.Content, &report); err != nil {
			return err
		}
		for _, b := range report {
			current := b.ExpiresAt.After(s.Now()) && b.BannedAt.Unix() > liftedAt[b.bannedClient]
			// Gateways that share their bans give the same ones. The others may each
			// have banned the client.
			if allowed(b.Workspace) && exists(b.Workspace) && current && b.ExpiresAt.After(bans[b.bannedClient].ExpiresAt.Time) {
				bans[b.bannedClient] = b
			}
		}
		return nil
	})
	return bans, err
}

func (s *server) listBans(w http.ResponseWriter, r *http.Request) error {
	bans, err := s.currentBans(r)
	if err != nil {
		return err
	}
	if workspace := r.URL.Query().Get("workspace"); workspace != "" {
		maps.DeleteFunc(bans, func(client bannedClient, _ ban) bool { return client.Workspace != workspace })
	}
	items := slices.AppendSeq([]ban{}, maps.Values(bans))
	slices.SortFunc(items, func(x, y ban) int {
		return cmp.Or(y.BannedAt.Compare(x.BannedAt.Time), cmp.Compare(x.Workspace, y.Workspace), cmp.Compare(x.Address, y.Address))
	})
	reply(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// clientOf returns the name that the gateways give to the client at an address.
func clientOf(text string) (string, error) {
	if network, err := netip.ParsePrefix(text); err == nil {
		if network.Addr().Is4() || network.Bits() != clientBitsIPv6 {
			return "", errors.New("must be an IPv4 address or an IPv6 network of 64 bits")
		}
		return network.Masked().String(), nil
	}
	address, err := netip.ParseAddr(text)
	if err != nil || address.Zone() != "" {
		return "", errors.New("is not an address")
	}
	if address = address.Unmap(); address.Is4() {
		return address.String(), nil
	}
	network, _ := address.Prefix(clientBitsIPv6) // the size is valid
	return network.String(), nil
}

// liftBan also accepts an address that is not in the list: the report that names it
// may be on its way.
func (s *server) liftBan(w http.ResponseWriter, r *http.Request) error {
	address, err := clientOf(r.PathValue("address"))
	if err != nil {
		return invalidField("address", err.Error())
	}
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	if err := s.Store.LiftBan(r.Context(), workspace, address); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
