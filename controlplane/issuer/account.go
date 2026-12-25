package issuer

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"time"

	"github.com/mholt/acmez/v3"
	"github.com/mholt/acmez/v3/acme"
)

// account is the one of the control plane at an authority.
type account struct {
	client     acmez.Client
	details    acme.Account
	thumbprint string
	registered bool
}

func newKey() *ecdsa.PrivateKey {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader) // never fails
	return key
}

// newAccountKey makes the key of an account that the authority does not know yet.
func newAccountKey() (key []byte, thumbprint string) {
	private := newKey()
	return encodeKey(private), thumbprintOf(private)
}

func thumbprintOf(key *ecdsa.PrivateKey) string {
	details := acme.Account{PrivateKey: key}
	thumbprint, _ := details.Thumbprint() // it knows this kind of key
	return thumbprint
}

func (i *Issuer) accountOf(saved []byte) (*account, error) {
	key, err := decodeKey(saved)
	if err != nil {
		return nil, err
	}
	return &account{
		client: acmez.Client{
			Client: &acme.Client{
				Directory: i.Directory, HTTPClient: i.HTTPClient, UserAgent: "soaig/" + i.Version, PollTimeout: time.Minute,
			},
			ChallengeSolvers: map[string]acmez.Solver{acme.ChallengeTypeHTTP01: answeredByGateways{}},
		},
		// Whoever turns the automatic certificates on accepts the terms of the authority.
		details:    acme.Account{PrivateKey: key, TermsOfServiceAgreed: true},
		thumbprint: thumbprintOf(key),
	}, nil
}

// answeredByGateways has nothing to do for each challenge: the gateways already know the
// thumbprint, and find the token in the request.
type answeredByGateways struct{}

func (answeredByGateways) Present(context.Context, acme.Challenge) error { return nil }
func (answeredByGateways) CleanUp(context.Context, acme.Challenge) error { return nil }

// register is only done when there is something to ask. An authority that already knows the
// key returns its account.
func (a *account) register(ctx context.Context) error {
	if a.registered {
		return nil
	}
	details, err := a.client.NewAccount(ctx, a.details)
	if err != nil {
		return err
	}
	a.details, a.registered = details, true
	return nil
}

// obtain returns a certificate and its new private key, in PEM. current is the one to
// replace, or nil: the authority does not count a renewal in its limits.
func (a *account) obtain(ctx context.Context, host string, current *x509.Certificate) (chain, key []byte, err error) {
	if err := a.register(ctx); err != nil {
		return nil, nil, err
	}
	private := newKey()
	csr, err := acmez.NewCSR(private, []string{host})
	if err != nil {
		return nil, nil, err
	}
	order, err := acmez.OrderParametersFromCSR(a.details, csr)
	if err != nil {
		return nil, nil, err
	}
	order.Replaces = current
	signed, err := a.client.ObtainCertificate(ctx, order)
	if err != nil {
		return nil, nil, err
	}
	if len(signed) == 0 {
		return nil, nil, errors.New("the authority returned no certificate")
	}
	return signed[0].ChainPEM, encodeKey(private), nil
}

// renewalOf returns when to renew a certificate: when the authority says, or once two
// thirds of its life have passed.
func (a *account) renewalOf(ctx context.Context, current *x509.Certificate) time.Time {
	advice, err := a.client.GetRenewalInfo(ctx, current)
	if err == nil && advice.HasWindow() {
		return advice.SelectedTime
	}
	return current.NotBefore.Add(current.NotAfter.Sub(current.NotBefore) * 2 / 3)
}
