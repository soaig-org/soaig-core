package waf

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/corazawaf/coraza/v3/collection"
	"github.com/corazawaf/coraza/v3/types"
	"github.com/corazawaf/coraza/v3/types/variables"

	"github.com/soaig-org/soaig-core/internal/pattern"
)

// Rule is written by the administrator, beside the ones of OWASP. It matches when the
// pattern is found in one of the values of the field, and then adds its score.
type Rule struct {
	Name    string `json:"name"`
	Field   string `json:"field"`
	Pattern string `json:"pattern"`
	Score   int    `json:"score"`
}

// How long the rules of a route may take for one request. The engine is shared by all
// the workspaces, and many rules on a large body would keep it busy.
const rulesBudget = time.Second

// Enough for the rules of many routes, and a few tens of megabytes at worst.
const maxPatterns = 500

// The patterns come with each request, and compiling one takes longer than using it.
var patterns = cache{known: map[string]*regexp.Regexp{}}

type cache struct {
	mutex sync.RWMutex
	known map[string]*regexp.Regexp
}

func (c *cache) compile(text string) (*regexp.Regexp, error) {
	c.mutex.RLock()
	known, ok := c.known[text]
	c.mutex.RUnlock()
	if ok {
		return known, nil
	}
	expression, err := pattern.Compile(text)
	if err != nil {
		return nil, err
	}
	c.mutex.Lock()
	defer c.mutex.Unlock()
	if len(c.known) >= maxPatterns {
		// The ones in use come back with the next requests.
		clear(c.known)
	}
	c.known[text] = expression
	return expression, nil
}

// find returns the values of the request that match the rule.
func (r Rule) find(tx transaction) ([]types.MatchData, error) {
	expression, err := patterns.compile(r.Pattern)
	if err != nil {
		return nil, fmt.Errorf("rule %q: %w", r.Name, err)
	}
	values, err := valuesOf(tx, r.Field)
	if err != nil {
		return nil, fmt.Errorf("rule %q: %w", r.Name, err)
	}
	found := []types.MatchData{}
	for _, value := range values {
		if expression.MatchString(value.Value()) {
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
	keys, err := regexp.Compile("(?is)^" + strings.ReplaceAll(regexp.QuoteMeta(key), `\*`, ".*") + "$")
	return target{variable: variable, key: key, keys: keys}, err
}
