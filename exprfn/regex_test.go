package exprfn

import (
	"strings"
	"testing"
)

// TestCompileRegexCaches: a pattern is compiled once and reused, so a
// per-row caller (an -if-field pattern, a flag's pattern in a generated
// record program, replaceRegex) pays the compile once per distinct pattern;
// an invalid one is an error naming it.
func TestCompileRegexCaches(t *testing.T) {
	a, err := CompileRegex(`^x[0-9]+$`)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := CompileRegex(`^x[0-9]+$`)
	if a != b {
		t.Error("the second compile of one pattern was not the cached one")
	}
	if _, err := CompileRegex("(?!x)"); err == nil || !strings.Contains(err.Error(), `invalid regex "(?!x)"`) {
		t.Errorf("invalid pattern: got %v", err)
	}
}

// TestRegexMatchPanicsWithAnError: generated programs recover a panic into
// one Error line, and the panic value must be an error.
func TestRegexMatchPanicsWithAnError(t *testing.T) {
	defer func() {
		r := recover()
		if err, ok := r.(error); !ok || !strings.Contains(err.Error(), "invalid regex") {
			t.Errorf("recovered %v (%T), want an invalid-regex error", r, r)
		}
	}()
	RegexMatch("(", "x")
}
