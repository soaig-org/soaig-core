package store

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const kindSecondFactor config.Kind = "second_factor"

// Factor is something that people prove after their password.
type Factor string

// Factors that an administrator may require.
const (
	// FactorApp is a code of an authenticator application.
	FactorApp Factor = "app"
	// FactorEmail is a code sent to the address of the user.
	FactorEmail Factor = "email"
)

// SecondFactor is what an administrator requires from the people who have a password.
type SecondFactor struct {
	// Methods are the accepted ones. Without any, the password is enough.
	Methods []Factor `json:"methods"`
	// UsersWithoutEmail counts those who cannot receive a code.
	UsersWithoutEmail int `json:"users_without_email"`
}

// UserFactors is what a user can prove.
type UserFactors struct {
	// Accepted are the ones that the administrator requires.
	Accepted []Factor
	Email    string
	// HasApp is true once the user added an application.
	HasApp        bool
	RecoveryCodes int
}

// SecondFactor returns what is required.
func (s *Store) SecondFactor(ctx context.Context) (SecondFactor, error) {
	var found SecondFactor
	err := s.pool.QueryRow(ctx, `SELECT methods, (SELECT count(*) FROM users WHERE subject IS NULL AND email = '') FROM second_factor`).
		Scan(&found.Methods, &found.UsersWithoutEmail)
	return found, err
}

// PutSecondFactor replaces what is required. Everyone who has a password signs in again,
// except the session that has this hash: the others did not prove it.
func (s *Store) PutSecondFactor(ctx context.Context, methods []Factor, keptSession string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before []Factor
		if err := tx.QueryRow(ctx, "SELECT methods FROM second_factor FOR UPDATE").Scan(&before); err != nil {
			return err
		}
		if slices.Equal(before, methods) {
			return nil
		}
		batch := &pgx.Batch{}
		batch.Queue("UPDATE second_factor SET methods = $1", methods)
		batch.Queue("DELETE FROM challenges")
		if len(methods) > 0 {
			batch.Queue(`DELETE FROM tokens USING users
				WHERE users.name = user_name AND subject IS NULL AND tokens.name IS NULL AND hash <> $1`, keptSession)
		}
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionUpdate, Kind: kindSecondFactor, Name: "second-factor",
			Before: describeMethods(before), After: describeMethods(methods),
		})
	})
}

func describeMethods(methods []Factor) json.RawMessage {
	document, _ := json.Marshal(map[string][]Factor{"methods": methods}) // strings always encode
	return document
}

// UserFactors returns what a user can prove, and what is required.
func (s *Store) UserFactors(ctx context.Context, user string) (UserFactors, error) {
	var f UserFactors
	err := s.pool.QueryRow(ctx, `SELECT methods, email, user_name IS NOT NULL, coalesce(cardinality(recovery_codes), 0)
		FROM second_factor, users LEFT JOIN authenticators ON user_name = name WHERE name = $1`, user).
		Scan(&f.Accepted, &f.Email, &f.HasApp, &f.RecoveryCodes)
	return one(f, err)
}

// ResetAuthenticator removes the application that a user lost, with their sessions. They add
// another one when they sign in.
func (s *Store) ResetAuthenticator(ctx context.Context, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		user, err := lockUser(ctx, tx, name)
		if err != nil {
			return err
		}
		if user.External {
			return ErrExternal
		}
		if err := resetAuthenticator(ctx, tx, name); err != nil {
			return err
		}
		return recordFactor(ctx, tx, user, changes{Authenticator: true})
	})
}

// resetAuthenticator closes the sessions too: the one who has the application may have one.
func resetAuthenticator(ctx context.Context, tx pgx.Tx, name string) error {
	batch := &pgx.Batch{}
	batch.Queue("DELETE FROM authenticators WHERE user_name = $1", name)
	batch.Queue("DELETE FROM challenges WHERE user_name = $1", name)
	batch.Queue("DELETE FROM tokens WHERE user_name = $1 AND name IS NULL", name)
	batch.Queue("UPDATE users SET wrong_codes = 0, codes_after = now() WHERE name = $1", name)
	return tx.SendBatch(ctx, batch).Close()
}

func recordFactor(ctx context.Context, tx pgx.Tx, user User, changed changes) error {
	return record(ctx, tx, AuditEntry{
		Action: config.ActionUpdate, Kind: kindUser, Name: user.Name,
		Before: describe(user.Rights, changes{}), After: describe(user.Rights, changed),
	})
}
