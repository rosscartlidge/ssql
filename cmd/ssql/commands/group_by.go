package commands

import (
	"fmt"
	"iter"
	"slices"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// aggSpec represents a built-in aggregation specification
type aggSpec struct {
	function string
	field    string
	result   string
	extra    string // the flag's extra argument, when its aggDef declares one (-string-agg's separator)
}

// exprSpec represents a custom expression aggregation specification
type exprSpec struct {
	expression string
	result     string
}

// RegisterGroupBy registers the group-by subcommand
// declareGroupByOrder is group-by's order declaration (DFC123 §7): a
// reset by default; a consumer under -presorted (contiguous runs) and
// under every aggregate that reads the rows' arrival order — a sort
// feeding those is load-bearing (the optimiser dropped it until DFC156,
// and a fold's SQL form needs that ORDER BY to see the order at all).
func declareGroupByOrder() {
	lib.DeclareOrder("group-by", lib.OrderReset)
	for _, flag := range []string{"-presorted", "-stream-expr", "-first", "-last", "-any", "-string-agg", "-mode", "-arg-max", "-arg-min", "-collect"} {
		lib.DeclareOrderWhenFlag("group-by", flag, lib.OrderConsumes)
	}
}

func RegisterGroupBy(cmd *cf.CommandBuilder) *cf.CommandBuilder {
	// Order behavior (DFC123 §7): destroys record order without consuming
	// it — except under -presorted, which groups contiguous runs and so
	// CONSUMES the order a preceding sort provides (the optimiser used to
	// drop that sort; found by the DFC129 phase-1 gate).
	declareGroupByOrder()

	cmd.Subcommand("group-by").
		Description("Group records by fields and apply aggregations").
		Example("ssql from sales.csv | ssql group-by region", "Get unique values of region field").
		Example("ssql from sales.csv | ssql group-by region -count total", "Count records by region").
		Example("ssql from sales.csv | ssql group-by region -sum amount total_sales", "Sum sales amount by region").
		Example("ssql from data.csv | ssql group-by dept -count num_employees -avg salary avg_salary -sum hours total_hours", "Multiple aggregations in one command").
		Example("ssql from data.csv | ssql group-by dept -collect name all_names", "Collect all names into array per department").
		Example("ssql from events.csv | ssql group-by session -first url landing -last url exit -count-distinct url pages", "First and last in arrival order; distinct count").
		Example("ssql from data.csv | ssql group-by dept -string-agg name ', ' members", "Join the group's values into one string").
		Example("ssql from data.csv | ssql group-by dept -median salary med -percentile salary 0.9 p90 -stddev salary sd -mode city top_city", "Statistics: median, a percentile, sample stddev, most frequent value").
		Example("ssql from data.csv | ssql group-by dept -arg-max name salary top_earner -max salary top_salary", "The name at the highest salary (arg-max name by salary), beside the salary").
		Example("ssql from data.csv | ssql group-by dept -expr 'sum(salary * bonus)' total_comp", "Custom expression aggregation").
		Example("ssql from huge.csv | ssql group-by dept -stream-expr '{s:0}' '{s:s+salary}' 's' total", "Memory-efficient streaming aggregation").
		Example("ssql from data.csv | ssql group-by a_kind z_kind -count count -rollup", "Hierarchical rollup with parent-level counts").
		Example("ssql from data.csv | ssql group-by a_kind z_kind -count count -cube", "Full cube with all combination counts").
		Flag("-generate", "-g").
		Bool().
		Global().
		Help("Generate Go code instead of executing").
		Done().
		Flag("FIELDS").
		String().
		Variadic().
		FieldsFromFlag("").
		Global().
		Help("Fields to group by; with none, the whole input is one group").
		Done().
		Flag("-count").
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Count records (result field name)").
		Done().
		Flag("-sum").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Sum field values (field name, result name)").
		Done().
		Flag("-avg").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Average field values (field name, result name)").
		Done().
		Flag("-min").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Minimum field value (field name, result name)").
		Done().
		Flag("-max").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Maximum field value (field name, result name)").
		Done().
		Flag("-collect").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Collect all field values into array (field name, result name)").
		Done().
		Flag("-first").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("First value in arrival order (field name, result name)").
		Done().
		Flag("-last").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Last value in arrival order (field name, result name)").
		Done().
		Flag("-any").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Any one value from the group — SQL's any_value (field name, result name)").
		Done().
		Flag("-count-distinct").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Number of distinct values — SQL's COUNT(DISTINCT f) (field name, result name)").
		Done().
		Flag("-string-agg").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("sep").
		Completer(cf.NoCompleter{Hint: "<separator>"}).
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Join the group's values with a separator, in arrival order — SQL's string_agg (field name, separator, result name)").
		Done().
		Flag("-median").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Median (continuous quantile, like SQL median / percentile_cont 0.5) (field name, result name)").
		Done().
		Flag("-percentile").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("p").
		Completer(cf.NoCompleter{Hint: "<0..1>"}).
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Continuous P-quantile, 0 ≤ P ≤ 1 — SQL quantile_cont / percentile_cont (field name, P, result name)").
		Done().
		Flag("-stddev").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Sample standard deviation (n-1), like SQL stddev (field name, result name)").
		Done().
		Flag("-variance").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Sample variance (n-1), like SQL variance (field name, result name)").
		Done().
		Flag("-mode").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Most frequent value; ties go to the value seen first (field name, result name)").
		Done().
		Flag("-arg-max").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("by").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Value of FIELD from the record where BY is largest — SQL arg_max(field, by); ties keep the first (field name, by field, result name)").
		Done().
		Flag("-arg-min").
		Arg("field").
		FieldsFromFlag("").
		Done().
		Arg("by").
		FieldsFromFlag("").
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Value of FIELD from the record where BY is smallest — SQL arg_min(field, by); ties keep the first (field name, by field, result name)").
		Done().
		Flag("-expr", "-e").
		Arg("expression").
		Expression().
		Completer(cf.NoCompleter{Hint: "<expression>"}).
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Custom aggregation expression: -expr 'sum(salary * bonus)' total; sum/avg/count over numbers; max/min over numbers, strings or times; first/last in arrival order (-expr 'max(date)' latest, -expr 'first(name)' seen)").
		Done().
		Flag("-stream-expr").
		Arg("init").
		Expression().
		Completer(cf.NoCompleter{Hint: "<init-expr>"}).
		Done().
		Arg("every").
		Expression().
		Completer(cf.NoCompleter{Hint: "<every-expr>"}).
		Done().
		Arg("final").
		Expression().
		Completer(cf.NoCompleter{Hint: "<final-expr>"}).
		Done().
		Arg("result-name").
		Completer(cf.NoCompleter{Hint: "<name>"}).
		Done().
		Accumulate().
		Global().
		Help("Streaming aggregation: -stream-expr '{s:0}' '{s:s+salary}' 's' total").
		Done().
		Flag("-presorted").
		Bool().
		Global().
		Help("Input is presorted by group fields (streaming, O(1) memory per group; a group that returns after another is an error)").
		Done().
		Flag("-spill").
		String().
		Completer(&cf.FileCompleter{DirsOnly: true, Hint: "<DIR>"}).
		Global().
		Help("Out-of-core: sort by the group fields through runs under DIR (see sort -spill), then aggregate as -presorted").
		Done().
		Flag("-memory").
		String().
		Global().
		Help("Run size for -spill: bytes or 512M, 4G (default 1G)").
		Done().
		Flag("-rollup").
		Bool().
		Global().
		Help("Hierarchical rollup: enrich rows with parent-level aggregations").
		Done().
		Flag("-cube").
		Bool().
		Global().
		Help("Full cube: enrich rows with all combination aggregations").
		Done().
		Handler(func(ctx *cf.Context) error {
			var groupByFields []string
			var generate bool

			// Extract group-by fields from variadic positional
			if fieldsVal, ok := ctx.GlobalFlags["FIELDS"]; ok {
				switch v := fieldsVal.(type) {
				case []string:
					groupByFields = v
				case []any:
					for _, item := range v {
						if s, ok := item.(string); ok {
							groupByFields = append(groupByFields, s)
						}
					}
				case string:
					groupByFields = []string{v}
				}
			}

			if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = genVal.(bool)
			}

			// Decode all aggregation + modifier flags once. The same
			// helper feeds the codegen path (and, later, the schema
			// rule), so the flag-shape decoding lives in one place.
			specs := parseGroupBySpecs(ctx)
			rollup, cube, presorted := specs.rollup, specs.cube, specs.presorted

			// Empty group-by fields means "single group spanning all rows"
			// (SQL `GROUP BY ()`) — useful for `group-by -count n` to get
			// a single total. Rollup/cube need at least one field
			// because the grouping-set logic depends on it.
			// With no field and no aggregate there is nothing to do: exec
			// printed one empty record and typed codegen failed with
			// "Subset: projection produced an empty schema" (Peter's Mac,
			// 2026-12-18, `from emp.csv | group-by` then Ctrl-X g).
			// Refused here, before the mode split, so every lane says so.
			if len(groupByFields) == 0 && len(specs.aggs)+len(specs.exprs)+len(specs.streamExprs) == 0 {
				return fmt.Errorf("group-by: nothing to group or compute: give fields to group by, an aggregate (e.g. -count n, -sum salary total), or both")
			}

			if (rollup || cube) && len(groupByFields) == 0 {
				return fmt.Errorf("-rollup/-cube requires at least one group-by field")
			}

			if rollup && cube {
				return fmt.Errorf("cannot use both -rollup and -cube; choose one")
			}

			if presorted && (rollup || cube) {
				return fmt.Errorf("-presorted cannot be combined with -rollup or -cube")
			}
			if _, err := parseSpillSpec(ctx); err != nil {
				return err
			}
			if specs.spill.active() && (rollup || cube || len(groupByFields) == 0) {
				return fmt.Errorf("-spill needs group-by fields to sort by and cannot be combined with -rollup or -cube")
			}

			// Check if generation is enabled (flag or env var)
			if shouldGenerate(generate) {
				return generateGroupByCode(ctx, groupByFields)
			}

			// Aggregation specs were decoded above by parseGroupBySpecs.
			aggSpecs, exprSpecs, streamExprSpecs := specs.aggs, specs.exprs, specs.streamExprs

			// Read JSONL from stdin (with schema if present)
			schemaAndRecords := lib.ReadJSONLWithSchema(ctx.Stdin())
			records := schemaAndRecords.Records
			inputSchema := schemaAndRecords.Schema

			// Validate field names against schema
			var fieldsToValidate []string
			fieldsToValidate = append(fieldsToValidate, groupByFields...)
			for _, spec := range aggSpecs {
				fieldsToValidate = append(fieldsToValidate, aggInputFields(spec)...) // FIELD and -arg-*'s BY; count has none
			}
			if err := validateFieldsSchemaHint(inputSchema, fieldsToValidate, "group-by", func(missing []string) string {
				if h := countTookAFieldHint(inputSchema, aggSpecs, missing); h != "" {
					return h
				}
				return dashlessFlagHint("group-by", missing)
			}); err != nil {
				return err
			}
			if err := validateAggSpecs(aggSpecs); err != nil {
				return err
			}
			var exprChecks []exprCheck
			for _, e := range exprSpecs {
				exprChecks = append(exprChecks, aggExprCheck(e.expression))
			}
			for _, e := range streamExprSpecs {
				exprChecks = append(exprChecks, foldExprCheck(e.initExpr, e.everyExpr, e.finalExpr))
			}
			if err := checkExprFields(inputSchema, "group-by", exprChecks); err != nil {
				return err
			}

			// Check if we have any aggregations
			hasAnyAgg := len(aggSpecs) > 0 || len(exprSpecs) > 0 || len(streamExprSpecs) > 0

			// Validate rollup/cube requires aggregations
			if (rollup || cube) && !hasAnyAgg {
				return fmt.Errorf("-rollup/-cube requires at least one aggregation (-count, -sum, etc.)")
			}
			// Schema mode answers here, after the checks exec makes: before
			// them, `group-by department` passed silently (DFC170).
			if schemaMode() {
				// The header exec builds from the same parsed specs; an
				// expression's type comes from the first row, so it is
				// "any" here.
				out, _ := groupByOutputSchema(inputSchema, groupByFields, specs, "any")
				return writeSchemaAnswer(ctx, out)
			}

			// Rollup/cube path: use ssql.Rollup()
			if (rollup || cube) && hasAnyAgg {
				mode := ssql.RollupHierarchical
				if cube {
					mode = ssql.RollupCube
				}

				var aggregations []ssql.NamedAgg
				for _, spec := range aggSpecs {
					agg, err := buildAggregator(spec)
					if err != nil {
						return err
					}
					aggregations = append(aggregations, ssql.NamedAgg{Name: spec.result, Fn: agg})
				}
				for _, spec := range exprSpecs {
					aggregations = append(aggregations, ssql.NamedAgg{Name: spec.result, Fn: ssql.ExprAgg(spec.expression)})
				}

				config := ssql.RollupConfig{
					Fields:  groupByFields,
					Ordered: aggregations, // the order named: the schema header's
					Mode:    mode,
				}

				result := ssql.Rollup(config)(records)

				var outputSchema *lib.Schema
				var exprResultNames []string
				if inputSchema != nil {
					outputSchema, exprResultNames = groupByOutputSchema(inputSchema, groupByFields, specs, "float") // expressions typed from the first row below
				}

				if err := writeJSONLTypedFromFirstRow(ctx.Stdout(), outputSchema, exprResultNames, result); err != nil {
					return fmt.Errorf("writing output: %w", err)
				}
				return nil
			}

			// If no aggregations, output unique groupings (DISTINCT on grouped fields)
			if !hasAnyAgg {
				// Build key function for distinct
				keyFn := func(r ssql.Record) string {
					var parts []string
					for _, field := range groupByFields {
						parts = append(parts, fmt.Sprintf("%v", ssql.GetOr(r, field, "")))
					}
					return strings.Join(parts, "\x00")
				}

				// Build set of fields to keep
				keepFields := make(map[string]bool)
				for _, field := range groupByFields {
					keepFields[field] = true
				}

				// Get distinct records and project only grouped fields
				distinct := ssql.DistinctBy(keyFn)(records)
				projected := ssql.Select(func(r ssql.Record) ssql.Record {
					mut := r.ToMutable()
					for k := range r.All() {
						if !keepFields[k] {
							mut = mut.Delete(k)
						}
					}
					return mut.Freeze()
				})(distinct)

				// Build output schema with only group-by fields
				var outputSchema *lib.Schema
				if inputSchema != nil {
					outputSchema = lib.NewSchema()
					for _, field := range groupByFields {
						if inputSchema.HasFieldOrPath(field) {
							outputSchema.AddField(field, keyWireType(inputSchema, field))
						}
					}
				}

				if err := lib.WriteJSONLWithSchema(ctx.Stdout(), outputSchema, projected); err != nil {
					return fmt.Errorf("writing output: %w", err)
				}
				return nil
			}

			// Standard path: use ssql.GroupByFields + ssql.Aggregate
			// Supports built-in aggregations (-count, -sum, etc.), expressions (-expr),
			// and streaming expressions (-stream-expr) via ssql.StreamExprAgg()
			var grouped iter.Seq[ssql.Record]
			if specs.spill.active() {
				// -spill: the out-of-core sort on the group fields, then the
				// presorted streaming aggregation — one implementation, no
				// new aggregation code (DFC137 §1.3)
				f, err := spillSort(groupOrderBy(groupByFields), specs.spill)
				if err != nil {
					return err
				}
				records = f(records)
				presorted = true
			}
			if presorted {
				grouped = ssql.StreamGroupByFields("_group", groupByFields...)(records)
			} else {
				grouped = ssql.GroupByFields("_group", groupByFields...)(records)
			}

			// Build aggregations map
			var aggregations []ssql.NamedAgg
			for _, spec := range aggSpecs {
				agg, err := buildAggregator(spec)
				if err != nil {
					return err
				}
				aggregations = append(aggregations, ssql.NamedAgg{Name: spec.result, Fn: agg})
			}
			// Add expression aggregations using ssql.ExprAgg()
			for _, spec := range exprSpecs {
				aggregations = append(aggregations, ssql.NamedAgg{Name: spec.result, Fn: ssql.ExprAgg(spec.expression)})
			}
			// Add streaming expression aggregations using ssql.StreamExprAgg()
			for _, spec := range streamExprSpecs {
				aggregations = append(aggregations, ssql.NamedAgg{Name: spec.result, Fn: ssql.StreamExprAgg(spec.initExpr, spec.everyExpr, spec.finalExpr)})
			}

			// Apply Aggregate, results in the order named (the schema header's)
			aggregated := ssql.AggregateOrdered("_group", aggregations)(grouped)

			var outputSchema *lib.Schema
			var exprResultNames []string
			if inputSchema != nil {
				outputSchema, exprResultNames = groupByOutputSchema(inputSchema, groupByFields, specs, "float") // expressions typed from the first row below
			}

			// Write output as JSONL (preserving schema if present)
			if err := writeJSONLTypedFromFirstRow(ctx.Stdout(), outputSchema, exprResultNames, aggregated); err != nil {
				return fmt.Errorf("writing output: %w", err)
			}

			return nil
		}).
		Done()
	return cmd
}

