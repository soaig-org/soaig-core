package store

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// Channel is the PostgreSQL notification sent when the gateways must receive something.
const Channel = "soaig_snapshot"

const keptSnapshots = 100

// Snapshot is a published configuration.
type Snapshot struct {
	Version   uint64    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Body      []byte    `json:"-"`
	Signature []byte    `json:"-"`
}

// LatestSnapshot returns the active configuration.
func (s *Store) LatestSnapshot(ctx context.Context) (Snapshot, error) {
	rows, err := s.pool.Query(ctx, "SELECT version, created_at, body, signature FROM snapshots ORDER BY version DESC LIMIT 1")
	if err != nil {
		return Snapshot{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Snapshot]))
}

func hasSnapshot(ctx context.Context, tx pgx.Tx) (bool, error) {
	var published bool
	err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT FROM snapshots)").Scan(&published)
	return published, err
}

// publish stores a signed snapshot, forgets the oldest ones and wakes up every
// instance of the control plane.
func (s *Store) publish(ctx context.Context, tx pgx.Tx, snapshot *config.Snapshot) error {
	body, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	batch := &pgx.Batch{}
	batch.Queue("INSERT INTO snapshots (version, body, signature) VALUES ($1, $2, $3)",
		snapshot.Version, body, ed25519.Sign(s.signer, body))
	batch.Queue("DELETE FROM snapshots WHERE version NOT IN (SELECT version FROM snapshots ORDER BY version DESC LIMIT $1)", keptSnapshots)
	batch.Queue("SELECT pg_notify($1, $2)", Channel, fmt.Sprint(snapshot.Version))
	return tx.SendBatch(ctx, batch).Close()
}

// wake tells every instance of the control plane that the certificates of the gateways may
// have changed, without a new snapshot.
func wake(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "SELECT pg_notify($1, '')", Channel)
	return err
}

// Listen calls notify after each publication, by any instance. It returns when
// the connection is lost or ctx ends.
func (s *Store) Listen(ctx context.Context, notify func()) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// The connection keeps listening: do not give it back to the pool.
	raw := conn.Hijack()
	defer func() {
		closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		_ = raw.Close(closing)
	}()
	if _, err := raw.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	// A snapshot may have been published before LISTEN took effect.
	notify()
	for {
		if _, err := raw.WaitForNotification(ctx); err != nil {
			return err
		}
		notify()
	}
}
