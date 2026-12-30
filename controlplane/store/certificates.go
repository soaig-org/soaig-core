package store

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/certificates"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/keyring"
)

const kindCertificate config.Kind = "certificate"

// Purposes of a certificate: the gateways prove who they are to the clients of the hosts,
// or to a service that checks its clients.
const (
	PurposeServer = "server"
	PurposeClient = "client"
)

// Certificate is a public certificate of a workspace, without its private key.
type Certificate struct {
	Workspace string `json:"-"`
	Name      string `json:"name"`
	Purpose   string `json:"purpose"`
	certificates.Description
	// Hosts are the ones of the workspace that the gateways serve with it.
	Hosts []string `json:"hosts"`
	// Readable is false when the encryption keys do not open the private key any more.
	Readable  bool      `json:"readable"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Served is what the gateways receive about HTTPS.
type Served struct {
	// Certificates start with the one that lasts the longest.
	Certificates []ServedCertificate
	Challenges   []ServedChallenge
	// Clients are the ones that the gateways show to services.
	Clients []ServedClient
}

// ServedClient is a certificate that the services of a workspace may name.
type ServedClient struct {
	Workspace, Name, Chain string
	Key                    []byte
}

// ServedCertificate is a certificate for some hosts of a workspace.
type ServedCertificate struct {
	Workspace string
	Hosts     []string
	Chain     string
	Key       []byte
	NotAfter  time.Time
}

// ServedChallenge lets a gateway prove to an authority that it serves a host.
type ServedChallenge struct{ Workspace, Host, Thumbprint string }

// HostCertificate tells until when a host has a certificate, or a workspace has one for
// its services.
type HostCertificate struct {
	Workspace, Host string
	// NotAfter is zero when an automatic certificate is not there yet.
	NotAfter  time.Time
	Automatic bool
	// Failing is true when the last attempt to obtain an automatic one failed.
	Failing bool
	// Client is the name of a certificate for services, which has no host.
	Client string
	// Issued is true when Client is a client of the workspace instead, whose certificate comes
	// from its authority.
	Issued bool
	// Service is the one whose server has this certificate, from the authority of its
	// workspace. It has no Host.
	Service string
	// NotBefore is only known for the certificates that an authority of a workspace signed.
	NotBefore time.Time
}

// savedCertificate is a row, with the hosts that its workspace serves.
type savedCertificate struct {
	Workspace, Name, Purpose, Chain string
	PrivateKey                      []byte
	UpdatedAt                       time.Time
	WorkspaceHosts                  []string
}

// owner ties a private key to its row, see keyring.Seal. A name holds no slash.
func (c savedCertificate) owner() string { return "certificate/" + c.Workspace + "/" + c.Name }

// selectServedHosts gives the hosts of each workspace: its list, or without one what its
// routes name.
const selectServedHosts = `SELECT name, COALESCE(workspaces.hosts, named.hosts) AS hosts FROM workspaces LEFT JOIN (
	SELECT workspace, array_agg(DISTINCT host ORDER BY host) AS hosts
	FROM entities, jsonb_array_elements_text(spec->'hosts') AS host WHERE kind = 'route' GROUP BY workspace
	) named ON named.workspace = workspaces.name`

// ServedHosts returns the hosts that a certificate of the workspace may be for.
func (s *Store) ServedHosts(ctx context.Context, workspace string) ([]string, error) {
	rows, err := s.pool.Query(ctx, "SELECT hosts FROM ("+selectServedHosts+") w WHERE name = $1", workspace)
	if err != nil {
		return nil, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowTo[[]string]))
}

func listCertificates(ctx context.Context, q querier, condition string, args ...any) ([]savedCertificate, error) {
	rows, err := q.Query(ctx, `SELECT c.workspace, c.name, c.purpose, c.chain, c.private_key, c.updated_at, w.hosts
		FROM certificates c JOIN (`+selectServedHosts+`) w ON w.name = c.workspace `+condition+" ORDER BY c.workspace, c.name", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[savedCertificate])
}

// sealedTables hold private keys, and secrets. owner is what ties a key to its row, see keyring.Seal.
// lost is what happens to a row whose key cannot be read any more: the control plane
// replaces what it obtained itself, and keeps the rest to tell which one is missing.
var sealedTables = []struct{ name, owner, lost string }{
	{"certificates", "'certificate/' || workspace || '/' || name", ""},
	{"automatic_certificates", "'automatic/' || host", "UPDATE automatic_certificates SET chain = NULL, private_key = NULL, next_at = now()"},
	{"authenticators", "'authenticator/' || user_name", ""},
	{"acme_accounts", "'acme/' || directory", "DELETE FROM acme_accounts"},
	{"client_issuers", "'client-issuer/' || workspace", ""},
	{"server_issuers", "'server-issuer/' || workspace", ""},
	{"server_renewals", "'server-renewal/' || key_id", ""},
}

// UseKeys gives the keys that encrypt the private keys of the certificates and the secrets of
// the authenticators, and encrypts again with the first one what another had encrypted.
// Without it, or with nil, the store accepts neither.
func (s *Store) UseKeys(ctx context.Context, keys *keyring.Keyring) error {
	s.keys = keys
	if keys == nil {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Another instance may replace a certificate now.
		if _, err := tx.Exec(ctx, "LOCK TABLE certificates, automatic_certificates, acme_accounts, authenticators, client_issuers, server_issuers, server_renewals IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		for _, table := range sealedTables {
			if err := s.sealAgain(ctx, tx, table.name, table.owner, table.lost); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) sealAgain(ctx context.Context, tx pgx.Tx, table, owner, lost string) error {
	rows, err := tx.Query(ctx, "SELECT "+owner+", private_key FROM "+table+" WHERE private_key IS NOT NULL")
	if err != nil {
		return err
	}
	type secret struct {
		Owner  string
		Sealed []byte
	}
	secrets, err := pgx.CollectRows(rows, pgx.RowToStructByPos[secret])
	if err != nil {
		return err
	}
	for _, found := range secrets {
		opened, err := s.keys.Open(found.Sealed, found.Owner)
		switch {
		case err != nil && lost != "":
			_, err = tx.Exec(ctx, lost+" WHERE "+owner+" = $1", found.Owner)
		case err != nil || s.keys.IsCurrent(found.Sealed):
			continue // Certificates and ServedCertificates tell which one cannot be read
		default:
			_, err = tx.Exec(ctx, "UPDATE "+table+" SET private_key = $2 WHERE "+owner+" = $1", found.Owner, s.keys.Seal(opened, found.Owner))
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// open returns the private key of a certificate.
func (s *Store) open(c savedCertificate) ([]byte, error) {
	if s.keys == nil {
		return nil, ErrNoEncryptionKey
	}
	return s.keys.Open(c.PrivateKey, c.owner())
}

// KeepsCertificates tells whether the store has a key to encrypt them, and the authenticators.
func (s *Store) KeepsCertificates() bool { return s.keys != nil }

// Certificates lists the certificates of a workspace by name.
func (s *Store) Certificates(ctx context.Context, workspace string) ([]Certificate, error) {
	saved, err := listCertificates(ctx, s.pool, "WHERE c.workspace = $1", workspace)
	if err != nil {
		return nil, err
	}
	list := make([]Certificate, len(saved))
	for i, c := range saved {
		if list[i], err = s.describe(c); err != nil {
			return nil, err
		}
	}
	return list, nil
}

func parseSaved(c savedCertificate) (*certificates.Certificate, error) {
	parsed, err := certificates.Parse(c.Chain)
	if err != nil {
		return nil, fmt.Errorf("the certificate %s of the workspace %s: %w", c.Name, c.Workspace, err)
	}
	return parsed, nil
}

func (s *Store) describe(c savedCertificate) (Certificate, error) {
	parsed, err := parseSaved(c)
	if err != nil {
		return Certificate{}, err
	}
	_, unreadable := s.open(c)
	hosts := []string{}
	if c.Purpose == PurposeServer {
		hosts = parsed.Serves(c.WorkspaceHosts)
	}
	return Certificate{
		Workspace: c.Workspace, Name: c.Name, Purpose: c.Purpose, Description: parsed.Describe(), Hosts: hosts,
		Readable: unreadable == nil, UpdatedAt: c.UpdatedAt,
	}, nil
}

// ServedCertificates returns what the gateways need. It fails when a private key cannot be
// read: a list without it would remove a certificate that the gateways still have.
func (s *Store) ServedCertificates(ctx context.Context) (*Served, error) {
	served := &Served{}
	if err := s.addGiven(ctx, served); err != nil {
		return nil, err
	}
	if err := s.addAutomatic(ctx, served); err != nil {
		return nil, err
	}
	slices.SortStableFunc(served.Certificates, func(a, b ServedCertificate) int { return b.NotAfter.Compare(a.NotAfter) })
	return served, nil
}

func (s *Store) addGiven(ctx context.Context, served *Served) error {
	saved, err := listCertificates(ctx, s.pool, "")
	if err != nil {
		return err
	}
	for _, c := range saved {
		described, err := s.describe(c)
		if err != nil {
			return err
		}
		if c.Purpose == PurposeServer && len(described.Hosts) == 0 {
			continue
		}
		key, err := s.open(c)
		if err != nil {
			return fmt.Errorf("the private key of the certificate %s of the workspace %s: %w", c.Name, c.Workspace, err)
		}
		if c.Purpose == PurposeClient {
			served.Clients = append(served.Clients, ServedClient{c.Workspace, c.Name, c.Chain, key})
			continue
		}
		served.Certificates = append(served.Certificates, ServedCertificate{
			Workspace: c.Workspace, Hosts: described.Hosts, Chain: c.Chain, Key: key, NotAfter: described.NotAfter,
		})
	}
	return nil
}

// addAutomatic adds the certificates of an authority, and what proves to it that the
// gateways serve these hosts.
func (s *Store) addAutomatic(ctx context.Context, served *Served) error {
	rows, err := listAutomatic(ctx, s.pool)
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.Thumbprint != nil {
			served.Challenges = append(served.Challenges, ServedChallenge{row.Workspace, row.Host, *row.Thumbprint})
		}
		described, err := row.describe()
		if err != nil {
			return err
		}
		if described == nil {
			continue
		}
		if s.keys == nil {
			return ErrNoEncryptionKey
		}
		key, err := s.keys.Open(row.PrivateKey, ownerOfHost(row.Host))
		if err != nil {
			return fmt.Errorf("the private key of the automatic certificate of %s: %w", row.Host, err)
		}
		served.Certificates = append(served.Certificates, ServedCertificate{
			Workspace: row.Workspace, Hosts: []string{row.Host}, Chain: *row.Chain, Key: key, NotAfter: described.NotAfter,
		})
	}
	return nil
}

// HostCertificates tells, by workspace and by host, until when each host has a certificate,
// then the same by client and by service. It reads no private key.
func (s *Store) HostCertificates(ctx context.Context) ([]HostCertificate, error) {
	given, err := s.givenExpiries(ctx)
	if err != nil {
		return nil, err
	}
	automatic, err := s.automaticExpiries(ctx)
	if err != nil {
		return nil, err
	}
	issued, err := clientExpiries(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	all := slices.Concat(given, automatic)
	// The gateways choose the one that lasts the longest.
	slices.SortStableFunc(all, func(a, b HostCertificate) int {
		return cmp.Or(cmp.Compare(a.Workspace, b.Workspace), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Client, b.Client), b.NotAfter.Compare(a.NotAfter))
	})
	all = slices.CompactFunc(all, func(a, b HostCertificate) bool {
		return a.Workspace == b.Workspace && a.Host == b.Host && a.Client == b.Client
	})
	servers, err := serverExpiries(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	return slices.Concat(all, issued, servers), nil
}

func (s *Store) givenExpiries(ctx context.Context) ([]HostCertificate, error) {
	saved, err := listCertificates(ctx, s.pool, "")
	if err != nil {
		return nil, err
	}
	var all []HostCertificate
	for _, c := range saved {
		parsed, err := parseSaved(c)
		if err != nil {
			return nil, err
		}
		if c.Purpose == PurposeClient {
			all = append(all, HostCertificate{Workspace: c.Workspace, Client: c.Name, NotAfter: parsed.Describe().NotAfter})
			continue
		}
		for _, host := range parsed.Serves(c.WorkspaceHosts) {
			all = append(all, HostCertificate{Workspace: c.Workspace, Host: host, NotAfter: parsed.Describe().NotAfter})
		}
	}
	return all, nil
}

func (s *Store) automaticExpiries(ctx context.Context) ([]HostCertificate, error) {
	rows, err := listAutomatic(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	all := make([]HostCertificate, 0, len(rows))
	for _, row := range rows {
		described, err := row.describe()
		if err != nil {
			return nil, err
		}
		found := HostCertificate{Workspace: row.Workspace, Host: row.Host, Automatic: true, Failing: row.Problem != ""}
		if described != nil {
			found.NotAfter = described.NotAfter
		}
		all = append(all, found)
	}
	return all, nil
}

// NewCertificate is what a workspace gives: a certificate with its chain, in PEM, and its
// key in clear.
type NewCertificate struct {
	Purpose, Chain string
	Key            []byte
}

// PutCertificate creates or replaces a certificate, and wakes up every control plane.
func (s *Store) PutCertificate(ctx context.Context, workspace, name string, given NewCertificate) (Certificate, error) {
	if s.keys == nil {
		return Certificate{}, ErrNoEncryptionKey
	}
	c := savedCertificate{Workspace: workspace, Name: name}
	saved, err := s.changeCertificate(ctx, c, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO certificates (workspace, name, purpose, chain, private_key) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (workspace, name) DO UPDATE SET purpose = $3, chain = $4, private_key = $5, updated_at = now()`,
			workspace, name, given.Purpose, given.Chain, s.keys.Seal(given.Key, c.owner()))
		return err
	})
	if sqlState(err) == foreignKeyViolation {
		return Certificate{}, ErrNotFound
	}
	return saved, err
}

