package commands

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"iter"
	"os"
	"sort"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

func registerFromCSV(cmd *cf.SubcommandBuilder) {
	sub := zoneFlag(cmd.Subcommand("csv")).
		Description("Read CSV file(s) or stdin").
		Example("ssql from csv data.csv | ssql to table", "Read CSV file").
		Example("ssql from csv *.csv | ssql to table", "Read multiple CSV files").
		Example("ssql from csv *.csv -merge-schemas | ssql to table", "Merge files with different headers").
		Example("ssql from csv data.csv -type zipcode string -type phone string", "Force fields to string").
		Example("ssql from csv sheet.csv -empty zero | ssql group-by store -sum sales total", "A blank numeric cell is 0, not missing — every lane, the typed program included").
		Example("ssql from csv sales.csv -sidecar datapackage.json | ssql to table", "Column types from a Frictionless package (found beside the file by default)").
		Flag("-generate", "-g").
		Bool().
		Global().
		Help("Generate Go code instead of executing").
		Done().
		Flag("-merge-schemas").
		Bool().
		Global().
		Help("Allow files with different headers (merge schemas)").
		Done().
		Flag("-source").
		String().
		Global().
		Default("").
		Help("Add field with source filename: -source file").
		Done().
		Flag("-records").
		Bool().
		Global().
		Default(false).
		Help("Print only the record count this invocation would produce (cheapest per format: parquet footer, line count for csv/tsv/jsonl) and exit").
		Done().
		Flag("-sample").
		Int().
		Global().
		Default(0).
		Help("Fast approximate sample of N rows via byte-offset seeks (probability ~ line length; use the `sample` stage for exact uniform). 0 = read everything").
		Done().
		Flag("-sample-seed").
		Int().
		Global().
		Default(0).
		Help("Seed for -sample; when omitted, one is chosen and printed to stderr").
		Done().
		Flag("-last").
		Int().
		Global().
		Default(0).
		Help("Fast tail: the last N rows via a seek to the end of the file (identical to `| limit -last N`, without reading the middle). 0 = read everything").
		Done().
		Flag("-unordered").
		Bool().
		Global().
		Help("Don't preserve file order in pushdown (faster, lower memory)").
		Done().
		Flag("-columns", "-c").
		Arg("column").
		FieldsFromFlag("FILE").
		Done().
		Accumulate().
		Global().
		Help("Column to read (repeat for multiple), in the order given. Omit for all columns. The typed program decodes only these; the optimiser adds it for you.").
		Done().
		Flag("-type", "-t").
		Arg("field").
		Completer(cf.NoCompleter{Hint: "<field-name>"}).
		Done().
		Arg("type").
		Completer(&cf.StaticCompleter{Options: []string{"string", "int", "float", "bool", "time", "json", "auto"}}).
		Done().
		Accumulate().
		Global().
		Help("Override type for field: -type zipcode string -type age int -type addr json (a JSON cell as a nested value)").
		Done().
		Flag("-default-type", "-dt").
		String().
		Global().
		Default("auto").
		Completer(&cf.StaticCompleter{Options: []string{"auto", "string", "int", "float", "bool"}}).
		Help("Default type for all fields: auto (default), string, int, float, bool").
		Done()
	emptyFlag(formatFlag(sidecarFlags(sub), readerFormatHelp)).
		Flag("FILE").
		String().
		Variadic().
		Completer(&cf.FileCompleter{Pattern: "*.csv"}).
		Global().
		Default("").
		Help("Input CSV file(s) (or stdin if not specified)").
		Done().
		Handler(func(ctx *cf.Context) error {
			if err := resolveFromZone(ctx); err != nil {
				return err
			}
			var files []string
			var generate, mergeSchemas bool
			var defaultType, sourceField string
			typeOverrides := make(map[string]string)

			if filesVal, ok := ctx.GlobalFlags["FILE"]; ok {
				switch v := filesVal.(type) {
				case []string:
					files = v
				case []any:
					for _, item := range v {
						if s, ok := item.(string); ok {
							files = append(files, s)
						}
					}
				case string:
					if v != "" {
						files = []string{v}
					}
				}
			}
			if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
				generate = genVal.(bool)
			}
			if msVal, ok := ctx.GlobalFlags["-merge-schemas"]; ok {
				mergeSchemas = msVal.(bool)
			}
			if srcVal, ok := ctx.GlobalFlags["-source"]; ok {
				sourceField = srcVal.(string)
			}
			if dtVal, ok := ctx.GlobalFlags["-default-type"]; ok {
				defaultType = dtVal.(string)
			}
			if typeVal, ok := ctx.GlobalFlags["-type"]; ok {
				typeOverrides = parseTypeOverrides(typeVal)
			}
			// A schema sidecar's types sit under the user's (DFC146).
			sidecar, noSidecar := sidecarFlagValues(ctx)
			formats, err := parseFormatFlags(ctx)
			if err != nil {
				return err
			}
			if err := applyEmptyFlag(ctx); err != nil {
				return err
			}
			if typeOverrides, formats, err = resolveSidecarTypes(files, typeOverrides, sidecar, noSidecar, formats); err != nil {
				return err
			}
			typeOverrides = applyTimeFormats(typeOverrides, formats)
			columns := flagStringList(ctx.GlobalFlags["-columns"])
			if len(columns) > 0 {
				if dup := firstRepeated(columns); dup != "" {
					return fmt.Errorf("from csv: -columns lists %q twice", dup)
				}
				if rv, _ := ctx.GlobalFlags["-records"].(bool); rv {
					return fmt.Errorf("from csv -records does not take -columns (the count is the same)")
				}
				if len(ctx.RemainingArgs) > 0 {
					return fmt.Errorf("from csv -columns cannot combine with pushdown (--) — include the columns in the pushed-down stages instead")
				}
			}

			var unordered bool
			if uVal, ok := ctx.GlobalFlags["-unordered"]; ok {
				unordered = uVal.(bool)
			}

			if rv, _ := ctx.GlobalFlags["-records"].(bool); rv {
				sn := int64(-1)
				if v, _ := ctx.GlobalFlags["-sample"].(int); v > 0 {
					sn = int64(v)
				}
				return runFromRecords("csv", files, sn)
			}
			sampleN, _ := ctx.GlobalFlags["-sample"].(int)
			sampleSeed, _ := ctx.GlobalFlags["-sample-seed"].(int)
			if sampleN > 0 {
				// Byte-offset sampling needs a single seekable file —
				// refuse the combinations it can't honor rather than
				// silently reading everything.
				if len(files) != 1 {
					return fmt.Errorf("from csv -sample needs exactly one file (got %d) — for stdin or multi-file input use the `sample` pipe stage", len(files))
				}
				if len(ctx.RemainingArgs) > 0 {
					return fmt.Errorf("from csv -sample cannot combine with pushdown (--) — sample in the pushed-down stages instead")
				}
				return executeFromCSVSample(files[0], typeOverrides, defaultType, columns,
					sampleN, int64(sampleSeed), flagWasProvided(ctx, "-sample-seed"), generate)
			}
			lastN, _ := ctx.GlobalFlags["-last"].(int)
			if lastN > 0 {
				if sampleN > 0 {
					return fmt.Errorf("from csv: -last and -sample are exclusive — pick one")
				}
				if len(files) != 1 {
					return fmt.Errorf("from csv -last needs exactly one file (got %d) — for stdin or multi-file input use `limit -last`", len(files))
				}
				if len(ctx.RemainingArgs) > 0 {
					return fmt.Errorf("from csv -last cannot combine with pushdown (--)")
				}
				return executeFromCSVLast(files[0], typeOverrides, defaultType, columns, lastN, generate)
			}
			if lastN < 0 {
				return fmt.Errorf("from csv -last must be positive, got %d", lastN)
			}
			if sampleN < 0 {
				return fmt.Errorf("from csv -sample must be positive, got %d", sampleN)
			}

			// Pushdown: ssql from csv *.csv -- where -if age gt 25
			if len(ctx.RemainingArgs) > 0 {
				if len(files) == 0 {
					return fmt.Errorf("pushdown (--) requires at least one file")
				}
				return executeFromMultiFilePushdown(files, "csv", sourceField, unordered, ctx.RemainingArgs)
			}
			_ = unordered // only used with pushdown

			if len(files) <= 1 {
				inputFile := ""
				if len(files) == 1 {
					inputFile = files[0]
				}
				return executeFromCSV(inputFile, typeOverrides, defaultType, columns, generate)
			}

			return executeFromMultiCSV(files, typeOverrides, defaultType, columns, mergeSchemas, sourceField, generate)
		}).
		Done()
}

