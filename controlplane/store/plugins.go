package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
)

// InstalledPlugin is a plugin that the gateways receive from the control plane.
type InstalledPlugin struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Repository  string    `json:"repository"`
	InstalledAt time.Time `json:"installed_at"`
}

// PluginPackage is the signed archive of a plugin for one platform.
type PluginPackage struct {
	Platform  string
	SHA256    string
	Signature []byte
	Content   []byte
}

// extendedCatalog is the catalog with the installed plugins that revision describes.
type extendedCatalog struct {
	revision string
	catalog  *config.Catalog
}

// Catalog returns the plugins of this control plane and the installed ones.
func (s *Store) Catalog(ctx context.Context) (*config.Catalog, error) {
	return s.readCatalog(ctx, s.pool)
}

// readCatalog reads the installed plugins again only when another instance, or this
// transaction, changed them. A date is in the revision, so that what a transaction leaves
// here when it fails is never taken for something else.
func (s *Store) readCatalog(ctx context.Context, q querier) (*config.Catalog, error) {
	var revision string
	err := q.QueryRow(ctx, `SELECT coalesce(string_agg(concat_ws(' ', name, version, installed_at), ',' ORDER BY name), '')
		FROM installed_plugins`).Scan(&revision)
	if err != nil {
		return nil, err
	}
	if known := s.extended.Load(); known != nil && known.revision == revision {
		return known.catalog, nil
	}
	rows, err := q.Query(ctx, "SELECT name, manifest, schema FROM installed_plugins")
	if err != nil {
		return nil, err
	}
	installed := map[string]config.PluginFiles{}
	var name string
	var files config.PluginFiles
	_, err = pgx.ForEachRow(rows, []any{&name, &files.Manifest, &files.Schema}, func() error {
		installed[name] = files
		files = config.PluginFiles{}
		return nil
	})
	if err != nil {
		return nil, err
	}
	catalog, err := s.bundled.With(installed)
	if err != nil {
		return nil, fmt.Errorf("reading the installed plugins: %w", err)
	}
	s.extended.Store(&extendedCatalog{revision: revision, catalog: catalog})
	return catalog, nil
}

// InstalledPlugins lists the installed plugins by name.
func (s *Store) InstalledPlugins(ctx context.Context) ([]InstalledPlugin, error) {
	return listInstalled(ctx, s.pool)
}

func listInstalled(ctx context.Context, q querier) ([]InstalledPlugin, error) {
	rows, err := q.Query(ctx, "SELECT name, version, repository, installed_at FROM installed_plugins ORDER BY name")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[InstalledPlugin])
}

// PluginPackage returns the archive of an installed plugin that has this hash.
func (s *Store) PluginPackage(ctx context.Context, plugin, sha256 string) (PluginPackage, error) {
	rows, err := s.pool.Query(ctx, `SELECT platform, sha256, signature, content FROM plugin_packages
		WHERE plugin = $1 AND sha256 = $2 LIMIT 1`, plugin, sha256)
	if err != nil {
		return PluginPackage{}, err
	}
	return one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[PluginPackage]))
}

