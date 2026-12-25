package store

import (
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

// Certificate is a public certificate of a workspace, without its private key.
type Certificate struct {
	Workspace string `json:"-"`
	Name      string `json:"name"`
	certificates.Description
	// Hosts are the ones of the workspace that the gateways serve with it.
	Hosts []string `json:"hosts"`
	// Readable is false when the encryption keys do not open the private key any more.
	Readable  bool      `json:"readable"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ServedCertificate is what the gateways receive.
type ServedCertificate struct {
	Workspace string
	Hosts     []string
	Chain     string
	Key       []byte
	NotAfter  time.Time
}

// savedCertificate is a row, with the hosts of its workspace.
type savedCertificate struct {
	Workspace, Name, Chain string
	PrivateKey             []byte
	UpdatedAt              time.Time
	WorkspaceHosts         []string
}

// owner ties a private key to its row, see keyring.Seal. A name holds no slash.
func (c savedCertificate) owner() string { return "certificate/" + c.Workspace + "/" + c.Name }

func listCertificates(ctx context.Context, q querier, condition string, args ...any) ([]savedCertificate, error) {
	rows, err := q.Query(ctx, `SELECT c.workspace, c.name, c.chain, c.private_key, c.updated_at, w.hosts
		FROM certificates c JOIN workspaces w ON w.name = c.workspace `+condition+" ORDER BY c.workspace, c.name", args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[savedCertificate])
}

// UseKeys gives the keys that encrypt the private keys of the certificates, and encrypts
// again with the first one what another had encrypted. Without it, or with nil, the store
// accepts no certificate.
func (s *Store) UseKeys(ctx context.Context, keys *keyring.Keyring) error {
	s.keys = keys
	if keys == nil {
		return nil
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Another instance may replace a certificate now.
		if _, err := tx.Exec(ctx, "LOCK TABLE certificates IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		saved, err := listCertificates(ctx, tx, "")
		if err != nil {
			return err
		}
		for _, c := range saved {
			secret, err := keys.Open(c.PrivateKey, c.owner())
			if err != nil || keys.IsCurrent(c.PrivateKey) {
				continue // Certificates and ServedCertificates tell which one cannot be read
			}
			_, err = tx.Exec(ctx, "UPDATE certificates SET private_key = $3 WHERE workspace = $1 AND name = $2",
				c.Workspace, c.Name, keys.Seal(secret, c.owner()))
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// open returns the private key of a certificate.
func (s *Store) open(c savedCertificate) ([]byte, error) {
	if s.keys == nil {
		return nil, ErrNoEncryptionKey
	}
	return s.keys.Open(c.PrivateKey, c.owner())
}

// KeepsCertificates tells whether the store has a key to encrypt them.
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

func (s *Store) describe(c savedCertificate) (Certificate, error) {
	parsed, err := certificates.Parse(c.Chain)
	if err != nil {
		return Certificate{}, fmt.Errorf("the certificate %s of the workspace %s: %w", c.Name, c.Workspace, err)
	}
	_, unreadable := s.open(c)
	return Certificate{
		Workspace: c.Workspace, Name: c.Name, Description: parsed.Describe(), Hosts: parsed.Serves(c.WorkspaceHosts),
		Readable: unreadable == nil, UpdatedAt: c.UpdatedAt,
	}, nil
}

// ServedCertificates returns the certificates that the gateways need, the one that lasts
// the longest first. It fails when a private key cannot be read: a list without it would
// remove a certificate that the gateways still have.
func (s *Store) ServedCertificates(ctx context.Context) ([]ServedCertificate, error) {
	saved, err := listCertificates(ctx, s.pool, "")
	if err != nil {
		return nil, err
	}
	served := make([]ServedCertificate, 0, len(saved))
	for _, c := range saved {
		described, err := s.describe(c)
		if err != nil {
			return nil, err
		}
		if len(described.Hosts) == 0 {
			continue
		}
		key, err := s.open(c)
		if err != nil {
			return nil, fmt.Errorf("the private key of the certificate %s of the workspace %s: %w", c.Name, c.Workspace, err)
		}
		served = append(served, ServedCertificate{
			Workspace: c.Workspace, Hosts: described.Hosts, Chain: c.Chain, Key: key, NotAfter: described.NotAfter,
		})
	}
	slices.SortStableFunc(served, func(a, b ServedCertificate) int { return b.NotAfter.Compare(a.NotAfter) })
	return served, nil
}

// PutCertificate creates or replaces a certificate, and wakes up every control plane.
func (s *Store) PutCertificate(ctx context.Context, workspace, name, chain string, key []byte) (Certificate, error) {
	if s.keys == nil {
		return Certificate{}, ErrNoEncryptionKey
	}
	c := savedCertificate{Workspace: workspace, Name: name}
	saved, err := s.changeCertificate(ctx, c, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO certificates (workspace, name, chain, private_key) VALUES ($1, $2, $3, $4)
			ON CONFLICT (workspace, name) DO UPDATE SET chain = $3, private_key = $4, updated_at = now()`,
			workspace, name, chain, s.keys.Seal(key, c.owner()))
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
