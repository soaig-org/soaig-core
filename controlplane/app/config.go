package app

import (
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/alerts"
	"github.com/soaig-org/soaig-core/controlplane/issuer"
	"github.com/soaig-org/soaig-core/controlplane/siem"
	"github.com/soaig-org/soaig-core/controlplane/store"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/kubernetes"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/settings"
)

const (
	minTokenLength = 32
	// portalDir is where the image of the control plane holds the portal.
	portalDir = "/usr/share/soaig/portal"
	// maxAuditDays is a century.
	maxAuditDays = 36_500
	// A week.
	maxSessionHours = 7 * 24
	// The use of a session is written once a minute: less would close the ones in use.
	minIdleMinutes = 5
)

// Config is read from the environment.
type Config struct {
	DatabaseURL string
	// AdminToken is empty when only users come in.
	AdminToken  string
	AdminListen string
	SyncListen  string
	// AdminTLSListen also serves the Admin API in HTTPS. Empty by default.
	AdminTLSListen string
	TLSDir         string
	// JoinTokenFile receives a token for the gateways that share it. Empty by default.
	JoinTokenFile string
	// PluginsDir holds the plugins that are not official ones, if any.
	PluginsDir string
	// PortalDir holds the files of the admin portal. Without it, there is no portal.
	PortalDir string
	// ServiceAccounts are the Kubernetes accounts whose pods may be data planes
	// without a certificate, as "namespace:name". None by default.
	ServiceAccounts []string
	// Controllers gives the workspace that each of these accounts manages with the Ingress
	// objects of its cluster. None by default.
	Controllers map[string]string
	// KubernetesAPI and AccountDir are how a pod reaches the API of its cluster.
	KubernetesAPI string
	AccountDir    string
	// Addresses limits who may reach the Admin API.
	Addresses adminapi.Addresses
	// CertificateAuthority signs the automatic certificates of the workspaces, with ACME.
	CertificateAuthority string
	// UpdateCheck asks GitHub whether a newer release exists.
	UpdateCheck bool
	// Monitoring looks for problems. MCP opens them to agents, and needs it.
	Monitoring, MCP bool
	// SMTP sends the problems by email. It is nil without a server, and needs Monitoring.
	SMTP *alerts.Server
	// SIEM receives the security events. It is nil without an address, and needs Monitoring.
	SIEM *siem.Receiver
	// SessionDuration and IdleTimeout end the sessions of the portal. Without IdleTimeout, one
	// that nobody uses stays open until its end.
	SessionDuration, IdleTimeout time.Duration
	// HSTS tells the browsers that came in HTTPS to never come back in HTTP.
	HSTS bool
	// HTTPSOnly refuses the browsers of other machines that come in HTTP.
	HTTPSOnly bool
	// AuditRetention is how long the audit log is kept. Zero keeps it forever.
	AuditRetention time.Duration
	// Marketplace is where plugins are installed from. It is empty when that is off.
	Marketplace marketplace.Source
	// MarketplaceKeys are the ones whose plugins are trusted.
	MarketplaceKeys marketplace.Keys
	// PublicURL is the address of the control plane in the browsers. Empty when it is not known.
	PublicURL string
	// OIDC is nil when people only sign in with a password.
	OIDC *OIDCConfig
	// Settings describes all of the above to the administrators, without the secrets.
	Settings []settings.Setting
	// Undecided lists the safe defaults that the administrator neither accepted nor refused.
	Undecided []string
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
		DatabaseURL: getenv("SOAIG_DATABASE_URL"), AdminToken: getenv("SOAIG_ADMIN_TOKEN"),
		AdminListen: or("SOAIG_ADMIN_LISTEN", ":8001"),
		SyncListen:  or("SOAIG_SYNC_LISTEN", ":8005"),
		TLSDir:      or("SOAIG_TLS_DIR", "/etc/soaig/tls"),
		PluginsDir:  getenv("SOAIG_PLUGINS_DIR"),

		JoinTokenFile:        getenv("SOAIG_JOIN_TOKEN_FILE"),
		AdminTLSListen:       getenv("SOAIG_ADMIN_TLS_LISTEN"),
		CertificateAuthority: or("SOAIG_ACME_DIRECTORY", issuer.LetsEncrypt),

		KubernetesAPI: kubernetes.Server(getenv),
		AccountDir:    kubernetes.AccountDir,
	}
	// Every problem at once: who installs Soaig does not restart it to find the next one.
	err := errors.Join(c.checkRequired(), c.readPortal(or), c.readMonitoring(getenv, or), c.readMarketplace(getenv, or),
		c.readAddresses(getenv), c.readPeople(getenv, or), c.readKubernetes(getenv), c.readAudit(or), c.readSessions(or))
	c.Settings, c.Undecided = c.activeSettings(getenv), undecided(getenv)
	return c, err
}

