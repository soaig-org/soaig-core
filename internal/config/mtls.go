package config

import (
	"fmt"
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

// ServerAuthority signs the certificates of the servers of a workspace.
type ServerAuthority struct {
	Workspace string
	// Certificate and Revocations are in PEM. Without revocation, the second one is empty.
	Certificate, Revocations string
}

// Trust tells the gateways which authorities sign for the servers of each workspace. A service
// may also name the one of another workspace in its authorities: what this one revoked comes
// with it. The retired ones are certificates in PEM of authorities that were deleted. Nothing
// knows any more what they revoked, so no service may name them. The error is a
// *ValidationError.
func (s *Snapshot) Trust(authorities []ServerAuthority, retired []string) error {
	var problems []Problem
	for i := range s.Services {
		service := &s.Services[i]
		names := func(certificate string) bool { return strings.Contains(service.Authorities, certificate) }
		if slices.ContainsFunc(retired, names) {
			problems = append(problems, service.problem("authorities", fmt.Sprintf(
				"in the workspace %q, holds an authority of Soaig that was replaced or deleted: read the current one again", service.Workspace)))
		}
		if service.WorkspaceAuthority && !service.trustWorkspace(authorities) {
			problems = append(problems, service.problem("workspace_authority", "the workspace has no authority for its servers"))
		}
		for _, authority := range authorities {
			if names(authority.Certificate) {
				service.Revocations += authority.Revocations
			}
		}
	}
	if len(problems) > 0 {
		return &ValidationError{Problems: problems}
	}
	s.trustTargets()
	s.chooseFormat()
	return nil
}

func (s *SnapshotService) problem(path, message string) Problem {
	return Problem{Entity{Kind: KindService, Name: s.Name}.ref(), path, message}
}

// trustWorkspace writes the authorities of its workspace in a service, in place of the switch.
// It returns false when there is none.
func (s *SnapshotService) trustWorkspace(authorities []ServerAuthority) bool {
	found := false
	for _, authority := range authorities {
		if authority.Workspace == s.Workspace {
			found = true
			s.Authorities += authority.Certificate
		}
	}
	s.WorkspaceAuthority = false
	return found
}

// trustTargets makes the health checks in HTTPS accept what the services of the upstream
// accept. Without a name of its own, such a check then expects the one of the service: the
// certificate rarely holds the address of the target. When one of the services wants a public
// authority, the targets have such a certificate, and nothing changes.
func (s *Snapshot) trustTargets() {
	services := map[string][]SnapshotService{}
	for _, service := range s.Services {
		services[service.Upstream] = append(services[service.Upstream], service)
	}
	for id, sharing := range services {
		check := s.Upstreams[id].HealthCheck
		isPublic := func(service SnapshotService) bool { return service.Authorities == "" }
		if check == nil || check.Protocol != "https" || slices.ContainsFunc(sharing, isPublic) {
			continue
		}
		if check.Host == "" {
			check.Host = sharing[0].Host
		}
		authorities, revocations := map[string]bool{}, map[string]bool{}
		for _, service := range sharing {
			authorities[service.Authorities], revocations[service.Revocations] = true, true
		}
		check.Authorities = strings.Join(slices.Sorted(maps.Keys(authorities)), "")
		check.Revocations = strings.Join(slices.Sorted(maps.Keys(revocations)), "")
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
