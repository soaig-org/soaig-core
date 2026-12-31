package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

var errDryRun = errors.New("dry run")

// ignoreDryRun hides the error that cancels the transaction of a dry run.
func ignoreDryRun(err error) error {
	if errors.Is(err, errDryRun) {
		return nil
	}
	return err
}

// write runs plan on the current entities, checks the result and commits it with
// its snapshot, if it is a new one for the gateways. Writes are serialized, so plan
// always sees the latest state.
func (s *Store) write(ctx context.Context, dryRun bool, plan func([]config.Entity) ([]config.Change, error)) ([]config.Change, error) {
	var changes []config.Change
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		if changes, err = plan(entities); err != nil {
			return err
		}
		if err := saveChanges(ctx, tx, changes); err != nil {
			return err
		}
		if err := recordChanges(ctx, tx, entities, changes); err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, config.ApplyChanges(entities, changes))
		if err != nil {
			return err
		}
		if dryRun {
			return errDryRun
		}
		return s.publishDifference(ctx, tx, snapshot)
	})
	return changes, ignoreDryRun(err)
}

// publishIfNeeded publishes the snapshot, unless nothing changed since the last
// one.
func (s *Store) publishIfNeeded(ctx context.Context, tx pgx.Tx, snapshot *config.Snapshot, changed bool) error {
	if !changed {
		if published, err := hasSnapshot(ctx, tx); err != nil || published {
			return err
		}
	}
	return s.publish(ctx, tx, snapshot)
}

// lockEntities returns every entity, once no other write is running.
func lockEntities(ctx context.Context, tx pgx.Tx) ([]config.Entity, error) {
	if err := lock(ctx, tx, writeLock); err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx, "SELECT "+entityColumns+" FROM entities")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[config.Entity])
}

// saveChanges writes the changes, and fills in what the database generates.
func saveChanges(ctx context.Context, tx pgx.Tx, changes []config.Change) error {
	for i := range changes {
		e := &changes[i].Entity
		var err error
		switch changes[i].Action {
		case config.ActionCreate:
			err = tx.QueryRow(ctx, `INSERT INTO entities (id, workspace, kind, name, spec)
				VALUES (gen_random_uuid(), $1, $2, $3, $4) RETURNING id::text, created_at, updated_at`,
				e.Workspace, e.Kind, e.Name, e.Spec).Scan(&e.ID, &e.CreatedAt, &e.UpdatedAt)
		case config.ActionUpdate:
			err = tx.QueryRow(ctx, "UPDATE entities SET spec = $2, updated_at = now() WHERE id = $1 RETURNING created_at, updated_at",
				e.ID, e.Spec).Scan(&e.CreatedAt, &e.UpdatedAt)
		case config.ActionDelete:
			_, err = tx.Exec(ctx, "DELETE FROM entities WHERE id = $1", e.ID)
		}
		if sqlState(err) == foreignKeyViolation { // the workspace is gone
			return ErrNotFound
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) compile(ctx context.Context, tx pgx.Tx, entities []config.Entity) (*config.Snapshot, error) {
	var version uint64
	if err := tx.QueryRow(ctx, "SELECT nextval('snapshot_version')").Scan(&version); err != nil {
		return nil, err
	}
	catalog, err := s.readCatalog(ctx, tx)
	if err != nil {
		return nil, err
	}
	snapshot, err := catalog.Compile(entities, version)
	if err != nil {
		return nil, err
	}
	decided, err := limitsOf(ctx, tx)
	if err != nil {
		return nil, err
	}
	if err := decided.hosts.Check(withProvided(catalog, entities)); err != nil {
		return nil, err
	}
	if err := decided.plugins.Check(entities); err != nil {
		return nil, err
	}
	if err := checkUploads(ctx, tx, entities); err != nil {
		return nil, err
	}
	decided.hosts.Complete(snapshot)
	snapshot.Require(decided.clients)
	if err := trustServers(ctx, tx, snapshot); err != nil {
		return nil, err
	}
	clusters, err := listClusters(ctx, tx)
	if err != nil {
		return nil, err
	}
	snapshot.Clusters = make(map[string]config.SnapshotCluster, len(clusters))
	for _, cluster := range clusters {
		snapshot.Clusters[cluster.Name] = cluster.SnapshotCluster
	}
	if snapshot.InstalledPlugins, err = listPackages(ctx, tx); err != nil {
		return nil, err
	}
	snapshot.KeepUsedUploads()
	snapshot.LiftedBans, err = listLiftedBans(ctx, tx)
	return snapshot, err
}

func checkUploads(ctx context.Context, tx pgx.Tx, entities []config.Entity) error {
	uploads, err := uploadLimitsOf(ctx, tx)
	if err != nil {
		return err
	}
	return uploads.Check(entities)
}
