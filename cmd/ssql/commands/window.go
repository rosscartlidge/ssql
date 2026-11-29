package commands

import (
	"time"
	"os"
	"fmt"
	"slices"
	"strconv"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// RegisterWindow registers the window subcommand
func RegisterWindow(cmd *cf.CommandBuilder) *cf.CommandBuilder {
	w := cmd.Subcommand("window").
		Description("Apply SQL-style window functions without collapsing rows").
		Example("ssql from data.csv | ssql window -row-number rn -order salary -desc", "Number rows by salary descending").
		Example("ssql from sales.csv | ssql window -sum revenue running_total -partition dept -order date", "Running total per department").
		Example("ssql from data.csv | ssql window -lag price 1 prev_price -order date", "Previous row's value").
		Example("ssql from range 10 | ssql window -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib", "A running fold (init, every, final): Fibonacci, one row per step").
		ClauseDescription("Each clause defines a separate window (partition/order/frame)").

		// Global flags
		Flag("-generate", "-g").
			Bool().
			Global().
			Help("Generate Go code instead of executing").
			Done().

		Flag("-presorted").
			Bool().
			Global().
			Help("Input is presorted by partition+order fields (streaming, O(1) memory per partition; a partition that returns or an order that goes backwards is an error)").
			Done().

		// Local flags (clause-scoped)
		Flag("-partition").
			String().
			FieldsFromFlag("").
			Accumulate().
			Local().
			Help("Partition field (repeatable, like SQL PARTITION BY)").
			Done().

		Flag("-order").
			String().
			FieldsFromFlag("").
			Accumulate().
			Local().
			Help("Order field (repeatable, like SQL ORDER BY). Without it the frame runs over the rows as they arrive (an upstream sort's order, or the file's), which SQL cannot see: generate sql refuses an order-dependent window without -order (a frame unbounded both ways, -preceding -1 -following -1, is the whole partition and needs none)").
			Done().

		Flag("-desc").
			Bool().
			Local().
			Help("Sort descending (use +desc for ascending)").
			Done().

		Flag("-preceding").
			Int().
			Local().
			Default(-1).
			Help("Rows before current row (-1 = unbounded, default: -1)").
			Done().

		Flag("-range-preceding").
			String().
			Local().
			Help("RANGE frame: rows whose -order value is within VALUE below this row's (a number, or a duration like 5m/2h/7d for a time field; 'unbounded'); needs exactly one -order field").
			Done().

		Flag("-range-following").
			String().
			Local().
			Help("RANGE frame: rows whose -order value is within VALUE above this row's (number or duration; 'unbounded'; default 0 = the row and its peers)").
			Done().

		Flag("-following").
			Int().
			Local().
			Default(0).
			Help("Rows after current row (-1 = unbounded, default: 0)").
			Done().

		// Ranking functions
		Flag("-row-number").
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("ROW_NUMBER() → result field").
			Done().

		Flag("-rank").
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("RANK() → result field").
			Done().

		Flag("-dense-rank").
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("DENSE_RANK() → result field").
			Done().

		Flag("-ntile").
			Arg("n").
				Completer(&cf.NoCompleter{Hint: "<n>"}).
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("NTILE(n) → result field").
			Done().

		Flag("-percent-rank").
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("PERCENT_RANK() → result field").
			Done().

		Flag("-cume-dist").
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("CUME_DIST() → result field: fraction of the partition with an order value ≤ this row's").
			Done().

		Flag("-count-field").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Windowed COUNT(field) → result field: rows in the frame where the field is present (-count is COUNT(*))").
			Done().

		Flag("-nth-value").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("n").
				Completer(&cf.NoCompleter{Hint: "<n>"}).
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("NTH_VALUE(field, n) → result field: the n-th row of the frame (1-based), absent until the frame has n rows").
			Done().

		Flag("-lag-default").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("n").
				Completer(&cf.NoCompleter{Hint: "<offset>"}).
				Done().
			Arg("default").
				Completer(&cf.NoCompleter{Hint: "<default>"}).
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("LAG(field, n, default) → result field: the default stands in where there is no earlier row").
			Done().

		Flag("-lead-default").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("n").
				Completer(&cf.NoCompleter{Hint: "<offset>"}).
				Done().
			Arg("default").
				Completer(&cf.NoCompleter{Hint: "<default>"}).
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("LEAD(field, n, default) → result field: the default stands in where there is no later row").
			Done().

		// Offset functions
		Flag("-lag").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("n").
				Completer(&cf.NoCompleter{Hint: "<offset>"}).
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("LAG(field, n) → result field").
			Done().

		Flag("-lead").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("n").
				Completer(&cf.NoCompleter{Hint: "<offset>"}).
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("LEAD(field, n) → result field").
			Done().

		Flag("-first").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("FIRST_VALUE(field) → result field").
			Done().

		Flag("-last").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("LAST_VALUE(field) → result field").
			Done().

		// Aggregate window functions
		Flag("-sum").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Windowed SUM(field) → result field").
			Done().

		Flag("-avg").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Windowed AVG(field) → result field").
			Done().

		Flag("-count").
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Windowed COUNT(*) → result field").
			Done().

		Flag("-min").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Windowed MIN(field) → result field").
			Done().

		Flag("-max").
			Arg("field").
				FieldsFromFlag("").
				Done().
			Arg("result").
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Windowed MAX(field) → result field").
			Done().

		// A fold over the frame: group-by's -stream-expr grammar. Over the
		// default frame the state carries from row to row — a recurrence.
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
				Completer(&cf.NoCompleter{Hint: "<result-field>"}).
				Done().
			Accumulate().
			Local().
			Help("Fold INIT EVERY FINAL over the frame → result field: state = INIT, state = EVERY for each row (fields shadow state), FINAL is the row's value; over the default frame a running fold, so '{a:0, b:1}' '{a:b, b:a+b}' 'b' is Fibonacci").
			Done()

	// Every other registry aggregate over the frame (DFC130 unit 2):
	// -stddev, -variance, -median, -percentile, -count-distinct,
	// -string-agg, -mode, -arg-max, -arg-min — declared from aggDefs so the
	// grammar is the group-by grammar.
	w = addWindowRegistryFlags(w)

	w.Handler(func(ctx *cf.Context) error {
			var generate bool
			if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = genVal.(bool)
			}
			var presorted bool
			if psVal, ok := ctx.GlobalFlags["-presorted"]; ok {
				presorted = psVal.(bool)
			}

			// Parse all clauses into WindowConfigs
			configs, err := parseWindowClauses(ctx.Clauses)
			if err != nil {
				return err
			}

			// Validate: need at least one window function spec
			totalSpecs := 0
			for _, cfg := range configs {
				totalSpecs += len(cfg.Specs)
			}
			if totalSpecs == 0 {
				return fmt.Errorf("window requires at least one window function (e.g., -row-number rn, -sum field result)")
			}

			if shouldGenerate(generate) {
				return generateWindowCode(configs, presorted)
			}

			// Read JSONL from stdin
			schemaAndRecords := lib.ReadJSONLWithSchema(ctx.Stdin())
			records := schemaAndRecords.Records
			inputSchema := schemaAndRecords.Schema

			// Validate partition and order field names against schema
			var windowFields []string
			for _, cfg := range configs {
				windowFields = append(windowFields, cfg.PartitionBy...)
				for _, o := range cfg.OrderBy {
					windowFields = append(windowFields, o.Field)
				}
			}
			// …and the fields the FUNCTIONS read: `window -sum nosuchfield
			// total` summed nothing and exited 0 (DFC133 crash sweep). Each
			// function describes its own input (DescribeWindowFunc); the
			// registry says whether an aggregate's extra argument is a field.
			for _, cfg := range configs {
				for _, spec := range cfg.Specs {
					d := ssql.DescribeWindowFunc(spec.Function)
					if d.Field != "" {
						windowFields = append(windowFields, d.Field)
					}
					if d.Agg != nil {
						if d.Agg.Field != "" {
							windowFields = append(windowFields, d.Agg.Field)
						}
						if def, ok := aggDefByFn(d.Agg.Name); ok && def.extraIsField && d.Agg.Extra != "" {
							windowFields = append(windowFields, d.Agg.Extra)
						}
					}
				}
			}
			if err := validateFieldsSchema(inputSchema, windowFields, "window"); err != nil {
				return err
			}
			var exprChecks []exprCheck
			for _, clause := range ctx.Clauses {
				for _, se := range decodeStreamExprSpecs(clause.Flags["-stream-expr"]) {
					exprChecks = append(exprChecks, foldExprCheck(se.initExpr, se.everyExpr, se.finalExpr))
				}
			}
			if err := checkExprFields(inputSchema, "window", exprChecks); err != nil {
				return err
			}

			// Schema mode answers after the checks exec makes (DFC170).
			// The header exec builds from the parsed configs; a fold's type
			// comes from the first row, so it is "any" here.
			if schemaMode() {
				out := windowOutputSchema(inputSchema, configs)
				if out != nil {
					for _, f := range windowFoldResults(configs) {
						out.AddField(f, "any")
					}
				}
				return writeSchemaAnswer(ctx, out)
			}
			if presorted {
				// Streaming mode — O(1) memory per aggregate
				streamFilter, err := ssql.StreamWindow(configs)
				if err != nil {
					return fmt.Errorf("streaming window: %w", err)
				}

				windowed := streamFilter(records)

				outSchema := windowOutputSchema(inputSchema, configs)

				if err := writeJSONLTypedFromFirstRow(ctx.Stdout(), outSchema, windowFoldResults(configs), windowed); err != nil {
					return fmt.Errorf("writing output: %w", err)
				}
				return nil
			}

			// Non-presorted: materialize and use Window()
			windowed := ssql.Window(configs)(records)

			// Materialize to build output schema
			results := slices.Collect(windowed)

			outSchema := windowOutputSchema(inputSchema, configs)
			if outSchema == nil && len(results) > 0 {
				outSchema = windowAddResults(lib.InferFromRecord(results[0]), inputSchema, configs)
			}

			// Write output
			resultIter := slices.Values(results)
			if err := writeJSONLTypedFromFirstRow(ctx.Stdout(), outSchema, windowFoldResults(configs), resultIter); err != nil {
				return fmt.Errorf("writing output: %w", err)
			}

			return nil
		}).
		Done()
	return cmd
}

