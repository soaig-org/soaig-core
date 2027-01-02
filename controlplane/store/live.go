package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// watchDuration is how long the gateways go on once nobody reads.
	watchDuration = 10 * time.Second
	// maxWatches bounds the work of the gateways.
	maxWatches = 100
	// liveRetention leaves a reader the time to come back.
	liveRetention = 10 * time.Second
)

// Watch is what somebody wants to see of the requests, as they come.
type Watch struct {
	// ID depends on the other fields: the same filter is one watch for everybody.
	ID string `json:"id"`
	// Cluster is empty for every gateway.
	Cluster string `json:"cluster,omitempty"`
	// Workspaces is nil for all the requests, even those without route.
	Workspaces map[string]bool `json:"workspaces,omitzero"`
	Service    string          `json:"service,omitempty"`
	Route      string          `json:"route,omitempty"`
}

// LiveBatch holds the requests that a gateway captured in about a second.
type LiveBatch struct {
	ID      int64
	Gateway string
	Cluster string
	Content []byte
}

// KeepWatch starts a watch, or makes it last. It only writes when the end is near.
func (s *Store) KeepWatch(ctx context.Context, w Watch) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO watches (id, filter, expires_at) VALUES ($1, $2, now() + $3::interval)
		ON CONFLICT (id) DO UPDATE SET expires_at = excluded.expires_at WHERE watches.expires_at < now() + $3::interval / 2`,
		w.ID, w, watchDuration)
	return err
}

// Watches returns what people watch now.
func (s *Store) Watches(ctx context.Context) ([]Watch, error) {
	rows, err := s.pool.Query(ctx, "SELECT filter FROM watches WHERE expires_at > now() ORDER BY id LIMIT $1", maxWatches)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[Watch])
}

// AddLiveRequests gives what a gateway captured to those who watch.
func (s *Store) AddLiveRequests(ctx context.Context, b LiveBatch) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// One at a time: a reader that saw an identifier must have seen the smaller ones.
		if err := lock(ctx, tx, liveLock); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		batch.Queue("DELETE FROM live_requests WHERE received_at < now() - $1::interval", liveRetention)
		batch.Queue("INSERT INTO live_requests (gateway, cluster, content) VALUES ($1, $2, $3)", b.Gateway, b.Cluster, b.Content)
		return tx.SendBatch(ctx, batch).Close()
	})
}

// LiveRequests returns what came after a batch, in order.
func (s *Store) LiveRequests(ctx context.Context, after int64) ([]LiveBatch, error) {
	rows, err := s.pool.Query(ctx, "SELECT id, gateway, cluster, content FROM live_requests WHERE id > $1 ORDER BY id", after)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[LiveBatch])
}

// LastLiveRequests returns the identifier of the last batch, 0 when there is none.
func (s *Store) LastLiveRequests(ctx context.Context) (last int64, err error) {
	err = s.pool.QueryRow(ctx, "SELECT coalesce(max(id), 0) FROM live_requests").Scan(&last)
	return last, err
}

// ForgetLiveRequests removes what stays once nobody watches.
func (s *Store) ForgetLiveRequests(ctx context.Context) error {
	batch := &pgx.Batch{}
	batch.Queue("DELETE FROM watches WHERE expires_at < now()")
	batch.Queue("DELETE FROM live_requests WHERE received_at < now() - $1::interval", liveRetention)
	return s.pool.SendBatch(ctx, batch).Close()
}
