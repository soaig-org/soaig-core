// Package store keeps the configuration in PostgreSQL. Every write compiles the
// whole configuration first: a state that cannot be compiled is never committed,
// and each commit publishes a signed snapshot.
package store

import (
	"context"
	"crypto/ed25519"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soaig-org/soaig-core/internal/config"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Channel is the PostgreSQL notification sent when a snapshot is published.
const Channel = "soaig_snapshot"

// Arbitrary keys of the advisory locks that serialize migrations and writes.
const (
	migrationLock = 0x50a16001
	writeLock     = 0x50a16002
)

const keptSnapshots = 100

// Errors that callers turn into HTTP statuses.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
	ErrNotEmpty = errors.New("the workspace is not empty")
)

// Store gives access to the database.
type Store struct {
	pool   *pgxpool.Pool
	signer ed25519.PrivateKey
}

// Snapshot is a published configuration.
type Snapshot struct {
	Version   uint64    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Body      []byte    `json:"-"`
	Signature []byte    `json:"-"`
}

// Workspace isolates the entities of a team or an environment.
type Workspace struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// DataPlane is the last known state of a gateway.
type DataPlane struct {
	Name            string          `json:"name"`
	AgentVersion    string          `json:"agent_version"`
	SnapshotVersion uint64          `json:"snapshot_version"`
	LastError       string          `json:"last_error,omitempty"`
	Status          json.RawMessage `json:"status"`
	FirstSeenAt     time.Time       `json:"first_seen_at"`
	LastSeenAt      time.Time       `json:"last_seen_at"`
}

// Open connects to the database, updates its schema and makes sure that a
// snapshot exists.
func Open(ctx context.Context, url string, signer ed25519.PrivateKey) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	s := &Store{pool: pool, signer: signer}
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
	_, err := s.LatestSnapshot(ctx)
	if errors.Is(err, ErrNotFound) {
		_, err = s.write(ctx, false, func([]config.Entity) ([]config.Change, error) { return nil, nil })
	}
	return err
}

// Close releases the connections.
func (s *Store) Close() { s.pool.Close() }

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

func (s *Store) migrate(ctx context.Context) error {
	files, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(migrationLock)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"); err != nil {
			return err
		}
		for _, file := range files {
			tag, err := tx.Exec(ctx, "INSERT INTO schema_migrations (name) VALUES ($1) ON CONFLICT DO NOTHING", file)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			script, err := migrations.ReadFile(file)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(script)); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		}
		return nil
	})
}

// Workspaces ----------------------------------------------------------------

// Workspaces lists the workspaces by name.
func (s *Store) Workspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.pool.Query(ctx, "SELECT name, created_at FROM workspaces ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Workspace])
}

// Workspace returns one workspace.
func (s *Store) Workspace(ctx context.Context, name string) (Workspace, error) {
	rows, err := s.pool.Query(ctx, "SELECT name, created_at FROM workspaces WHERE name = $1", name)
	if err != nil {
		return Workspace{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Workspace]))
}

// CreateWorkspace adds an empty workspace.
func (s *Store) CreateWorkspace(ctx context.Context, name string) (Workspace, error) {
	rows, err := s.pool.Query(ctx, "INSERT INTO workspaces (name) VALUES ($1) RETURNING name, created_at", name)
	if err != nil {
		return Workspace{}, err
	}
	workspace, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Workspace])
	if code(err) == "23505" { // unique_violation
		return Workspace{}, ErrConflict
	}
	return workspace, err
}

// DeleteWorkspace removes an empty workspace.
func (s *Store) DeleteWorkspace(ctx context.Context, name string) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM workspaces WHERE name = $1", name)
	if code(err) == "23503" { // foreign_key_violation
		return ErrNotEmpty
	}
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func code(err error) string {
	var pgError *pgconn.PgError
	if errors.As(err, &pgError) {
		return pgError.Code
	}
	return ""
}

func one[T any](value T, err error) (T, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return value, ErrNotFound
	}
	return value, err
}

