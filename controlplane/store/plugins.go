package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/jq"
	"github.com/soaig-org/soaig-core/internal/marketplace"
)

// InstalledPlugin is a plugin that the gateways receive from the control plane.
type InstalledPlugin struct {
	Name        string    `json:"name"`
	Version     string    `json:"version"`
	Repository  string    `json:"repository"`
	InstalledAt time.Time `json:"installed_at"`
	// UploadedBy is who sent the plugin as a file, which nobody signed. Nil for one of a
	// marketplace.
	UploadedBy *string `json:"uploaded_by"`
	// Workspaces are the only ones that may use an uploaded plugin. Nil when all may.
	Workspaces []string `json:"workspaces"`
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
	rows, err := q.Query(ctx, "SELECT name, manifest, schema, logo FROM installed_plugins")
	if err != nil {
		return nil, err
	}
	installed := map[string]config.PluginFiles{}
	var name string
	var files config.PluginFiles
	_, err = pgx.ForEachRow(rows, []any{&name, &files.Manifest, &files.Schema, &files.Logo}, func() error {
		installed[name] = files
		files = config.PluginFiles{}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.addFilters(ctx, q, installed); err != nil {
		return nil, err
	}
	catalog, err := s.bundled.With(installed)
	if err != nil {
		return nil, fmt.Errorf("reading the installed plugins: %w", err)
	}
	s.extended.Store(&extendedCatalog{revision: revision, catalog: catalog})
	return catalog, nil
}

// TrustPublishers gives the keys of the marketplaces. The control plane checks the filters
// of an installed plugin with the program that its package brings: it only runs one that
// they signed.
func (s *Store) TrustPublishers(keys marketplace.Keys) { s.publishers = keys }

// addFilters gives their program to the plugins that have filters to check.
func (s *Store) addFilters(ctx context.Context, q querier, installed map[string]config.PluginFiles) error {
	for name, files := range installed {
		if !bytes.Contains(files.Schema, []byte(`"jq"`)) {
			continue
		}
		release := marketplace.Release{Name: name}
		var content []byte
		err := q.QueryRow(ctx, `SELECT version, platform, sha256, signature, content
			FROM installed_plugins JOIN plugin_packages ON plugin = name
			WHERE name = $1 AND platform = $2 AND uploaded_by IS NULL`, name, "linux/"+runtime.GOARCH).
			Scan(&release.Version, &release.Package.Platform, &release.Package.SHA256, &release.Package.Signature, &content)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		// Without a signature that is valid, it is as if there were no program. The gateways
		// refuse this package too, and say why.
		files.Filters, _ = release.File(content, s.publishers, jq.File)
		installed[name] = files
	}
	return nil
}

// InstalledPlugins lists the installed plugins by name.
func (s *Store) InstalledPlugins(ctx context.Context) ([]InstalledPlugin, error) {
	return listInstalled(ctx, s.pool)
}

func listInstalled(ctx context.Context, q querier) ([]InstalledPlugin, error) {
	rows, err := q.Query(ctx, "SELECT name, version, repository, installed_at, uploaded_by, workspaces FROM installed_plugins ORDER BY name")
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
	err := s.changePlugin(ctx, wanted.Name, false, func(tx pgx.Tx) error {
		return replacePlugin(ctx, tx, &wanted, files, packages)
	})
	return wanted, err
}

// Upload is a plugin that an administrator sends as a file.
type Upload struct {
	Name, Version string
	Files         config.PluginFiles
	Package       PluginPackage
	// Workspaces may use it, nil for all of them. KeepWorkspaces leaves them as they are:
	// a new plugin then has none.
	Workspaces     []string
	KeepWorkspaces bool
	// DryRun checks everything and changes nothing.
	DryRun bool
}

// UploadPlugin adds a plugin that nobody signed, or replaces the one that was uploaded
// before. ErrConflict means that its name is the one of another plugin.
func (s *Store) UploadPlugin(ctx context.Context, upload Upload) (InstalledPlugin, error) {
	author := authorOf(ctx)
	wanted := InstalledPlugin{Name: upload.Name, Version: upload.Version, UploadedBy: &author, Workspaces: upload.Workspaces}
	err := s.changePlugin(ctx, upload.Name, upload.DryRun, func(tx pgx.Tx) error {
		installed, err := listInstalled(ctx, tx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(installed, func(p InstalledPlugin) bool { return p.Name == upload.Name })
		if isOfficial := s.bundled.ValidatePlugins([]string{upload.Name}) == nil; isOfficial || i >= 0 && installed[i].UploadedBy == nil {
			return ErrConflict
		}
		if upload.KeepWorkspaces {
			wanted.Workspaces = []string{}
			if i >= 0 {
				wanted.Workspaces = installed[i].Workspaces
			}
		}
		if err := requireWorkspaces(ctx, tx, wanted.Workspaces); err != nil {
			return err
		}
		return replacePlugin(ctx, tx, &wanted, upload.Files, []PluginPackage{upload.Package})
	})
	return wanted, err
}

// ShareUploadedPlugin changes the workspaces that may use an uploaded plugin, nil for all
// of them. It fails when one that leaves the list still uses it.
func (s *Store) ShareUploadedPlugin(ctx context.Context, name string, workspaces []string) (InstalledPlugin, error) {
	var saved InstalledPlugin
	err := s.changePlugin(ctx, name, false, func(tx pgx.Tx) error {
		if err := requireWorkspaces(ctx, tx, workspaces); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE installed_plugins SET workspaces = $2 WHERE name = $1 AND uploaded_by IS NOT NULL
			RETURNING name, version, repository, installed_at, uploaded_by, workspaces`, name, workspaces)
		if err != nil {
			return err
		}
		saved, err = one(pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[InstalledPlugin]))
		return err
	})
	return saved, err
}

// requireWorkspaces refuses the names of workspaces that do not exist.
func requireWorkspaces(ctx context.Context, tx pgx.Tx, names []string) error {
	existing, err := listWorkspaces(ctx, tx)
	if err != nil {
		return err
	}
	var problems []config.Problem
	for i, name := range names {
		if !slices.ContainsFunc(existing, func(w Workspace) bool { return w.Name == name }) {
			problems = append(problems, config.Problem{Path: fmt.Sprintf("workspaces.%d", i), Message: fmt.Sprintf("unknown workspace %q", name)})
		}
	}
	if len(problems) > 0 {
		return &config.ValidationError{Problems: problems}
	}
	return nil
}

// replacePlugin writes a version of a plugin in the place of the previous one, if any.
func replacePlugin(ctx context.Context, tx pgx.Tx, wanted *InstalledPlugin, files config.PluginFiles, packages []PluginPackage) error {
	if _, err := tx.Exec(ctx, "DELETE FROM installed_plugins WHERE name = $1", wanted.Name); err != nil {
		return err
	}
	err := tx.QueryRow(ctx, `INSERT INTO installed_plugins (name, version, repository, manifest, schema, logo, uploaded_by, workspaces)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING installed_at`,
		wanted.Name, wanted.Version, wanted.Repository, files.Manifest, files.Schema, files.Logo, wanted.UploadedBy, wanted.Workspaces).
		Scan(&wanted.InstalledAt)
	if err != nil {
		return err
	}
	batch := &pgx.Batch{}
	for _, p := range packages {
		batch.Queue("INSERT INTO plugin_packages (plugin, platform, sha256, signature, content) VALUES ($1, $2, $3, $4, $5)",
			wanted.Name, p.Platform, p.SHA256, p.Signature, p.Content)
	}
	return tx.SendBatch(ctx, batch).Close()
}

// uploadLimitsOf returns the workspaces that may use each uploaded plugin.
func uploadLimitsOf(ctx context.Context, tx pgx.Tx) (config.UploadLimits, error) {
	installed, err := listInstalled(ctx, tx)
	limits := config.UploadLimits{}
	for _, p := range installed {
		limits[p.Name] = p.Workspaces
	}
	return limits, err
}

// UninstallPlugin removes a plugin. The one of the image with the same name, if any, takes
// its place. It fails while a configuration, or the list of a workspace, needs the plugin.
func (s *Store) UninstallPlugin(ctx context.Context, name string) error {
	return s.changePlugin(ctx, name, false, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "DELETE FROM installed_plugins WHERE name = $1", name)
		if err == nil && tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return err
	})
}

// changePlugin runs change alone, checks the configurations of the plugin again, then
// publishes the result. A dry run leaves nothing.
//
// After an update of Soaig, several plugins that left the image may be missing. They are
// installed one after the other: until the last one, nothing is published, and the
// gateways keep the configuration that they have.
func (s *Store) changePlugin(ctx context.Context, name string, dryRun bool, change func(pgx.Tx) error) error {
	return ignoreDryRun(pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		entities, err := lockEntities(ctx, tx)
		if err != nil {
			return err
		}
		previous, err := s.previousCatalog(ctx, tx)
		if err != nil {
			return err
		}
		if err := recordInstallation(ctx, tx, name, change); err != nil {
			return err
		}
		if err := s.renormalize(ctx, tx, name, previous, entities); err != nil {
			return err
		}
		waits, err := s.waitsForOthers(ctx, tx, name, previous, entities)
		if err != nil {
			return err
		}
		if !waits {
			err = s.compileAndPublish(ctx, tx, entities)
		}
		if err == nil && dryRun {
			return errDryRun
		}
		return err
	}))
}

func (s *Store) compileAndPublish(ctx context.Context, tx pgx.Tx, entities []config.Entity) error {
	snapshot, err := s.compile(ctx, tx, entities)
	if err != nil {
		return err
	}
	return s.publish(ctx, tx, snapshot)
}

// waitsForOthers tells whether the configuration needs other plugins that were already
// missing. A change that takes away a plugin in use is not one of these cases.
func (s *Store) waitsForOthers(ctx context.Context, tx pgx.Tx, name string, previous *config.Catalog, entities []config.Entity) (bool, error) {
	catalog, err := s.readCatalog(ctx, tx)
	if err != nil {
		return false, err
	}
	missing := missingPlugins(catalog, entities)
	before := missingPlugins(previous, entities)
	for _, needed := range missing {
		if !slices.Contains(before, needed) {
			return false, nil
		}
	}
	return len(missing) > 0 && !slices.Contains(missing, name), nil
}

// missingPlugins returns the names that the entities use and that the catalog does not have.
func missingPlugins(catalog *config.Catalog, entities []config.Entity) []string {
	var missing []string
	for _, e := range entities {
		if e.Kind != config.KindPlugin {
			continue
		}
		if name := pluginOf(e); !slices.Contains(missing, name) && catalog.ValidatePlugins([]string{name}) != nil {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	return missing
}

// MissingPlugins returns, by workspace, the plugins that its configuration uses and that
// neither the image nor the control plane has: an update of Soaig may take some away.
func (s *Store) MissingPlugins(ctx context.Context) (map[string][]string, error) {
	missing := map[string][]string{}
	return missing, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		catalog, err := s.previousCatalog(ctx, tx)
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+entityColumns+" FROM entities WHERE kind = $1", config.KindPlugin)
		if err != nil {
			return err
		}
		bindings, err := pgx.CollectRows(rows, pgx.RowToStructByPos[config.Entity])
		byWorkspace := map[string][]config.Entity{}
		for _, e := range bindings {
			byWorkspace[e.Workspace] = append(byWorkspace[e.Workspace], e)
		}
		for workspace, entities := range byWorkspace {
			if names := missingPlugins(catalog, entities); names != nil {
				missing[workspace] = names
			}
		}
		return err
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
	found := installed[i]
	if found.UploadedBy == nil {
		return json.Marshal(map[string]string{"version": found.Version, "repository": found.Repository})
	}
	var sum string
	if err := tx.QueryRow(ctx, "SELECT sha256 FROM plugin_packages WHERE plugin = $1", name).Scan(&sum); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"version": found.Version, "uploaded": sum, "workspaces": found.Workspaces})
}

func recordInstallation(ctx context.Context, tx pgx.Tx, name string, change func(pgx.Tx) error) error {
	before, err := describeInstalled(ctx, tx, name)
	if err != nil {
		return err
	}
	if err := change(tx); err != nil {
		return err
	}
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
	rows, err := tx.Query(ctx, `SELECT name, version, uploaded_by IS NOT NULL, jsonb_object_agg(platform, sha256)
		FROM installed_plugins JOIN plugin_packages ON plugin = name GROUP BY name`)
	if err != nil {
		return nil, err
	}
	packages := map[string]config.SnapshotPackage{}
	var name string
	var uploaded bool
	var found config.SnapshotPackage
	_, err = pgx.ForEachRow(rows, []any{&name, &found.Version, &uploaded, &found.SHA256}, func() error {
		if uploaded {
			found = config.SnapshotPackage{Version: found.Version, Uploaded: found.SHA256[marketplace.AnyPlatform]}
		}
		packages[name] = found
		found = config.SnapshotPackage{}
		return nil
	})
	return packages, err
}
