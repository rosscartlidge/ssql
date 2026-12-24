package commands

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib/runtime"
)

// RegisterUpdate registers the update subcommand
func RegisterUpdate(cmd *cf.CommandBuilder) *cf.CommandBuilder {
	// Order behavior (DFC123 §7): neither consumes nor destroys record order.
	lib.DeclareOrder("update", lib.OrderTransparent)

	sub := cmd.Subcommand("update").
		Description("Conditionally update record fields with new values").
		Example("ssql from users.csv | ssql update -if status eq pending -set status approved", "Update status from pending to approved").
		Example("ssql from sales.csv | ssql update -set-expr total 'price * qty'", "Calculate total using expression").
		Example("ssql from data.csv | ssql update -if age lt 18 -set category minor + -if age ge 18 -set category adult", "Categorize by age using if-else logic").
		Example("ssql from sales.csv | ssql update -if-expr 'total > 1000' -set-expr discount 'total * 0.1'", "Apply conditional discount").
		Example("ssql from users.csv | ssql update -set-expr email 'lower(trim(email))'", "Normalize email addresses").
		Example("ssql from data.csv | ssql update -set-expr tier 'revenue > 10000 ? \"gold\" : (revenue > 5000 ? \"silver\" : \"bronze\")'", "Multi-tier categorization").
		ClauseDescription("Clauses are evaluated in order using if-then-else logic.\nSeparators: +, -\nThe FIRST matching clause applies its updates, then processing stops (first-match-wins).\nThis is different from 'where' which uses OR logic - all clauses are evaluated.").
		Flag("-generate", "-g").
		Bool().
		Global().
		Help("Generate Go code instead of executing").
		Done().
		Flag("-if", "-i").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("operator").
		Completer(&cf.StaticCompleter{Options: []string{"eq", "ne", "gt", "ge", "lt", "le", "contains", "startswith", "endswith", "regex"}}).
		Done().
		Arg("value").
		FieldValuesFrom("", "field").
		Done().
		Accumulate().
		Local().
		Help("Condition to check: -if <field> <op> <value> (use +if to negate)").
		Done().
		Flag("-if-expr", "-x").
		Arg("expression").
		Expression().
		Completer(cf.NoCompleter{Hint: "<boolean-expression>"}).
		Done().
		Accumulate().
		Local().
		Help("Condition using boolean expression: -if-expr <expr> (use +if-expr to negate)").
		Done().
		Flag("-not").
		Bool().
		Local().
		Help("Negate this clause's conditions: the -set/-set-expr apply when NOT all of them hold").
		Done().
		Flag("-set", "-s").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("value").
		FieldValuesFrom("", "field").
		Done().
		Accumulate().
		Local().
		Help("Set field to literal value: -set <field> <value>").
		Done().
		Flag("-set-expr", "-e").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("expression").
		Expression().
		Completer(cf.NoCompleter{Hint: "<expression>"}).
		Done().
		Accumulate().
		Local().
		Help("Set field to expression result: -set-expr <field> <expression>").
		Done().
		Flag("-set-bucket", "-b").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("source").
		FieldsFromFlag("").
		Done().
		Arg("width").
		Completer(&cf.ChainCompleter{Completers: []cf.Completer{&cf.DurationCompleter{}, &cf.StaticCompleter{Options: ssql.CalendarUnits}}}).
		Done().
		Accumulate().
		Local().
		Help("Set field to the source timestamp snapped down to a width: -set-bucket <field> <source> <width> — a duration (1m, 5m, 1h: the same as -set-expr <field> 'bucket(<source>, \"<width>\")') or a calendar unit (day, week, month, quarter, year: date_trunc in the pipeline's zone)").
		Done()
	setMacroFlag(ifMacroFlag(setFieldFlag(ifFieldFlag(exprParamFlag(sub))))).
		Handler(func(ctx *cf.Context) error {
			// -set-macro / -if-macro become -set-expr / -if-expr with
			// -param-field bindings before anything reads the clauses (DFC152).
			if err := expandMacros(ctx); err != nil {
				return err
			}

			var generate bool

			if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = genVal.(bool)
			}

			// Check if generation is enabled (flag or env var)
			if shouldGenerate(generate) {
				return generateUpdateCode(ctx)
			}

			// Parse clauses - each clause has optional -if/-if-expr conditions and required -set/-set-expr operations
			type whereExprEval struct {
				eval    func(ssql.Record) (any, error)
				negated bool
			}
			type updateOp struct {
				field    string
				literal  string                         // For -set
				exprEval func(ssql.Record) (any, error) // For -set-expr (pre-compiled)
				isExpr   bool
				expr     string // the -set-expr text, which schema mode types statically
				source   string // For -set-field: the field copied (DFC135)
			}
			type updateClause struct {
				conditions     []Condition
				whereExprEvals []whereExprEval // For -if-expr / +if-expr (pre-compiled)
				not            bool            // -not: the sets apply when NOT all conditions hold
				updates        []updateOp
			}

			var clauses []updateClause
			var readFields []string // fields the clauses READ: validated against the first record
			var reads []string            // every field a clause reads, expressions included (createdHere)
			created := map[string]bool{} // the fields this update assigns
			var exprChecks []exprCheck    // every expression, checked against the header (checkExprFields)

			for _, clause := range ctx.Clauses {
				uc := updateClause{}
				if err := updateNotNeedsCondition(clause); err != nil {
					return err
				}
				uc.not = clauseNot(clause)

				// Parse -if conditions (validates operators)
				conditions, err := clauseConditions(clause)
				if err != nil {
					return err
				}
				uc.conditions = conditions

				// Parse and compile -if-expr / +if-expr conditions ONCE
				// (parseExprConds handles the negated map form — a plain
				// string type-assert silently dropped +if-expr entries),
				// with the clause's -param bindings in their environment.
				exprConds := parseExprConds(clause.Flags["-if-expr"])
				sets, err := clauseSets(clause)
				if err != nil {
					return err
				}
				exprSets := setExprsOf(sets)
				params, err := clauseExprParams(clause, exprConds, exprSets)
				if err != nil {
					return err
				}
				readFields = append(readFields, conditionFields(conditions)...)
				readFields = append(readFields, exprParamFieldNames(params)...)
				reads = append(reads, clauseReads(conditions, exprConds, sets, params)...)
				exprChecks = append(exprChecks, clauseExprChecks(exprConds, sets, params)...)
				for _, st := range sets {
					created[st.field] = true
				}
				for _, ec := range exprConds {
					eval, err := compileClauseExpr(ec.Expression, params)
					if err != nil {
						return fmt.Errorf("compiling where-expr %q: %w", ec.Expression, err)
					}
					uc.whereExprEvals = append(uc.whereExprEvals, whereExprEval{eval: eval, negated: ec.Negated})
				}

				// The assignments in the order written (clauseSets): a literal,
				// a copied field, or an expression compiled ONCE.
				for _, st := range sets {
					switch st.kind {
					case clauseSetLiteral:
						uc.updates = append(uc.updates, updateOp{field: st.field, literal: st.value})
					case clauseSetCopy:
						uc.updates = append(uc.updates, updateOp{field: st.field, source: st.source})
						readFields = append(readFields, st.source)
					case clauseSetExpr:
						eval, err := compileClauseExpr(st.expression, params)
						if err != nil {
							return fmt.Errorf("compiling expression %q: %w", st.expression, err)
						}
						uc.updates = append(uc.updates, updateOp{field: st.field, exprEval: eval, isExpr: true, expr: st.expression})
						if st.source != "" {
							// a bucket's column, checked against the header
							// like -set-field's: its expression found it
							// missing only at the first row, after schema
							// mode had answered (DFC170)
							readFields = append(readFields, st.source)
						}
					}
				}

				if len(uc.updates) > 0 {
					clauses = append(clauses, uc)
				}
			}

			if len(clauses) == 0 {
				return fmt.Errorf("no -set, -set-expr or -set-bucket operations specified")
			}

			// Read JSONL from stdin (with schema if present)
			schemaAndRecords := lib.ReadJSONLWithSchema(ctx.Stdin())
			records := schemaAndRecords.Records
			if sch := schemaAndRecords.Schema; sch != nil {
				if name := createdHere(reads, created, sch.HasFieldOrPath); name != "" {
					return updateCreatedHereError(name, sch.Fields)
				}
			}
			// Field names checked against the header up front (as where);
			// the first-record check below remains for headerless input.
			if err := validateFieldsSchema(schemaAndRecords.Schema, readFields, "update"); err != nil {
				return err
			}
			if err := checkExprFields(schemaAndRecords.Schema, "update", exprChecks); err != nil {
				return err
			}
			// A -set target that is a path into a nested value (addr.city)
			// would make a literal "addr.city" column that shadows the path
			// — refused; the object is rebuilt with -set-expr instead.
			var setTargets []string
			for _, clause := range clauses {
				for _, upd := range clause.updates {
					setTargets = append(setTargets, upd.field)
				}
			}
			if err := validateWriteTargets(schemaAndRecords.Schema, setTargets, "update", "set a key inside the object by rebuilding it, e.g. -set-expr addr '{...addr, city: \"NYC\"}', or use another name for a new column"); err != nil {
				return err
			}

			// Track schema from first record
			var schemaFields map[string]any // field -> sample value (for type inference)
			var isFirstRecord = true

			// Track which fields have already been warned about type coercion
			warnedFields := make(map[string]bool)

			// Track new fields and their types (determined from first assignment)

			// Collect all fields being set across all clauses
			allSetFields := make(map[string]bool)
			for _, clause := range clauses {
				for _, upd := range clause.updates {
					allSetFields[upd.field] = true
				}
			}

			// Build update filter with first-match-wins clause evaluation (using pre-compiled expressions)
			var evalErr error
			var recordNo int64 // input records seen, for the error
			updateFilter := ssql.Update(func(mut ssql.MutableRecord) ssql.MutableRecord {
				if evalErr != nil {
					return mut
				}
				recordNo++
				frozen := mut.Freeze()

				// On first record, capture the schema
				if isFirstRecord {
					schemaFields = maps.Collect(frozen.All())
					isFirstRecord = false
					if name := createdHere(reads, created, frozen.Has); name != "" {
						evalErr = updateCreatedHereError(name, slices.Sorted(maps.Keys(schemaFields)))
						return mut
					}
					// -if / -if-field / -set-field / -param-field name fields
					// that must exist; an unknown one is a typo, loud.
					if err := validateFields(frozen, readFields, "update"); err != nil {
						evalErr = err
						return mut
					}
				}

				// Evaluate clauses in order - first match wins
				clauseMatched := false
				for _, clause := range clauses {
					// Check all conditions in this clause (AND logic)
					allMatch := true
					for _, cond := range clause.conditions {
						ok, err := matchCondition(frozen, cond)
						if err != nil {
							evalErr = err // a literal not of the field's kind: wrong for the run
							return mut
						}
						if !ok {
							allMatch = false
							break
						}
					}

					// Check where-expr conditions
					if allMatch {
						for _, we := range clause.whereExprEvals {
							result, err := we.eval(frozen)
							if err != nil {
								var collision *runtime.ParamCollisionError
								var cast *ssql.CastError
								if errors.As(err, &collision) || errors.As(err, &cast) {
									evalErr = err // wrong for the run, not the row
									return mut
								}
								if !runtime.IsAbsentValueError(err) {
									evalErr = fmt.Errorf("evaluating -if-expr: %w", err) // the run's error, not the row's (it was printed and the row skipped)
									return mut
								}
								allMatch = false // no value on this row: not a match
								break
							}

							boolResult, ok := result.(bool)
							if !ok {
								fmt.Fprintf(ctx.Stderr(), "Where-expr must return boolean, got %T\n", result)
								allMatch = false
								break
							}

							if we.negated {
								boolResult = !boolResult
							}

							if !boolResult {
								allMatch = false
								break
							}
						}
					}

					// -not flips the whole clause's verdict.
					if clause.not {
						allMatch = !allMatch
					}

					// If clause matches (or has no conditions), apply updates and stop
					if allMatch {
						clauseMatched = true
						for _, upd := range clause.updates {
							var parsedValue any

							if upd.source != "" {
								mut = ssql.CopyField(mut, frozen, upd.field, upd.source)
								continue
							}
							// Check if this is an expression or a literal
							if upd.isExpr {
								// Evaluate using pre-compiled expression
								result, err := upd.exprEval(frozen)
								if runtime.IsAbsentValueError(err) {
									continue // no value: the field is left as it is (absent if new)
								}
								if err != nil {
									evalErr = fmt.Errorf("evaluating expression for field %q: %w", upd.field, err)
									return mut
								}
								parsedValue = result
							} else {
								// Parse as literal
								parsedValue = parseValue(upd.literal)
							}

							// Check if this is a new field (not in original schema)
							_, existsInSchema := schemaFields[upd.field]
							existingValue, existsInRecord := ssql.Get[any](frozen, upd.field)

							// A LITERAL written into a TEXT column is the token as
							// typed. It was parsed first (02134 → the int 2134) and
							// then coerced back to a string: `update -set zip 02134`
							// stored "2134" (DFC133). The column's type comes from
							// the header, else from the value being replaced.
							if !upd.isExpr {
								_, isText := existingValue.(string)
								if sch := schemaAndRecords.Schema; sch != nil && sch.HasField(upd.field) {
									isText = sch.Types[upd.field] == lib.TypeString
								}
								if isText {
									parsedValue = upd.literal
								}
							}

							if !existsInSchema {
								// New field
								mut = applyValueToRecord(mut, upd.field, parsedValue)
							} else {
								// Existing field - coerce to existing type if needed
								var coerced bool
								mut, coerced = ssql.IntoColumn(mut, upd.field, parsedValue, existingValue, existsInRecord)
								if coerced && !warnedFields[upd.field] {
									fmt.Fprintf(ctx.Stderr(), "Warning: field %q value coerced to match existing type (use 'ssql cast' for explicit type conversion)\n", upd.field)
									warnedFields[upd.field] = true
								}
							}
						}
						break // First match wins
					}
				}

				// A new field a clause did not set on this row stays ABSENT
				// (DFC124): until 2026-09-22 exec filled it with the type's
				// zero (false, 0, ""), which record codegen never did and the
				// SQL lane refuses as untranslatable, so exec was the odd lane.
				_ = clauseMatched

				return mut
			})

			// Apply update
			updated := updateFilter(records)

			// Update schema to include any new fields added by -set/-set-expr
			outputSchema := schemaAndRecords.Schema
			if outputSchema != nil {
				hasNewFields := false
				for field := range allSetFields {
					if !outputSchema.HasField(field) {
						hasNewFields = true
						break
					}
				}
				if hasNewFields {
					outputSchema = outputSchema.Clone()
					for _, clause := range clauses {
						for _, upd := range clause.updates {
							if !outputSchema.HasField(upd.field) {
								switch {
								case upd.source != "":
									// -set-field copies the source's value and its
									// type; the header said string (from the empty
									// literal) and a decimal came out as 9.5 for 9.50
									// (DFC163 §7).
									outputSchema.AddField(upd.field, copiedFieldType(schemaAndRecords.Schema, upd.source))
								case upd.isExpr:
									outputSchema.AddField(upd.field, lib.TypeString)
								default:
									outputSchema.AddField(upd.field, lib.InferTypeString(parseValue(upd.literal)))
								}
							}
						}
					}
				}
			}

			// Schema mode answers with the header exec has built so far, from
			// the parsed assignments (DFC170). Exec learns an expression's
			// type from the first row, which schema mode does not have: the
			// transpiler's type stands in (DFC170 §6), and "any" where it
			// refuses or the clauses disagree.
			if schemaMode() {
				if outputSchema != nil {
					outputSchema = outputSchema.Clone()
					exprTypes := map[string]string{}
					for _, clause := range clauses {
						for _, upd := range clause.updates {
							if !upd.isExpr {
								continue
							}
							t := exprStaticWireType(upd.expr, schemaAndRecords.Schema)
							if prev, seen := exprTypes[upd.field]; seen && prev != t {
								t = ""
							}
							exprTypes[upd.field] = t
						}
					}
					for f, t := range exprTypes {
						if t == "" {
							t = "any"
						}
						outputSchema.AddField(f, t)
					}
				}
				return writeSchemaAnswer(ctx, outputSchema)
			}

			// Expr-created fields were provisionally labeled string —
			// refine them from the first record's actual computed value
			// before the header goes out (a static "string" label lied
			// for numeric expressions; found by the DFC108 cut-point
			// equivalence gate). An existing field an expression writes
			// is refined too: inet(ip) or decimal(n) retypes its column,
			// and a header still saying string or int made the next stage
			// read it as the old type (sort ip sorted as text; DFC162).
			// Pull-peek keeps streaming intact.
			if outputSchema != nil {
				var exprFields []string
				for _, clause := range clauses {
					for _, upd := range clause.updates {
						if upd.isExpr {
							exprFields = append(exprFields, upd.field)
						}
					}
				}
				if len(exprFields) > 0 {
					if outputSchema == schemaAndRecords.Schema {
						outputSchema = outputSchema.Clone()
					}
					next, stop := iter.Pull(updated)
					first, ok := next()
					if ok {
						for _, f := range exprFields {
							if v, exists := ssql.Get[any](first, f); exists {
								outputSchema.AddField(f, lib.InferTypeString(v))
							}
						}
					} else {
						// No rows to type them from (a header-only source,
						// a range of 0): the expression's static type, as
						// schema mode gives it, not the provisional string.
						for _, clause := range clauses {
							for _, upd := range clause.updates {
								if upd.isExpr {
									if t := exprStaticWireType(upd.expr, schemaAndRecords.Schema); t != "" {
										outputSchema.AddField(upd.field, t)
									}
								}
							}
						}
					}
					updated = func(yield func(ssql.Record) bool) {
						defer stop()
						if ok && !yield(first) {
							return
						}
						for {
							r, more := next()
							if !more {
								return
							}
							if !yield(r) {
								return
							}
						}
					}
				}
			}

			// The stream ends at the record whose expression failed: the
			// records after it used to pass through WITHOUT the field, so
			// a null date on row 7 left rows 8.. blank and the Error line
			// scrolled off above a full table (exit 1 all along). The
			// error names the record.
			updated = stopOnError(updated, &evalErr)

			// Write output as JSONL (preserving schema if present)
			if err := lib.WriteJSONLWithSchema(ctx.Stdout(), outputSchema, updated); err != nil {
				return fmt.Errorf("writing output: %w", err)
			}

			if evalErr != nil {
				return fmt.Errorf("record %d: %w", recordNo, evalErr)
			}

			return nil
		}).
		Done()
	return cmd
}

