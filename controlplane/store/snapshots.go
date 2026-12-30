package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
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
		snapshot.Version, body, s.signer.Sign(body))
	batch.Queue("DELETE FROM snapshots WHERE version NOT IN (SELECT version FROM snapshots ORDER BY version DESC LIMIT $1)", keptSnapshots)
	batch.Queue("SELECT pg_notify($1, $2)", Channel, fmt.Sprint(snapshot.Version))
	return tx.SendBatch(ctx, batch).Close()
}

// Refresh compiles the configuration again, and publishes it when the gateways would read
// something else. Another version of the control plane may have written the last snapshot.
// The error is a *config.ValidationError when this version refuses the configuration: the
// gateways keep the one that they have.
func (s *Store) Refresh(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, entities)
		if err != nil {
			return err
		}
		return s.publishDifference(ctx, tx, snapshot)
	})
}

// publishDifference publishes the snapshot, unless the gateways would read the same as in
// the last one: the notes of an object, for example, are not for them.
func (s *Store) publishDifference(ctx context.Context, tx pgx.Tx, snapshot *config.Snapshot) error {
	same, err := isPublished(ctx, tx, *snapshot)
	if err != nil || same {
		return err
	}
	return s.publish(ctx, tx, snapshot)
}

// isPublished tells whether the last snapshot says the same, whatever its version. The
// order of the keys does not count: the database does not keep the one of a plugin.
func isPublished(ctx context.Context, tx pgx.Tx, snapshot config.Snapshot) (bool, error) {
	var last []byte
	err := tx.QueryRow(ctx, "SELECT version, body FROM snapshots ORDER BY version DESC LIMIT 1").Scan(&snapshot.Version, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	body, err := json.Marshal(snapshot)
	if err != nil {
		return false, err
	}
	var before, after any
	if err := errors.Join(json.Unmarshal(last, &before), json.Unmarshal(body, &after)); err != nil {
		return false, err
	}
	return reflect.DeepEqual(before, after), nil
}

// signAgain replaces the signature that a previous key made, so that this key can go. A
// snapshot that no key signed stays as it is: nobody accepts it.
func (s *Store) signAgain(ctx context.Context, latest Snapshot) error {
	if s.signer.Current(latest.Body, latest.Signature) || !s.signer.Verifying().Verify(latest.Body, latest.Signature) {
		return nil
	}
	_, err := s.pool.Exec(ctx, "UPDATE snapshots SET signature = $1 WHERE version = $2", s.signer.Sign(latest.Body), latest.Version)
	return err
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
