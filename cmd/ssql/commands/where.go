package commands

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib/runtime"
)

// RegisterWhere registers the where subcommand
func RegisterWhere(cmd *cf.CommandBuilder) *cf.CommandBuilder {
	// Order behavior (DFC123 §7): neither consumes nor destroys record order.
	lib.DeclareOrder("where", lib.OrderTransparent)

	sub := cmd.Subcommand("where").
		Description("Filter records based on field conditions").
		ClauseDescription("Conditions within a clause use AND logic. Separate clauses with + for OR logic.").
		Example("ssql from data.csv | ssql where -if age gt 18", "Filter records where age > 18").
		Example("ssql from sales.csv | ssql where -if-expr 'price * qty > 1000'", "Filter using expression (price * qty > 1000)").
		Example("ssql from users.csv | ssql where -if dept eq Sales + -if dept eq Marketing", "Sales OR Marketing departments").
		Example("ssql from users.csv | ssql where -if-expr 'age >= 18 and status == \"active\"'", "Multiple conditions with AND logic").
		Example("ssql from data.csv | ssql where -if-expr 'has(\"email\") and email contains \"@\"'", "Validate email field exists and format").
		Example("ssql from sales.csv | ssql where -if-expr '(age >= 18 and verified) or role == \"admin\"'", "Complex boolean logic").
		Example("ssql from users.csv | ssql where -not -if dept eq Sales -if age gt 30", "NOT (Sales AND over 30): -not negates its whole clause").
		Example("ssql from users.csv | ssql where -invert -if dept eq Sales + -if dept eq Marketing", "Everything except Sales or Marketing: -invert keeps the rows the filter would drop").
		Flag("-generate", "-g").
		Bool().
		Global().
		Help("Generate Go code instead of executing").
		Done().
		Flag("-invert").
		Bool().
		Global().
		Help("Keep the rows the filter would drop (negate the whole where — grep's -v)").
		Done().
		Flag("-not").
		Bool().
		Local().
		Help("Negate this clause: the clause holds when NOT all of its conditions hold").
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
		Help("Filter condition: -if <field> <op> <value> (use +if to negate)").
		Done().
		Flag("-if-expr", "-x").
		Arg("expression").
		Expression().
		Completer(cf.NoCompleter{Hint: "<boolean-expression>"}).
		Done().
		Accumulate().
		Local().
		Help("Filter using boolean expression: -if-expr <expr> (use +if-expr to negate)").
		Done()
	ifMacroFlag(ifFieldFlag(exprParamFlag(sub))).
		Handler(func(ctx *cf.Context) error {
			// -if-macro becomes -if-expr with -param-field bindings before
			// anything reads the clauses (DFC152).
			if err := expandMacros(ctx); err != nil {
				return err
			}

			var generate bool

			if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = genVal.(bool)
			}

			// Check if generation is enabled (flag or env var)
			if shouldGenerate(generate) {
				return generateWhereCode(ctx)
			}

			// Pre-compile all expressions ONCE before processing records
			type exprEval struct {
				eval    func(ssql.Record) (any, error)
				negated bool
			}
			type clauseData struct {
				conditions  []Condition
				exprEvals   []exprEval
				paramFields []string // columns -param-field reads: validated like -if's
				not         bool     // -not: the clause holds when NOT all conditions hold
			}

			var clauses []clauseData
			var exprChecks []exprCheck // every -if-expr, checked against the header (checkExprFields)
			invert, _ := ctx.GlobalFlags["-invert"].(bool)

			for _, clause := range ctx.Clauses {
				// Skip empty clauses
				hasWhere := clause.Flags["-if"] != nil || clause.Flags["-if-field"] != nil
				hasWhereExpr := clause.Flags["-if-expr"] != nil
				if !hasWhere && !hasWhereExpr {
					if err := whereNotNeedsCondition(clause); err != nil {
						return err
					}
					// A parameter with no expression to use it is an error,
					// not a clause to skip (the crash sweep found `-param-field
					// x x nosuchfield` exiting 0 here: never parsed).
					if _, err := clauseExprParams(clause, nil, nil); err != nil {
						return err
					}
					continue
				}

				cd := clauseData{}
				cd.not, _ = clause.Flags["-not"].(bool)

				// Parse -if and -if-field conditions (validates operators)
				conditions, err := clauseConditions(clause)
				if err != nil {
					return err
				}
				cd.conditions = conditions

				// Parse and compile -if-expr / +if-expr conditions ONCE, with
				// the clause's -param bindings in their environment.
				exprConds := parseExprConds(clause.Flags["-if-expr"])
				params, err := clauseExprParams(clause, exprConds, nil)
				if err != nil {
					return err
				}
				for _, ec := range exprConds {
					compiled, err := compileClauseExpr(ec.Expression, params)
					if err != nil {
						return fmt.Errorf("compiling expression %q: %w", ec.Expression, err)
					}
					cd.exprEvals = append(cd.exprEvals, exprEval{eval: compiled, negated: ec.Negated})
				}
				cd.paramFields = exprParamFieldNames(params)
				exprChecks = append(exprChecks, clauseExprChecks(exprConds, nil, params)...)

				clauses = append(clauses, cd)
			}

			// Collect all field names from -if conditions for first-record validation
			var allFilterFields []string
			for _, cd := range clauses {
				allFilterFields = append(allFilterFields, conditionFields(cd.conditions)...)
				allFilterFields = append(allFilterFields, cd.paramFields...)
			}

			// Build filter that uses pre-compiled expressions
			var filterErr error
			var recordNo int64 // input records seen, for the error
			validated := false
			filter := func(r ssql.Record) bool {
				if filterErr != nil {
					return false
				}
				recordNo++
				if len(clauses) == 0 {
					return !invert // no filter matches everything; inverted, nothing
				}

				// On first record, validate that all -if field names exist
				if !validated {
					validated = true
					if err := validateFields(r, allFilterFields, "where"); err != nil {
						filterErr = err
						return false
					}
				}

				// OR logic between clauses
				for _, clause := range clauses {
					clauseMatches := true

					// Check -if / +if conditions
					for _, cond := range clause.conditions {
						ok, err := matchCondition(r, cond)
						if err != nil {
							filterErr = err // a literal not of the field's kind: wrong for the run
							return false
						}
						if !ok {
							clauseMatches = false
							break
						}
					}

					// Check -if-expr / +if-expr conditions (using pre-compiled expressions)
					if clauseMatches {
						for _, ee := range clause.exprEvals {
							result, err := ee.eval(r)
							if err != nil {
								var collision *runtime.ParamCollisionError
								var cast *ssql.CastError
								if errors.As(err, &collision) || errors.As(err, &cast) {
									filterErr = err // wrong for the run (a collision) or the data (a strict cast), not the row
									return false
								}
								if runtime.IsAbsentValueError(err) {
									clauseMatches = false // no value on this row (a null operand): not a match
									break
								}
								// Any other failure is the run's, not the row's: it
								// used to print "Error evaluating expression" and drop
								// the row, exit 0 — a silent wrong answer.
								filterErr = fmt.Errorf("evaluating expression: %w", err)
								return false
							}

							boolResult, ok := result.(bool)
							if !ok {
								filterErr = fmt.Errorf("expression must return a boolean, got %T", result)
								return false
							}

							if ee.negated {
								boolResult = !boolResult
							}

							if !boolResult {
								clauseMatches = false
								break
							}
						}
					}

					if clause.not {
						clauseMatches = !clauseMatches
					}
					if clauseMatches {
						return !invert
					}
				}

				return invert
			}

			// Read JSONL from stdin (with schema if present)
			schemaAndRecords := lib.ReadJSONLWithSchema(ctx.Stdin())
			records := schemaAndRecords.Records
			// With a schema header the field names are checked up front,
			// before any row — so `run -check`, which feeds a stage its
			// header alone, sees the typo; the first-record check below
			// remains for headerless input.
			if err := validateFieldsSchema(schemaAndRecords.Schema, allFilterFields, "where"); err != nil {
				return err
			}
			if err := checkExprFields(schemaAndRecords.Schema, "where", exprChecks); err != nil {
				return err
			}

			// Apply filter
			filtered := ssql.Where(filter)(records)

			// The stream ends at the record whose expression failed, and
			// the error names it (stopOnError, as update).
			filtered = stopOnError(filtered, &filterErr)

			// Write output as JSONL (preserving schema if present)
			if err := lib.WriteJSONLWithSchema(ctx.Stdout(), schemaAndRecords.Schema, filtered); err != nil {
				return fmt.Errorf("writing output: %w", err)
			}

			if filterErr != nil {
				return fmt.Errorf("record %d: %w", recordNo, filterErr)
			}

			return nil
		}).
		Done()
	return cmd
}