// DeleteCertificate removes a certificate from the database and from the gateways.
func (s *Store) DeleteCertificate(ctx context.Context, workspace, name string) error {
	_, err := s.changeCertificate(ctx, savedCertificate{Workspace: workspace, Name: name}, func(tx pgx.Tx) error {
		deleted, err := tx.Exec(ctx, "DELETE FROM certificates WHERE workspace = $1 AND name = $2", workspace, name)
		if err == nil && deleted.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
	return err
}

// changeCertificate runs change, records it in the audit log and tells every control
// plane. It returns the certificate as it is then.
func (s *Store) changeCertificate(ctx context.Context, c savedCertificate, change func(pgx.Tx) error) (Certificate, error) {
	var after *Certificate
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entry := AuditEntry{Action: config.ActionUpdate, Workspace: &c.Workspace, Kind: kindCertificate, Name: c.Name}
		before, err := s.findCertificate(ctx, tx, c)
		if err != nil {
			return err
		}
		if err := change(tx); err != nil {
			return err
		}
		if after, err = s.findCertificate(ctx, tx, c); err != nil {
			return err
		}
		if err := checkUnused(ctx, tx, before, after); err != nil {
			return err
		}
		if before == nil {
			entry.Action = config.ActionCreate
		} else if after == nil {
			entry.Action = config.ActionDelete
		}
		entry.Before, entry.After = describeCertificate(before), describeCertificate(after)
		if err := record(ctx, tx, entry); err != nil {
			return err
		}
		return wake(ctx, tx)
	})
	if err != nil || after == nil {
		return Certificate{}, err
	}
	return *after, nil
}

func isClient(c *Certificate) bool { return c != nil && c.Purpose == PurposeClient }

// checkUnused refuses a change that takes away a certificate that a service names: its
// calls would fail.
func checkUnused(ctx context.Context, tx pgx.Tx, before, after *Certificate) error {
	if !isClient(before) || isClient(after) {
		return nil
	}
	var used bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM entities WHERE workspace = $1 AND kind = 'service' AND spec->>'client_certificate' = $2)`,
		before.Workspace, before.Name).Scan(&used)
	if err == nil && used {
		return ErrCertificateInUse
	}
	return err
}

// findCertificate returns nil when the workspace has no certificate with this name.
func (s *Store) findCertificate(ctx context.Context, q querier, c savedCertificate) (*Certificate, error) {
	found, err := listCertificates(ctx, q, "WHERE c.workspace = $1 AND c.name = $2", c.Workspace, c.Name)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	described, err := s.describe(found[0])
	return &described, err
}

// describeCertificate is what the audit log says of a certificate. It returns nil for nil.
func describeCertificate(c *Certificate) json.RawMessage {
	if c == nil {
		return nil
	}
	document, _ := json.Marshal(c.Description) // strings and dates only
	return document
}
