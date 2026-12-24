package runtime

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/ast"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/exprfn"
)

// The digests are exprfn's, so the VM, transpiled code and (by name)
// generate sql agree on one definition.
func hashSHA256(s string) string { return exprfn.SHA256(s) }
func hashSHA1(s string) string   { return exprfn.SHA1(s) }
func hashMD5(s string) string    { return exprfn.MD5(s) }

// replaceRegex replaces all matches of a regex pattern in a string. The
// pattern is compiled once (exprfn's cache; per call until 2026-12-25), and
// one that does not compile is an error naming it: it returned s unchanged,
// exit 0, until then.
func replaceRegex(s, pattern, replacement string) (string, error) {
	re, err := exprfn.CompileRegex(pattern)
	if err != nil {
		return "", fmt.Errorf("replaceRegex: %w", err)
	}
	return re.ReplaceAllString(s, replacement), nil
}

// CompileExprFilter compiles a boolean expression once and returns a filter function.
// The returned function can be used repeatedly on different records.
// This is much more efficient than compiling the expression for each record.
func CompileExprFilter(expression string) (func(ssql.Record) bool, error) {
	eval, err := CompileExpr(expression)
	if err != nil {
		return nil, err
	}
	return exprFilter(eval), nil
}

// exprFilter is the predicate view of an evaluator: false when the row has
// no value for the expression (IsAbsentValueError); any other evaluation
// error, and a non-boolean result, panic — the generated program fails as
// exec does. It returned false on EVERY error until 2026-10-13, so a
// record program's `where -if-expr 'date(x) > …'` silently dropped the
// rows whose x was not a date, where exec stopped with the error.
func exprFilter(eval func(ssql.Record) (any, error)) func(ssql.Record) bool {
	return func(r ssql.Record) bool {
		result, err := eval(r)
		if err != nil {
			if IsAbsentValueError(err) {
				return false
			}
			panic(fmt.Errorf("where -if-expr: evaluating expression: %w", err))
		}
		boolResult, ok := result.(bool)
		if !ok {
			panic(fmt.Errorf("where -if-expr: expression must return a boolean, got %T", result))
		}
		return boolResult
	}
}

// MustCompileExprFilter is like CompileExprFilter but panics on error.
// Use this in generated code to fail fast at program startup if expressions are invalid.
func MustCompileExprFilter(expression string) func(ssql.Record) bool {
	filter, err := CompileExprFilter(expression)
	if err != nil {
		panic(fmt.Sprintf("failed to compile expression %q: %v", expression, err))
	}
	return filter
}

// CompileExpr compiles an expression once and returns an evaluator function.
// The returned function can be used repeatedly on different records.
// The result can be any type (int, float, bool, string, etc.)
func CompileExpr(expression string) (func(ssql.Record) (any, error), error) {
	return compileExpr(expression, nil)
}

