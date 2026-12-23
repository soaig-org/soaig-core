package pattern_test

import (
	"strings"
	"testing"

	"github.com/soaig-org/soaig-core/internal/pattern"
)

func TestCompile(t *testing.T) {
	for text, reason := range map[string]string{
		`(?i)sqlmap|nikto`: "",
		`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`: "",
		`a(?=b)`:                         "invalid or unsupported Perl syntax",
		`\pL{0,999}`:                     "too expensive",
		`^\pL+$`:                         "",
		`\pL{0,100}`:                     "ranges of characters",
		strings.Repeat(`\pL{0,999}`, 95): "too expensive",
	} {
		expression, err := pattern.Compile(text)
		if reason == "" && (err != nil || expression.String() != text) {
			t.Errorf("%s: got %v", text, err)
		}
		if reason != "" && (err == nil || !strings.Contains(err.Error(), reason)) {
			t.Errorf("%.20s: got %v, want %q", text, err, reason)
		}
	}
}
