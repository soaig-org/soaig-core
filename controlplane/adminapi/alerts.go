package adminapi

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/monitoring"
	"github.com/soaig-org/soaig-core/controlplane/store"
)

// maxAlertAddresses leaves room for a team. A bigger one has a mailing list.
const maxAlertAddresses = 20

// defaultMinSeverity leaves out the news that ask for nothing now.
const defaultMinSeverity = "warning"

// alertRoutes serve a workspace, or everything when the URL names none.
func (s *server) alertRoutes() []route {
	return []route{
		{"GET /v1/alerts", administrator, s.getAlerts},
		{"PUT /v1/alerts", administrator, s.putAlerts},
		{"GET /v1/workspaces/{workspace}/alerts", editor, s.getAlerts},
		{"PUT /v1/workspaces/{workspace}/alerts", editor, s.putAlerts},
	}
}

func (s *server) getAlerts(w http.ResponseWriter, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if err := s.requireAlertWorkspace(r, workspace); err != nil {
		return err
	}
	saved, err := s.Store.Alerts(r.Context(), workspace)
	if errors.Is(err, store.ErrNotFound) {
		saved, err = store.Alerts{Addresses: []string{}, MinSeverity: defaultMinSeverity}, nil
	}
	if err != nil {
		return err
	}
	s.replyAlerts(w, saved)
	return nil
}

func (s *server) putAlerts(w http.ResponseWriter, r *http.Request) error {
	body := store.Alerts{MinSeverity: defaultMinSeverity}
	if err := decode(r, &body); err != nil {
		return err
	}
	if len(body.Addresses) > maxAlertAddresses {
		return invalidField("addresses", fmt.Sprintf("must have %d items at most", maxAlertAddresses))
	}
	for i, address := range body.Addresses {
		if !alerts.ValidAddress(address) {
			return invalidField(fmt.Sprintf("addresses[%d]", i), "must be an email address, without a name")
		}
	}
	if !monitoring.IsSeverity(body.MinSeverity) {
		return invalidField("min_severity", "must be critical, warning or info")
	}
	slices.Sort(body.Addresses)
	body.Addresses = append([]string{}, slices.Compact(body.Addresses)...)
	body.Workspace = r.PathValue("workspace")
	if err := s.requireAlertWorkspace(r, body.Workspace); err != nil {
		return err
	}
	var welcome *store.Email
	if s.Emails {
		email := alerts.Welcome(body.Workspace, body.MinSeverity)
		welcome = &email
	}
	if err := s.Store.PutAlerts(r.Context(), body, welcome); err != nil {
		return err
	}
	s.replyAlerts(w, body)
	return nil
}

func (s *server) requireAlertWorkspace(r *http.Request, name string) error {
	if name == "" {
		return nil
	}
	return s.requireWorkspace(r.Context(), name)
}

func (s *server) replyAlerts(w http.ResponseWriter, a store.Alerts) {
	reply(w, http.StatusOK, struct {
		// Enabled is false when no server sends the emails.
		Enabled bool `json:"enabled"`
		store.Alerts
	}{s.Emails, a})
}
