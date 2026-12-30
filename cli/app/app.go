// Package app implements the commands of soaigctl.
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/soaig-org/soaig-core/internal"
)

const usage = `soaigctl manages Soaig.

Usage:
  soaigctl validate FILE...                 check declarative files
  soaigctl compile [--output FILE] FILE...  build the snapshot of a standalone gateway
  soaigctl apply [--dry-run] FILE           bring a workspace to the state of a file
  soaigctl tools SERVICE FILE               turn an OpenAPI document into MCP tools
  soaigctl join-token [--cluster NAME] [--days N] NAME
                                            let a gateway join the control plane with this
                                            name, within an hour. With --cluster, let any
                                            number of gateways join a cluster, for 365 days
                                            without --days
  soaigctl remove-gateway NAME              remove a gateway, and refuse its certificate
  soaigctl key                              generate an API key and its hash
  soaigctl certs --dir DIR [--host NAME]... [--data-plane NAME]... [--cluster NAME]... [--revoke NAME]... [--days N]
                                            issue the certificates of the sync channel,
                                            or refuse the ones of a name. They last 365 days
                                            without --days
  soaigctl rotate-signing-key [--finish] FILE
                                            add a new key to signing.key, which signs the
                                            configurations from then on. With --finish, remove
                                            the previous ones, once every gateway knows it
  soaigctl kubernetes-certs --name NAME --host NAME... [--days N]
                                            the same in a cluster, run by the Helm chart
  soaigctl ingress [--class NAME] [--gateway-controller NAME] [--workspace NAME] [--publish-service NAMESPACE/NAME] [--cluster-domain DOMAIN] [--token-file FILE] [--ca-file FILE]
                                            serve the Ingress objects of a cluster and its
                                            Gateway API, run by the Helm chart
  soaigctl plugin install [--key FILE] [--from SOURCE] [--dir DIR] NAME[@VERSION]...
                                            install plugins of a marketplace for a
                                            standalone gateway. SOURCE is the address of
                                            a catalog, or a folder with its packages
  soaigctl plugin missing [--install]       list the plugins that a control plane uses and
                                            that the image of this version does not have,
                                            before or after an update, or install them
  soaigctl plugin download --output DIR [--key FILE] [--from SOURCE] [--soaig VERSION] [NAME[@VERSION]...]
                                            copy plugins, or all of them, in a folder that
                                            a network without access to the Internet uses as
                                            its marketplace. VERSION is the one of the Soaig
                                            that installs them
  soaigctl plugin pack --key FILE [--platform PLATFORM] [--output DIR] [--url URL] DIR
                                            make the signed package of a plugin
  soaigctl version

FILE is a YAML or JSON file, or - for the standard input.

Environment:
  SOAIG_ADMIN_URL    address of the Admin API (default http://localhost:8001)
  SOAIG_ADMIN_TOKEN  token of the Admin API
  SOAIG_PLUGINS_DIR  folder of additional plugins
`

// Exit statuses.
const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

// Env is what a command reads and writes.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Getenv         func(string) string
}

// errUsage is returned once the usage has been printed.
var errUsage = errors.New("usage")

// Run executes a command and returns the exit status: 0 on success, 1 on
// failure, 2 when the command line is wrong.
func Run(ctx context.Context, args []string, env Env) int {
	commands := map[string]func(context.Context, []string, Env) error{
		"validate": validate,
		"compile":  compile,
		"apply":    apply,
		"tools":    tools,
		"key":      key,
		"certs":    certs,
		"plugin":   plugin,
		"version":  version,

		"join-token":         joinToken,
		"remove-gateway":     removeGateway,
		"rotate-signing-key": rotateSigningKey,
		"kubernetes-certs":   kubernetesCerts,
		"ingress":            ingressController,
	}
	if len(args) == 0 {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return exitUsage
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, _ = fmt.Fprint(env.Stdout, usage)
		return exitOK
	}
	command, ok := commands[args[0]]
	if !ok {
		_, _ = fmt.Fprintf(env.Stderr, "unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
	err := command(ctx, args[1:], env)
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errUsage):
		return exitUsage
	default:
		_, _ = fmt.Fprintln(env.Stderr, err)
		return exitFailure
	}
}

// parse reads flags, and checks the number of remaining arguments. A negative
// maximum means no limit.
func parse(flags *flag.FlagSet, args []string, env Env, minimum, maximum int) error {
	flags.SetOutput(env.Stderr)
	if err := flags.Parse(args); err != nil {
		return errUsage
	}
	if flags.NArg() < minimum || maximum >= 0 && flags.NArg() > maximum {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return errUsage
	}
	return nil
}

func newFlags(name string) *flag.FlagSet { return flag.NewFlagSet(name, flag.ContinueOnError) }

func version(_ context.Context, args []string, env Env) error {
	if err := parse(newFlags("version"), args, env, 0, 0); err != nil {
		return err
	}
	_, err := fmt.Fprintln(env.Stdout, internal.Version)
	return err
}