// generateWhereCode generates Go code for the where command
func generateWhereCode(ctx *cf.Context) error {
	// Read all previous code fragments from stdin (if any)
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

	// Get input variable name from last fragment
	var inputVar string
	var prevSchema *lib.TypedSchema
	if len(fragments) > 0 {
		inputVar = fragments[len(fragments)-1].Var
		prevSchema = fragments[len(fragments)-1].OutputTypedSchema
	} else {
		inputVar = "records"
	}

	// Typed-mode branch — emits typed.Where with direct field access.
	// -if-expr predicates transpile to native Go (exprToGo); the two
	// fall-throughs to record code below are:
	//   - prevSchema==nil (upstream is Record after a typed→Record
	//     boundary)
	//   - an expression outside the transpilable subset (Tier R: the
	//     planner inserts the Serial()+toRecord boundary upstream)
	invert, _ := ctx.GlobalFlags["-invert"].(bool)
	for _, clause := range ctx.Clauses {
		if err := whereNotNeedsCondition(clause); err != nil {
			return lib.WriteErrorAndExit(getCommandString(), err)
		}
		// Operators and regex patterns, refused here as exec refuses them,
		// for every generated lane (typed, record, and so SQL).
		if _, err := clauseConditions(clause); err != nil {
			return lib.WriteErrorAndExit(getCommandString(), err)
		}
	}
	// A dotted path into a nested value (addr.city) has no typed form:
	// record mode resolves it through ssql.Get (DFC144 Level 2).
	if typedMode() && prevSchema != nil {
		var names []string
		for _, clause := range ctx.Clauses {
			if raw, ok := clause.Flags["-if"]; ok {
				if conds, err := parseConditions(raw); err == nil {
					for _, c := range conds {
						names = append(names, c.Field)
					}
				}
			}
			if conds, err := parseFieldConditions(clause.Flags["-if-field"]); err == nil {
				for _, c := range conds {
					names = append(names, c.Field, c.Value)
				}
			}
		}
		if nestedPathIn(prevSchema, names...) {
			prevSchema = nil
		}
	}
	if typedMode() && prevSchema != nil {
		handled, err := generateWhereCodeTyped(ctx.Clauses, invert, inputVar, prevSchema, fragments)
		if handled || err != nil {
			return err
		}
	}

	// Record mode: advisory column types from the upstream fragment let
	// -if-expr predicates transpile to native GetOr code (Phase 4).
	var advisory map[string]string
	if len(fragments) > 0 {
		advisory = fragments[len(fragments)-1].AdvisoryTypes
	}

	// Generate filter code from clauses
	filterCode, imports, preCompileVars, params, planNotes, gerr := generateWhereCodeFromClauses(ctx.Clauses, invert, advisory, len(fragments))
	if gerr != nil {
		return lib.WriteErrorAndExit(getCommandString(), gerr)
	}

	// Build complete statement with pre-compiled expressions
	var codeLines []string
	for _, preVar := range preCompileVars {
		codeLines = append(codeLines, preVar)
	}

	outputVar := "filtered"
	var checkFields []string
	for _, clause := range ctx.Clauses {
		if conds, err := parseConditions(clause.Flags["-if"]); err == nil {
			for _, c := range conds {
				checkFields = append(checkFields, c.Field)
			}
		}
		if conds, err := parseFieldConditions(clause.Flags["-if-field"]); err == nil {
			for _, c := range conds {
				checkFields = append(checkFields, c.Field, c.Value)
			}
		}
	}
	codeLines = append(codeLines, fmt.Sprintf("%s := %s(%s)", outputVar, checkedFilter(fragments, "where", checkFields, "ssql.Where("+filterCode+")"), inputVar))
	code := strings.Join(codeLines, "\n")

	// Create code fragment
	frag := lib.NewStmtFragment(outputVar, inputVar, code, imports, getCommandString())
	if err := applyMacroLowering(frag); err != nil {
		return err
	}
	frag.Params = params
	frag.PlanNotes = planNotes
	frag.AdvisoryTypes = advisory // where preserves the schema

	// Write to stdout
	return lib.WriteCodeFragment(frag)
}

