package commands

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"iter"
	"os"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

func registerFromTSV(cmd *cf.SubcommandBuilder) {
	sub := zoneFlag(cmd.Subcommand("tsv")).
		Description("Read TSV file(s) or stdin").
		Example("ssql from tsv data.tsv | ssql to table", "Read TSV file").
		Example("ssql from tsv *.tsv | ssql to table", "Read multiple TSV files").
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
		Flag("-unordered").
		Bool().
		Global().
		Help("Don't preserve file order in pushdown (faster, lower memory)").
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
		Completer(&cf.FileCompleter{Pattern: "*.tsv"}).
		Global().
		Default("").
		Help("Input TSV file(s) (or stdin if not specified)").
		Done().
		Handler(func(ctx *cf.Context) (err error) {
			if err := resolveFromZone(ctx); err != nil {
				return err
			}
			defer recoverCellError(&err)
			cfg := extractMultiFileConfig(ctx)
			typeOverrides := make(map[string]string)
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
			if typeOverrides, formats, err = resolveSidecarTypes(cfg.files, typeOverrides, sidecar, noSidecar, formats); err != nil {
				return err
			}
			typeOverrides = applyTimeFormats(typeOverrides, formats)
			defaultType, _ := ctx.GlobalFlags["-default-type"].(string)
			csvConfig, err := buildCSVConfig(typeOverrides, defaultType)
			if err != nil {
				return err
			}
			csvConfig.Delimiter = 0 // auto-detect from the header
			types := typeArgs{overrides: typeOverrides, defaultType: defaultType, cfg: csvConfig, columns: cfg.columns}
			if len(cfg.columns) > 0 {
				if dup := firstRepeated(cfg.columns); dup != "" {
					return fmt.Errorf("from tsv: -columns lists %q twice", dup)
				}
				if rv, _ := ctx.GlobalFlags["-records"].(bool); rv {
					return fmt.Errorf("from tsv -records does not take -columns (the count is the same)")
				}
				if len(ctx.RemainingArgs) > 0 {
					return fmt.Errorf("from tsv -columns cannot combine with pushdown (--) — include the columns in the pushed-down stages instead")
				}
			}

			if rv, _ := ctx.GlobalFlags["-records"].(bool); rv {
				sn := int64(-1)
				if v, _ := ctx.GlobalFlags["-sample"].(int); v > 0 {
					sn = int64(v)
				}
				return runFromRecords("tsv", cfg.files, sn)
			}
			sampleN, _ := ctx.GlobalFlags["-sample"].(int)
			sampleSeed, _ := ctx.GlobalFlags["-sample-seed"].(int)
			if sampleN > 0 {
				if len(cfg.files) != 1 {
					return fmt.Errorf("from %s -sample needs exactly one file (got %d) — for stdin or multi-file input use the `sample` pipe stage", "tsv", len(cfg.files))
				}
				if len(ctx.RemainingArgs) > 0 {
					return fmt.Errorf("from tsv -sample cannot combine with pushdown (--)")
				}
				return executeFromTSVSample(cfg.files[0], types, sampleN, int64(sampleSeed), flagWasProvided(ctx, "-sample-seed"), cfg.generate)
			}
			lastN, _ := ctx.GlobalFlags["-last"].(int)
			if lastN > 0 {
				if sampleN > 0 {
					return fmt.Errorf("from tsv: -last and -sample are exclusive — pick one")
				}
				if len(cfg.files) != 1 {
					return fmt.Errorf("from tsv -last needs exactly one file (got %d) — for stdin or multi-file input use `limit -last`", len(cfg.files))
				}
				if len(ctx.RemainingArgs) > 0 {
					return fmt.Errorf("from tsv -last cannot combine with pushdown (--)")
				}
				return executeFromTSVLast(cfg.files[0], types, lastN, cfg.generate)
			}
			if lastN < 0 {
				return fmt.Errorf("from tsv -last must be positive, got %d", lastN)
			}
			if sampleN < 0 {
				return fmt.Errorf("from tsv -sample must be positive, got %d", sampleN)
			}

			if len(ctx.RemainingArgs) > 0 {
				if len(cfg.files) == 0 {
					return fmt.Errorf("pushdown (--) requires at least one file")
				}
				return executeFromMultiFilePushdown(cfg.files, "tsv", cfg.sourceField, cfg.unordered, ctx.RemainingArgs)
			}

			if len(cfg.files) <= 1 {
				inputFile := ""
				if len(cfg.files) == 1 {
					inputFile = cfg.files[0]
				}
				return executeFromTSV(inputFile, types, cfg.generate)
			}

			readFile := func(file *os.File) iter.Seq[ssql.Record] {
				return ssql.ReadTSVFromReaderWithConfig(file, csvConfig)
			}
			readHeaders := func(filename string) ([]string, error) {
				file, err := os.Open(filename)
				if err != nil {
					return nil, err
				}
				defer file.Close()
				return readTSVHeaders(file)
			}
			return executeFromMultiFile(cfg, "TSV", readFile, readHeaders)
		}).
		Done()
}

