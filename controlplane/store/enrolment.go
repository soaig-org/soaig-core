package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	kindJoinToken config.Kind = "join_token"
	kindDataPlane config.Kind = "data_plane"
)

// connectedSilence is how long a gateway says nothing before it no longer counts as
// connected, unless it reports so seldom that a longer silence is normal.
const connectedSilence = time.Minute

// isConnected is a condition on data_planes, where $2 is connectedSilence.
var isConnected = fmt.Sprintf("last_seen_at > now() - GREATEST($2::interval, %d * report_period)", missedReports)

var (
	// ErrUsedDatabase is returned when a control plane without keys finds the data of another.
	ErrUsedDatabase = errors.New("the database already belongs to an installation, whose keys are missing")
	// ErrConnected is returned when a gateway with this name is connected.
	ErrConnected = errors.New("a gateway with this name is connected")
	// ErrSharedCertificate is returned when other gateways show the same certificate.
	ErrSharedCertificate = errors.New("other gateways have the same certificate")
)

// CheckUnused refuses a database that a control plane already prepared.
func CheckUnused(ctx context.Context, url string) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	var used bool
	err = conn.QueryRow(ctx, "SELECT to_regclass('schema_migrations') IS NOT NULL").Scan(&used)
	if err == nil && used {
		return ErrUsedDatabase
	}
	return err
}

