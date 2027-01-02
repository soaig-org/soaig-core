package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/soaig-org/soaig-core/internal/marketplace"
	"github.com/soaig-org/soaig-core/internal/settings"
)

// Config is read from the environment.
type Config struct {
	ControlPlane string
	TLSDir       string
	// TokenFile replaces the client certificate in a Kubernetes pod.
	TokenFile string
	// JoinToken, or the content of JoinTokenFile, gives the first certificate.
	JoinToken, JoinTokenFile string
	// Cluster is the name that the project gives to its gateways, if any.
	Cluster string
	// MarketplaceKeys are the ones whose plugins are trusted.
	MarketplaceKeys marketplace.Keys
	// AcceptsUploads is true when the operator lets this gateway run the plugins that an
	// administrator sent as a file, which nobody signed.
	AcceptsUploads bool
	Snapshot       string
	ControlSocket  string
	// Settings are the active ones of the whole gateway, which shares its environment.
	Settings []settings.Setting

	// ReportPeriod is the delay between two reports to the control plane.
	ReportPeriod time.Duration

	// Set by tests; they have sensible defaults.

	// RetryPeriod is the delay before a snapshot that failed is tried again.
	RetryPeriod time.Duration
	// RenewPeriod is the delay between two looks at the age of the certificate.
	RenewPeriod time.Duration
	// LivePeriod is the delay between two exchanges of live requests with the gateway.
	LivePeriod time.Duration
	MinBackoff time.Duration
	MaxBackoff time.Duration
	// ConnectTimeout is how long an address that does not answer is tried.
	ConnectTimeout time.Duration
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
		ControlPlane:  getenv("SOAIG_CONTROL_PLANE"),
		TLSDir:        or("SOAIG_TLS_DIR", "/etc/soaig/tls"),
		TokenFile:     getenv("SOAIG_TOKEN_FILE"),
		JoinToken:     getenv("SOAIG_JOIN_TOKEN"),
		JoinTokenFile: getenv("SOAIG_JOIN_TOKEN_FILE"),
		Cluster:       getenv("SOAIG_CLUSTER"),
		Snapshot:      or("SOAIG_SNAPSHOT", "/var/lib/soaig/snapshot.json"),
		ControlSocket: or("SOAIG_CONTROL_SOCKET", "/tmp/soaig/control.sock"),
		// dataplane/soaig/runtime.lua reads this list in the same way.
		AcceptsUploads: slices.Contains(strings.FieldsFunc(getenv("SOAIG_PLUGINS"), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }), "uploaded"),
		Settings:       settings.Read(settings.Gateway, getenv),
		RetryPeriod:    10 * time.Second,
		RenewPeriod:    time.Hour,
		LivePeriod:     time.Second,
		MinBackoff:     time.Second,
		MaxBackoff:     10 * time.Second,
		// gRPC waits for 20 seconds. The address of a control plane that has just
		// stopped can still be in the DNS, and must not hold the agent that long.
		ConnectTimeout: 5 * time.Second,
	}
	if c.ControlPlane == "" {
		return c, errors.New("SOAIG_CONTROL_PLANE is required, such as control-plane:8005")
	}
	var err error
	if c.MarketplaceKeys, err = marketplace.KeysFromEnv(getenv); err != nil {
		return c, fmt.Errorf("SOAIG_MARKETPLACE_KEYS: %w", err)
	}
	c.ReportPeriod, err = reportPeriod(or("SOAIG_REPORT_PERIOD", "5s"))
	return c, err
}

func reportPeriod(value string) (time.Duration, error) {
	period, err := time.ParseDuration(value)
	if err != nil || period < settings.MinReportPeriod || period > settings.MaxReportPeriod || period%time.Second != 0 {
		return 0, fmt.Errorf("SOAIG_REPORT_PERIOD is %q: it must be a whole number of seconds from 1s to 60s, such as 5s", value)
	}
	return period, nil
}
