package app

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/store"
)

// safeDefaults are the settings whose default protects a new installation, with what turns
// them off. An older one had nothing of the kind, and an update does not impose it.
var safeDefaults = map[string]func(*Config){
	"SOAIG_ADMIN_HTTPS_ONLY":     func(c *Config) { c.HTTPSOnly = false },
	"SOAIG_ADMIN_HSTS":           func(c *Config) { c.HSTS = false },
	"SOAIG_SESSION_IDLE_MINUTES": func(c *Config) { c.IdleTimeout = 0 },
	"SOAIG_AUDIT_RETENTION_DAYS": func(c *Config) { c.AuditRetention = 0 },
}

func undecided(getenv func(string) string) []string {
	var names []string
	for name := range safeDefaults {
		if getenv(name) == "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// keepBehavior returns the configuration without the safe defaults that nobody chose, when
// the installation is older than them. Its log says which ones to choose.
func (c Config) keepBehavior(ctx context.Context, s *store.Store, logger *slog.Logger) (Config, error) {
	safe, err := s.SafeDefaults(ctx)
	if err != nil {
		return c, fmt.Errorf("reading the age of the installation: %w", err)
	}
	if safe || len(c.Undecided) == 0 {
		return c, nil
	}
	c.Settings = slices.Clone(c.Settings)
	for i, setting := range c.Settings {
		if slices.Contains(c.Undecided, setting.Name) {
			safeDefaults[setting.Name](&c)
			c.Settings[i].Value, c.Settings[i].Changed = "off", true
		}
	}
	logger.Warn("this installation is older than some safe defaults, which are off: choose a value for each of these settings",
		"settings", strings.Join(c.Undecided, ","))
	return c, nil
}
