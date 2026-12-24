package store_test

import (
	"errors"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func pluginFiles(version, schema string) config.PluginFiles {
	return config.PluginFiles{
		Manifest: []byte("name: hello\nversion: " + version + "\nscopes: [global]\n"), Schema: []byte(schema),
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
