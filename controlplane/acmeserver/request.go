package acmeserver

import (
	"crypto"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-jose/go-jose/v4"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// Signatures of the clients. Those that share a secret are only for the binding.
var signatures = []jose.SignatureAlgorithm{jose.ES256, jose.ES384, jose.ES512, jose.EdDSA, jose.RS256}

// call is a request whose signature is right.
type call struct {
	account store.RenewalAccount
	payload []byte
}

// message is a request before its signature is checked.
type message struct {
	signed *jose.JSONWebSignature
	header jose.Header
}

// parse reads a request signed as RFC 8555, section 6.2 wants it.
func parse(r *http.Request) (message, error) {
	if r.Header.Get("Content-Type") != "application/jose+json" {
		return message{}, &problem{http.StatusUnsupportedMediaType, "malformed", "The type of the content must be application/jose+json."}
	}
	content, err := io.ReadAll(r.Body)
	if err != nil {
		return message{}, err
	}
	signed, err := parseJWS(content, signatures)
	if err != nil {
		return message{}, err
	}
	m := message{signed, signed.Signatures[0].Protected}
	if m.header.ExtraHeaders["url"] != "https://"+r.Host+r.URL.Path {
		return message{}, &problem{http.StatusForbidden, "unauthorized", "The request was signed for another address."}
	}
	return m, nil
}

func parseJWS(content []byte, accepted []jose.SignatureAlgorithm) (*jose.JSONWebSignature, error) {
	signed, err := jose.ParseSignedJSON(string(content), accepted)
	var unexpected *jose.ErrUnexpectedSignatureAlgorithm
	if errors.As(err, &unexpected) {
		return nil, &problem{http.StatusBadRequest, "badSignatureAlgorithm", "Sign with ES256, ES384, ES512, EdDSA or RS256, and the binding with HS256."}
	}
	if err != nil || len(signed.Signatures) != 1 {
		return nil, malformed("The body is not a JSON Web Signature.")
	}
	return signed, nil
}

func (m message) verify(key any) ([]byte, error) {
	payload, err := m.signed.Verify(key)
	if err != nil {
		return nil, &problem{http.StatusForbidden, "unauthorized", "The signature is wrong."}
	}
	return payload, nil
}

// signed runs handle for a request of a known client.
func (s *server) signed(handle func(http.ResponseWriter, *http.Request, call) error) http.Handler {
	return s.handler(func(w http.ResponseWriter, r *http.Request) error {
		m, err := parse(r)
		if err != nil {
			return err
		}
		account, isOurs := accountOf(r, m.header.KeyID)
		if !isOurs {
			return errNoAccount
		}
		key, err := s.keyOf(r, account)
		if err != nil {
			return err
		}
		payload, err := m.verify(key)
		if err != nil {
			return err
		}
		if err := s.useNonce(r, m.header.Nonce); err != nil {
			return err
		}
		return handle(w, r, call{account, payload})
	})
}

var errNoAccount = &problem{http.StatusBadRequest, "accountDoesNotExist", "This account does not exist, or an editor withdrew its secret."}

func (s *server) keyOf(r *http.Request, account store.RenewalAccount) (*jose.JSONWebKey, error) {
	saved, err := s.store.RenewalAccountKey(r.Context(), account)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNoAccount
	}
	if err != nil {
		return nil, err
	}
	var key jose.JSONWebKey
	return &key, json.Unmarshal(saved, &key)
}

// useNonce comes after the signature, so that a stranger writes nothing in the database.
func (s *server) useNonce(r *http.Request, nonce string) error {
	err := s.store.UseRenewalNonce(r.Context(), nonce)
	if errors.Is(err, store.ErrNotFound) {
		return &problem{http.StatusBadRequest, "badNonce", "This nonce is not known, or was used already."}
	}
	return err
}

func thumbprint(key *jose.JSONWebKey) (string, error) {
	sum, err := key.Thumbprint(crypto.SHA256)
	return base64.RawURLEncoding.EncodeToString(sum), err
}
