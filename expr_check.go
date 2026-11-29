package ssql

import (
	"fmt"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/conf"
	"github.com/expr-lang/expr/parser"
)

// The checks below answer, from a header alone, what an expression's
// compile answers at its first row: the names it reads that the input
// lacks. Schema mode, `run -check` and a header-only input have no row, so
// until 2026-11-29 an unknown field in `group-by -expr` or a fold passed
// them and failed only once data arrived (DFC170; the FAQ marked such a
// pipeline "checked against your columns"). Each follows its own compile's
// scope; none compiles, because a compile needs the values' types and a
// header has names.

// exprUnknownNames walks a parsed expression and returns, once each in
// order, the names it reads that known does not answer: what the compile
// reports as `unknown name X`. A call's callee is a name too (an env
// function); a let binding's own name is known.
func exprUnknownNames(node ast.Node, known func(string) bool) []string {
	v := &unknownNameVisitor{known: known, bound: map[string]bool{}, seen: map[string]bool{}}
	ast.Walk(&node, v)
	var missing []string
	for _, name := range v.order {
		if !v.bound[name] {
			missing = append(missing, name)
		}
	}
	return missing
}

type unknownNameVisitor struct {
	known       func(string) bool
	bound, seen map[string]bool
	order       []string
}

func (v *unknownNameVisitor) Visit(node *ast.Node) {
	if d, ok := (*node).(*ast.VariableDeclaratorNode); ok {
		v.bound[d.Name] = true
	}
	name, ok := ExprFieldName(*node)
	if !ok || name == "$env" || v.seen[name] || v.known(name) {
		return
	}
	v.seen[name] = true
	v.order = append(v.order, name)
}

// HeaderHas is the name test the header checks use: a field, or the head
// of a dotted path among them (items, after `flatten items` made
// items.qty), which an expression reads as a map (SynthesizeDottedFields).
func HeaderHas(fields []string) func(string) bool {
	set := make(map[string]bool, len(fields))
	for _, f := range fields {
		set[f] = true
		if i := strings.IndexByte(f, '.'); i > 0 {
			set[f[:i]] = true
		}
	}
	return func(name string) bool { return set[name] }
}

// ExprAggUnknownFields is the names a `group-by -expr` aggregation reads
// that a header's fields lack: what ExprAgg's compile calls unknown at the
// first group, from the same env (the field arrays, _records, _count and
// the aggregate functions) and the same parse.
func ExprAggUnknownFields(expression string, fields []string) ([]string, error) {
	env, _ := buildAggBatchEnv(nil)
	cfg := conf.CreateNew()
	for _, op := range append([]expr.Option{expr.Env(env)}, ExprStandardOptions()...) {
		op(cfg)
	}
	tree, err := parser.ParseWithConfig(expression, cfg)
	if err != nil {
		return nil, fmt.Errorf("expression %q: %w", expression, err)
	}
	has := HeaderHas(fields)
	return exprUnknownNames(tree.Node, func(name string) bool {
		_, inEnv := env[name]
		return inEnv || isAggName(name) || has(name)
	}), nil
}

// FoldUnknownFields is the names a fold (`-stream-expr INIT EVERY FINAL`,
// group-by's and window's) reads that its scope lacks: EVERY sees the
// state INIT makes and the record's fields; FINAL sees the state alone, so
// a field there is unknown, as exec says at the first result.
func FoldUnknownFields(initExpr, everyExpr, finalExpr string, fields []string) ([]string, error) {
	state, err := newExprFold(initExpr, everyExpr, finalExpr).begin()
	if err != nil {
		return nil, err
	}
	inState := func(name string) bool { _, ok := state[name]; return ok }
	has := HeaderHas(fields)
	var missing []string
	for _, part := range []struct {
		src   string
		known func(string) bool
	}{
		{everyExpr, func(name string) bool { return inState(name) || has(name) }},
		{finalExpr, inState},
	} {
		if part.src == "" {
			continue
		}
		tree, err := parser.Parse(part.src)
		if err != nil {
			return nil, fmt.Errorf("expression %q: %w", part.src, err)
		}
		missing = append(missing, exprUnknownNames(tree.Node, part.known)...)
	}
	return dedupeNames(missing), nil
}

func dedupeNames(names []string) []string {
	seen := map[string]bool{}
	out := names[:0]
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}