// generateUpdateCode generates Go code for the update command with conditional clauses
// planNotes surfaces planning decisions (e.g. why typed mode fell back to
// this record path) under `generate go -explain`.
func generateUpdateCode(ctx *cf.Context, planNotes ...string) error {
	// Read all previous code fragments from stdin
	fragments, err := lib.ReadAllCodeFragments()
	if err != nil {
		return fmt.Errorf("reading code fragments: %w", err)
	}

	// Pass through all previous fragments
	for _, frag := range fragments {
		if err := lib.WriteCodeFragment(frag); err != nil {
			return fmt.Errorf("writing previous fragment: %w", err)
		}
	}

	// Get input variable from last fragment (or default to "records")
	var inputVar string
	var prevSchema *lib.TypedSchema
	if len(fragments) > 0 {
		inputVar = fragments[len(fragments)-1].Var
		prevSchema = fragments[len(fragments)-1].OutputTypedSchema
	} else {
		inputVar = "records"
	}

	// Phase B fall-throughs: prevSchema==nil → Record-mode upstream;
	// handled==false → a shape even Tier V can't hold typed (new field
	// from an untranspilable expression, a -set-expr retyping a column)
	// — Tier R: execution continues into the record path below and the
	// planner inserts the Serial()+toRecord boundary.
	// Every field update reads — conditions, -if-field pairs, -set-field
	// sources — for the typed lane's nested-path test and the record
	// lane's runtime check.
	var names []string
	for _, clause := range ctx.Clauses {
		// Operators and regex patterns are refused before either lane
		// emits anything, as exec refuses them.
		conds, err := parseConditions(clause.Flags["-if"])
		if err != nil {
			return lib.WriteErrorAndExit(getCommandString(), err)
		}
		for _, c := range conds {
			names = append(names, c.Field)
		}
		if conds, err := parseFieldConditions(clause.Flags["-if-field"]); err == nil {
			for _, c := range conds {
				names = append(names, c.Field, c.Value)
			}
		}
		for _, sf := range parseSetFields(clause.Flags["-set-field"]) {
			names = append(names, sf.source)
		}
	}
	// A dotted path into a nested value in a condition or a -set-field
	// source has no typed form: record mode resolves it (DFC144 L2).
	if typedMode() && prevSchema != nil && nestedPathIn(prevSchema, names...) {
		prevSchema = nil
	}
	if typedMode() && prevSchema != nil {
		handled, reason, err := emitTypedUpdate(ctx, inputVar, prevSchema, fragments)
		if handled || err != nil {
			return err
		}
		planNotes = append(planNotes, fmt.Sprintf("record fallback (%s)", reason))
	}

	// Parse clauses - each clause has optional -match conditions and required -set/-set-expr operations
	type updateClause struct {
		conditions []Condition
		whereExprs []ExprCond  // For -if-expr / +if-expr expressions
		params     []ExprParam // -param bindings, in scope for every expression of the clause
		not        bool        // -not: the whole condition group negated
		updates    []struct {
			field  string
			value  string // the literal, the expression, or for isCopy the source field
			isExpr bool
			isCopy bool // -set-field (DFC135)
		}
	}

	var clauses []updateClause

	for _, clause := range ctx.Clauses {
		uc := updateClause{}
		if err := updateNotNeedsCondition(clause); err != nil {
			return lib.WriteErrorAndExit(getCommandString(), err)
		}
		uc.not = clauseNot(clause)

		// Parse -if conditions (validates operators)
		conditions, err := clauseConditions(clause)
		if err != nil {
			return err
		}
		uc.conditions = conditions

		// Parse -if-expr / +if-expr conditions. NB: this must NOT be gated on
		// -if also being present — `update -if-expr … -set …` with no -if
		// used to generate an UNCONDITIONAL update. parseExprConds also
		// handles the negated map form (previously dropped).
		uc.whereExprs = parseExprConds(clause.Flags["-if-expr"])

		// The assignments in the order written (clauseSets).
		sets, err := clauseSets(clause)
		if err != nil {
			return err
		}
		exprSets := setExprsOf(sets)
		for _, st := range sets {
			value := st.value
			switch st.kind {
			case clauseSetExpr:
				value = st.expression
			case clauseSetCopy:
				value = st.source
			}
			uc.updates = append(uc.updates, struct {
				field  string
				value  string
				isExpr bool
				isCopy bool
			}{st.field, value, st.kind == clauseSetExpr, st.kind == clauseSetCopy})
		}
		if uc.params, err = clauseExprParams(clause, uc.whereExprs, exprSets); err != nil {
			return lib.WriteErrorAndExit(getCommandString(), err)
		}

		if len(uc.updates) > 0 {
			clauses = append(clauses, uc)
		}
	}

	if len(clauses) == 0 {
		return fmt.Errorf("no -set, -set-expr or -set-bucket operations specified")
	}

	// Record mode: advisory column types from the upstream fragment let
	// expressions transpile to native GetOr/typed-setter code (Phase 4).
	var advisory map[string]string
	if len(fragments) > 0 {
		advisory = fragments[len(fragments)-1].AdvisoryTypes
	}
	// The output advisory: fields this update assigns either keep their
	// type (assignment type matches) or become uncertain (dropped). New
	// fields are conservatively NOT added — a conditional clause may leave
	// them absent on some rows.
	newAdvisory := make(map[string]string, len(advisory))
	for k, v := range advisory {
		newAdvisory[k] = v
	}
	noteAssign := func(field, goType string) {
		if old, ok := newAdvisory[field]; ok && old != goType {
			delete(newAdvisory, field)
		}
	}

	// Generate Update code with conditional clauses
	var codeBody strings.Builder
	var preCompileVars []string
	var extraImports []string // from native record expressions (math, strconv, exprfn, …)
	exprCounter := 0
	needsTime := false
	needsRuntime := false
	var codeParams []lib.CodeParam // -param bindings lifted to flags of the binary

	// Check if we need frozen (for reading in conditions or evaluating expressions)
	needsFrozen := false
	for _, clause := range clauses {
		// Need frozen if there are conditions or where-exprs
		if len(clause.conditions) > 0 || len(clause.whereExprs) > 0 {
			needsFrozen = true
			break
		}
		// Need frozen if there are expressions or field copies
		for _, upd := range clause.updates {
			if upd.isExpr || upd.isCopy || literalReadsRow(upd.field, upd.value, advisory) {
				needsFrozen = true
				break
			}
		}
		if needsFrozen {
			break
		}
	}

	if needsFrozen {
		codeBody.WriteString("\t\tfrozen := mut.Freeze()\n\n")
	}

	paramSeq := map[string]int{} // a name declared in several clauses gets a flag per clause
	// Generate clause evaluation (first-match-wins)
	for i, clause := range clauses {
		indent := "\t\t"
		numberStageParams(paramSeq, clause.params)
		codeParams = append(codeParams, exprParamsCodeParams(clause.params)...)
		paramVars := exprParamsGoVars(clause.params) // field params take the VM tier, where absence is uniform
		paramThunk := exprParamsGoThunk(clause.params)
		paramFields := exprParamsGoFields(clause.params)
		if exprParamsNeedSSQL(clause.params) {
			extraImports = append(extraImports, "github.com/rosscartlidge/ssql/v4")
		}

		// Generate condition check for this clause
		if len(clause.conditions) > 0 || len(clause.whereExprs) > 0 {
			if i == 0 {
				codeBody.WriteString(indent + "if ")
			} else {
				codeBody.WriteString(indent + "} else if ")
			}
			if clause.not {
				codeBody.WriteString("!(")
			}

			// Generate all conditions with AND logic
			condCount := 0
			for _, cond := range clause.conditions {
				if condCount > 0 {
					codeBody.WriteString(" && ")
				}
				if cond.FieldRHS {
					codeBody.WriteString(fieldCondRecordGo(cond, "frozen"))
					condCount++
					continue
				}
				condCode, condImports, condHoisted, cerr := generateConditionCode(cond.Field, cond.Operator, cond.Value, advisoryTypeOf(advisory, cond.Field))
				if cerr != nil {
					return lib.WriteErrorAndExit(getCommandString(),
						fmt.Errorf("update -if %s %s %s: %w", cond.Field, cond.Operator, cond.Value, cerr))
				}
				extraImports = append(extraImports, condImports...)
				preCompileVars = append(preCompileVars, condHoisted...)
				if cond.Negated {
					condCode = "!(" + condCode + ")"
				}
				codeBody.WriteString(condCode)
				condCount++
			}

			// Generate where-expr conditions: native GetOr predicate when
			// advisory types cover it (Phase 4), else the compiled-VM var.
			for _, we := range clause.whereExprs {
				if condCount > 0 {
					codeBody.WriteString(" && ")
				}
				var call string
				if advisory != nil {
					res, err := exprToGoRecordParams(we.Expression, advisory, "frozen", paramVars)
					if err != nil && exprIsLoud(err) && !isUnknownField(err) {
						return lib.WriteErrorAndExit(getCommandString(), err) // parameter/field collision
					}
					if err == nil && res.Type == exprGoBool && len(res.Hoisted) == 0 {
						call = res.Src
						extraImports = append(extraImports, res.Imports...)
						planNotes = append(planNotes, fmt.Sprintf("expr %q: native (record, advisory types)", we.Expression))
					}
				}
				if call == "" {
					planNotes = append(planNotes, fmt.Sprintf("expr %q: VM", we.Expression))
					needsRuntime = true
					exprCounter++
					varName := fmt.Sprintf("exprFilter%d", exprCounter)
					preCompileVars = append(preCompileVars, exprVMCompileDecl(varName, "MustCompileExprFilter", we.Expression, paramThunk, paramFields))
					call = varName + "(frozen)"
				}
				if we.Negated {
					call = "!(" + call + ")"
				}
				codeBody.WriteString(call)
				condCount++
			}
			if clause.not {
				codeBody.WriteString(")")
			}

			codeBody.WriteString(" {\n")
			indent = "\t\t\t"
		} else if i > 0 {
			// Default case (no conditions) - use else
			codeBody.WriteString("\t\t} else {\n")
			indent = "\t\t\t"
		}

		// Generate update statements
		for _, upd := range clause.updates {
			var stmt string

			if upd.isCopy {
				// -set-field: the shared primitive keeps the source's type and
				// its absence. The target's advisory type is the source's.
				codeBody.WriteString(fmt.Sprintf("%smut = ssql.CopyField(mut, frozen, %q, %q)\n", indent, upd.field, upd.value))
				noteAssign(upd.field, advisory[upd.value])
				continue
			}

			// Check if this is an expression
			if upd.isExpr {
				// Native record emission (Phase 4): the expression's result
				// type is known at codegen, so the whole eval + runtime
				// type-switch collapses to one typed setter. Native
				// expressions cannot eval-error at runtime (the walker's
				// subset is total — division by zero is +Inf).
				if advisory != nil {
					res, err := exprToGoRecordParams(upd.value, advisory, "frozen", paramVars)
					if err != nil && exprIsLoud(err) && !isUnknownField(err) {
						return lib.WriteErrorAndExit(getCommandString(), err) // parameter/field collision
					}
					// The typed setter for the result; a type without one takes
					// the VM path below (an int128, decimal or inet result had
					// no entry and emitted `mut.(…)`, which does not compile).
					// ssql:domain scalar
					setter := map[exprGoType]string{
						exprGoInt: "Int", exprGoFloat: "Float", exprGoString: "String", exprGoBool: "Bool", exprGoTime: "Time",
						exprGoInt128: "Int128", exprGoDecimal: "Decimal", exprGoInet: "Inet",
					}[res.Type]
					if err == nil && len(res.Hoisted) == 0 && setter != "" {
						stmt = fmt.Sprintf("%smut = mut.%s(%q, %s)", indent, setter, upd.field, res.Src)
						extraImports = append(extraImports, res.Imports...)
						planNotes = append(planNotes, fmt.Sprintf("expr %q: native (record, advisory types)", upd.value))
						noteAssign(upd.field, string(res.Type))
						codeBody.WriteString(stmt + "\n")
						continue
					}
				}
				planNotes = append(planNotes, fmt.Sprintf("expr %q: VM", upd.value))
				noteAssign(upd.field, "") // result type unknown → drop from advisory
				// Pre-compile expression and use runtime function
				needsRuntime = true
				exprCounter++
				// Stage-indexed: two update stages in one program each hoist
				// their own vars (the per-stage counter alone collided —
				// `exprEval1 redeclared`; found by DFC144's two-update case).
				varName := fmt.Sprintf("exprEval%d_%d", len(fragments), exprCounter)
				preCompileVars = append(preCompileVars, exprVMCompileDecl(varName, "MustCompileExpr", upd.value, paramThunk, paramFields))

				// Generate code to use pre-compiled expression
				var stmtBuilder strings.Builder
				stmtBuilder.WriteString(indent + "{\n")
				stmtBuilder.WriteString(indent + "\tresult, err := " + varName + "(frozen)\n")
				stmtBuilder.WriteString(indent + "\tif runtime.IsAbsentValueError(err) {\n")
				stmtBuilder.WriteString(indent + "\t\t// no value on this row: the field is left as it is\n")
				stmtBuilder.WriteString(indent + "\t} else if err != nil {\n")
				// Match exec: an eval error fails the pipeline loudly.
				// (Previously the generated code silently set the field to "".)
				stmtBuilder.WriteString(fmt.Sprintf("%s\t\tpanic(fmt.Errorf(\"update -set-expr %s: %%w\", err))\n", indent, upd.field))
				stmtBuilder.WriteString(indent + "\t} else {\n")
				// The result by its own type, nil as no value, a list or map as
				// a nested value: one library call (ssql.SetValue), where a
				// switch emitted here needed an arm per scalar type and
				// stored a missing one's value as text (DFC155 §7.6).
				stmtBuilder.WriteString(fmt.Sprintf("%s\t\tmut = ssql.SetValue(mut, %q, result)\n", indent, upd.field))
				stmtBuilder.WriteString(indent + "\t}\n")
				stmtBuilder.WriteString(indent + "}")
				stmt = stmtBuilder.String()
			} else {
				// Generate literal value code. Into a TEXT column the literal is
				// the token as typed, as in exec: parsing 02134 first made
				// generated code store the NUMBER 2134 in a string column.
				parsedValue := parseValue(upd.value)
				if advisoryTypeOf(advisory, upd.field) == "string" {
					parsedValue = upd.value
				}

				// Unless the column is known to be text, the library's rule
				// types the literal like the row's value, as exec does: a json
				// column takes [1] as JSON, a decimal column 9.75 at its scale
				// (record codegen wrote the parsed token's own type until
				// 2026-11-06; DFC163 §7).
				if literalReadsRow(upd.field, upd.value, advisory) {
					if src, ok := goLiteralSource(parsedValue); ok {
						stmt = fmt.Sprintf("%smut = ssql.SetLiteral(mut, frozen, %q, %q, %s)", indent, upd.field, upd.value, src)
						if _, isTime := parsedValue.(time.Time); isTime {
							needsTime = true
						}
						noteAssign(upd.field, advisoryTypeOf(advisory, upd.field))
						codeBody.WriteString(stmt + "\n")
						continue
					}
				}
				// ssql:domain fixed: a parsed -set literal (int, int128, float, bool, time, text)
				switch v := parsedValue.(type) {
				case int64:
					stmt = fmt.Sprintf("%smut = mut.Int(%q, int64(%d))", indent, upd.field, v)
					noteAssign(upd.field, "int64")
				case ssql.Int128:
					stmt = fmt.Sprintf("%smut = mut.Int128(%q, ssql.MustParseInt128(%q))", indent, upd.field, v.String())
					noteAssign(upd.field, "ssql.Int128")
				case float64:
					stmt = fmt.Sprintf("%smut = mut.Float(%q, %f)", indent, upd.field, v)
					noteAssign(upd.field, "float64")
				case bool:
					stmt = fmt.Sprintf("%smut = mut.Bool(%q, %t)", indent, upd.field, v)
					noteAssign(upd.field, "bool")
				case time.Time:
					timeExpr := fmt.Sprintf("time.Date(%d, %d, %d, %d, %d, %d, %d, time.UTC)",
						v.Year(), v.Month(), v.Day(), v.Hour(), v.Minute(), v.Second(), v.Nanosecond())
					stmt = fmt.Sprintf("%smut = ssql.Set(mut, %q, %s)", indent, upd.field, timeExpr)
					needsTime = true
					noteAssign(upd.field, "time.Time")
				case string:
					stmt = fmt.Sprintf("%smut = mut.String(%q, %q)", indent, upd.field, v)
					noteAssign(upd.field, "string")
				default:
					stmt = fmt.Sprintf("%smut = mut.String(%q, %q)", indent, upd.field, upd.value)
					noteAssign(upd.field, "string")
				}
			}

			codeBody.WriteString(stmt + "\n")
		}
	}

	// Close the if-else chain if we had conditions
	if len(clauses) > 0 && (len(clauses[0].conditions) > 0 || len(clauses[0].whereExprs) > 0 || len(clauses) > 1) {
		codeBody.WriteString("\t\t}")
	}

	// Build complete code with pre-compile vars
	var codeLines []string
	for _, preVar := range preCompileVars {
		codeLines = append(codeLines, preVar)
	}

	outputVar := "updated"
	filter := fmt.Sprintf(`ssql.Update(func(mut ssql.MutableRecord) ssql.MutableRecord {
%s
		return mut
	})`, codeBody.String())
	updateCode := fmt.Sprintf("%s := %s(%s)", outputVar, checkedFilter(fragments, "update", names, filter), inputVar)
	codeLines = append(codeLines, updateCode)
	code := strings.Join(codeLines, "\n")

	// Determine imports needed
	imports := []string{}
	if needsTime {
		imports = append(imports, "time")
	}
	if needsRuntime {
		imports = append(imports, "github.com/rosscartlidge/ssql/v4/cmd/ssql/lib/runtime", "fmt", "os")
	}
	imports = dedupeImports(append(imports, extraImports...))

	// Create and write fragment
	frag := lib.NewStmtFragment(outputVar, inputVar, code, imports, getCommandString())
	if err := applyMacroLowering(frag); err != nil {
		return err
	}
	frag.Params = codeParams
	frag.PlanNotes = planNotes
	frag.AdvisoryTypes = newAdvisory
	return lib.WriteCodeFragment(frag)
}

