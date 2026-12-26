package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"

	"github.com/soaig-org/soaig-core/controlplane/portal"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/apikey"
)

// AdminLink writes a link that creates the first administrator, or that gives a new password
// to one who lost it. Only who can run a command beside the control plane gets it.
func AdminLink(ctx context.Context, c Config, out io.Writer) error {
	if c.PortalDir == "" {
		return errors.New("the link opens the portal, which SOAIG_PORTAL turns off")
	}
	address, err := localPortal(c)
	if err != nil {
		return err
	}
	deps, err := load(ctx, c)
	if err != nil {
		return err
	}
	defer deps.store.Close()
	code, hash := apikey.Generate()
	if err := deps.store.CreateAdminLink(ctx, hash); err != nil {
		return err
	}
	// The code follows a "#", which no server receives.
	_, err = fmt.Fprintf(out, "Open this link to choose your name and your password:\n\n  %s#admin-link=%s\n\nIt works once, for %.0f minutes.\n",
		address, code, store.AdminLinkValidity.Minutes())
	return err
}

// localPortal is the address of the portal, on this machine when SOAIG_PUBLIC_URL does not tell.
func localPortal(c Config) (string, error) {
	if address := portalAddress(c); address != "" {
		return address, nil
	}
	_, port, err := net.SplitHostPort(c.AdminListen)
	if err != nil {
		return "", fmt.Errorf("SOAIG_ADMIN_LISTEN: %w", err)
	}
	return "http://" + net.JoinHostPort("localhost", port) + portal.Path, nil
}