// parseWindowClauses parses autocli clauses into WindowConfigs.
func parseWindowClauses(clauses []cf.Clause) ([]ssql.WindowConfig, error) {
	var configs []ssql.WindowConfig

	for _, clause := range clauses {
		cfg := ssql.WindowConfig{
			Frame: ssql.WindowFrame{Preceding: -1, Following: 0}, // default: UNBOUNDED PRECEDING to CURRENT ROW
		}

		// Parse -partition flags
		if raw, ok := clause.Flags["-partition"]; ok {
			if arr, ok := raw.([]any); ok {
				for _, v := range arr {
					if s, ok := v.(string); ok && s != "" {
						cfg.PartitionBy = append(cfg.PartitionBy, s)
					}
				}
			}
		}

		// Parse -order flags
		desc := false
		if descRaw, ok := clause.Flags["-desc"]; ok {
			if b, ok := descRaw.(bool); ok {
				desc = b
			}
		}
		if raw, ok := clause.Flags["-order"]; ok {
			if arr, ok := raw.([]any); ok {
				for _, v := range arr {
					if s, ok := v.(string); ok && s != "" {
						cfg.OrderBy = append(cfg.OrderBy, ssql.OrderField{Field: s, Desc: desc})
					}
				}
			}
		}

		// Parse -preceding/-following frame
		rowsFrameSet := false
		if raw, ok := clause.Flags["-preceding"]; ok {
			if v, ok := raw.(int); ok {
				cfg.Frame.Preceding = v
				rowsFrameSet = rowsFrameSet || v != -1
			}
		}
		if raw, ok := clause.Flags["-following"]; ok {
			if v, ok := raw.(int); ok {
				cfg.Frame.Following = v
				rowsFrameSet = rowsFrameSet || v != 0
			}
		}

		// RANGE frame (DFC130 unit 3): -range-preceding / -range-following
		rp, hasRP := clause.Flags["-range-preceding"].(string)
		rf, hasRF := clause.Flags["-range-following"].(string)
		if (hasRP && rp != "") || (hasRF && rf != "") {
			if rowsFrameSet {
				return nil, fmt.Errorf("window: a clause has either a ROWS frame (-preceding/-following) or a RANGE frame (-range-preceding/-range-following), not both")
			}
			if len(cfg.OrderBy) != 1 {
				return nil, fmt.Errorf("window: a RANGE frame needs exactly one -order field (got %d)", len(cfg.OrderBy))
			}
			cfg.Frame.Range = true
			cfg.Frame.RangePreceding, cfg.Frame.RangeFollowing = 0, 0
			var isTimeP, isTimeF bool
			if hasRP && rp != "" {
				v, isTime, err := parseRangeBound(rp)
				if err != nil {
					return nil, fmt.Errorf("window -range-preceding: %w", err)
				}
				cfg.Frame.RangePreceding, isTimeP = v, isTime
			}
			if hasRF && rf != "" {
				v, isTime, err := parseRangeBound(rf)
				if err != nil {
					return nil, fmt.Errorf("window -range-following: %w", err)
				}
				cfg.Frame.RangeFollowing, isTimeF = v, isTime
			}
			if hasRP && rp != "" && hasRF && rf != "" && isTimeP != isTimeF && cfg.Frame.RangePreceding >= 0 && cfg.Frame.RangeFollowing >= 0 {
				return nil, fmt.Errorf("window: -range-preceding and -range-following must both be numbers or both be durations")
			}
			cfg.Frame.RangeTime = isTimeP || isTimeF
		}

		// Parse window function specs, each flag's in its own list, then
		// lay them out in the order the flags were written (Clause.Order),
		// as update's sets are (clauseSets): the result columns follow the
		// command line in every lane. Exec grouped them by function and
		// record codegen put -lag-default first until 2026-11-05 (DFC163
		// §6.5); SQL already kept the written order.
		byFlag := map[string][]ssql.WindowSpec{}
		var tableOrder []string
		add := func(flag string, specs []ssql.WindowSpec) {
			if len(specs) > 0 {
				byFlag[flag] = append(byFlag[flag], specs...)
				tableOrder = append(tableOrder, flag)
			}
		}

		add("-row-number", parseSingleArgSpecs(clause.Flags, "-row-number", func(result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WRowNumber(), ResultName: result}
		}))
		add("-rank", parseSingleArgSpecs(clause.Flags, "-rank", func(result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WRank(), ResultName: result}
		}))
		add("-dense-rank", parseSingleArgSpecs(clause.Flags, "-dense-rank", func(result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WDenseRank(), ResultName: result}
		}))
		add("-percent-rank", parseSingleArgSpecs(clause.Flags, "-percent-rank", func(result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WPercentRank(), ResultName: result}
		}))
		add("-count", parseSingleArgSpecs(clause.Flags, "-count", func(result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WCount(), ResultName: result}
		}))
		add("-cume-dist", parseSingleArgSpecs(clause.Flags, "-cume-dist", func(result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WCumeDist(), ResultName: result}
		}))
		add("-count-field", parseTwoArgSpecs(clause.Flags, "-count-field", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WCountField(field), ResultName: result}
		}))
		add("-first", parseTwoArgSpecs(clause.Flags, "-first", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WFirst(field), ResultName: result}
		}))
		add("-last", parseTwoArgSpecs(clause.Flags, "-last", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WLast(field), ResultName: result}
		}))
		add("-sum", parseTwoArgSpecs(clause.Flags, "-sum", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WSum(field), ResultName: result}
		}))
		add("-avg", parseTwoArgSpecs(clause.Flags, "-avg", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WAvg(field), ResultName: result}
		}))
		add("-min", parseTwoArgSpecs(clause.Flags, "-min", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WMin(field), ResultName: result}
		}))
		add("-max", parseTwoArgSpecs(clause.Flags, "-max", "field", "result", func(field, result string) ssql.WindowSpec {
			return ssql.WindowSpec{Function: ssql.WMax(field), ResultName: result}
		}))

		// Registry aggregates over the frame (DFC130 unit 2), a flag each
		for _, d := range windowRegistryDefs() {
			if raw, ok := clause.Flags[d.flag]; ok {
				add(d.flag, parseWindowRegistrySpecs(map[string]any{d.flag: raw}))
			}
		}

		// Folds over the frame: -stream-expr INIT EVERY FINAL RESULT
		var folds []ssql.WindowSpec
		for _, se := range decodeStreamExprSpecs(clause.Flags["-stream-expr"]) {
			folds = append(folds, ssql.WindowSpec{Function: ssql.WStreamExpr(se.initExpr, se.everyExpr, se.finalExpr), ResultName: se.result})
		}
		add("-stream-expr", folds)

		// Three-arg functions: -ntile n result, -lag field n result, -lead field n result
		add("-ntile", parseNtileSpecs(clause.Flags))
		add("-lag", parseLagLeadSpecs(clause.Flags, "-lag", true))
		add("-lead", parseLagLeadSpecs(clause.Flags, "-lead", false))
		add("-nth-value", parseFieldNSpecs(clause.Flags, "-nth-value", func(field string, n int) ssql.WindowFunc { return ssql.WNthValue(field, n) }))
		add("-lag-default", parseLagLeadDefaultSpecs(clause.Flags, "-lag-default", true))
		add("-lead-default", parseLagLeadDefaultSpecs(clause.Flags, "-lead-default", false))

		specs := windowSpecsInOrder(clause.Order, byFlag, tableOrder)
		cfg.Specs = specs
		configs = append(configs, cfg)
	}

	return configs, nil
}