// executeFromCSV handles CSV reading for both the subcommand and bare form.
func executeFromCSV(inputFile string, typeOverrides map[string]string, defaultType string, columns []string, generate bool) (err error) {
	defer recoverCellError(&err)
	// SSQL_MODE=schema: emit just the header as a schema, no data. Covers
	// both `from csv FILE` and the bare `from FILE` form (both route
	// here), so neither runs the full read.
	if schemaMode() {
		var r io.Reader = os.Stdin
		if inputFile != "" {
			f, err := ssql.OpenInput(inputFile) // a file or a URL
			if err != nil {
				return fmt.Errorf("reading file: %w", err)
			}
			defer f.Close()
			r = f
		}
		r, err := refuseSSQLStream(r, "csv")
		if err != nil {
			return err
		}
		csvConfig, err := buildCSVConfig(typeOverrides, defaultType)
		if err != nil {
			return err
		}
		headers, in := peekDelimitedHeader(r, ',')
		if err := checkTypeOverrideColumns(headers, typeOverrides, "from csv", fromWithoutSidecar); err != nil {
			return err
		}
		if err := checkSourceColumns(headers, columns, "from csv"); err != nil {
			return err
		}
		return writeSchemaModeDelimited(os.Stdout, sourceColumnsOrder(headers, columns), typeOverrides, projectSourceColumns(ssql.ReadCSVFromReader(in, csvConfig), columns))
	}

	if shouldGenerate(generate) {
		return generateFromCSVCode(inputFile, typeOverrides, defaultType, columns)
	}

	csvConfig, err := buildCSVConfig(typeOverrides, defaultType)
	if err != nil {
		return err
	}

	var records iter.Seq[ssql.Record]
	var csvHeaders []string

	if inputFile == "" {
		// A pipe cannot be read twice: peek the header row for the column
		// order (the reader's own schema is name-sorted), then hand the
		// same bytes on. Without it `… | ssql from csv -` came out with
		// its columns in alphabetical order.
		stdin, err := refuseSSQLStream(os.Stdin, "csv")
		if err != nil {
			return err
		}
		var in io.Reader
		csvHeaders, in = peekDelimitedHeader(stdin, ',')
		records = ssql.ReadCSVFromReader(in, csvConfig)
	} else {
		// A file or a URL, read once: the header is peeked, not
		// consumed, the way the pipe form above does it.
		file, ferr := ssql.OpenInput(inputFile)
		if ferr != nil {
			return fmt.Errorf("reading file: %w", ferr)
		}
		defer file.Close()
		r, err := refuseSSQLStream(file, "csv")
		if err != nil {
			return err
		}
		var in io.Reader
		csvHeaders, in = peekDelimitedHeader(r, ',')
		records = ssql.ReadCSVFromReader(in, csvConfig)
	}

	if err := checkTypeOverrideColumns(csvHeaders, typeOverrides, "from csv", fromWithoutSidecar); err != nil {
		return err
	}
	return writeDelimitedSource(records, csvHeaders, columns, inputFile, "from csv")
}

