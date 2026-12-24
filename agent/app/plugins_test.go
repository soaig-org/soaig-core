package app_test

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/syncpb"
)

func (c *controlPlane) GetPackage(_ context.Context, r *syncpb.PackageRequest) (*syncpb.Package, error) {
	c.downloads.Add(1)
	if found, ok := c.packages.Load(r.GetSha256()); ok {
		return found.(*syncpb.Package), nil
	}
	return nil, status.Error(codes.NotFound, "not installed any more")
}

// offer signs a version of the plugin hello, and returns a snapshot that needs it.
func (f fixture) offer(t *testing.T, version string, key ed25519.PrivateKey) string {
	t.Helper()
	dir := t.TempDir()
	manifest := fmt.Sprintf("name: hello\nversion: %s\nsoaig: \">=%s\"\n", version, strings.TrimSuffix(internal.Version, "-dev"))
	for file, content := range map[string]string{"plugin.yaml": manifest, "schema.json": "{}", "handler.lua": "return {}"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	content, err := marketplace.Pack(dir, "hello")
	if err != nil {
		t.Fatal(err)
	}
	release := marketplace.Release{Name: "hello", Version: version, Package: marketplace.Package{Platform: marketplace.AnyPlatform}}
	release.Sign(content, key)
	f.plane.packages.Store(release.Package.SHA256, &syncpb.Package{Content: content, Signature: release.Package.Signature})
	return needs("hello", version, "any", release.Package.SHA256)
}

func needs(name, version, platform, sha256 string) string {
	return fmt.Sprintf(`{"version":9,"installed_plugins":{"%s":{"version":"%s","sha256":{"%s":"%s"}}}}`, name, version, platform, sha256)
}

func (f fixture) installed(t *testing.T) string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(filepath.Dir(f.config.Snapshot), "plugins", "*", "plugins", "*", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for i, file := range found {
		found[i] = filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(file))))
	}
	return strings.Join(found, " ")
}

func TestInstalledPlugins(t *testing.T) {
	f := setup(t)
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.config.MarketplaceKeys = marketplace.Keys{public}
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)

	first, second := f.offer(t, "1.0.0", private), f.offer(t, "2.0.0", private)
	for range 2 { // the second time, it is already there
		if ack := c.push(t, first, f.key); ack.GetError() != "" {
			t.Fatal(ack)
		}
	}
	if got, downloads := f.installed(t), f.plane.downloads.Load(); got != "hello-1.0.0" || downloads != 1 {
		t.Errorf("installed %q after %d downloads", got, downloads)
	}
	if ack := c.push(t, second, f.key); ack.GetError() != "" {
		t.Fatal(ack)
	}
	if got := f.installed(t); got != "hello-2.0.0" {
		t.Errorf("installed %q", got)
	}
	if ack := c.push(t, `{"version":9}`, f.key); ack.GetError() != "" || f.installed(t) != "" {
		t.Errorf("%v, installed %q", ack, f.installed(t))
	}
}

func TestPluginsThatCannotBeInstalled(t *testing.T) {
	f := setup(t)
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.config.MarketplaceKeys = marketplace.Keys{public}
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	const running = `{"version":9}`
	if ack := c.push(t, running, f.key); ack.GetError() != "" {
		t.Fatal(ack)
	}
	for want, body := range map[string]string{
		// The control plane signs its snapshots, which is not enough to run code.
		"signature of the package": f.offer(t, "1.0.0", f.key),
		"not installed any more":   needs("hello", "1.0.0", "any", "none"),
		"no package for this":      needs("hello", "1.0.0", "plan9/mips", "none"),
		"is not valid":             needs("../hello", "1.0.0", "any", "none"),
	} {
		for ack := c.push(t, body, f.key); !strings.Contains(ack.GetError(), want); ack = c.ack(t) {
			if ack.GetError() == "" {
				t.Fatalf("%s: accepted", want)
			}
		}
		if f.file(t) != running || f.installed(t) != "" {
			t.Errorf("%s: file %q, installed %q", want, f.file(t), f.installed(t))
		}
	}
}
