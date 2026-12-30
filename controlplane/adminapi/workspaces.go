package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
)

func noWorkspace(name string) *apiError {
	return notFound(fmt.Sprintf("The workspace %q does not exist.", name))
}

// requireWorkspace names the missing workspace, which is not the object that the
// URL designates.
func (s *server) requireWorkspace(ctx context.Context, name string) error {
	_, err := s.Store.Workspace(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return noWorkspace(name)
	}
	return err
}

func (s *server) listWorkspaces(w http.ResponseWriter, r *http.Request) error {
	workspaces, err := s.Store.Workspaces(r.Context())
	if err != nil {
		return err
	}
	c := callerOf(r)
	readable := slices.DeleteFunc(workspaces, func(workspace store.Workspace) bool { return c.In(workspace.Name) == "" })
	reply(w, http.StatusOK, map[string]any{"items": readable})
	return nil
}

func (s *server) createWorkspace(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Name string `json:"name"`
		store.Settings
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(body.Name) {
		return invalidField("name", "is not a valid name")
	}
	if err := s.validateSettings(r.Context(), body.Settings); err != nil {
		return err
	}
	if err := s.checkTLS(&body.Settings); err != nil {
		return err
	}
	workspace, err := s.Store.CreateWorkspace(r.Context(), body.Name, body.Settings)
	if err != nil {
		return managerProblem(err)
	}
	reply(w, http.StatusCreated, workspace)
	return nil
}

// settingsDocument is raw, because a missing setting must not be read as null, which
// removes a limit or the manager.
type settingsDocument struct {
	Name    string          `json:"name"`
	Type    json.RawMessage `json:"type"`
	Hosts   json.RawMessage `json:"hosts"`
	Plugins json.RawMessage `json:"plugins"`
	Manager json.RawMessage `json:"manager"`
	// AutomaticCertificates is nil when it is missing.
	AutomaticCertificates *bool           `json:"automatic_certificates"`
	ClientAuthorities     json.RawMessage `json:"client_authorities"`
	ClientRevocations     json.RawMessage `json:"client_revocations"`
}

func (d *settingsDocument) isEmpty() bool {
	return d.Type == nil && d.Hosts == nil && d.Plugins == nil && d.Manager == nil && d.AutomaticCertificates == nil && d.ClientAuthorities == nil && d.ClientRevocations == nil
}

// change replaces the settings that the document names, and keeps the others.
func (d *settingsDocument) change(settings *store.Settings) error {
	if d.Type != nil && json.Unmarshal(d.Type, &settings.Type) != nil {
		return invalidType()
	}
	if d.Hosts != nil && json.Unmarshal(d.Hosts, &settings.Hosts) != nil {
		return invalidField("hosts", "must be a list of hosts, or null for no limit")
	}
	if d.Plugins != nil && json.Unmarshal(d.Plugins, &settings.Plugins) != nil {
		return invalidField("plugins", "must be a list of plugins, or null for no limit")
	}
	if d.Manager != nil && json.Unmarshal(d.Manager, &settings.Manager) != nil {
		return invalidField("manager", "must be the name of a user, or null for nobody")
	}
	if d.AutomaticCertificates != nil {
		settings.AutomaticCertificates = *d.AutomaticCertificates
	}
	return d.changeClients(settings)
}

func (d *settingsDocument) changeClients(settings *store.Settings) error {
	if d.ClientAuthorities != nil && json.Unmarshal(d.ClientAuthorities, &settings.ClientAuthorities) != nil {
		return invalidField("client_authorities", "must be certificates in PEM, or null for no check")
	}
	if settings.ClientAuthorities == nil {
		settings.ClientRevocations = nil // they go with their authorities
	}
	if d.ClientRevocations != nil && json.Unmarshal(d.ClientRevocations, &settings.ClientRevocations) != nil {
		return invalidField("client_revocations", "must be revocation lists (CRL) in PEM, or null for none")
	}
	return nil
}

// needsTLSCheck tells whether these settings, read from the document, depend on others that
// it may not name.
func (d *settingsDocument) needsTLSCheck(given store.Settings) bool {
	return given.AutomaticCertificates || d.Hosts != nil || given.ClientAuthorities != nil || given.ClientRevocations != nil
}

func invalidType() error {
	return invalidField("type", fmt.Sprintf("must be %q, %q, or null when it is unknown", store.TypeProduction, store.TypeNonProduction))
}

func managerProblem(err error) error {
	if errors.Is(err, store.ErrNoManager) {
		return invalidField("manager", "is not the name of a user")
	}
	return err
}

func (s *server) putWorkspace(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("workspace")
	var body settingsDocument
	if err := decode(r, &body); err != nil {
		return err
	}
	if body.Name != "" && body.Name != name {
		return invalidField("name", "does not match the URL")
	}
	if body.isEmpty() {
		return invalidField("hosts", "is required, unless another setting is there: a list, or null for no limit")
	}
	var given store.Settings
	if err := body.change(&given); err != nil {
		return err
	}
	if err := s.validateSettings(r.Context(), given); err != nil {
		return err
	}
	if body.needsTLSCheck(given) {
		if err := s.checkTLSOf(r.Context(), name, &body); err != nil {
			return err
		}
	}
	workspace, err := s.Store.UpdateWorkspace(r.Context(), name, func(settings *store.Settings) {
		_ = body.change(settings) // it was read once already
	})
	if err != nil {
		return managerProblem(err)
	}
	reply(w, http.StatusOK, workspace)
	return nil
}