// executeFromCSVSample is the -sample path: byte-offset sampling via
// ssql.SampleCSVFile (approximate uniform, N seeks instead of a full
// read — 14ms vs 21s for 1000 rows of a 1.2GB file). Schema mode
// needs no special case: sampling doesn't change the header, and the
// schemaMode() branch above runs before we get here.
func executeFromCSVSample(inputFile string, typeOverrides map[string]string, defaultType string, columns []string, n int, seed int64, seedGiven bool, generate bool) (err error) {
	defer recoverCellError(&err)
	csvConfig, err := buildCSVConfig(typeOverrides, defaultType)
	if err != nil {
		return err
	}
	resolvedSeed := resolveSampleSeed(seed, seedGiven, "-sample-seed")
	if shouldGenerate(generate) {
		if err := checkSourceColumnsForCodegen(inputFile, "csv", columns, "from csv"); err != nil {
			return err
		}
		return generateFromFileSampleCode("ssql.SampleCSVFile", "input CSV file", inputFile, n, resolvedSeed,
			sourceCodegenExtras{configCode: generateCSVConfigCode(typeOverrides, defaultType), postCode: projectSourceColumnsCode(columns)})
	}
	records, err := ssql.SampleCSVFile(inputFile, n, resolvedSeed, csvConfig)
	if err != nil {
		return err
	}
	// One read of the header line (a file or a URL) keeps output column
	// order = file order (without it the reader's internal sorted schema
	// leaked through as alphabetical columns).
	var csvHeaders []string
	if f, ferr := ssql.OpenInput(inputFile); ferr == nil {
		csvHeaders, _ = readCSVHeadersFromReader(f)
		f.Close()
	}
	return writeDelimitedSource(records, csvHeaders, columns, inputFile, "from csv")
}

