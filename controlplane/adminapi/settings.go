package adminapi

import (
	"net/http"

	"github.com/soaig-org/soaig-core/internal/settings"
)

type gatewaySettings struct {
	Name    string `json:"name"`
	Cluster string `json:"cluster,omitempty"`
	// Settings is nil when an older gateway does not tell them.
	Settings []settings.Setting `json:"settings"`
}

// getSettings shows what the control plane and the gateways read from their environment.
// Each program hides its own secrets: they are not known here.
func (s *server) getSettings(w http.ResponseWriter, r *http.Request) error {
	nodes, err := s.Store.GatewaySettings(r.Context())
	if err != nil {
		return err
	}
	gateways := make([]gatewaySettings, len(nodes))
	for i, node := range nodes {
		gateways[i] = gatewaySettings{Name: node.Name, Cluster: node.Cluster}
		if node.Settings != nil {
			gateways[i].Settings = settings.Describe(node.Settings, settings.Gateway)
		}
	}
	reply(w, http.StatusOK, map[string]any{"control_plane": s.Settings, "gateways": gateways})
	return nil
}
