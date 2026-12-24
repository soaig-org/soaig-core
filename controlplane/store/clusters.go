package store

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const kindCluster config.Kind = "cluster"

// Cluster is a group of gateways, and the workspaces that they serve.
type Cluster struct {
	Name string `json:"name"`
	config.SnapshotCluster
	// DataPlanes is how many gateways are known: see ForgetEphemeral.
	DataPlanes int       `json:"data_planes"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const selectClusters = `SELECT name,
	ARRAY(SELECT workspace FROM cluster_workspaces WHERE cluster = clusters.name ORDER BY workspace),
	service_accounts,
	(SELECT count(*) FROM data_planes WHERE cluster = clusters.name),
	created_at, updated_at FROM clusters`

func scanCluster(row pgx.CollectableRow) (Cluster, error) {
	var c Cluster
	err := row.Scan(&c.Name, &c.Workspaces, &c.ServiceAccounts, &c.DataPlanes, &c.CreatedAt, &c.UpdatedAt)
	return c, err
}

// querier is a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listClusters(ctx context.Context, q querier) ([]Cluster, error) {
	rows, err := q.Query(ctx, selectClusters+" ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanCluster)
}

func getCluster(ctx context.Context, q querier, name string) (Cluster, error) {
	rows, err := q.Query(ctx, selectClusters+" WHERE name = $1", name)
	if err != nil {
		return Cluster{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, scanCluster))
}

// Clusters lists the clusters by name.
func (s *Store) Clusters(ctx context.Context) ([]Cluster, error) { return listClusters(ctx, s.pool) }

// Cluster returns one cluster.
func (s *Store) Cluster(ctx context.Context, name string) (Cluster, error) {
	return getCluster(ctx, s.pool, name)
}

// RegisterCluster adds a cluster that presents itself. It has no workspace until
// an administrator gives it one.
func (s *Store) RegisterCluster(ctx context.Context, name string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		added, err := tx.Exec(ctx, "INSERT INTO clusters (name) VALUES ($1) ON CONFLICT DO NOTHING", name)
		if err != nil || added.RowsAffected() == 0 {
			return err
		}
		return record(ctx, tx, AuditEntry{Action: config.ActionCreate, Kind: kindCluster, Name: name})
	})
}

// PutCluster creates or replaces a cluster, and publishes what it may receive.
func (s *Store) PutCluster(ctx context.Context, name string, document config.SnapshotCluster) (Cluster, error) {
	var saved Cluster
	err := s.changeClusters(ctx, func(tx pgx.Tx, clusters []Cluster) error {
		if err := checkAccounts(name, document.ServiceAccounts, clusters); err != nil {
			return err
		}
		entry := AuditEntry{Action: config.ActionCreate, Kind: kindCluster, Name: name}
		if i := slices.IndexFunc(clusters, func(c Cluster) bool { return c.Name == name }); i >= 0 {
			entry.Action, entry.Before = config.ActionUpdate, describeCluster(clusters[i])
		}
		if err := saveCluster(ctx, tx, name, document); err != nil {
			return err
		}
		var err error
		if saved, err = getCluster(ctx, tx, name); err != nil {
			return err
		}
		entry.After = describeCluster(saved)
		return record(ctx, tx, entry)
	})
	if sqlState(err) == foreignKeyViolation { // a workspace is gone
		return Cluster{}, ErrNotFound
	}
	return saved, err
}

// ephemeralSilence is how long an ephemeral gateway says nothing before it no longer
// keeps its cluster from being deleted.
const ephemeralSilence = time.Hour

// DeleteCluster removes a cluster that has no gateway any more. The last ephemeral ones
// stay known for a day after they stopped: see ForgetEphemeral.
func (s *Store) DeleteCluster(ctx context.Context, name string) error {
	return s.changeClusters(ctx, func(tx pgx.Tx, clusters []Cluster) error {
		i := slices.IndexFunc(clusters, func(c Cluster) bool { return c.Name == name })
		if i < 0 {
			return ErrNotFound
		}
		forgotten, err := tx.Exec(ctx, "DELETE FROM data_planes WHERE cluster = $1 AND ephemeral AND last_seen_at < now() - $2::interval", name, ephemeralSilence)
		if err != nil {
			return err
		}
		if int(forgotten.RowsAffected()) < clusters[i].DataPlanes {
			return ErrInUse
		}
		if _, err := tx.Exec(ctx, "DELETE FROM clusters WHERE name = $1", name); err != nil {
			return err
		}
		return record(ctx, tx, AuditEntry{
			Action: config.ActionDelete, Kind: kindCluster, Name: name, Before: describeCluster(clusters[i]),
		})
	})
}

// changeClusters runs change alone, then publishes a new version: a cluster must
// receive its workspaces, and lose the others, at once.
func (s *Store) changeClusters(ctx context.Context, change func(pgx.Tx, []Cluster) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		clusters, err := listClusters(ctx, tx)
		if err != nil {
			return err
		}
		if err := change(tx, clusters); err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, entities)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, snapshot)
	})
}

func saveCluster(ctx context.Context, tx pgx.Tx, name string, document config.SnapshotCluster) error {
	batch := &pgx.Batch{}
	batch.Queue(`INSERT INTO clusters (name, service_accounts) VALUES ($1, COALESCE($2::text[], '{}'))
		ON CONFLICT (name) DO UPDATE SET service_accounts = excluded.service_accounts, updated_at = now()`,
		name, document.ServiceAccounts)
	batch.Queue("DELETE FROM cluster_workspaces WHERE cluster = $1", name)
	batch.Queue("INSERT INTO cluster_workspaces (cluster, workspace) SELECT DISTINCT $1, unnest($2::text[])", name, document.Workspaces)
	return tx.SendBatch(ctx, batch).Close()
}

// checkAccounts refuses an account that already designates another cluster.
func checkAccounts(name string, accounts []string, clusters []Cluster) error {
	for _, other := range clusters {
		for i, account := range accounts {
			if other.Name != name && slices.Contains(other.ServiceAccounts, account) {
				return &config.ValidationError{Problems: []config.Problem{{
					Path: fmt.Sprintf("service_accounts.%d", i), Message: fmt.Sprintf("belongs to the cluster %q", other.Name),
				}}}
			}
		}
	}
	return nil
}

func describeCluster(c Cluster) json.RawMessage {
	document, _ := json.Marshal(c.SnapshotCluster) // strings only
	return document
}