// windowSpecsInOrder lays a clause's specs out in the order its flags
// were written: each occurrence in order takes its flag's next spec. A
// clause without a recorded order (built in code) keeps the table's.
func windowSpecsInOrder(order []string, byFlag map[string][]ssql.WindowSpec, tableOrder []string) []ssql.WindowSpec {
	if order == nil {
		for _, flag := range tableOrder {
			for range byFlag[flag] {
				order = append(order, flag)
			}
		}
	}
	var out []ssql.WindowSpec
	next := map[string]int{}
	for _, flag := range order {
		if list := byFlag[flag]; next[flag] < len(list) {
			out = append(out, list[next[flag]])
			next[flag]++
		}
	}
	// A spec its flag's occurrences did not reach (an entry Order does not
	// count) is kept, after the rest, rather than dropped.
	for _, flag := range tableOrder {
		out = append(out, byFlag[flag][next[flag]:]...)
		next[flag] = len(byFlag[flag])
	}
	return out
}

// parseSingleArgSpecs parses single-arg accumulated flags (result field only).
// Autocli stores single-arg accumulated flags as []any{string} (not maps).
func parseSingleArgSpecs(flags map[string]any, flagName string, mkSpec func(string) ssql.WindowSpec) []ssql.WindowSpec {
	raw, ok := flags[flagName]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var specs []ssql.WindowSpec
	for _, v := range arr {
		switch val := v.(type) {
		case string:
			if val != "" {
				specs = append(specs, mkSpec(val))
			}
		case map[string]any:
			if result, ok := val["result"].(string); ok && result != "" {
				specs = append(specs, mkSpec(result))
			}
		}
	}
	return specs
}

