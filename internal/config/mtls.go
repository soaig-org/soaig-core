package config

import "github.com/soaig-org/soaig-core/internal/certificates"

// ClientChecks say which clients each workspace accepts, in PEM.
type ClientChecks struct {
	// Authorities sign the certificates of the clients. A workspace that is absent accepts
	// every client.
	Authorities map[string]string
	// Revocations are the lists of the certificates that these authorities revoked.
	Revocations map[string]string
}

// checkTLS refuses the settings of TLS that the gateways could not apply. The dates do not
// count: a certificate that expires must not block every other change.
func (c *compiler) checkTLS(e Entity, spec *ServiceSpec) {
	if spec.ClientCertificate != "" && spec.Protocol != "https" && spec.Protocol != "grpcs" {
		c.fail(e, "client_certificate", "needs the protocol https or grpcs")
	}
	if spec.Authorities == "" {
		return
	}
	if spec.Protocol != "https" {
		c.fail(e, "authorities", "needs the protocol https")
	}
	authorities, err := certificates.ParseAuthorities(spec.Authorities)
	if err != nil {
		c.fail(e, "authorities", "%v", err)
	}
	spec.Authorities = authorities
}

// Require makes the gateways check the clients of these workspaces.
func (s *Snapshot) Require(checks ClientChecks) {
	s.ClientAuthorities, s.ClientRevocations = checks.Authorities, checks.Revocations
	s.chooseFormat()
}

// chooseFormat writes the oldest format that holds the whole document. A gateway that does
// not know mutual TLS would serve every client, or call a service without its certificate,
// and one that does not know the revocations would serve who is revoked: it must refuse the
// document, and keep the one that it has.
func (s *Snapshot) chooseFormat() {
	s.Format = firstFormat
	if len(s.ClientAuthorities) > 0 {
		s.Format = mutualTLSFormat
	}
	for _, service := range s.Services {
		if service.ClientCertificate != "" || service.Authorities != "" {
			s.Format = mutualTLSFormat
		}
	}
	if len(s.ClientRevocations) > 0 {
		s.Format = SnapshotFormat
	}
}
