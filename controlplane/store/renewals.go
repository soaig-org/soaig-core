package store

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const (
	kindServerRenewal config.Kind = "server_renewal"

	renewalSecretBytes = 32
	// RenewedLifetime is the life of the certificates that the servers ask for.
	RenewedLifetime = 90 * 24 * time.Hour
	// renewalAuthor stands for the server in the audit log.
	renewalAuthor = "acme"

	orderLifetime = 24 * time.Hour
	// maxOrders is for a service, during the life of an order. A server needs one every two
	// months: more of them come from a client that starts again and again.
	maxOrders = 50

	nonceLifetime = time.Hour
	nonceOwner    = "renewal-nonce"
)

// ServerRenewal lets the server of a service ask for its certificates itself.
type ServerRenewal struct {
	Service    string     `json:"service"`
	KeyID      string     `json:"key_id"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// RenewalAccount is a client of ACME, bound to one service.
type RenewalAccount struct {
	Workspace, Service string
	// Thumbprint names its public key.
	Thumbprint string
}

// RenewalOrder is what a client of ACME asked for.
type RenewalOrder struct {
	ID, Host  string
	ExpiresAt time.Time
	// Certificate is in PEM, with its authority. Empty until FinishRenewalOrder.
	Certificate string
}

func ownerOfRenewal(keyID string) string { return "server-renewal/" + keyID }

// CreateServerRenewal draws the secret of the server of a service. Nothing shows it again.
func (s *Store) CreateServerRenewal(ctx context.Context, workspace, service string) (created ServerRenewal, secret []byte, err error) {
	if s.keys == nil {
		return created, nil, ErrNoEncryptionKey
	}
	secret = make([]byte, renewalSecretBytes)
	_, _ = rand.Read(secret) // never fails
	created = ServerRenewal{Service: service, KeyID: rand.Text(), CreatedBy: authorOf(ctx)}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The authority signs the certificates: without it, the secret would open nothing.
		err := tx.QueryRow(ctx, `INSERT INTO server_renewals (key_id, service, private_key, created_by)
			SELECT $3, e.id, $4, $5 FROM entities e JOIN server_issuers i ON i.workspace = e.workspace AND NOT i.former
			WHERE e.workspace = $1 AND e.kind = 'service' AND e.name = $2 RETURNING created_at`,
			workspace, service, created.KeyID, s.keys.Seal(secret, ownerOfRenewal(created.KeyID)), created.CreatedBy).Scan(&created.CreatedAt)
		if sqlState(err) == uniqueViolation {
			return ErrConflict
		}
		if _, err = one(created, err); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionCreate, Workspace: &workspace, Kind: kindServerRenewal, Name: service, After: describeIssued(created)})
	})
	return created, secret, err
}

// DeleteServerRenewal refuses the next requests of the server. Its certificates still work.
func (s *Store) DeleteServerRenewal(ctx context.Context, workspace, service string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		found, err := listServerRenewals(ctx, tx, "e.workspace = $1 AND e.name = $2", workspace, service)
		if err != nil {
			return err
		}
		if len(found) == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, "DELETE FROM server_renewals WHERE key_id = $1", found[0].KeyID); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Workspace: &workspace, Kind: kindServerRenewal, Name: service, Before: describeIssued(found[0])})
	})
}

// ServerRenewals lists the services of a workspace whose server renews its certificates.
func (s *Store) ServerRenewals(ctx context.Context, workspace string) ([]ServerRenewal, error) {
	return listServerRenewals(ctx, s.pool, "e.workspace = $1", workspace)
}

func listServerRenewals(ctx context.Context, q querier, condition string, args ...any) ([]ServerRenewal, error) {
	rows, err := q.Query(ctx, `SELECT e.name, r.key_id, r.created_by, r.created_at, r.last_used_at
		FROM server_renewals r JOIN entities e ON e.id = r.service WHERE `+condition+` ORDER BY e.name COLLATE "C"`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ServerRenewal])
}

// RenewalSecret returns the secret that a client must know to serve a service.
func (s *Store) RenewalSecret(ctx context.Context, workspace, service, keyID string) ([]byte, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT r.private_key FROM server_renewals r JOIN entities e ON e.id = r.service
		WHERE e.workspace = $1 AND e.name = $2 AND r.key_id = $3`, workspace, service, keyID).Scan(&sealed)
	if _, err = one(sealed, err); err != nil {
		return nil, err
	}
	if s.keys == nil {
		return nil, ErrNoEncryptionKey
	}
	return s.keys.Open(sealed, ownerOfRenewal(keyID))
}

// SaveRenewalAccount keeps the public key of a client that knows the secret of keyID.
func (s *Store) SaveRenewalAccount(ctx context.Context, keyID, thumbprint string, public []byte) error {
	_, err := s.pool.Exec(ctx, "INSERT INTO renewal_accounts (renewal, thumbprint, public_key) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING", keyID, thumbprint, public)
	return err
}

// RenewalAccountKey returns the public key of a client, or ErrNotFound.
func (s *Store) RenewalAccountKey(ctx context.Context, account RenewalAccount) ([]byte, error) {
	var public []byte
	err := s.pool.QueryRow(ctx, "SELECT a.public_key FROM renewal_accounts a WHERE "+ofAccount, account.args()...).Scan(&public)
	return one(public, err)
}

// ofAccount is a condition on the columns renewal and thumbprint of a table a.
const ofAccount = `a.thumbprint = $3 AND a.renewal = (SELECT r.key_id FROM server_renewals r
	JOIN entities e ON e.id = r.service WHERE e.workspace = $1 AND e.name = $2)`

func (a RenewalAccount) args(more ...any) []any {
	return append([]any{a.Workspace, a.Service, a.Thumbprint}, more...)
}

