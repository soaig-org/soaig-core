package config_test

import (
	"os"
	"testing"

	"github.com/soaig-org/soaig-core/api"
	"github.com/soaig-org/soaig-core/internal/config"
	"github.com/soaig-org/soaig-core/internal/testplugins"
)

// Whatever a file holds, it is refused with an error or it compiles: nothing panics, and
// what was accepted once is accepted again.
func FuzzParseFile(f *testing.F) {
	example, err := os.ReadFile("../../examples/orders.yaml")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(example)
	f.Add([]byte("format: soaig/v1\n" + complete))
	c, err := config.NewCatalog(api.Schemas, testplugins.Folders()...)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		declaration, err := c.ParseFile(content)
		if err != nil {
			return
		}
		for _, e := range entities(declaration) {
			if _, _, err := c.Normalize(e.Kind, e.Spec); err != nil {
				t.Errorf("%s %q is refused the second time: %v", e.Kind, e.Name, err)
			}
		}
		_, _ = c.Compile(entities(declaration), 1)
	})
}
