package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/pki"
)

var (
	errNoKey    = errors.New("--key is required")
	errNoOutput = errors.New("--output is required")
)

func plugin(ctx context.Context, args []string, env Env) error {
	commands := map[string]func(context.Context, []string, Env) error{
		"install": pluginInstall, "pack": pluginPack, "missing": pluginMissing, "download": pluginDownload,
	}
	if len(args) > 0 {
		if command, ok := commands[args[0]]; ok {
			return command(ctx, args[1:], env)
		}
	}
	_, _ = fmt.Fprint(env.Stderr, usage)
	return errUsage
}

func pluginInstall(ctx context.Context, args []string, env Env) error {
	flags := newFlags("plugin install")
	source := flags.String("from", marketplace.Official, "address of a catalog, or folder that holds it with the packages")
	keyFile := flags.String("key", "", "public key of another marketplace than the one of Soaig")
	dir := flags.String("dir", "/etc/soaig/plugins", "folder of the plugins")
	platform := flags.String("platform", "linux/"+runtime.GOARCH, "platform of the gateway")
	if err := parse(flags, args, env, 1, -1); err != nil {
		return err
	}
	keys, err := trustedKeys(*keyFile)
	if err != nil {
		return err
	}
	from := marketplace.Source(*source)
	catalog, err := from.Catalog(ctx)
	if err != nil {
		return err
	}
	for _, wanted := range flags.Args() {
		name, version, _ := strings.Cut(wanted, "@")
		release, err := catalog.Find(name, version, internal.Version, *platform)
		if err != nil {
			return err
		}
		if release.ThirdParty() {
			_, _ = fmt.Fprintln(env.Stderr, "warning: "+marketplace.ThirdPartyWarning)
		}
		content, err := from.Package(ctx, release)
		if err != nil {
			return err
		}
		if err := release.Install(content, keys, internal.Version, *dir); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(env.Stdout, "installed: %s %s in %s\n", release.Name, release.Version, filepath.Join(*dir, release.Name)); err != nil {
			return err
		}
	}
	return nil
}

func trustedKeys(file string) (marketplace.Keys, error) {
	if file == "" {
		return marketplace.TrustedKeys()
	}
	return marketplace.TrustedKeys(file)
}

// pluginPack writes the package of a plugin, and prints its entry in the catalog.
func pluginPack(_ context.Context, args []string, env Env) error {
	flags := newFlags("plugin pack")
	keyFile := flags.String("key", "", "private key of the marketplace")
	platform := flags.String("platform", marketplace.AnyPlatform, "platform of the compiled code, if any")
	output := flags.String("output", ".", "folder to write to")
	url := flags.String("url", "", "address of the folder where the package will be published")
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	if *keyFile == "" {
		return errNoKey
	}
	keys, err := pki.LoadSigningKeys(*keyFile)
	if err != nil {
		return err
	}
	if !slices.Contains(append([]string{marketplace.AnyPlatform}, marketplace.Platforms...), *platform) {
		return fmt.Errorf("%q is not a platform of the gateway", *platform)
	}
	dir := flags.Arg(0)
	manifest, err := readPlugin(dir)
	if err != nil {
		return err
	}
	content, err := marketplace.Pack(dir, manifest.Name)
	if err != nil {
		return err
	}
	file := fmt.Sprintf("%s-%s-%s.tar.gz", manifest.Name, manifest.Version, strings.ReplaceAll(*platform, "/", "-"))
	release := marketplace.Release{Name: manifest.Name, Version: manifest.Version}
	release.Package = marketplace.Package{Platform: *platform, URL: strings.TrimSuffix(*url, "/") + "/" + file}
	release.Sign(content, keys[0])
	if err := os.WriteFile(filepath.Join(*output, file), content, 0o644); err != nil { // #nosec G306 -- it is public
		return err
	}
	encoder := json.NewEncoder(env.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(release.Package)
}

// readPlugin returns the manifest of a plugin that can be published.
func readPlugin(dir string) (*config.Manifest, error) {
	manifest, err := marketplace.ReadManifest(dir)
	if err != nil {
		return nil, err
	}
	if !config.ValidName(manifest.Name) || manifest.Version == "" {
		return nil, fmt.Errorf("%s: plugin.yaml needs a name and a version", dir)
	}
	// A package can be made for a later version of Soaig.
	if err := marketplace.Supports(manifest.Soaig, internal.Version); err != nil && !errors.Is(err, marketplace.ErrUnsupported) {
		return nil, err
	}
	return manifest, nil
}
