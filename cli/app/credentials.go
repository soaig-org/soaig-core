package app

import (
	"context"
	"flag"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/internal/apikey"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/pki"
)

func key(_ context.Context, args []string, env Env) error {
	if err := parse(newFlags("key"), args, env, 0, 0); err != nil {
		return err
	}
	value, hash := apikey.Generate()
	_, err := fmt.Fprintf(env.Stdout, "key:    %s\nsha256: %s\n", value, hash)
	return err
}

// names is a flag that can be repeated.
type names []string

func (n *names) String() string { return strings.Join(*n, ",") }

func (n *names) Set(value string) error {
	*n = append(*n, value)
	return nil
}

// maximumDays is the lifetime of an authority.
const maximumDays = 3650

// days is a flag that holds the lifetime of a certificate.
type days time.Duration

func (d *days) String() string { return strconv.Itoa(int(time.Duration(*d) / day)) }

func (d *days) Set(value string) error {
	count, err := strconv.Atoi(value)
	if err != nil || count < 1 || count > maximumDays {
		return fmt.Errorf("a number from 1 to %d is expected", maximumDays)
	}
	*d = days(time.Duration(count) * day)
	return nil
}

const day = 24 * time.Hour

// lifetimeFlag adds the option that both commands share.
func lifetimeFlag(flags *flag.FlagSet) *days {
	lifetime := days(pki.DefaultLifetime)
	flags.Var(&lifetime, "days", "how long the certificates last")
	return &lifetime
}

func certs(_ context.Context, args []string, env Env) error {
	flags := newFlags("certs")
	dir := flags.String("dir", "", "folder to write to")
	var hosts, dataPlanes, clusters, revoked names
	flags.Var(&hosts, "host", "name or address of the control plane, repeatable")
	flags.Var(&dataPlanes, "data-plane", "name of a data plane, repeatable")
	flags.Var(&clusters, "cluster", "name of a cluster, repeatable")
	flags.Var(&revoked, "revoke", "name whose certificates are refused from now on, repeatable")
	lifetime := lifetimeFlag(flags)
	if err := parse(flags, args, env, 0, 0); err != nil {
		return err
	}
	if *dir == "" || len(hosts)+len(dataPlanes)+len(clusters)+len(revoked) == 0 {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return errUsage
	}
	for _, name := range slices.Concat(dataPlanes, clusters, revoked) {
		if !config.ValidName(name) {
			return fmt.Errorf("%q is not a valid name", name)
		}
	}
	// First, so that the same command can give a new certificate to a name.
	if err := pki.Revoke(*dir, revoked); err != nil {
		return err
	}
	if err := pki.Generate(*dir, hosts, dataPlanes, time.Duration(*lifetime)); err != nil {
		return err
	}
	return pki.GenerateClusters(*dir, clusters, time.Duration(*lifetime))
}

// rotateSigningKey runs once to add a key, and once more to remove the previous ones.
func rotateSigningKey(_ context.Context, args []string, env Env) error {
	flags := newFlags("rotate-signing-key")
	finish := flags.Bool("finish", false, "remove the previous keys")
	if err := parse(flags, args, env, 1, 1); err != nil {
		return err
	}
	if *finish {
		return pki.RetireSigningKeys(flags.Arg(0))
	}
	return pki.RotateSigningKey(flags.Arg(0))
}
