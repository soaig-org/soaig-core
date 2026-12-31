package adminapi

import (
	"encoding/base64"
	"net/http"

	"github.com/soaig-org/soaig-core/controlplane/acmeserver"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
)

func (s *server) listServerCertificates(w http.ResponseWriter, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	authorities, err := s.Store.ServerAuthorities(r.Context(), workspace)
	if err != nil {
		return err
	}
	items, err := s.Store.ServerCertificates(r.Context(), workspace)
	if err != nil {
		return err
	}
	renewals, err := s.Store.ServerRenewals(r.Context(), workspace)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{
		"available": s.Store.KeepsCertificates(), "authority": authorities.Current, "former": authorities.Former,
		"used": authorities.Used, "items": items, "renewals": renewals,
	})
	return nil
}

func (s *server) createServerAuthority(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Replace bool `json:"replace"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	created, err := s.Store.CreateServerAuthority(r.Context(), r.PathValue("workspace"), body.Replace)
	if err != nil {
		return err
	}
	reply(w, http.StatusCreated, created)
	return nil
}

func (s *server) deleteServerAuthority(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteServerAuthority(r.Context(), r.PathValue("workspace")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) removeFormerServerAuthority(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.RemoveFormerServerAuthority(r.Context(), r.PathValue("workspace")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) createServerCertificate(w http.ResponseWriter, r *http.Request) error {
	wanted, private, err := s.readServerRequest(r)
	if err != nil {
		return err
	}
	saved, certificate, err := s.Store.IssueServerCertificate(r.Context(), r.PathValue("workspace"), wanted)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, struct {
		store.ServerCertificate
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"private_key,omitempty"`
	}{saved, certificate, private})
	return nil
}

func (s *server) readServerRequest(r *http.Request) (wanted store.WantedServerCertificate, private string, err error) {
	body := struct {
		Service string `json:"service"`
		issuable
	}{issuable: issuable{Days: defaultServerDays}}
	if err := decode(r, &body); err != nil {
		return wanted, "", err
	}
	if !config.ValidName(body.Service) {
		return wanted, "", invalidField("service", "is not a valid name")
	}
	public, private, err := s.keyOf(r, body.issuable)
	return store.WantedServerCertificate{Service: body.Service, Public: public, Lifetime: body.lifetime()}, private, err
}

func (s *server) revokeServerCertificate(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.RevokeServerCertificate(r.Context(), r.PathValue("workspace"), r.PathValue("serial")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// createServerRenewal gives what a client of ACME needs to ask for the certificates of a
// service. Only the path of the directory: the servers may know the control plane under
// another name than the caller.
func (s *server) createServerRenewal(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Service string `json:"service"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	if !config.ValidName(body.Service) {
		return invalidField("service", "is not a valid name")
	}
	if !s.isConfidential(r) {
		return errClearText
	}
	workspace := r.PathValue("workspace")
	created, secret, err := s.Store.CreateServerRenewal(r.Context(), workspace, body.Service)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, struct {
		store.ServerRenewal
		Directory string `json:"directory"`
		Secret    string `json:"secret"`
	}{created, acmeserver.Directory(workspace, body.Service), base64.RawURLEncoding.EncodeToString(secret)})
	return nil
}

func (s *server) deleteServerRenewal(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteServerRenewal(r.Context(), r.PathValue("workspace"), r.PathValue("service")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
