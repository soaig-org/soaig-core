package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/soaig-org/soaig-core/internal"
	"github.com/soaig-org/soaig-core/internal/marketplace"
)

// pluginDownload copies plugins into a folder that SOAIG_MARKETPLACE and
// "plugin install --from" read, for a network without access to the Internet.
func pluginDownload(ctx context.Context, args []string, env Env) error {
	flags := newFlags("plugin download")
	source := flags.String("from", marketplace.Official, "address of a catalog, or folder that holds it with the packages")
	keyFile := flags.String("key", "", "public key of another marketplace than the one of Soaig")
	output := flags.String("output", "", "folder to write to")
	soaig := flags.String("soaig", internal.Version, "version of Soaig that will install them")
	if err := parse(flags, args, env, 0, -1); err != nil {
		return err
	}
	if *output == "" {
		return errNoOutput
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
	kept, err := catalog.Select(flags.Args(), *soaig)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*output, 0o755); err != nil { // #nosec G301 -- the control plane may run as another user
		return err
	}
	for _, release := range kept.Releases() {
		content, err := from.Package(ctx, release)
		if err != nil {
			return err
		}
		if err := release.Verify(content, keys); err != nil {
			return err
		}
		file := filepath.Join(*output, path.Base(release.Package.URL))
		if err := os.WriteFile(file, content, 0o644); err != nil { // #nosec G306 -- it is public
			return err
		}
		_, _ = fmt.Fprintln(env.Stdout, strings.Join([]string{"downloaded:", release.Name, release.Version, release.Package.Platform}, " "))
	}
	// The catalog comes last: a folder that has it is complete.
	content, err := json.MarshalIndent(kept, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(*output, marketplace.CatalogName), append(content, '\n'), 0o644) // #nosec G306 -- it is public
}