// Entities ------------------------------------------------------------------

const entityColumns = "id::text, workspace, kind, name, spec, created_at, updated_at"

// List returns up to limit entities of a kind, by name, after the given name.
func (s *Store) List(ctx context.Context, workspace string, kind config.Kind, after string, limit int) ([]config.Entity, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+entityColumns+` FROM entities
		WHERE workspace = $1 AND kind = $2 AND name COLLATE "C" > $3 ORDER BY name COLLATE "C" LIMIT $4`,
		workspace, kind, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[config.Entity])
}

// Get returns an entity by name or identifier.
func (s *Store) Get(ctx context.Context, workspace string, kind config.Kind, ref string) (config.Entity, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+entityColumns+` FROM entities
		WHERE workspace = $1 AND kind = $2 AND (name = $3 OR id::text = $3) ORDER BY name = $3 DESC LIMIT 1`,
		workspace, kind, ref)
	if err != nil {
		return config.Entity{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[config.Entity]))
}

// Create adds an entity.
func (s *Store) Create(ctx context.Context, e config.Entity) (config.Entity, error) {
	return s.change(ctx, e, func(_ config.Entity, exists bool) (config.Action, error) {
		if exists {
			return "", ErrConflict
		}
		return config.ActionCreate, nil
	})
}

// Put creates or replaces an entity.
func (s *Store) Put(ctx context.Context, e config.Entity) (config.Entity, error) {
	return s.change(ctx, e, func(_ config.Entity, exists bool) (config.Action, error) {
		if exists {
			return config.ActionUpdate, nil
		}
		return config.ActionCreate, nil
	})
}

// Delete removes an entity. It fails while another entity refers to it.
func (s *Store) Delete(ctx context.Context, workspace string, kind config.Kind, name string) error {
	_, err := s.change(ctx, config.Entity{Workspace: workspace, Kind: kind, Name: name},
		func(_ config.Entity, exists bool) (config.Action, error) {
			if !exists {
				return "", ErrNotFound
			}
			return config.ActionDelete, nil
		})
	return err
}

// change writes one entity, after decide has chosen what to do.
func (s *Store) change(ctx context.Context, e config.Entity, decide func(config.Entity, bool) (config.Action, error)) (config.Entity, error) {
	changes, err := s.write(ctx, false, func(entities []config.Entity) ([]config.Change, error) {
		var current config.Entity
		exists := false
		for _, candidate := range entities {
			if candidate.Workspace == e.Workspace && candidate.Kind == e.Kind && candidate.Name == e.Name {
				current, exists = candidate, true
				break
			}
		}
		action, err := decide(current, exists)
		if err != nil {
			return nil, err
		}
		e.ID = current.ID
		return []config.Change{{Action: action, Kind: e.Kind, Name: e.Name, Entity: e}}, nil
	})
	if err != nil {
		return config.Entity{}, err
	}
	return changes[0].Entity, nil
}

// Apply brings a workspace to the declared state and returns what changed. With
// dryRun, everything is checked and nothing is written.
func (s *Store) Apply(ctx context.Context, d *config.Declaration, dryRun bool) ([]config.Change, error) {
	return s.write(ctx, dryRun, func(entities []config.Entity) ([]config.Change, error) {
		return d.Diff(entities), nil
	})
}

var errDryRun = errors.New("dry run")

// write runs plan on the current entities, checks the result and commits it with
// its snapshot. Writes are serialized, so plan always sees the latest state.
func (s *Store) write(ctx context.Context, dryRun bool, plan func([]config.Entity) ([]config.Change, error)) ([]config.Change, error) {
	var changes []config.Change
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", int64(writeLock)); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+entityColumns+" FROM entities")
		if err != nil {
			return err
		}
		entities, err := pgx.CollectRows(rows, pgx.RowToStructByPos[config.Entity])
		if err != nil {
			return err
		}
		if changes, err = plan(entities); err != nil {
			return err
		}
		if err := save(ctx, tx, changes); err != nil {
			return err
		}

		var version uint64
		if err := tx.QueryRow(ctx, "SELECT nextval('snapshot_version')").Scan(&version); err != nil {
			return err
		}
		snapshot, err := config.Compile(config.ApplyChanges(entities, changes), version)
		if err != nil {
			return err
		}
		if dryRun {
			return errDryRun
		}
		if len(changes) == 0 {
			var published bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM snapshots)").Scan(&published); err != nil || published {
				return err
			}
		}
		return s.publish(ctx, tx, snapshot)
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	return changes, err
}

