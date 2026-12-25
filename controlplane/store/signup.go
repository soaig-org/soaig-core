package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	kindSignUp config.Kind = "sign_up"

	// SignUpValidity is how long the link of a sign-up works.
	SignUpValidity = time.Hour
	// signUpPause keeps a stranger from filling the mailbox of somebody.
	signUpPause = 5 * time.Minute
	// maxSignUps limits the links that wait: the alerts leave through the same server.
	maxSignUps = 500
)

// SignUp says who may create an account and a workspace, and what they get.
type SignUp struct {
	Enabled bool `json:"enabled"`
	// EmailDomains are the only ones whose addresses may sign up.
	EmailDomains []string `json:"email_domains"`
	// HostDomain holds the host of each new workspace: see Host.
	HostDomain string `json:"host_domain"`
	// Plugins are the ones of the new workspaces. Nil when there is no limit.
	Plugins []string `json:"plugins"`
	// Cluster serves the new workspaces. Nil when only the gateways without cluster do.
	Cluster *string `json:"cluster"`
}

// Accepts tells whether the owner of an address, in lower case, may sign up.
func (s SignUp) Accepts(address string) bool {
	_, domain, _ := strings.Cut(address, "@")
	return s.Enabled && slices.Contains(s.EmailDomains, domain)
}

// Host is the only one that the workspace of a new user serves.
func (s SignUp) Host(name string) string { return name + "." + s.HostDomain }

func getSignUp(ctx context.Context, q querier) (SignUp, error) {
	var s SignUp
	err := q.QueryRow(ctx, "SELECT enabled, email_domains, host_domain, plugins, cluster FROM sign_up").
		Scan(&s.Enabled, &s.EmailDomains, &s.HostDomain, &s.Plugins, &s.Cluster)
	return s, err
}

// SignUp returns who may sign up. Nobody may until an administrator decides it.
func (s *Store) SignUp(ctx context.Context) (SignUp, error) { return getSignUp(ctx, s.pool) }

// PutSignUp replaces who may sign up. It returns ErrNotFound when the cluster does not exist.
func (s *Store) PutSignUp(ctx context.Context, wanted SignUp) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := getSignUp(ctx, tx)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE sign_up SET enabled = $1, email_domains = $2, host_domain = $3, plugins = $4, cluster = $5",
			wanted.Enabled, wanted.EmailDomains, wanted.HostDomain, wanted.Plugins, wanted.Cluster)
		if err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionUpdate, Kind: kindSignUp, Name: "sign-up", Before: describeSignUp(before), After: describeSignUp(wanted),
		})
	})
	if sqlState(err) == foreignKeyViolation {
		return ErrNotFound
	}
	return err
}

func describeSignUp(s SignUp) json.RawMessage {
	document, _ := json.Marshal(s) // strings and booleans only
	return document
}

// RequestSignUp sends link to an address, and keeps the hash of its code. An address that
// already signs in receives known instead: only its owner learns it. Nothing is sent twice
// in a few minutes.
func (s *Store) RequestSignUp(ctx context.Context, hash string, link, known Email) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM sign_up_requests WHERE requested_at <= now() - $1::interval", SignUpValidity); err != nil {
			return err
		}
		var waiting int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM sign_up_requests").Scan(&waiting); err != nil {
			return err
		}
		if waiting >= maxSignUps {
			return ErrTooManySignUps
		}
		saved, err := tx.Exec(ctx, `INSERT INTO sign_up_requests (email, hash) VALUES ($1, $2)
			ON CONFLICT (email) DO UPDATE SET hash = $2, requested_at = now()
			WHERE sign_up_requests.requested_at <= now() - $3::interval`, link.Recipient, hash, signUpPause)
		if err != nil || saved.RowsAffected() == 0 {
			return err
		}
		var exists bool
		err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM users WHERE email = $1 AND subject IS NULL)", link.Recipient).Scan(&exists)
		if err != nil {
			return err
		}
		if exists {
			link = known
		}
		batch := &pgx.Batch{}
		queueEmail(batch, link)
		return tx.SendBatch(ctx, batch).Close()
	})
}

// SignUpRequested tells whether a link still works, by the hash of its code.
func (s *Store) SignUpRequested(ctx context.Context, hash string) (bool, error) {
	var found bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM sign_up_requests WHERE hash = $1 AND requested_at > now() - $2::interval)",
		hash, SignUpValidity).Scan(&found)
	return found, err
}

// AcceptSignUp creates the user who holds a link, and the workspace of the same name that
// they edit. The address is the one that received the link. It returns ErrNotFound when the
// link or the address is not accepted any more, and ErrConflict when the name, or the host
// that goes with it, is taken.
func (s *Store) AcceptSignUp(ctx context.Context, hash, name string, profile Profile, passwordHash string) error {
	return s.signUp(ctx, func(tx pgx.Tx, signUp SignUp) (_ Workspace, err error) {
		if profile.Email, err = useSignUp(ctx, tx, hash); err != nil {
			return Workspace{}, err
		}
		if !signUp.Accepts(profile.Email) {
			return Workspace{}, ErrNotFound
		}
		_, err = insertUser(WithAuthor(ctx, name), tx, newUser{name, profile, Rights{Roles: map[string]Role{name: RoleEditor}}, passwordHash})
		if err != nil {
			return Workspace{}, err
		}
		return insertOwnWorkspace(ctx, tx, signUp, name, name)
	})
}

// signUp creates a user and their workspace together, with the settings of the moment.
func (s *Store) signUp(ctx context.Context, create func(pgx.Tx, SignUp) (Workspace, error)) error {
	_, err := s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		signUp, err := getSignUp(ctx, tx)
		if err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		workspace, err := create(tx, signUp)
		if err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		return workspace, AuditEntry{Action: config.ActionCreate, Author: *workspace.Manager}, nil
	})
	// The configuration was valid before: a route of another workspace has the host. Its name is not told.
	var invalid *config.ValidationError
	if errors.As(err, &invalid) {
		return ErrConflict
	}
	return userConflict(err)
}

// insertOwnWorkspace creates the workspace of a new user, who becomes its manager.
func insertOwnWorkspace(ctx context.Context, tx pgx.Tx, signUp SignUp, name, manager string) (Workspace, error) {
	workspace, err := insertWorkspace(ctx, tx, name, Settings{Hosts: []string{signUp.Host(name)}, Plugins: signUp.Plugins, Manager: &manager})
	if err != nil || signUp.Cluster == nil {
		return workspace, err
	}
	_, err = tx.Exec(ctx, "INSERT INTO cluster_workspaces (cluster, workspace) VALUES ($1, $2)", *signUp.Cluster, name)
	return workspace, err
}

// useSignUp forgets a link, and returns the address that received it.
func useSignUp(ctx context.Context, tx pgx.Tx, hash string) (string, error) {
	var address string
	err := tx.QueryRow(ctx, "DELETE FROM sign_up_requests WHERE hash = $1 AND requested_at > now() - $2::interval RETURNING email",
		hash, SignUpValidity).Scan(&address)
	return one(address, err)
}