// generateGroupByCode generates Go code for the group-by command
func generateGroupByCode(ctx *cf.Context, groupByFields []string) error {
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

	// Get input variable from last fragment
	var inputVar string
	var prevSchema *lib.TypedSchema
	if len(fragments) > 0 {
		inputVar = fragments[len(fragments)-1].Var
		prevSchema = fragments[len(fragments)-1].OutputTypedSchema
	} else {
		inputVar = "records"
	}

	// Empty group-by fields means "single group spanning all rows"
	// (SQL `GROUP BY ()`) — generates code that emits one summary row
	// with just the aggregation result fields.

	// Decode all aggregation + modifier flags (shared with the exec
	// handler via parseGroupBySpecs — single decode point).
	specs := parseGroupBySpecs(ctx)
	aggSpecs, exprSpecs, streamExprSpecs := specs.aggs, specs.exprs, specs.streamExprs
	rollup, cube, presorted := specs.rollup, specs.cube, specs.presorted

	if rollup && cube {
		return fmt.Errorf("cannot use both -rollup and -cube; choose one")
	}
	if presorted && (rollup || cube) {
		return fmt.Errorf("-presorted cannot be combined with -rollup or -cube")
	}
	if _, err := parseSpillSpec(ctx); err != nil {
		return err
	}
	if specs.spill.active() && (rollup || cube || len(groupByFields) == 0) {
		return fmt.Errorf("-spill needs group-by fields to sort by and cannot be combined with -rollup or -cube")
	}
	if err := validateAggSpecs(aggSpecs); err != nil {
		return err
	}
	var checkFields []string // the keys and every aggregate's input, for the record lane's runtime check
	checkFields = append(checkFields, groupByFields...)
	for _, spec := range aggSpecs {
		checkFields = append(checkFields, aggInputFields(spec)...)
	}

	// Typed-mode branch — emits typed.GroupBy (or typed.GroupByParallel
	// in parallel mode) with a synthesized aggregator and a derived
	// result struct. -expr aggregations lower via the patcher normal
	// form to MERGEABLE accumulator fields (expr-transpiler Phase 3;
	// keeps the parallel form); -stream-expr folds lower to accumulator
	// fields too but force the serial form (Phase 2; fold state is not
	// mergeable). -rollup / -cube have their own emitter (typed_rollup.go).
	// Phase B fall-throughs: prevSchema==nil → Record-mode upstream;
	// an expression shape a typed struct can't hold → record path
	// below, with the reason surfaced under -explain.
	var typedFallbackNotes []string
	if typedMode() && prevSchema != nil && specs.spill.active() {
		typedFallbackNotes = append(typedFallbackNotes, "record fallback (-spill: the out-of-core sort has no typed form)")
	} else if typedMode() && prevSchema != nil {
		if rollup || cube {
			// Native typed rollup: a parallel detail group-by whose
			// per-group result is the mergeable aggregation STATE, then
			// typed.RollupEnrich merges detail groups into every grouping
			// set (typed_rollup.go). Aggregations without a Merge
			// (-collect, expressions) eject to the record path below —
			// the planner inserts the typed→Record boundary, so the
			// typed (parallel) upstream is kept.
			mode := ssql.RollupHierarchical
			if cube {
				mode = ssql.RollupCube
			}
			handled, reason, err := emitTypedRollup(inputVar, prevSchema, groupByFields, aggSpecs, exprSpecs, streamExprSpecs, mode)
			if handled || err != nil {
				return err
			}
			typedFallbackNotes = append(typedFallbackNotes, fmt.Sprintf("record fallback (%s)", reason))
		} else if len(aggSpecs) == 0 && len(exprSpecs) == 0 && len(streamExprSpecs) == 0 {
			// 'group-by FIELDS' with no aggregations is semantically
			// equivalent to `include FIELDS | distinct` — project to
			// the kept fields and dedupe. Emit two fragments rather
			// than a third dedicated codepath: the projection
			// (Subset struct + typed.Select) and a typed.Distinct on
			// the projected stream. typed.Distinct is iter.Seq-only,
			// so the planner inserts a Stream.Serial() boundary
			// upstream when needed.
			projVar, perr := emitTypedProjection("include", "Subset", inputVar, prevSchema, groupByFields, false, nil, fragments)
			if perr != nil {
				return perr
			}
			// emitTypedProjection wrote a fragment with Var "included"
			// and OutputTypedSchema = the subset schema. Append the
			// distinct stage referencing it.
			derived, _, derr := buildDerivedSchema(prevSchema, "Subset", groupByFields, false, nil)
			if derr != nil {
				return lib.WriteErrorAndExit(getCommandString(), derr)
			}
			groupedVar := "grouped"
			// Dual templates: DistinctParallel keeps the upstream
			// Stream parallel (per-shard dedupe, tiny serial merge —
			// the SerialOnly form cost 6.7s vs 1.5s on 14.6M parquet
			// rows); the planner downgrades to the serial Distinct
			// when the upstream is already iter.Seq.
			parallelCode := fmt.Sprintf("%s := typed.DistinctParallel(%s, func(r %s) %s { return r })",
				groupedVar, projVar, derived.TypeName, derived.TypeName)
			serialCode := fmt.Sprintf("%s := typed.Distinct(func(r %s) %s { return r })(%s)",
				groupedVar, derived.TypeName, derived.TypeName, projVar)
			// Empty Command on the second fragment: both fragments
			// belong to the same source command (`ssql group-by FIELD`),
			// and the assembler builds the pipeline-comment list from
			// each fragment's Command — recording the same command
			// twice would duplicate it in the output header.
			distinctFrag := lib.NewStmtFragment(groupedVar, projVar, parallelCode,
				[]string{"github.com/rosscartlidge/ssql/v4/typed"}, "")
			distinctFrag.InputTypedSchema = derived
			distinctFrag.OutputTypedSchema = derived
			distinctFrag.Capabilities = &lib.Capabilities{
				Accepts: lib.ShapeStream, Produces: lib.ShapeSeqTyped,
			}
			distinctFrag.AltCodeIfSeq = serialCode
			distinctFrag.AltImportsIfSeq = []string{"github.com/rosscartlidge/ssql/v4/typed"}
			distinctFrag.AltCapabilitiesIfSeq = &lib.Capabilities{
				Accepts: lib.ShapeSeqTyped, Produces: lib.ShapeSeqTyped,
			}
			return lib.WriteCodeFragment(distinctFrag)
		} else {
			// emitTypedGroupBy now always emits dual templates (parallel
			// + serial) for non-presorted, and the planner picks per
			// pipeline. -presorted and -stream-expr force SerialOnly
			// (GroupByOrdered needs contiguous keys; fold state is not
			// mergeable), single-template emission. The `useParallel` arg
			// is vestigial now — kept for API stability but ignored.
			var aggFieldNames []string
			for _, s := range aggSpecs {
				aggFieldNames = append(aggFieldNames, s.field)
			}
			if nestedPathIn(prevSchema, append(append([]string{}, groupByFields...), aggFieldNames...)...) {
				// A dotted path into a nested value (addr.city) has no typed
				// form: record mode resolves it (DFC144 Level 2).
				typedFallbackNotes = append(typedFallbackNotes, "record fallback (a dotted path into a nested value)")
			} else {
				handled, reason, err := emitTypedGroupBy(inputVar, prevSchema, groupByFields, aggSpecs, exprSpecs, streamExprSpecs, presorted, true)
				if handled || err != nil {
					return err
				}
				typedFallbackNotes = append(typedFallbackNotes, fmt.Sprintf("record fallback (%s)", reason))
			}
		}
	}

	// Rollup/cube code generation path
	if (rollup || cube) && (len(aggSpecs) > 0 || len(exprSpecs) > 0 || len(streamExprSpecs) > 0) {
		modeStr := "ssql.RollupHierarchical"
		if cube {
			modeStr = "ssql.RollupCube"
		}

		// Build fields list
		var fieldsList strings.Builder
		for i, field := range groupByFields {
			if i > 0 {
				fieldsList.WriteString(", ")
			}
			fieldsList.WriteString(fmt.Sprintf("%q", field))
		}

		// Build aggregations map
		var aggLines strings.Builder
		first := true
		for _, spec := range aggSpecs {
			if !first {
				aggLines.WriteString(",\n")
			}
			first = false
			aggLines.WriteString(fmt.Sprintf("\t\t\t{Name: %q, Fn: %s}", spec.result, generateAggregatorCode(spec)))
		}
		for _, spec := range exprSpecs {
			if !first {
				aggLines.WriteString(",\n")
			}
			first = false
			aggLines.WriteString(fmt.Sprintf("\t\t\t{Name: %q, Fn: ssql.ExprAgg(%q)}", spec.result, spec.expression))
		}
		for _, spec := range streamExprSpecs {
			if !first {
				aggLines.WriteString(",\n")
			}
			first = false
			aggLines.WriteString(fmt.Sprintf("\t\t\t{Name: %q, Fn: ssql.StreamExprAgg(%q, %q, %q)}", spec.result, spec.initExpr, spec.everyExpr, spec.finalExpr))
		}

		filter := fmt.Sprintf(`ssql.Rollup(ssql.RollupConfig{
		Fields: []string{%s},
		Ordered: []ssql.NamedAgg{
%s,
		},
		Mode: %s,
	})`, fieldsList.String(), aggLines.String(), modeStr)
		code := fmt.Sprintf("rollupResult := %s(%s)", checkedFilter(fragments, "group-by", checkFields, filter), inputVar)

		frag := lib.NewStmtFragment("rollupResult", inputVar, code, nil, getCommandString())
		frag.PlanNotes = typedFallbackNotes
		return lib.WriteCodeFragment(frag)
	}

	// If no aggregations at all, generate code for DISTINCT on grouped
	// fields. Must emit a SINGLE Filter expression (the record-mode
	// assembler runs extractFilter() over each stmt's Code, which only
	// understands `var := filter(input)`); ssql.Chain glues the
	// DistinctBy + Select projection into one filter.
	if len(aggSpecs) == 0 && len(exprSpecs) == 0 && len(streamExprSpecs) == 0 {
		// Inline the distinct-key extraction. Each field becomes one
		// %v slot in a fmt.Sprintf — short, no closure-captured slice.
		var keyParts []string
		for _, field := range groupByFields {
			keyParts = append(keyParts, fmt.Sprintf("ssql.GetOr(r, %q, \"\")", field))
		}
		var keyFmt strings.Builder
		for i := range groupByFields {
			if i > 0 {
				keyFmt.WriteString("\\x00")
			}
			keyFmt.WriteString("%v")
		}
		// Field-keep check: a small switch instead of a per-record map
		// allocation. Cheap and inline.
		var keepCases strings.Builder
		for _, field := range groupByFields {
			keepCases.WriteString(fmt.Sprintf("\n\t\t\tcase %q:\n\t\t\t\tcontinue", field))
		}

		check := "" // the record lane's runtime check, first in the chain
		if len(checkFields) > 0 {
			check = "\n\t\tssql.RequireFields(\"group-by\", " + quotedList(dedupeStrings(checkFields)) + "),"
		}
		code := fmt.Sprintf(`grouped := ssql.Chain(%s
		ssql.DistinctBy(func(r ssql.Record) string {
			return fmt.Sprintf("%s", %s)
		}),
		ssql.Select(func(r ssql.Record) ssql.Record {
			mut := r.ToMutable()
			for k := range r.All() {
				switch k {%s
				}
				mut = mut.Delete(k)
			}
			return mut.Freeze()
		}),
	)(%s)`,
			check,
			keyFmt.String(),
			strings.Join(keyParts, ", "),
			keepCases.String(),
			inputVar,
		)

		frag := lib.NewStmtFragment("grouped", inputVar, code, []string{"fmt"}, getCommandString())
		return lib.WriteCodeFragment(frag)
	}

	// Standard path: Generate TWO fragments for GroupByFields + Aggregate
	// Both built-in aggregations (-count, -sum, etc.) and expressions (-expr) use this path

	// -spill: the out-of-core sort on the group fields first, then the
	// presorted streaming group-by over it
	if specs.spill.active() {
		frag := spillSortFragment("spilled", inputVar, groupOrderBy(groupByFields), specs.spill, "")
		frag.PlanNotes = typedFallbackNotes
		typedFallbackNotes = nil
		if err := lib.WriteCodeFragment(frag); err != nil {
			return fmt.Errorf("writing spill fragment: %w", err)
		}
		inputVar = "spilled"
		presorted = true
	}

	// Fragment 1: GroupByFields (or StreamGroupByFields if presorted)
	groupFunc := "ssql.GroupByFields"
	if presorted {
		groupFunc = "ssql.StreamGroupByFields"
	}
	groupFilter := fmt.Sprintf("%s(\"_group\"", groupFunc)
	for _, field := range groupByFields {
		groupFilter += fmt.Sprintf(", %q", field)
	}
	groupFilter += ")"
	groupCode := fmt.Sprintf("grouped := %s(%s)", checkedFilter(fragments, "group-by", checkFields, groupFilter), inputVar)

	frag1 := lib.NewStmtFragment("grouped", inputVar, groupCode, nil, getCommandString())
	frag1.PlanNotes = typedFallbackNotes
	if err := lib.WriteCodeFragment(frag1); err != nil {
		return fmt.Errorf("writing GroupByFields fragment: %w", err)
	}

	// Fragment 2: Aggregate
	// Note: Empty command string since this is part of the same CLI command as Fragment 1
	var aggCode strings.Builder
	aggCode.WriteString("aggregated := ssql.AggregateOrdered(\"_group\", []ssql.NamedAgg{\n")
	first := true
	for _, spec := range aggSpecs {
		if !first {
			aggCode.WriteString(",\n")
		}
		first = false
		aggCode.WriteString(fmt.Sprintf("\t\t{Name: %q, Fn: %s}", spec.result, generateAggregatorCode(spec)))
	}
	// Add expression aggregations using ssql.ExprAgg()
	for _, spec := range exprSpecs {
		if !first {
			aggCode.WriteString(",\n")
		}
		first = false
		aggCode.WriteString(fmt.Sprintf("\t\t{Name: %q, Fn: ssql.ExprAgg(%q)}", spec.result, spec.expression))
	}
	// Add streaming expression aggregations using ssql.StreamExprAgg()
	for _, spec := range streamExprSpecs {
		if !first {
			aggCode.WriteString(",\n")
		}
		first = false
		aggCode.WriteString(fmt.Sprintf("\t\t{Name: %q, Fn: ssql.StreamExprAgg(%q, %q, %q)}", spec.result, spec.initExpr, spec.everyExpr, spec.finalExpr))
	}
	aggCode.WriteString(",\n\t})(grouped)")

	frag2 := lib.NewStmtFragment("aggregated", "grouped", aggCode.String(), nil, "")
	// Populate OutputRecordFields so downstream `to table` codegen
	// can match the column order the CLI pipeline produces (group-by
	// fields first, then aggregations in the order they were
	// declared on the command line). Without this, the generated
	// program goes through ssql.GroupByFields → MutableRecord →
	// alphabetical-sorted schema, and the table renders columns in
	// alphabetical order — different from the CLI pipeline's
	// JSONL-schema-driven order.
	outputFields := append([]string{}, groupByFields...)
	for _, spec := range aggSpecs {
		outputFields = append(outputFields, spec.result)
	}
	for _, spec := range exprSpecs {
		outputFields = append(outputFields, spec.result)
	}
	for _, spec := range streamExprSpecs {
		outputFields = append(outputFields, spec.result)
	}
	frag2.OutputRecordFields = outputFields
	return lib.WriteCodeFragment(frag2)
}

