package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/pki"
)

// Suffixes of the objects that kubernetesCerts writes.
const (
	authoritySecret    = "-authority"
	controlPlaneSecret = "-control-plane-tls"
	trustConfigMap     = "-gateway-trust"
)

// kubernetesCerts is run by a pod of the Helm chart, at installation and then
// regularly. It keeps the authority in a secret, renews the certificate of the
// control plane, and publishes what gateways need to trust it.
func kubernetesCerts(ctx context.Context, args []string, env Env) error {
	flags := newFlags("kubernetes-certs")
	name := flags.String("name", "", "prefix of the objects to write")
	account := flags.String("account-dir", kubernetes.AccountDir, "folder of the account of the pod")
	var hosts names
	flags.Var(&hosts, "host", "name of the control plane, repeatable")
	lifetime := lifetimeFlag(flags)
	if err := parse(flags, args, env, 0, 0); err != nil {
		return err
	}
	if *name == "" || len(hosts) == 0 {
		_, _ = fmt.Fprint(env.Stderr, usage)
		return errUsage
	}
	client, err := kubernetes.InCluster(kubernetes.Server(env.Getenv), *account)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "soaig-certs-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	return publication{client: client, name: *name, dir: dir, lifetime: time.Duration(*lifetime), warnings: env.Stderr}.publish(ctx, hosts)
}

// publication writes the certificates of a control plane in the cluster.
type publication struct {
	client *kubernetes.Client
	// name is the prefix of the objects.
	name string
	// dir is a folder to work in.
	dir string
	// lifetime is the one of the certificate of the control plane.
	lifetime time.Duration
	warnings io.Writer
}

func (p publication) publish(ctx context.Context, hosts []string) error {
	client, name, dir := p.client, p.name, p.dir
	authority, err := client.Secret(ctx, name+authoritySecret)
	if err != nil {
		return fmt.Errorf("reading the authority: %w", err)
	}
	if authority != nil {
		if err := writeFiles(filepath.Join(dir, pki.AuthorityDir), authority); err != nil {
			return err
		}
	}
	if err := pki.Generate(dir, hosts, nil, p.lifetime); err != nil {
		return err
	}
	created, err := readFiles(filepath.Join(dir, pki.AuthorityDir))
	if err != nil {
		return err
	}
	if authority == nil {
		// Never replaces an authority created meanwhile: nodes already trust it.
		if err := client.CreateSecret(ctx, name+authoritySecret, created); err != nil {
			return fmt.Errorf("saving the authority: %w", err)
		}
	}
	controlPlane, err := readFiles(filepath.Join(dir, "control-plane"))
	if err != nil {
		return err
	}
	if authority != nil {
		p.complete(ctx, authority, created, controlPlane)
	}
	trust := map[string]string{
		pki.CAFile:        string(created[pki.CAFile]),
		pki.VerifyingFile: string(created[pki.VerifyingFile]),
	}
	return errors.Join(
		client.ApplySecret(ctx, name+controlPlaneSecret, controlPlane),
		client.ApplyConfigMap(ctx, name+trustConfigMap, trust),
	)
}

// complete saves what this run added to the authority: the key that encrypts the database,
// or more years.
func (p publication) complete(ctx context.Context, authority, created, controlPlane map[string][]byte) {
	added := authority[pki.EncryptionFile] == nil
	if !added && bytes.Equal(authority[pki.CAFile], created[pki.CAFile]) {
		return
	}
	err := p.client.ApplySecret(ctx, p.name+authoritySecret, created)
	if err == nil {
		return
	}
	if !added {
		_, _ = fmt.Fprintf(p.warnings, "the longer life of the authority is not saved, the next run tries again: %v\n", err)
		return
	}
	// Another run would draw another key: one that is not saved must not be used.
	delete(controlPlane, pki.EncryptionFile)
	_, _ = fmt.Fprintf(p.warnings, "%s is not saved, workspaces cannot have certificates: %v\n", pki.EncryptionFile, err)
}

func writeFiles(dir string, files map[string][]byte) error {
	err := os.MkdirAll(dir, 0o700)
	for name, content := range files {
		// The names come from the cluster: none may leave the folder.
		err = errors.Join(err, os.WriteFile(filepath.Join(dir, filepath.Base(name)), content, 0o600))
	}
	return err
}

func readFiles(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(entries))
	for _, entry := range entries {
		if files[entry.Name()], err = os.ReadFile(filepath.Join(dir, entry.Name())); err != nil {
			return nil, err
		}
	}
	return files, nil
}
