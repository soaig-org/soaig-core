package waf_test

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/soaig-org/soaig-core/waf"
)

var (
	engine   *waf.Engine
	defaults = waf.Settings{ParanoiaLevel: 1, Threshold: 5}
)

func TestMain(m *testing.M) {
	var err error
	if engine, err = waf.NewEngine(); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

func request(method, target, contentType, body string) *waf.Request {
	headers := []waf.Header{{Name: "host", Value: "api.test"}, {Name: "user-agent", Value: "test"}, {Name: "accept", Value: "*/*"}}
	if body != "" {
		headers = append(headers, waf.Header{Name: "content-type", Value: contentType}, waf.Header{Name: "content-length", Value: fmt.Sprint(len(body))})
	}
	return &waf.Request{Method: method, Target: target, Protocol: "HTTP/1.1", Headers: headers, Body: []byte(body)}
}

func inspect(t *testing.T, request *waf.Request, settings waf.Settings) waf.Verdict {
	t.Helper()
	verdict, err := engine.Inspect(request, settings)
	if err != nil {
		t.Fatal(err)
	}
	return verdict
}

func TestInspect(t *testing.T) {
	const json = "application/json"
	for name, test := range map[string]struct {
		request *waf.Request
		status  int
		rule    int
	}{
		"harmless":            {request("GET", "/orders/42?sort=name", "", ""), 0, 0},
		"JSON":                {request("PATCH", "/orders/42", json, `{"name":"Marie","quantity":2}`), 0, 0},
		"dialect of JSON":     {request("PATCH", "/orders/42", "application/merge-patch+json", `{"quantity":2}`), 0, 0},
		"DELETE":              {request("DELETE", "/orders/42", "", ""), 0, 0},
		"SQL in the query":    {request("GET", "/orders?id=1%27%20OR%20%271%27=%271", "", ""), 403, 942100},
		"SQL in JSON":         {request("POST", "/orders", json, `{"a":[{"b":"1' OR '1'='1"}]}`), 403, 942100},
		"SQL in the dialects": {request("POST", "/orders", "application/vnd.api+json", `{"a":"1' OR '1'='1"}`), 403, 942100},
		"script":              {request("POST", "/orders", json, `{"note":"<script>alert(1)</script>"}`), 403, 941100},
		"XML":                 {request("POST", "/orders", "text/xml", `<a><b>1' OR '1'='1</b></a>`), 403, 942100},
		"path":                {request("GET", "/files?name=../../etc/passwd", "", ""), 403, 930120},
		"command":             {request("POST", "/", "application/x-www-form-urlencoded", "a=;cat%20/etc/passwd"), 403, 930120},
		"JSON not finished":   {request("POST", "/orders", json, `{"a":`), 400, 200002},
		"unknown type":        {request("POST", "/orders", "application/octet-stream", "abc"), 403, 920420},
	} {
		t.Run(name, func(t *testing.T) {
			verdict := inspect(t, test.request, defaults)
			found := slices.ContainsFunc(verdict.Rules, func(match waf.Match) bool { return match.ID == test.rule })
			if verdict.Status != test.status || found != (test.rule != 0) || verdict.Incomplete {
				t.Errorf("got %+v, want status %d and rule %d", verdict, test.status, test.rule)
			}
		})
	}
}

func TestSettings(t *testing.T) {
	attack := request("POST", "/orders", "application/json", `{"items":[{"note":"1' OR '1'='1"}]}`)
	field := "ARGS:json.items.0.note"
	verdict := inspect(t, attack, defaults)
	if verdict.Score != 5 || len(verdict.Rules) != 1 || !slices.Equal(verdict.Rules[0].Fields, []string{field}) {
		t.Fatalf("got %+v", verdict)
	}
	if verdict := inspect(t, attack, waf.Settings{ParanoiaLevel: 1, Threshold: 6}); verdict.Status != 0 || verdict.Score != 5 {
		t.Errorf("under the threshold: got %+v", verdict)
	}
	if verdict := inspect(t, attack, waf.Settings{ParanoiaLevel: 2, Threshold: 5}); len(verdict.Rules) < 2 {
		t.Errorf("a higher level finds more: got %+v", verdict)
	}
	for exception, status := range map[waf.Exception]int{
		{Rule: 942100}:                                   0,
		{Rule: 942100, Field: field}:                     0,
		{Rule: 942100, Field: "ARGS:json.items.*.note"}:  0,
		{Rule: 942100, Field: "ARGS"}:                    0,
		{Rule: 942100, Field: "ARGS:json.items.*.title"}: 403,
		{Rule: 942100, Field: "ARGS:json.items.0.no"}:    403,
		{Rule: 941100}:                                   403,
	} {
		settings := waf.Settings{ParanoiaLevel: 1, Threshold: 5, Exceptions: []waf.Exception{exception}}
		if verdict := inspect(t, attack, settings); verdict.Status != status {
			t.Errorf("%+v: got %+v, want %d", exception, verdict, status)
		}
	}
	// The exceptions of a request are not the ones of the next.
	if verdict := inspect(t, attack, defaults); verdict.Status != 403 {
		t.Errorf("got %+v", verdict)
	}
	for _, field := range []string{"NOTHING:a", ":*"} {
		settings := waf.Settings{ParanoiaLevel: 1, Threshold: 5, Exceptions: []waf.Exception{{Rule: 942100, Field: field}}}
		if _, err := engine.Inspect(attack, settings); err == nil {
			t.Errorf("%q is not a field", field)
		}
	}
}

func TestRules(t *testing.T) {
	const jsonType = "application/json"
	order := request("POST", "/legacy/orders?coupon=FREE-2024", jsonType, `{"items":[{"note":"call Ada"},{"note":"wire money"}]}`)
	for name, test := range map[string]struct {
		request *waf.Request
		rule    waf.Rule
		fields  []string
	}{
		"every parameter": {order, waf.Rule{Field: "ARGS", Pattern: "^FREE-"}, []string{"ARGS:coupon"}},
		"one parameter":   {order, waf.Rule{Field: "ARGS:coupon", Pattern: "^FREE-"}, []string{"ARGS:coupon"}},
		"some parameters": {order, waf.Rule{Field: "ARGS:json.items.*.note", Pattern: "(?i)WIRE"}, []string{"ARGS:json.items.1.note"}},
		"header":          {order, waf.Rule{Field: "REQUEST_HEADERS:Content-Type", Pattern: "json"}, []string{"REQUEST_HEADERS:content-type"}},
		"path":            {order, waf.Rule{Field: "REQUEST_FILENAME", Pattern: "^/legacy/"}, []string{"REQUEST_FILENAME"}},
		"XML attribute":   {request("POST", "/", "text/xml", `<a b="wire"/>`), waf.Rule{Field: "XML", Pattern: "wire"}, []string{"XML://@*"}},
		"other field":     {order, waf.Rule{Field: "ARGS:note", Pattern: "wire"}, nil},
		"other value":     {order, waf.Rule{Field: "ARGS", Pattern: "nothing"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			test.rule.Name, test.rule.Score = "mine", 5
			verdict := inspect(t, test.request, waf.Settings{ParanoiaLevel: 1, Threshold: 5, Rules: []waf.Rule{test.rule}})
			if test.fields == nil {
				if verdict.Status != 0 || len(verdict.Rules) != 0 {
					t.Errorf("got %+v", verdict)
				}
				return
			}
			if verdict.Status != 403 || verdict.Score != 5 || len(verdict.Rules) != 1 ||
				verdict.Rules[0].Name != "mine" || !slices.Equal(verdict.Rules[0].Fields, test.fields) {
				t.Errorf("got %+v, want the fields %v", verdict, test.fields)
			}
		})
	}
}

func TestRulesAddTheirScore(t *testing.T) {
	coupon := waf.Rule{Name: "coupon", Field: "ARGS:coupon", Pattern: "^FREE", Score: 2}
	note := waf.Rule{Name: "note", Field: "ARGS:note", Pattern: "wire", Score: 3}
	settings := waf.Settings{ParanoiaLevel: 1, Threshold: 5, Rules: []waf.Rule{coupon, note}}
	for target, want := range map[string]waf.Verdict{
		"/?coupon=FREE":                             {Score: 2},
		"/?coupon=FREE&note=wire":                   {Score: 5, Status: 403},
		"/?coupon=FREE&id=1%27%20OR%20%271%27=%271": {Score: 7, Status: 403},
		"/?coupon=paid&note=call":                   {},
	} {
		if verdict := inspect(t, request("GET", target, "", ""), settings); verdict.Score != want.Score || verdict.Status != want.Status {
			t.Errorf("%s: got %+v", target, verdict)
		}
	}
	// What cannot be read stays so.
	if verdict := inspect(t, request("POST", "/?coupon=FREE&note=wire", "application/json", `{"a":`), settings); verdict.Status != 400 {
		t.Errorf("got %+v", verdict)
	}
	for _, rule := range []waf.Rule{{Field: "NOTHING", Pattern: "a"}, {Field: "ARGS", Pattern: "("}, {Field: "ARGS", Pattern: `\pL{0,999}`}} {
		if _, err := engine.Inspect(request("GET", "/", "", ""), waf.Settings{Rules: []waf.Rule{rule}}); err == nil {
			t.Errorf("%+v is not a rule", rule)
		}
	}
}

// The engine is shared: expensive rules must not keep it for themselves.
func TestRulesStopWhenTheyTakeTooLong(t *testing.T) {
	rules := make([]waf.Rule, 50)
	for i := range rules {
		rules[i] = waf.Rule{Name: "slow", Field: "ARGS", Pattern: fmt.Sprintf(`\pL{0,240}%d$`, i), Score: 1}
	}
	slow := request("POST", "/", "application/json", `{"a":"`+strings.Repeat("a", 100_000)+`"}`)
	started := time.Now()
	_, err := engine.Inspect(slow, waf.Settings{ParanoiaLevel: 1, Threshold: 5, Rules: rules})
	if err == nil || !strings.Contains(err.Error(), "take more than") {
		t.Errorf("got %v after %s", err, time.Since(started))
	}
}

// More patterns than the engine keeps.
func TestManyPatterns(t *testing.T) {
	for i := range 600 {
		rule := waf.Rule{Name: "mine", Field: "ARGS:a", Pattern: fmt.Sprintf("^%d$", i), Score: 5}
		settings := waf.Settings{ParanoiaLevel: 1, Threshold: 5, Rules: []waf.Rule{rule}}
		if verdict := inspect(t, request("GET", fmt.Sprintf("/?a=%d", i), "", ""), settings); verdict.Status != 403 {
			t.Fatalf("pattern %d: got %+v", i, verdict)
		}
	}
}

// A field that the schema of the plugin accepts must not make the inspections fail.
func TestSchemaFields(t *testing.T) {
	schema, err := os.ReadFile("../plugins/waf/schema.json")
	if err != nil {
		t.Fatal(err)
	}
	names := regexp.MustCompile(`"\^\(([A-Z_|]+)\)`).FindAllSubmatch(schema, -1)
	if len(names) != 2 || !bytes.Equal(names[0][1], names[1][1]) {
		t.Fatalf("the exceptions and the rules accept other fields: %s", names)
	}
	for _, name := range strings.Split(string(names[0][1]), "|") {
		settings := waf.Settings{
			ParanoiaLevel: 1, Threshold: 5, Exceptions: []waf.Exception{{Rule: 942100, Field: name + ":a"}},
			Rules: []waf.Rule{{Name: "any", Field: name + ":a", Pattern: "a"}},
		}
		if _, err := engine.Inspect(request("GET", "/", "", ""), settings); err != nil {
			t.Error(err)
		}
	}
}

func TestLimits(t *testing.T) {
	values := "[" + strings.Repeat("1,", 1000) + "1]"
	if verdict := inspect(t, request("POST", "/", "application/json", values), defaults); verdict.Status != 0 || !verdict.Incomplete {
		t.Errorf("too many values: got %+v", verdict)
	}
	name := strings.Repeat("n", 500)
	verdict := inspect(t, request("GET", "/?"+name+"=1%27%20OR%20%271%27=%271", "", ""), defaults)
	if len(verdict.Rules) == 0 || len(verdict.Rules[0].Fields[0]) != 100 {
		t.Errorf("long name: got %+v", verdict)
	}
	if verdict := inspect(t, request("POST", "/", "application/json", strings.Repeat("a", 1<<20+1)), defaults); verdict.Status != 413 {
		t.Errorf("body over the limit: got %d", verdict.Status)
	}
}

// The logs must not repeat what the client sent.
func TestVerdictHoldsNoValue(t *testing.T) {
	verdict := inspect(t, request("GET", "/?password=hunter2%27%20OR%20%271%27=%271", "", ""), defaults)
	if text := fmt.Sprintf("%+v", verdict); len(verdict.Rules) == 0 || strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
}

func BenchmarkInspect(b *testing.B) {
	for name, request := range map[string]*waf.Request{
		"GET":       request("GET", "/orders/42?page=2&sort=name", "", ""),
		"1 KB JSON": request("POST", "/orders", "application/json", "["+strings.Repeat(`{"id":42,"name":"Marie Dupont","note":"before noon"},`, 19)+"{}]"),
	} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, err := engine.Inspect(request, defaults); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
