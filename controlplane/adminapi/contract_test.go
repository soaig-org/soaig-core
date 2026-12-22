package adminapi_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/api"
)

// contract is api/openapi.yaml. Every answer received by the tests is checked
// against it.
type contract struct {
	compiler *jsonschema.Compiler
	paths    map[string]map[string]any
}

const location = "soaig:///openapi.yaml"

func loadContract(t *testing.T) contract {
	t.Helper()
	var document map[string]any
	if err := yaml.Unmarshal(api.OpenAPI, &document); err != nil {
		t.Fatal(err)
	}
	c := contract{compiler: jsonschema.NewCompiler(), paths: map[string]map[string]any{}}
	c.compiler.AssertFormat()
	if err := c.compiler.AddResource(location, document); err != nil {
		t.Fatal(err)
	}
	files, err := fs.Glob(api.Schemas, "schemas/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		content, err := api.Schemas.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
		if err != nil {
			t.Fatal(err)
		}
		if err := c.compiler.AddResource("soaig:///"+file, schema); err != nil {
			t.Fatal(err)
		}
	}
	for path, operations := range document["paths"].(map[string]any) {
		c.paths[path] = operations.(map[string]any)
	}
	return c
}

// template finds the documented path of a request. An exact segment beats a
// parameter.
func (c contract) template(path string) string {
	path, _, _ = strings.Cut(path, "?")
	segments := strings.Split(path, "/")
	best, bestScore := "", -1
	for template := range c.paths {
		parts := strings.Split(template, "/")
		if len(parts) != len(segments) {
			continue
		}
		score := 0
		for i, part := range parts {
			if part == segments[i] {
				score++
			} else if !strings.HasPrefix(part, "{") {
				score = -1
				break
			}
		}
		if score > bestScore {
			best, bestScore = template, score
		}
	}
	return best
}

func checkContract(t *testing.T, method, path string, response *httptest.ResponseRecorder) {
	t.Helper()
	c := loadContract(t)
	template := c.template(path)
	if template == "" {
		if response.Code != 404 {
			t.Errorf("%s is not documented", path)
		}
		return
	}
	if response.Code == 500 {
		return // tests simulate failures that are not part of the contract
	}
	operation, documented := c.paths[template][strings.ToLower(method)].(map[string]any)
	if !documented {
		t.Errorf("%s %s is not documented", method, template)
		return
	}
	status := strconv.Itoa(response.Code)
	answer, documented := operation["responses"].(map[string]any)[status].(map[string]any)
	if !documented {
		t.Errorf("%s %s: status %s is not documented", method, template, status)
		return
	}
	if response.Code == 204 {
		return
	}

	pointer := "#/paths/" + strings.NewReplacer("~", "~0", "/", "~1", "{", "%7B", "}", "%7D").Replace(template) +
		"/" + strings.ToLower(method) + "/responses/" + status
	if reference, shared := answer["$ref"].(string); shared {
		pointer = reference
	}
	schema, err := c.compiler.Compile(location + pointer + "/content/application~1json/schema")
	if err != nil {
		t.Fatal(err)
	}
	body, err := jsonschema.UnmarshalJSON(bytes.NewReader(response.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(body); err != nil {
		t.Errorf("%s %s: the answer breaks the contract: %v", method, template, err)
	}
}

// Every documented operation exists.
func TestDocumentedOperations(t *testing.T) {
	h := handler(t, fakeStore{}, nil)
	for template, operations := range loadContract(t).paths {
		path := strings.NewReplacer("{workspace}", "default", "{name}", "x", "{file}", "key.json").Replace(template)
		for method := range operations {
			if method == "parameters" {
				continue
			}
			if !exists(h, strings.ToUpper(method), path) {
				t.Errorf("%s %s does not exist", method, path)
			}
		}
	}
}

func exists(h http.Handler, method, path string) (found bool) {
	// The store of this test implements few methods. A panic means that the
	// request went past the routing.
	defer func() { found = recover() != nil || found }()
	request := httptest.NewRequest(method, path, strings.NewReader(`{"name":"x"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	h.ServeHTTP(response, request)
	// The errors of the API are in JSON, unlike the ones of the routing.
	unrouted := response.Code == http.StatusNotFound && strings.Contains(response.Header().Get("Content-Type"), "text/plain")
	return !unrouted && response.Code != http.StatusMethodNotAllowed
}

// Generated clients need one name for each operation.
func TestOperationNamesAreUnique(t *testing.T) {
	var document struct {
		Paths map[string]map[string]yaml.Node
	}
	if err := yaml.Unmarshal(api.OpenAPI, &document); err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for path, operations := range document.Paths {
		for method, node := range operations {
			if method == "parameters" {
				continue
			}
			var operation struct {
				ID string `yaml:"operationId"`
			}
			if err := node.Decode(&operation); err != nil {
				t.Fatal(err)
			}
			if previous, found := seen[operation.ID]; found || operation.ID == "" {
				t.Errorf("%s %s: the name %q is missing or used by %s", method, path, operation.ID, previous)
			}
			seen[operation.ID] = method + " " + path
		}
	}
}

// Clients read the same fields as they write.
func TestEntitiesHaveEveryField(t *testing.T) {
	type schema struct {
		Properties map[string]any
	}
	var document struct {
		Components struct{ Schemas map[string]schema }
	}
	if err := yaml.Unmarshal(api.OpenAPI, &document); err != nil {
		t.Fatal(err)
	}
	for _, entity := range []string{"Consumer", "Key", "Plugin", "Route", "Service", "Upstream"} {
		content, err := api.Schemas.ReadFile("schemas/" + strings.ToLower(entity) + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var written schema
		if err := json.Unmarshal(content, &written); err != nil {
			t.Fatal(err)
		}
		for field := range written.Properties {
			if _, found := document.Components.Schemas[entity].Properties[field]; !found {
				t.Errorf("%s: %s is missing in api/openapi.yaml", entity, field)
			}
		}
	}
}
