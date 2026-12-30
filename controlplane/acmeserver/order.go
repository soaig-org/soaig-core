package acmeserver

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/certificates"
)

// identifier is a name of a certificate. RFC 8738 adds the addresses.
type identifier struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func identify(host string) identifier {
	if net.ParseIP(host) != nil {
		return identifier{"ip", host}
	}
	return identifier{"dns", host}
}

// hostOf returns the only name that a client wants, or nothing: a service has one host.
func hostOf(wanted []identifier) string {
	if len(wanted) == 1 && wanted[0] == identify(wanted[0].Value) {
		return wanted[0].Value
	}
	return ""
}

func (s *server) createOrder(w http.ResponseWriter, r *http.Request, c call) error {
	var wanted struct {
		Identifiers []identifier `json:"identifiers"`
	}
	if json.Unmarshal(c.payload, &wanted) != nil || len(wanted.Identifiers) == 0 {
		return malformed("The payload is not an order.")
	}
	order, err := s.store.CreateRenewalOrder(r.Context(), c.account, hostOf(wanted.Identifiers))
	if errors.Is(err, store.ErrOtherHost) {
		return &problem{http.StatusForbidden, "rejectedIdentifier", "This service only gets a certificate for its host, " + order.Host + "."}
	}
	if err != nil {
		return err
	}
	replyOrder(w, r, http.StatusCreated, order)
	return nil
}

func replyOrder(w http.ResponseWriter, r *http.Request, status int, order store.RenewalOrder) {
	location := address(r, "/orders/"+order.ID)
	document := map[string]any{
		"status": "ready", "expires": order.ExpiresAt.UTC().Format(time.RFC3339), "identifiers": []identifier{identify(order.Host)},
		"authorizations": []string{location + "/authorization"}, "finalize": location + "/finalize",
	}
	if order.Certificate != "" {
		document["status"], document["certificate"] = "valid", location+"/certificate"
	}
	w.Header().Set("Location", location)
	reply(w, status, document)
}

func (s *server) find(r *http.Request, c call) (store.RenewalOrder, error) {
	return s.store.RenewalOrder(r.Context(), c.account, r.PathValue("order"))
}

func (s *server) order(w http.ResponseWriter, r *http.Request, c call) error {
	order, err := s.find(r, c)
	if err != nil {
		return err
	}
	replyOrder(w, r, http.StatusOK, order)
	return nil
}

// authorization shows a challenge that is over: some clients refuse an authorization without
// any, or one whose token is short, even when they have nothing to do.
func (s *server) authorization(w http.ResponseWriter, r *http.Request, c call) error {
	order, err := s.find(r, c)
	if err != nil {
		return err
	}
	reply(w, http.StatusOK, map[string]any{
		"status": "valid", "expires": order.ExpiresAt.UTC().Format(time.RFC3339), "identifier": identify(order.Host),
		"challenges": []map[string]string{{
			"type": "http-01", "status": "valid", "url": address(r, "/orders/"+order.ID+"/authorization"),
			"token": order.ID, "validated": time.Now().UTC().Format(time.RFC3339),
		}},
	})
	return nil
}

func (s *server) finalize(w http.ResponseWriter, r *http.Request, c call) error {
	order, err := s.find(r, c)
	if err != nil {
		return err
	}
	public, err := readKey(c.payload, order.Host)
	if err != nil {
		return err
	}
	if order, err = s.store.FinishRenewalOrder(r.Context(), c.account, order.ID, public); err != nil {
		return err
	}
	replyOrder(w, r, http.StatusOK, order)
	return nil
}

// readKey returns the key of a certificate request. Its names must be the ones of the order.
func readKey(payload []byte, host string) (any, error) {
	var wanted struct {
		Request string `json:"csr"`
	}
	if json.Unmarshal(payload, &wanted) != nil {
		return nil, malformed("The payload holds no certificate request.")
	}
	der, _ := base64.RawURLEncoding.DecodeString(wanted.Request) // ReadRequest refuses the rest
	request, err := certificates.ReadRequest(der)
	if err != nil {
		return nil, &problem{http.StatusBadRequest, "badCSR", "The certificate request is refused: " + err.Error() + "."}
	}
	names := request.DNSNames
	for _, address := range request.IPAddresses {
		names = append(names, address.String())
	}
	if slices.ContainsFunc(names, func(name string) bool { return name != host }) {
		return nil, &problem{http.StatusBadRequest, "badCSR", "The certificate request names something else than the order."}
	}
	return request.PublicKey, nil
}

func (s *server) certificate(w http.ResponseWriter, r *http.Request, c call) error {
	order, err := s.find(r, c)
	if err != nil {
		return err
	}
	if order.Certificate == "" {
		return store.ErrNotFound
	}
	w.Header().Set("Content-Type", "application/pem-certificate-chain")
	_, _ = io.WriteString(w, order.Certificate) // the client left
	return nil
}
