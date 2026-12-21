package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/soaig-org/soaig-core/internal/kubernetes"
)

const minTokenLength = 32

// Config is read from the environment.
type Config struct {
	DatabaseURL string
	AdminToken  string
	AdminListen string
	SyncListen  string
	TLSDir      string
	// PluginsDir holds the plugins that are not official ones, if any.
	PluginsDir string
	// ServiceAccounts are the Kubernetes accounts whose pods may be data planes
	// without a certificate, as "namespace:name". None by default.
	ServiceAccounts []string
	// KubernetesAPI and AccountDir are how a pod reaches the API of its cluster.
	KubernetesAPI string
	AccountDir    string
}

// ConfigFromEnv reads the SOAIG_ variables.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	or := func(name, fallback string) string {
		if value := getenv(name); value != "" {
			return value
		}
		return fallback
	}
	c := Config{
		DatabaseURL: getenv("SOAIG_DATABASE_URL"),
		AdminToken:  getenv("SOAIG_ADMIN_TOKEN"),
		AdminListen: or("SOAIG_ADMIN_LISTEN", ":8001"),
		SyncListen:  or("SOAIG_SYNC_LISTEN", ":8005"),
		TLSDir:      or("SOAIG_TLS_DIR", "/etc/soaig/tls"),
		PluginsDir:  getenv("SOAIG_PLUGINS_DIR"),

		KubernetesAPI: kubernetes.Server(getenv),
		AccountDir:    kubernetes.AccountDir,
	}
	if c.DatabaseURL == "" {
		return c, errors.New("SOAIG_DATABASE_URL is required")
	}
	if len(c.AdminToken) < minTokenLength {
		return c, fmt.Errorf("SOAIG_ADMIN_TOKEN must have at least %d characters", minTokenLength)
	}
	var err error
	c.ServiceAccounts, err = serviceAccounts(getenv("SOAIG_KUBERNETES_SERVICE_ACCOUNTS"))
	return c, err
}

// serviceAccounts reads a list such as "namespace:name,other:name".
func serviceAccounts(list string) ([]string, error) {
	if list == "" {
		return nil, nil
	}
	accounts := strings.Split(list, ",")
	for _, account := range accounts {
		namespace, name, _ := strings.Cut(account, ":")
		if namespace == "" || name == "" {
			return nil, fmt.Errorf("SOAIG_KUBERNETES_SERVICE_ACCOUNTS: %q is not namespace:name", account)
		}
	}
	return accounts, nil
}
