package adminapi

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
)

var errClearText = &apiError{http.StatusForbidden, "clear_text", "A private key must not travel in clear. Use HTTPS, or localhost."}

func (s *server) listCertificates(w http.ResponseWriter, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	list, err := s.Store.Certificates(r.Context(), workspace)
	if err != nil {
		return err
	}
	automatic, err := s.Store.AutomaticCertificates(r.Context(), workspace)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{
		"available": s.Store.KeepsCertificates(), "items": list, "authority": s.CertificateAuthority, "automatic": automatic,
	})
	return nil
}

func (s *server) putCertificate(w http.ResponseWriter, r *http.Request) error {
	if !s.isConfidential(r) {
		return errClearText
	}
	workspace := r.PathValue("workspace")
	hosts, err := s.Store.ServedHosts(r.Context(), workspace)
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	if !config.ValidName(name) {
		return invalidField("name", "is not a valid name")
	}
	var body struct {
		Certificate string `json:"certificate"`
		PrivateKey  string `json:"private_key"`
		Purpose     string `json:"purpose"`
	}
	if err := decode(r, &body); err != nil {
		return err
	}
	var certificate *certificates.Certificate
	switch body.Purpose {
	case "", store.PurposeServer:
		body.Purpose = store.PurposeServer
		certificate, err = readCertificate(body.Certificate, hosts, s.Now())
	case store.PurposeClient:
		certificate, err = readClientCertificate(body.Certificate, s.Now())
	default:
		err = invalidField("purpose", "must be server or client")
	}
	if err != nil {
		return err
	}
	key, err := certificate.ParseKey(body.PrivateKey)
	if err != nil {
		return invalidField("private_key", err.Error())
	}
	saved, err := s.Store.PutCertificate(r.Context(), workspace, name, store.NewCertificate{Purpose: body.Purpose, Chain: certificate.Chain, Key: key})
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, saved)
	return nil
}

// readCertificate refuses a certificate that the gateways would never use.
func readCertificate(content string, hosts []string, now time.Time) (*certificates.Certificate, error) {
	certificate, err := certificates.Parse(content)
	if err == nil {
		err = certificate.Check(now)
	}
	if err != nil {
		return nil, invalidField("certificate", err.Error())
	}
	if len(hosts) == 0 {
		return nil, invalidField("certificate", "needs a workspace with hosts: give it some first, or name them in its routes")
	}
	if len(certificate.Serves(hosts)) == 0 {
		return nil, invalidField("certificate", "names no host of the workspace")
	}
	return certificate, nil
}

// readClientCertificate reads one that the gateways show to services.
func readClientCertificate(content string, now time.Time) (*certificates.Certificate, error) {
	certificate, err := certificates.Parse(content)
	if err == nil {
		err = certificate.CheckClient(now)
	}
	if err != nil {
		return nil, invalidField("certificate", err.Error())
	}
	return certificate, nil
}

func (s *server) deleteCertificate(w http.ResponseWriter, r *http.Request) error {
	workspace := r.PathValue("workspace")
	if err := s.requireWorkspace(r.Context(), workspace); err != nil {
		return err
	}
	if err := s.Store.DeleteCertificate(r.Context(), workspace, r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// isConfidential tells whether a request came without crossing a network in clear, as far
// as the control plane can know: in HTTPS, through the one of a trusted proxy, or on one machine.
// Behind the published port of a container, only the name that the client used tells it.
// This prevents a mistake, not an attack: a client can always send what it wants.
func (s *server) isConfidential(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if scheme := s.Addresses.forwardedScheme(r); scheme != "" {
		return strings.EqualFold(scheme, "https")
	}
	return peerOf(r).IsLoopback() || isLocal(r.Host)
}

// isHTTPS tells whether the client surely came in HTTPS.
func (s *server) isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(s.Addresses.forwardedScheme(r), "https")
}

func isLocal(host string) bool {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	address, _ := netip.ParseAddr(strings.Trim(host, "[]"))
	return host == "localhost" || address.IsLoopback()
}
