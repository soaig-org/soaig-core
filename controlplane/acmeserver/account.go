package acmeserver

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-jose/go-jose/v4"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

func addressOfAccount(r *http.Request, thumbprint string) string {
	return address(r, "/account/"+thumbprint)
}

// accountOf reads the address of an account, and tells whether it is one of this directory.
func accountOf(r *http.Request, address string) (store.RenewalAccount, bool) {
	thumbprint, isOurs := strings.CutPrefix(address, addressOfAccount(r, ""))
	return accountWith(r, thumbprint), isOurs
}

func accountWith(r *http.Request, thumbprint string) store.RenewalAccount {
	return store.RenewalAccount{Workspace: r.PathValue("workspace"), Service: r.PathValue("service"), Thumbprint: thumbprint}
}

type accountRequest struct {
	OnlyReturnExisting bool            `json:"onlyReturnExisting"`
	Binding            json.RawMessage `json:"externalAccountBinding"`
}

// openAccount creates an account, or finds the one of the key.
func (s *server) openAccount(w http.ResponseWriter, r *http.Request) error {
	m, err := parse(r)
	if err != nil {
		return err
	}
	key := m.header.JSONWebKey
	if key == nil || !key.IsPublic() {
		return malformed("The request must hold the public key of the account.")
	}
	payload, err := m.verify(key)
	if err != nil {
		return err
	}
	var wanted accountRequest
	if json.Unmarshal(payload, &wanted) != nil {
		return malformed("The payload is not a request of account.")
	}
	name, err := thumbprint(key)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if _, err := s.keyOf(r, accountWith(r, name)); errors.Is(err, errNoAccount) && !wanted.OnlyReturnExisting {
		status = http.StatusCreated
		if err := s.bind(r, wanted.Binding, key, name); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if err := s.useNonce(r, m.header.Nonce); err != nil {
		return err
	}
	w.Header().Set("Location", addressOfAccount(r, name))
	reply(w, status, accountDocument)
	return nil
}

var accountDocument = map[string]string{"status": "valid"}

// bind saves the account of a client that knows the secret of the service, see RFC 8555,
// section 7.3.4.
func (s *server) bind(r *http.Request, binding json.RawMessage, key *jose.JSONWebKey, name string) error {
	if len(binding) == 0 {
		return &problem{http.StatusForbidden, "externalAccountRequired", "Give the identifier and the secret that the portal of Soaig showed for this service."}
	}
	refused := &problem{http.StatusForbidden, "unauthorized", "The identifier or the secret is not the one of this service."}
	signed, err := parseJWS(binding, []jose.SignatureAlgorithm{jose.HS256})
	if err != nil {
		return err
	}
	header := signed.Signatures[0].Protected
	secret, err := s.store.RenewalSecret(r.Context(), r.PathValue("workspace"), r.PathValue("service"), header.KeyID)
	if errors.Is(err, store.ErrNotFound) {
		return refused
	}
	if err != nil {
		return err
	}
	bound, err := signed.Verify(secret)
	if err != nil || header.ExtraHeaders["url"] != address(r, "/account") || !isKey(bound, name) {
		return refused
	}
	public, err := key.MarshalJSON()
	if err != nil {
		return err
	}
	return s.store.SaveRenewalAccount(r.Context(), header.KeyID, name, public)
}

func isKey(document []byte, name string) bool {
	var key jose.JSONWebKey
	if json.Unmarshal(document, &key) != nil {
		return false
	}
	found, err := thumbprint(&key)
	return err == nil && found == name
}

func (s *server) account(w http.ResponseWriter, r *http.Request, c call) error {
	if c.account.Thumbprint != r.PathValue("account") {
		return errNoAccount
	}
	var change struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(c.payload, &change) == nil && change.Status != "" {
		return unsupported(w, r, c)
	}
	reply(w, http.StatusOK, accountDocument)
	return nil
}
