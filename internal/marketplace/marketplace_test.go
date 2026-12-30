package marketplace_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/pki"
)

const manifest = "name: hello\nversion: 0.1.0\nsoaig: \">=0.5.0 <1.0.0\"\n"

func wantError(t *testing.T, err error, text string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), text) {
		t.Errorf("got the error %v, want %q", err, text)
	}
}

// folder writes the files of a plugin and returns their folder.
func folder(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newKey(t *testing.T) (marketplace.Keys, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return marketplace.Keys{public}, private
}

func hello() *marketplace.Release {
	return &marketplace.Release{Name: "hello", Version: "0.1.0", Package: marketplace.Package{Platform: "any"}}
}

func TestSupports(t *testing.T) {
	for _, c := range []struct{ allowed, soaig, problem string }{
		{">=0.5.0 <1.0.0", "0.5.0", ""},
		{">=0.5.0 <1.0.0", "0.5.0-dev", ""},
		{">=0.5.0 <1.0.0", "1.0.0", "not 1.0.0"},
		{">=0.5.0 <1.0.0", "0.4.9", "not 0.4.9"},
		{">0.5.0", "0.5.0", "not 0.5.0"},
		{"<=0.5.0", "0.5.0", ""},
		{"=0.5.0", "0.5.1", "not 0.5.1"},
		{"", "0.5.0", "not given"},
		{"^0.5.0", "0.5.0", "not a condition"},
		{">=x", "0.5.0", "not a condition"},
	} {
		err := marketplace.Supports(c.allowed, c.soaig)
		if c.problem == "" && err != nil {
			t.Errorf("%q with %s: %v", c.allowed, c.soaig, err)
		} else if c.problem != "" {
			wantError(t, err, c.problem)
		}
	}
}

func TestFind(t *testing.T) {
	catalog, err := marketplace.ParseCatalog([]byte(`{"format": "soaig-marketplace/v1", "plugins": [{"name": "hello", "versions": [
		{"version": "0.4.0", "soaig": ">=0.5.0", "withdrawn": "It leaks.", "packages": [{"platform": "any"}]},
		{"version": "0.3.0", "soaig": ">=0.9.0", "packages": [{"platform": "any"}]},
		{"version": "0.2.0", "soaig": ">=0.5.0", "packages": [{"platform": "linux/amd64"}]},
		{"version": "0.1.0", "soaig": ">=0.5.0", "packages": [{"platform": "any"}]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ version, soaig, platform, want string }{
		{"", "0.5.0", "linux/amd64", "0.2.0"},
		{"", "0.5.0", "linux/arm64", "0.1.0"},
		{"", "0.9.0", "linux/arm64", "0.3.0"},
		{"0.1.0", "0.9.0", "linux/arm64", "0.1.0"},
	} {
		found, err := catalog.Find("hello", c.version, c.soaig, c.platform)
		if err != nil || found.Version != c.want {
			t.Errorf("%+v: got %+v, %v", c, found, err)
		}
	}
	for _, c := range []struct{ name, version, soaig, problem string }{
		{"other", "", "0.5.0", `no plugin "other"`},
		{"hello", "", "0.4.0", "no version of the plugin hello works with Soaig 0.4.0"},
		{"hello", "9.0.0", "0.5.0", "no version 9.0.0"},
		{"hello", "0.4.0", "0.5.0", "withdrawn: It leaks."},
		{"hello", "0.3.0", "0.5.0", "it works with >=0.9.0"},
		{"hello", "0.2.0", "0.5.0", "no package for linux/arm64"},
	} {
		_, err := catalog.Find(c.name, c.version, c.soaig, "linux/arm64")
		wantError(t, err, c.problem)
	}
	_, err = marketplace.ParseCatalog([]byte(`{"format": "soaig-marketplace/v2"}`))
	wantError(t, err, "soaig-marketplace/v2")
	_, err = marketplace.ParseCatalog([]byte("{"))
	wantError(t, err, "not valid")
}

func TestSelect(t *testing.T) {
	version := func(number, soaig string) marketplace.Version {
		return marketplace.Version{Version: number, Soaig: soaig, Packages: []marketplace.Package{{Platform: "any"}}}
	}
	c := marketplace.Catalog{Format: marketplace.Format, Plugins: []marketplace.Plugin{
		{Name: "hello", Versions: []marketplace.Version{version("2.0.0", ">=0.12.0"), version("1.0.0", ">=0.5.0")}},
		{Name: "hello-you", Versions: []marketplace.Version{version("1.0.0", ">=0.12.0")}},
	}}
	for _, test := range []struct {
		soaig, wanted, want string
	}{
		{"0.11.0", "", "hello 1.0.0"},
		{"0.12.0", "", "hello 2.0.0, hello-you 1.0.0"},
		{"0.12.0", "hello-you", "hello-you 1.0.0"},
		{"0.12.0", "hello@1.0.0 hello-you", "hello 1.0.0, hello-you 1.0.0"},
		{"0.11.0", "hello-you", "no version of the plugin hello-you works with Soaig 0.11.0"},
		{"0.12.0", "nope", `the marketplace has no plugin "nope"`},
	} {
		kept, err := c.Select(strings.Fields(test.wanted), test.soaig)
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			for _, r := range kept.Releases() {
				got += ", " + r.Name + " " + r.Version
			}
			got = strings.TrimPrefix(got, ", ")
		}
		if got != test.want {
			t.Errorf("%s %q: got %q instead of %q", test.soaig, test.wanted, got, test.want)
		}
	}
	if len(c.Plugins[0].Versions) != 2 {
		t.Error("the catalog changed")
	}
}

func TestVerify(t *testing.T) {
	public, private := newKey(t)
	content := []byte("archive")
	signed := hello()
	signed.Sign(content, private)
	if err := signed.Verify(content, public); err != nil {
		t.Fatal(err)
	}
	wantError(t, signed.Verify([]byte("other"), public), "SHA-256")
	for name, change := range map[string]func(*marketplace.Release){
		"name":     func(r *marketplace.Release) { r.Name = "waf" },
		"version":  func(r *marketplace.Release) { r.Version = "0.2.0" },
		"platform": func(r *marketplace.Release) { r.Package.Platform = "linux/amd64" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := *signed
			change(&changed)
			wantError(t, changed.Verify(content, public), "signature")
		})
	}
	other, _ := newKey(t)
	wantError(t, signed.Verify(content, other), "signature")
}

func TestFindAll(t *testing.T) {
	catalog := marketplace.Catalog{Plugins: []marketplace.Plugin{{
		Name: "hello", Repository: "https://github.com/someone/hello",
		Versions: []marketplace.Version{{Version: "0.1.0", Soaig: ">=0.5.0", Packages: []marketplace.Package{
			{Platform: "linux/amd64"}, {Platform: "linux/arm64"},
		}}},
	}}}
	found, err := catalog.FindAll("hello", "", "0.5.0")
	if err != nil || len(found) != 2 || found[1].Package.Platform != "linux/arm64" || !found[0].ThirdParty() {
		t.Errorf("got %+v, %v", found, err)
	}
	if _, err := catalog.FindAll("other", "", "0.5.0"); !errors.Is(err, marketplace.ErrUnknownPlugin) {
		t.Errorf("got %v", err)
	}
	catalog.Plugins[0].Versions[0].Packages = catalog.Plugins[0].Versions[0].Packages[:1]
	_, err = catalog.FindAll("hello", "0.1.0", "0.5.0")
	wantError(t, err, "no package for linux/arm64")
}

func TestTrustedKeys(t *testing.T) {
	keys, err := marketplace.KeysFromEnv(func(string) string { return "" })
	if err != nil || len(keys) != 1 {
		t.Fatalf("the official key cannot be read: %v", err)
	}
	dir := t.TempDir()
	if err := pki.Generate(dir, []string{"localhost"}, []string{"node"}, pki.DefaultLifetime); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "node", pki.VerifyingFile)
	if keys, err = marketplace.KeysFromEnv(func(string) string { return other + ", " + other }); err != nil || len(keys) != 3 {
		t.Errorf("got %d keys, %v", len(keys), err)
	}
	_, err = marketplace.TrustedKeys("none")
	wantError(t, err, "none")

	content := []byte("archive")
	signed := hello()
	private, err := pki.LoadSigningKeys(filepath.Join(dir, "control-plane", pki.SigningFile))
	if err != nil {
		t.Fatal(err)
	}
	signed.Sign(content, private[0])
	if err := signed.Verify(content, keys); err != nil {
		t.Error(err)
	}
	wantError(t, signed.Verify(content, keys[:1]), "signature")
}

// complete adds the files that a plugin needs, unless they are given.
func complete(files map[string]string) map[string]string {
	all := map[string]string{"plugin.yaml": manifest, "schema.json": "{}", "handler.lua": "return {}"}
	maps.Copy(all, files)
	return all
}

func TestFiles(t *testing.T) {
	keys, private := newKey(t)
	pack := func(files map[string]string) ([]byte, *marketplace.Release) {
		content, err := marketplace.Pack(folder(t, files), "hello")
		if err != nil {
			t.Fatal(err)
		}
		release := hello()
		release.Sign(content, private)
		return content, release
	}
	content, release := pack(map[string]string{"plugin.yaml": manifest, "schema.json": "{}", "handler.lua": "return {}"})
	files, err := release.Files(content, keys, "0.5.0")
	if err != nil || string(files.Manifest) != manifest || string(files.Schema) != "{}" {
		t.Errorf("got %+v, %v", files, err)
	}
	_, err = release.Files(content, keys, "2.0.0")
	wantError(t, err, "not 2.0.0")
	_, err = release.Files([]byte("x"), keys, "0.5.0")
	wantError(t, err, "SHA-256")

	content, release = pack(complete(map[string]string{"plugin.yaml": "- a list"}))
	_, err = release.Files(content, keys, "0.5.0")
	wantError(t, err, "plugin.yaml")

	broken := hello()
	broken.Sign([]byte("not an archive"), private)
	_, err = broken.Files([]byte("not an archive"), keys, "0.5.0")
	wantError(t, err, "cannot be read")
}

func TestInstall(t *testing.T) {
	public, private := newKey(t)
	source := folder(t, complete(map[string]string{"engine": "program", "rules/a.conf": "a", "spec/x.lua": "test"}))
	if err := os.Chmod(filepath.Join(source, "engine"), 0o700); err != nil {
		t.Fatal(err)
	}
	content, err := marketplace.Pack(source, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := marketplace.Pack(source, "hello"); !bytes.Equal(content, again) {
		t.Error("the same files give two archives")
	}
	release := hello()
	release.Sign(content, private)

	dir := filepath.Join(t.TempDir(), "plugins")
	for range 2 { // The second time replaces the first one.
		if err := release.Install(content, public, "0.5.0", dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "hello", "old"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(filepath.Join(dir, "hello", "engine"))
	if err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("the program has the mode %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello", "spec")); err == nil {
		t.Error("the tests are in the package")
	}

	wantError(t, release.Install([]byte("x"), public, "0.5.0", dir), "SHA-256")
	wantError(t, release.Install(content, public, "2.0.0", dir), "not 2.0.0")
	wantError(t, release.Install(content, public, "0.5.0", filepath.Join(source, "engine")), "not a directory")
	if _, err := os.Stat(filepath.Join(dir, "hello", "old")); err != nil {
		t.Error("a refused package replaced the plugin")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("temporary files stay: %v", entries)
	}
}

func TestInstallAnotherPlugin(t *testing.T) {
	public, private := newKey(t)
	for name, c := range map[string]struct {
		release  marketplace.Release
		files    map[string]string
		problem  string
		packedAs string
	}{
		"version":  {marketplace.Release{Name: "hello", Version: "0.2.0"}, map[string]string{"plugin.yaml": manifest}, "holds hello 0.1.0", "hello"},
		"folder":   {marketplace.Release{Name: "hello", Version: "0.1.0"}, map[string]string{"plugin.yaml": manifest}, "out of the folder", "other"},
		"manifest": {marketplace.Release{Name: "hello", Version: "0.1.0"}, map[string]string{"plugin.yaml": "["}, "plugin.yaml", "hello"},
		"path":     {marketplace.Release{Name: "../hello", Version: "0.1.0"}, map[string]string{"plugin.yaml": manifest}, "not a valid name", "hello"},
	} {
		t.Run(name, func(t *testing.T) {
			content, err := marketplace.Pack(folder(t, complete(c.files)), c.packedAs)
			if err != nil {
				t.Fatal(err)
			}
			c.release.Sign(content, private)
			wantError(t, c.release.Install(content, public, "0.5.0", t.TempDir()), c.problem)
		})
	}
}

// archive makes a package that Pack would not make.
func archive(t *testing.T, headers ...*tar.Header) []byte {
	t.Helper()
	var buffer bytes.Buffer
	compressed := gzip.NewWriter(&buffer)
	writer := tar.NewWriter(compressed)
	for _, header := range headers {
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestHostilePackages(t *testing.T) {
	public, private := newKey(t)
	many := make([]*tar.Header, 10_001)
	for i := range many {
		many[i] = &tar.Header{Typeflag: tar.TypeDir, Name: "hello/"}
	}
	for name, c := range map[string]struct {
		content []byte
		problem string
	}{
		"not an archive": {[]byte("x"), "cannot be read"},
		"cut":            {archive(t, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/a", Size: 5}), "unexpected EOF"},
		"parent":         {archive(t, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/../../a"}), "out of the folder"},
		"absolute":       {archive(t, &tar.Header{Typeflag: tar.TypeReg, Name: "/hello/a"}), "out of the folder"},
		"link":           {archive(t, &tar.Header{Typeflag: tar.TypeSymlink, Name: "hello/a", Linkname: "/etc"}), "something else"},
		"twice":          {archive(t, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/a"}, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/a"}), "same place"},
		"file as folder": {archive(t, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/a"}, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/a/b"}), "same place"},
		"folder as file": {archive(t, &tar.Header{Typeflag: tar.TypeDir, Name: "hello/a/"}, &tar.Header{Typeflag: tar.TypeReg, Name: "hello/a"}), "same place"},
		"no manifest":    {archive(t, regular("schema.json"), regular("handler.lua")), "no plugin.yaml"},
		"no schema":      {archive(t, regular("plugin.yaml"), regular("handler.lua")), "no schema.json"},
		"no handler":     {archive(t, regular("plugin.yaml"), regular("schema.json")), "no handler.lua"},
		"handler folder": {archive(t, regular("plugin.yaml"), regular("schema.json"), &tar.Header{Typeflag: tar.TypeDir, Name: "hello/handler.lua/"}), "no handler.lua"},
		"too many":       {archive(t, many...), "more than 10000 files"},
	} {
		t.Run(name, func(t *testing.T) {
			release := hello()
			release.Sign(c.content, private)
			wantError(t, release.Install(c.content, public, "0.5.0", t.TempDir()), c.problem)
			// The control plane refuses what the agent would refuse.
			_, err := release.Files(c.content, public, "0.5.0")
			wantError(t, err, c.problem)
		})
	}
}

func regular(file string) *tar.Header {
	return &tar.Header{Typeflag: tar.TypeReg, Name: "hello/" + file}
}

func TestPackRefusesLinks(t *testing.T) {
	dir := folder(t, map[string]string{"plugin.yaml": manifest})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "secret")); err != nil {
		t.Fatal(err)
	}
	_, err := marketplace.Pack(dir, "hello")
	wantError(t, err, "not a regular file")
	_, err = marketplace.Pack(filepath.Join(dir, "none"), "hello")
	wantError(t, err, "no such file")
}

func TestSource(t *testing.T) {
	release := hello()
	release.Package.Size = 7
	content, err := json.Marshal(marketplace.Catalog{Format: marketplace.Format})
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"marketplace.json": string(content), "hello.tar.gz": "archive"}
	dir := folder(t, files)
	server := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer server.Close()
	release.Package.URL = server.URL + "/hello.tar.gz"

	for _, source := range []marketplace.Source{marketplace.Source(dir), marketplace.Source(server.URL + "/marketplace.json")} {
		if _, err := source.Catalog(t.Context()); err != nil {
			t.Error(err)
		}
		if got, err := source.Package(t.Context(), release); err != nil || string(got) != "archive" {
			t.Errorf("got %q, %v", got, err)
		}
		larger := *release
		larger.Package.Size = 6
		_, err := source.Package(t.Context(), &larger)
		wantError(t, err, "larger than 6 bytes")
	}
	for source, problem := range map[marketplace.Source]string{
		marketplace.Source(t.TempDir()):          "no such file",
		marketplace.Source(server.URL + "/none"): "404",
		"http://127.0.0.1:0/":                    "dial",
		"http://%":                               "invalid URL",
	} {
		_, err := source.Catalog(t.Context())
		wantError(t, err, problem)
	}
}
