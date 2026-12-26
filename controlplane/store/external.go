package store

import (
	"context"
	"maps"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// ExternalUser is a person that the OpenID Connect provider recognized.
type ExternalUser struct {
	// Subject identifies the person for ever. Name is only the one of the first
	// sign in.
	Subject, Name              string
	FirstName, LastName, Email string
	Groups                     []string
}

func (p ExternalUser) profile() Profile {
	return Profile{FirstName: p.FirstName, LastName: p.LastName, Email: p.Email}
}

// SignInCode is what a person exchanges for a session, once.
type SignInCode struct {
	Hash, Challenge string
	ExpiresAt       time.Time
}

// AcceptExternalUser saves a person with the rights of their groups, the workspace that
// they created, and the code that opens their session. It returns ErrNoRole without any right:
// the sessions that the person still has lose theirs. It returns ErrConflict when
// another user has the name.
func (s *Store) AcceptExternalUser(ctx context.Context, person ExternalUser, code SignInCode) error {
	refused := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// A group that changes now waits, then closes this session.
		groups, err := queryGroups(ctx, tx, selectGroups+" WHERE name = ANY($1) FOR SHARE", person.Groups)
		if err != nil {
			return err
		}
		rights := sum(groups)
		if err := addOwnWorkspace(ctx, tx, person.Subject, rights); err != nil {
			return err
		}
		refused = rights.none()
		name, err := saveExternalUser(ctx, tx, person, rights)
		if err != nil || refused {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM sign_in_codes WHERE expires_at <= now()"); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "INSERT INTO sign_in_codes (hash, user_name, challenge, expires_at) VALUES ($1, $2, $3, $4)",
			code.Hash, name, code.Challenge, code.ExpiresAt)
		return err
	})
	if sqlState(err) == uniqueViolation {
		return ErrConflict
	}
	if err == nil && refused {
		return ErrNoRole
	}
	return err
}

// saveExternalUser records in the audit log what changed. It returns the name of
// the user, which stays the first one when the provider changes it. A person
// without any right is only saved when already known.
func saveExternalUser(ctx context.Context, tx pgx.Tx, person ExternalUser, rights Rights) (string, error) {
	rows, err := tx.Query(ctx, "SELECT "+userColumns+" FROM users WHERE subject = $1 FOR UPDATE", person.Subject)
	if err != nil {
		return "", err
	}
	found, err := pgx.CollectRows(rows, scanUser)
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		if rights.none() {
			return "", ErrNoRole
		}
		_, err := tx.Exec(ctx, `INSERT INTO users (name, password_hash, administrator, roles, subject, first_name, last_name, email)
			VALUES ($1, '', $2, $3, $4, $5, $6, $7)`,
			person.Name, rights.Administrator, rights.Roles, person.Subject, person.FirstName, person.LastName, person.Email)
		if err != nil {
			return "", err
		}
		return person.Name, record(WithAuthor(ctx, person.Name), tx, AuditEntry{
			Action: config.ActionCreate, Kind: kindUser, Name: person.Name, After: describe(rights, changes{}),
		})
	}
	user := found[0]
	profileChanged := user.Profile != person.profile()
	if !profileChanged && user.Administrator == rights.Administrator && maps.Equal(user.Roles, rights.Roles) {
		return user.Name, nil
	}
	_, err = tx.Exec(ctx, `UPDATE users SET administrator = $2, roles = $3, first_name = $4, last_name = $5, email = $6, updated_at = now()
		WHERE name = $1`, user.Name, rights.Administrator, rights.Roles, person.FirstName, person.LastName, person.Email)
	if err != nil {
		return "", err
	}
	return user.Name, record(WithAuthor(ctx, user.Name), tx, AuditEntry{
		Action: config.ActionUpdate, Kind: kindUser, Name: user.Name,
		Before: describe(user.Rights, changes{}), After: describe(rights, changes{Profile: profileChanged}),
	})
}

// RedeemCode exchanges a code for a session, and returns the name of its user.
func (s *Store) RedeemCode(ctx context.Context, hash, challenge, sessionHash string, expiresAt time.Time) (user string, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM sign_in_codes WHERE hash = $1 AND challenge = $2 AND expires_at > now()
			RETURNING user_name`, hash, challenge).Scan(&user)
		if _, err = one(user, err); err != nil {
			return err
		}
		return openSession(ctx, tx, user, sessionHash, expiresAt)
	})
	return user, err
}

// sum adds the rights of several groups: the strongest role wins.
func sum(groups []Group) Rights {
	total := Rights{Roles: map[string]Role{}}
	workspaces := map[string]bool{}
	for _, group := range groups {
		total.Administrator = total.Administrator || group.Administrator
		for workspace := range group.Roles {
			workspaces[workspace] = true
		}
	}
	for workspace := range workspaces {
		for _, group := range groups {
			// A role in a workspace hides the one of "*" within a group only.
			role := Rights{Roles: group.Roles}.In(workspace)
			if role == RoleEditor || total.Roles[workspace] == "" && role != "" {
				total.Roles[workspace] = role
			}
		}
		if total.Roles[workspace] == "" {
			// Closed by the groups that name it: the "*" of the total must not open it.
			total.Roles[workspace] = RoleNone
		}
	}
	return total
}