// typeArgs is a source stage's `-type` / `-default-type` state in the
// three forms its paths need: the raw flag values (codegen), and the
// resolved CSVConfig (exec).
type typeArgs struct {
	overrides   map[string]string
	defaultType string
	cfg         ssql.CSVConfig
	columns     []string // -columns: the projection, in the order given
}

func (t typeArgs) options() lib.TypeOptions {
	o := typeOptionsFrom(t.overrides, t.defaultType)
	o.Columns = t.columns
	return o
}

// defaultTypeArgs is "no overrides": sampled column types, delimiter
// auto-detected.
func defaultTypeArgs() typeArgs { return typeArgs{cfg: ssql.DefaultTSVConfig()} }

// executeFromTSV handles TSV reading for both the subcommand and bare form.
func executeFromTSV(inputFile string, types typeArgs, generate bool) error {
	if schemaMode() {
		var r io.Reader = os.Stdin
		if inputFile != "" {
			f, err := ssql.OpenInput(inputFile) // a file or a URL
			if err != nil {
				return fmt.Errorf("reading TSV file: %w", err)
			}
			defer f.Close()
			r = f
		}
		r, err := refuseSSQLStream(r, "tsv")
		if err != nil {
			return err
		}
		// Same delimiter auto-detection as the readers and typed
		// sampling (first non-identifier byte; default tab) — a raw
		// tab split here made Ctrl-X f field completion on a
		// pipe-delimited file offer one bogus "name|age|dept" field.
		br := bufio.NewReader(r)
		line, _ := br.ReadString('\n')
		line = strings.TrimRight(line, "\r\n")
		delim := lib.DetectDelimInHeader(line)
		cr := csv.NewReader(strings.NewReader(line))
		cr.Comma = rune(delim)
		headers, err := cr.Read()
		if err != nil {
			headers = strings.Split(line, string(delim))
		}
		if err := checkTypeOverrideColumns(headers, types.overrides, "from tsv", fromWithoutSidecar); err != nil {
			return err
		}
		// hand the header line back so the reader sees the whole file
		if err := checkSourceColumns(headers, types.columns, "from tsv"); err != nil {
			return err
		}
		cfg := types.cfg
		cfg.Delimiter = rune(delim)
		in := io.MultiReader(strings.NewReader(line+"\n"), br)
		return writeSchemaModeDelimited(os.Stdout, sourceColumnsOrder(headers, types.columns), types.overrides, projectSourceColumns(ssql.ReadTSVFromReaderWithConfig(in, cfg), types.columns))
	}

	if shouldGenerate(generate) {
		return generateFromTSVCode(inputFile, types)
	}

	// The header row gives the column order (the reader's own schema is
	// name-sorted) — peeked, not consumed, so it works for a pipe too.
	var records iter.Seq[ssql.Record]
	var in io.Reader
	var tsvHeaders []string
	src := io.Reader(os.Stdin)
	if inputFile != "" {
		file, err := ssql.OpenInput(inputFile) // a file or a URL
		if err != nil {
			return fmt.Errorf("reading TSV file: %w", err)
		}
		defer file.Close()
		src = file
	}
	src, err := refuseSSQLStream(src, "tsv")
	if err != nil {
		return err
	}
	tsvHeaders, in = peekDelimitedHeader(src, '\t')
	// the columns -type and a sidecar name must be in the header, as in
	// schema mode above (unchecked here until 2026-11-11: a typo was
	// silently ignored); the peek splits on tab, the reader detects the
	// delimiter, so a one-field peek is split the reader's way
	checkHeaders := tsvHeaders
	if len(checkHeaders) == 1 {
		checkHeaders = splitDelimHeader(checkHeaders[0])
	}
	if err := checkTypeOverrideColumns(checkHeaders, types.overrides, "from tsv", fromWithoutSidecar); err != nil {
		return err
	}
	records = ssql.ReadTSVFromReaderWithConfig(in, types.cfg)
	return writeDelimitedSource(records, tsvHeaders, types.columns, inputFile, "from tsv")
}

