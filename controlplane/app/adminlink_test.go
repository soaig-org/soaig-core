package app_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/app"
	"github.com/soaig-org/soaig-core/internal/testdb"
)

func TestAdminLink(t *testing.T) {
	config := app.Config{
		DatabaseURL: testdb.New(t), TLSDir: filepath.Join(certificates(t), "control-plane"),
		AdminListen: ":9001", PortalDir: "/portal",
	}
	for publicURL, expected := range map[string]string{
		"":                          "http://localhost:9001/portal/#admin-link=",
		"https://soaig.example.com": "https://soaig.example.com/portal/#admin-link=",
	} {
		config.PublicURL = publicURL
		var out bytes.Buffer
		if err := app.AdminLink(t.Context(), config, &out); err != nil || !strings.Contains(out.String(), expected) {
			t.Errorf("%q, %v", out.String(), err)
		}
	}
	if err := app.AdminLink(t.Context(), config, closed{}); err == nil {
		t.Error("a link that nobody reads is a success")
	}
}

type closed struct{}

func (closed) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestAdminLinkRefusesBadSettings(t *testing.T) {
	for name, config := range map[string]app.Config{
		"portal":  {AdminListen: ":8001"},
		"address": {AdminListen: "nowhere", PortalDir: "/portal"},
		"keys":    {AdminListen: ":8001", PortalDir: "/portal", TLSDir: t.TempDir()},
	} {
		if err := app.AdminLink(t.Context(), config, &bytes.Buffer{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
