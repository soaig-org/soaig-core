package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Role is what a user may do in a workspace.
type Role string

// Roles, from the strongest to the weakest.
const (
	RoleEditor Role = "editor"
	RoleViewer Role = "viewer"
	// RoleNone closes a workspace to a user whose general role opens the others.
	RoleNone Role = "none"
)

// EveryWorkspace is the name that stands for all the workspaces in the roles.
const EveryWorkspace = "*"

// Rights are what a user may do. An administrator may do everything.
type Rights struct {
	Administrator bool            `json:"administrator"`
	Roles         map[string]Role `json:"roles"`
}

// none tells whether these rights open nothing.
func (r Rights) none() bool {
	for _, role := range r.Roles {
		if role != RoleNone {
			return false
		}
	}
	return !r.Administrator
}

// ReadsAll tells whether no workspace is closed, the next ones included.
func (r Rights) ReadsAll() bool {
	if r.Administrator {
		return true
	}
	for _, role := range r.Roles {
		if role == RoleNone {
			return false
		}
	}
	return r.Roles[EveryWorkspace] != ""
}

// In returns the role in a workspace, empty when there is none. The one of the
// workspace itself replaces the general one, of EveryWorkspace.
func (r Rights) In(workspace string) Role {
	if r.Administrator {
		return RoleEditor
	}
	role, found := r.Roles[workspace]
	if !found {
		role = r.Roles[EveryWorkspace]
	}
	if role == RoleNone {
		return ""
	}
	return role
}

// Profile says who a user is, to the people who manage the accounts.
type Profile struct {
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Email     string `json:"email,omitempty"`
}

// ProfileUpdate changes the fields of a profile that are not nil.
type ProfileUpdate struct {
	FirstName *string `json:"first_name"`
	LastName  *string `json:"last_name"`
	Email     *string `json:"email"`
}

// User is a person who may use the Admin API.
type User struct {
	Name string `json:"name"`
	Profile
	Rights
	// External is true when the identity provider vouches for the user, who then
	// has no password, and the rights of their groups.
	External bool `json:"external"`
	// Authenticator is true once the user added an application, for the second factor.
	Authenticator bool `json:"authenticator"`

	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
}

const userColumns = "name, first_name, last_name, email, administrator, roles, created_at, updated_at, last_seen_at, subject IS NOT NULL, " +
	"EXISTS (SELECT FROM authenticators WHERE user_name = users.name)"

func scanUser(row pgx.CollectableRow) (User, error) {
	var u User
	err := row.Scan(&u.Name, &u.FirstName, &u.LastName, &u.Email, &u.Administrator, &u.Roles,
		&u.CreatedAt, &u.UpdatedAt, &u.LastSeenAt, &u.External, &u.Authenticator)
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

// Credentials are what a user signs in with.
type Credentials struct{ Name, PasswordHash string }

// Credentials finds the user who signs in with this name or this address, among
// those who have a password. The name of a local user never looks like an address.
func (s *Store) Credentials(ctx context.Context, login string) (Credentials, error) {
	var found Credentials
	err := s.pool.QueryRow(ctx, `SELECT name, password_hash FROM users
		WHERE subject IS NULL AND (name = $1 OR email = $1 AND email <> '')`, login).Scan(&found.Name, &found.PasswordHash)
	return one(found, err)
}

// CreateUser adds a user.
func (s *Store) CreateUser(ctx context.Context, name string, profile Profile, rights Rights, passwordHash string) (User, error) {
	var user User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		user, err = insertUser(ctx, tx, newUser{name, profile, rights, passwordHash})
		return err
	})
	return user, userConflict(err)
}

// newUser is a user who has a password.
type newUser struct {
	name         string
	profile      Profile
	rights       Rights
	passwordHash string
}

func insertUser(ctx context.Context, tx pgx.Tx, u newUser) (User, error) {
	rows, err := tx.Query(ctx, `INSERT INTO users (name, password_hash, administrator, roles, first_name, last_name, email)
		VALUES ($1, $2, $3, COALESCE($4::jsonb, '{}'), $5, $6, $7) RETURNING `+userColumns,
		u.name, u.passwordHash, u.rights.Administrator, u.rights.Roles, u.profile.FirstName, u.profile.LastName, u.profile.Email)
	if err != nil {
		return User{}, err
	}
	user, err := pgx.CollectExactlyOneRow(rows, scanUser)
	if err != nil {
		return User{}, err
	}
	return user, record(ctx, tx, AuditEntry{Action: config.ActionCreate, Kind: kindUser, Name: u.name, After: describe(user.Rights, changes{})})
}

// userConflict tells which value belongs to another user.
func userConflict(err error) error {
	var pgError *pgconn.PgError
	if !errors.As(err, &pgError) || pgError.Code != uniqueViolation {
		return err
	}
	if pgError.ConstraintName == "users_email" {
		return ErrEmailTaken
	}
	return ErrConflict
}

// UpdateUser changes the profile of a user, and replaces their rights. A new password, if any, closes the
// sessions of the user.
func (s *Store) UpdateUser(ctx context.Context, name string, profile ProfileUpdate, rights Rights, passwordHash string) (User, error) {
	var user User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := lockUser(ctx, tx, name)
		if err != nil {
			return err
		}
		if before.External {
			return ErrExternal
		}
		rows, err := tx.Query(ctx, `UPDATE users SET administrator = $2, roles = COALESCE($3::jsonb, '{}'),
			first_name = COALESCE($4, first_name), last_name = COALESCE($5, last_name), email = COALESCE($6, email), updated_at = now()
			WHERE name = $1 RETURNING `+userColumns, name, rights.Administrator, rights.Roles, profile.FirstName, profile.LastName, profile.Email)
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
			Before: describe(before.Rights, changes{}),
			After:  describe(user.Rights, changes{Password: passwordHash != "", Profile: user.Profile != before.Profile}),
		})
	})
	return user, userConflict(err)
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
			Before: describe(user.Rights, changes{}), After: describe(user.Rights, changes{Password: true}),
		})
	})
}

// RenewPasswordHash replaces the hash of a password that stays the same: the sessions stay
// open, and the audit log has nothing to say. A password changed meanwhile wins.
func (s *Store) RenewPasswordHash(ctx context.Context, former Credentials, passwordHash string) error {
	_, err := s.pool.Exec(ctx, "UPDATE users SET password_hash = $3 WHERE name = $1 AND password_hash = $2",
		former.Name, former.PasswordHash, passwordHash)
	return err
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
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Kind: kindUser, Name: name, Before: describe(user.Rights, changes{})})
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
	// A challenge proves the previous password.
	if _, err := tx.Exec(ctx, "DELETE FROM challenges WHERE user_name = $1", name); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "DELETE FROM tokens WHERE user_name = $1 AND name IS NULL AND hash <> $2", name, keptSession)
	return err
}

// changes are what the audit log tells without the values: a password is secret,
// and a trace that is never deleted must not keep personal data.
type changes struct {
	Password bool `json:"password_changed,omitempty"`
	Profile  bool `json:"profile_changed,omitempty"`
	// Authenticator is true when an application was added or removed.
	Authenticator bool `json:"authenticator_changed,omitempty"`
	RecoveryCode  bool `json:"recovery_code_used,omitempty"`
}

// describe returns the document of a user or of a group in the audit log.
func describe(rights Rights, changed changes) json.RawMessage {
	document := struct {
		Rights
		changes
	}{rights, changed}
	content, _ := json.Marshal(document) // booleans and strings always encode
	return content
}
