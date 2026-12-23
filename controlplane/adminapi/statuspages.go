package adminapi

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/soaig-org/soaig-core/controlplane/status"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	maxPublicServices = 50
	maxPublicName     = 100
)

// statusRoutes are for the administrators only: they publish something outside.
func (s *server) statusRoutes() []route {
	return []route{
		{"GET /v1/workspaces/{workspace}/status-page", administrator, s.getStatusPage},
		{"PUT /v1/workspaces/{workspace}/status-page", administrator, s.putStatusPage},
		{"DELETE /v1/workspaces/{workspace}/status-page", administrator, s.deleteStatusPage},
	}
}

func (s *server) getStatusPage(w http.ResponseWriter, r *http.Request) error {
	page, err := s.Store.StatusPage(r.Context(), r.PathValue("workspace"))
	if err != nil {
		return err
	}
	s.replyStatusPage(w, page)
	return nil
}

func (s *server) putStatusPage(w http.ResponseWriter, r *http.Request) error {
	page := store.StatusPage{TimeZone: "UTC"}
	if err := decode(r, &page); err != nil {
		return err
	}
	// Used only for a page that is new. It has more than 128 bits of chance.
	page.Workspace, page.Token = r.PathValue("workspace"), strings.ToLower(rand.Text())
	if err := s.requireWorkspace(r.Context(), page.Workspace); err != nil {
		return err
	}
	if err := s.checkStatusPage(r.Context(), page); err != nil {
		return err
	}
	saved, err := s.Store.PutStatusPage(r.Context(), page)
	if err != nil {
		return err
	}
	s.replyStatusPage(w, saved)
	return nil
}

func (s *server) checkStatusPage(ctx context.Context, page store.StatusPage) error {
	if !isPublicText(page.Title) {
		return invalidField("title", fmt.Sprintf("must be a text of 1 to %d characters", maxPublicName))
	}
	// "Local" is the zone of the control plane, which says nothing to the readers.
	if _, err := time.LoadLocation(page.TimeZone); err != nil || page.TimeZone == "" || page.TimeZone == "Local" {
		return invalidField("time_zone", "must be the name of a time zone, such as Europe/Paris")
	}
	if len(page.Services) == 0 || len(page.Services) > maxPublicServices {
		return invalidField("services", fmt.Sprintf("must have 1 to %d items", maxPublicServices))
	}
	return s.checkPublicServices(ctx, page)
}

func (s *server) checkPublicServices(ctx context.Context, page store.StatusPage) error {
	var seen []string
	for i, public := range page.Services {
		path := fmt.Sprintf("services[%d]", i)
		if !isPublicText(public.Name) {
			return invalidField(path+".name", fmt.Sprintf("must be a text of 1 to %d characters", maxPublicName))
		}
		if slices.Contains(seen, public.Service) {
			return invalidField(path+".service", "is there twice")
		}
		seen = append(seen, public.Service)
		entity, err := s.Store.Get(ctx, page.Workspace, config.KindService, public.Service)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if entity.Name != public.Service { // an identifier also finds a service
			return invalidField(path+".service", "is not a service of this workspace")
		}
	}
	return nil
}

func isPublicText(text string) bool {
	return strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= maxPublicName && !strings.ContainsFunc(text, unicode.IsControl)
}

func (s *server) deleteStatusPage(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteStatusPage(r.Context(), r.PathValue("workspace")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) replyStatusPage(w http.ResponseWriter, page store.StatusPage) {
	reply(w, http.StatusOK, struct {
		// Enabled is false when nothing looks for problems: the link answers 404.
		Enabled bool   `json:"enabled"`
		Path    string `json:"path"`
		store.StatusPage
	}{s.Monitoring, status.Path + page.Token, page})
}