// generateWhereCodeTyped emits a typed.Where call against the input schema.
// -if conditions render via typedWhereCondition; -if-expr predicates
// transpile to native Go via exprToGoBool. Returns handled=false — WITHOUT
// writing a fragment — when an expression falls outside the transpilable
// subset, so the caller can fall back to record-mode codegen (Tier R).
// Unknown fields and invalid operators stay loud errors: they'd fail in
// every mode, just later and worse.
func generateWhereCodeTyped(clauses []cf.Clause, invert bool, inputVar string, schema *lib.TypedSchema, fragments []*lib.CodeFragment) (bool, error) {
	if schema == nil {
		return true, lib.WriteErrorAndExit(getCommandString(),
			fmt.Errorf("ssql generate go -typed: 'where' must follow a typed-mode source (e.g. 'from FILE.csv') so the input schema is known"))
	}

	// Index fields by lowercased CSV name for case-insensitive lookup.
	byName := make(map[string]lib.TypedSchemaField, len(schema.Fields))
	for _, f := range schema.Fields {
		byName[strings.ToLower(f.Name)] = f
	}

	imports := []string{"github.com/rosscartlidge/ssql/v4/typed"}
	var hoisted []string
	var planNotes []string
	var clauseConds []string
	var params []lib.CodeParam
	paramSeq := map[string]int{} // a name declared in several clauses gets a flag per clause
	for _, clause := range clauses {
		var ands []string

		matchesRaw, ok := clause.Flags["-if"]
		if ok && matchesRaw != nil {
			matches, _ := matchesRaw.([]any)
			for _, mr := range matches {
				m, _ := mr.(map[string]any)
				field, _ := m["field"].(string)
				op, _ := m["operator"].(string)
				value, _ := m["value"].(string)
				negated, _ := m["_negated"].(bool)
				if field == "" || op == "" {
					continue
				}
				f, ok := byName[strings.ToLower(field)]
				if !ok {
					return true, lib.WriteErrorAndExit(getCommandString(),
						fmt.Errorf("ssql generate go -typed: 'where' references unknown field %q (schema has %s)", field, fieldNamesList(schema)))
				}
				res, err := typedWhereCondition(f, op, value)
				if err != nil {
					return true, lib.WriteErrorAndExit(getCommandString(), err)
				}
				imports = append(imports, res.Imports...)
				hoisted = append(hoisted, res.Hoisted...)
				cond := res.Src
				if negated {
					cond = "!(" + cond + ")"
				}
				ands = append(ands, cond)
			}
		}

		// -if-field / +if-field: native over the struct fields when the
		// pairing has a form; otherwise the whole stage falls back to
		// record mode (handled=false), where ssql.FieldOp decides per row.
		fieldConds, err := parseFieldConditions(clause.Flags["-if-field"])
		if err != nil {
			return true, lib.WriteErrorAndExit(getCommandString(), err)
		}
		for _, fc := range fieldConds {
			res, ok, err := fieldCondTypedGo(schema, fc)
			if err != nil {
				return true, lib.WriteErrorAndExit(getCommandString(), err)
			}
			if !ok {
				return false, nil
			}
			imports = append(imports, res.Imports...)
			ands = append(ands, res.Src)
		}

		// -if-expr / +if-expr: transpile to native Go (Tier N); outside the
		// subset, evaluate with the VM against a static env (Tier V) — the
		// stage stays typed either way, so downstream stages keep their
		// parallel forms. -param bindings become flags of the binary.
		exprConds := parseExprConds(clause.Flags["-if-expr"])
		exprParams, err := clauseExprParams(clause, exprConds, nil)
		if err != nil {
			return true, lib.WriteErrorAndExit(getCommandString(), err)
		}
		numberStageParams(paramSeq, exprParams)
		params = append(params, exprParamsCodeParams(exprParams)...)
		typedVars := exprParamsGoFieldVarsTyped(exprParamsGoVars(exprParams), exprParams, schema, "r")
		if exprParamsNeedSSQL(exprParams) {
			imports = append(imports, "github.com/rosscartlidge/ssql/v4")
		}
		for _, ec := range exprConds {
			var cond string
			res, err := exprToGoBoolParams(ec.Expression, schema, "r", typedVars)
			switch {
			case err == nil:
				cond = res.Src
				imports = append(imports, res.Imports...)
				hoisted = append(hoisted, res.Hoisted...)
				planNotes = append(planNotes, fmt.Sprintf("expr %q: native", ec.Expression))
			default:
				if exprIsLoud(err) {
					return true, lib.WriteErrorAndExit(getCommandString(),
						fmt.Errorf("ssql generate go -typed: 'where -if-expr': %w", err))
				}
				call, tvImports, tvHoisted, verr := exprTierVFilterParams(ec.Expression, schema, exprParams)
				if verr != nil {
					// Doesn't even compile in the VM — invalid in every mode.
					return true, lib.WriteErrorAndExit(getCommandString(),
						fmt.Errorf("ssql generate go -typed: 'where -if-expr' %q: %w", ec.Expression, verr))
				}
				cond = call
				imports = append(imports, tvImports...)
				hoisted = append(hoisted, tvHoisted...)
				planNotes = append(planNotes, fmt.Sprintf("expr %q: VM with static env (%s)", ec.Expression, exprTierReason(ec.Expression, err)))
			}
			if ec.Negated {
				cond = "!(" + cond + ")"
			}
			ands = append(ands, cond)
		}

		if len(ands) > 0 {
			clauseConds = append(clauseConds, joinClauseConds(ands, clauseNot(clause)))
		}
	}

	body := "return " + whereBody(clauseConds, invert)

	outputVar := "filtered"
	if schemaUsesTime(schema) {
		imports = append(imports, "time")
	}
	imports = dedupeImports(imports)

	// `where` is a pass-through. Stream.Where is embarrassingly
	// parallel; typed.Where is the serial form. Emit BOTH templates
	// so the planner can swap to the iter.Seq form when the
	// upstream's running shape ends up being iter.Seq (e.g. after
	// a source downgrade by parallelism-reach analysis).
	parallelCode := fmt.Sprintf("%s := %s.Where(func(r %s) bool {\n\t\t%s\n\t})",
		outputVar, inputVar, schema.TypeName, body)
	serialCode := fmt.Sprintf("%s := typed.Where(func(r %s) bool {\n\t\t%s\n\t})(%s)",
		outputVar, schema.TypeName, body, inputVar)

	frag := lib.NewStmtFragment(outputVar, inputVar, parallelCode, imports, getCommandString())
	if err := applyMacroLowering(frag); err != nil {
		return false, err
	}
	frag.Params = params
	frag.InputTypedSchema = schema
	frag.OutputTypedSchema = schema
	frag.StructDefs = hoisted // package-level decls (hoisted regexp/VM vars), deduped by the assembler
	frag.PlanNotes = planNotes
	frag.IsStream = true
	frag.Capabilities = &lib.Capabilities{Accepts: lib.ShapeStream, Produces: lib.ShapeStream}
	frag.AltCodeIfSeq = serialCode
	frag.AltImportsIfSeq = imports
	frag.AltCapabilitiesIfSeq = &lib.Capabilities{Accepts: lib.ShapeSeqTyped, Produces: lib.ShapeSeqTyped}
	return true, lib.WriteCodeFragment(frag)
}