// save writes the changes, and fills in what the database generates.
func save(ctx context.Context, tx pgx.Tx, changes []config.Change) error {
	for i := range changes {
		e := &changes[i].Entity
		var err error
		switch changes[i].Action {
		case config.ActionCreate:
			err = tx.QueryRow(ctx, `INSERT INTO entities (id, workspace, kind, name, spec)
				VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text, created_at, updated_at`,
				e.Workspace, e.Kind, e.Name, e.Spec).Scan(&e.ID, &e.CreatedAt, &e.UpdatedAt)
		case config.ActionUpdate:
			err = tx.QueryRow(ctx, "UPDATE entities SET spec = $2, updated_at = now() WHERE id = $1 RETURNING created_at, updated_at",
				e.ID, e.Spec).Scan(&e.CreatedAt, &e.UpdatedAt)
		case config.ActionDelete:
			_, err = tx.Exec(ctx, "DELETE FROM entities WHERE id = $1", e.ID)
		}
		if code(err) == "23503" { // foreign_key_violation: the workspace is gone
			return ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) publish(ctx context.Context, tx pgx.Tx, snapshot *config.Snapshot) error {
	body, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO snapshots (version, body, signature) VALUES ($1, $2, $3)",
		snapshot.Version, body, ed25519.Sign(s.signer, body)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM snapshots WHERE version NOT IN (SELECT version FROM snapshots ORDER BY version DESC LIMIT $1)", keptSnapshots); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "SELECT pg_notify($1, $2)", Channel, fmt.Sprint(snapshot.Version))
	return err
}

// Snapshots -----------------------------------------------------------------

// LatestSnapshot returns the active configuration.
func (s *Store) LatestSnapshot(ctx context.Context) (Snapshot, error) {
	rows, err := s.pool.Query(ctx, "SELECT version, created_at, body, signature FROM snapshots ORDER BY version DESC LIMIT 1")
	if err != nil {
		return Snapshot{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Snapshot]))
}

// Listen calls notify after each publication, by any instance. It returns when
// the connection is lost or ctx ends.
func (s *Store) Listen(ctx context.Context, notify func()) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection keeps listening: do not give it back to the pool.
	raw := conn.Hijack()
	defer func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = raw.Close(closing)
	}()
	if _, err := raw.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	// A snapshot may have been published before LISTEN took effect.
	notify()
	for {
		if _, err := raw.WaitForNotification(ctx); err != nil {
			return err
		}
		notify()
	}
}

// Data planes ---------------------------------------------------------------

// SaveDataPlane records a report of a gateway.
func (s *Store) SaveDataPlane(ctx context.Context, d DataPlane) error {
	if len(d.Status) == 0 {
		d.Status = json.RawMessage("{}")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO data_planes (name, agent_version, snapshot_version, last_error, status)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (name) DO UPDATE SET agent_version = excluded.agent_version,
			snapshot_version = excluded.snapshot_version, last_error = excluded.last_error,
			status = excluded.status, last_seen_at = now()`,
		d.Name, d.AgentVersion, d.SnapshotVersion, d.LastError, d.Status)
	return err
}

// DataPlanes lists the gateways that ever reported.
func (s *Store) DataPlanes(ctx context.Context) ([]DataPlane, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, agent_version, snapshot_version, last_error, status, first_seen_at, last_seen_at
		FROM data_planes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DataPlane])
}