// generateConditionCode generates the Go code for a single condition check
// generateConditionCode emits an update -if condition against `frozen`.
// Since convergence Phase B it delegates the OPERATOR to the shared
// condOpToExprGo lowering (values inline — update conditions are not
// parameterized); the LHS is typed by the advisory field type (goType, ""
// = unknown), matching exec's runtime field-type branch. Returned hoisted
// decls (literal-regex compiled vars) go to the caller's preCompileVars —
// previously the pattern was recompiled PER ROW.
func generateConditionCode(field, op, value, goType string) (string, []string, []string, error) {
	if goType == "" || goType == "ssql.Inet" {
		// The field's kind is a runtime fact here: the shared primitive
		// reads it per row and reports a literal not of that kind (an
		// inet field reads its literal as an address: DFC162).
		return fmt.Sprintf("ssql.CompareLiteral(frozen, %q, %q, %q)", field, op, value), nil, nil, nil
	}
	lhs := recordCondLHS("frozen", field, op, value, goType)
	res, err := condOpToExprGo(lhs, op, value, "")
	if err != nil {
		return "", nil, nil, err
	}
	// exec's rule, as in where's generateCondition: a condition on an
	// absent value is false for every operator — the typed GetOr's zero
	// made `-if n ge 0` update rows that have no n (DFC128 §6g).
	return fmt.Sprintf("(frozen.HasValue(%q) && %s)", field, res.Src), res.Imports, res.Hoisted, nil
}

