package store

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"
)

// RequestExternalSignUp remembers a person that the provider recognized, until they choose
// the name of their workspace with the code. It returns ErrConflict when another user has
// the name of the person.
func (s *Store) RequestExternalSignUp(ctx context.Context, person ExternalUser, code SignInCode) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM external_sign_ups WHERE expires_at <= now()"); err != nil {
			return err
		}
		var taken bool
		err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM users WHERE name = $1 AND subject IS DISTINCT FROM $2)", person.Name, person.Subject).Scan(&taken)
		if err != nil {
			return err
		}
		if taken {
			return ErrConflict
		}
		_, err = tx.Exec(ctx, `INSERT INTO external_sign_ups (subject, name, first_name, last_name, email, hash, challenge, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			ON CONFLICT (subject) DO UPDATE SET name = $2, first_name = $3, last_name = $4, email = $5, hash = $6, challenge = $7, expires_at = $8`,
			person.Subject, person.Name, person.FirstName, person.LastName, person.Email, code.Hash, code.Challenge, code.ExpiresAt)
		return err
	})
}

// AcceptExternalSignUp creates the workspace that a person of the provider edits, whatever
// their groups, and the user when it is their first time. It returns the name of the user. It
// returns ErrNotFound when the code or the address is not accepted any more, and ErrConflict
// when the name of the workspace, or the host that goes with it, is taken.
func (s *Store) AcceptExternalSignUp(ctx context.Context, hash, challenge, workspace string) (string, error) {
	var user string
	err := s.signUp(ctx, func(tx pgx.Tx, signUp SignUp) (Workspace, error) {
		person, err := useExternalSignUp(ctx, tx, hash, challenge)
		if err != nil {
			return Workspace{}, err
		}
		if !signUp.Accepts(strings.ToLower(person.Email)) {
			return Workspace{}, ErrNotFound
		}
		user, err = saveExternalUser(ctx, tx, person, Rights{Roles: map[string]Role{workspace: RoleEditor}})
		if err != nil {
			return Workspace{}, err
		}
		created, err := insertOwnWorkspace(ctx, tx, signUp, workspace, user)
		if err != nil {
			return Workspace{}, err
		}
		_, err = tx.Exec(ctx, "UPDATE users SET own_workspace = $2 WHERE name = $1", user, workspace)
		return created, err
	})
	return user, err
}

// useExternalSignUp forgets a code, and returns the person who received it.
func useExternalSignUp(ctx context.Context, tx pgx.Tx, hash, challenge string) (ExternalUser, error) {
	var p ExternalUser
	err := tx.QueryRow(ctx, `DELETE FROM external_sign_ups WHERE hash = $1 AND challenge = $2 AND expires_at > now()
		RETURNING subject, name, first_name, last_name, email`, hash, challenge).
		Scan(&p.Subject, &p.Name, &p.FirstName, &p.LastName, &p.Email)
	return one(p, err)
}

// addOwnWorkspace gives back to a person the workspace that they created. The row stays
// locked: its deletion waits, then removes the role.
func addOwnWorkspace(ctx context.Context, tx pgx.Tx, subject string, rights Rights) error {
	rows, err := tx.Query(ctx, "SELECT own_workspace FROM users WHERE subject = $1 AND own_workspace IS NOT NULL FOR UPDATE", subject)
	if err != nil {
		return err
	}
	owned, err := pgx.CollectRows(rows, pgx.RowTo[string])
	for _, workspace := range owned {
		rights.Roles[workspace] = RoleEditor
	}
	return err
}
