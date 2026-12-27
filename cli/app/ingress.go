package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/ingress"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

const (
	// connectTimeout is short: after an update, the DNS still gives the address of a control
	// plane that is gone. The controller soon tries again, with a new address.
	connectTimeout = 5 * time.Second
	// idleTimeout closes the connections between two passes of the controller. One that stayed
	// open could lead to a control plane that vanished without a word.
	idleTimeout = 10 * time.Second
)

// ingressController is run by a pod of the Helm chart. It serves the Ingress objects of the
// cluster, and the ones of the Gateway API, until it is stopped.
func ingressController(ctx context.Context, args []string, env Env) error {
	flags := newFlags("ingress")
	class := flags.String("class", "soaig", "ingressClassName of the objects to serve")
	gatewayController := flags.String("gateway-controller", "", "controllerName of the GatewayClass objects to serve, instead of leaving the Gateway API alone")
	workspace := flags.String("workspace", "kubernetes", "workspace that receives them")
	published := flags.String("publish-service", "", "service of the gateways, as NAMESPACE/NAME")
	domain := flags.String("cluster-domain", "cluster.local", "domain of the cluster")
	tokenFile := flags.String("token-file", "", "file with the token of the Admin API, instead of SOAIG_ADMIN_TOKEN")
	authority := flags.String("ca-file", "", "authority of the Admin API")
	account := flags.String("account-dir", kubernetes.AccountDir, "folder of the account of the pod")
	if err := parse(flags, args, env, 0, 0); err != nil {
		return err
	}
	cluster, err := kubernetes.InCluster(kubernetes.Server(env.Getenv), *account)
	if err != nil {
		return err
	}
	client, err := adminClient(*authority, connectTimeout)
	if err != nil {
		return err
	}
	controller := ingress.Controller{
		Kubernetes: cluster,
		Admin:      &ingress.Admin{URL: adminURL(env), Workspace: *workspace, Token: tokenSource(*tokenFile, env), HTTP: client},
		Class:      *class, GatewayController: *gatewayController, Domain: *domain, Published: *published,
		Logger: slog.New(slog.NewJSONHandler(env.Stdout, nil)),
	}
	if _, err := controller.Admin.Token(); err != nil {
		return err
	}
	controller.Run(ctx)
	return nil
}

func tokenSource(file string, env Env) func() (string, error) {
	return func() (string, error) {
		if file != "" {
			content, err := os.ReadFile(file)
			return strings.TrimSpace(string(content)), err
		}
		if token := env.Getenv("SOAIG_ADMIN_TOKEN"); token != "" {
			return token, nil
		}
		return "", errors.New("SOAIG_ADMIN_TOKEN is not set")
	}
}

// adminClient trusts the authority of a file, or without one the usual ones. An address gets
// the time of connect to accept a connection, then as long again to secure it.
func adminClient(authority string, connect time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: connect}).DialContext
	transport.TLSHandshakeTimeout, transport.IdleConnTimeout = connect, idleTimeout
	client := &http.Client{Timeout: requestTimeout, Transport: transport}
	if authority == "" {
		return client, nil
	}
	content, err := os.ReadFile(authority)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(content) {
		return nil, fmt.Errorf("no certificate in %s", authority)
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	transport.Proxy = nil // this authority is the one of a control plane nearby
	return client, nil
}
