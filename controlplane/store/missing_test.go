package store_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func installNamed(t *testing.T, s *store.Store, name string) error {
	t.Helper()
	files := config.PluginFiles{Manifest: []byte("name: " + name + "\nversion: 1.0.0\nscopes: [global]\n"), Schema: []byte("{}")}
	_, err := s.InstallPlugin(t.Context(), store.InstalledPlugin{Name: name, Version: "1.0.0"}, files,
		[]store.PluginPackage{{Platform: "any", SHA256: name, Signature: []byte("s"), Content: []byte(name)}})
	return err
}

// takeAway removes plugins without the control plane, as an update of Soaig does with the
// ones that leave the image.
func takeAway(t *testing.T, url string, names ...string) {
	t.Helper()
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(t.Context()) }()
	if _, err := db.Exec(t.Context(), "DELETE FROM installed_plugins WHERE name = ANY($1)", names); err != nil {
		t.Fatal(err)
	}
}

func TestMissingPluginsAreInstalledOneAfterTheOther(t *testing.T) {
	url := testdb.New(t)
	s := open(t, url)
	for _, name := range []string{"one", "two", "unused"} {
		if err := installNamed(t, s, name); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"one", "two"} {
		spec := []byte(`{"name":"` + name + `","plugin":"` + name + `","config":{}}`)
		if _, err := s.Put(t.Context(), config.Entity{Workspace: "default", Kind: config.KindPlugin, Name: name, Spec: spec}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := latest(t, s)
	takeAway(t, url, "one", "two")
	wantMissing := func(want ...string) {
		t.Helper()
		if got, err := s.MissingPlugins(t.Context()); err != nil || !slices.Equal(got["default"], want) {
			t.Errorf("got %v, %v instead of %v", got, err, want)
		}
	}
	wantPublished := func(want bool) {
		t.Helper()
		if after, _ := latest(t, s); (after.Version != before.Version) != want {
			t.Errorf("published: %v, want %v", !want, want)
		}
	}

	wantMissing("one", "two")
	if err := s.UninstallPlugin(t.Context(), "unused"); err != nil {
		t.Error(err)
	}
	if err := installNamed(t, s, "one"); err != nil {
		t.Fatal(err)
	}
	wantMissing("two")
	wantPublished(false)

	var invalid *config.ValidationError
	if err := s.UninstallPlugin(t.Context(), "one"); !errors.As(err, &invalid) {
		t.Errorf("a plugin in use is removed: %v", err)
	}
	if err := installNamed(t, s, "two"); err != nil {
		t.Fatal(err)
	}
	wantMissing()
	wantPublished(true)
}
