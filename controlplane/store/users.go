package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Role is what a user may do in a workspace.
type Role string

// Roles, from the strongest to the weakest.
const (
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
)

// EveryWorkspace is the name that stands for all the workspaces in the roles.
const EveryWorkspace = "*"

// Rights are what a user may do. An administrator may do everything.
type Rights struct {
	Administrator bool            `json:"administrator"`
	Roles         map[string]Role `json:"roles"`
}

func (r Rights) none() bool { return !r.Administrator && len(r.Roles) == 0 }

// In returns the role in a workspace, empty when there is none.
func (r Rights) In(workspace string) Role {
	if r.Administrator {
		return RoleEditor
	}
	if role, found := r.Roles[workspace]; found {
		return role
	}
	return r.Roles[EveryWorkspace]
}

// User is a person who may use the Admin API.
type User struct {
	Name string `json:"name"`
	Rights
	// External is true when the identity provider vouches for the user, who then
	// has no password, and the rights of their groups.
	External   bool       `json:"external"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

const userColumns = "name, administrator, roles, created_at, updated_at, last_seen_at, subject IS NOT NULL"

func scanUser(row pgx.CollectableRow) (User, error) {
	var u User
	err := row.Scan(&u.Name, &u.Administrator, &u.Roles, &u.CreatedAt, &u.UpdatedAt, &u.LastSeenAt, &u.External)
	return u, err
}

// Users returns up to limit users, by name, after the given name.
func (s *Store) Users(ctx context.Context, after string, limit int) ([]User, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+userColumns+` FROM users
		WHERE name COLLATE "C" > $1 ORDER BY name COLLATE "C" LIMIT $2`, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanUser)
}

// User returns one user.
func (s *Store) User(ctx context.Context, name string) (User, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+userColumns+" FROM users WHERE name = $1", name)
	if err != nil {
		return User{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, scanUser))
}

// PasswordHash returns the hash of the password of a user.
func (s *Store) PasswordHash(ctx context.Context, name string) (string, error) {
	var hash string
	err := s.pool.QueryRow(ctx, "SELECT password_hash FROM users WHERE name = $1", name).Scan(&hash)
	return one(hash, err)
}

// CreateUser adds a user.
func (s *Store) CreateUser(ctx context.Context, name string, rights Rights, passwordHash string) (User, error) {
	var user User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `INSERT INTO users (name, password_hash, administrator, roles)
			VALUES ($1, $2, $3, COALESCE($4::jsonb, '{}')) RETURNING `+userColumns, name, passwordHash, rights.Administrator, rights.Roles)
		if err != nil {
			return err
		}
		if user, err = pgx.CollectExactlyOneRow(rows, scanUser); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionCreate, Kind: kindUser, Name: name, After: describe(user.Rights, false)})
	})
	if sqlState(err) == uniqueViolation {
		return User{}, ErrConflict
	}
	return user, err
}

// UpdateUser replaces the rights of a user. A new password, if any, closes the
// sessions of the user.
func (s *Store) UpdateUser(ctx context.Context, name string, rights Rights, passwordHash string) (User, error) {
	var user User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := lockUser(ctx, tx, name)
		if err != nil {
			return err
		}
		if before.External {
			return ErrExternal
		}
		rows, err := tx.Query(ctx, `UPDATE users SET administrator = $2, roles = COALESCE($3::jsonb, '{}'), updated_at = now()
			WHERE name = $1 RETURNING `+userColumns, name, rights.Administrator, rights.Roles)
		if err != nil {
			return err
		}
		if user, err = pgx.CollectExactlyOneRow(rows, scanUser); err != nil {
			return err
		}
		if passwordHash != "" {
			if err := replacePassword(ctx, tx, name, passwordHash, ""); err != nil {
				return err
			}
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionUpdate, Kind: kindUser, Name: name,
			Before: describe(before.Rights, false), After: describe(user.Rights, passwordHash != ""),
		})
	})
	return user, err
}

// ChangePassword replaces the password of a user, and closes the sessions other
// than the one that has this hash.
func (s *Store) ChangePassword(ctx context.Context, name, passwordHash, session string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		user, err := lockUser(ctx, tx, name)
		if err != nil {
			return err
		}
		if err := replacePassword(ctx, tx, name, passwordHash, session); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionUpdate, Kind: kindUser, Name: name,
			Before: describe(user.Rights, false), After: describe(user.Rights, true),
		})
	})
}

// DeleteUser removes a user with their sessions and tokens.
func (s *Store) DeleteUser(ctx context.Context, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		user, err := lockUser(ctx, tx, name)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM users WHERE name = $1", name); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Kind: kindUser, Name: name, Before: describe(user.Rights, false)})
	})
}

// lockUser reads a user that the transaction is about to change.
func lockUser(ctx context.Context, tx pgx.Tx, name string) (User, error) {
	rows, err := tx.Query(ctx, "SELECT "+userColumns+" FROM users WHERE name = $1 FOR UPDATE", name)
	if err != nil {
		return User{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, scanUser))
}

func replacePassword(ctx context.Context, tx pgx.Tx, name, passwordHash, keptSession string) error {
	if _, err := tx.Exec(ctx, "UPDATE users SET password_hash = $2, updated_at = now() WHERE name = $1", name, passwordHash); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "DELETE FROM tokens WHERE user_name = $1 AND name IS NULL AND hash <> $2", name, keptSession)
	return err
}

// describe returns the document of a user in the audit log. It tells that a
// password changed, never anything about the password itself.
func describe(rights Rights, passwordChanged bool) json.RawMessage {
	document := struct {
		Rights
		PasswordChanged bool `json:"password_changed,omitempty"`
	}{rights, passwordChanged}
	content, _ := json.Marshal(document) // booleans and strings always encode
	return content
}
