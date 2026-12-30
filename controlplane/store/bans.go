package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const kindBan config.Kind = "ban"

// liftedRetention is how long a gateway may remember a ban: the longest one, then as
// long again, see max_duration in plugins/ban/schema.json.
const liftedRetention = 61 * 24 * time.Hour

// Bans returns the clients that each gateway refuses for a while.
func (s *Store) Bans(ctx context.Context) ([]Report, error) {
	return s.reports(ctx, "SELECT cluster, last_seen_at, report_period, status->'activity'->'bans' FROM data_planes WHERE status->'activity' ? 'bans' ORDER BY name")
}

// LiftedBans lists the addresses whose bans were lifted.
func (s *Store) LiftedBans(ctx context.Context) ([]config.SnapshotLiftedBan, error) {
	return listLiftedBans(ctx, s.pool)
}

func listLiftedBans(ctx context.Context, q querier) ([]config.SnapshotLiftedBan, error) {
	rows, err := q.Query(ctx, "SELECT workspace, address, floor(extract(epoch FROM lifted_at))::bigint FROM lifted_bans ORDER BY workspace, address")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[config.SnapshotLiftedBan])
}

// LiftBan ends the bans of an address in a workspace, on every gateway.
func (s *Store) LiftBan(ctx context.Context, workspace, address string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		if err := saveLiftedBan(ctx, tx, workspace, address); err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, entities)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, snapshot)
	})
	if sqlState(err) == foreignKeyViolation { // the workspace is gone
		return ErrNotFound
	}
	return err
}

func saveLiftedBan(ctx context.Context, tx pgx.Tx, workspace, address string) error {
	if _, err := tx.Exec(ctx, "DELETE FROM lifted_bans WHERE lifted_at < now() - $1::interval", liftedRetention); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO lifted_bans (workspace, address) VALUES ($1, $2)
		ON CONFLICT (workspace, address) DO UPDATE SET lifted_at = excluded.lifted_at`, workspace, address); err != nil {
		return err
	}
	return record(ctx, tx, AuditEntry{Action: config.ActionDelete, Workspace: &workspace, Kind: kindBan, Name: address})
}
