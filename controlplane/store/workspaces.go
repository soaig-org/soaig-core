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
	Limits
	CreatedAt time.Time `json:"created_at"`
}

// Limits are what an administrator lets a workspace use. Nil when there is no limit.
type Limits struct {
	// Hosts are the only ones that its routes serve.
	Hosts []string `json:"hosts"`
	// Plugins are the only ones that it may configure.
	Plugins []string `json:"plugins"`
}

const workspaceColumns = "name, hosts, plugins, created_at"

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

// CreateWorkspace adds an empty workspace, with its limits.
func (s *Store) CreateWorkspace(ctx context.Context, name string, limits Limits) (Workspace, error) {
	created, err := s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		workspace, err := queryWorkspace(ctx, tx,
			"INSERT INTO workspaces (name, hosts, plugins) VALUES ($1, $2, $3) RETURNING "+workspaceColumns,
			name, limits.Hosts, limits.Plugins)
		return workspace, AuditEntry{Action: config.ActionCreate}, err
	})
	if sqlState(err) == uniqueViolation {
		return Workspace{}, ErrConflict
	}
	return created, err
}

// LimitWorkspace changes the limits of a workspace. No other write runs between
// the reading of the current ones and the saving of the new ones.
func (s *Store) LimitWorkspace(ctx context.Context, name string, change func(*Limits)) (Workspace, error) {
	return s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		before, err := getWorkspace(ctx, tx, name)
		if err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		limits := before.Limits
		change(&limits)
		after, err := queryWorkspace(ctx, tx,
			"UPDATE workspaces SET hosts = $2, plugins = $3 WHERE name = $1 RETURNING "+workspaceColumns,
			name, limits.Hosts, limits.Plugins)
		return after, AuditEntry{Action: config.ActionUpdate, Before: describeWorkspace(before)}, err
	})
}

// changeWorkspace runs change alone, then checks that every workspace respects its
// limits. The gateways receive the new hosts of the routes that follow their
// workspace.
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
		catalog, err := s.readCatalog(ctx, tx)
		if err != nil {
			return err
		}
		return s.publishIfNeeded(ctx, tx, snapshot, config.FollowsHosts(withProvided(catalog, entities), saved.Name))
	})
	if err != nil {
		return Workspace{}, err
	}
	return saved, nil
}

// limitsOf returns the hosts and the plugins of every workspace.
func limitsOf(ctx context.Context, tx pgx.Tx) (config.HostLimits, config.PluginLimits, error) {
	workspaces, err := listWorkspaces(ctx, tx)
	if err != nil {
		return nil, nil, err
	}
	hosts, plugins := config.HostLimits{}, config.PluginLimits{}
	for _, workspace := range workspaces {
		hosts[workspace.Name] = workspace.Hosts
		plugins[workspace.Name] = workspace.Plugins
	}
	return hosts, plugins, nil
}

func describeWorkspace(w Workspace) json.RawMessage {
	document, _ := json.Marshal(w.Limits) // strings only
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
