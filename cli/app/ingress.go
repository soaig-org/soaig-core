package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"github.com/soaig-org/soaig-core/ingress"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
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
	client, err := adminClient(*authority)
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

// adminClient trusts the authority of a file, or without one the usual ones.
func adminClient(authority string) (*http.Client, error) {
	if authority == "" {
		return &http.Client{Timeout: requestTimeout}, nil
	}
	content, err := os.ReadFile(authority)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(content) {
		return nil, fmt.Errorf("no certificate in %s", authority)
	}
	return &http.Client{
		Timeout:   requestTimeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}},
	}, nil
}
