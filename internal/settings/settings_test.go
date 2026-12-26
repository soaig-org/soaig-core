package settings_test

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/controlplane/app"
	"github.com/soaig-org/soaig-core/internal/settings"
)

func TestRead(t *testing.T) {
	definitions := []settings.Definition{
		{Name: "DEFAULT", Default: "on", Description: "A switch."},
		{Name: "SAME", Default: "on"},
		{Name: "CHANGED", Default: "on"},
		{Name: "ABSENT"},
		{Name: "SECRET", Secret: true},
		{Name: "NO_SECRET", Secret: true},
	}
	values := map[string]string{"SAME": "on", "CHANGED": "off", "SECRET": "hush"}
	want := []settings.Setting{
		{Name: "DEFAULT", Default: "on", Value: "on", Description: "A switch."},
		{Name: "SAME", Default: "on", Value: "on"},
		{Name: "CHANGED", Default: "on", Value: "off", Changed: true},
		{Name: "ABSENT"},
		{Name: "SECRET", Changed: true, Hidden: true},
		{Name: "NO_SECRET", Hidden: true},
	}
	if got := settings.Read(definitions, func(name string) string { return values[name] }); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestAddressesThatMayHoldASecret(t *testing.T) {
	for value, hidden := range map[string]bool{
		"https://example.com/catalog":          false,
		"soaig@example.com":                    false,
		"https://user:password@example.com":    true,
		"https://user:100%@example.com":        true,
		"https://example.com/catalog?token=xy": true,
	} {
		got := settings.Read([]settings.Definition{{Name: "ADDRESS"}}, func(string) string { return value })[0]
		if got.Hidden != hidden || (got.Value == "") != hidden || !got.Changed {
			t.Errorf("%s: %+v", value, got)
		}
	}
}

func TestDescribe(t *testing.T) {
	sent := []settings.Setting{{Name: "A", Description: "from the gateway"}, {Name: "NEWER"}}
	got := settings.Describe(sent, []settings.Definition{{Name: "A", Description: "What it does."}})
	if want := []settings.Setting{{Name: "A", Description: "What it does."}, {Name: "NEWER"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

// Every setting that the README describes can be seen, and each one says what it does.
func TestDocumentedSettings(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(readme), "\n## Settings\n")
	gateway, controlPlane, found := strings.Cut(section, "\nControl plane:\n")
	if !found {
		t.Fatal("the README has no settings")
	}
	// A gateway with this one has no control plane to tell it to.
	gateway = strings.ReplaceAll(gateway, "| `SOAIG_CONFIG` |", "")
	check := func(text string, definitions []settings.Definition) {
		t.Helper()
		for _, row := range regexp.MustCompile("(?m)^\\| (`SOAIG_[^|]+) \\|").FindAllStringSubmatch(text, -1) {
			for _, name := range regexp.MustCompile("SOAIG_[A-Z_]+").FindAllString(row[1], -1) {
				if !slices.ContainsFunc(definitions, func(d settings.Definition) bool { return d.Name == name }) {
					t.Errorf("%s is missing", name)
				}
			}
		}
		for _, d := range definitions {
			if d.Description == "" {
				t.Errorf("%s has no description", d.Name)
			}
		}
	}
	check(gateway, settings.Gateway)
	check(controlPlane, app.Definitions)
}

// The defaults that the start script of the gateway gives to nginx.
func TestDefaultsOfTheGateway(t *testing.T) {
	script, err := os.ReadFile("../../deploy/gateway-entrypoint.sh")
	if err != nil {
		t.Fatal(err)
	}
	defaults := map[string]string{}
	for _, match := range regexp.MustCompile(`\$\{(SOAIG_[A-Z_]+):-([^}$]+)\}`).FindAllStringSubmatch(string(script), -1) {
		defaults[match[1]] = match[2]
	}
	for _, d := range settings.Gateway {
		if written, found := defaults[d.Name]; found && written != d.Default {
			// It is on only once there is a certificate.
			if d.Name != "SOAIG_HTTPS" {
				t.Errorf("%s: %q here, %q in the script", d.Name, d.Default, written)
			}
		}
	}
	if len(defaults) < 10 {
		t.Errorf("only %d defaults were found", len(defaults))
	}
}
