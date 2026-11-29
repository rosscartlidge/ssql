package ssql

import (
	"slices"
	"testing"
)

func TestExprAggUnknownFields(t *testing.T) {
	fields := []string{"dept", "wage", "items.qty"}
	for _, c := range []struct {
		expr string
		want []string
	}{
		{"sum(wage) / count()", nil},
		{"avg(wage) + max(wage) - first(wage) + _count", nil},
		{"sum(nope) + sum(wage)", []string{"nope"}},
		{"sum(items.qty)", nil}, // a dotted column's head
		{"let w = sum(wage); w / count()", nil},
		{"sum(map(_records, #.wage))", nil},
	} {
		got, err := ExprAggUnknownFields(c.expr, fields)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %v %v, want %v", c.expr, got, err, c.want)
		}
	}
}

func TestFoldUnknownFields(t *testing.T) {
	fields := []string{"dept", "wage"}
	for _, c := range []struct {
		init, every, final string
		want               []string
	}{
		{"{s:0}", "{s: s + wage}", "s", nil},
		{"{a:0, b:1}", "{a: b, b: a + b}", "b", nil},
		{"{s:0}", "{s: s + nope}", "s", []string{"nope"}},
		{"{s:0}", "{s: s + wage}", "wage", []string{"wage"}}, // FINAL sees the state alone
		{"{s:0}", "{s: s + wage}", "t", []string{"t"}},
	} {
		got, err := FoldUnknownFields(c.init, c.every, c.final, fields)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s %s %s: %v %v, want %v", c.init, c.every, c.final, got, err, c.want)
		}
	}
	if _, err := FoldUnknownFields("[1]", "{s: 1}", "s", fields); err == nil {
		t.Error("an INIT that is not an object passed")
	}
}
