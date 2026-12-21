package app

import (
	"errors"
	"fmt"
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
	}
	if c.DatabaseURL == "" {
		return c, errors.New("SOAIG_DATABASE_URL is required")
	}
	if len(c.AdminToken) < minTokenLength {
		return c, fmt.Errorf("SOAIG_ADMIN_TOKEN must have at least %d characters", minTokenLength)
	}
	return c, nil
}
