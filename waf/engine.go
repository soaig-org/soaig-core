// Package waf inspects requests with the OWASP Core Rule Set, for the plugin of the
// gateway that has the same name.
package waf

import (
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	coreruleset "github.com/corazawaf/coraza-coreruleset/v4"
	"github.com/corazawaf/coraza/v3"
	"github.com/corazawaf/coraza/v3/experimental/plugins/plugintypes"
	"github.com/corazawaf/coraza/v3/types"
	"github.com/corazawaf/coraza/v3/types/variables"
)

//go:embed rules.conf
var directives string

// Rules that match without finding anything: the one that makes the body readable,
// and the ones that add up the score.
const (
	bodyVariableRule = 901340
	firstScoringRule = 949000
)

// A client chooses the names of its fields, and how many of them match.
const (
	maxFields      = 5
	maxFieldLength = 100
)

// Settings are the choices of a route.
type Settings struct {
	ParanoiaLevel int         `json:"paranoia_level"`
	Threshold     int         `json:"threshold"`
	Exceptions    []Exception `json:"exceptions"`
	// Timeout is how long the gateway waits for the verdict, in milliseconds.
	Timeout int `json:"timeout"`
}

// Exception turns a rule off, or only for a field such as "ARGS:comment". A "*" in
// the field stands for any text.
type Exception struct {
	Rule  int    `json:"rule"`
	Field string `json:"field"`
}

// Verdict is the result of an inspection.
type Verdict struct {
	// Status to answer, or 0 when the request may pass.
	Status int `json:"status"`
	Score  int `json:"score"`
	// Incomplete tells that the body has more values than the engine reads.
	Incomplete bool    `json:"incomplete"`
	Rules      []Match `json:"rules"`
}

// Match is a rule that found something. It never holds the text that it found, which
// may be a secret.
type Match struct {
	ID      int      `json:"id"`
	Message string   `json:"message"`
	Fields  []string `json:"fields"`
}

// transaction adds what the public interface of Coraza leaves out: settings and
// exceptions for a single request, without compiling the rules again.
type transaction interface {
	types.Transaction
	plugintypes.TransactionState
	RemoveRuleByID(id int)
	RemoveRuleTargetByID(id int, variable variables.RuleVariable, key string, pattern *regexp.Regexp)
}

// Engine holds the compiled rules, which every request shares.
type Engine struct {
	rules coraza.WAF
}

// NewEngine compiles the rules.
func NewEngine() (*Engine, error) {
	config := coraza.NewWAFConfig().WithRootFS(coreruleset.FS).WithDirectives(directives)
	rules, err := coraza.NewWAF(config)
	if err != nil {
		return nil, fmt.Errorf("compile the rules: %w", err)
	}
	return &Engine{rules: rules}, nil
}

// Inspect evaluates the rules on a request.
func (e *Engine) Inspect(request *Request, settings Settings) (Verdict, error) {
	tx, ok := e.rules.NewTransaction().(transaction)
	if !ok {
		return Verdict{}, errors.New("this version of Coraza has no exception by request")
	}
	defer func() { _ = tx.Close() }()

	if err := configure(tx, settings); err != nil {
		return Verdict{}, err
	}
	interruption, err := evaluate(tx, request)
	if err != nil {
		return Verdict{}, err
	}
	verdict := Verdict{
		Score:      number(tx.Variables().TX().Get("blocking_inbound_anomaly_score")),
		Incomplete: tx.Variables().ArgumentsLimitReached().Get() == "1",
		Rules:      matches(tx.MatchedRules()),
	}
	if interruption != nil {
		verdict.Status = interruption.Status
	}
	return verdict, nil
}

func configure(tx transaction, settings Settings) error {
	tx.Variables().TX().Set("blocking_paranoia_level", []string{strconv.Itoa(settings.ParanoiaLevel)})
	tx.Variables().TX().Set("inbound_anomaly_score_threshold", []string{strconv.Itoa(settings.Threshold)})
	for _, exception := range settings.Exceptions {
		if exception.Field == "" {
			tx.RemoveRuleByID(exception.Rule)
			continue
		}
		name, key, _ := strings.Cut(exception.Field, ":")
		variable, err := variables.Parse(name)
		if err != nil {
			return fmt.Errorf("exception for %q: %w", exception.Field, err)
		}
		pattern, err := wildcard(key)
		if err != nil {
			return fmt.Errorf("exception for %q: %w", exception.Field, err)
		}
		tx.RemoveRuleTargetByID(exception.Rule, variable, key, pattern)
	}
	return nil
}

// wildcard returns nil for a key without "*": Coraza then compares it as it is.
func wildcard(key string) (*regexp.Regexp, error) {
	if !strings.Contains(key, "*") {
		return nil, nil
	}
	return regexp.Compile("(?is)^" + strings.ReplaceAll(regexp.QuoteMeta(key), `\*`, ".*") + "$")
}

func evaluate(tx transaction, request *Request) (*types.Interruption, error) {
	tx.ProcessURI(request.Target, request.Method, request.Protocol)
	for _, header := range request.Headers {
		tx.AddRequestHeader(header.Name, header.Value)
	}
	if interruption := tx.ProcessRequestHeaders(); interruption != nil {
		return interruption, nil
	}
	if interruption, _, err := tx.WriteRequestBody(request.Body); interruption != nil || err != nil {
		return interruption, err
	}
	return tx.ProcessRequestBody()
}

func matches(matched []types.MatchedRule) []Match {
	result := []Match{}
	for _, rule := range matched {
		// The rules that prepare the inspection have no message.
		if id := rule.Rule().ID(); rule.Message() == "" || id >= firstScoringRule || id == bodyVariableRule {
			continue
		}
		result = append(result, Match{ID: rule.Rule().ID(), Message: rule.Message(), Fields: fields(rule.MatchedDatas())})
	}
	return result
}

func fields(matched []types.MatchData) []string {
	result := []string{}
	for _, data := range matched {
		// A variable of the rules, not a part of the request.
		if data.Variable() == variables.TX || len(result) == maxFields {
			continue
		}
		field := data.Variable().Name()
		if data.Key() != "" {
			field += ":" + data.Key()
		}
		result = append(result, field[:min(len(field), maxFieldLength)])
	}
	return result
}

// number reads a counter of the rules, which is absent when a phase did not run.
func number(values []string) int {
	if len(values) == 0 {
		return 0
	}
	value, _ := strconv.Atoi(values[0])
	return value
}
