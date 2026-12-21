package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// DataPlane is the last known state of a gateway.
type DataPlane struct {
	Name            string          `json:"name"`
	AgentVersion    string          `json:"agent_version"`
	SnapshotVersion uint64          `json:"snapshot_version"`
	LastError       string          `json:"last_error,omitempty"`
	Status          json.RawMessage `json:"status"`
	FirstSeenAt     time.Time       `json:"first_seen_at"`
	LastSeenAt      time.Time       `json:"last_seen_at"`
}

// SaveDataPlane records a report of a gateway.
func (s *Store) SaveDataPlane(ctx context.Context, d DataPlane) error {
	if len(d.Status) == 0 {
		d.Status = json.RawMessage("{}")
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO data_planes (name, agent_version, snapshot_version, last_error, status)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (name) DO UPDATE SET agent_version = excluded.agent_version,
			snapshot_version = excluded.snapshot_version, last_error = excluded.last_error,
			status = excluded.status, last_seen_at = now()`,
		d.Name, d.AgentVersion, d.SnapshotVersion, d.LastError, d.Status)
	return err
}

// DataPlanes lists the gateways that ever reported.
func (s *Store) DataPlanes(ctx context.Context) ([]DataPlane, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, agent_version, snapshot_version, last_error, status, first_seen_at, last_seen_at
		FROM data_planes ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DataPlane])
}