// generateFromTSVCode generates Go code for reading TSV.
func generateFromTSVCode(filename string, types typeArgs) error {
	if typedMode() {
		return generateFromTSVCodeTyped(filename, types)
	}
	if filename != "" {
		if err := checkSourceColumnsForCodegen(filename, "tsv", types.columns, "from tsv"); err != nil {
			return err
		}
	}

	var code string
	var imports []string
	var params []lib.CodeParam

	configCode := generateDelimConfigCode(types.overrides, types.defaultType, "0 /* auto-detect */")
	if filename == "" {
		if configCode != "" {
			code = configCode + "\n\trecords := ssql.ReadTSVFromReaderWithConfig(os.Stdin, csvConfig)"
		} else {
			code = `records := ssql.ReadTSVFromReader(os.Stdin)`
		}
		imports = []string{"os"}
	} else {
		params = append(params, lib.CodeParam{Name: "input", Default: filename, Help: "input TSV file", VarName: "flagInput"})
		if configCode != "" {
			code = configCode + `
	records, err := ssql.ReadTSVWithConfig(*flagInput, csvConfig)
	if err != nil {
		return fmt.Errorf("reading TSV: %w", err)
	}`
		} else {
			code = `records, err := ssql.ReadTSV(*flagInput)
	if err != nil {
		return fmt.Errorf("reading TSV: %w", err)
	}`
		}
		imports = []string{"fmt", "os"}
	}
	if len(types.columns) > 0 {
		code += "\n\t" + projectSourceColumnsCode(types.columns) // -columns: the named columns, in the order named
	}

	frag := fromInitFragment("records", code, imports)
	frag.Params = params
	return lib.WriteCodeFragment(frag)
}

// typedDelimArg renders the optional typed.WithDelim(...) trailing arg
// for a detected delimiter — empty for the default tab. Shared by the
// from-tsv typed init and the typed join right-side reader.
func typedDelimArg(delim byte) string {
	if delim == '\t' {
		return ""
	}
	switch delim {
	case '|':
		return ", typed.WithDelim('|')"
	case ':':
		return ", typed.WithDelim(':')"
	case ',':
		return ", typed.WithDelim(',')"
	case ';':
		return ", typed.WithDelim(';')"
	case ' ':
		return ", typed.WithDelim(' ')"
	default:
		return fmt.Sprintf(", typed.WithDelim(0x%02x)", delim)
	}
}

