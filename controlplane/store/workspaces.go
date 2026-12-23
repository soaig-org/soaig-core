package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Workspace isolates the entities of a team or an environment.
type Workspace struct {
	Name string `json:"name"`
	// Hosts are the only ones that its routes serve. Nil when there is no limit.
	Hosts     []string  `json:"hosts"`
	CreatedAt time.Time `json:"created_at"`
}

const workspaceColumns = "name, hosts, created_at"

func listWorkspaces(ctx context.Context, q querier) ([]Workspace, error) {
	rows, err := q.Query(ctx, "SELECT "+workspaceColumns+" FROM workspaces ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Workspace])
}

// queryWorkspace runs a statement that returns one workspace.
func queryWorkspace(ctx context.Context, q querier, sql string, args ...any) (Workspace, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return Workspace{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Workspace]))
}

func getWorkspace(ctx context.Context, q querier, name string) (Workspace, error) {
	return queryWorkspace(ctx, q, "SELECT "+workspaceColumns+" FROM workspaces WHERE name = $1", name)
}

// Workspaces lists the workspaces by name.
func (s *Store) Workspaces(ctx context.Context) ([]Workspace, error) {
	return listWorkspaces(ctx, s.pool)
}

// Workspace returns one workspace.
func (s *Store) Workspace(ctx context.Context, name string) (Workspace, error) {
	return getWorkspace(ctx, s.pool, name)
}

// CreateWorkspace adds an empty workspace, limited to these hosts unless they are nil.
func (s *Store) CreateWorkspace(ctx context.Context, name string, hosts []string) (Workspace, error) {
	created, err := s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		workspace, err := queryWorkspace(ctx, tx,
			"INSERT INTO workspaces (name, hosts) VALUES ($1, $2) RETURNING "+workspaceColumns, name, hosts)
		return workspace, AuditEntry{Action: config.ActionCreate}, err
	})
	if sqlState(err) == uniqueViolation {
		return Workspace{}, ErrConflict
	}
	return created, err
}

// LimitWorkspace replaces the hosts that a workspace may serve. Nil removes the limit.
func (s *Store) LimitWorkspace(ctx context.Context, name string, hosts []string) (Workspace, error) {
	return s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		before, err := getWorkspace(ctx, tx, name)
		if err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		after, err := queryWorkspace(ctx, tx,
			"UPDATE workspaces SET hosts = $2 WHERE name = $1 RETURNING "+workspaceColumns, name, hosts)
		return after, AuditEntry{Action: config.ActionUpdate, Before: describeWorkspace(before)}, err
	})
}

// changeWorkspace runs change alone, then checks that the routes of every workspace
// respect the limits. The gateways receive the new hosts of the routes that follow
// their workspace.
func (s *Store) changeWorkspace(ctx context.Context, change func(pgx.Tx) (Workspace, AuditEntry, error)) (Workspace, error) {
	var saved Workspace
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		var entry AuditEntry
		if saved, entry, err = change(tx); err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, entities)
		if err != nil {
			return err
		}
		entry.Workspace, entry.Kind, entry.Name, entry.After = &saved.Name, kindWorkspace, saved.Name, describeWorkspace(saved)
		if err := record(ctx, tx, entry); err != nil {
			return err
		}
		return s.publishIfNeeded(ctx, tx, snapshot, config.FollowsHosts(s.withProvided(entities), saved.Name))
	})
	if err != nil {
		return Workspace{}, err
	}
	return saved, nil
}

// hostLimits returns the hosts of every workspace.
func hostLimits(ctx context.Context, tx pgx.Tx) (config.HostLimits, error) {
	workspaces, err := listWorkspaces(ctx, tx)
	if err != nil {
		return nil, err
	}
	limits := config.HostLimits{}
	for _, workspace := range workspaces {
		limits[workspace.Name] = workspace.Hosts
	}
	return limits, nil
}

func describeWorkspace(w Workspace) json.RawMessage {
	document, _ := json.Marshal(map[string][]string{"hosts": w.Hosts}) // strings only
	return document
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
