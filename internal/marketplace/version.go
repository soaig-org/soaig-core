package marketplace

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/mod/semver"
)

// ErrUnsupported is the reason of a refusal when the range itself is well written.
var ErrUnsupported = errors.New("unsupported version of Soaig")

// comparisons tells which results of semver.Compare each operator accepts. The longest
// operators come first.
var comparisons = []struct {
	operator string
	accepts  func(int) bool
}{
	{">=", func(c int) bool { return c >= 0 }},
	{"<=", func(c int) bool { return c <= 0 }},
	{">", func(c int) bool { return c > 0 }},
	{"<", func(c int) bool { return c < 0 }},
	{"=", func(c int) bool { return c == 0 }},
}

// Supports returns an error unless a version of Soaig is in a range such as
// ">=0.5.0 <1.0.0". A development version counts as the version that it prepares.
func Supports(allowed, soaig string) error {
	release, _, _ := strings.Cut(soaig, "-")
	conditions := strings.Fields(allowed)
	if len(conditions) == 0 {
		return errors.New("the versions of Soaig that it supports are not given")
	}
	for _, condition := range conditions {
		ok, err := meets("v"+release, condition)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: it works with %s, not %s", ErrUnsupported, allowed, soaig)
		}
	}
	return nil
}

func meets(version, condition string) (bool, error) {
	for _, c := range comparisons {
		if limit, ok := strings.CutPrefix(condition, c.operator); ok && semver.IsValid("v"+limit) {
			return c.accepts(semver.Compare(version, "v"+limit)), nil
		}
	}
	return false, fmt.Errorf("%q is not a condition on a version, such as >=0.5.0", condition)
}
