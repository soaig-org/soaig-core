package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/certificates"
)

// leaseOfHost is how long the instance that takes a host has it for itself.
const leaseOfHost = "15 minutes"

// AutomaticCertificate is the certificate that an authority signs for a host of a
// workspace.
type AutomaticCertificate struct {
	Host string `json:"host"`
	// Certificate is nil before the first one.
	Certificate *certificates.Description `json:"certificate,omitempty"`
	// Problem is why the last attempt failed. Empty when it did not.
	Problem string `json:"problem,omitempty"`
	// NextAt is when the control plane tries again, or sees whether to renew it.
	NextAt time.Time `json:"next_at"`
}

// DueCertificate is a host whose certificate must be asked for, or looked at.
type DueCertificate struct {
	Host string
	// Chain is the current certificate, empty without one from the current authority.
	Chain string
	// Failures counts the last attempts that failed.
	Failures int
}

// SignedCertificate is what an authority just signed.
type SignedCertificate struct {
	Host string
	// Directory is the address of the authority.
	Directory, Chain string
	Key              []byte
	// NextAt is when to look at it again.
	NextAt time.Time
}

// automaticRow is a row, for each workspace that lists its host.
type automaticRow struct {
	Workspace, Host string
	Chain           *string
	PrivateKey      []byte
	Problem         string
	NextAt          time.Time
	Thumbprint      *string
}

func ownerOfHost(host string) string         { return "automatic/" + host }
func ownerOfAccount(directory string) string { return "acme/" + directory }

