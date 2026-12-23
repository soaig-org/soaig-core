package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const kindGroup config.Kind = "group"

// Group gives rights to the people that the OpenID Connect provider puts in it.
type Group struct {
	Name string `json:"name"`
	Rights
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const selectGroups = "SELECT name, administrator, roles, created_at, updated_at FROM groups"

func queryGroups(ctx context.Context, q querier, sql string, args ...any) ([]Group, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Group, error) {
		var g Group
		err := row.Scan(&g.Name, &g.Administrator, &g.Roles, &g.CreatedAt, &g.UpdatedAt)
		return g, err
	})
}

// getGroup returns nil when there is no such group.
func getGroup(ctx context.Context, q querier, name string) (*Group, error) {
	found, err := queryGroups(ctx, q, selectGroups+" WHERE name = $1", name)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

// Groups lists the groups by name.
func (s *Store) Groups(ctx context.Context) ([]Group, error) {
	return queryGroups(ctx, s.pool, selectGroups+` ORDER BY name COLLATE "C"`)
}

// Group returns one group.
func (s *Store) Group(ctx context.Context, name string) (Group, error) {
	found, err := getGroup(ctx, s.pool, name)
	if err != nil {
		return Group{}, err
	}
	if found == nil {
		return Group{}, ErrNotFound
	}
	return *found, nil
}

// PutGroup creates or replaces a group.
func (s *Store) PutGroup(ctx context.Context, name string, rights Rights) (Group, error) {
	var saved Group
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := getGroup(ctx, tx, name)
		if err != nil {
			return err
		}
		entry := AuditEntry{Action: config.ActionCreate, Kind: kindGroup, Name: name, After: describe(rights, changes{})}
		if before != nil {
			entry.Action, entry.Before = config.ActionUpdate, describe(before.Rights, changes{})
		}
		groups, err := queryGroups(ctx, tx, `INSERT INTO groups (name, administrator, roles) VALUES ($1, $2, COALESCE($3::jsonb, '{}'))
			ON CONFLICT (name) DO UPDATE SET administrator = $2, roles = excluded.roles, updated_at = now()
			RETURNING name, administrator, roles, created_at, updated_at`, name, rights.Administrator, rights.Roles)
		if err != nil {
			return err
		}
		saved = groups[0]
		if err := closeExternalSessions(ctx, tx); err != nil {
			return err
		}
		return record(ctx, tx, entry)
	})
	return saved, err
}

// DeleteGroup removes a group and the rights that it gave.
func (s *Store) DeleteGroup(ctx context.Context, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := getGroup(ctx, tx, name)
		if err != nil {
			return err
		}
		if before == nil {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, "DELETE FROM groups WHERE name = $1", name); err != nil {
			return err
		}
		if err := closeExternalSessions(ctx, tx); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Kind: kindGroup, Name: name, Before: describe(before.Rights, changes{})})
	})
}

// closeExternalSessions makes the people of the provider sign in again: that is
// when their rights are computed. Codes go first, so that none becomes a session
// in between.
func closeExternalSessions(ctx context.Context, tx pgx.Tx) error {
	if _, err := tx.Exec(ctx, "DELETE FROM sign_in_codes"); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "DELETE FROM tokens USING users WHERE user_name = users.name AND subject IS NOT NULL")
	return err
}
