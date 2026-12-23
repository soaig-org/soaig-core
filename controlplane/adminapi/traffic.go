package adminapi

import (
	"cmp"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// countryKey is a country whose clients use a workspace, on the gateways of a cluster.
type countryKey struct {
	Workspace string `json:"workspace"`
	Cluster   string `json:"cluster,omitempty"`
	Country   string `json:"country"`
}

func (k countryKey) compare(other countryKey) int {
	return cmp.Or(cmp.Compare(k.Workspace, other.Workspace), cmp.Compare(k.Cluster, other.Cluster), cmp.Compare(k.Country, other.Country))
}

type countryTraffic struct {
	countryKey
	Requests uint64 `json:"requests"`
}

// listCountries joins the reports of the gateways, written by dataplane/soaig/traffic.lua.
func (s *server) listCountries(w http.ResponseWriter, r *http.Request) error {
	requests := map[countryKey]uint64{}
	err := s.joinReports(r.Context(), s.Store.Countries, func(latest store.Report, allowed func(string) bool) error {
		var report []countryTraffic
		if err := json.Unmarshal(latest.Content, &report); err != nil {
			return err
		}
		for _, item := range report {
			if allowed(item.Workspace) {
				// The certificate of the gateway names its cluster, whatever the report says.
				item.Cluster = latest.Cluster
				requests[item.countryKey] += item.Requests
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	items := []countryTraffic{}
	for key, count := range requests {
		items = append(items, countryTraffic{key, count})
	}
	slices.SortFunc(items, func(x, y countryTraffic) int { return x.compare(y.countryKey) })
	reply(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
