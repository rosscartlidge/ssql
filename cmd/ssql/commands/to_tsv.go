package commands

import (
	"fmt"
	"unicode/utf8"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// registerToTSV registers the "to tsv" subcommand
func registerToTSV(cmd *cf.SubcommandBuilder) {
	cmd.Subcommand("tsv").
		Description("Write as TSV file (simpler and faster than CSV)").
		Example("ssql from data.json | ssql to tsv output.tsv", "Convert JSON to TSV").
		Example("ssql from data.csv | ssql to tsv -separator '|' output.psv", "Use pipe separator").
		Example("ssql from data.csv | ssql to tsv", "Write TSV to stdout").

		Flag("-generate", "-g").
			Bool().
			Global().
			Help("Generate Go code instead of executing").
			Done().

		Flag("-separator", "-s").
			String().
			Global().
			Default("\t").
			Completer(&cf.StaticCompleter{Options: []string{"\\t", "|", ";", ","}}). // Common separators
			Help("Field separator character (default: tab)").
			Done().

		Flag("-time-format").
			String().
			Global().
			Default("").
			Completer(&cf.StaticCompleter{Options: []string{"%Y-%m-%d", "%Y-%m-%d %H:%M", "%d/%m/%Y", "%H:%M:%S", "2006-01-02"}}).
			Help("Render time columns with a pattern on the pipeline zone's wall clock: -time-format '%Y-%m-%d %H:%M' (strftime, or a Go layout). Default: RFC 3339").
			Done().

		Flag("FILE").
			String().
			Completer(&cf.FileCompleter{Pattern: "*.tsv"}).
			Global().
			Default("").
			Help("Output TSV file (or stdout if not specified)").
			Done().

		Handler(func(ctx *cf.Context) error {
			if schemaMode() {
				return runSchemaModeTransform(ctx, "to") // a sink passes the schema through
			}
			var outputFile string
			var separator string
			var generate bool

			if fileVal, ok := ctx.GlobalFlags["FILE"]; ok {
				outputFile = fileVal.(string)
			}

			if sepVal, ok := ctx.GlobalFlags["-separator"]; ok {
				separator = sepVal.(string)
			}
			if separator == "" || separator == "\\t" {
				separator = "\t"
			}
			// One character, decoded whole: `-separator ab` wrote `a` and a
			// multi-byte character wrote its first byte, silently, until
			// 2026-11-08.
			if utf8.RuneCountInString(separator) != 1 {
				return fmt.Errorf("to tsv -separator %q: the separator is one character", separator)
			}
			sep, _ := utf8.DecodeRuneInString(separator)

			if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = genVal.(bool)
			}

			timeFormat, err := sinkTimeFormat(ctx)
			if err != nil {
				return err
			}

			// Check if generation is enabled (flag or env var)
			if shouldGenerate(generate) {
				return generateToTSVCode(outputFile, sep, timeFormat)
			}

			// Read JSONL from stdin (with schema if present)
			schemaAndRecords := lib.ReadJSONLWithSchema(ctx.Stdin())
			records := schemaAndRecords.Records

			// Write as TSV
			cfg := ssql.TSVConfig{Separator: sep, TimeFormat: timeFormat}
			if schemaAndRecords.Schema != nil {
				// The stream's columns: a header even for no rows, as
				// `to csv` writes it (until 2026-12-12 `to tsv` wrote
				// nothing).
				cfg.Fields = schemaAndRecords.Schema.Fields
			}
			if outputFile == "" {
				return ssql.WriteTSVOptsToWriter(records, ctx.Stdout(), cfg)
			}
			return ssql.WriteTSVOpts(records, outputFile, cfg)
		}).
		Done()
}

func generateToTSVCode(filename string, sep rune, timeFormat string) error {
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
	var fields, emptyFields []string
	if len(fragments) > 0 {
		last := fragments[len(fragments)-1]
		inputVar = last.Var
		// The columns, where generation knows them (a typed upstream, or
		// a record fragment that lists its fields), so a program whose
		// result has no rows still writes the header. A record pipeline
		// that does not know them writes nothing for no rows (TODO).
		if last.OutputTypedSchema != nil {
			for _, f := range last.OutputTypedSchema.Fields {
				fields = append(fields, f.Name)
			}
		} else {
			fields = last.OutputRecordFields
			if len(fields) == 0 {
				emptyFields = last.SchemaFields() // schema mode's header, for no rows
			}
		}
	} else {
		inputVar = "records"
	}

	var code string
	var imports []string
	var params []lib.CodeParam
	// The writer's error is checked (DFC142 step 0: these were bare
	// calls, and a program whose output file could not be created exited
	// 0 with nothing written — in every mode, since to tsv has only this
	// record-shaped emission).
	imports = append(imports, "fmt", "os")
	cfg := fmt.Sprintf("ssql.TSVConfig{Separator: %q, TimeFormat: %q}", sep, timeFormat)
	if len(fields) > 0 {
		cfg = fmt.Sprintf("ssql.TSVConfig{Separator: %q, TimeFormat: %q, Fields: %#v}", sep, timeFormat, fields)
	} else if len(emptyFields) > 0 {
		cfg = fmt.Sprintf("ssql.TSVConfig{Separator: %q, TimeFormat: %q, EmptyFields: %#v}", sep, timeFormat, emptyFields)
	}
	if filename == "" {
		code = fmt.Sprintf(`if err := ssql.WriteTSVOptsToWriter(%s, os.Stdout, %s); err != nil {
		fmt.Fprintf(os.Stderr, "write: %%v\n", err)
		os.Exit(1)
	}`, inputVar, cfg)
	} else {
		params = append(params, lib.CodeParam{Name: "output", Default: filename, Help: "output TSV file", VarName: "flagOutput"})
		code = fmt.Sprintf(`if err := ssql.WriteTSVOpts(%s, *flagOutput, %s); err != nil {
		fmt.Fprintf(os.Stderr, "write: %%v\n", err)
		os.Exit(1)
	}`, inputVar, cfg)
	}

	frag := lib.NewFinalFragment(inputVar, code, imports, getCommandString())

	stampSinkFile(frag, filename, map[string]any{"separator": string(sep), "time_format": timeFormat})
	frag.Params = params
	return lib.WriteCodeFragment(frag)
}
