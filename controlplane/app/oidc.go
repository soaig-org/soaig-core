package app

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/oidc"
)

// OIDCConfig describes the OpenID Connect provider of the people.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret string
	Name, GroupsClaim              string
	// PublicURL is the address of the control plane in the browsers.
	PublicURL string
}

// oidcFromEnv returns nil without SOAIG_OIDC_ISSUER.
func oidcFromEnv(getenv func(string) string, or func(name, fallback string) string) (*OIDCConfig, error) {
	c := OIDCConfig{
		Issuer:       getenv("SOAIG_OIDC_ISSUER"),
		ClientID:     getenv("SOAIG_OIDC_CLIENT_ID"),
		ClientSecret: getenv("SOAIG_OIDC_CLIENT_SECRET"),
		Name:         or("SOAIG_OIDC_NAME", "SSO"),
		GroupsClaim:  or("SOAIG_OIDC_GROUPS_CLAIM", "groups"),
		PublicURL:    strings.TrimSuffix(getenv("SOAIG_PUBLIC_URL"), "/"),
	}
	if c.Issuer == "" {
		return nil, nil
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return nil, errors.New("SOAIG_OIDC_CLIENT_ID and SOAIG_OIDC_CLIENT_SECRET are required with SOAIG_OIDC_ISSUER")
	}
	return &c, cmp.Or(checkAddress("SOAIG_OIDC_ISSUER", c.Issuer), checkAddress("SOAIG_PUBLIC_URL", c.PublicURL))
}

// checkAddress refuses an address that would carry secrets in clear. Plain HTTP
// is for tests on one machine.
func checkAddress(name, value string) error {
	address, err := url.Parse(value)
	if err == nil && address.Host != "" {
		loopback := address.Hostname() == "localhost" || net.ParseIP(address.Hostname()).IsLoopback()
		if address.Scheme == "https" || address.Scheme == "http" && loopback {
			return nil
		}
	}
	return fmt.Errorf("%s: %q is not an https:// address", name, value)
}

// portalAddress is where people open the portal, or empty when it is not known.
func portalAddress(c Config) string {
	if c.OIDC == nil || c.PortalDir == "" {
		return ""
	}
	return c.OIDC.PublicURL + "/portal/"
}

func singleSignOn(c Config) *adminapi.SingleSignOn {
	if c.OIDC == nil {
		return nil
	}
	return &adminapi.SingleSignOn{
		Name:   c.OIDC.Name,
		Portal: c.OIDC.PublicURL + "/portal/",
		Provider: oidc.New(oidc.Config{
			Issuer: c.OIDC.Issuer, ClientID: c.OIDC.ClientID, ClientSecret: c.OIDC.ClientSecret, GroupsClaim: c.OIDC.GroupsClaim,
			RedirectURL: c.OIDC.PublicURL + "/v1/session/oidc/callback", Secret: c.AdminToken,
		}),
	}
}