// getDefaultValueForComparison returns the default value for GetOr based on the comparison value's type
func getDefaultValueForComparison(value string) string {
	parsedValue := parseValue(value)
	// ssql:domain fixed: a parsed -set literal (int, int128, float, bool, time, text)
	switch parsedValue.(type) {
	case int64, float64:
		return "float64(0)"
	case ssql.Int128:
		return "ssql.Int128{}"
	case bool:
		return "false"
	case time.Time:
		return "time.Time{}"
	default:
		return `""`
	}
}

// getOperatorCode converts operator string to Go comparison operator
func getOperatorCode(op string) string {
	switch op {
	case "eq":
		return "=="
	case "ne":
		return "!="
	case "gt":
		return ">"
	case "ge":
		return ">="
	case "lt":
		return "<"
	case "le":
		return "<="
	default:
		return "=="
	}
}

// getComparisonValue formats a value for comparison in generated code
func getComparisonValue(value string) string {
	parsedValue := parseValue(value)
	// ssql:domain fixed: a parsed -set literal (int, int128, float, bool, time, text)
	switch v := parsedValue.(type) {
	case int64:
		return fmt.Sprintf("float64(%d)", v)
	case ssql.Int128:
		return fmt.Sprintf("ssql.MustParseInt128(%q)", v.String())
	case float64:
		return fmt.Sprintf("%f", v)
	case bool:
		return fmt.Sprintf("%t", v)
	case string:
		return fmt.Sprintf("%q", v)
	default:
		return fmt.Sprintf("%q", value)
	}
}

