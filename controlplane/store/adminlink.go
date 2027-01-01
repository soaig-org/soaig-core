package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// AdminLinkValidity is how long the link of an administrator works.
const AdminLinkValidity = time.Hour

// CreateAdminLink keeps the hash of the code of a link. The previous one stops working.
func (s *Store) CreateAdminLink(ctx context.Context, hash string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM admin_link"); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "INSERT INTO admin_link (hash, expires_at) VALUES ($1, now() + $2::interval)", hash, AdminLinkValidity)
		return err
	})
}

// AdminLinkWorks tells whether a link can still be used, by the hash of its code.
func (s *Store) AdminLinkWorks(ctx context.Context, hash string) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM admin_link WHERE hash = $1 AND expires_at > now())", hash).Scan(&found)
	return found, err
}

// RevokeAdminLink stops a link, by the hash of its code.
func (s *Store) RevokeAdminLink(ctx context.Context, hash string) error {
	_, err := s.pool.Exec(ctx, "DELETE FROM admin_link WHERE hash = $1", hash)
	return err
}

// UseAdminLink creates an administrator, or gives a new password and all the rights to the
// user who has this name, whose authenticator application is removed. It returns ErrNotFound when the link does not work any more.
func (s *Store) UseAdminLink(ctx context.Context, hash, name, passwordHash string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		used, err := tx.Exec(ctx, "DELETE FROM admin_link WHERE hash = $1 AND expires_at > now()", hash)
		if err != nil {
			return err
		}
		if used.RowsAffected() == 0 {
			return ErrNotFound
		}
		before, err := lockUser(ctx, tx, name)
		if errors.Is(err, ErrNotFound) {
			_, err = insertUser(ctx, tx, newUser{name: name, rights: Rights{Administrator: true}, passwordHash: passwordHash})
			return err
		}
		if err != nil {
			return err
		}
		return restoreAdministrator(ctx, tx, before, passwordHash)
	})
}

func restoreAdministrator(ctx context.Context, tx pgx.Tx, user User, passwordHash string) error {
	if user.External {
		return ErrExternal
	}
	if _, err := tx.Exec(ctx, "UPDATE users SET administrator = true WHERE name = $1", user.Name); err != nil {
		return err
	}
	if err := replacePassword(ctx, tx, user.Name, passwordHash, ""); err != nil {
		return err
	}
	// They may have lost the application too.
	if err := resetAuthenticator(ctx, tx, user.Name); err != nil {
		return err
	}
	after := Rights{Administrator: true, Roles: user.Roles}
	return record(ctx, tx, AuditEntry{
		Action: config.ActionUpdate, Kind: kindUser, Name: user.Name,
		Before: describe(user.Rights, changes{}), After: describe(after, changes{Password: true, Authenticator: user.Authenticator}),
	})
}

// HasUsers tells whether somebody already has an account.
func (s *Store) HasUsers(ctx context.Context) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM users)").Scan(&found)
	return found, err
}
