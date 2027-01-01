package marketplace_test

import (
	"archive/tar"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/marketplace"
)

func pack(t *testing.T, name string, files map[string]string) []byte {
	t.Helper()
	content, err := marketplace.Pack(folder(t, complete(files)), name)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

const logo = `<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"/>`

func TestUpload(t *testing.T) {
	described := manifest + "description: Greets.\nissues: https://example.com/issues\n"
	content := pack(t, "hello", map[string]string{"plugin.yaml": described, "logo.svg": logo})
	release, files, err := marketplace.ReadUpload(content, "0.5.0")
	if err != nil {
		t.Fatal(err)
	}
	if release.Name != "hello" || release.Version != "0.1.0" || string(files.Manifest) != described || string(files.Logo) != logo {
		t.Errorf("got %+v, %s", release, files.Manifest)
	}
	dir := t.TempDir()
	wantError(t, release.InstallUpload([]byte("x"), "0.5.0", dir), "SHA-256")
	if err := release.InstallUpload(content, "0.5.0", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hello", "handler.lua")); err != nil {
		t.Error(err)
	}
	// It does not become a package of the marketplace.
	public, _ := newKey(t)
	wantError(t, release.Install(content, public, "0.5.0", dir), "signature")
}

func TestRefusedUploads(t *testing.T) {
	for name, c := range map[string]struct {
		content []byte
		problem string
	}{
		"not an archive":  {[]byte("x"), "cannot be read"},
		"nothing":         {archive(t), "must hold one folder"},
		"bad name":        {pack(t, "-hello", map[string]string{"plugin.yaml": manifest}), "must hold one folder"},
		"other folder":    {pack(t, "plugin", map[string]string{"plugin.yaml": manifest}), "holds hello 0.1.0 instead of plugin 0.1.0"},
		"two folders":     {archive(t, regular("a"), &tar.Header{Typeflag: tar.TypeReg, Name: "other/a"}), "out of the folder"},
		"without folder":  {archive(t, &tar.Header{Typeflag: tar.TypeDir, Name: "./"}, &tar.Header{Typeflag: tar.TypeReg, Name: "./plugin.yaml"}), "must hold one folder"},
		"program":         {pack(t, "hello", map[string]string{"plugin.yaml": manifest, "engine": "x"}), "brings a program"},
		"broken manifest": {pack(t, "hello", map[string]string{"plugin.yaml": "["}), "plugin.yaml"},
		"no version":      {pack(t, "hello", map[string]string{"plugin.yaml": "name: hello"}), "is not a version"},
		"long version":    {pack(t, "hello", map[string]string{"plugin.yaml": "name: hello\nversion: 1.0.0+a"}), "is not a version"},
		"issues":          {pack(t, "hello", map[string]string{"plugin.yaml": manifest + "issues: javascript:alert(1)"}), "starts with https://"},
		"issues nowhere":  {pack(t, "hello", map[string]string{"plugin.yaml": manifest + "issues: https:///issues"}), "starts with https://"},
		"source":          {pack(t, "hello", map[string]string{"plugin.yaml": manifest + "source: http://example.com/hello"}), "source must be an address"},
		"large logo":      {pack(t, "hello", map[string]string{"plugin.yaml": manifest, "logo.svg": logo + strings.Repeat(" ", 16<<10)}), "larger than 16 KiB"},
		"other image":     {pack(t, "hello", map[string]string{"plugin.yaml": manifest, "logo.svg": "PNG"}), "not an SVG image"},
		"no namespace":    {pack(t, "hello", map[string]string{"plugin.yaml": manifest, "logo.svg": "<svg/>"}), "not an SVG image"},
		"later Soaig":     {pack(t, "hello", map[string]string{"plugin.yaml": "name: hello\nversion: 0.1.0\nsoaig: '>=9.0.0'"}), "it works with"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := marketplace.ReadUpload(c.content, "0.5.0")
			wantError(t, err, c.problem)
		})
	}
}
