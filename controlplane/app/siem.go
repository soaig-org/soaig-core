package app

import (
	"fmt"

	"github.com/soaig-org/soaig-core/controlplane/siem"
)

// siemFromEnv returns nil without SOAIG_SIEM_URL.
func siemFromEnv(getenv func(string) string) (*siem.Receiver, error) {
	settings := siem.Settings{
		URL: getenv("SOAIG_SIEM_URL"), Format: getenv("SOAIG_SIEM_FORMAT"), Token: getenv("SOAIG_SIEM_TOKEN"),
		Header: getenv("SOAIG_SIEM_HEADER_NAME"), Scheme: getenv("SOAIG_SIEM_SCHEME"),
	}
	if settings.URL == "" {
		return nil, nil
	}
	receiver, err := siem.NewReceiver(settings)
	if err != nil {
		return nil, fmt.Errorf("SOAIG_SIEM_URL: %w", err)
	}
	return receiver, nil
}
