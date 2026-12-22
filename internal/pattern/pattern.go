// Package pattern compiles the regular expressions of a configuration, whose cost has
// to stay bounded: they run on texts chosen by clients.
package pattern

import (
	"fmt"
	"regexp"
	"regexp/syntax"
)

// MaxSize is the largest program of an expression, in instructions. The time of a
// search is at worst their number multiplied by the length of the text, and a few
// characters such as "{0,999}" are enough to make thousands of them.
const MaxSize = 500

// Compile refuses an expression that is not valid or that is too expensive.
func Compile(text string) (*regexp.Regexp, error) {
	tree, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		return nil, err
	}
	program, err := syntax.Compile(tree.Simplify())
	if err != nil {
		return nil, err
	}
	if size := len(program.Inst); size > MaxSize {
		return nil, fmt.Errorf("it is too expensive, %d steps instead of %d at most: shorten it or its repetitions", size, MaxSize)
	}
	return regexp.Compile(text)
}
