package store

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	kindServerAuthority   config.Kind = "server_authority"
	kindServerCertificate config.Kind = "server_certificate"
)

// ServerAuthority signs the certificates of the services of a workspace.
type ServerAuthority struct {
	// Certificate is in PEM.
	Certificate string    `json:"certificate"`
	NotAfter    time.Time `json:"not_after"`
	// Former is true for the one that was replaced: it signs nothing more, and the gateways
	// still accept what it signed.
	Former bool `json:"-"`
}

// ServerAuthorities are the ones of a workspace. Both are nil without any.
type ServerAuthorities struct {
	Current, Former *ServerAuthority
	// Used tells whether a service trusts them.
	Used bool
}

// ServerCertificate is a certificate given to the server of a service, without its private key.
type ServerCertificate struct {
	Serial    string     `json:"serial"`
	Service   string     `json:"service"`
	Host      string     `json:"host"`
	NotBefore time.Time  `json:"not_before"`
	NotAfter  time.Time  `json:"not_after"`
	CreatedBy string     `json:"created_by"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	// Former is true when the former authority signed it: it must be replaced.
	Former bool `json:"former"`
}

// WantedServerCertificate is what to sign for the server of a service. The service gives the
// name.
type WantedServerCertificate struct {
	Service string
	// Public is the key of the server.
	Public   any
	Lifetime time.Duration
}

func ownerOfServerIssuer(workspace string) string { return "server-issuer/" + workspace }

// trustsIssuer is a condition on an entity e: a service that trusts the authorities of its
// workspace.
const trustsIssuer = "e.kind = 'service' AND e.spec->>'workspace_authority' = 'true'"

// ServerAuthorities returns the authorities of a workspace.
func (s *Store) ServerAuthorities(ctx context.Context, workspace string) (ServerAuthorities, error) {
	return findServerAuthorities(ctx, s.pool, workspace)
}

func findServerAuthorities(ctx context.Context, q querier, workspace string) (ServerAuthorities, error) {
	var found ServerAuthorities
	rows, err := q.Query(ctx, "SELECT certificate, not_after, former FROM server_issuers WHERE workspace = $1", workspace)
	if err != nil {
		return found, err
	}
	all, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[ServerAuthority])
	if err != nil {
		return found, err
	}
	for _, a := range all {
		if a.Former {
			found.Former = a
		} else {
			found.Current = a
		}
	}
	err = q.QueryRow(ctx, "SELECT EXISTS (SELECT FROM entities e WHERE e.workspace = $1 AND "+trustsIssuer+")", workspace).Scan(&found.Used)
	return found, err
}

// ServerCertificates lists what the authorities of a workspace signed, by service, then the
// latest first. A revoked certificate leaves the list once it has expired.
func (s *Store) ServerCertificates(ctx context.Context, workspace string) ([]ServerCertificate, error) {
	return listServerCertificates(ctx, s.pool, "i.workspace = $1 AND (c.revoked_at IS NULL OR c.not_after > now())", workspace)
}

func listServerCertificates(ctx context.Context, q querier, condition string, args ...any) ([]ServerCertificate, error) {
	rows, err := q.Query(ctx, `SELECT c.serial, c.service, c.host, c.not_before, c.not_after, c.created_by, c.revoked_at, i.former
		FROM server_certificates c JOIN server_issuers i ON i.id = c.issuer WHERE `+condition+
		` ORDER BY c.service COLLATE "C", i.former, c.not_before DESC, c.serial`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ServerCertificate])
}

// CreateServerAuthority gives an authority to a workspace. With replace, it signs in place of
// the current one, which the gateways accept until RemoveFormerServerAuthority: the servers
// change their certificates one by one, without an interruption.
func (s *Store) CreateServerAuthority(ctx context.Context, workspace string, replace bool) (ServerAuthority, error) {
	if s.keys == nil {
		return ServerAuthority{}, ErrNoEncryptionKey
	}
	issuer := certificates.NewIssuer("Servers of "+workspace, x509.ExtKeyUsageServerAuth, time.Now())
	created := ServerAuthority{Certificate: issuer.Certificate(), NotAfter: issuer.NotAfter()}
	err := s.changeServers(ctx, workspace, func(tx pgx.Tx, before ServerAuthorities) (AuditEntry, error) {
		if err := replaceServerIssuer(ctx, tx, workspace, before, replace); err != nil {
			return AuditEntry{}, err
		}
		entry := AuditEntry{Action: config.ActionCreate, Kind: kindServerAuthority, Name: workspace, After: describeIssued(created)}
		if before.Current != nil {
			entry.Action, entry.Before = config.ActionUpdate, describeIssued(before.Current)
		}
		_, err := tx.Exec(ctx, "INSERT INTO server_issuers (workspace, certificate, private_key, not_after) VALUES ($1, $2, $3, $4)",
			workspace, created.Certificate, s.keys.Seal([]byte(issuer.Key()), ownerOfServerIssuer(workspace)), created.NotAfter)
		return entry, err
	})
	return created, err
}

// replaceServerIssuer makes room for the next authority. A workspace has two of them at most:
// it must first remove the former one.
func replaceServerIssuer(ctx context.Context, tx pgx.Tx, workspace string, before ServerAuthorities, replace bool) error {
	switch {
	case before.Current == nil:
		return nil
	case !replace:
		return ErrConflict
	case before.Former != nil:
		return ErrFormerAuthority
	}
	_, err := tx.Exec(ctx, "UPDATE server_issuers SET former = true WHERE workspace = $1", workspace)
	return err
}

// retireServerIssuers removes the authorities that a condition chooses, with what they signed,
// and tells whether there was one. Only their certificates are kept, to refuse them for good.
func retireServerIssuers(ctx context.Context, tx pgx.Tx, condition, workspace string) (bool, error) {
	retired, err := tx.Exec(ctx, "WITH retired AS (DELETE FROM server_issuers WHERE "+condition+
		" RETURNING certificate) INSERT INTO retired_server_issuers (certificate) SELECT certificate FROM retired", workspace)
	return retired.RowsAffected() > 0, err
}

// RemoveFormerServerAuthority makes the gateways refuse what the replaced authority signed. It
// refuses while a service names it in its authorities.
func (s *Store) RemoveFormerServerAuthority(ctx context.Context, workspace string) error {
	return s.changeServers(ctx, workspace, func(tx pgx.Tx, before ServerAuthorities) (AuditEntry, error) {
		if before.Former == nil {
			return AuditEntry{}, ErrNotFound
		}
		_, err := retireServerIssuers(ctx, tx, "workspace = $1 AND former", workspace)
		return AuditEntry{Action: config.ActionDelete, Kind: kindServerAuthority, Name: workspace, Before: describeIssued(before.Former)}, err
	})
}

// DeleteServerAuthority removes the authorities of a workspace, with what they signed. It
// refuses while a service trusts them, of this workspace or of another one.
func (s *Store) DeleteServerAuthority(ctx context.Context, workspace string) error {
	return s.changeServers(ctx, workspace, func(tx pgx.Tx, before ServerAuthorities) (AuditEntry, error) {
		if before.Current == nil {
			return AuditEntry{}, ErrNotFound
		}
		if before.Used {
			return AuditEntry{}, ErrServerAuthorityInUse
		}
		_, err := retireServerIssuers(ctx, tx, "workspace = $1", workspace)
		return AuditEntry{Action: config.ActionDelete, Kind: kindServerAuthority, Name: workspace, Before: describeIssued(before.Current)}, err
	})
}

// IssueServerCertificate signs the certificate of the server of a service, for the host of
// this service. It returns it in PEM too: the store does not keep it. The expired ones of
// the same service leave the list.
func (s *Store) IssueServerCertificate(ctx context.Context, workspace string, wanted WantedServerCertificate) (saved ServerCertificate, certificate string, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The authority must not be replaced meanwhile, nor the host change.
		if err := lock(ctx, tx, writeLock); err != nil {
			return err
		}
		saved, certificate, err = s.issueServer(ctx, tx, workspace, wanted)
		return err
	})
	return saved, certificate, err
}

func (s *Store) issueServer(ctx context.Context, tx pgx.Tx, workspace string, wanted WantedServerCertificate) (saved ServerCertificate, certificate string, err error) {
	var host string
	err = tx.QueryRow(ctx, "SELECT spec->>'host' FROM entities WHERE workspace = $1 AND kind = 'service' AND name = $2", workspace, wanted.Service).Scan(&host)
	if _, err = one(host, err); err != nil {
		return saved, "", err
	}
	id, issuer, err := s.serverIssuer(ctx, tx, "workspace = $1 AND NOT former", workspace)
	if err != nil {
		return saved, "", err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM server_certificates c USING server_issuers i
		WHERE i.id = c.issuer AND i.workspace = $1 AND c.service = $2 AND c.not_after <= now()`, workspace, wanted.Service); err != nil {
		return saved, "", err
	}
	issued := issuer.Issue(host, wanted.Public, wanted.Lifetime, time.Now())
	saved = ServerCertificate{
		Serial: issued.Serial, Service: wanted.Service, Host: host, NotBefore: issued.NotBefore, NotAfter: issued.NotAfter, CreatedBy: authorOf(ctx),
	}
	if _, err := tx.Exec(ctx, `INSERT INTO server_certificates (issuer, serial, service, host, not_before, not_after, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, id, saved.Serial, saved.Service, saved.Host, saved.NotBefore, saved.NotAfter, saved.CreatedBy); err != nil {
		return saved, "", err
	}
	return saved, issued.PEM, record(ctx, tx, AuditEntry{
		Action: config.ActionCreate, Workspace: &workspace, Kind: kindServerCertificate, Name: saved.Service, After: describeIssued(saved),
	})
}

// serverIssuer opens the authority that a condition chooses.
func (s *Store) serverIssuer(ctx context.Context, tx pgx.Tx, condition string, args ...any) (int64, *certificates.Issuer, error) {
	var id int64
	var workspace, certificate string
	var sealed []byte
	err := tx.QueryRow(ctx, "SELECT id, workspace, certificate, private_key FROM server_issuers WHERE "+condition, args...).Scan(&id, &workspace, &certificate, &sealed)
	if _, err = one(id, err); err != nil {
		return 0, nil, err
	}
	issuer, err := s.openIssuer(certificate, sealed, ownerOfServerIssuer(workspace))
	return id, issuer, err
}

// RevokeServerCertificate makes the gateways refuse a certificate at once. One that has
// expired is refused already: it only leaves the list.
func (s *Store) RevokeServerCertificate(ctx context.Context, workspace, serial string) error {
	return s.changeServers(ctx, workspace, func(tx pgx.Tx, _ ServerAuthorities) (AuditEntry, error) {
		found, err := listServerCertificates(ctx, tx, "i.workspace = $1 AND c.serial = $2 AND c.revoked_at IS NULL", workspace, serial)
		if err != nil {
			return AuditEntry{}, err
		}
		if len(found) == 0 {
			return AuditEntry{}, ErrNotFound
		}
		entry := AuditEntry{Action: config.ActionDelete, Kind: kindServerCertificate, Name: found[0].Service, Before: describeIssued(found[0])}
		return entry, s.revokeServer(ctx, tx, workspace, found[0])
	})
}

func (s *Store) revokeServer(ctx context.Context, tx pgx.Tx, workspace string, c ServerCertificate) error {
	id, issuer, err := s.serverIssuer(ctx, tx, "workspace = $1 AND former = $2", workspace, c.Former)
	if err != nil {
		return err
	}
	if !c.NotAfter.After(time.Now()) {
		_, err := tx.Exec(ctx, "DELETE FROM server_certificates WHERE issuer = $1 AND serial = $2", id, c.Serial)
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE server_certificates SET revoked_at = now() WHERE issuer = $1 AND serial = $2", id, c.Serial); err != nil {
		return err
	}
	// The gateways refuse an expired certificate without a list.
	rows, err := tx.Query(ctx, "SELECT serial, revoked_at FROM server_certificates WHERE issuer = $1 AND revoked_at IS NOT NULL AND not_after > now() ORDER BY revoked_at, serial", id)
	if err != nil {
		return err
	}
	revoked, err := pgx.CollectRows(rows, pgx.RowToStructByPos[certificates.Revoked])
	if err != nil {
		return err
	}
	var number int64
	if err := tx.QueryRow(ctx, "UPDATE server_issuers SET revocation_number = revocation_number + 1 WHERE id = $1 RETURNING revocation_number", id).Scan(&number); err != nil {
		return err
	}
	list, err := issuer.Revoke(revoked, number, time.Now())
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE server_issuers SET revocations = $2 WHERE id = $1", id, list)
	return err
}

// changeServers runs change alone, records what it did and publishes what the gateways must
// know of it.
func (s *Store) changeServers(ctx context.Context, workspace string, change func(pgx.Tx, ServerAuthorities) (AuditEntry, error)) error {
	return s.changeAndPublish(ctx, func(tx pgx.Tx) error {
		if _, err := getWorkspace(ctx, tx, workspace); err != nil {
			return err
		}
		before, err := findServerAuthorities(ctx, tx, workspace)
		if err != nil {
			return err
		}
		entry, err := change(tx, before)
		if err != nil {
			return err
		}
		entry.Workspace = &workspace
		return record(ctx, tx, entry)
	})
}

// trustServers writes the authorities of the workspaces in the services of a snapshot.
func trustServers(ctx context.Context, q querier, snapshot *config.Snapshot) error {
	rows, err := q.Query(ctx, "SELECT workspace, certificate, COALESCE(revocations, '') FROM server_issuers ORDER BY workspace, former")
	if err != nil {
		return err
	}
	authorities, err := pgx.CollectRows(rows, pgx.RowToStructByPos[config.ServerAuthority])
	if err != nil {
		return err
	}
	if rows, err = q.Query(ctx, "SELECT certificate FROM retired_server_issuers"); err != nil {
		return err
	}
	retired, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	return snapshot.Trust(authorities, retired)
}

func describeIssued(what any) json.RawMessage {
	document, _ := json.Marshal(what) // strings, dates and booleans only
	return document
}

// serverExpiries tells until when the server of each service has a certificate, for those
// that the gateways check with the authority of their workspace. A renewed certificate hides
// the previous one, and one for a former host does not count.
func serverExpiries(ctx context.Context, q querier) ([]HostCertificate, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (i.workspace, c.service) i.workspace, c.service, c.not_before, c.not_after
		FROM server_certificates c JOIN server_issuers i ON i.id = c.issuer
		JOIN entities e ON e.workspace = i.workspace AND e.name = c.service AND e.spec->>'host' = c.host AND `+trustsIssuer+`
		WHERE c.revoked_at IS NULL ORDER BY i.workspace, c.service, c.not_after DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (HostCertificate, error) {
		var c HostCertificate
		err := row.Scan(&c.Workspace, &c.Service, &c.NotBefore, &c.NotAfter)
		return c, err
	})
}
