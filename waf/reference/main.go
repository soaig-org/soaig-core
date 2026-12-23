// Command reference writes the requests of the tests of OWASP, one JSON object by line,
// with what they expect and the answer of Coraza. The tests of the engine compare
// themselves with it: Coraza is a second opinion, it is not in the gateway.
package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	coreruleset "github.com/corazawaf/coraza-coreruleset/v4"
	"github.com/corazawaf/coraza-coreruleset/v4/tests"
	"github.com/corazawaf/coraza/v3"
	"github.com/corazawaf/coraza/v3/types"
	"go.yaml.in/yaml/v3"
)

//go:embed rules.conf
var directives string

type ruleTests struct {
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

type header struct{ name, value string }

type request struct {
	method, target, protocol string
	headers                  []header
	body                     string
}

// result is a line. The message is what the plugin sends to the engine, with a
// character for each byte: some requests are not valid UTF-8.
type result struct {
	Name       string `json:"name"`
	Message    string `json:"message"`
	Expected   []int  `json:"expected"`
	Unexpected []int  `json:"unexpected"`
	Status     int    `json:"status"`
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "reference:", err)
		os.Exit(1)
	}
}

func run() error {
	engine, err := coraza.NewWAF(coraza.NewWAFConfig().WithRootFS(coreruleset.FS).WithDirectives(directives))
	if err != nil {
		return err
	}
	names, err := fs.Glob(tests.FS, "REQUEST-*/*.yaml")
	if err != nil {
		return err
	}
	output := json.NewEncoder(os.Stdout)
	for _, name := range names {
		text, err := fs.ReadFile(tests.FS, name)
		if err != nil {
			return err
		}
		var file ruleTests
		if err := yaml.Unmarshal(text, &file); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := file.write(output, engine, strings.TrimSuffix(path.Base(name), ".yaml")); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func (r ruleTests) write(output *json.Encoder, engine coraza.WAF, rule string) error {
	for _, test := range r.Tests {
		for _, stage := range test.Stages {
			// A request in one block tests how a server reads it, which nginx does here.
			if stage.Input.EncodedRequest != "" {
				continue
			}
			sent := stage.request()
			status, err := inspect(engine, sent)
			if err != nil {
				return err
			}
			expected := stage.Output.Log
			line := result{rule + "-" + strconv.Itoa(test.ID), sent.message(), expected.Expected, expected.Unexpected, status}
			if err := output.Encode(line); err != nil {
				return err
			}
		}
	}
	return nil
}

// request builds what the tool of these tests would send.
func (s stage) request() request {
	input := s.Input
	sent := request{
		method: orDefault(input.Method, "GET"), target: orDefault(input.URI, "/"),
		protocol: orDefault(input.Version, "HTTP/1.1"), body: input.Data,
	}
	known := map[string]string{}
	add := func(name, value string) {
		sent.headers = append(sent.headers, header{name, value})
		known[strings.ToLower(name)] = value
	}
	for _, name := range slices.Sorted(maps.Keys(input.Headers)) {
		add(name, input.Headers[name])
	}
	if strings.HasPrefix(strings.ToLower(known["content-type"]), "multipart/") {
		// Clients end these lines with CR and LF. YAML only keeps the second.
		sent.body = strings.ReplaceAll(strings.ReplaceAll(sent.body, "\r\n", "\n"), "\n", "\r\n")
	}
	if input.Autocomplete != nil && !*input.Autocomplete {
		return sent
	}
	_, typed := known["content-type"]
	_, sized := known["content-length"]
	_, chunked := known["transfer-encoding"]
	if sent.body != "" && !typed {
		add("Content-Type", "application/x-www-form-urlencoded")
	}
	if (sent.body != "" || sent.method == "POST") && !sized && !chunked {
		add("Content-Length", strconv.Itoa(len(sent.body)))
	}
	return sent
}

func orDefault(text, other string) string {
	if text == "" {
		return other
	}
	return text
}

func (r request) message() string {
	var text bytes.Buffer
	fmt.Fprintf(&text, "%s %s %s", r.method, r.target, r.protocol)
	for _, header := range r.headers {
		fmt.Fprintf(&text, "\n%s: %s", header.name, header.value)
	}
	text.WriteString("\n\n" + r.body)
	characters := make([]rune, text.Len())
	for i, char := range text.Bytes() {
		characters[i] = rune(char)
	}
	return string(characters)
}

// inspect gives the status that Coraza answers with the default settings of the plugin.
func inspect(engine coraza.WAF, sent request) (int, error) {
	tx := engine.NewTransaction()
	defer func() { _ = tx.Close() }()
	interruption, err := evaluate(tx, sent)
	if interruption == nil {
		return 0, err
	}
	return interruption.Status, err
}

func evaluate(tx types.Transaction, sent request) (*types.Interruption, error) {
	tx.ProcessURI(sent.target, sent.method, sent.protocol)
	for _, header := range sent.headers {
		tx.AddRequestHeader(header.name, header.value)
	}
	if interruption := tx.ProcessRequestHeaders(); interruption != nil {
		return interruption, nil
	}
	if interruption, _, err := tx.WriteRequestBody([]byte(sent.body)); interruption != nil || err != nil {
		return interruption, err
	}
	return tx.ProcessRequestBody()
}
