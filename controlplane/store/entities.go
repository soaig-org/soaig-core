package store

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

const entityColumns = "id::text, workspace, kind, name, spec, created_at, updated_at"

// List returns up to limit entities of a kind, by name, after the given name.
func (s *Store) List(ctx context.Context, workspace string, kind config.Kind, after string, limit int) ([]config.Entity, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+entityColumns+` FROM entities
		WHERE workspace = $1 AND kind = $2 AND name COLLATE "C" > $3 ORDER BY name COLLATE "C" LIMIT $4`,
		workspace, kind, after, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[config.Entity])
}

// Provided returns what the plugins of a workspace bring, see config.Catalog.Provided.
func (s *Store) Provided(ctx context.Context, workspace string) ([]config.Entity, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+entityColumns+" FROM entities WHERE workspace = $1 AND kind IN ($2, $3)",
		workspace, config.KindService, config.KindPlugin)
	if err != nil {
		return nil, err
	}
	entities, err := pgx.CollectRows(rows, pgx.RowToStructByPos[config.Entity])
	if err != nil {
		return nil, err
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	return catalog.Provided(entities), nil
}

// withProvided adds what the plugins bring: their routes follow the hosts of the
// workspace, as the others do.
func withProvided(catalog *config.Catalog, entities []config.Entity) []config.Entity {
	return slices.Concat(entities, catalog.Provided(entities))
}

// Get returns an entity by name or identifier.
func (s *Store) Get(ctx context.Context, workspace string, kind config.Kind, ref string) (config.Entity, error) {
	rows, err := s.pool.Query(ctx, "SELECT "+entityColumns+` FROM entities
		WHERE workspace = $1 AND kind = $2 AND (name = $3 OR id::text = $3) ORDER BY name = $3 DESC LIMIT 1`,
		workspace, kind, ref)
	if err != nil {
		return config.Entity{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[config.Entity]))
}

// Create adds an entity.
func (s *Store) Create(ctx context.Context, e config.Entity) (config.Entity, error) {
	return s.change(ctx, e, func(exists bool) (config.Action, error) {
		if exists {
			return "", ErrConflict
		}
		return config.ActionCreate, nil
	})
}

// Put creates or replaces an entity.
func (s *Store) Put(ctx context.Context, e config.Entity) (config.Entity, error) {
	return s.change(ctx, e, func(exists bool) (config.Action, error) {
		if exists {
			return config.ActionUpdate, nil
		}
		return config.ActionCreate, nil
	})
}

// Delete removes an entity. It fails while another entity refers to it.
func (s *Store) Delete(ctx context.Context, workspace string, kind config.Kind, name string) error {
	_, err := s.change(ctx, config.Entity{Workspace: workspace, Kind: kind, Name: name},
		func(exists bool) (config.Action, error) {
			if !exists {
				return "", ErrNotFound
			}
			return config.ActionDelete, nil
		})
	return err
}

// change writes one entity, after decide has chosen what to do.
func (s *Store) change(ctx context.Context, e config.Entity, decide func(exists bool) (config.Action, error)) (config.Entity, error) {
	changes, err := s.write(ctx, false, func(entities []config.Entity) ([]config.Change, error) {
		current := slices.IndexFunc(entities, func(candidate config.Entity) bool {
			return candidate.Workspace == e.Workspace && candidate.Kind == e.Kind && candidate.Name == e.Name
		})
		exists := current >= 0
		action, err := decide(exists)
		if err != nil {
			return nil, err
		}
		if exists {
			e.ID = entities[current].ID
		}
		return []config.Change{{Action: action, Kind: e.Kind, Name: e.Name, Entity: e}}, nil
	})
	if err != nil {
		return config.Entity{}, err
	}
	return changes[0].Entity, nil
}

// Apply brings a workspace to the declared state and returns what changed. With
// dryRun, everything is checked and nothing is written.
func (s *Store) Apply(ctx context.Context, d *config.Declaration, dryRun bool) ([]config.Change, error) {
	return s.write(ctx, dryRun, func(entities []config.Entity) ([]config.Change, error) {
		return d.Diff(entities), nil
	})
}
