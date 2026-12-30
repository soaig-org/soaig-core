package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testcert"
)

func TestMutualTLSOfServices(t *testing.T) {
	root := testcert.NewAuthority(t, "Root", nil).PEM
	quoted, _ := json.Marshal("# ours\n" + root)
	file := func(protocol, extra string) *config.Declaration {
		return parse(t, "services:\n  - { name: a, host: a.test, protocol: "+protocol+extra+" }\n")
	}
	s := compile(t, file("https", ", client_certificate: partner, authorities: "+string(quoted)))
	if got := s.Services[0]; got.ClientCertificate != "partner" || got.Authorities != root || s.Format != 2 {
		t.Errorf("format %d, %+v", s.Format, got)
	}
	if s := compile(t, file("grpcs", ", client_certificate: partner")); s.Format != 2 {
		t.Errorf("format %d", s.Format)
	}
	for _, test := range []struct{ protocol, extra, want string }{
		{"http", ", client_certificate: a", "client_certificate: needs the protocol https or grpcs"},
		{"grpcs", ", authorities: " + string(quoted), "authorities: needs the protocol https"},
		{"http", ", workspace_authority: true", "workspace_authority: needs the protocol https"},
		{"https", ", authorities: x", "authorities: must be the certificates of authorities"},
	} {
		_, err := catalog(t).Compile(file(test.protocol, test.extra).Entities[config.KindService], 1)
		if got := problems(t, err); !strings.Contains(got, test.want) {
			t.Errorf("%s: got %s", test.want, got)
		}
	}
}

// Only the gateways that must check something need to know how.
func TestClientAuthorities(t *testing.T) {
	s := compile(t, parse(t, complete))
	s.Require(config.ClientChecks{})
	if s.Format != 1 || s.ClientAuthorities != nil {
		t.Errorf("format %d, %v", s.Format, s.ClientAuthorities)
	}
	s.Require(config.ClientChecks{Authorities: map[string]string{"bank": "PEM", "shop": "PEM"}, Revocations: map[string]string{"bank": "CRL"}})
	s.Clusters = map[string]config.SnapshotCluster{"a": {Workspaces: []string{"bank"}}, "b": {Workspaces: []string{"default"}}, "c": {Workspaces: []string{"shop"}}}
	if a := s.Restrict("a"); a.Format != 3 || a.ClientAuthorities["bank"] != "PEM" || a.ClientRevocations["bank"] != "CRL" {
		t.Errorf("format %d, %v", a.Format, a.ClientAuthorities)
	}
	if b := s.Restrict("b"); b.Format != 1 || len(b.ClientAuthorities) != 0 || len(b.ClientRevocations) != 0 || len(s.ClientRevocations) != 1 {
		t.Errorf("format %d, %v", b.Format, b.ClientAuthorities)
	}
	if c := s.Restrict("c"); c.Format != 2 {
		t.Errorf("format %d without revocations", c.Format)
	}
}

// The control plane says which authorities sign for the servers of a workspace, and the health
// checks accept the same ones as the services.
func TestServerAuthorities(t *testing.T) {
	const file = `
upstreams:
  - {name: checked, targets: [{host: 192.0.2.7, port: 443}], health_check: {protocol: https}}
  - {name: named, targets: [{host: 192.0.2.7, port: 443}], health_check: {protocol: https, host: other.test}}
  - {name: plain, targets: [{host: 192.0.2.7, port: 443}], health_check: {protocol: http}}
services:
  - {name: a, host: a.test, protocol: https, upstream: checked, workspace_authority: true}
  - {name: b, host: b.test, protocol: https, upstream: named, workspace_authority: true}
  - {name: c, host: c.test, protocol: https, upstream: plain, workspace_authority: true}
  - {name: d, host: d.test, protocol: https}
`
	s := compile(t, parse(t, file))
	if got := problems(t, s.Trust(nil)); !strings.Contains(got, "workspace_authority: the workspace has no authority") {
		t.Errorf("got %s", got)
	}
	s = compile(t, parse(t, file))
	if err := s.Trust(map[string]config.ServerTrust{"default": {Authorities: "PEM"}}); err != nil || s.Format != 2 {
		t.Errorf("format %d, %v", s.Format, err)
	}
	s = compile(t, parse(t, file))
	if err := s.Trust(map[string]config.ServerTrust{"default": {Authorities: "PEM", Revocations: "CRL"}}); err != nil || s.Format != config.SnapshotFormat {
		t.Errorf("format %d, %v", s.Format, err)
	}
	for _, service := range s.Services {
		want := "PEM CRL"
		if service.Name == "d" {
			want = " "
		}
		if got := service.Authorities + " " + service.Revocations; got != want || service.WorkspaceAuthority {
			t.Errorf("%s: %+v", service.Name, service)
		}
		if service.Upstream == "" {
			continue
		}
		check := s.Upstreams[service.Upstream].HealthCheck
		got := strings.Join([]string{check.Host, check.Authorities, check.Revocations}, " ")
		if want := map[string]string{"a": "a.test PEM CRL", "b": "other.test PEM CRL", "c": "  "}[service.Name]; got != want {
			t.Errorf("%s: got %q, want %q", service.Name, got, want)
		}
	}
}