// JoinToken lets gateways join: one with its name, or those of a cluster.
type JoinToken struct {
	// Name is empty for a token that the control plane wrote in a file.
	Name       string     `json:"name"`
	Cluster    string     `json:"cluster,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// once tells a token that only one gateway may use.
func (t JoinToken) once() bool { return t.Name != "" && t.Cluster == "" }

const joinColumns = "name, COALESCE(cluster, ''), created_at, expires_at, last_used_at"

// JoinTokens lists the ones that still work, by name.
func (s *Store) JoinTokens(ctx context.Context) ([]JoinToken, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+joinColumns+` FROM join_tokens
		WHERE name <> '' AND expires_at > now() AND used_by IS NULL ORDER BY name COLLATE "C"`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[JoinToken])
}

const insertJoinToken = "INSERT INTO join_tokens (hash, name, cluster, expires_at) VALUES ($1, $2, NULLIF($3, ''), $4)"

// CreateJoinToken adds a token, in place of the one with the same name.
func (s *Store) CreateJoinToken(ctx context.Context, hash string, wanted JoinToken) (JoinToken, error) {
	var token JoinToken
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, writeLock); err != nil {
			return err
		}
		if err := refuseConnected(ctx, tx, wanted); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM join_tokens WHERE name = $1 OR expires_at <= now()", wanted.Name); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, insertJoinToken+" RETURNING "+joinColumns, hash, wanted.Name, wanted.Cluster, wanted.ExpiresAt)
		if err != nil {
			return err
		}
		if token, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[JoinToken]); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionCreate, Kind: kindJoinToken, Name: token.Name, After: describeJoinToken(token)})
	})
	if sqlState(err) == foreignKeyViolation { // no such cluster
		return JoinToken{}, ErrNotFound
	}
	return token, err
}

// refuseConnected keeps the name of a gateway that works: the new one would cut it off.
func refuseConnected(ctx context.Context, tx pgx.Tx, wanted JoinToken) error {
	if !wanted.once() {
		return nil
	}
	var connected bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM data_planes WHERE name = $1 AND "+isConnected+")",
		wanted.Name, connectedSilence).Scan(&connected)
	if err == nil && connected {
		return ErrConnected
	}
	return err
}

// CreateLocalJoinToken adds a token for the gateways that read a file of the control plane.
// The previous ones work until they end: a gateway may be using one.
func (s *Store) CreateLocalJoinToken(ctx context.Context, hash string, expiresAt time.Time) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM join_tokens WHERE expires_at <= now()"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, insertJoinToken, hash, "", "", expiresAt)
		return err
	})
}

// DeleteJoinToken revokes a token. The gateways that joined with it stay.
func (s *Store) DeleteJoinToken(ctx context.Context, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "DELETE FROM join_tokens WHERE name = $1 AND name <> '' RETURNING "+joinColumns, name)
		if err != nil {
			return err
		}
		token, err := one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[JoinToken]))
		if err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Kind: kindJoinToken, Name: name, Before: describeJoinToken(token)})
	})
}

// describeJoinToken returns the document of a token in the audit log, never its hash.
func describeJoinToken(token JoinToken) json.RawMessage {
	document := struct {
		Cluster   string    `json:"cluster,omitempty"`
		ExpiresAt time.Time `json:"expires_at"`
	}{token.Cluster, token.ExpiresAt}
	content, _ := json.Marshal(document) // a date and a string always encode
	return content
}

// UseJoinToken returns the token that a gateway presents. key is a fingerprint of the key of
// the gateway: a token that works once still accepts the same key, whose answer may have
// been lost.
func (s *Store) UseJoinToken(ctx context.Context, hash, key string) (JoinToken, error) {
	var token JoinToken
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var usedBy *string
		row := tx.QueryRow(ctx, "SELECT "+joinColumns+", used_by FROM join_tokens WHERE hash = $1 AND expires_at > now() FOR UPDATE", hash)
		_, err := one(0, row.Scan(&token.Name, &token.Cluster, &token.CreatedAt, &token.ExpiresAt, &token.LastUsedAt, &usedBy))
		if err != nil {
			return err
		}
		if usedBy != nil && *usedBy != key {
			return ErrNotFound
		}
		if !token.once() {
			_, err = tx.Exec(ctx, "UPDATE join_tokens SET last_used_at = now() WHERE hash = $1", hash)
			return err
		}
		if usedBy != nil {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE join_tokens SET last_used_at = now(), used_by = $2 WHERE hash = $1", hash, key); err != nil {
			return err
		}
		// The gateway that had this name is replaced.
		return forgetDataPlane(ctx, tx, token.Name)
	})
	return token, err
}

// forgetDataPlane removes a gateway, and refuses its certificate.
func forgetDataPlane(ctx context.Context, tx pgx.Tx, name string) error {
	_, err := tx.Exec(ctx, `WITH gone AS (DELETE FROM data_planes WHERE name = $1 RETURNING certificate_line)
		INSERT INTO removed_certificates (line) SELECT certificate_line FROM gone WHERE certificate_line <> '' ON CONFLICT DO NOTHING`, name)
	return err
}

// RemoveDataPlane removes a gateway, and refuses its certificate from now on.
func (s *Store) RemoveDataPlane(ctx context.Context, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var line, cluster string
		var connected, shared bool
		row := tx.QueryRow(ctx, `SELECT certificate_line, cluster, `+isConnected+`,
			certificate_line <> '' AND EXISTS (SELECT FROM data_planes AS other
				WHERE other.certificate_line = removed.certificate_line AND other.name <> removed.name)
			FROM data_planes AS removed WHERE name = $1 FOR UPDATE OF removed`, name, connectedSilence)
		if _, err := one(0, row.Scan(&line, &cluster, &connected, &shared)); err != nil {
			return err
		}
		switch {
		case line == "" && connected: // a pod: Kubernetes proves its name, and it would come back
			return ErrConnected
		case shared:
			return ErrSharedCertificate
		}
		if err := forgetDataPlane(ctx, tx, name); err != nil {
			return err
		}
		before, _ := json.Marshal(struct { // a string always encodes
			Cluster string `json:"cluster,omitempty"`
		}{cluster})
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Kind: kindDataPlane, Name: name, Before: before})
	})
}

// RemovedCertificates lists the first serial numbers of the certificates to refuse.
func (s *Store) RemovedCertificates(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx, "SELECT line FROM removed_certificates")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}
