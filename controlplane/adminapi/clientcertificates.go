package adminapi

import (
	"net/http"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
)

// Life of the certificates that a workspace signs, in days.
const (
	defaultClientDays = 90
	defaultServerDays = 365
	maxIssuedDays     = 365
)

func (s *server) listClientCertificates(w http.ResponseWriter, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	authority, err := s.Store.ClientAuthority(r.Context(), workspace)
	if err != nil {
		return err
	}
	items, err := s.Store.ClientCertificates(r.Context(), workspace)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{"available": s.Store.KeepsCertificates(), "authority": authority, "items": items})
	return nil
}

func (s *server) createClientAuthority(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Replace bool `json:"replace"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	created, err := s.Store.CreateClientAuthority(r.Context(), r.PathValue("workspace"), body.Replace)
	if err != nil {
		return err
	}
	reply(w, http.StatusCreated, created)
	return nil
}

func (s *server) deleteClientAuthority(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.DeleteClientAuthority(r.Context(), r.PathValue("workspace")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *server) createClientCertificate(w http.ResponseWriter, r *http.Request) error {
	wanted, private, err := s.readClientRequest(r)
	if err != nil {
		return err
	}
	saved, certificate, err := s.Store.IssueClientCertificate(r.Context(), r.PathValue("workspace"), wanted)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	reply(w, http.StatusCreated, struct {
		store.ClientCertificate
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"private_key,omitempty"`
	}{saved, certificate, private})
	return nil
}

// issuable is what the certificates of the clients and of the servers have in common.
type issuable struct {
	Days    int    `json:"days"`
	Request string `json:"request"`
}

func (i issuable) lifetime() time.Duration { return time.Duration(i.Days) * 24 * time.Hour }

// keyOf returns the public key to sign, and the private one when the caller did not make its
// own. Nothing keeps this key: it leaves in the answer.
func (s *server) keyOf(r *http.Request, body issuable) (public any, private string, err error) {
	if body.Days < 1 || body.Days > maxIssuedDays {
		return nil, "", invalidField("days", "must be between 1 and 365")
	}
	if body.Request != "" {
		if public, err = certificates.ParseRequest(body.Request); err != nil {
			return nil, "", invalidField("request", err.Error())
		}
		return public, "", nil
	}
	if !s.isConfidential(r) {
		return nil, "", errClearText
	}
	public, private = certificates.NewKeyPair()
	return public, private, nil
}

func (s *server) readClientRequest(r *http.Request) (wanted store.WantedClientCertificate, private string, err error) {
	body := struct {
		Name string `json:"name"`
		issuable
	}{issuable: issuable{Days: defaultClientDays}}
	if err := decode(r, &body); err != nil {
		return wanted, "", err
	}
	if !config.ValidName(body.Name) {
		return wanted, "", invalidField("name", "is not a valid name")
	}
	public, private, err := s.keyOf(r, body.issuable)
	return store.WantedClientCertificate{Name: body.Name, Public: public, Lifetime: body.lifetime()}, private, err
}

func (s *server) revokeClientCertificate(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.RevokeClientCertificate(r.Context(), r.PathValue("workspace"), r.PathValue("serial")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
