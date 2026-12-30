package settings

import "time"

// Limits of SOAIG_REPORT_PERIOD. The figures of a report cover two minutes: with a longer
// period, some would never be seen.
const (
	MinReportPeriod = time.Second
	MaxReportPeriod = time.Minute
)

// Gateway lists the settings of a gateway that has a control plane. Most defaults are
// applied by deploy/gateway-entrypoint.sh.
var Gateway = []Definition{
	{Name: "SOAIG_CONTROL_PLANE", Description: "Address of the control plane."},
	{Name: "SOAIG_CLUSTER", Description: "Cluster of this gateway."},
	{Name: "SOAIG_TOKEN_FILE", Description: "File with the token of the Kubernetes pod, presented to the control plane in place of a certificate."},
	{Name: "SOAIG_JOIN_TOKEN", Secret: true, Description: "Token with which the gateway obtained its certificate."},
	{Name: "SOAIG_JOIN_TOKEN_FILE", Description: "File with this token, that the control plane writes."},
	{Name: "SOAIG_TLS_DIR", Default: "/etc/soaig/tls", Description: "Folder with the certificates of the link between the gateways and the control plane."},
	{Name: "SOAIG_REPORT_PERIOD", Default: "5s", Description: "Time between two reports to the control plane."},
	{Name: "SOAIG_PLUGINS", Default: "bundled,installed", Description: "Plugins that may run."},
	{Name: "SOAIG_MARKETPLACE_KEYS", Description: "Files with the public keys of other marketplaces than the one of Soaig."},
	{Name: "SOAIG_HTTPS", Default: "off", Description: "Opens the port for HTTPS. It is on when there is a default certificate."},
	{Name: "SOAIG_TLS_CERTIFICATE", Description: "File of the default public certificate."},
	{Name: "SOAIG_TLS_KEY", Description: "File of the private key of the default public certificate."},
	{Name: "SOAIG_CERTIFICATES_DIR", Description: "Folder with the certificates by host."},
	{Name: "SOAIG_TLS_MIN_VERSION", Default: "1.2", Description: "Oldest version of TLS that clients may use."},
	{Name: "SOAIG_TLS_CIPHERS", Description: "Only ciphers that clients may use, the preferred one first. Without a value, those of the “intermediate” configuration."},
	{Name: "SOAIG_TLS_GROUPS", Description: "Only groups that clients may use for the key exchange. Without a value, the hybrids with ML-KEM and the usual curves."},
	{Name: "SOAIG_SECRETS_DIR", Description: "Folder with the keys that plugins present to other services."},
	{Name: "SOAIG_GEOIP_DATABASE", Description: "Countries of the addresses. Without a value, the database of the installed plugin, else of the image."},
	{Name: "SOAIG_TRUSTED_PROXIES", Description: "Load balancers in front of the gateway, whose X-Forwarded-For and X-Forwarded-Proto are believed."},
	{Name: "SOAIG_REDIS_URL", Secret: true, Description: "Redis or Valkey for shared quotas, bans and answers of models."},
	{Name: "SOAIG_WORKERS", Default: "auto", Description: "Worker processes. With “auto”, one for each CPU."},
	{Name: "SOAIG_WORKER_CONNECTIONS", Default: "16384", Description: "Connections that each worker can hold."},
	{Name: "SOAIG_UPSTREAM_KEEPALIVE", Default: "1024", Description: "Idle connections to your APIs that each worker keeps."},
	{Name: "SOAIG_MAX_BODY_SIZE", Default: "10m", Description: "Largest request body of a service that does not set its own limit."},
	{Name: "SOAIG_BODY_SIZE_CEILING", Default: "100m", Description: "Largest limit of the request body that a service may set."},
	{Name: "SOAIG_CACHE_SIZE", Default: "64m", Description: "Memory for the answers that the plugins response-cache, llm-cache and semantic-cache keep."},
	{Name: "SOAIG_COUNTERS_SIZE", Default: "64m", Description: "Memory for the counters of the quotas and of the limits."},
	{Name: "SOAIG_METRICS_SIZE", Default: "16m", Description: "Memory for the metrics."},
	{Name: "SOAIG_ACCESS_LOG", Default: "on", Description: "Access log on the standard output."},
	{Name: "SOAIG_LOG_LEVEL", Default: "notice", Description: "Least serious messages that the error log keeps."},
	{Name: "SOAIG_HTTP_PORT", Default: "8000", Description: "Port for HTTP."},
	{Name: "SOAIG_HTTPS_PORT", Default: "8443", Description: "Port for HTTPS."},
	{Name: "SOAIG_STATUS_PORT", Default: "8100", Description: "Private port with the health, the state and the metrics."},
}