// generateAggregatorCode emits the record-codegen expression for a
// built-in aggregate (aggDefs, DFC129 §6).
func generateAggregatorCode(spec aggSpec) string {
	d, ok := aggDefByFn(spec.function)
	if !ok {
		return ""
	}
	return d.code(spec.field, spec.extra)
}

// hasAggFn reports whether any spec uses the named aggregate.
func hasAggFn(specs []aggSpec, fn string) bool {
	for _, s := range specs {
		if s.function == fn {
			return true
		}
	}
	return false
}

// buildMapLiteral builds a Go map literal string like: "field1": true, "field2": true
func buildMapLiteral(fields []string) string {
	var parts []string
	for _, field := range fields {
		parts = append(parts, fmt.Sprintf("%q: true", field))
	}
	return strings.Join(parts, ", ")
}

// computeGroupingSetsForSchema mirrors ssql.computeGroupingSets for schema building.
func computeGroupingSetsForSchema(fields []string, mode ssql.RollupMode) [][]string {
	switch mode {
	case ssql.RollupCube:
		n := len(fields)
		sets := make([][]string, 0, 1<<n)
		for mask := range 1 << n {
			var subset []string
			for i := range n {
				if mask&(1<<i) != 0 {
					subset = append(subset, fields[i])
				}
			}
			sets = append(sets, subset)
		}
		return sets
	default: // RollupHierarchical
		sets := make([][]string, len(fields)+1)
		sets[0] = []string{}
		for i := 1; i <= len(fields); i++ {
			sets[i] = make([]string, i)
			copy(sets[i], fields[:i])
		}
		return sets
	}
}

