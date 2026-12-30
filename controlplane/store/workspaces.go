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
	Settings
	// ManagerProfile lets the people of the workspace write to the manager. Nil without one.
	ManagerProfile *Profile  `json:"manager_profile,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

// Types of a workspace.
const (
	TypeProduction    = "production"
	TypeNonProduction = "non-production"
)

// Settings are what an administrator decides for a workspace.
type Settings struct {
	// Type tells whether it serves production, and changes nothing else. Nil when nobody said it.
	Type *string `json:"type"`
	// Hosts are the only ones that its routes serve. Nil when there is no limit.
	Hosts []string `json:"hosts"`
	// Plugins are the only ones that it may configure. Nil when there is no limit.
	Plugins []string `json:"plugins"`
	// Manager is the name of the user to contact, who gets no right from it. Nil when there is none.
	Manager *string `json:"manager"`
	// AutomaticCertificates asks an authority for the certificates of the exact hosts.
	AutomaticCertificates bool `json:"automatic_certificates"`
	// ClientAuthorities sign the certificates that the clients must show, in PEM. Nil when
	// the workspace accepts every client.
	ClientAuthorities *string `json:"client_authorities"`
	// ClientRevocations are the revocation lists of these authorities, in PEM. Nil without one.
	ClientRevocations *string `json:"client_revocations"`
}

// selectWorkspaces reads the given rows of workspaces, with the profile of their managers.
func selectWorkspaces(source string) string {
	return `SELECT w.name, w.type, w.hosts, w.plugins, w.manager, w.automatic_certificates, w.client_authorities, w.client_revocations, w.created_at,
		COALESCE(u.first_name, ''), COALESCE(u.last_name, ''), COALESCE(u.email, '')
		FROM ` + source + ` w LEFT JOIN users u ON u.name = w.manager`
}

func scanWorkspace(row pgx.CollectableRow) (Workspace, error) {
	var w Workspace
	var profile Profile
	err := row.Scan(&w.Name, &w.Type, &w.Hosts, &w.Plugins, &w.Manager, &w.AutomaticCertificates, &w.ClientAuthorities, &w.ClientRevocations, &w.CreatedAt,
		&profile.FirstName, &profile.LastName, &profile.Email)
	if w.Manager != nil {
		w.ManagerProfile = &profile
	}
	return w, err
}

func listWorkspaces(ctx context.Context, q querier) ([]Workspace, error) {
	rows, err := q.Query(ctx, selectWorkspaces("workspaces")+" ORDER BY w.name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanWorkspace)
}

// queryWorkspace runs a statement that returns one workspace.
func queryWorkspace(ctx context.Context, q querier, sql string, args ...any) (Workspace, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return Workspace{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, scanWorkspace))
}

func getWorkspace(ctx context.Context, q querier, name string) (Workspace, error) {
	return queryWorkspace(ctx, q, selectWorkspaces("workspaces")+" WHERE w.name = $1", name)
}

// Workspaces lists the workspaces by name.
func (s *Store) Workspaces(ctx context.Context) ([]Workspace, error) {
	return listWorkspaces(ctx, s.pool)
}

// Workspace returns one workspace.
func (s *Store) Workspace(ctx context.Context, name string) (Workspace, error) {
	return getWorkspace(ctx, s.pool, name)
}

// CreateWorkspace adds an empty workspace, with its settings.
func (s *Store) CreateWorkspace(ctx context.Context, name string, settings Settings) (Workspace, error) {
	created, err := s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		if err := refuseRetired(ctx, tx, settings.ClientAuthorities); err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		workspace, err := insertWorkspace(ctx, tx, name, settings)
		return workspace, AuditEntry{Action: config.ActionCreate}, err
	})
	if sqlState(err) == uniqueViolation {
		return Workspace{}, ErrConflict
	}
	return created, err
}

func insertWorkspace(ctx context.Context, tx pgx.Tx, name string, settings Settings) (Workspace, error) {
	return queryWorkspace(ctx, tx,
		"WITH saved AS (INSERT INTO workspaces (name, hosts, plugins, manager, automatic_certificates, client_authorities, client_revocations, type) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *) "+
			selectWorkspaces("saved"), name, settings.Hosts, settings.Plugins, settings.Manager, settings.AutomaticCertificates,
		settings.ClientAuthorities, settings.ClientRevocations, settings.Type)
}

// UpdateWorkspace changes the settings of a workspace. No other write runs between
// the reading of the current ones and the saving of the new ones.
func (s *Store) UpdateWorkspace(ctx context.Context, name string, change func(*Settings)) (Workspace, error) {
	return s.changeWorkspace(ctx, func(tx pgx.Tx) (Workspace, AuditEntry, error) {
		before, err := getWorkspace(ctx, tx, name)
		if err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		former := describeWorkspace(before) // change may write in the memory of these settings
		settings := before.Settings
		change(&settings)
		if err := refuseRetired(ctx, tx, settings.ClientAuthorities); err != nil {
			return Workspace{}, AuditEntry{}, err
		}
		after, err := queryWorkspace(ctx, tx,
			"WITH saved AS (UPDATE workspaces SET hosts = $2, plugins = $3, manager = $4, automatic_certificates = $5, client_authorities = $6, client_revocations = $7, type = $8 WHERE name = $1 RETURNING *) "+
				selectWorkspaces("saved"), name, settings.Hosts, settings.Plugins, settings.Manager, settings.AutomaticCertificates,
			settings.ClientAuthorities, settings.ClientRevocations, settings.Type)
		return after, AuditEntry{Action: config.ActionUpdate, Before: former}, err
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
		if err := wake(ctx, tx); err != nil { // a certificate serves the hosts of its workspace
			return err
		}
		catalog, err := s.readCatalog(ctx, tx)
		if err != nil {
			return err
		}
		return s.publishIfNeeded(ctx, tx, snapshot, checksClients(entry.Before) || checksClients(entry.After) ||
			config.FollowsHosts(withProvided(catalog, entities), saved.Name))
	})
	if sqlState(err) == foreignKeyViolation {
		return Workspace{}, ErrNoManager
	}
	if err != nil {
		return Workspace{}, err
	}
	return saved, nil
}

// checksClients tells whether the settings of a workspace, from the audit log, ask its
// clients for a certificate. A snapshot too many costs less than one that is missing.
func checksClients(settings json.RawMessage) bool {
	var s Settings
	return json.Unmarshal(settings, &s) == nil && s.ClientAuthorities != nil
}

// limits are what the administrators decided for every workspace.
type limits struct {
	hosts   config.HostLimits
	plugins config.PluginLimits
	clients config.ClientChecks
}

func limitsOf(ctx context.Context, tx pgx.Tx) (limits, error) {
	workspaces, err := listWorkspaces(ctx, tx)
	if err != nil {
		return limits{}, err
	}
	l := limits{config.HostLimits{}, config.PluginLimits{}, config.ClientChecks{Authorities: map[string]string{}, Revocations: map[string]string{}}}
	for _, workspace := range workspaces {
		l.hosts[workspace.Name] = workspace.Hosts
		l.plugins[workspace.Name] = workspace.Plugins
		if workspace.ClientAuthorities != nil {
			l.clients.Authorities[workspace.Name] = *workspace.ClientAuthorities
		}
		if workspace.ClientRevocations != nil {
			l.clients.Revocations[workspace.Name] = *workspace.ClientRevocations
		}
	}
	return l, addRevocations(ctx, tx, l.clients.Revocations)
}

func describeWorkspace(w Workspace) json.RawMessage {
	document, _ := json.Marshal(w.Settings) // strings and booleans only
	return document
}

// forgetWorkspace removes the rights that name a workspace.
func forgetWorkspace(ctx context.Context, tx pgx.Tx, name string) error {
	for _, statement := range []string{
		"UPDATE users SET roles = roles - $1::text WHERE roles ? $1",
		"UPDATE groups SET roles = roles - $1::text WHERE roles ? $1",
		"UPDATE installed_plugins SET workspaces = array_remove(workspaces, $1) WHERE $1 = ANY (workspaces)",
	} {
		if _, err := tx.Exec(ctx, statement, name); err != nil {
			return err
		}
	}
	return nil
}

// removeWorkspace deletes a workspace with its authorities. The configuration of the other
// ones then says whether they name one of these.
func (s *Store) removeWorkspace(ctx context.Context, tx pgx.Tx, name string) error {
	if err := releaseIssuer(ctx, tx, name); err != nil {
		return err
	}
	hadServers, err := retireServerIssuers(ctx, tx, "workspace = $1", name)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, "DELETE FROM workspaces WHERE name = $1", name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	if !hadServers {
		return nil
	}
	entities, err := lockEntities(ctx, tx)
	if err != nil {
		return err
	}
	_, err = s.compile(ctx, tx, entities)
	return err
}

// DeleteWorkspace removes an empty workspace, the roles that users and groups had in it,
// and its right to the uploaded plugins: a new workspace with the same name must not
// inherit them. It refuses while another workspace trusts one of its authorities.
func (s *Store) DeleteWorkspace(ctx context.Context, name string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.removeWorkspace(ctx, tx, name); err != nil {
			return err
		}
		if err := forgetWorkspace(ctx, tx, name); err != nil {
			return err
		}
		if err := wake(ctx, tx); err != nil { // its certificates are gone
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Workspace: &name, Kind: kindWorkspace, Name: name})
	})
	if sqlState(err) == foreignKeyViolation {
		return ErrNotEmpty
	}
	return err
}
