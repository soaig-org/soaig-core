package store_test

import (
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/jq"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

// The control plane runs the program of a package, but only when a marketplace signed it:
// whoever writes in the database cannot run code of their own.
func TestFiltersOfAPackage(t *testing.T) {
	s := open(t, testdb.New(t))
	public, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	s.TrustPublishers(marketplace.Keys{public})
	t.Setenv("PATH", "")
	if _, err := s.Catalog(t.Context()); err != nil {
		t.Fatal(err)
	}

	manifest := []byte("name: shapes\nversion: 1.0.0\nscopes: [global]\nsoaig: \">=0.5.0\"\n")
	schema := []byte(`{"properties":{"shape":{"format":"jq"}}}`)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string][]byte{
		"plugin.yaml": manifest, "schema.json": schema, "handler.lua": []byte("return {}"), jq.File: []byte("not a program"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	content, err := marketplace.Pack(dir, "shapes")
	if err != nil {
		t.Fatal(err)
	}
	release := marketplace.Release{Name: "shapes", Version: "1.0.0", Package: marketplace.Package{Platform: "linux/" + runtime.GOARCH}}
	release.Sign(content, key)

	// tried is the error of the program, which cannot start, or jq.ErrMissing without one.
	tried := func(signature []byte, platform string) error {
		t.Helper()
		_, err := s.InstallPlugin(t.Context(), store.InstalledPlugin{Name: "shapes", Version: "1.0.0"},
			config.PluginFiles{Manifest: manifest, Schema: schema},
			[]store.PluginPackage{{Platform: platform, SHA256: release.Package.SHA256, Signature: signature, Content: content}})
		if err != nil {
			t.Fatal(err)
		}
		catalog, err := s.Catalog(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		filters, err := catalog.Filters("shapes")
		if err != nil {
			t.Fatal(err)
		}
		_, err = filters.Try(t.Context(), jq.Trial{Filter: "."})
		return err
	}
	if err := tried(release.Package.Signature, release.Package.Platform); runtime.GOOS == "linux" && (err == nil || errors.Is(err, jq.ErrMissing)) {
		t.Errorf("the program of the package does not run: %v", err)
	}
	if err := tried([]byte("forged"), release.Package.Platform); !errors.Is(err, jq.ErrMissing) {
		t.Errorf("a program that nobody signed runs: %v", err)
	}
	if err := tried(release.Package.Signature, "linux/other"); !errors.Is(err, jq.ErrMissing) {
		t.Errorf("the program of another platform runs: %v", err)
	}
}