// generateFromTSVCodeTyped emits a Phase-1.8 typed-mode init fragment
// for `ssql from tsv FILE`. Auto-detects the delimiter (first
// non-identifier byte in the header; defaults to '\t'), samples the
// file to infer per-column Go types, emits the corresponding struct
// definition, and produces a typed.ReadDelim[T] /
// typed.ReadDelimParallel[T] call. When the detected delimiter is
// not '\t', emits a typed.WithDelim(...) option.
func generateFromTSVCodeTyped(filename string, types typeArgs) error {
	if filename == "" {
		return lib.WriteErrorAndExit(getCommandString(),
			fmt.Errorf("ssql generate go -typed: 'from tsv' from stdin not supported in typed mode (need a file to sample for schema inference)"))
	}

	schema, structDef, delim, err := lib.SampleTSVSchema(filename, "", 0, types.options())
	if err != nil {
		return lib.WriteErrorAndExit(getCommandString(),
			fmt.Errorf("ssql generate go -typed: %w", err))
	}

	delimArg := typedDelimArg(delim)

	params := []lib.CodeParam{{
		Name: "input", Default: filename, Help: "input TSV file", VarName: "flagInput",
	}}
	imports := []string{"github.com/rosscartlidge/ssql/v4/typed"}
	if needsTimeImport(schema) {
		imports = append(imports, "time")
	}

	// Always emit BOTH templates; planner picks per pipeline.
	fmtOpts := timeFormatOptionsCode(fromTimeFormats, "DelimTimeFormat") + emptyOptionCode("DelimEmptyAsZero")
	parallelCode := fmt.Sprintf(`records := typed.ReadDelimParallel[%s](*flagInput, 0%s%s)`, schema.TypeName, delimArg, fmtOpts)
	parallelImports := append([]string{}, imports...)
	serialCode := fmt.Sprintf(`records := typed.ReadDelim[%s](*flagInput%s%s)`, schema.TypeName, delimArg, fmtOpts)
	serialImports := append([]string{}, imports...)

	frag := fromInitFragment("records", parallelCode, parallelImports)
	frag.Params = params
	frag.OutputTypedSchema = schema
	frag.StructDefs = []string{structDef}
	frag.IsStream = true
	frag.Capabilities = &lib.Capabilities{Accepts: lib.ShapeNone, Produces: lib.ShapeStream}
	frag.AltCodeIfSeq = serialCode
	frag.AltImportsIfSeq = serialImports
	frag.AltCapabilitiesIfSeq = &lib.Capabilities{Accepts: lib.ShapeNone, Produces: lib.ShapeSeqTyped}
	return lib.WriteCodeFragment(frag)
}

func readTSVHeaders(r io.Reader) ([]string, error) {
	scanner := bufio.NewScanner(r)
	if !scanner.Scan() {
		return nil, fmt.Errorf("empty file")
	}
	header := scanner.Text()
	sep := ssql.DetectTSVSeparator(header)
	return strings.Split(header, string(sep)), nil
}

// executeFromTSVSample is the -sample path for TSV (byte-offset
// sampling; delimiter auto-detected by the standard TSV reader).
func executeFromTSVSample(inputFile string, types typeArgs, n int, seed int64, seedGiven bool, generate bool) error {
	resolvedSeed := resolveSampleSeed(seed, seedGiven, "-sample-seed")
	if shouldGenerate(generate) {
		if err := checkSourceColumnsForCodegen(inputFile, "tsv", types.columns, "from tsv"); err != nil {
			return err
		}
		return generateFromFileSampleCode("ssql.SampleTSVFile", "input TSV file", inputFile, n, resolvedSeed,
			sourceCodegenExtras{configCode: generateDelimConfigCode(types.overrides, types.defaultType, "0 /* auto-detect */"), postCode: projectSourceColumnsCode(types.columns)})
	}
	records, err := ssql.SampleTSVFile(inputFile, n, resolvedSeed, types.cfg)
	if err != nil {
		return err
	}
	return writeDelimitedSource(records, nil, types.columns, inputFile, "from tsv")
}


// executeFromTSVLast: `from tsv FILE -last N` (seek-based tail).
func executeFromTSVLast(inputFile string, types typeArgs, n int, generate bool) error {
	if schemaMode() {
		return executeFromTSV(inputFile, types, generate)
	}
	if shouldGenerate(generate) {
		if err := checkSourceColumnsForCodegen(inputFile, "tsv", types.columns, "from tsv"); err != nil {
			return err
		}
		return generateFromFileLastCode("ssql.TailTSVFile", "input TSV file", inputFile, n,
			sourceCodegenExtras{configCode: generateDelimConfigCode(types.overrides, types.defaultType, "0 /* auto-detect */"), postCode: projectSourceColumnsCode(types.columns)})
	}
	records, err := ssql.TailTSVFile(inputFile, n, types.cfg)
	if err != nil {
		return err
	}
	var headers []string
	if f, ferr := os.Open(inputFile); ferr == nil {
		headers, _ = readTSVHeaders(f)
		f.Close()
	}
	return writeDelimitedSource(records, headers, types.columns, inputFile, "from tsv")
}