// setExpr is one field-from-expression assignment in an update clause:
// a `-set-expr FIELD EXPR` as given, or a `-set-bucket FIELD SOURCE WIDTH`
// desugared to `bucket(SOURCE, "WIDTH")`. The flag is the discoverable
// spelling (Tab completes the fields, Ctrl-X h explains it) of the one
// bucketing implementation — exprfn.SnapNanos, shared with resample and
// the bucket() expression function (DFC121) — so every lane that handles
// the expression handles the flag, as `where -if` pairs with `-if-expr`.
type setExpr struct {
	field, expression string
}

// bucketSetExpr is the desugaring of `-set-bucket FIELD SOURCE WIDTH`.
func bucketSetExpr(field, source, width string) (setExpr, error) {
	if ssql.ValidCalendarUnit(width) {
		// A calendar unit: date_trunc in the pipeline's zone (DFC147 §7.1).
		return setExpr{field, fmt.Sprintf("date_trunc(%s, %q)", source, width)}, nil
	}
	d, err := time.ParseDuration(width)
	if err != nil || d <= 0 {
		return setExpr{}, fmt.Errorf("update -set-bucket %s: width must be a positive duration (30s, 1m, 5m, 1h) or a calendar unit (%s), got %q", field, strings.Join(ssql.CalendarUnits, ", "), width)
	}
	return setExpr{field, fmt.Sprintf("bucket(%s, %q)", source, width)}, nil
}