// typedWhereCondition emits a single typed condition like `(r.Age > 30)`
// or `(r.Status == "active")`. Since convergence Phase B it is a thin
// wrapper: it resolves the struct field and delegates the OPERATOR to the
// shared condOpToExprGo lowering (the same emissions the expression form
// uses) — which also makes `regex` work in typed mode (hoisted compiled
// pattern), previously a Tier-3 error. The returned exprGo carries any
// imports ("strings"/"regexp") and hoisted decls the emission needs.
func typedWhereCondition(f lib.TypedSchemaField, op, value string) (exprGo, error) {
	field := "r." + f.GoName
	if f.JSON {
		// A json value compares only for equality, by its canonical text,
		// as exec's LiteralOp does (DFC163 §7).
		switch op {
		case "eq", "ne":
			src := fmt.Sprintf("ssql.JSONEqual(%s, %q)", field, value)
			if op == "ne" {
				src = "!" + src
			}
			return exprGo{Src: src, Type: exprGoBool, Imports: []string{ssqlImport}}, nil
		}
		return exprGo{}, fmt.Errorf("ssql generate go -typed: where %s %s: a json value has no order (eq and ne compare it)", f.Name, op)
	}
	var lhs exprGo
	// ssql:domain scalar
	switch f.GoType {
	case "int64", "int", "int32", "uint64":
		lhs = exprGo{Src: field, Type: exprGoInt, field: f.Name}
	case "ssql.Int128":
		lhs = exprGo{Src: field, Type: exprGoInt128, field: f.Name}
	case "ssql.Decimal":
		lhs = exprGo{Src: field, Type: exprGoDecimal, Scale: f.Scale, field: f.Name}
	case "float64", "float32":
		lhs = exprGo{Src: field, Type: exprGoFloat, field: f.Name}
	case "string":
		lhs = exprGo{Src: field, Type: exprGoString, field: f.Name}
	case "bool":
		lhs = exprGo{Src: field, Type: exprGoBool, field: f.Name}
	case "ssql.Inet":
		lhs = exprGo{Src: field, Type: exprGoInet, field: f.Name}
	case "time.Time":
		// The same comparisons exec's compareEqual/Greater/Less make for a
		// `time` field (DFC128 D1): Equal/After/Before against the operand
		// parsed by the shared ssql.ParseTime — at GENERATION time, so an
		// operand that is not a time is an error here, never a zero time.
		lit, err := typedLiteral(f.GoType, value)
		if err != nil {
			return exprGo{}, fmt.Errorf("ssql generate go -typed: where %s %s %q: %w", f.Name, op, value, err)
		}
		form, ok := map[string]string{
			"eq": "%s.Equal(%s)", "ne": "!%s.Equal(%s)",
			"gt": "%s.After(%s)", "ge": "!%s.Before(%s)",
			"lt": "%s.Before(%s)", "le": "!%s.After(%s)",
		}[op]
		if !ok {
			return exprGo{}, fmt.Errorf("ssql generate go -typed: operator %q not supported for time.Time field %s", op, f.Name)
		}
		return exprGo{Src: "(" + fmt.Sprintf(form, field, lit) + ")", Type: exprGoBool, Imports: []string{"time"}}, nil
	default:
		return exprGo{}, fmt.Errorf("ssql generate go -typed: where on %s field %s not supported", f.GoType, f.Name)
	}
	res, err := condOpToExprGo(lhs, op, value, "")
	if err != nil {
		return exprGo{}, fmt.Errorf("ssql generate go -typed: where %s %s %q: %w", f.Name, op, value, err)
	}
	return res, nil
}

