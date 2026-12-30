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
	if a := s.Restrict("a"); a.Format != config.SnapshotFormat || a.ClientAuthorities["bank"] != "PEM" || a.ClientRevocations["bank"] != "CRL" {
		t.Errorf("format %d, %v", a.Format, a.ClientAuthorities)
	}
	if b := s.Restrict("b"); b.Format != 1 || len(b.ClientAuthorities) != 0 || len(b.ClientRevocations) != 0 || len(s.ClientRevocations) != 1 {
		t.Errorf("format %d, %v", b.Format, b.ClientAuthorities)
	}
	if c := s.Restrict("c"); c.Format != 2 {
		t.Errorf("format %d without revocations", c.Format)
	}
}