func listAutomatic(ctx context.Context, q querier) ([]automaticRow, error) {
	rows, err := q.Query(ctx, `SELECT w.name, c.host, c.chain, c.private_key, c.problem, c.next_at, a.thumbprint
		FROM automatic_certificates c JOIN workspaces w ON w.automatic_certificates AND c.host = ANY(w.hosts)
		LEFT JOIN acme_accounts a ON a.directory = c.directory ORDER BY c.host, w.name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[automaticRow])
}

// PlanCertificates makes one row for each host that wants a certificate from this
// authority, and forgets the others. It returns how many there are.
func (s *Store) PlanCertificates(ctx context.Context, directory string) (int, error) {
	var hosts []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if hosts, err = automaticHosts(ctx, tx); err != nil {
			return err
		}
		added, err := tx.Exec(ctx, `INSERT INTO automatic_certificates (host, directory) SELECT unnest($1::text[]), $2
			ON CONFLICT (host) DO UPDATE SET directory = $2, next_at = now(), failures = 0, problem = ''
			WHERE automatic_certificates.directory <> $2`, hosts, directory)
		if err != nil {
			return err
		}
		removed, err := tx.Exec(ctx, "DELETE FROM automatic_certificates WHERE host <> ALL($1::text[])", hosts)
		if err != nil || added.RowsAffected()+removed.RowsAffected() == 0 {
			return err
		}
		return wake(ctx, tx)
	})
	return len(hosts), err
}

// automaticHosts returns the exact hosts of the workspaces that want automatic
// certificates, without the ones that have a certificate of their own.
func automaticHosts(ctx context.Context, tx pgx.Tx) ([]string, error) {
	rows, err := tx.Query(ctx, "SELECT name, hosts FROM workspaces WHERE automatic_certificates AND hosts IS NOT NULL")
	if err != nil {
		return nil, err
	}
	type wanting struct {
		Name  string
		Hosts []string
	}
	workspaces, err := pgx.CollectRows(rows, pgx.RowToStructByPos[wanting])
	if err != nil || len(workspaces) == 0 {
		return []string{}, err
	}
	hosts := []string{}
	for _, w := range workspaces {
		given, err := givenHosts(ctx, tx, w.Name)
		if err != nil {
			return nil, err
		}
		for _, host := range w.Hosts {
			if !strings.HasPrefix(host, "*") && !given(host) {
				hosts = append(hosts, host)
			}
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts), nil
}

// givenHosts tells which hosts have a certificate that an administrator gave, and that has
// not expired.
func givenHosts(ctx context.Context, q querier, workspace string) (func(host string) bool, error) {
	saved, err := listCertificates(ctx, q, "WHERE c.workspace = $1", workspace)
	if err != nil {
		return nil, err
	}
	var valid []*certificates.Certificate
	for _, c := range saved {
		parsed, err := parseSaved(c)
		if err != nil {
			return nil, err
		}
		if parsed.Describe().NotAfter.After(time.Now()) {
			valid = append(valid, parsed)
		}
	}
	return func(host string) bool {
		return slices.ContainsFunc(valid, func(c *certificates.Certificate) bool { return len(c.Serves([]string{host})) > 0 })
	}, nil
}

// AuthorityKey returns the private key of the account of the control plane at an authority.
// Without one, create makes it, with its thumbprint.
func (s *Store) AuthorityKey(ctx context.Context, directory string, create func() (key []byte, thumbprint string)) ([]byte, error) {
	if s.keys == nil {
		return nil, ErrNoEncryptionKey
	}
	var sealed []byte
	read := func() error {
		return s.pool.QueryRow(ctx, "SELECT private_key FROM acme_accounts WHERE directory = $1", directory).Scan(&sealed)
	}
	err := read()
	if errors.Is(err, pgx.ErrNoRows) {
		key, thumbprint := create()
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			// Another instance may have just created it.
			if _, err := tx.Exec(ctx, "INSERT INTO acme_accounts VALUES ($1, $2, $3) ON CONFLICT DO NOTHING",
				directory, s.keys.Seal(key, ownerOfAccount(directory)), thumbprint); err != nil {
				return err
			}
			return wake(ctx, tx)
		})
		if err == nil {
			err = read()
		}
	}
	if err != nil {
		return nil, err
	}
	return s.keys.Open(sealed, ownerOfAccount(directory))
}

// TakeCertificate returns a host to look at, or ErrNotFound. No other instance looks at it
// for a while.
func (s *Store) TakeCertificate(ctx context.Context) (DueCertificate, error) {
	rows, err := s.pool.Query(ctx, `UPDATE automatic_certificates SET next_at = now() + interval '`+leaseOfHost+`'
		WHERE host = (SELECT host FROM automatic_certificates WHERE next_at <= now() ORDER BY next_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING host, CASE WHEN signed_by = directory THEN COALESCE(chain, '') ELSE '' END, failures`)
	if err != nil {
		return DueCertificate{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[DueCertificate]))
}

// SaveCertificate keeps what the authority signed, and gives it to the gateways.
func (s *Store) SaveCertificate(ctx context.Context, signed SignedCertificate) error {
	if s.keys == nil {
		return ErrNoEncryptionKey
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE automatic_certificates
			SET chain = $2, private_key = $3, signed_by = $4, next_at = $5, failures = 0, problem = '' WHERE host = $1`,
			signed.Host, signed.Chain, s.keys.Seal(signed.Key, ownerOfHost(signed.Host)), signed.Directory, signed.NextAt); err != nil {
			return err
		}
		return wake(ctx, tx)
	})
}

// PostponeCertificate says when to look at a host again. problem is why the attempt
// failed, or empty when there was nothing to do.
func (s *Store) PostponeCertificate(ctx context.Context, host, problem string, nextAt time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE automatic_certificates SET next_at = $2, problem = $3,
		failures = CASE WHEN $3 = '' THEN 0 ELSE failures + 1 END WHERE host = $1`, host, nextAt, problem)
	return err
}

// AutomaticCertificates lists the ones of a workspace by host.
func (s *Store) AutomaticCertificates(ctx context.Context, workspace string) ([]AutomaticCertificate, error) {
	rows, err := listAutomatic(ctx, s.pool)
	if err != nil {
		return nil, err
	}
	list := []AutomaticCertificate{}
	for _, row := range rows {
		if row.Workspace != workspace {
			continue
		}
		described, err := row.describe()
		if err != nil {
			return nil, err
		}
		list = append(list, AutomaticCertificate{Host: row.Host, Certificate: described, Problem: row.Problem, NextAt: row.NextAt})
	}
	return list, nil
}

// describe returns nil without certificate.
func (r automaticRow) describe() (*certificates.Description, error) {
	if r.Chain == nil {
		return nil, nil
	}
	parsed, err := certificates.Parse(*r.Chain)
	if err != nil {
		return nil, fmt.Errorf("the automatic certificate of %s: %w", r.Host, err)
	}
	described := parsed.Describe()
	return &described, nil
}
