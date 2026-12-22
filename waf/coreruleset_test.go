package waf_test

import (
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/corazawaf/coraza-coreruleset/v4/tests"
	"go.yaml.in/yaml/v3"

	"github.com/soaig-org/soaig-core/waf"
)

// Tests of the rules that give another result here, by file and number.
var differences = map[string]string{
	"911100-6":  "the routes choose the methods",
	"920120-41": "refused before, by 200003",
	"920121-7":  "refused before, by 200003",
	"920181-1":  "the test expects a server that corrects the headers",
	"920250-1":  "the check of UTF-8 is an option of the rules, left off",
	"920250-2":  "the same",
	"920250-3":  "the same",
	"920250-4":  "the same",
	"920360-1":  "the limits of the arguments are options of the rules, left off",
	"920370-1":  "the same",
	"920380-1":  "the same",
	"920390-1":  "the same",
	"920400-1":  "the limits of the files are options of the rules, left off",
	"920410-1":  "the same",
	"920420-19": "this type of JSON is allowed",
	"920430-5":  "nginx answers HTTP/0.9 itself",
	"920640-5":  "the test expects a server that corrects the headers",
	"921140-1":  "the test expects a server that refuses the request",
	"922120-1":  "refused before, by 200003",
	"949110-1":  "the score is not a rule that finds something",
	"949110-4":  "the same",
}

type ruleTests struct {
	Rule  int `yaml:"rule_id"`
	Tests []struct {
		ID     int `yaml:"test_id"`
		Stages []stage
	}
}

type stage struct {
	Input struct {
		Method, URI, Data, Version string
		Headers                    map[string]string
		EncodedRequest             string `yaml:"encoded_request"`
		Autocomplete               *bool  `yaml:"autocomplete_headers"`
	}
	Output struct {
		Log struct {
			Expected   []int `yaml:"expect_ids"`
			Unexpected []int `yaml:"no_expect_ids"`
		}
	}
}

// request builds what the tool of these tests would send.
func (s stage) request() *waf.Request {
	input := s.Input
	request := &waf.Request{Method: input.Method, Target: input.URI, Protocol: input.Version, Body: []byte(input.Data)}
	if request.Method == "" {
		request.Method = "GET"
	}
	if request.Target == "" {
		request.Target = "/"
	}
	if request.Protocol == "" {
		request.Protocol = "HTTP/1.1"
	}
	known := map[string]bool{}
	add := func(name, value string) {
		request.Headers = append(request.Headers, waf.Header{Name: name, Value: value})
		known[strings.ToLower(name)] = true
	}
	for name, value := range input.Headers {
		add(name, value)
	}
	if input.Autocomplete != nil && !*input.Autocomplete {
		return request
	}
	if input.Data != "" && !known["content-type"] {
		add("Content-Type", "application/x-www-form-urlencoded")
	}
	if (input.Data != "" || request.Method == "POST") && !known["content-length"] && !known["transfer-encoding"] {
		add("Content-Length", strconv.Itoa(len(input.Data)))
	}
	return request
}

// passes tells whether the rules find what the test expects.
func (s stage) passes(t *testing.T, engine *waf.Engine) bool {
	t.Helper()
	verdict, err := engine.Inspect(s.request(), waf.Settings{ParanoiaLevel: 4, Threshold: 10000})
	if err != nil {
		t.Fatal(err)
	}
	found := func(id int) bool {
		return slices.ContainsFunc(verdict.Rules, func(match waf.Match) bool { return match.ID == id })
	}
	missing := func(id int) bool { return !found(id) }
	return !slices.ContainsFunc(s.Output.Log.Expected, missing) && !slices.ContainsFunc(s.Output.Log.Unexpected, found)
}

// The thousands of attacks and of harmless requests published with the rules.
func TestCoreRuleSet(t *testing.T) {
	names, err := fs.Glob(tests.FS, "REQUEST-*/*.yaml")
	if err != nil || len(names) == 0 {
		t.Fatalf("no test found: %v", err)
	}
	for _, name := range names {
		rule := strings.TrimSuffix(path.Base(name), ".yaml")
		t.Run(rule, func(t *testing.T) {
			t.Parallel()
			text, err := fs.ReadFile(tests.FS, name)
			if err != nil {
				t.Fatal(err)
			}
			var file ruleTests
			if err := yaml.Unmarshal(text, &file); err != nil {
				t.Fatal(err)
			}
			for _, test := range file.Tests {
				id := rule + "-" + strconv.Itoa(test.ID)
				_, different := differences[id]
				for _, stage := range test.Stages {
					if stage.Input.EncodedRequest == "" && stage.passes(t, engine) == different {
						t.Errorf("test %s: passes = %v", id, !different)
					}
				}
			}
		})
	}
}
