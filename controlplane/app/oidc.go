package app

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"

	"github.com/soaig-org/soaig-core/controlplane/adminapi"
	"github.com/soaig-org/soaig-core/controlplane/oidc"
	"github.com/soaig-org/soaig-core/internal/pki"
)

// OIDCConfig describes the OpenID Connect provider of the people.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret string
	Name, GroupsClaim              string
}

// oidcFromEnv returns nil without SOAIG_OIDC_ISSUER.
func oidcFromEnv(getenv func(string) string, or func(name, fallback string) string) (*OIDCConfig, error) {
	c := OIDCConfig{
		Issuer:       getenv("SOAIG_OIDC_ISSUER"),
		ClientID:     getenv("SOAIG_OIDC_CLIENT_ID"),
		ClientSecret: getenv("SOAIG_OIDC_CLIENT_SECRET"),
		Name:         or("SOAIG_OIDC_NAME", "SSO"),
		GroupsClaim:  or("SOAIG_OIDC_GROUPS_CLAIM", "groups"),
	}
	if c.Issuer == "" {
		return nil, nil
	}
	if c.ClientID == "" || c.ClientSecret == "" {
		return nil, errors.New("SOAIG_OIDC_CLIENT_ID and SOAIG_OIDC_CLIENT_SECRET are required with SOAIG_OIDC_ISSUER")
	}
	return &c, checkAddress("SOAIG_OIDC_ISSUER", c.Issuer)
}

// readPeople reads how people reach the portal and sign in.
func (c *Config) readPeople(getenv func(string) string, or func(name, fallback string) string) (err error) {
	if c.OIDC, err = oidcFromEnv(getenv, or); err != nil {
		return err
	}
	c.PublicURL = strings.TrimSuffix(getenv("SOAIG_PUBLIC_URL"), "/")
	if c.PublicURL == "" && c.OIDC == nil {
		return nil
	}
	return checkAddress("SOAIG_PUBLIC_URL", c.PublicURL)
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
	if c.PublicURL == "" || c.PortalDir == "" {
		return ""
	}
	return c.PublicURL + "/portal/"
}

func singleSignOn(c Config, signer pki.SigningKeys) *adminapi.SingleSignOn {
	if c.OIDC == nil {
		return nil
	}
	return &adminapi.SingleSignOn{
		Name:   c.OIDC.Name,
		Portal: c.PublicURL + "/portal/",
		Provider: oidc.New(oidc.Config{
			Issuer: c.OIDC.Issuer, ClientID: c.OIDC.ClientID, ClientSecret: c.OIDC.ClientSecret, GroupsClaim: c.OIDC.GroupsClaim,
			RedirectURL: c.PublicURL + "/v1/session/oidc/callback", Secret: signer.Secret("openid connect"),
		}),
	}
}
