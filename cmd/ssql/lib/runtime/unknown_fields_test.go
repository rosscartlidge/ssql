package runtime

import (
	"fmt"
	"slices"
	"testing"

	"github.com/rosscartlidge/ssql/v4"
)

func TestUnknownExprFields(t *testing.T) {
	fields := []string{"name", "wage", "items.qty"}
	for _, c := range []struct {
		expr     string
		declared []string
		want     []string
	}{
		{"wage * 2", nil, nil},
		{"top_earner_wage - avg_wage", nil, []string{"top_earner_wage", "avg_wage"}},
		{"wage * k", []string{"k"}, nil},
		{"upper(name) + string(len(name))", nil, nil},
		{"nope ?? 0", nil, nil}, // handles a missing field itself, as at the first record
		{`has("nope") ? 1 : 0`, nil, nil},
		{"let x = wage; x * 2", nil, nil},
		{"let x = nope; x * 2", nil, []string{"nope"}},
		{"sum(items.qty)", nil, nil},
	} {
		got, err := UnknownExprFields(c.expr, fields, c.declared)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %v, want %v", c.expr, got, err, c.want)
		}
	}
}

// TestLetIsNotAField: the first-record check refused a let binding's own
// name as an unknown field until 2026-11-29.
func TestLetIsNotAField(t *testing.T) {
	eval, err := CompileExpr("let x = wage; x * 2")
	if err != nil {
		t.Fatal(err)
	}
	r := ssql.MakeMutableRecord().Int("wage", 21).Freeze()
	v, err := eval(r)
	if err != nil || fmt.Sprint(v) != "42" {
		t.Errorf("got %v (%T) %v, want 42", v, v, err)
	}
}