// parseTwoArgSpecs parses two-arg accumulated flags (field + result).
func parseTwoArgSpecs(flags map[string]any, flagName, arg1Name, arg2Name string, mkSpec func(string, string) ssql.WindowSpec) []ssql.WindowSpec {
	raw, ok := flags[flagName]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var specs []ssql.WindowSpec
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			a1, _ := m[arg1Name].(string)
			a2, _ := m[arg2Name].(string)
			if a1 != "" && a2 != "" {
				specs = append(specs, mkSpec(a1, a2))
			}
		}
	}
	return specs
}

// parseNtileSpecs parses -ntile n result flags.
func parseNtileSpecs(flags map[string]any) []ssql.WindowSpec {
	raw, ok := flags["-ntile"]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var specs []ssql.WindowSpec
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			nStr, _ := m["n"].(string)
			result, _ := m["result"].(string)
			if nStr != "" && result != "" {
				n, err := strconv.Atoi(nStr)
				if err != nil {
					continue
				}
				specs = append(specs, ssql.WindowSpec{Function: ssql.WNtile(n), ResultName: result})
			}
		}
	}
	return specs
}

// parseFieldNSpecs decodes a (field, n, result) flag such as -nth-value.
func parseFieldNSpecs(flags map[string]any, flagName string, mk func(field string, n int) ssql.WindowFunc) []ssql.WindowSpec {
	raw, ok := flags[flagName]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var specs []ssql.WindowSpec
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			field, _ := m["field"].(string)
			nStr, _ := m["n"].(string)
			result, _ := m["result"].(string)
			if field != "" && nStr != "" && result != "" {
				n, err := strconv.Atoi(nStr)
				if err != nil {
					continue
				}
				specs = append(specs, ssql.WindowSpec{Function: mk(field, n), ResultName: result})
			}
		}
	}
	return specs
}