func (c *Config) checkRequired() error {
	var problems []error
	if c.DatabaseURL == "" {
		problems = append(problems, errors.New("SOAIG_DATABASE_URL is required"))
	}
	if c.AdminToken != "" && len(c.AdminToken) < minTokenLength {
		problems = append(problems, fmt.Errorf("SOAIG_ADMIN_TOKEN must have at least %d characters", minTokenLength))
	}
	if !strings.HasPrefix(c.CertificateAuthority, "https://") {
		problems = append(problems, errors.New("SOAIG_ACME_DIRECTORY must be an address in HTTPS"))
	}
	return errors.Join(problems...)
}

// readAudit reads how long the audit log is kept.
func (c *Config) readAudit(or func(name, fallback string) string) error {
	const day = 24 * time.Hour
	days, err := numberOrOff("SOAIG_AUDIT_RETENTION_DAYS", or("SOAIG_AUDIT_RETENTION_DAYS", "365"), int(store.MinAuditRetention/day), maxAuditDays)
	c.AuditRetention = time.Duration(days) * day
	return err
}

// readSessions reads when the sessions of the portal end, and whether its browsers may come
// in HTTP.
func (c *Config) readSessions(or func(name, fallback string) string) error {
	hours, durationErr := wholeNumber("SOAIG_SESSION_HOURS", or("SOAIG_SESSION_HOURS", "12"), 1, maxSessionHours)
	idle, idleErr := numberOrOff("SOAIG_SESSION_IDLE_MINUTES", or("SOAIG_SESSION_IDLE_MINUTES", "30"), minIdleMinutes, maxSessionHours*60)
	c.SessionDuration, c.IdleTimeout = time.Duration(hours)*time.Hour, time.Duration(idle)*time.Minute
	hsts, hstsErr := onOrOff("SOAIG_ADMIN_HSTS", "on", or)
	httpsOnly, httpsErr := onOrOff("SOAIG_ADMIN_HTTPS_ONLY", "on", or)
	c.HSTS, c.HTTPSOnly = hsts, httpsOnly
	return errors.Join(durationErr, idleErr, hstsErr, httpsErr)
}

// numberOrOff returns zero for "off".
func numberOrOff(name, value string, smallest, largest int) (int, error) {
	if value == "off" {
		return 0, nil
	}
	number, err := wholeNumber(name, value, smallest, largest)
	if err != nil {
		return 0, fmt.Errorf("%w, or off", err)
	}
	return number, nil
}

func wholeNumber(name, value string, smallest, largest int) (int, error) {
	number, err := strconv.Atoi(value)
	if err != nil || number < smallest || number > largest {
		return 0, fmt.Errorf("%s must be a number from %d to %d, not %q", name, smallest, largest, value)
	}
	return number, nil
}

