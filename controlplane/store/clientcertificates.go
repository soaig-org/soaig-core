package store

import (
	"context"
	"crypto/x509"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	kindClientAuthority   config.Kind = "client_authority"
	kindClientCertificate config.Kind = "client_certificate"
)

// ClientAuthority signs the certificates of the clients of a workspace.
type ClientAuthority struct {
	// Certificate is in PEM.
	Certificate string    `json:"certificate"`
	NotAfter    time.Time `json:"not_after"`
	// Used tells whether a workspace asks its clients for a certificate of this authority. An
	// administrator may give it to other workspaces too.
	Used bool `json:"used"`
}

// ClientCertificate is a certificate given to a client, without its private key.
type ClientCertificate struct {
	Serial    string     `json:"serial"`
	Name      string     `json:"name"`
	NotBefore time.Time  `json:"not_before"`
	NotAfter  time.Time  `json:"not_after"`
	CreatedBy string     `json:"created_by"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// WantedClientCertificate is what to sign for a client.
type WantedClientCertificate struct {
	Name string
	// Public is the key of the client.
	Public   any
	Lifetime time.Duration
}

func ownerOfIssuer(workspace string) string { return "client-issuer/" + workspace }

// usesIssuer is a condition on a workspace w and its issuer i.
const usesIssuer = "strpos(w.client_authorities, i.certificate) > 0"

const clientCertificateColumns = "serial, name, not_before, not_after, created_by, revoked_at"

// ClientAuthority returns the authority of a workspace, or nil without one.
func (s *Store) ClientAuthority(ctx context.Context, workspace string) (*ClientAuthority, error) {
	return findClientAuthority(ctx, s.pool, workspace)
}

func findClientAuthority(ctx context.Context, q querier, workspace string) (*ClientAuthority, error) {
	rows, err := q.Query(ctx, "SELECT certificate, not_after, EXISTS (SELECT FROM workspaces w WHERE "+usesIssuer+
		") FROM client_issuers i WHERE workspace = $1", workspace)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowToAddrOfStructByPos[ClientAuthority])
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// ClientCertificates lists what the authority of a workspace signed, by name, then the
// latest first. A revoked certificate leaves the list once it has expired.
func (s *Store) ClientCertificates(ctx context.Context, workspace string) ([]ClientCertificate, error) {
	return listClientCertificates(ctx, s.pool, "workspace = $1 AND (revoked_at IS NULL OR not_after > now())", workspace)
}

func listClientCertificates(ctx context.Context, q querier, condition string, args ...any) ([]ClientCertificate, error) {
	rows, err := q.Query(ctx, "SELECT "+clientCertificateColumns+" FROM client_certificates WHERE "+condition+
		` ORDER BY name COLLATE "C", not_before DESC, serial`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ClientCertificate])
}

// CreateClientAuthority gives an authority to a workspace. With replace, it takes the place
// of the current one at once: every certificate that this one signed is refused.
func (s *Store) CreateClientAuthority(ctx context.Context, workspace string, replace bool) (ClientAuthority, error) {
	if s.keys == nil {
		return ClientAuthority{}, ErrNoEncryptionKey
	}
	issuer := certificates.NewIssuer("Clients of "+workspace, x509.ExtKeyUsageClientAuth, time.Now())
	var created ClientAuthority
	err := s.changeAndPublish(ctx, func(tx pgx.Tx) error {
		if _, err := getWorkspace(ctx, tx, workspace); err != nil {
			return err
		}
		before, err := findClientAuthority(ctx, tx, workspace)
		if err != nil {
			return err
		}
		if before != nil && !replace {
			return ErrConflict
		}
		created = ClientAuthority{Certificate: issuer.Certificate(), NotAfter: issuer.NotAfter(), Used: before != nil && before.Used}
		entry := AuditEntry{
			Action: config.ActionCreate, Workspace: &workspace, Kind: kindClientAuthority, Name: workspace, After: describeIssued(created),
		}
		if before != nil {
			entry.Action, entry.Before = config.ActionUpdate, describeIssued(before)
		}
		if err := s.saveIssuer(ctx, tx, workspace, before, issuer); err != nil {
			return err
		}
		return record(ctx, tx, entry)
	})
	return created, err
}

func (s *Store) saveIssuer(ctx context.Context, tx pgx.Tx, workspace string, former *ClientAuthority, issuer *certificates.Issuer) error {
	if former != nil {
		if err := forgetIssuer(ctx, tx, workspace, former.Certificate, issuer.Certificate()); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, "INSERT INTO client_issuers (workspace, certificate, private_key, not_after) VALUES ($1, $2, $3, $4)",
		workspace, issuer.Certificate(), s.keys.Seal([]byte(issuer.Key()), ownerOfIssuer(workspace)), issuer.NotAfter())
	return err
}

// forgetIssuer removes an authority with what it signed, and puts the next one where the
// workspaces name it: they never open in between.
func forgetIssuer(ctx context.Context, tx pgx.Tx, workspace, former, next string) error {
	if _, err := tx.Exec(ctx, "UPDATE workspaces SET client_authorities = replace(client_authorities, $1, $2) WHERE strpos(client_authorities, $1) > 0", former, next); err != nil {
		return err
	}
	return retireIssuer(ctx, tx, workspace)
}

// retireIssuer removes the authority of a workspace, if any, with what it signed. Only its
// certificate is kept, to refuse it for good.
func retireIssuer(ctx context.Context, tx pgx.Tx, workspace string) error {
	_, err := tx.Exec(ctx, `WITH retired AS (DELETE FROM client_issuers WHERE workspace = $1 RETURNING certificate)
		INSERT INTO retired_client_issuers (certificate) SELECT certificate FROM retired`, workspace)
	return err
}

// releaseIssuer retires the authority of a workspace that goes away, unless another
// workspace needs it.
func releaseIssuer(ctx context.Context, tx pgx.Tx, workspace string) error {
	if err := lock(ctx, tx, writeLock); err != nil {
		return err
	}
	lent, err := isLent(ctx, tx, workspace)
	if err != nil {
		return err
	}
	if lent {
		return ErrAuthorityInUse
	}
	return retireIssuer(ctx, tx, workspace)
}

// refuseRetired refuses the authorities of a workspace when one was replaced or deleted: the
// clients that it revoked would come back.
func refuseRetired(ctx context.Context, q querier, authorities *string) error {
	var retired bool
	if err := q.QueryRow(ctx, "SELECT EXISTS (SELECT FROM retired_client_issuers WHERE strpos($1, certificate) > 0)", authorities).Scan(&retired); err != nil {
		return err
	}
	if retired {
		return &config.ValidationError{Problems: []config.Problem{{
			Path: "client_authorities", Message: "holds an authority of Soaig that was replaced or deleted: read the current one again",
		}}}
	}
	return nil
}

// DeleteClientAuthority removes the authority of a workspace, with what it signed. It
// refuses while the clients need one of its certificates.
func (s *Store) DeleteClientAuthority(ctx context.Context, workspace string) error {
	return s.changeAndPublish(ctx, func(tx pgx.Tx) error {
		before, err := findClientAuthority(ctx, tx, workspace)
		if err != nil {
			return err
		}
		if before == nil {
			return ErrNotFound
		}
		if before.Used {
			return ErrAuthorityInUse
		}
		if err := retireIssuer(ctx, tx, workspace); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionDelete, Workspace: &workspace, Kind: kindClientAuthority, Name: workspace, Before: describeIssued(before),
		})
	})
}

// IssueClientCertificate signs the certificate of a client. It returns it in PEM too: the
// store does not keep it.
func (s *Store) IssueClientCertificate(ctx context.Context, workspace string, wanted WantedClientCertificate) (ClientCertificate, string, error) {
	var saved ClientCertificate
	var issued certificates.Issued
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The authority must not be replaced meanwhile.
		if err := lock(ctx, tx, writeLock); err != nil {
			return err
		}
		issuer, err := s.issuerOf(ctx, tx, workspace)
		if err != nil {
			return err
		}
		issued = issuer.Issue(wanted.Name, wanted.Public, wanted.Lifetime, time.Now())
		saved = ClientCertificate{Serial: issued.Serial, Name: wanted.Name, NotBefore: issued.NotBefore, NotAfter: issued.NotAfter, CreatedBy: authorOf(ctx)}
		if _, err := tx.Exec(ctx, `INSERT INTO client_certificates (workspace, serial, name, not_before, not_after, created_by)
			VALUES ($1, $2, $3, $4, $5, $6)`, workspace, saved.Serial, saved.Name, saved.NotBefore, saved.NotAfter, saved.CreatedBy); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionCreate, Workspace: &workspace, Kind: kindClientCertificate, Name: saved.Name, After: describeIssued(saved),
		})
	})
	return saved, issued.PEM, err
}

// issuerOf opens the authority of a workspace.
func (s *Store) issuerOf(ctx context.Context, tx pgx.Tx, workspace string) (*certificates.Issuer, error) {
	var certificate string
	var sealed []byte
	err := tx.QueryRow(ctx, "SELECT certificate, private_key FROM client_issuers WHERE workspace = $1", workspace).Scan(&certificate, &sealed)
	if _, err = one(certificate, err); err != nil {
		return nil, err
	}
	return s.openIssuer(certificate, sealed, ownerOfIssuer(workspace))
}

// openIssuer reads an authority, whose private key is bound to its owner.
func (s *Store) openIssuer(certificate string, sealed []byte, owner string) (*certificates.Issuer, error) {
	if s.keys == nil {
		return nil, ErrNoEncryptionKey
	}
	key, err := s.keys.Open(sealed, owner)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnreadableAuthority, err)
	}
	return certificates.LoadIssuer(certificate, string(key))
}

// RevokeClientCertificate makes the gateways refuse a certificate at once. One that has
// expired is refused already: it only leaves the list.
func (s *Store) RevokeClientCertificate(ctx context.Context, workspace, serial string) error {
	return s.changeAndPublish(ctx, func(tx pgx.Tx) error {
		found, err := listClientCertificates(ctx, tx, "workspace = $1 AND serial = $2 AND revoked_at IS NULL", workspace, serial)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return ErrNotFound
		}
		if err := s.revoke(ctx, tx, workspace, found[0]); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionDelete, Workspace: &workspace, Kind: kindClientCertificate, Name: found[0].Name, Before: describeIssued(found[0]),
		})
	})
}

func (s *Store) revoke(ctx context.Context, tx pgx.Tx, workspace string, c ClientCertificate) error {
	if !c.NotAfter.After(time.Now()) {
		_, err := tx.Exec(ctx, "DELETE FROM client_certificates WHERE workspace = $1 AND serial = $2", workspace, c.Serial)
		return err
	}
	issuer, err := s.issuerOf(ctx, tx, workspace)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE client_certificates SET revoked_at = now() WHERE workspace = $1 AND serial = $2", workspace, c.Serial); err != nil {
		return err
	}
	// The gateways refuse an expired certificate without a list.
	if _, err := tx.Exec(ctx, "DELETE FROM client_certificates WHERE workspace = $1 AND revoked_at IS NOT NULL AND not_after <= now()", workspace); err != nil {
		return err
	}
	return writeRevocations(ctx, tx, workspace, issuer)
}

func writeRevocations(ctx context.Context, tx pgx.Tx, workspace string, issuer *certificates.Issuer) error {
	rows, err := tx.Query(ctx, "SELECT serial, revoked_at FROM client_certificates WHERE workspace = $1 AND revoked_at IS NOT NULL ORDER BY revoked_at, serial", workspace)
	if err != nil {
		return err
	}
	revoked, err := pgx.CollectRows(rows, pgx.RowToStructByPos[certificates.Revoked])
	if err != nil {
		return err
	}
	var number int64
	if err := tx.QueryRow(ctx, "UPDATE client_issuers SET revocation_number = revocation_number + 1 WHERE workspace = $1 RETURNING revocation_number", workspace).Scan(&number); err != nil {
		return err
	}
	list, err := issuer.Revoke(revoked, number, time.Now())
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE client_issuers SET revocations = $2 WHERE workspace = $1", workspace, list)
	return err
}

// changeAndPublish runs change alone, and publishes what the gateways must know of it.
func (s *Store) changeAndPublish(ctx context.Context, change func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		if err := change(tx); err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, entities)
		if err != nil {
			return err
		}
		return s.publishDifference(ctx, tx, snapshot)
	})
}

// isLent tells whether another workspace uses the authority of this one.
func isLent(ctx context.Context, q querier, workspace string) (bool, error) {
	var lent bool
	err := q.QueryRow(ctx, "SELECT EXISTS (SELECT FROM client_issuers i JOIN workspaces w ON "+usesIssuer+
		" WHERE i.workspace = $1 AND w.name <> $1)", workspace).Scan(&lent)
	return lent, err
}

// addRevocations adds what the authorities of the workspaces revoked to the lists that the
// administrators gave, for each workspace that uses one, its own or not.
func addRevocations(ctx context.Context, q querier, lists map[string]string) error {
	rows, err := q.Query(ctx, "SELECT w.name, i.revocations FROM client_issuers i JOIN workspaces w ON "+usesIssuer+
		" WHERE i.revocations IS NOT NULL ORDER BY w.name, i.workspace")
	if err != nil {
		return err
	}
	var workspace, list string
	_, err = pgx.ForEachRow(rows, []any{&workspace, &list}, func() error {
		lists[workspace] = strings.Join([]string{lists[workspace], list}, "")
		return nil
	})
	return err
}

// clientExpiries tells until when each client has a certificate, for the authorities in use. A renewed certificate hides the previous one.
func clientExpiries(ctx context.Context, q querier) ([]HostCertificate, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (c.workspace, c.name) c.workspace, c.name, c.not_before, c.not_after
		FROM client_certificates c JOIN client_issuers i ON i.workspace = c.workspace JOIN workspaces w ON `+usesIssuer+`
		WHERE c.revoked_at IS NULL ORDER BY c.workspace, c.name, c.not_after DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (HostCertificate, error) {
		c := HostCertificate{Issued: true}
		err := row.Scan(&c.Workspace, &c.Client, &c.NotBefore, &c.NotAfter)
		return c, err
	})
}