// typedLiteral formats value as a Go literal of the given type.
func typedLiteral(goType, value string) (string, error) {
	// ssql:domain fixed: decimal and inet literals have their own forms in typedWhereCondition
	switch goType {
	case "string":
		return fmt.Sprintf("%q", value), nil
	case "bool":
		if _, err := strconv.ParseBool(value); err != nil {
			return "", fmt.Errorf("invalid bool literal %q", value)
		}
		return value, nil
	case "int", "int32", "int64", "uint64":
		if _, err := strconv.ParseInt(value, 10, 64); err != nil {
			return "", fmt.Errorf("invalid int literal %q", value)
		}
		return value, nil
	case "ssql.Int128":
		if _, err := ssql.ParseInt128(value); err != nil {
			return "", fmt.Errorf("invalid int128 literal %q", value)
		}
		return fmt.Sprintf("ssql.MustParseInt128(%q)", value), nil
	case "float32", "float64":
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return "", fmt.Errorf("invalid float literal %q", value)
		}
		return value, nil
	case "time.Time":
		// Parsed now, emitted as an exact instant: no runtime parse, and no
		// silently-zero time when the operand is not one.
		t, ok := ssql.ParseTime(value)
		if !ok {
			return "", fmt.Errorf("the field is a time but %q is not (use a form like 2026-01-31 or 2026-01-31T10:30:00Z)", value)
		}
		return fmt.Sprintf("time.Unix(%d, %d).UTC()", t.Unix(), t.Nanosecond()), nil
	default:
		return "", fmt.Errorf("typed where: unsupported field type %s", goType)
	}
}

