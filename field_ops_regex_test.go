package ssql

import (
	"strings"
	"testing"
)

// TestRegexOperandMustCompile: a regex condition whose pattern does not
// compile is an error naming the pattern, for a literal (LiteralOp) and for
// a row's pattern (FieldOpValues), never "no match" (until 2026-12-25 it
// was false, so `where -if ip regex '^(?!10)'` printed nothing, exit 0).
func TestRegexOperandMustCompile(t *testing.T) {
	for _, p := range []string{"^(?!10)", "(", `\1`} {
		if _, err := LiteralOp("10.1.1.1", "regex", p); err == nil || !strings.Contains(err.Error(), "invalid regex") {
			t.Errorf("LiteralOp regex %q: got %v, want an invalid-regex error", p, err)
		}
		if _, err := FieldOpValues("10.1.1.1", "regex", p); err == nil || !strings.Contains(err.Error(), "invalid regex") {
			t.Errorf("FieldOpValues regex %q: got %v, want an invalid-regex error", p, err)
		}
	}
	// A good pattern still matches, from the cache the second time.
	for range 2 {
		if ok, err := LiteralOp("8.8.8.8", "regex", `^8\.`); !ok || err != nil {
			t.Errorf("good pattern: got %v, %v", ok, err)
		}
		if ok, err := LiteralOp("10.1.1.1", "regex", `^8\.`); ok || err != nil {
			t.Errorf("good pattern, no match: got %v, %v", ok, err)
		}
	}
	// contains takes its operand as text, not a pattern.
	if ok, err := LiteralOp("a(b", "contains", "("); !ok || err != nil {
		t.Errorf("contains (: got %v, %v", ok, err)
	}
}
