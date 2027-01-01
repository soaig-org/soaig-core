package app

import (
	"github.com/soaig-org/soaig-core/controlplane/issuer"
	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/settings"
)

// Definitions lists what ConfigFromEnv reads, for the administrators who look at it.
var Definitions = []settings.Definition{
	{Name: "SOAIG_DATABASE_URL", Secret: true, Description: "Address of PostgreSQL."},
	{Name: "SOAIG_ADMIN_TOKEN", Secret: true, Description: "Administrator token. Without a value, only users come in."},
	{Name: "SOAIG_ADMIN_LISTEN", Default: ":8001", Description: "Address where the Admin API listens."},
	{Name: "SOAIG_ADMIN_TLS_LISTEN", Description: "Address where the Admin API also listens in HTTPS, with the certificate that the gateways check."},
	{Name: "SOAIG_SYNC_LISTEN", Default: ":8005", Description: "Address where the gateways connect."},
	{Name: "SOAIG_TLS_DIR", Default: "/etc/soaig/tls", Description: "Folder with the certificates of the link between the gateways and the control plane."},
	{Name: "SOAIG_JOIN_TOKEN_FILE", Description: "File where the control plane writes a token for the gateways of the same machine."},
	{Name: "SOAIG_ADMIN_ALLOWED_IPS", Description: "Addresses and ranges that may reach the Admin API and the portal. Without a value, everyone."},
	{Name: "SOAIG_ADMIN_TRUSTED_PROXIES", Description: "Proxies in front of the Admin API, whose X-Forwarded-For and X-Forwarded-Proto are believed."},
	{Name: "SOAIG_SESSION_HOURS", Default: "12", Description: "Hours after which a session of the portal ends."},
	{Name: "SOAIG_SESSION_IDLE_MINUTES", Default: "30", Description: "Minutes without activity after which a session of the portal ends. With off, only its duration counts."},
	{Name: "SOAIG_ADMIN_HTTPS_ONLY", Default: "on", Description: "Refuses the portal to the browsers of other machines that come in HTTP."},
	{Name: "SOAIG_ADMIN_HSTS", Default: "on", Description: "Tells the browsers that reach the Admin API and the portal in HTTPS to never use HTTP again for this host, whatever the port is."},
	{Name: "SOAIG_PORTAL", Default: "on", Description: "Admin portal."},
	{Name: "SOAIG_PUBLIC_URL", Description: "Address of the control plane in the browsers."},
	{Name: "SOAIG_OIDC_ISSUER", Description: "Address of the OpenID Connect provider. Without a value, people sign in with a password."},
	{Name: "SOAIG_OIDC_CLIENT_ID", Description: "Identifier of Soaig at the OpenID Connect provider."},
	{Name: "SOAIG_OIDC_CLIENT_SECRET", Secret: true, Description: "Secret of Soaig at the OpenID Connect provider."},
	{Name: "SOAIG_OIDC_NAME", Default: "SSO", Description: "Name of the OpenID Connect provider on the button of the portal."},
	{Name: "SOAIG_OIDC_GROUPS_CLAIM", Default: "groups", Description: "Field of the identity token that lists the groups."},
	{Name: "SOAIG_PLUGINS_DIR", Description: "Folder with the schemas of your own plugins."},
	{Name: "SOAIG_MARKETPLACE", Default: marketplace.Official, Description: "Catalog or folder where administrators install plugins from."},
	{Name: "SOAIG_MARKETPLACE_KEYS", Description: "Files with the public keys of other marketplaces than the one of Soaig."},
	{Name: "SOAIG_ACME_DIRECTORY", Default: issuer.LetsEncrypt, Description: "Authority that signs the automatic certificates of the workspaces."},
	{Name: "SOAIG_UPDATE_CHECK", Default: "on", Description: "Asks GitHub once a day for the last release of Soaig."},
	{Name: monitoringSwitch, Default: "off", Description: "Looks for problems every 10 seconds. The MCP server, the emails and the SIEM turn it on."},
	{Name: "SOAIG_MCP", Default: "off", Description: "MCP server for the AI agents that watch."},
	{Name: "SOAIG_SMTP_SERVER", Description: "Server that sends the emails."},
	{Name: "SOAIG_SMTP_FROM", Description: "Address that sends the emails."},
	// Some providers want the same token as a user name and as a password.
	{Name: "SOAIG_SMTP_USERNAME", Secret: true, Description: "Account on the server that sends the emails."},
	{Name: "SOAIG_SMTP_PASSWORD", Secret: true, Description: "Password on the server that sends the emails."},
	{Name: "SOAIG_SMTP_TLS", Default: "on", Description: "Sends the emails over TLS."},
	{Name: "SOAIG_SIEM_URL", Description: "Address of the SIEM that receives the sign-ins, the changes and the problems."},
	{Name: "SOAIG_SIEM_FORMAT", Default: "json", Description: "How the events are sent to the SIEM: json, splunk or datadog."},
	{Name: "SOAIG_SIEM_TOKEN", Secret: true, Description: "Token of the SIEM."},
	{Name: "SOAIG_SIEM_HEADER_NAME", Description: "Header that carries the token of the SIEM. Without a value, the one of the format."},
	{Name: "SOAIG_SIEM_SCHEME", Description: "Word before the token of the SIEM. Without a value, the one of the format."},
	{Name: "SOAIG_AUDIT_RETENTION_DAYS", Default: "365", Description: "Days that the audit log is kept. With off, forever."},
	{Name: "SOAIG_KUBERNETES_SERVICE_ACCOUNTS", Description: "Kubernetes accounts whose pods may connect without a certificate."},
	{Name: "SOAIG_KUBERNETES_WORKSPACES", Description: "Workspace that each Kubernetes account manages with the Ingress objects of its cluster."},
}

const monitoringSwitch = "SOAIG_MONITORING"

// activeSettings describes this configuration. Something else than its own switch may turn
// the monitoring on.
func (c *Config) activeSettings(getenv func(string) string) []settings.Setting {
	return settings.Read(Definitions, func(name string) string {
		if name == monitoringSwitch && c.Monitoring {
			return "on"
		}
		return getenv(name)
	})
}