// parseLagLeadDefaultSpecs decodes -lag-default / -lead-default (field, n,
// default, result). The default is typed like any CLI literal (int, float,
// bool, else string) so exec, generated Go and SQL carry the same value.
func parseLagLeadDefaultSpecs(flags map[string]any, flagName string, isLag bool) []ssql.WindowSpec {
	raw, ok := flags[flagName]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var specs []ssql.WindowSpec
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			field, _ := m["field"].(string)
			nStr, _ := m["n"].(string)
			defStr, _ := m["default"].(string)
			result, _ := m["result"].(string)
			if field != "" && nStr != "" && result != "" {
				n, err := strconv.Atoi(nStr)
				if err != nil {
					continue
				}
				def := windowDefaultLiteral(defStr)
				if isLag {
					specs = append(specs, ssql.WindowSpec{Function: ssql.WLagDefault(field, n, def), ResultName: result})
				} else {
					specs = append(specs, ssql.WindowSpec{Function: ssql.WLeadDefault(field, n, def), ResultName: result})
				}
			}
		}
	}
	return specs
}

// windowDefaultLiteral types a LAG/LEAD default: int64, float64, bool, else
// the string itself. (Deliberately not parseValue: a default like
// "2026-01-01" should stay the text the user typed, not become a time.)
func windowDefaultLiteral(s string) any {
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}
	if b, err := strconv.ParseBool(s); err == nil {
		return b
	}
	return s
}

// parseLagLeadSpecs parses -lag/-lead field n result flags.
func parseLagLeadSpecs(flags map[string]any, flagName string, isLag bool) []ssql.WindowSpec {
	raw, ok := flags[flagName]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var specs []ssql.WindowSpec
	for _, v := range arr {
		if m, ok := v.(map[string]any); ok {
			field, _ := m["field"].(string)
			nStr, _ := m["n"].(string)
			result, _ := m["result"].(string)
			if field != "" && nStr != "" && result != "" {
				n, err := strconv.Atoi(nStr)
				if err != nil {
					continue
				}
				if isLag {
					specs = append(specs, ssql.WindowSpec{Function: ssql.WLag(field, n), ResultName: result})
				} else {
					specs = append(specs, ssql.WindowSpec{Function: ssql.WLead(field, n), ResultName: result})
				}
			}
		}
	}
	return specs
}


