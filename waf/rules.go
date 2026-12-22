package waf

import (
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/corazawaf/coraza/v3/collection"
	"github.com/corazawaf/coraza/v3/types"
	"github.com/corazawaf/coraza/v3/types/variables"
)

// Rule is written by the administrator, beside the ones of OWASP. It matches when the
// pattern is found in one of the values of the field, and then adds its score.
type Rule struct {
	Name    string `json:"name"`
	Field   string `json:"field"`
	Pattern string `json:"pattern"`
	Score   int    `json:"score"`
}

// The patterns come with each request, and compiling one takes longer than using it.
// They are only written by administrators, so there are few of them.
var patterns sync.Map

func compiled(pattern string) (*regexp.Regexp, error) {
	if known, ok := patterns.Load(pattern); ok {
		return known.(*regexp.Regexp), nil
	}
	expression, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	patterns.Store(pattern, expression)
	return expression, nil
}

// find returns the values of the request that match the rule.
func (r Rule) find(tx transaction) ([]types.MatchData, error) {
	pattern, err := compiled(r.Pattern)
	if err != nil {
		return nil, fmt.Errorf("rule %q: %w", r.Name, err)
	}
	values, err := valuesOf(tx, r.Field)
	if err != nil {
		return nil, fmt.Errorf("rule %q: %w", r.Name, err)
	}
	found := []types.MatchData{}
	for _, value := range values {
		if pattern.MatchString(value.Value()) {
			found = append(found, value)
		}
	}
	return found, nil
}

// valuesOf reads a field such as "ARGS", "ARGS:comment" or "ARGS:items.*.comment".
func valuesOf(tx transaction, field string) ([]types.MatchData, error) {
	target, err := parseField(field)
	if err != nil {
		return nil, err
	}
	values := tx.Collection(target.variable)
	keyed, ok := values.(collection.Keyed)
	switch {
	case target.key == "" || !ok:
		return values.FindAll(), nil
	case target.keys != nil:
		return keyed.FindRegex(target.keys), nil
	default:
		return keyed.FindString(target.key), nil
	}
}

// target is a part of the request. The expression is nil for a key without "*", which
// is compared as it is.
type target struct {
	variable variables.RuleVariable
	key      string
	keys     *regexp.Regexp
}

func parseField(field string) (target, error) {
	name, key, _ := strings.Cut(field, ":")
	variable, err := variables.Parse(name)
	if err != nil {
		return target{}, fmt.Errorf("field %q: %w", field, err)
	}
	if !strings.Contains(key, "*") {
		return target{variable: variable, key: key}, nil
	}
	keys, err := compiled("(?is)^" + strings.ReplaceAll(regexp.QuoteMeta(key), `\*`, ".*") + "$")
	return target{variable: variable, key: key, keys: keys}, err
}
