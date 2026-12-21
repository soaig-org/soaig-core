package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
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
	rows, err := s.pool.Query(ctx, "INSERT INTO workspaces (name) VALUES ($1) RETURNING name, created_at", name)
	if err != nil {
		return Workspace{}, err
	}
	workspace, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Workspace])
	if sqlState(err) == uniqueViolation {
		return Workspace{}, ErrConflict
	}
	return workspace, err
}

// DeleteWorkspace removes an empty workspace.
func (s *Store) DeleteWorkspace(ctx context.Context, name string) error {
	tag, err := s.pool.Exec(ctx, "DELETE FROM workspaces WHERE name = $1", name)
	if sqlState(err) == foreignKeyViolation {
		return ErrNotEmpty
	}
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