// inferWindowResultType returns the schema type string for a window function result.
// windowOutputSchema is window's output header from its parsed configs:
// the input's columns, then each result typed by inferWindowResultType.
// Exec and schema mode share it (DFC170: schema mode re-parsed argv by
// hand and typed every result "any"). Nil for an unknown input.
func windowOutputSchema(in *lib.Schema, configs []ssql.WindowConfig) *lib.Schema {
	if in == nil {
		return nil
	}
	return windowAddResults(in.Clone(), in, configs)
}

// windowAddResults adds each config's result columns to out.
func windowAddResults(out, in *lib.Schema, configs []ssql.WindowConfig) *lib.Schema {
	for _, cfg := range configs {
		for _, spec := range cfg.Specs {
			if !out.HasField(spec.ResultName) {
				out.AddField(spec.ResultName, inferWindowResultType(spec.Function, in))
			}
		}
	}
	return out
}

func inferWindowResultType(fn ssql.WindowFunc, inputSchema *lib.Schema) string {
	// The library says what each function produces (DFC115); a result
	// that keeps the source field's type looks the field up in the input
	// schema.
	if kind := ssql.WindowFuncResultKind(fn); kind != "" {
		return kind
	}
	if field, ok := ssql.WindowFuncField(fn); ok && inputSchema != nil && inputSchema.HasField(field) {
		if ssql.DescribeWindowFunc(fn).Kind == "sum" {
			return wireSum(inputSchema.TypeOf(field)) // int for an int column, else float
		}
		return inputSchema.TypeOf(field)
	}
	if ssql.DescribeWindowFunc(fn).Kind == "stream_expr" {
		// The fold's FINAL has its own type, read from the first row
		// (writeJSONLTypedFromFirstRow); this is the placeholder when
		// there is no row, as group-by's.
		return "float"
	}
	return "string"
}

// windowFoldResults names the -stream-expr result columns of configs — the
// columns whose wire type is read from the first row.
func windowFoldResults(configs []ssql.WindowConfig) []string {
	var names []string
	for _, cfg := range configs {
		for _, spec := range cfg.Specs {
			if ssql.DescribeWindowFunc(spec.Function).Kind == "stream_expr" {
				names = append(names, spec.ResultName)
			}
		}
	}
	return names
}