// NewRenewalNonce returns a value that UseRenewalNonce accepts once, on any instance of the
// control plane. The database only learns the ones that come back, from known clients.
func (s *Store) NewRenewalNonce() (string, error) {
	if s.keys == nil {
		return "", ErrNoEncryptionKey
	}
	drawn := binary.BigEndian.AppendUint64(nil, uint64(time.Now().Unix())) // #nosec G115 -- after 1970
	return base64.RawURLEncoding.EncodeToString(s.keys.Seal(drawn, nonceOwner)), nil
}

// UseRenewalNonce returns ErrNotFound for a nonce that is not one, too old or used already.
func (s *Store) UseRenewalNonce(ctx context.Context, nonce string) error {
	if !s.isFresh(nonce) {
		return ErrNotFound
	}
	if _, err := s.pool.Exec(ctx, "DELETE FROM renewal_nonces WHERE used_at < now() - $1::interval", 2*nonceLifetime); err != nil {
		return err
	}
	added, err := s.pool.Exec(ctx, "INSERT INTO renewal_nonces (nonce) VALUES ($1) ON CONFLICT DO NOTHING", nonce)
	if err == nil && added.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *Store) isFresh(nonce string) bool {
	sealed, err := base64.RawURLEncoding.Strict().DecodeString(nonce)
	if err != nil || s.keys == nil {
		return false
	}
	drawn, err := s.keys.Open(sealed, nonceOwner)
	return err == nil && time.Since(time.Unix(int64(binary.BigEndian.Uint64(drawn)), 0)) < nonceLifetime // #nosec G115 -- from NewRenewalNonce
}

// CreateRenewalOrder prepares the certificate of the service of a client. It returns
// ErrOtherHost, with an order that holds the right host, when the client wants another one.
func (s *Store) CreateRenewalOrder(ctx context.Context, account RenewalAccount, host string) (RenewalOrder, error) {
	order := RenewalOrder{ID: rand.Text(), ExpiresAt: time.Now().Add(orderLifetime).Truncate(time.Second)}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM renewal_orders WHERE expires_at <= now()"); err != nil {
			return err
		}
		// The orders of a service come one after the other, or several would pass the limit.
		var keyID string
		err := tx.QueryRow(ctx, `SELECT e.spec->>'host', r.key_id FROM entities e JOIN server_renewals r ON r.service = e.id
			WHERE e.workspace = $1 AND e.name = $2 FOR UPDATE OF r`, account.Workspace, account.Service).Scan(&order.Host, &keyID)
		if _, err = one(order, err); err != nil {
			return err
		}
		if host != order.Host {
			return ErrOtherHost
		}
		var recent int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM renewal_orders WHERE renewal = $1", keyID).Scan(&recent); err != nil {
			return err
		}
		if recent >= maxOrders {
			return ErrTooManyOrders
		}
		_, err = tx.Exec(ctx, `INSERT INTO renewal_orders (id, renewal, thumbprint, host, expires_at)
			SELECT $4, a.renewal, a.thumbprint, $5, $6 FROM renewal_accounts a WHERE `+ofAccount, account.args(order.ID, order.Host, order.ExpiresAt)...)
		return err
	})
	return order, err
}

// RenewalOrder returns an order of a client, or ErrNotFound.
func (s *Store) RenewalOrder(ctx context.Context, account RenewalAccount, id string) (RenewalOrder, error) {
	return findRenewalOrder(ctx, s.pool, account, id)
}

func findRenewalOrder(ctx context.Context, q querier, account RenewalAccount, id string) (RenewalOrder, error) {
	order := RenewalOrder{ID: id}
	err := q.QueryRow(ctx, "SELECT a.host, a.expires_at, COALESCE(a.certificate, '') FROM renewal_orders a WHERE a.id = $4 AND a.expires_at > now() AND "+ofAccount,
		account.args(id)...).Scan(&order.Host, &order.ExpiresAt, &order.Certificate)
	return one(order, err)
}

// FinishRenewalOrder signs the key of the server. A second call returns the same certificate.
func (s *Store) FinishRenewalOrder(ctx context.Context, account RenewalAccount, id string, public any) (RenewalOrder, error) {
	var order RenewalOrder
	ctx = WithAuthor(ctx, renewalAuthor)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lock(ctx, tx, writeLock); err != nil {
			return err
		}
		var err error
		if order, err = findRenewalOrder(ctx, tx, account, id); err != nil || order.Certificate != "" {
			return err
		}
		saved, certificate, err := s.issueServer(ctx, tx, account.Workspace, WantedServerCertificate{Service: account.Service, Public: public, Lifetime: RenewedLifetime})
		if err != nil {
			return err
		}
		if saved.Host != order.Host {
			return ErrHostChanged
		}
		authorities, err := findServerAuthorities(ctx, tx, account.Workspace)
		if err != nil {
			return err
		}
		order.Certificate = certificate + authorities.Current.Certificate
		_, err = tx.Exec(ctx, "UPDATE renewal_orders SET certificate = $2 WHERE id = $1", id, order.Certificate)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE server_renewals SET last_used_at = now() FROM renewal_orders o WHERE o.id = $1 AND key_id = o.renewal", id)
		return err
	})
	return order, err
}

var (
	// ErrTooManyOrders is returned to a client that asks for certificates without end.
	ErrTooManyOrders = errors.New("too many orders for this service")
	// ErrOtherHost is returned to a client that asks for a name that is not the one of its service.
	ErrOtherHost = errors.New("this is not the host of the service")
	// ErrHostChanged is returned for an order that began before the service changed.
	ErrHostChanged = errors.New("the host of the service changed")
)