// readKubernetes reads which accounts of the cluster are known here, and what for.
func (c *Config) readKubernetes(getenv func(string) string) (err error) {
	if c.ServiceAccounts, err = serviceAccounts(getenv("SOAIG_KUBERNETES_SERVICE_ACCOUNTS")); err != nil {
		return err
	}
	c.Controllers, err = controllers(getenv("SOAIG_KUBERNETES_WORKSPACES"))
	return err
}

// readPortal reads whether the portal is served, and whether it tells the new releases.
func (c *Config) readPortal(or func(name, fallback string) string) error {
	withPortal, portalErr := onOrOff("SOAIG_PORTAL", "on", or)
	if withPortal {
		c.PortalDir = portalDir
	}
	updateCheck, updateErr := onOrOff("SOAIG_UPDATE_CHECK", "on", or)
	c.UpdateCheck = updateCheck
	return errors.Join(portalErr, updateErr)
}

// readAddresses reads who may reach the Admin API.
func (c *Config) readAddresses(getenv func(string) string) (err error) {
	if c.Addresses.Allowed, err = prefixes("SOAIG_ADMIN_ALLOWED_IPS", getenv); err != nil {
		return err
	}
	c.Addresses.TrustedProxies, err = prefixes("SOAIG_ADMIN_TRUSTED_PROXIES", getenv)
	return err
}

// readMarketplace reads where the plugins come from, and who may sign them.
func (c *Config) readMarketplace(getenv func(string) string, or func(name, fallback string) string) (err error) {
	if source := or("SOAIG_MARKETPLACE", marketplace.Official); source != "off" {
		c.Marketplace = marketplace.Source(source)
	}
	if c.MarketplaceKeys, err = marketplace.KeysFromEnv(getenv); err != nil {
		return fmt.Errorf("SOAIG_MARKETPLACE_KEYS: %w", err)
	}
	return nil
}

// readMonitoring reads what finds the problems, and what tells them. Agents, emails and a
// SIEM need problems to tell: they turn the monitoring on.
func (c *Config) readMonitoring(getenv func(string) string, or func(name, fallback string) string) error {
	monitored, err := onOrOff(monitoringSwitch, "off", or)
	if err != nil {
		return err
	}
	if c.MCP, err = onOrOff("SOAIG_MCP", "off", or); err != nil {
		return err
	}
	if c.SMTP, err = smtpFromEnv(getenv, or); err != nil {
		return err
	}
	if c.SIEM, err = siemFromEnv(getenv); err != nil {
		return err
	}
	c.Monitoring = monitored || c.MCP || c.SMTP != nil || c.SIEM != nil
	return nil
}

// onOrOff reads a switch.
func onOrOff(name, fallback string, or func(name, fallback string) string) (bool, error) {
	value := or(name, fallback)
	if value != "on" && value != "off" {
		return false, fmt.Errorf("%s must be on or off, not %q", name, value)
	}
	return value == "on", nil
}

// prefixes reads a list of addresses and ranges, such as "10.0.0.0/8,192.0.2.7".
func prefixes(name string, getenv func(string) string) ([]netip.Prefix, error) {
	var list []netip.Prefix
	for value := range strings.SplitSeq(getenv(name), ",") {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(value)
		if address, notAddress := netip.ParseAddr(value); notAddress == nil {
			prefix, err = address.Prefix(address.BitLen())
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not an address nor a range", name, value)
		}
		list = append(list, prefix)
	}
	return list, nil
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

// controllers reads a list such as "namespace:name=workspace".
func controllers(list string) (map[string]string, error) {
	if list == "" {
		return nil, nil
	}
	workspaces := map[string]string{}
	for item := range strings.SplitSeq(list, ",") {
		account, workspace, _ := strings.Cut(item, "=")
		namespace, name, _ := strings.Cut(account, ":")
		if namespace == "" || name == "" || !config.ValidName(workspace) {
			return nil, fmt.Errorf("SOAIG_KUBERNETES_WORKSPACES: %q is not namespace:name=workspace", item)
		}
		workspaces[account] = workspace
	}
	return workspaces, nil
}
