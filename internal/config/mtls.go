package config

import (
	"maps"
	"slices"
	"strings"

	"github.com/soaig-org/soaig-core/internal/certificates"
)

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
	if spec.WorkspaceAuthority && spec.Protocol != "https" {
		c.fail(e, "workspace_authority", "needs the protocol https")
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

// ServerTrust is what the services that trust the authority of their workspace accept, in PEM.
type ServerTrust struct{ Authorities, Revocations string }

// Trust tells the gateways which authorities sign for the servers of each workspace. The error
// is a *ValidationError.
func (s *Snapshot) Trust(workspaces map[string]ServerTrust) error {
	var problems []Problem
	for i := range s.Services {
		service := &s.Services[i]
		if !service.WorkspaceAuthority {
			continue
		}
		trust, known := workspaces[service.Workspace]
		if !known {
			problems = append(problems, Problem{
				Entity{Kind: KindService, Name: service.Name}.ref(), "workspace_authority", "the workspace has no authority for its servers",
			})
		}
		service.Authorities += trust.Authorities
		service.Revocations = trust.Revocations
		service.WorkspaceAuthority = false // said in full for the gateways
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	s.trustTargets()
	s.chooseFormat()
	return nil
}

// trustTargets makes the health checks in HTTPS accept what the services of the upstream
// accept. Without a name of its own, such a check then expects the one of the service: the
// certificate rarely holds the address of the target.
func (s *Snapshot) trustTargets() {
	accepted := map[string]map[string]bool{}
	for _, service := range s.Services {
		check := s.Upstreams[service.Upstream].HealthCheck
		if service.Authorities == "" || check == nil || check.Protocol != "https" {
			continue
		}
		if check.Host == "" {
			check.Host = service.Host
		}
		if accepted[service.Upstream] == nil {
			accepted[service.Upstream] = map[string]bool{}
		}
		accepted[service.Upstream][service.Authorities] = true
		check.Authorities = strings.Join(slices.Sorted(maps.Keys(accepted[service.Upstream])), "")
		if service.Revocations != "" {
			check.Revocations = service.Revocations // the same for the whole workspace
		}
	}
}

// chooseFormat writes the oldest format that holds the whole document. A gateway that does
// not know mutual TLS would serve every client, or call a service without its certificate,
// and one that does not know the revocations would serve who is revoked, or call a server
// that is: it must refuse the document, and keep the one that it has.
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
		s.Format = clientsFormat
	}
	if slices.ContainsFunc(s.Services, func(service SnapshotService) bool { return service.Revocations != "" }) {
		s.Format = SnapshotFormat
	}
}