// groupingSetPrefixForSchema mirrors ssql.groupingSetPrefix for schema building.
func groupingSetPrefixForSchema(fields []string) string {
	if len(fields) == 0 {
		return ""
	}
	return strings.Join(fields, "_") + "_"
}

// groupOrderBy is the ascending sort on the group fields that -spill
// performs before the presorted aggregation.
func groupOrderBy(fields []string) []ssql.OrderField {
	out := make([]ssql.OrderField, len(fields))
	for i, f := range fields {
		out[i] = ssql.OrderField{Field: f}
	}
	return out
}

// keyWireType is a group key's wire type: the input column's, or "any"
// for a dotted path into a nested value (addr.city), which the header
// cannot type but must still name (DFC144 Level 2).
func keyWireType(in *lib.Schema, field string) string {
	if t := in.TypeOf(field); t != "" {
		return t
	}
	return "any"
}

// groupByOutputSchema is group-by's output header from its parsed specs:
// the keys present in the input with their types, then per grouping set
// (one, unprefixed, without -rollup/-cube) each aggregate's result with
// its registry type and each expression's result as exprType. Exec passes
// "float" and refines the expressions from the first row; schema mode
// passes "any", having no row (DFC170: it re-parsed argv by hand before,
// and ordered an -expr result ahead of a -count exec wrote first). It
// returns the expression results' names for that refinement. An unknown
// input (nil) still has the keys and results the arguments name, typed
// "any" where the input would have said.
func groupByOutputSchema(in *lib.Schema, keys []string, specs groupBySpecs, exprType string) (*lib.Schema, []string) {
	lookup := in
	if lookup == nil {
		lookup = lib.NewSchema()
	}
	out := lib.NewSchema()
	for _, field := range keys {
		switch {
		case in == nil:
			out.AddField(field, "any")
		case in.HasFieldOrPath(field):
			out.AddField(field, keyWireType(in, field))
		}
	}
	prefixes := []string{""}
	grouping := specs.rollup || specs.cube
	if grouping {
		mode := ssql.RollupHierarchical
		if specs.cube {
			mode = ssql.RollupCube
		}
		prefixes = nil
		for _, set := range computeGroupingSetsForSchema(keys, mode) {
			prefixes = append(prefixes, groupingSetPrefixForSchema(set))
		}
	}
	var exprNames []string
	for _, prefix := range prefixes {
		for _, spec := range specs.aggs {
			out.AddField(prefix+spec.result, aggWireType(spec, lookup))
		}
		for _, spec := range specs.exprs {
			out.AddField(prefix+spec.result, exprType)
			exprNames = append(exprNames, prefix+spec.result)
		}
		if grouping {
			continue // a rollup has no streaming results
		}
		for _, spec := range specs.streamExprs {
			out.AddField(prefix+spec.result, exprType)
			exprNames = append(exprNames, prefix+spec.result)
		}
	}
	return out, exprNames
}

// countTookAFieldHint: `-count order_id count` (SQL's COUNT(col) habit)
// leaves "count" a stray group-by field, because -count takes only the
// result's name and took order_id. The dashless guess ("count looks like
// the -count flag; flags need the dash") sent the FAQ's model the wrong
// way twice (DFC169 §11.3, 2026-11-21). When a -count result names an
// input column and "count" is missing, say what -count took.
func countTookAFieldHint(schema *lib.Schema, aggs []aggSpec, missing []string) string {
	if schema == nil || !slices.Contains(missing, "count") {
		return ""
	}
	for _, spec := range aggs {
		if spec.function == "count" && schema.HasFieldOrPath(spec.result) {
			return fmt.Sprintf(" — -count takes only the new column's name (it counts rows), so it took %q and left \"count\" as a group-by field; did you mean -count count?", spec.result)
		}
	}
	return ""
}