func (s *server) validateSettings(ctx context.Context, settings store.Settings) error {
	if t := settings.Type; t != nil && *t != store.TypeProduction && *t != store.TypeNonProduction {
		return invalidType()
	}
	catalog, err := s.Store.Catalog(ctx)
	if err != nil {
		return err
	}
	if err := catalog.ValidateHosts(settings.Hosts); err != nil {
		return err
	}
	return catalog.ValidatePlugins(settings.Plugins)
}

// checkTLSOf checks the settings of a workspace as they will be, and cleans the authorities
// and the revocations of the document.
func (s *server) checkTLSOf(ctx context.Context, name string, body *settingsDocument) error {
	workspace, err := s.Store.Workspace(ctx, name)
	if err != nil {
		return err
	}
	_ = body.change(&workspace.Settings) // it was read once already
	if body.AutomaticCertificates == nil {
		workspace.AutomaticCertificates = false // it was checked when it was turned on
	}
	if err := s.checkTLS(&workspace.Settings); err != nil {
		return err
	}
	if body.ClientAuthorities != nil {
		body.ClientAuthorities, _ = json.Marshal(workspace.ClientAuthorities) // a string or null
	}
	if body.ClientRevocations != nil {
		body.ClientRevocations, _ = json.Marshal(workspace.ClientRevocations)
	}
	return nil
}

func (s *server) checkTLS(settings *store.Settings) error {
	if err := checkClientAuthorities(settings); err != nil {
		return err
	}
	if err := checkClientRevocations(settings); err != nil {
		return err
	}
	return s.checkAutomatic(*settings)
}

// checkClientAuthorities refuses a check that would let nobody in. The gateways know which
// certificate to ask from the host, before they read any request. It leaves out of the
// authorities what is around their certificates.
func checkClientAuthorities(settings *store.Settings) error {
	if settings.ClientAuthorities == nil {
		return nil
	}
	authorities, err := certificates.ParseAuthorities(*settings.ClientAuthorities)
	if err != nil {
		return invalidField("client_authorities", err.Error())
	}
	settings.ClientAuthorities = &authorities
	if len(settings.Hosts) == 0 {
		return invalidField("client_authorities", "needs a workspace with a list of hosts")
	}
	return nil
}

// checkClientRevocations refuses the lists that another authority signed: they would revoke
// nobody. It leaves out what is around them.
func checkClientRevocations(settings *store.Settings) error {
	if settings.ClientRevocations == nil {
		return nil
	}
	if settings.ClientAuthorities == nil {
		return invalidField("client_revocations", "needs client_authorities")
	}
	revocations, err := certificates.ParseRevocations(*settings.ClientRevocations, *settings.ClientAuthorities)
	if err != nil {
		return invalidField("client_revocations", err.Error())
	}
	settings.ClientRevocations = &revocations
	return nil
}

// checkAutomatic refuses automatic certificates that the control plane could never obtain.
func (s *server) checkAutomatic(settings store.Settings) error {
	if !settings.AutomaticCertificates {
		return nil
	}
	if !s.Store.KeepsCertificates() {
		return store.ErrNoEncryptionKey
	}
	if !slices.ContainsFunc(settings.Hosts, func(host string) bool { return !strings.HasPrefix(host, "*") }) {
		return invalidField("automatic_certificates", "needs a workspace with a host that is not a wildcard")
	}
	return nil
}

func (s *server) getWorkspace(w http.ResponseWriter, r *http.Request) error {
	workspace, err := s.Store.Workspace(r.Context(), r.PathValue("workspace"))
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, workspace)
	return nil
}

func (s *server) deleteWorkspace(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("workspace")
	if name == config.DefaultWorkspace {
		return &apiError{http.StatusConflict, "protected", "The default workspace cannot be deleted."}
	}
	if err := s.Store.DeleteWorkspace(r.Context(), name); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) applyConfig(w http.ResponseWriter, r *http.Request) error {
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	catalog, err := s.Store.Catalog(r.Context())
	if err != nil {
		return err
	}
	declaration, err := catalog.ParseFile(content)
	if err != nil {
		return err
	}
	workspace := r.PathValue("workspace")
	if declaration.Workspace != workspace {
		return invalidField("workspace", "does not match the URL")
	}
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	if err := s.protectManaged(r, declaration); err != nil {
		return err
	}
	dryRun := r.URL.Query().Get("dry_run") == "true"
	changes, err := s.Store.Apply(r.Context(), declaration, dryRun)
	if err != nil {
		return err
	}
	if changes == nil {
		changes = []config.Change{}
	}
	reply(w, http.StatusOK, map[string]any{"dry_run": dryRun, "changes": changes})
	return nil
}