// generateWindowCode generates Go code for the window command.
func generateWindowCode(configs []ssql.WindowConfig, presorted bool) error {
	fragments, err := lib.ReadAllCodeFragments()
	if err != nil {
		return fmt.Errorf("reading code fragments: %w", err)
	}
	for _, frag := range fragments {
		if err := lib.WriteCodeFragment(frag); err != nil {
			return fmt.Errorf("writing previous fragment: %w", err)
		}
	}

	var inputVar string
	var prevSchema *lib.TypedSchema
	if len(fragments) > 0 {
		inputVar = fragments[len(fragments)-1].Var
		prevSchema = fragments[len(fragments)-1].OutputTypedSchema
	} else {
		inputVar = "records"
	}

	// Typed lane (DFC130 unit 4): one typed.Window call over the row
	// struct; shapes it cannot hold fall back to the record path below
	// with the reason under -explain. -presorted takes typed.WindowPresorted
	// (contiguous runs, no sort; 2026-10-29) when the clauses share their
	// partition and order, else the materialised form.
	var typedFallbackNotes []string
	// Every field the window reads: partition, order, function inputs —
	// for the typed lane's nested-path test and the record lane's
	// runtime check.
	var names []string
	for _, cfg := range configs {
		names = append(names, cfg.PartitionBy...)
		for _, of := range cfg.OrderBy {
			names = append(names, of.Field)
		}
		for _, sp := range cfg.Specs {
			if f, ok := ssql.WindowFuncField(sp.Function); ok && f != "" {
				names = append(names, f)
			}
		}
	}
	// A dotted path into a nested value (addr.city) in any field
	// position has no typed form: record mode resolves it through
	// ssql.Get (DFC144 Level 2).
	if typedMode() && prevSchema != nil && nestedPathIn(prevSchema, names...) {
		prevSchema = nil
	}
	if typedMode() && prevSchema != nil {
		handled, reason, err := emitTypedWindow(inputVar, prevSchema, configs, presorted)
		if handled || err != nil {
			return err
		}
		typedFallbackNotes = append(typedFallbackNotes, fmt.Sprintf("record fallback (%s)", reason))
	}

	outputVar := "windowed"

	// Helper: format configs as Go code
	formatConfigs := func(indent string) string {
		var s strings.Builder
		for i, cfg := range configs {
			if i > 0 {
				s.WriteString(",\n")
			}
			s.WriteString(indent + "{")
			if len(cfg.PartitionBy) > 0 {
				s.WriteString(fmt.Sprintf("\n%s\tPartitionBy: []string{%s},", indent, formatStringSlice(cfg.PartitionBy)))
			}
			if len(cfg.OrderBy) > 0 {
				s.WriteString("\n" + indent + "\tOrderBy: []ssql.OrderField{")
				for j, of := range cfg.OrderBy {
					if j > 0 {
						s.WriteString(", ")
					}
					if of.Desc {
						s.WriteString(fmt.Sprintf("{Field: %q, Desc: true}", of.Field))
					} else {
						s.WriteString(fmt.Sprintf("{Field: %q}", of.Field))
					}
				}
				s.WriteString("},")
			}
			if cfg.Frame.Range {
				s.WriteString(fmt.Sprintf("\n%s\tFrame: ssql.WindowFrame{Range: true, RangeTime: %t, RangePreceding: %v, RangeFollowing: %v},", indent, cfg.Frame.RangeTime, cfg.Frame.RangePreceding, cfg.Frame.RangeFollowing))
			} else {
				s.WriteString(fmt.Sprintf("\n%s\tFrame: ssql.WindowFrame{Preceding: %d, Following: %d},", indent, cfg.Frame.Preceding, cfg.Frame.Following))
			}
			if len(cfg.Specs) > 0 {
				s.WriteString("\n" + indent + "\tSpecs: []ssql.WindowSpec{")
				for j, spec := range cfg.Specs {
					if j > 0 {
						s.WriteString(", ")
					}
					s.WriteString(fmt.Sprintf("{Function: %s, ResultName: %q}", formatWindowFunc(spec.Function), spec.ResultName))
				}
				s.WriteString("},")
			}
			s.WriteString("\n" + indent + "}")
		}
		return s.String()
	}

	if presorted {
		filter := "ssql.MustStreamWindow([]ssql.WindowConfig{\n" + formatConfigs("\t") + ",\n})"
		code := fmt.Sprintf("%s := %s(%s)", outputVar, checkedFilter(fragments, "window", names, filter), inputVar)

		frag := lib.NewStmtFragment(outputVar, inputVar, code, nil, getCommandString())
		frag.PlanNotes = typedFallbackNotes
		return lib.WriteCodeFragment(frag)
	}

	filter := "ssql.Window([]ssql.WindowConfig{\n" + formatConfigs("\t") + ",\n})"
	code := fmt.Sprintf("%s := %s(%s)", outputVar, checkedFilter(fragments, "window", names, filter), inputVar)

	frag := lib.NewStmtFragment(outputVar, inputVar, code, nil, getCommandString())
	frag.PlanNotes = typedFallbackNotes
	return lib.WriteCodeFragment(frag)
}

// formatStringSlice formats a string slice for Go code.
func formatStringSlice(ss []string) string {
	var parts []string
	for _, s := range ss {
		parts = append(parts, fmt.Sprintf("%q", s))
	}
	return strings.Join(parts, ", ")
}

// formatWindowFunc formats a WindowFunc constructor call for generated Go code.
func formatWindowFunc(fn ssql.WindowFunc) string {
	return windowFuncToCode(fn)
}

// windowFuncToCode renders a WindowFunc's Go constructor call. The library
// owns the rendering (ssql.WindowFuncCode, DFC115): the old version here
// formatted the unexported struct with %v and parsed the text back, and
// NTILE's N came out as 0 in every generated program.
func windowFuncToCode(fn ssql.WindowFunc) string {
	return ssql.WindowFuncCode(fn)
}


// windowRegistryFns lists the aggregate registry entries exposed as window
// functions over the frame. count/sum/avg/min/max/first/last have native
// window implementations (with streaming forms) and stay hand-written.
var windowRegistryFns = []string{"stddev", "variance", "median", "percentile", "count-distinct", "string-agg", "mode", "arg-max", "arg-min"}

func windowRegistryDefs() []aggDef {
	var out []aggDef
	for _, fn := range windowRegistryFns {
		if d, ok := aggDefByFn(fn); ok {
			out = append(out, d)
		}
	}
	return out
}

// isWindowRegistryFlag reports whether flag is one of the registry
// aggregates exposed on window (and returns its def).
func isWindowRegistryFlag(flag string) (aggDef, bool) {
	for _, d := range windowRegistryDefs() {
		if d.flag == flag {
			return d, true
		}
	}
	return aggDef{}, false
}

