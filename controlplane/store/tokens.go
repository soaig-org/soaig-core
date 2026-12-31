package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Token opens the Admin API to a script, with the rights of its user.
type Token struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// Scope is empty for a token with all the rights of its user.
	Scope string `json:"scope,omitempty"`
}

// ScopeMonitoring is the scope of a token that only opens the monitoring.
const ScopeMonitoring = "monitoring"

// Caller is the user behind a session or a token.
type Caller struct {
	Name string
	Profile
	Rights
	ExpiresAt time.Time
	// Session tells a session from a named token.
	Session bool
	// External is true when the identity provider vouches for the user.
	External bool
	// Scope is the one of the token.
	Scope string
}

// usePrecision is how often the use of a session is written.
const usePrecision = time.Minute

// Authenticate finds the user of a session or a token that has not expired. With idle, a
// session also ends when nobody used it for this long. A token never does.
func (s *Store) Authenticate(ctx context.Context, hash string, idle time.Duration) (Caller, error) {
	var c Caller
	var toNote bool
	err := s.pool.QueryRow(ctx, `SELECT users.name, first_name, last_name, email, administrator, roles, expires_at,
		tokens.name IS NULL, subject IS NOT NULL, scope,
		$2::interval > interval '0' AND tokens.name IS NULL AND last_used_at < now() - $3::interval
		FROM tokens JOIN users ON users.name = user_name WHERE hash = $1 AND expires_at > now()
			AND ($2::interval = interval '0' OR tokens.name IS NOT NULL OR last_used_at > now() - $2::interval)`, hash, idle, usePrecision).
		Scan(&c.Name, &c.FirstName, &c.LastName, &c.Email, &c.Administrator, &c.Roles, &c.ExpiresAt, &c.Session, &c.External, &c.Scope, &toNote)
	if err == nil && toNote {
		_, err = s.pool.Exec(ctx, "UPDATE tokens SET last_used_at = now() WHERE hash = $1", hash)
	}
	return one(c, err)
}

// OpenSession starts a session, and forgets what has expired.
func (s *Store) OpenSession(ctx context.Context, user, hash string, expiresAt time.Time) error {
	return openSession(ctx, s.pool, user, hash, expiresAt)
}

// batcher is a pool or a transaction.
type batcher interface {
	SendBatch(ctx context.Context, batch *pgx.Batch) pgx.BatchResults
}

func openSession(ctx context.Context, b batcher, user, hash string, expiresAt time.Time) error {
	batch := &pgx.Batch{}
	batch.Queue("DELETE FROM tokens WHERE expires_at <= now()")
	batch.Queue("UPDATE users SET last_seen_at = now() WHERE name = $1", user)
	batch.Queue("INSERT INTO tokens (hash, user_name, expires_at) VALUES ($1, $2, $3)", hash, user, expiresAt)
	return b.SendBatch(ctx, batch).Close()
}

// CloseSession ends a session.
func (s *Store) CloseSession(ctx context.Context, hash string) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM tokens WHERE hash = $1", hash)
	return err
}

// Tokens lists the tokens of a user by name, without the sessions.
func (s *Store) Tokens(ctx context.Context, user string) ([]Token, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, created_at, expires_at, scope FROM tokens
		WHERE user_name = $1 AND name IS NOT NULL ORDER BY name COLLATE "C"`, user)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Token])
}

// CreateToken adds a token to a user, with the name, the end date and the scope of wanted.
func (s *Store) CreateToken(ctx context.Context, user, hash string, wanted Token) (Token, error) {
	var token Token
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `INSERT INTO tokens (hash, user_name, name, expires_at, scope) VALUES ($1, $2, $3, $4, $5)
			RETURNING name, created_at, expires_at, scope`, hash, user, wanted.Name, wanted.ExpiresAt, wanted.Scope)
		if err != nil {
			return err
		}
		if token, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Token]); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionCreate, Kind: kindToken, Name: token.Name, After: describeToken(token)})
	})
	if sqlState(err) == uniqueViolation {
		return Token{}, ErrConflict
	}
	return token, err
}

// DeleteToken revokes a token of a user.
func (s *Store) DeleteToken(ctx context.Context, user, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `DELETE FROM tokens WHERE user_name = $1 AND name = $2
			RETURNING name, created_at, expires_at, scope`, user, name)
		if err != nil {
			return err
		}
		token, err := one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Token]))
		if err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Kind: kindToken, Name: name, Before: describeToken(token)})
	})
}

// describeToken returns the document of a token in the audit log, never its hash.
func describeToken(token Token) json.RawMessage {
	document := struct {
		ExpiresAt time.Time `json:"expires_at"`
		Scope     string    `json:"scope,omitempty"`
	}{token.ExpiresAt, token.Scope}
	content, _ := json.Marshal(document) // a date and a string always encode
	return content
}
