package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Workspace isolates the entities of a team or an environment.
type Workspace struct {
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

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
	var workspace Workspace
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "INSERT INTO workspaces (name) VALUES ($1) RETURNING name, created_at", name)
		if err != nil {
			return err
		}
		if workspace, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Workspace]); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionCreate, Workspace: &name, Kind: kindWorkspace, Name: name})
	})
	if sqlState(err) == uniqueViolation {
		return Workspace{}, ErrConflict
	}
	return workspace, err
}

// DeleteWorkspace removes an empty workspace, and the roles that users and
// groups had in it: a new workspace with the same name must not inherit them.
func (s *Store) DeleteWorkspace(ctx context.Context, name string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM workspaces WHERE name = $1", name)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, "UPDATE users SET roles = roles - $1::text WHERE roles ? $1", name); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE groups SET roles = roles - $1::text WHERE roles ? $1", name); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Workspace: &name, Kind: kindWorkspace, Name: name})
	})
	if sqlState(err) == foreignKeyViolation {
		return ErrNotEmpty
	}
	return err
}