// HelperNames are the functions exprHelpers puts in every expression
// environment — for the `ssql functions` drift gate.
func HelperNames() []string {
	env := map[string]any{}
	exprHelpers(env, func(string) bool { return false }, func(string) (any, bool) { return nil, false })
	names := make([]string, 0, len(env))
	for n := range env {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// exprHelpers are the functions every expression environment carries.
func exprHelpers(env map[string]any, has func(string) bool, get func(string) (any, bool)) {
	env["has"] = has
	env["getOr"] = func(field string, defaultValue any) any {
		if val, exists := get(field); exists {
			return val
		}
		return defaultValue
	}
	env["sha256"] = hashSHA256
	env["bucket"] = bucketFn
	env["sha1"] = hashSHA1
	env["md5"] = hashMD5
	env["replaceRegex"] = replaceRegex
}

func compileExpr(expression string, params *paramBinding) (func(ssql.Record) (any, error), error) {
	// Compile the expression once with a sample environment for type inference
	sampleEnv := make(map[string]interface{})
	exprHelpers(sampleEnv, func(string) bool { return false }, func(string) (any, bool) { return nil, false })

	program, err := expr.Compile(expression, append([]expr.Option{
		expr.Env(sampleEnv),
		expr.AllowUndefinedVariables(),
	}, ssql.ExprStandardOptions()...)...)
	if err != nil {
		return nil, fmt.Errorf("compile expression: %w", err)
	}

	// Extract identifiers from the AST: the fields to validate on the first
	// record (skipped when the expression handles missing fields itself via
	// ??, has() or getOr()), and the fields whose nested values are opened
	// for the expression (DFC144 Level 1) — a JSONString the expression
	// never names is left as it is.
	handlesMissing := handlesMissingFields(expression)
	identifiers := extractIdentifiers(program.Node())
	params.markClosed(identifiers)

	// Return a closure that evaluates the compiled program on a record
	validated := false
	return func(record ssql.Record) (any, error) {
		// Build environment with all record fields
		env := make(map[string]interface{})
		for k, v := range record.All() {
			env[k] = v
		}
		// A nested value the expression names is the list or map it is,
		// not its text: len(tags) counts elements, tags[0] is the first,
		// addr.city reads the key, "go" in tags works (DFC144 Level 1).
		for _, id := range identifiers {
			if js, ok := env[id].(ssql.JSONString); ok {
				env[id] = ssql.ExprValue(js)
			}
		}
		// Columns named by a dotted path (items.qty after `flatten items`,
		// or a `-collect`ed addr.city) are reachable as items.qty: the
		// expression's `items` is a map of those columns when no field is
		// named items itself (DFC144 Level 2).
		ssql.SynthesizeDottedFields(env, identifiers)
		has := func(field string) bool {
			_, exists := ssql.Get[any](record, field)
			return exists
		}
		get := func(field string) (any, bool) {
			v, ok := ssql.Get[any](record, field)
			return ssql.ExprValue(v), ok
		}
		if err := params.apply(env, has, get); err != nil {
			return nil, err
		}

		// Add helper functions that close over the record
		exprHelpers(env, has, get)

		// On first record, check that expression identifiers exist as fields
		// or known functions. A declared parameter is known even when its
		// field is absent on this row.
		if !validated && !handlesMissing {
			validated = true
			if missing := missingIdentifiers(identifiers, func(id string) bool { _, ok := env[id]; return ok }, params.names()); len(missing) > 0 {
				return nil, fmt.Errorf("expression references unknown field(s): %s", strings.Join(missing, ", "))
			}
		}

		// Execute the pre-compiled program with this record's environment
		result, err := expr.Run(program, env)
		if err != nil {
			return nil, fmt.Errorf("execute expression: %w", err)
		}

		return result, nil
	}, nil
}

// handlesMissingFields reports whether an expression deals with an absent
// field itself (??, has(), getOr()), so no field it names is required.
func handlesMissingFields(expression string) bool {
	return strings.Contains(expression, "??") ||
		strings.Contains(expression, "has(") ||
		strings.Contains(expression, "getOr(")
}

// missingIdentifiers is the first-record check's rule: the identifiers
// present does not answer and no declared parameter names.
func missingIdentifiers(identifiers []string, present func(string) bool, declared []string) []string {
	var missing []string
	for _, id := range identifiers {
		if !present(id) && !slices.Contains(declared, id) {
			missing = append(missing, id)
		}
	}
	return missing
}

// UnknownExprFields is the first-record check made against a header (the
// fields' names) instead of a record: the fields expression reads that
// fields lacks, with the same identifiers, the same helpers and the same
// exceptions (declared parameters; an expression that handles a missing
// field itself). Schema mode, `run -check` and a header-only input have no
// first record, so until 2026-11-29 an unknown field in an expression
// passed them all (DFC170).
func UnknownExprFields(expression string, fields []string, declared []string) ([]string, error) {
	sampleEnv := make(map[string]interface{})
	exprHelpers(sampleEnv, func(string) bool { return false }, func(string) (any, bool) { return nil, false })
	program, err := expr.Compile(expression, append([]expr.Option{
		expr.Env(sampleEnv),
		expr.AllowUndefinedVariables(),
	}, ssql.ExprStandardOptions()...)...)
	if err != nil {
		return nil, fmt.Errorf("compile expression: %w", err)
	}
	if handlesMissingFields(expression) {
		return nil, nil
	}
	has := ssql.HeaderHas(fields)
	return missingIdentifiers(extractIdentifiers(program.Node()), func(id string) bool {
		_, helper := sampleEnv[id]
		return helper || has(id)
	}, declared), nil
}

// extractIdentifiers walks the AST and returns all identifier names.
func extractIdentifiers(node ast.Node) []string {
	var ids []string
	v := &identifierVisitor{ids: &ids, seen: make(map[string]bool), uses: map[string]int{}, calls: map[string]int{}, bound: map[string]bool{}}
	ast.Walk(&node, v)
	fields := ids[:0]
	for _, name := range ids {
		if v.uses[name] > v.calls[name] && !v.bound[name] {
			fields = append(fields, name)
		}
	}
	return fields
}

type identifierVisitor struct {
	ids  *[]string
	seen map[string]bool
	// uses counts identifier occurrences; calls counts those that were the
	// callee of a compile-time function (date(x)). Walk is post-order, so
	// the callee identifier is seen before its CallNode: a name is a field
	// reference only if it occurs somewhere OTHER than as such a callee —
	// `date(date)` references the field, `date(ts)` does not.
	uses  map[string]int
	calls map[string]int
	// bound is the names a let declares: `let x = wage; x * 2` reads wage,
	// not a field x (until 2026-11-29 exec refused it at the first record).
	bound map[string]bool
}

func (v *identifierVisitor) Visit(node *ast.Node) {
	if d, ok := (*node).(*ast.VariableDeclaratorNode); ok {
		v.bound[d.Name] = true
	}
	// A bare identifier, or the $env["name"] form ExprFieldShadowing
	// rewrites builtin-named fields (date, len, …) into — both are field
	// references to validate against the first record.
	if call, ok := (*node).(*ast.CallNode); ok {
		if name, ok := ssql.ExprFieldName(call.Callee); ok && (ssql.ExprCompiledFunctions[name] || ssql.ExprCheckedArithFunction(name)) {
			v.calls[name]++
		}
	}
	if name, ok := ssql.ExprFieldName(*node); ok && name != "$env" {
		if strings.HasPrefix(name, ssql.ExprFnAliasPrefix) {
			return // the alias ExprFieldShadowing gave a calendar-function call
		}
		v.uses[name]++
		if !v.seen[name] {
			v.seen[name] = true
			*v.ids = append(*v.ids, name)
		}
	}
}

// MustCompileExpr is like CompileExpr but panics on error.
// Use this in generated code to fail fast at program startup if expressions are invalid.
func MustCompileExpr(expression string) func(ssql.Record) (any, error) {
	eval, err := CompileExpr(expression)
	if err != nil {
		panic(fmt.Sprintf("failed to compile expression %q: %v", expression, err))
	}
	return eval
}
