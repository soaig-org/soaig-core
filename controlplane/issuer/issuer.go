// Package issuer obtains and renews the certificates of the workspaces from an authority
// that speaks ACME, such as Let's Encrypt. The gateways prove that they serve a host: they
// answer with the thumbprint of the account, which the control plane gives them before it
// asks for anything.
package issuer

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"

	"github.com/mholt/acmez/v3/acme"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// LetsEncrypt is the authority when nobody chooses another one.
const LetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"

const (
	period = 10 * time.Second
	// The authority limits the failures: five an hour for one host and one account.
	firstRetry = time.Hour
	lastRetry  = 24 * time.Hour
	// Nothing was asked to the authority: a new record in the DNS deserves another look soon.
	unreadyRetry = 5 * time.Minute
	// How often to ask the authority when it wants its certificates renewed. A mass
	// revocation brings this date forward.
	reviewPeriod = 6 * time.Hour
	// attemptTimeout is shorter than the time for which the store reserves a host.
	attemptTimeout = 5 * time.Minute
	maxProblem     = 500
)

// Store keeps the certificates.
type Store interface {
	PlanCertificates(ctx context.Context, directory string) (int, error)
	AuthorityKey(ctx context.Context, directory string, create func() (key []byte, thumbprint string)) ([]byte, error)
	TakeCertificate(ctx context.Context) (store.DueCertificate, error)
	SaveCertificate(ctx context.Context, signed store.SignedCertificate) error
	PostponeCertificate(ctx context.Context, host, problem string, nextAt time.Time) error
}

// Issuer asks for the certificates.
type Issuer struct {
	Store Store
	// Directory is the address of the authority.
	Directory string
	// Version is announced to the authority.
	Version string
	Logger  *slog.Logger
	// HTTPClient is replaced by the tests.
	HTTPClient *http.Client
	// Proxy tells which proxy the control plane uses, if any.
	Proxy func(*http.Request) (*url.URL, error)
	// CheckPause is the time between two looks at a gateway that does not answer yet.
	CheckPause time.Duration
}

// New returns an issuer ready to run.
func New(s Store, directory, version string, logger *slog.Logger) *Issuer {
	return &Issuer{
		Store: s, Directory: directory, Version: version, Logger: logger,
		HTTPClient: &http.Client{Timeout: 30 * time.Second}, Proxy: http.ProxyFromEnvironment, CheckPause: 5 * time.Second,
	}
}

// Run works until ctx ends. Several instances of the control plane share the hosts.
func (i *Issuer) Run(ctx context.Context) {
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		if err := i.Pass(ctx); err != nil && ctx.Err() == nil {
			i.Logger.Error("cannot look at the automatic certificates", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Pass looks at every host that is due.
func (i *Issuer) Pass(ctx context.Context) error {
	wanted, err := i.Store.PlanCertificates(ctx, i.Directory)
	if err != nil || wanted == 0 {
		return err
	}
	saved, err := i.Store.AuthorityKey(ctx, i.Directory, newAccountKey)
	if err != nil {
		return fmt.Errorf("the key of the account: %w", err)
	}
	account, err := i.accountOf(saved)
	if err != nil {
		return err
	}
	for {
		due, err := i.Store.TakeCertificate(ctx)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := i.look(ctx, account, due); err != nil {
			return err
		}
	}
}

// look renews or obtains a certificate, if it is time to. It only returns the errors of
// the store.
func (i *Issuer) look(ctx context.Context, account *account, due store.DueCertificate) error {
	attempt, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()
	current := leafOf(due.Chain)
	if current != nil {
		if at := account.renewalOf(attempt, current); at.After(time.Now()) {
			return i.Store.PostponeCertificate(ctx, due.Host, "", earliest(at, time.Now().Add(reviewPeriod)))
		}
	}
	chain, key, err := i.obtain(attempt, account, due.Host, current)
	if ctx.Err() != nil {
		return ctx.Err() // it stops: another instance takes the host again later
	}
	if err != nil {
		retry := time.Now().Add(delayAfter(due.Failures, err))
		i.Logger.Warn("no certificate for a host", "host", due.Host, "error", err, "retry_at", retry)
		return i.Store.PostponeCertificate(ctx, due.Host, problemOf(err), retry)
	}
	i.Logger.Info("certificate obtained", "host", due.Host, "authority", i.Directory)
	return i.Store.SaveCertificate(ctx, store.SignedCertificate{
		Host: due.Host, Directory: i.Directory, Chain: string(chain), Key: key, NextAt: time.Now().Add(jitter(reviewPeriod)),
	})
}

func (i *Issuer) obtain(ctx context.Context, account *account, host string, current *x509.Certificate) (chain, key []byte, err error) {
	if err := i.checkGateways(ctx, host, account.thumbprint); err != nil {
		return nil, nil, err
	}
	return account.obtain(ctx, host, current)
}

// delayAfter grows with the failures before this one.
func delayAfter(failures int, err error) time.Duration {
	var unready *unreadyError
	if errors.As(err, &unready) {
		return unreadyRetry
	}
	return jitter(time.Duration(min(float64(lastRetry), float64(firstRetry)*math.Pow(2, float64(failures)))))
}

// jitter adds a tenth at most, so that the hosts do not all come back at once.
func jitter(d time.Duration) time.Duration {
	return d + rand.N(d/10) // #nosec G404 -- not a secret
}

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// problemOf is what the administrators read.
func problemOf(err error) string {
	text := err.Error()
	var refused acme.Problem
	if errors.As(err, &refused) && refused.Detail != "" {
		text = "The authority refused: " + refused.Detail
	}
	if characters := []rune(text); len(characters) > maxProblem {
		text = string(characters[:maxProblem]) + "…"
	}
	return text
}

// leafOf returns nil without certificate.
func leafOf(chain string) *x509.Certificate {
	block, _ := pem.Decode([]byte(chain))
	if block == nil {
		return nil
	}
	leaf, _ := x509.ParseCertificate(block.Bytes) // the store only keeps what was read once
	return leaf
}

// encodeKey and decodeKey use the format of every private key in the database.
func encodeKey(key *ecdsa.PrivateKey) []byte {
	der, _ := x509.MarshalPKCS8PrivateKey(key) // it knows this kind of key
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func decodeKey(content []byte) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode(content)
	if block == nil {
		return nil, errors.New("the key of the account is damaged")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if private, ok := key.(*ecdsa.PrivateKey); ok {
		return private, nil
	}
	return nil, fmt.Errorf("the key of the account is damaged: %w", err)
}