// InstallPlugin adds a plugin, or replaces its version, and publishes it. It fails when
// the new version refuses a configuration that uses the plugin.
func (s *Store) InstallPlugin(ctx context.Context, wanted InstalledPlugin, files config.PluginFiles, packages []PluginPackage) (InstalledPlugin, error) {
	err := s.changePlugin(ctx, wanted.Name, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM installed_plugins WHERE name = $1", wanted.Name); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `INSERT INTO installed_plugins (name, version, repository, manifest, schema)
			VALUES ($1, $2, $3, $4, $5) RETURNING installed_at`,
			wanted.Name, wanted.Version, wanted.Repository, files.Manifest, files.Schema).Scan(&wanted.InstalledAt)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for _, p := range packages {
			batch.Queue("INSERT INTO plugin_packages (plugin, platform, sha256, signature, content) VALUES ($1, $2, $3, $4, $5)",
				wanted.Name, p.Platform, p.SHA256, p.Signature, p.Content)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
	return wanted, err
}

// UninstallPlugin removes a plugin. The one of the image with the same name, if any, takes
// its place. It fails while a configuration, or the list of a workspace, needs the plugin.
func (s *Store) UninstallPlugin(ctx context.Context, name string) error {
	return s.changePlugin(ctx, name, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM installed_plugins WHERE name = $1", name)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// changePlugin runs change alone, checks the configurations of the plugin again, then
// publishes the result.
func (s *Store) changePlugin(ctx context.Context, name string, change func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		previous, err := s.previousCatalog(ctx, tx)
		if err != nil {
			return err
		}
		before, err := describeInstalled(ctx, tx, name)
		if err != nil {
			return err
		}
		if err := change(tx); err != nil {
			return err
		}
		if err := s.renormalize(ctx, tx, name, previous, entities); err != nil {
			return err
		}
		if err := recordInstallation(ctx, tx, name, before); err != nil {
			return err
		}
		snapshot, err := s.compile(ctx, tx, entities)
		if err != nil {
			return err
		}
		return s.publish(ctx, tx, snapshot)
	})
}

// previousCatalog reads the catalog before a change. An update of Soaig may refuse an
// installed plugin, which the change can repair.
func (s *Store) previousCatalog(ctx context.Context, tx pgx.Tx) (*config.Catalog, error) {
	catalog, err := s.readCatalog(ctx, tx)
	var unusable *config.ValidationError
	if errors.As(err, &unusable) {
		return s.bundled, nil
	}
	return catalog, err
}

// renormalize checks what configures a plugin against its new schema. It fills in the
// defaults of the options that this version adds, and removes those of the options that
// only the previous one had.
func (s *Store) renormalize(ctx context.Context, tx pgx.Tx, name string, previous *config.Catalog, entities []config.Entity) error {
	catalog, err := s.readCatalog(ctx, tx)
	if err != nil {
		return err
	}
	problems, err := missingFromLists(ctx, tx, catalog, name)
	if err != nil {
		return err
	}
	for i, e := range entities {
		if e.Kind != config.KindPlugin || pluginOf(e) != name {
			continue
		}
		spec, err := catalog.Convert(previous, e.Spec)
		var invalid *config.ValidationError
		if errors.As(err, &invalid) {
			problems = append(problems, inWorkspace(e.Workspace, invalid.Problems)...)
			continue
		}
		if err != nil {
			return err
		}
		entities[i].Spec = spec
		if _, err := tx.Exec(ctx, "UPDATE entities SET spec = $2 WHERE id = $1", e.ID, spec); err != nil {
			return err
		}
	}
	if len(problems) > 0 {
		return &config.ValidationError{Problems: problems}
	}
	return nil
}

// missingFromLists finds the workspaces whose list names a plugin that no longer exists:
// they could not save this list again.
func missingFromLists(ctx context.Context, tx pgx.Tx, catalog *config.Catalog, name string) ([]config.Problem, error) {
	var unknown *config.ValidationError
	if !errors.As(catalog.ValidatePlugins([]string{name}), &unknown) {
		return nil, nil
	}
	workspaces, err := listWorkspaces(ctx, tx)
	if err != nil {
		return nil, err
	}
	var problems []config.Problem
	for _, w := range workspaces {
		if slices.Contains(w.Plugins, name) {
			problems = append(problems, config.Problem{Entity: w.Name, Path: "plugins", Message: unknown.Problems[0].Message})
		}
	}
	return problems, nil
}

func pluginOf(e config.Entity) string {
	var spec struct{ Plugin string }
	_ = json.Unmarshal(e.Spec, &spec) // Normalize has read it before
	return spec.Plugin
}

// inWorkspace tells where each problem is: the administrator who installs a plugin does
// not work in one workspace.
func inWorkspace(workspace string, problems []config.Problem) []config.Problem {
	for i := range problems {
		problems[i].Entity = workspace + "/" + problems[i].Entity
	}
	return problems
}

func describeInstalled(ctx context.Context, tx pgx.Tx, name string) (json.RawMessage, error) {
	installed, err := listInstalled(ctx, tx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(installed, func(p InstalledPlugin) bool { return p.Name == name })
	if i < 0 {
		return nil, nil
	}
	return json.Marshal(map[string]string{"version": installed[i].Version, "repository": installed[i].Repository})
}

func recordInstallation(ctx context.Context, tx pgx.Tx, name string, before json.RawMessage) error {
	after, err := describeInstalled(ctx, tx, name)
	if err != nil {
		return err
	}
	entry := AuditEntry{Action: config.ActionUpdate, Kind: kindInstalledPlugin, Name: name, Before: before, After: after}
	switch {
	case before == nil:
		entry.Action = config.ActionCreate
	case after == nil:
		entry.Action = config.ActionDelete
	}
	return record(ctx, tx, entry)
}

// listPackages returns what the gateways need to fetch the installed plugins.
func listPackages(ctx context.Context, tx pgx.Tx) (map[string]config.SnapshotPackage, error) {
	rows, err := tx.Query(ctx, `SELECT name, version, jsonb_object_agg(platform, sha256)
		FROM installed_plugins JOIN plugin_packages ON plugin = name GROUP BY name`)
	if err != nil {
		return nil, err
	}
	packages := map[string]config.SnapshotPackage{}
	var name string
	var found config.SnapshotPackage
	_, err = pgx.ForEachRow(rows, []any{&name, &found.Version, &found.SHA256}, func() error {
		packages[name] = found
		found = config.SnapshotPackage{}
		return nil
	})
	return packages, err
}