// addWindowRegistryFlags declares one Local, accumulating flag per registry
// aggregate: FIELD [EXTRA] RESULT, with field completion on FIELD (and on
// the extra argument when it names a field, -arg-*'s BY).
func addWindowRegistryFlags(w *cf.SubcommandBuilder) *cf.SubcommandBuilder {
	for _, d := range windowRegistryDefs() {
		fb := w.Flag(d.flag).Arg("field").FieldsFromFlag("").Done()
		if d.extraArg != "" {
			ab := fb.Arg(d.extraArg)
			if d.extraIsField {
				ab = ab.FieldsFromFlag("")
			} else {
				ab = ab.Completer(&cf.NoCompleter{Hint: "<" + d.extraArg + ">"})
			}
			fb = ab.Done()
		}
		fb = fb.Arg("result").Completer(&cf.NoCompleter{Hint: "<result-field>"}).Done()
		w = fb.Accumulate().Local().Help(windowRegistryHelp(d)).Done()
	}
	return w
}

func windowRegistryHelp(d aggDef) string {
	args := "field"
	if d.extraArg != "" {
		args += ", " + d.extraArg
	}
	note := ""
	if d.fn == "stddev" || d.fn == "variance" {
		note = "; absent for a frame of one row (SQL's NULL)"
	}
	return fmt.Sprintf("Windowed %s over the frame (%s, result name)%s — materialised path only, not -presorted", d.fn, args, note)
}

// windowAggKind is the result wire type of a registry aggregate: "" when it
// keeps the field's own type (min/max/first/last/mode/arg-*), else the fixed
// kind.
func windowAggKind(d aggDef) string {
	if d.wireType("bool") == "bool" { // only wireOfField echoes its input
		return ""
	}
	return d.wireType("")
}

// parseWindowRegistrySpecs decodes the registry aggregate flags of one
// clause into WindowSpecs wrapping ssql.WAggregate.
func parseWindowRegistrySpecs(flags map[string]any) []ssql.WindowSpec {
	var specs []ssql.WindowSpec
	for _, d := range windowRegistryDefs() {
		raw, ok := flags[d.flag]
		if !ok {
			continue
		}
		arr, ok := raw.([]any)
		if !ok {
			continue
		}
		for _, v := range arr {
			m, ok := v.(map[string]any)
			if !ok {
				continue
			}
			field, _ := m["field"].(string)
			result, _ := m["result"].(string)
			extra := ""
			if d.extraArg != "" {
				extra, _ = m[d.extraArg].(string)
			}
			if field == "" || result == "" {
				continue
			}
			if d.check != nil {
				if err := d.check(extra); err != nil {
					// Loud: the same message group-by gives.
					fmt.Fprintf(os.Stderr, "Error: window %s\n", err)
					os.Exit(1)
				}
			}
			minRows := 1
			if d.fn == "stddev" || d.fn == "variance" {
				minRows = 2 // sample statistics are undefined for one row — SQL's NULL
			}
			specs = append(specs, ssql.WindowSpec{
				Function: ssql.WAggregate(ssql.WAggSpec{
					Name: d.fn, Field: field, Extra: extra, Kind: windowAggKind(d), MinRows: minRows,
					Agg: d.build(field, extra), Code: d.code(field, extra),
				}),
				ResultName: result,
			})
		}
	}
	return specs
}


// parseRangeBound reads a RANGE frame bound: "unbounded" → −1; a number →
// that distance in the order field's units; a duration ("5m", "2h", "7d" —
// days are accepted on top of Go's units) → seconds, isTime=true.
func parseRangeBound(s string) (v float64, isTime bool, err error) {
	s = strings.TrimSpace(s)
	if strings.EqualFold(s, "unbounded") {
		return -1, false, nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if f < 0 {
			return 0, false, fmt.Errorf("a RANGE distance cannot be negative: %q", s)
		}
		return f, false, nil
	}
	if d, err := parseDurationWithDays(s); err == nil {
		if d < 0 {
			return 0, true, fmt.Errorf("a RANGE duration cannot be negative: %q", s)
		}
		return d.Seconds(), true, nil
	}
	return 0, false, fmt.Errorf("want a number, a duration (5m, 2h, 7d) or 'unbounded', got %q", s)
}

// parseDurationWithDays is time.ParseDuration plus a trailing "d" (days).
func parseDurationWithDays(s string) (time.Duration, error) {
	if strings.HasSuffix(s, "d") {
		n, err := strconv.ParseFloat(strings.TrimSuffix(s, "d"), 64)
		if err != nil {
			return 0, err
		}
		return time.Duration(n * float64(24*time.Hour)), nil
	}
	return time.ParseDuration(s)
}