// sourceCodegenExtras carries a source stage's `-type` handling into
// the shared record-mode init fragments: configCode declares
// `csvConfig` (passed as a trailing argument to the reader) and
// postCode follows the read (the JSONL coercion). Before v4.91.0 the
// -sample and -last fragments dropped the overrides silently.
type sourceCodegenExtras struct {
	configCode string // e.g. generateCSVConfigCode(...); "" = none
	postCode   string // e.g. coerceFieldTypesCode(...); "" = none
}

func (x sourceCodegenExtras) configArg() string {
	if x.configCode == "" {
		return ""
	}
	return ", csvConfig"
}

func (x sourceCodegenExtras) wrap(code string) string {
	if x.configCode != "" {
		code = x.configCode + "\n\t" + code
	}
	if x.postCode != "" {
		code += "\n\t" + x.postCode
	}
	return code
}

// generateFromFileSampleCode emits the record-mode init fragment for
// any byte-offset file sampler (CSV/TSV/JSONL share the shape; only
// the primitive differs); the resolved seed is baked as an overridable
// param. One form for all modes: a Record source works in typed
// pipelines too (the planner's Phase B boundary).
func generateFromFileSampleCode(fn, help, inputFile string, n int, seed int64, extras sourceCodegenExtras) error {
	params := []lib.CodeParam{
		{Name: "input", Default: inputFile, Help: help, VarName: "flagInput"},
		{Name: "sample-n", Default: fmt.Sprintf("%d", n), Help: "rows to sample", VarName: "flagSampleN", Type: "int"},
		{Name: "sample-seed", Default: fmt.Sprintf("%d", seed), Help: "sampling RNG seed", VarName: "flagSampleSeed", Type: "int"},
	}
	code := extras.wrap(fmt.Sprintf(`records, err := %s(*flagInput, *flagSampleN, int64(*flagSampleSeed)%s)
	if err != nil {
		return fmt.Errorf("%%w", err)
	}`, fn, extras.configArg()))
	frag := fromInitFragment("records", code, []string{"fmt", "os"})
	frag.Params = params
	return lib.WriteCodeFragment(frag)
}

// typeOptionsFrom converts the `-type` / `-default-type` flag values
// into the typed sampler's options.
func typeOptionsFrom(typeOverrides map[string]string, defaultType string) lib.TypeOptions {
	if defaultType == "auto" {
		defaultType = ""
	}
	return lib.TypeOptions{Fields: typeOverrides, Default: defaultType, Formats: fromTimeFormats}
}

