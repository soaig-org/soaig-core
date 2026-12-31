package app_test

import (
	"context"
	"crypto"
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
func (f fixture) offer(t *testing.T, version string, key crypto.Signer) string {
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
		"signature of the package": f.offer(t, "1.0.0", f.key[0]),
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

// upload returns a snapshot that needs the plugin hello as someone sent it.
func (f fixture) upload(t *testing.T, version string) string {
	t.Helper()
	_, unknown, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signed := f.offer(t, version, unknown)
	return strings.NewReplacer(`"sha256":{"any":`, `"uploaded":`, `"}}}}`, `"}}}`).Replace(signed)
}

func TestUploadedPlugins(t *testing.T) {
	f := setup(t)
	f.config.AcceptsUploads = true
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)

	first := f.upload(t, "1.0.0")
	if ack := c.push(t, first, f.key); ack.GetError() != "" {
		t.Fatal(ack)
	}
	if got := f.installed(t); !strings.HasPrefix(got, "hello-1.0.0@") {
		t.Errorf("installed %q", got)
	}
	// A package that claims to come from a marketplace still needs its signature.
	_, unknown, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	for want, body := range map[string]string{
		"signature of the package": f.offer(t, "1.0.0", unknown),
		"is not valid":             `{"installed_plugins":{"hello":{"version":"1.0.0","uploaded":"../x"}}}`,
	} {
		for ack := c.push(t, body, f.key); !strings.Contains(ack.GetError(), want); ack = c.ack(t) {
			if ack.GetError() == "" {
				t.Fatalf("%s: accepted", want)
			}
		}
	}
}

func TestUploadedPluginThatTheOperatorDoesNotAccept(t *testing.T) {
	f := setup(t)
	f.startGateway(t)
	f.startAgent(t)
	c := f.accept(t)
	c.hello(t)
	c.push(t, f.upload(t, "1.0.0"), f.key) // the real gateway refuses it, see plugins_spec.lua
	if got := f.installed(t); got != "" || f.plane.downloads.Load() != 0 {
		t.Errorf("installed %q", got)
	}
}