// updateNotNeedsCondition rejects a clause that says -not without a
// condition to negate (NOT true would never apply its sets — a trap).
func updateNotNeedsCondition(clause cf.Clause) error {
	if clauseNot(clause) && clause.Flags["-if"] == nil && clause.Flags["-if-expr"] == nil && clause.Flags["-if-field"] == nil {
		return fmt.Errorf("update -not needs at least one -if, -if-field or -if-expr in its clause")
	}
	return nil
}

// stopOnError yields records until *failed is set — by the stage's own
// closure, while producing the record that is then NOT yielded. A
// stage's error must end its output, not thin it; the stage counts its
// input records itself so the error can name the one that failed.
func stopOnError(records iter.Seq[ssql.Record], failed *error) iter.Seq[ssql.Record] {
	return func(yield func(ssql.Record) bool) {
		for r := range records {
			if *failed != nil {
				return
			}
			if !yield(r) {
				return
			}
		}
	}
}

// copiedFieldType is the header type of a column -set-field copies from
// source: the source's own, or string when the input does not say.
func copiedFieldType(in *lib.Schema, source string) string {
	if in != nil {
		if t, ok := in.Types[source]; ok && t != "" {
			return t
		}
	}
	return lib.TypeString
}

// literalReadsRow: a -set literal goes through ssql.SetLiteral, which
// reads the row's value of the column, unless the column is known text.
func literalReadsRow(field, literal string, advisory map[string]string) bool {
	if advisoryTypeOf(advisory, field) == "string" {
		return false
	}
	_, ok := goLiteralSource(parseValue(literal))
	return ok
}

// goLiteralSource is a parsed -set literal as Go source of its own type,
// for ssql.SetLiteral to type like the column.
func goLiteralSource(v any) (string, bool) {
	// ssql:domain fixed: a parsed -set literal (int, int128, float, bool, time, text)
	switch x := v.(type) {
	case int64:
		return fmt.Sprintf("int64(%d)", x), true
	case ssql.Int128:
		return fmt.Sprintf("ssql.MustParseInt128(%q)", x.String()), true
	case float64:
		return fmt.Sprintf("float64(%s)", strconv.FormatFloat(x, 'g', -1, 64)), true
	case bool:
		return strconv.FormatBool(x), true
	case time.Time:
		return fmt.Sprintf("time.Date(%d, %d, %d, %d, %d, %d, %d, time.UTC)",
			x.Year(), x.Month(), x.Day(), x.Hour(), x.Minute(), x.Second(), x.Nanosecond()), true
	case string:
		return strconv.Quote(x), true
	}
	return "", false
}
