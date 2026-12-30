package adminapi

import (
	"net/http"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
)

// Life of the certificate of a client, in days.
const (
	defaultClientDays = 90
	maxClientDays     = 365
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

// readClientRequest returns what to sign, and the private key when the client did not make
// its own. Nothing keeps this key: it leaves in the answer.
func (s *server) readClientRequest(r *http.Request) (wanted store.WantedClientCertificate, private string, err error) {
	body := struct {
		Name    string `json:"name"`
		Days    int    `json:"days"`
		Request string `json:"request"`
	}{Days: defaultClientDays}
	if err := decode(r, &body); err != nil {
		return wanted, "", err
	}
	if !config.ValidName(body.Name) {
		return wanted, "", invalidField("name", "is not a valid name")
	}
	if body.Days < 1 || body.Days > maxClientDays {
		return wanted, "", invalidField("days", "must be between 1 and 365")
	}
	wanted = store.WantedClientCertificate{Name: body.Name, Lifetime: time.Duration(body.Days) * 24 * time.Hour}
	if body.Request != "" {
		if wanted.Public, err = certificates.ParseRequest(body.Request); err != nil {
			return wanted, "", invalidField("request", err.Error())
		}
		return wanted, "", nil
	}
	if !s.isConfidential(r) {
		return wanted, "", errClearText
	}
	wanted.Public, private = certificates.NewKeyPair()
	return wanted, private, nil
}

func (s *server) revokeClientCertificate(w http.ResponseWriter, r *http.Request) error {
	if err := s.Store.RevokeClientCertificate(r.Context(), r.PathValue("workspace"), r.PathValue("serial")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
