// Package store keeps the configuration in PostgreSQL. Every write compiles the
// whole configuration first: a state that cannot be compiled is never committed,
// and each commit publishes a signed snapshot.
package store

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/pki"
)

// Arbitrary keys of the advisory locks that serialize migrations, writes and problems.
const (
	migrationLock int64 = 0x50a16001
	writeLock     int64 = 0x50a16002
	problemLock   int64 = 0x50a16003
	forwardLock   int64 = 0x50a16004
	liveLock      int64 = 0x50a16005
)

// Error codes of PostgreSQL.
const (
	foreignKeyViolation = "23503"
	uniqueViolation     = "23505"
)

// Errors that callers turn into HTTP statuses.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
	ErrNotEmpty = errors.New("the workspace is not empty")
	ErrInUse    = errors.New("the cluster still has gateways")
	ErrExternal = errors.New("the identity provider manages this user")
	ErrNoRole   = errors.New("no group of this person has a role")
	// ErrEmailTaken is returned when another user signs in with the address.
	ErrEmailTaken = errors.New("another user has this address")
	// ErrNoManager is returned when the manager of a workspace is not a user.
	ErrNoManager = errors.New("the manager is not a user")
	// ErrTooManySignUps is returned when too many links wait for their owner.
	ErrTooManySignUps = errors.New("too many people are signing up")
	// ErrWrongCode is returned when the code of a second factor is not the right one.
	ErrWrongCode = errors.New("the code is wrong")
	// ErrTooManyCodes is returned while a user must wait before another code.
	ErrTooManyCodes = errors.New("too many wrong codes")
	// ErrTooManyEmails is returned when a user leaves too many codes without answer.
	ErrTooManyEmails = errors.New("too many codes were sent")
	// ErrCertificateInUse is returned when a service still names the certificate.
	ErrCertificateInUse = errors.New("a service shows this certificate")
	// ErrAuthorityInUse is returned when the clients of a workspace need this authority.
	ErrAuthorityInUse = errors.New("the workspace asks for the certificates of this authority")
	// ErrServerAuthorityInUse is returned when a service trusts this authority.
	ErrServerAuthorityInUse = errors.New("a service trusts this authority")
	// ErrFormerAuthority is returned when the authority before the current one is still accepted.
	ErrFormerAuthority = errors.New("the former authority is still accepted")
	// ErrUnreadableAuthority is returned when another encryption key sealed the authority.
	ErrUnreadableAuthority = errors.New("the key of the authority cannot be read")
	// ErrNoEncryptionKey is returned when a private key cannot be encrypted, or read.
	ErrNoEncryptionKey = errors.New("the control plane has no encryption key")
)

// Store gives access to the database.
type Store struct {
	pool    *pgxpool.Pool
	bundled *config.Catalog
	signer  pki.SigningKeys
	// keys is nil when the private keys of certificates and the authenticators cannot be kept, see UseKeys.
	keys *keyring.Keyring
	// publishers are the marketplaces whose programs this control plane may run, see TrustPublishers.
	publishers marketplace.Keys
	// extended is what readCatalog returned the last time.
	extended atomic.Pointer[extendedCatalog]
}

// Open connects to the database, updates its schema and makes sure that a
// snapshot exists. catalog holds the plugins that are not installed from a marketplace.
func Open(ctx context.Context, url string, catalog *config.Catalog, signer pki.SigningKeys) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	s := &Store{pool: pool, bundled: catalog, signer: signer}
	if err := s.prepare(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) prepare(ctx context.Context) error {
	if err := s.migrate(ctx); err != nil {
		return fmt.Errorf("migrating the database: %w", err)
	}
	latest, err := s.LatestSnapshot(ctx)
	if errors.Is(err, ErrNotFound) {
		_, err = s.write(ctx, false, func([]config.Entity) ([]config.Change, error) { return nil, nil })
		return err
	}
	if err != nil {
		return err
	}
	return s.signAgain(ctx, latest)
}

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func lock(ctx context.Context, tx pgx.Tx, key int64) error {
	_, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", key)
	return err
}

// sqlState is the PostgreSQL code of an error, empty for the other errors.
func sqlState(err error) string {
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) {
		return pgError.Code
	}
	return ""
}

// one turns the absence of a row into ErrNotFound.
func one[T any](value T, err error) (T, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return value, ErrNotFound
	}
	return value, err
}
