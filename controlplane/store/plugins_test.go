package store_test

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func pluginFiles(version, schema string) config.PluginFiles {
	return config.PluginFiles{
		Manifest: []byte("name: hello\nversion: " + version + "\nscopes: [global]\n"), Schema: []byte(schema),
		Logo: []byte("<svg/>"),
	}
}

func install(t *testing.T, s *store.Store, version, schema string) error {
	t.Helper()
	_, err := s.InstallPlugin(t.Context(), store.InstalledPlugin{Name: "hello", Version: version, Repository: "https://example.com"},
		pluginFiles(version, schema), []store.PluginPackage{
			{Platform: "linux/amd64", SHA256: "a" + version, Signature: []byte("s"), Content: []byte("amd64")},
			{Platform: "linux/arm64", SHA256: "b" + version, Signature: []byte("s"), Content: []byte("arm64")},
		})
	return err
}

func TestInstalledPluginsArePublished(t *testing.T) {
	url := testdb.New(t)
	s, other := open(t, url), open(t, url)
	if err := install(t, s, "1.0.0", "{}"); err != nil {
		t.Fatal(err)
	}
	_, body := latest(t, s)
	if got := body.InstalledPlugins["hello"]; got.Version != "1.0.0" || got.SHA256["linux/arm64"] != "b1.0.0" {
		t.Errorf("got %+v", got)
	}
	found, err := s.PluginPackage(t.Context(), "hello", "b1.0.0")
	if err != nil || string(found.Content) != "arm64" {
		t.Errorf("got %+v, %v", found, err)
	}

	// Another instance knows the plugin at once.
	known, err := other.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(known.Plugins(), func(p config.PluginInfo) bool { return p.Name == "hello" }); known.Plugins()[i].Logo != "<svg/>" {
		t.Errorf("the logo is %q", known.Plugins()[i].Logo)
	}
	name, spec, err := known.Normalize(config.KindPlugin, []byte(`{"name":"greet","plugin":"hello"}`))
	if err != nil {
		t.Fatal(err)
	}
	binding := config.Entity{Workspace: "default", Kind: config.KindPlugin, Name: name, Spec: spec}

	if err := install(t, s, "2.0.0", "{}"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PluginPackage(t.Context(), "hello", "b1.0.0"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("the previous version is still there: %v", err)
	}
	if err := s.UninstallPlugin(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	// Validated before the plugin left, written after.
	var invalid *config.ValidationError
	if _, err := other.Create(t.Context(), binding); !errors.As(err, &invalid) {
		t.Errorf("a plugin that is not installed is published: %v", err)
	}
}

func TestFailedInstallationLeavesNothing(t *testing.T) {
	s := open(t, testdb.New(t))
	if err := install(t, s, "1.0.0", "{}"); err != nil {
		t.Fatal(err)
	}
	before, _ := latest(t, s)
	var invalid *config.ValidationError
	if err := install(t, s, "2.0.0", "["); !errors.As(err, &invalid) {
		t.Errorf("a broken schema gives %v", err)
	}
	c, err := s.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range c.Plugins() {
		if p.Name == "hello" && p.Version != "1.0.0" {
			t.Errorf("the version %s stays", p.Version)
		}
	}
	if after, _ := latest(t, s); after.Version != before.Version {
		t.Error("a snapshot was published")
	}
}

const (
	oldOptions = `{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string","default":"hi"}}}`
	newOptions = `{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string","default":"hi"},
		"shiny":{"type":"object","additionalProperties":false,"default":{},"properties":{"level":{"type":"integer","default":3}}}}}`
)

func greet(t *testing.T, s *store.Store, options string) {
	t.Helper()
	known, err := s.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	name, spec, err := known.Normalize(config.KindPlugin, []byte(`{"name":"greet","plugin":"hello","config":`+options+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Put(t.Context(), config.Entity{Workspace: "default", Kind: config.KindPlugin, Name: name, Spec: spec}); err != nil {
		t.Fatal(err)
	}
}

func greeting(t *testing.T, s *store.Store) string {
	t.Helper()
	e, err := s.Get(t.Context(), "default", config.KindPlugin, "greet")
	if err != nil {
		t.Fatal(err)
	}
	var spec struct{ Config json.RawMessage }
	if err := json.Unmarshal(e.Spec, &spec); err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(spec.Config), " ", "")
}

func TestBackToAnOlderVersion(t *testing.T) {
	s := open(t, testdb.New(t))
	if err := install(t, s, "1.0.0", oldOptions); err != nil {
		t.Fatal(err)
	}
	greet(t, s, `{}`)
	for range 2 { // the second time fills in the defaults of the new object
		if err := install(t, s, "2.0.0", newOptions); err != nil {
			t.Fatal(err)
		}
	}
	if got := greeting(t, s); got != `{"text":"hi","shiny":{"level":3}}` && got != `{"shiny":{"level":3},"text":"hi"}` {
		t.Errorf("got %s", got)
	}
	if err := install(t, s, "1.0.0", oldOptions); err != nil {
		t.Fatal(err)
	}
	if got := greeting(t, s); got != `{"text":"hi"}` {
		t.Errorf("got %s", got)
	}

	// An option that someone chose is never lost.
	if err := install(t, s, "2.0.0", newOptions); err != nil {
		t.Fatal(err)
	}
	greet(t, s, `{"shiny":{"level":4}}`)
	var invalid *config.ValidationError
	if err := install(t, s, "1.0.0", oldOptions); !errors.As(err, &invalid) {
		t.Errorf("got %v", err)
	}
}

func TestPluginInTheListOfAWorkspace(t *testing.T) {
	s := open(t, testdb.New(t))
	if err := install(t, s, "1.0.0", "{}"); err != nil {
		t.Fatal(err)
	}
	listed := func(plugins ...string) {
		t.Helper()
		if _, err := s.UpdateWorkspace(t.Context(), "default", func(l *store.Settings) { l.Plugins = plugins }); err != nil {
			t.Fatal(err)
		}
	}
	listed("hello")
	var invalid *config.ValidationError
	if err := s.UninstallPlugin(t.Context(), "hello"); !errors.As(err, &invalid) {
		t.Fatalf("got %v", err)
	}
	if got := invalid.Problems[0]; got.Entity != "default" || got.Path != "plugins" {
		t.Errorf("got %+v", got)
	}
	listed()
	if err := s.UninstallPlugin(t.Context(), "hello"); err != nil {
		t.Error(err)
	}
}

func TestUnusablePluginCanBeUninstalled(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	if err := install(t, s, "1.0.0", "{}"); err != nil {
		t.Fatal(err)
	}
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(t.Context()) }()
	if _, err := db.Exec(t.Context(), "UPDATE installed_plugins SET schema = '3', installed_at = now()"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Catalog(t.Context()); err == nil {
		t.Error("the plugin is still usable")
	}
	if err := s.UninstallPlugin(t.Context(), "hello"); err != nil {
		t.Error(err)
	}
}

func upload(version, content string, workspaces ...string) store.Upload {
	return store.Upload{
		Name: "hello", Version: version, Files: pluginFiles(version, "{}"), Workspaces: workspaces,
		Package: store.PluginPackage{Platform: "any", SHA256: content, Signature: []byte{}, Content: []byte(content)},
	}
}

func TestUploadedPlugin(t *testing.T) {
	s := open(t, testdb.New(t))
	ctx := store.WithAuthor(t.Context(), "ada")
	for _, name := range []string{"shop", "lab"} {
		if _, err := s.CreateWorkspace(ctx, name, store.Settings{}); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := s.UploadPlugin(ctx, upload("1.0.0", "first", "default", "lab"))
	if err != nil || *saved.UploadedBy != "ada" || len(saved.Workspaces) != 2 {
		t.Fatalf("got %+v, %v", saved, err)
	}
	greet(t, s, `{}`)
	_, body := latest(t, s)
	if len(body.InstalledPlugins) != 1 || body.InstalledPlugins["hello"].Uploaded != "first" || body.InstalledPlugins["hello"].SHA256 != nil {
		t.Errorf("got %+v", body.InstalledPlugins)
	}

	// Another file, the same version: the workspaces stay.
	again := upload("1.0.0", "second")
	again.KeepWorkspaces = true
	if saved, err = s.UploadPlugin(ctx, again); err != nil || len(saved.Workspaces) != 2 {
		t.Fatalf("got %+v, %v", saved, err)
	}
	if _, body = latest(t, s); body.InstalledPlugins["hello"].Uploaded != "second" {
		t.Errorf("got %+v", body.InstalledPlugins)
	}
	dry := upload("2.0.0", "third", "default")
	dry.DryRun = true
	if saved, err = s.UploadPlugin(ctx, dry); err != nil || saved.Version != "2.0.0" {
		t.Errorf("got %+v, %v", saved, err)
	}
	if installed, err := s.InstalledPlugins(ctx); err != nil || installed[0].Version != "1.0.0" {
		t.Errorf("a dry run changed the plugin: %+v, %v", installed, err)
	}

	// The workspace "default" uses it, and "shop" may not.
	_, err = s.ShareUploadedPlugin(ctx, "hello", []string{"shop"})
	refused(t, err, `the workspace "default" may not use the plugin hello`)
	_, err = s.ShareUploadedPlugin(ctx, "hello", []string{"none"})
	refused(t, err, `unknown workspace "none"`)
	_, err = s.UploadPlugin(ctx, upload("1.0.0", "x", "none"))
	refused(t, err, `unknown workspace "none"`)

	// A new workspace with the name of a deleted one gets nothing.
	if err := s.DeleteWorkspace(ctx, "lab"); err != nil {
		t.Fatal(err)
	}
	if installed, err := s.InstalledPlugins(ctx); err != nil || len(installed[0].Workspaces) != 1 {
		t.Errorf("got %+v, %v", installed, err)
	}
	if saved, err = s.ShareUploadedPlugin(ctx, "hello", nil); err != nil || saved.Workspaces != nil {
		t.Errorf("got %+v, %v", saved, err)
	}
}

func TestUploadedPluginNeedsItsOwnName(t *testing.T) {
	s := open(t, testdb.New(t))
	official := upload("1.0.0", "x")
	official.Name, official.Files.Manifest = "mock", []byte("name: mock\nversion: 1.0.0\nscopes: [global]\n")
	if _, err := s.UploadPlugin(t.Context(), official); !errors.Is(err, store.ErrConflict) {
		t.Errorf("the name of an official plugin gives %v", err)
	}
	if err := install(t, s, "1.0.0", "{}"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UploadPlugin(t.Context(), upload("1.0.0", "x")); !errors.Is(err, store.ErrConflict) {
		t.Errorf("the name of an installed plugin gives %v", err)
	}
	if _, err := s.ShareUploadedPlugin(t.Context(), "hello", nil); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("a plugin of the marketplace is shared: %v", err)
	}
	if err := s.UninstallPlugin(t.Context(), "hello"); err != nil {
		t.Fatal(err)
	}
	nobody := upload("1.0.0", "x")
	nobody.KeepWorkspaces = true
	if saved, err := s.UploadPlugin(t.Context(), nobody); err != nil || saved.Workspaces == nil || len(saved.Workspaces) != 0 {
		t.Errorf("a new plugin is for %v, %v", saved.Workspaces, err)
	}
}