// coerceFieldTypesCode renders the record-mode statement applying
// `-type` overrides to a schemaless source (JSONL):
// `records = ssql.CoerceFieldTypes(records, map[string]ssql.FieldType{…})`.
// Empty when there are no overrides. Keys are sorted for stable output.
func coerceFieldTypesCode(typeOverrides map[string]string) string {
	if len(typeOverrides) == 0 {
		return ""
	}
	fields := make([]string, 0, len(typeOverrides))
	for f := range typeOverrides {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	var b strings.Builder
	b.WriteString("records = ssql.CoerceFieldTypes(records, map[string]ssql.FieldType{")
	for i, f := range fields {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q: %s", f, fieldTypeGoExpr(typeOverrides[f]))
	}
	b.WriteString("})")
	return b.String()
}

// executeFromMultiCSV reads multiple CSV files and outputs merged JSONL.
func executeFromMultiCSV(files []string, typeOverrides map[string]string, defaultType string, columns []string, mergeSchemas bool, sourceField string, generate bool) error {
	csvConfig, err := buildCSVConfig(typeOverrides, defaultType)
	if err != nil {
		return err
	}

	cfg := multiFileConfig{
		files:        files,
		mergeSchemas: mergeSchemas,
		sourceField:  sourceField,
		generate:     generate,
		columns:      columns,
	}

	readFile := func(file *os.File) iter.Seq[ssql.Record] {
		return ssql.ReadCSVFromReader(file, csvConfig)
	}

	readHeaders := func(filename string) ([]string, error) {
		file, err := os.Open(filename)
		if err != nil {
			return nil, fmt.Errorf("opening %s: %w", filename, err)
		}
		defer file.Close()
		return readCSVHeadersFromReader(file)
	}

	return executeFromMultiFile(cfg, "CSV", readFile, readHeaders)
}

// mergeCSVHeaders checks or merges headers from multiple files.
func mergeCSVHeaders(allHeaders [][]string, files []string, merge bool) ([]string, error) {
	if len(allHeaders) == 0 {
		return nil, fmt.Errorf("no files specified")
	}

	first := allHeaders[0]

	if !merge {
		// Require identical headers
		firstSet := make(map[string]bool, len(first))
		for _, h := range first {
			firstSet[h] = true
		}
		for i := 1; i < len(allHeaders); i++ {
			if len(allHeaders[i]) != len(first) {
				return nil, fmt.Errorf("schema mismatch: %s has %d fields, %s has %d — use -merge-schemas to combine",
					files[0], len(first), files[i], len(allHeaders[i]))
			}
			for j, h := range allHeaders[i] {
				if h != first[j] {
					return nil, fmt.Errorf("schema mismatch: field %d is %q in %s but %q in %s — use -merge-schemas to combine",
						j+1, first[j], files[0], h, files[i])
				}
			}
		}
		return first, nil
	}

	// Merge: union of all fields, preserving order from first file
	seen := make(map[string]bool)
	var merged []string
	for _, headers := range allHeaders {
		for _, h := range headers {
			if !seen[h] {
				seen[h] = true
				merged = append(merged, h)
			}
		}
	}
	return merged, nil
}

// generateFromCSVCode generates Go code for reading CSV.
func generateFromCSVCode(filename string, typeOverrides map[string]string, defaultType string, columns []string) error {
	if typedMode() {
		return generateFromCSVCodeTyped(filename, typeOverrides, defaultType, columns)
	}
	if filename != "" {
		if err := checkSourceColumnsForCodegen(filename, "csv", columns, "from csv"); err != nil {
			return err
		}
	}

	var code string
	var imports []string

	configCode := generateCSVConfigCode(typeOverrides, defaultType)
	hasConfig := configCode != ""

	var params []lib.CodeParam

	if filename == "" {
		if hasConfig {
			code = configCode + "\n\trecords := ssql.ReadCSVFromReader(os.Stdin, csvConfig)"
		} else {
			code = `records := ssql.ReadCSVFromReader(os.Stdin)`
		}
		imports = []string{"os"}
	} else {
		params = append(params, lib.CodeParam{Name: "input", Default: filename, Help: "input CSV file", VarName: "flagInput"})
		if hasConfig {
			code = configCode + `
	records, err := ssql.ReadCSV(*flagInput, csvConfig)
	if err != nil {
		return fmt.Errorf("reading CSV: %w", err)
	}`
		} else {
			code = `records, err := ssql.ReadCSV(*flagInput)
	if err != nil {
		return fmt.Errorf("reading CSV: %w", err)
	}`
		}
		imports = []string{"fmt", "os"}
	}
	if len(columns) > 0 {
		code += "\n\t" + projectSourceColumnsCode(columns) // -columns: the named columns, in the order named
	}

	frag := fromInitFragment("records", code, imports)
	frag.Params = params
	// Advisory column types for the record-mode expr transpiler (Phase 4):
	// the same sampling typed mode trusts. Only without user type
	// overrides (overrides change runtime types) and only for file input.
	// Failure to sample is not an error — downstream just uses the VM.
	if filename != "" && len(typeOverrides) == 0 && (defaultType == "" || defaultType == "auto") {
		if schema, _, err := lib.SampleCSVSchema(filename, "", 0); err == nil {
			frag.AdvisoryTypes = keepColumns(advisoryFromSchema(schema), columns)
		}
	}
	return lib.WriteCodeFragment(frag)
}

// advisoryFromSchema flattens a sampled TypedSchema into the record-mode
// advisory type map (CSV name → Go type).
func advisoryFromSchema(schema *lib.TypedSchema) map[string]string {
	m := make(map[string]string, len(schema.Fields))
	for _, f := range schema.Fields {
		if f.JSON {
			m[f.Name] = "json" // a nested value: no native emission, the VM opens it
			continue
		}
		m[f.Name] = f.GoType
	}
	return m
}

// generateFromCSVCodeTyped emits a Phase-2 typed-mode init fragment.
// Samples the CSV header + 1000 rows to infer per-column Go types,
// emits the corresponding struct definition, and produces a
// typed.ReadCSV[GeneratedType] call.
func generateFromCSVCodeTyped(filename string, typeOverrides map[string]string, defaultType string, columns []string) error {
	if filename == "" {
		return lib.WriteErrorAndExit(getCommandString(),
			fmt.Errorf("ssql generate go -typed: 'from' from stdin not supported in typed mode (need a file to sample for schema inference)"))
	}
	// `-type COL TYPE` / `-default-type` fix a column's Go type; the
	// sample decides the rest. (Typed codegen refused overrides until
	// v4.91.0 — the remedy the exec error names had no typed form.)
	// -columns: the struct holds only those columns, in that order, so
	// the reader decodes and clones only those (DFC158 §4: the full
	// seven-column struct of a 14.6 M-row file read in 1.05 s, the one
	// column the pipeline used in 0.39 s).
	opts := typeOptionsFrom(typeOverrides, defaultType)
	opts.Columns = columns
	schema, structDef, err := lib.SampleCSVSchema(filename, "", 0, opts)
	if err != nil {
		return lib.WriteErrorAndExit(getCommandString(),
			fmt.Errorf("ssql generate go -typed: %w", err))
	}

	params := []lib.CodeParam{{
		Name:    "input",
		Default: filename,
		Help:    "input CSV file",
		VarName: "flagInput",
	}}
	imports := []string{"github.com/rosscartlidge/ssql/v4/typed"}
	if needsTimeImport(schema) {
		imports = append(imports, "time")
	}

	// Always emit BOTH templates. The planner inspects downstream
	// fragments and either keeps the parallel form (typed.ReadCSVParallel
	// → Stream[T]) or downgrades to the serial alternative
	// (typed.ReadCSV → iter.Seq[T]) when no downstream needs Stream.
	fmtOpts := timeFormatOptionsCode(fromTimeFormats, "TimeFormat") + emptyOptionCode("EmptyAsZero")
	parallelCode := fmt.Sprintf(`records := typed.ReadCSVParallel[%s](*flagInput, 0%s)`, schema.TypeName, fmtOpts)
	parallelImports := append([]string{}, imports...)
	serialCode := fmt.Sprintf(`records := typed.ReadCSV[%s](*flagInput%s)`, schema.TypeName, fmtOpts)
	serialImports := append([]string{}, imports...)

	frag := fromInitFragment("records", parallelCode, parallelImports)
	frag.Params = params
	frag.OutputTypedSchema = schema
	frag.StructDefs = []string{structDef}
	frag.IsStream = true
	frag.Capabilities = &lib.Capabilities{
		Accepts:  lib.ShapeNone,
		Produces: lib.ShapeStream,
	}
	frag.AltCodeIfSeq = serialCode
	frag.AltImportsIfSeq = serialImports
	frag.AltCapabilitiesIfSeq = &lib.Capabilities{
		Accepts:  lib.ShapeNone,
		Produces: lib.ShapeSeqTyped,
	}
	return lib.WriteCodeFragment(frag)
}

// needsTimeImport reports whether any field in the schema uses the
// time.Time type (or pointer to it). Used to decide whether to include
// "time" in the fragment's import list.
func needsTimeImport(s *lib.TypedSchema) bool {
	for _, f := range s.Fields {
		if f.GoType == "time.Time" || f.GoType == "*time.Time" {
			return true
		}
	}
	return false
}

// generateFromMultiCSVCode generates Go code for multi-file CSV reading.
func generateFromMultiCSVCode(files []string, typeOverrides map[string]string, defaultType string, sourceField string) error {
	// For now, generate code that reads files sequentially
	// TODO: implement proper multi-file code generation
	return fmt.Errorf("code generation for multi-file CSV not yet implemented — use single file with -generate")
}

// generateCSVConfigCode generates Go code for CSV config with type overrides
func generateCSVConfigCode(typeOverrides map[string]string, defaultType string) string {
	return generateDelimConfigCode(typeOverrides, defaultType, "','")
}

// generateDelimConfigCode is generateCSVConfigCode with the Delimiter
// literal supplied — "','" for CSV, "0" (auto-detect from the header)
// for TSV.
func generateDelimConfigCode(typeOverrides map[string]string, defaultType string, delimLiteral string) string {
	return delimConfigCode("csvConfig", typeOverrides, defaultType, fromTimeFormats, fromEmptyZero, delimLiteral)
}

// delimConfigCode renders `cfgVar := ssql.CSVConfig{…}` for a generated
// record program ("" when every setting is the default): the source's
// stage passes its own -type/-format/-empty state, a side file its
// sidecar's typing (sideFileReadCode).
func delimConfigCode(cfgVar string, typeOverrides map[string]string, defaultType string, timeFormats map[string]string, emptyZero bool, delimLiteral string) string {
	// No config needed if using defaults
	if len(typeOverrides) == 0 && (defaultType == "" || defaultType == "auto") && len(timeFormats) == 0 && !emptyZero {
		return ""
	}

	var parts []string
	parts = append(parts, cfgVar+" := ssql.CSVConfig{")
	parts = append(parts, "\t\tHasHeaders: true,")
	parts = append(parts, fmt.Sprintf("\t\tDelimiter:  %s,", delimLiteral))
	parts = append(parts, "\t\tComment:    '#',")

	// Default type
	if defaultType != "" && defaultType != "auto" {
		parts = append(parts, fmt.Sprintf("\t\tDefaultType: %s,", fieldTypeGoExpr(defaultType)))
	}

	// Type overrides
	if len(typeOverrides) > 0 {
		fields := make([]string, 0, len(typeOverrides))
		for f := range typeOverrides {
			fields = append(fields, f)
		}
		sort.Strings(fields) // stable generated source
		parts = append(parts, "\t\tTypeOverrides: map[string]ssql.FieldType{")
		for _, field := range fields {
			parts = append(parts, fmt.Sprintf("\t\t\t%q: %s,", field, fieldTypeGoExpr(typeOverrides[field])))
		}
		parts = append(parts, "\t\t},")
	}
	if lit := timeFormatsLiteral(timeFormats); lit != "" {
		parts = append(parts, lit)
	}
	if emptyZero {
		parts = append(parts, "\t\tEmptyAsZero: true,")
	}

	parts = append(parts, "\t}")

	return strings.Join(parts, "\n\t")
}

// readCSVHeadersFromReader reads just the header row from a reader
// ssqlStreamStart is how ssql's own record stream begins: JSON Lines whose
// first line is the _schema header.
const ssqlStreamStart = `{"_schema":`

// refuseSSQLStream refuses ssql's own stream read as delimited text. The
// FAQ's model wrote `… | ssql ifft … | ssql from csv` (2026-12-08): from
// csv failed on a "bare \" in non-quoted-field", and from tsv read the
// JSON as rows of mangled cells and exited 0. A stage reads the stage
// before it as it is; from csv and from tsv are for files and other
// programs' output. The input is handed on unconsumed.
func refuseSSQLStream(r io.Reader, format string) (io.Reader, error) {
	br := bufio.NewReader(r)
	if head, _ := br.Peek(len(ssqlStreamStart)); string(head) == ssqlStreamStart {
		return nil, fmt.Errorf("from %s: the input is ssql's own record stream (JSON Lines with a _schema line), not %s. "+
			"Every ssql stage reads the stage before it as it is, so leave out `ssql from %s` here; "+
			"a stream saved to a file is read with `ssql from FILE`", format, strings.ToUpper(format), format)
	}
	return br, nil
}

// peekDelimitedHeader returns the header row of a delimited stream
// WITHOUT consuming it, plus the reader to continue with. It grows the
// peek only until the first newline has arrived, so a slow or live
// stream is not held for a full buffer; a header longer than the peek
// limit (or an unparsable one) yields nil and the column order falls
// back to the records' own.
func peekDelimitedHeader(r io.Reader, comma rune) ([]string, io.Reader) {
	const limit = 1 << 20
	br := bufio.NewReaderSize(r, limit)
	want := 1
	for {
		// Look at everything that has arrived, never less than asked and
		// never past the limit. A regular file fills the whole buffer on
		// the first read; asking for Buffered()+1 then overshot the limit
		// and gave up without looking for the newline, so every file over
		// 1 MB lost its header (schema mode on a 1.2 GB CSV listed no
		// fields, found by Ross).
		n := br.Buffered()
		if n < want {
			n = want
		}
		if n > limit {
			n = limit
		}
		buf, err := br.Peek(n)
		if i := bytes.IndexByte(buf, '\n'); i >= 0 || err != nil {
			if i >= 0 {
				buf = buf[:i+1]
			}
			cr := csv.NewReader(bytes.NewReader(buf))
			cr.Comma = comma
			cr.LazyQuotes = true
			header, herr := cr.Read()
			if herr != nil {
				return nil, br
			}
			return header, br
		}
		if n >= limit {
			return nil, br // a header longer than the peek limit
		}
		// Ask for one byte more than has arrived: Peek fills with whatever
		// the source has ready, so this follows the stream's own pace.
		want = n + 1
	}
}

func readCSVHeadersFromReader(r io.Reader) ([]string, error) {
	reader := csv.NewReader(r)
	headers, err := reader.Read()
	if err != nil {
		return nil, err
	}
	return headers, nil
}


// executeFromCSVLast: `from csv FILE -last N` — the seek-based tail
// (ssql.TailCSVFile). Same result as `| limit -last N`; O(N) instead of
// a full read. Schema mode and codegen follow -sample's shape.
func executeFromCSVLast(inputFile string, typeOverrides map[string]string, defaultType string, columns []string, n int, generate bool) (err error) {
	defer recoverCellError(&err)
	if schemaMode() {
		return executeFromCSV(inputFile, typeOverrides, defaultType, columns, generate)
	}
	csvConfig, err := buildCSVConfig(typeOverrides, defaultType)
	if err != nil {
		return err
	}
	if shouldGenerate(generate) {
		if err := checkSourceColumnsForCodegen(inputFile, "csv", columns, "from csv"); err != nil {
			return err
		}
		return generateFromFileLastCode("ssql.TailCSVFile", "input CSV file", inputFile, n,
			sourceCodegenExtras{configCode: generateCSVConfigCode(typeOverrides, defaultType), postCode: projectSourceColumnsCode(columns)})
	}
	records, err := ssql.TailCSVFile(inputFile, n, csvConfig)
	if err != nil {
		return err
	}
	var csvHeaders []string
	if f, ferr := os.Open(inputFile); ferr == nil {
		csvHeaders, _ = readCSVHeadersFromReader(f)
		f.Close()
	}
	return writeDelimitedSource(records, csvHeaders, columns, inputFile, "from csv")
}

// generateFromFileLastCode emits the record-mode init fragment for a
// seek-based tail (CSV/TSV/JSONL share the shape; only the primitive
// differs). One form for all modes — a Record source works in typed
// pipelines through the planner boundary, exactly like -sample.
func generateFromFileLastCode(fn, help, inputFile string, n int, extras sourceCodegenExtras) error {
	params := []lib.CodeParam{
		{Name: "input", Default: inputFile, Help: help, VarName: "flagInput"},
		{Name: "last-n", Default: fmt.Sprintf("%d", n), Help: "rows to keep from the end of the file", VarName: "flagLastN", Type: "int"},
	}
	code := extras.wrap(fmt.Sprintf(`records, err := %s(*flagInput, *flagLastN%s)
	if err != nil {
		return fmt.Errorf("reading tail: %%w", err)
	}`, fn, extras.configArg()))
	frag := fromInitFragment("records", code, []string{"fmt"})
	frag.Params = params
	return lib.WriteCodeFragment(frag)
}