// advisoryTypeOf looks up a field's advisory Go type case-insensitively;
// "" when unknown (no advisory, or field not in it).
func advisoryTypeOf(advisory map[string]string, field string) string {
	if t, ok := advisory[field]; ok {
		return t
	}
	for name, t := range advisory {
		if strings.EqualFold(name, field) {
			return t
		}
	}
	return ""
}

func fieldNamesList(s *lib.TypedSchema) string {
	names := make([]string, len(s.Fields))
	for i, f := range s.Fields {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}

func schemaUsesTime(s *lib.TypedSchema) bool {
	for _, f := range s.Fields {
		if f.GoType == "time.Time" || f.GoType == "*time.Time" {
			return true
		}
	}
	return false
}

// generateWhereCodeFromClauses generates the filter function code. When
// advisory column types are available (record pipelines fed by a sampling
// source), -if-expr predicates transpile to native GetOr code; otherwise —
// and for expressions outside the subset — the compiled-VM filter var is
// emitted as before.
func generateWhereCodeFromClauses(clauses []cf.Clause, invert bool, advisory map[string]string, stage int) (string, []string, []string, []lib.CodeParam, []string, error) {
	var imports []string
	var clauseConditions []string
	var preCompileVars []string
	var params []lib.CodeParam
	var planNotes []string
	exprCounter := 0
	flagSeen := make(map[string]int) // field+op occurrences within this fragment

	// Build conditions for each clause (OR logic between clauses)
	paramSeq := map[string]int{} // a name declared in several clauses gets a flag per clause
	for _, clause := range clauses {
		var andConditions []string

		// Process -if / +if conditions
		if matchesRaw, ok := clause.Flags["-if"]; ok && matchesRaw != nil {
			matches, ok := matchesRaw.([]any)
			if ok && len(matches) > 0 {
				for _, matchRaw := range matches {
					matchMap, ok := matchRaw.(map[string]any)
					if !ok {
						continue
					}

					field, _ := matchMap["field"].(string)
					op, _ := matchMap["operator"].(string)
					value, _ := matchMap["value"].(string)
					negated, _ := matchMap["_negated"].(bool)

					if field == "" || op == "" {
						continue
					}

					// Generate condition code with parameterized value.
					// The advisory field type (when known) picks numeric vs
					// string comparison, matching exec's field-type branch.
					cond, imp, param, cerr := generateCondition(field, op, value, advisoryTypeOf(advisory, field), flagSeen)
					if cerr != nil {
						return "", nil, nil, nil, nil, fmt.Errorf("where -if %s %s %s: %w", field, op, value, cerr)
					}
					if negated {
						cond = "!(" + cond + ")"
					}
					andConditions = append(andConditions, cond)
					imports = append(imports, imp...)
					if param != nil {
						params = append(params, *param)
					}
				}
			}
		}

		// -if-field / +if-field: the shared runtime primitive (exec's exact
		// semantics), readable in the generated program.
		fieldConds, err := parseFieldConditions(clause.Flags["-if-field"])
		if err != nil {
			return "", nil, nil, nil, nil, err
		}
		for _, fc := range fieldConds {
			andConditions = append(andConditions, fieldCondRecordGo(fc, "r"))
		}

		// Process -if-expr / +if-expr conditions. parseExprConds handles the
		// map form negated entries arrive in — a plain string type-assert
		// silently dropped every +if-expr condition. -param bindings become
		// flags of the binary, read after flag.Parse.
		exprConds := parseExprConds(clause.Flags["-if-expr"])
		exprParams, err := clauseExprParams(clause, exprConds, nil)
		if err != nil {
			return "", nil, nil, nil, nil, err
		}
		numberStageParams(paramSeq, exprParams)
		params = append(params, exprParamsCodeParams(exprParams)...)
		paramVars := exprParamsGoVars(exprParams) // field params take the VM tier, where absence is uniform
		paramThunk := exprParamsGoThunk(exprParams)
		paramFields := exprParamsGoFields(exprParams)
		if exprParamsNeedSSQL(exprParams) {
			imports = append(imports, "github.com/rosscartlidge/ssql/v4")
		}
		for _, ec := range exprConds {
			// Native first (Phase 4): needs advisory types, a boolean
			// result, and no hoisted decls (the record assembler has no
			// package-level slot for regexp vars — those stay on the VM).
			// Unknown fields are a refusal here, not a loud error: the VM
			// validates against the real first record, and mid-pipeline
			// commands may legitimately have reshaped the rows.
			if advisory != nil {
				res, err := exprToGoRecordParams(ec.Expression, advisory, "r", paramVars)
				if exprIsLoud(err) {
					var unknownField *exprUnknownFieldError
					if !errors.As(err, &unknownField) {
						return "", nil, nil, nil, nil, err // a parameter/field collision, wrong in every mode
					}
				}
				if err == nil && res.Type == exprGoBool && len(res.Hoisted) == 0 {
					cond := res.Src
					if ec.Negated {
						cond = "!(" + cond + ")"
					}
					andConditions = append(andConditions, cond)
					imports = append(imports, res.Imports...)
					planNotes = append(planNotes, fmt.Sprintf("expr %q: native (record, advisory types)", ec.Expression))
					continue
				}
				reason := "hoisted declarations need the VM path in record mode"
				if err != nil {
					reason = exprTierReason(ec.Expression, err)
				} else if res.Type != exprGoBool {
					reason = fmt.Sprintf("result is %s, not a boolean predicate", res.Type)
				}
				planNotes = append(planNotes, fmt.Sprintf("expr %q: VM (%s)", ec.Expression, reason))
			} else {
				planNotes = append(planNotes, fmt.Sprintf("expr %q: VM (no advisory column types from upstream)", ec.Expression))
			}
			exprCounter++
			// Stage-indexed: two where stages in one program each hoist their
			// own vars (the per-stage counter alone collided; DFC144 found it).
			varName := fmt.Sprintf("exprFilter%d_%d", stage, exprCounter)
			preCompileVars = append(preCompileVars, exprVMCompileDecl(varName, "MustCompileExprFilter", ec.Expression, paramThunk, paramFields))
			call := fmt.Sprintf("%s(r)", varName)
			if ec.Negated {
				call = "!" + call
			}
			andConditions = append(andConditions, call)
		}

		// Combine AND conditions for this clause (negated as a whole by -not)
		if len(andConditions) > 0 {
			clauseConditions = append(clauseConditions, joinClauseConds(andConditions, clauseNot(clause)))
		}
	}

	if len(preCompileVars) > 0 {
		imports = append(imports, "github.com/rosscartlidge/ssql/v4/cmd/ssql/lib/runtime")
	}

	// Combine clauses with OR; -invert negates the whole thing.
	finalCondition := "return " + whereBody(clauseConditions, invert)

	// Build function
	code := fmt.Sprintf("func(r ssql.Record) bool {\n\t\t%s\n\t}", finalCondition)

	return code, dedupeImports(imports), preCompileVars, params, planNotes, nil
}

// generateCondition generates code for a single where condition.
// Returns the condition code, any extra imports, and an optional CodeParam for the value.
// seen counts field+op occurrences within the fragment: duplicate conditions on
// the same field+op get numbered flag/var names at EMISSION time. They must —
// collectParams' cross-fragment rename rewrites references textually, and two
// identical `*flagPopGt` references in one fragment are indistinguishable there
// (both got the last name, silently replacing the first value; three didn't
// compile).
func generateCondition(field, op, value, goType string, seen map[string]int) (string, []string, *lib.CodeParam, error) {
	// Build flag name and var name: e.g., "age-gt" → flagAgeGt
	flagName := field + "-" + op
	varName := "flag" + flagVarName(field) + flagVarName(op)
	seen[flagName]++
	if n := seen[flagName]; n > 1 {
		flagName = fmt.Sprintf("%s%d", flagName, n)
		varName = fmt.Sprintf("%s%d", varName, n)
	}

	param := &lib.CodeParam{
		Name:    flagName,
		Default: value,
		Help:    fmt.Sprintf("filter: %s %s value", field, op),
		VarName: varName,
	}

	// Since convergence Phase B the OPERATOR is lowered by the shared
	// condOpToExprGo — one emission for flag and expression forms alike.
	// Only the LHS resolution stays here: record mode types the GetOr by
	// the advisory field type (exec branches on the runtime field type),
	// falling back to the value-form heuristic without one.
	// Without an advisory type the field's kind is a runtime fact: the
	// shared primitive reads it per row and reports a literal not of that
	// kind, exactly as exec does (guessing the kind from the literal's
	// spelling compared a number's text when the guess was wrong).
	if goType == "" || goType == "ssql.Inet" {
		// (An inet field reads its literal as an address, in the field's
		// order, through the same primitive: DFC162.)
		src := fmt.Sprintf("ssql.CompareLiteral(r, %q, %q, *%s)", field, op, varName)
		return src, nil, param, nil
	}
	lhs := recordCondLHS("r", field, op, value, goType)
	res, err := condOpToExprGo(lhs, op, value, varName)
	if err != nil {
		return "", nil, nil, err
	}
	// exec's rule is `exists && op(value)`: a condition on an absent value
	// is false for EVERY operator, as SQL's NULL comparison is. The typed
	// GetOr above supplies a zero for an absent field, so without this guard
	// `n ge 0` and `n ne 5` matched rows that have no n at all (found by the
	// json_array_null_is_not_zero equivalence case, DFC128 §6g). Negation
	// (+if) is applied by the caller, outside the guard, as in exec.
	return fmt.Sprintf("(r.HasValue(%q) && %s)", field, res.Src), res.Imports, param, nil
}

// recordCondLHS resolves a record-mode condition field to a typed GetOr
// expression. String operators always read the field as a string (the
// pre-existing record behaviour); comparisons branch on the advisory type
// when known, else on the value's form.
func recordCondLHS(recv, field, op, value, goType string) exprGo {
	// ssql:domain fixed: an advisory type's operand; time and inet take CompareLiteral before it
	switch goType {
	case "int64", "float64":
		return exprGo{Src: fmt.Sprintf("ssql.GetOr(%s, %q, float64(0))", recv, field), Type: exprGoFloat, field: field}
	case "ssql.Int128":
		return exprGo{Src: fmt.Sprintf("ssql.GetOr(%s, %q, ssql.Int128{})", recv, field), Type: exprGoInt128, field: field}
	case "ssql.Decimal":
		return exprGo{Src: fmt.Sprintf("ssql.GetOr(%s, %q, ssql.Decimal{})", recv, field), Type: exprGoDecimal, field: field}
	case "bool":
		return exprGo{Src: fmt.Sprintf("ssql.GetOr(%s, %q, false)", recv, field), Type: exprGoBool, field: field}
	}
	return exprGo{Src: fmt.Sprintf("ssql.GetOr(%s, %q, \"\")", recv, field), Type: exprGoString, field: field}
}

// dedupeImports removes duplicate imports
func dedupeImports(imports []string) []string {
	seen := make(map[string]bool)
	var result []string
	for _, imp := range imports {
		if imp != "" && !seen[imp] {
			seen[imp] = true
			result = append(result, imp)
		}
	}
	return result
}

// clauseNot reports a clause's -not flag: the clause holds when NOT all of
// its conditions hold — De Morgan without the rewrite.
func clauseNot(clause cf.Clause) bool {
	not, _ := clause.Flags["-not"].(bool)
	return not
}

// whereNotNeedsCondition rejects a clause that says -not but has nothing
// to negate: silently matching nothing (NOT true) would be a trap.
func whereNotNeedsCondition(clause cf.Clause) error {
	if clauseNot(clause) && clause.Flags["-if"] == nil && clause.Flags["-if-expr"] == nil && clause.Flags["-if-field"] == nil {
		return fmt.Errorf("where -not needs at least one -if, -if-field or -if-expr in its clause")
	}
	return nil
}

// joinClauseConds renders one clause's AND-ed Go conditions, wrapped in
// !(…) when the clause is negated. Shared by the record and typed emitters.
func joinClauseConds(conds []string, not bool) string {
	var s string
	if len(conds) == 1 {
		s = conds[0]
	} else {
		s = "(" + strings.Join(conds, " && ") + ")"
	}
	if not {
		return "!(" + s + ")"
	}
	return s
}

// whereBody renders the OR of the clauses, negated as a whole by -invert.
// No clauses = match everything (so -invert alone matches nothing).
func whereBody(clauseConds []string, invert bool) string {
	var body string
	switch len(clauseConds) {
	case 0:
		body = "true"
	case 1:
		body = clauseConds[0]
	default:
		body = strings.Join(clauseConds, " || ")
	}
	if invert {
		return "!(" + body + ")"
	}
	return body
}

