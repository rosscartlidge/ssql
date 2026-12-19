package commands

import (
	"bytes"
	"slices"
	"bufio"
	"fmt"
	"io"
	"iter"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// RegisterFrom registers the from subcommand with nested format subcommands.
// Supports both explicit format: "ssql from csv data.csv"
// and extension inference: "ssql from data.csv" (bare form).
func RegisterFrom(cmd *cf.CommandBuilder) *cf.CommandBuilder {
	fromCmd := cmd.Subcommand("from").
		Description("Read data from files or command output. Tab-complete the filename to enable field completion in downstream commands (where, group-by, etc).").
		Example("ssql from data.csv | ssql where -if age gt 18", "Read CSV (infers format from extension)").
		Example("ssql from csv data.csv -type zipcode string", "Read CSV with explicit format and type overrides")

	// Format subcommands
	registerFromCSV(fromCmd)
	registerFromTSV(fromCmd)
	registerFromLines(fromCmd)
	registerFromRange(fromCmd)
	registerFromJSON(fromCmd)
	registerFromJSONL(fromCmd)
	registerFromArrow(fromCmd)
	registerFromParquet(fromCmd)
	registerFromWAV(fromCmd)
	registerFromXLSX(fromCmd)

	// Operational subcommands
	registerFromSSH(fromCmd)
	registerFromCatalog(fromCmd)

	// Bare "from FILE" handler — infers format from extension
	fromCmd.
		Flag("-generate", "-g").
		Bool().
		Global().
		Help("Generate Go code instead of executing").
		Done().
		Flag("-records").
		Bool().
		Global().
		Default(false).
		Help("Print only the record count this invocation would produce (cheapest per format: parquet footer, line count for csv/tsv/jsonl) and exit").
		Done()
	emptyFlag(formatFlag(zoneFlag(sidecarFlags(fromCmd)), readerFormatHelp)).
		Flag("FILE").
		String().
		Variadic().
		Completer(&cf.FileCompleter{Pattern: "*.{csv,tsv,json,jsonl,arrow,parquet,wav,xlsx}"}).
		Global().
		Default("").
		Help("Input file (format inferred from extension). Reads JSONL from stdin if not specified.").
		Done().
		Handler(func(ctx *cf.Context) error {
			if err := resolveFromZone(ctx); err != nil {
				return err
			}
			var files []string
			var generate bool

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

			// Parquet files, several or a pattern: from parquet reads them
			// as one stream (its own multi-file reader, not the format
			// table's single-file route).
			if len(files) > 0 {
				if fi, _ := formatForPath(files[0]); fi.Name == "parquet" {
					expanded, err := ssql.ExpandFilePatterns(files)
					if err != nil {
						return err
					}
					if rv, _ := ctx.GlobalFlags["-records"].(bool); rv {
						return runFromRecords("parquet", expanded, -1)
					}
					return executeFromParquet(files, expanded, nil, generate)
				}
			}

			// The bare form reads one file otherwise; say which
			// subcommand reads several of this kind.
			if len(files) > 1 {
				switch fi, _ := formatForPath(files[0]); fi.Name {
				case "csv", "tsv", "json", "jsonl":
					return fmt.Errorf("bare 'from' only supports a single file — for multiple files use: ssql from %s %s %s ...",
						fi.Name, files[0], files[1])
				default:
					return fmt.Errorf("bare 'from' only supports a single file, and %s files are read one at a time", files[0])
				}
			}

			inputFile := ""
			if len(files) == 1 {
				inputFile = files[0]
			}

			if inputFile == "" {
				// No file — default to JSONL from stdin
				return executeFromJSON("", defaultTypeArgs(), generate)
			}

			// Detect format from extension, delegate
			if rv, _ := ctx.GlobalFlags["-records"].(bool); rv {
				return runFromRecords("", []string{inputFile}, -1)
			}
			// Route via the format authority table (DFC116) — the
			// extension grammar lives there; the reactions differ:
			// unknown URL exts refuse loudly (a presigned URL's query
			// never reaches pathExt), unknown local exts default to
			// JSON (historical contract).
			fi, known := formatForPath(inputFile)
			if ssql.IsHTTPURL(inputFile) && !known {
				return fmt.Errorf("from %s: cannot infer format from URL path — use an explicit subcommand (from csv URL, from parquet URL, …)", inputFile)
			}
			switch fi.Name {
			case "csv", "tsv":
				// A delimited file's schema sidecar applies in the bare
				// form too (DFC146).
				sidecar, noSidecar := sidecarFlagValues(ctx)
				formats, err := parseFormatFlags(ctx)
				if err != nil {
					return err
				}
				if err := applyEmptyFlag(ctx); err != nil {
					return err
				}
				overrides, formats, err := resolveSidecarTypes([]string{inputFile}, nil, sidecar, noSidecar, formats)
				if err != nil {
					return err
				}
				overrides = applyTimeFormats(overrides, formats)
				if fi.Name == "csv" {
					return executeFromCSV(inputFile, overrides, "auto", nil, generate)
				}
				types := defaultTypeArgs()
				if len(overrides) > 0 || fromEmptyZero {
					cfg, err := buildCSVConfig(overrides, "auto")
					if err != nil {
						return err
					}
					cfg.Delimiter = 0 // auto-detect from the header
					types = typeArgs{overrides: overrides, defaultType: "auto", cfg: cfg}
				}
				return executeFromTSV(inputFile, types, generate)
			case "lines":
				return executeFromLines(inputFile, generate)
			case "json", "jsonl":
				return executeFromJSON(inputFile, defaultTypeArgs(), generate)
			case "arrow":
				return executeFromArrow(inputFile, generate)
			case "wav":
				return executeFromWAV(inputFile, -1, generate)
			case "xlsx":
				return executeFromXLSX(inputFile, "", generate)
			default:
				return executeFromJSON(inputFile, defaultTypeArgs(), generate)
			}
		}).
		Done()

	fromCmd.Done()
	return cmd
}

// --- Shared types and helpers ---

// multiFileConfig holds common options for multi-file reading.
type multiFileConfig struct {
	files        []string
	mergeSchemas bool
	sourceField  string
	generate     bool
	unordered    bool
	columns      []string // -columns: the projection, in the order given
}

// extractMultiFileConfig extracts multi-file flags from autocli context.
func extractMultiFileConfig(ctx *cf.Context) multiFileConfig {
	var cfg multiFileConfig

	if filesVal, ok := ctx.GlobalFlags["FILE"]; ok {
		switch v := filesVal.(type) {
		case []string:
			cfg.files = v
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					cfg.files = append(cfg.files, s)
				}
			}
		case string:
			if v != "" {
				cfg.files = []string{v}
			}
		}
	}
	if msVal, ok := ctx.GlobalFlags["-merge-schemas"]; ok {
		cfg.mergeSchemas = msVal.(bool)
	}
	if srcVal, ok := ctx.GlobalFlags["-source"]; ok {
		cfg.sourceField = srcVal.(string)
	}
	if genVal, ok := ctx.GlobalFlags["-generate"]; ok {
		cfg.generate = genVal.(bool)
	}
	if uVal, ok := ctx.GlobalFlags["-unordered"]; ok {
		cfg.unordered = uVal.(bool)
	}
	cfg.columns = flagStringList(ctx.GlobalFlags["-columns"])
	return cfg
}

// flagStringList is an accumulated string flag's values ([]string, []any
// or one string), nil when unset.
func flagStringList(v any) []string {
	switch v := v.(type) {
	case []string:
		return v
	case []any:
		var out []string
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if v != "" {
			return []string{v}
		}
	}
	return nil
}

// checkSourceColumns validates a source's -columns: a name listed twice
// is a typo the lanes would trip on differently (the typed struct would
// not compile), and an unknown name is an error listing the header, as
// the Parquet reader's is. A nil header (a pipe not yet read) skips the
// second check; the projection then yields absent values, as include's
// would.
func checkSourceColumns(headers, columns []string, cmd string) error {
	if dup := firstRepeated(columns); dup != "" {
		return fmt.Errorf("%s: -columns lists %q twice", cmd, dup)
	}
	if headers == nil {
		return nil
	}
	for _, c := range columns {
		if !slices.Contains(headers, c) {
			return fmt.Errorf("%s: -columns names %q, which is not in the header (available: %s)", cmd, c, strings.Join(headers, ", "))
		}
	}
	return nil
}

// sourceColumnsOrder is the output column order of a source: its -columns
// in the order given, else the header.
func sourceColumnsOrder(headers, columns []string) []string {
	if len(columns) > 0 {
		return columns
	}
	return headers
}

// projectSourceColumns is the exec form of a source's -columns: the named
// columns, in the order named (ssql.Project, the primitive include calls).
func projectSourceColumns(records iter.Seq[ssql.Record], columns []string) iter.Seq[ssql.Record] {
	if len(columns) == 0 {
		return records
	}
	return ssql.Select(func(r ssql.Record) ssql.Record { return ssql.Project(r, columns...) })(records)
}

// projectSourceColumnsCode is the record-mode code of that projection,
// following a source's read in its init fragment ("" without -columns).
func projectSourceColumnsCode(columns []string) string {
	if len(columns) == 0 {
		return ""
	}
	quoted := make([]string, len(columns))
	for i, c := range columns {
		quoted[i] = fmt.Sprintf("%q", c)
	}
	return fmt.Sprintf(`records = ssql.Select(func(r ssql.Record) ssql.Record {
		return ssql.Project(r, %s)
	})(records)`, strings.Join(quoted, ", "))
}

// writeDelimitedSource is the exec tail every CSV/TSV source path shares:
// the -columns check and projection, field-value caching for completion,
// and the write with the header's (or the projection's) column order.
func writeDelimitedSource(records iter.Seq[ssql.Record], headers, columns []string, inputFile, cmd string) error {
	if err := checkSourceColumns(headers, columns, cmd); err != nil {
		return err
	}
	records = wrapWithFieldCaching(projectSourceColumns(records, columns), inputFile)
	return writeWithInferredSchema(records, writeWithInferredSchemaOptions{fieldOrder: sourceColumnsOrder(headers, columns)})
}

// checkSourceColumnsForCodegen is the -columns check at generation time,
// against the file's header when the file is readable here (a URL is
// checked when the program runs); the error is a fragment, as every
// generation-time error is.
func checkSourceColumnsForCodegen(filename, format string, columns []string, cmd string) error {
	if len(columns) == 0 {
		return nil
	}
	headers, err := readFileHeader(filename, format)
	if err != nil {
		headers = nil
	}
	if err := checkSourceColumns(headers, columns, cmd); err != nil {
		return lib.WriteErrorAndExit(getCommandString(), err)
	}
	return nil
}

// keepColumns restricts an advisory type map to the projected columns.
func keepColumns(types map[string]string, columns []string) map[string]string {
	if len(columns) == 0 || types == nil {
		return types
	}
	out := make(map[string]string, len(columns))
	for _, c := range columns {
		if t, ok := types[c]; ok {
			out[c] = t
		}
	}
	return out
}

// fileReaderFunc opens a file and returns a record iterator.
type fileReaderFunc func(file *os.File) iter.Seq[ssql.Record]

// headerReaderFunc reads headers from a file (for CSV/TSV). Returns nil for formats without headers.
type headerReaderFunc func(filename string) ([]string, error)

// executeFromMultiFile reads multiple files of any format and outputs merged JSONL.
func executeFromMultiFile(cfg multiFileConfig, format string, readFile fileReaderFunc, readHeaders headerReaderFunc) error {
	if shouldGenerate(cfg.generate) {
		// Emit an init fragment with the command string for the optimizer (generate ssql).
		// Go code generation for multi-file is not yet supported — the code field is empty,
		// but the command string allows generate ssql to optimize the pipeline.
		frag := fromInitFragment("records", "", nil)
		return lib.WriteCodeFragment(frag)
	}

	var mergedHeaders []string

	// For formats with headers (CSV, TSV), pre-scan and validate
	if readHeaders != nil {
		allHeaders := make([][]string, len(cfg.files))
		for i, f := range cfg.files {
			headers, err := readHeaders(f)
			if err != nil {
				return fmt.Errorf("reading headers from %s: %w", f, err)
			}
			allHeaders[i] = headers
		}
		var err error
		mergedHeaders, err = mergeCSVHeaders(allHeaders, cfg.files, cfg.mergeSchemas)
		if err != nil {
			return err
		}
	}

	// Build schema from first file's first record
	firstFile, err := os.Open(cfg.files[0])
	if err != nil {
		return fmt.Errorf("opening %s: %w", cfg.files[0], err)
	}
	firstRecords := readFile(firstFile)
	next, stop := iter.Pull(firstRecords)
	firstRecord, hasFirst := next()
	stop()
	firstFile.Close()

	// For headerless formats (JSON/JSONL), derive headers from first record
	if readHeaders == nil && hasFirst {
		var firstFields []string
		for k := range firstRecord.All() {
			firstFields = append(firstFields, k)
		}
		sort.Strings(firstFields)
		mergedHeaders = firstFields

		// Scan remaining files' first records for schema validation/merge
		if len(cfg.files) > 1 {
			allHeaders := [][]string{firstFields}
			for _, f := range cfg.files[1:] {
				file, err := os.Open(f)
				if err != nil {
					return fmt.Errorf("opening %s: %w", f, err)
				}
				recs := readFile(file)
				nextR, stopR := iter.Pull(recs)
				rec, ok := nextR()
				stopR()
				file.Close()
				if ok {
					var fields []string
					for k := range rec.All() {
						fields = append(fields, k)
					}
					sort.Strings(fields)
					allHeaders = append(allHeaders, fields)
				}
			}
			mergedHeaders, err = mergeCSVHeaders(allHeaders, cfg.files, cfg.mergeSchemas)
			if err != nil {
				return err
			}
		}
	}

	if err := checkSourceColumns(mergedHeaders, cfg.columns, "from "+strings.ToLower(format)); err != nil {
		return err
	}
	schema := lib.NewSchema()
	if hasFirst {
		for _, h := range sourceColumnsOrder(mergedHeaders, cfg.columns) {
			if v, exists := ssql.Get[any](firstRecord, h); exists {
				schema.AddField(h, lib.InferTypeString(v))
			} else {
				schema.AddField(h, lib.TypeString)
			}
		}
	}
	if cfg.sourceField != "" {
		schema.AddField(cfg.sourceField, lib.TypeString)
	}

	// Concatenate records from all files, lazily. A file that will not open
	// now (it did when its header was read) fails the command.
	var openErr error
	records := func(yield func(ssql.Record) bool) {
		for i, f := range cfg.files {
			file, err := os.Open(f)
			if err != nil {
				openErr = fmt.Errorf("opening %s: %w", f, err)
				return
			}
			for r := range projectSourceColumns(readFile(file), cfg.columns) {
				if cfg.sourceField != "" {
					r = r.ToMutable().String(cfg.sourceField, cfg.files[i]).Freeze()
				}
				if !yield(r) {
					file.Close()
					return
				}
			}
			file.Close()
		}
	}

	if schemaMode() {
		// the header from the first file, and no rows (DFC170 §2.4)
		return lib.WriteJSONLWithSchema(os.Stdout, schema, func(func(ssql.Record) bool) {})
	}
	if err := lib.WriteJSONLWithSchema(os.Stdout, schema, records); err != nil {
		return err
	}
	return openErr
}

// executeFromMultiFilePushdown runs a sub-pipeline per file in parallel and merges results.
// format is "csv", "tsv", etc. pipelineArgs are the args after "--".
// Uses SplitOnPlus to support multi-stage pushdown: -- where -if x eq 1 + group-by dept
// Files are processed concurrently (capped at NumCPU) but output preserves file order.
func executeFromMultiFilePushdown(files []string, format string, sourceField string, unordered bool, pipelineArgs []string) error {
	selfBin, err := os.Executable()
	if err != nil {
		selfBin = "ssql"
	}

	pipelineGroups := ssql.SplitOnPlus(pipelineArgs)
	if schemaMode() {
		return schemaModePushdown(selfBin, files[0], format, sourceField, pipelineGroups)
	}
	maxWorkers := runtime.NumCPU()
	if maxWorkers > len(files) {
		maxWorkers = len(files)
	}

	if unordered {
		return executeMultiFilePushdownUnordered(selfBin, files, format, sourceField, pipelineGroups, maxWorkers)
	}
	return executeMultiFilePushdownOrdered(selfBin, files, format, sourceField, pipelineGroups, maxWorkers)
}

// schemaModePushdown is the pushdown's schema-mode answer: the stages run
// once, on the first file (the files share a schema), and their header is
// passed on with the -source-field column exec adds. Each child inherits
// schema mode and writes a header and no rows, which the row-merging path
// dropped, and the stage wrote no schema at all (DFC170 §2.4).
func schemaModePushdown(selfBin, file, format, sourceField string, pipelineGroups [][]string) error {
	proc := exec.Command("bash", "-c", pushdownScript(selfBin, file, format, pipelineGroups))
	proc.Stderr = os.Stderr
	out, err := proc.Output()
	if err != nil {
		return fmt.Errorf("file %s: %w", file, err)
	}
	schema := lib.ReadJSONLWithSchema(bytes.NewReader(out)).Schema
	if schema == nil {
		return nil // undetermined downstream of the pushed-down stages
	}
	if sourceField != "" {
		schema = schema.Clone()
		schema.AddField(sourceField, lib.TypeString)
	}
	return lib.WriteJSONLWithSchema(os.Stdout, schema, func(func(ssql.Record) bool) {})
}

func executeMultiFilePushdownOrdered(selfBin string, files []string, format, sourceField string, pipelineGroups [][]string, maxWorkers int) error {
	// Each file gets a channel; workers fill them concurrently, consumer reads in order.
	type fileResult struct {
		records []ssql.Record
		err     error
	}
	results := make([]chan fileResult, len(files))
	for i := range results {
		results[i] = make(chan fileResult, 1)
	}

	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup

	for i, file := range files {
		wg.Add(1)
		go func(idx int, f string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			recs, err := runFilePushdown(selfBin, f, format, sourceField, pipelineGroups)
			results[idx] <- fileResult{records: recs, err: err}
		}(i, file)
	}

	// A file whose stages failed fails the command (fail loudly): its
	// child's error is already on stderr, and the rows stop at that file.
	var failed error
	records := func(yield func(ssql.Record) bool) {
		for i := range files {
			res := <-results[i]
			if res.err != nil {
				failed = fmt.Errorf("from: file %s: %w", files[i], res.err)
				return
			}
			for _, r := range res.records {
				if !yield(r) {
					return
				}
			}
		}
	}

	err := writeWithInferredSchema(records)
	wg.Wait()
	if failed != nil {
		return failed
	}
	return err
}

func executeMultiFilePushdownUnordered(selfBin string, files []string, format, sourceField string, pipelineGroups [][]string, maxWorkers int) error {
	// Shared channel — records stream as they arrive from any file.
	// No per-file buffering, lower memory, lower latency.
	ch := make(chan ssql.Record, 1024)

	sem := make(chan struct{}, maxWorkers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed error // the first file whose stages failed (fail loudly)

	for _, file := range files {
		wg.Add(1)
		go func(f string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			recs, err := runFilePushdown(selfBin, f, format, sourceField, pipelineGroups)
			if err != nil {
				mu.Lock()
				if failed == nil {
					failed = fmt.Errorf("from: file %s: %w", f, err)
				}
				mu.Unlock()
				return
			}
			for _, r := range recs {
				ch <- r
			}
		}(file)
	}

	// Close channel when all workers finish
	go func() {
		wg.Wait()
		close(ch)
	}()

	records := func(yield func(ssql.Record) bool) {
		for r := range ch {
			if !yield(r) {
				return
			}
		}
	}

	err := writeWithInferredSchema(records)
	mu.Lock()
	defer mu.Unlock()
	if failed != nil {
		return failed
	}
	return err
}

// pushdownScript is one file's pushed-down pipeline for a local bash. With
// pipefail, because the source is the first stage: a file that will not
// open failed only `from`, and the pipeline's status was the last stage's 0.
func pushdownScript(selfBin, file, format string, pipelineGroups [][]string) string {
	return "set -o pipefail; " + ssql.BuildRemoteCommand(selfBin, file, format, pipelineGroups)
}

// runFilePushdown executes a pushdown pipeline on a single file and returns all records.
func runFilePushdown(selfBin, file, format, sourceField string, pipelineGroups [][]string) ([]ssql.Record, error) {
	proc := exec.Command("bash", "-c", pushdownScript(selfBin, file, format, pipelineGroups))
	proc.Stderr = os.Stderr

	stdout, err := proc.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("pipe: %w", err)
	}
	if err := proc.Start(); err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}

	var records []ssql.Record
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		// Skip _schema header lines
		if len(line) > 10 && strings.Contains(string(line[:20]), `"_schema"`) {
			continue
		}

		rec, err := ssql.ParseJSONLine(line)
		if err != nil {
			continue
		}
		r := rec.Freeze()
		if sourceField != "" {
			r = r.ToMutable().String(sourceField, file).Freeze()
		}
		records = append(records, r)
	}

	if err := proc.Wait(); err != nil {
		return records, fmt.Errorf("exit: %w", err)
	}
	return records, nil
}

// wrapWithFieldCaching wraps a record iterator with field name caching for
// pipeline completion support.
func wrapWithFieldCaching(originalRecords iter.Seq[ssql.Record], inputFile string) iter.Seq[ssql.Record] {
	var firstRecord *ssql.Record
	var fieldNames []string
	return func(yield func(ssql.Record) bool) {
		for r := range originalRecords {
			if firstRecord == nil {
				firstRecord = &r
				for k := range r.All() {
					fieldNames = append(fieldNames, k)
				}
				os.Setenv("AUTOCLI_FIELDS", strings.Join(fieldNames, ","))
				if inputFile != "" {
					cleanName := strings.ReplaceAll(inputFile, ".", "_")
					cleanName = strings.ReplaceAll(cleanName, "/", "_")
					os.Setenv("AUTOCLI_FIELDS_"+cleanName, strings.Join(fieldNames, ","))
				}
			}
			if !yield(r) {
				return
			}
		}
	}
}

// parseTypeOverrides extracts type override map from autocli accumulated flag value.
func parseTypeOverrides(typeVal any) map[string]string {
	typeOverrides := make(map[string]string)
	if typeSlice, ok := typeVal.([]any); ok {
		for _, item := range typeSlice {
			if argMap, ok := item.(map[string]any); ok {
				field := fmt.Sprintf("%v", argMap["field"])
				typ := fmt.Sprintf("%v", argMap["type"])
				typeOverrides[field] = typ
			}
		}
	}
	return typeOverrides
}

// buildCSVConfig creates a CSVConfig from type override parameters
func buildCSVConfig(typeOverrides map[string]string, defaultType string) (ssql.CSVConfig, error) {
	config := ssql.DefaultCSVConfig()

	// Parse default type
	if defaultType != "" && defaultType != "auto" {
		dt, err := ssql.ParseFieldType(defaultType)
		if err != nil {
			return config, err
		}
		config.DefaultType = dt
	}

	if len(fromTimeFormats) > 0 {
		config.TimeFormats = fromTimeFormats
	}
	config.EmptyAsZero = fromEmptyZero

	var err error
	config.TypeOverrides, err = fieldTypeMap(typeOverrides)
	return config, err
}

// fieldTypeMap parses -type overrides (column → type name) into the
// readers' CSVConfig.TypeOverrides; nil for none.
func fieldTypeMap(typeOverrides map[string]string) (map[string]ssql.FieldType, error) {
	if len(typeOverrides) == 0 {
		return nil, nil
	}
	out := make(map[string]ssql.FieldType, len(typeOverrides))
	for field, typeName := range typeOverrides {
		ft, err := ssql.ParseFieldType(typeName)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", field, err)
		}
		out[field] = ft
	}
	return out, nil
}

// writeWithInferredSchemaOptions configures writeWithInferredSchema behavior
type writeWithInferredSchemaOptions struct {
	fieldOrder []string
	// knownTypes types fieldOrder's columns when there are no rows to type
	// them from (a range's column is always an int); a column it leaves
	// out is "any".
	knownTypes map[string]string
	sampleRate int       // For audio data (0 means not audio)
	w          io.Writer // destination; nil means os.Stdout
}

// schemaSampleRowsDefault is how many records the header of a
// self-describing-less source (JSON, JSONL, arrow, …) is inferred from.
// SSQL_SCHEMA_SAMPLE overrides it (1 restores first-record inference for
// a live stream that must emit its first row immediately).
const schemaSampleRowsDefault = 1000

func schemaSampleRows() int {
	if v := os.Getenv("SSQL_SCHEMA_SAMPLE"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 {
			return n
		}
	}
	return schemaSampleRowsDefault
}

// writeWithInferredSchema writes records behind an inferred `_schema`
// header. The header is AUTHORITATIVE downstream — sinks take it as the
// column list and header-aware readers ignore fields outside it — so it
// must not miss a field (DFC128 F1/D3):
//
//   - With options.fieldOrder (CSV, TSV, parquet…: the source has its own
//     header) the first record types those fields, as before; nothing is
//     buffered beyond it.
//   - Without it (JSON/JSONL and friends, where each record describes only
//     itself and a JSON null is an ABSENT field) the header is the union
//     of the fields over a bounded sample, in first-seen order — so a
//     column that is NULL in the first row survives — and a field that
//     first appears after the sample is a loud error instead of a column
//     that silently vanishes.
func writeWithInferredSchema(records iter.Seq[ssql.Record], opts ...writeWithInferredSchemaOptions) error {
	var options writeWithInferredSchemaOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	next, stop := iter.Pull(records)
	defer stop()

	// How far to read before writing the header. Without a fieldOrder the
	// whole sample is needed for the field SET. With one (CSV/TSV: the
	// source named its columns) only the TYPES are open, and the reader has
	// already typed each column consistently — so read just until every
	// column has shown a value. For clean data that is one record, as
	// before; a first row with an empty cell reads on instead of writing
	// that column's type as "string" (DFC133 row-order sweep: the header
	// said pop:string or pop:float depending on which row came first).
	limit := schemaSampleRows()
	var sample []ssql.Record
	for len(sample) < limit {
		r, ok := next()
		if !ok {
			break
		}
		sample = append(sample, r)
		if len(options.fieldOrder) > 0 && sampleTypesEvery(sample, options.fieldOrder) {
			break
		}
	}
	if len(sample) == 0 {
		if len(options.fieldOrder) == 0 {
			return nil // no records and no header: nothing to describe
		}
		// A CSV or TSV with a header and no rows still names its columns:
		// write them, with no rows, so the stages after it check their
		// fields and a sink writes the header. Their types are unknown
		// ("any"), as schema mode predicts them. Until 2026-12-12 nothing
		// was written, so `from header-only.csv | update -set-expr d 'nope'`
		// exited 0 and `to csv` wrote an empty file.
		schema := lib.NewSchema()
		for _, f := range options.fieldOrder {
			t := options.knownTypes[f]
			if t == "" {
				t = "any"
			}
			schema.AddField(f, t)
		}
		schema.TZ = ssql.StreamZoneName()
		var w io.Writer = os.Stdout
		if options.w != nil {
			w = options.w
		}
		return lib.WriteJSONLWithSchemaOrdered(w, schema, func(func(ssql.Record) bool) {})
	}

	var schema *lib.Schema
	if len(options.fieldOrder) > 0 {
		// The source's column order, the sample's types.
		typed := lib.InferFromSample(sample)
		schema = lib.NewSchema()
		for _, f := range options.fieldOrder {
			if t, ok := typed.Types[f]; ok {
				schema.AddField(f, t)
			}
		}
		for _, f := range typed.Fields {
			if !schema.HasField(f) {
				schema.AddField(f, typed.Types[f])
			}
		}
	} else {
		// Record (schema) order, NOT alphabetical: Record.All() is
		// deterministic since records carry ordered schemas, and the
		// header must preserve field order across wire hops — the old
		// sort scrambled column order on every tee/from round-trip
		// (found by the DFC108 cut-point equivalence gate).
		schema = lib.InferFromSample(sample)
	}
	if options.sampleRate > 0 {
		schema.SampleRate = options.sampleRate
	}
	// The pipeline's zone (DFC147 §5.7): pinned by -tz, adopted from an
	// input header, else resolved from the environment once.
	schema.TZ = ssql.StreamZoneName()

	// Past the sample, every record's fields must be in the header. Records
	// of one shape share a Schema pointer (the readers cache it), so the
	// check is one pointer compare per row and a field walk per new shape.
	var lateErr error
	checkLate := len(options.fieldOrder) == 0
	var known map[string]bool
	var okShape *ssql.Schema
	if checkLate {
		known = make(map[string]bool, len(schema.Fields))
		for _, f := range schema.Fields {
			known[f] = true
		}
	}

	allRecords := func(yield func(ssql.Record) bool) {
		for _, r := range sample {
			if !yield(r) {
				return
			}
		}
		n := len(sample)
		for {
			r, ok := next()
			if !ok {
				return
			}
			n++
			if checkLate && r.Schema() != okShape {
				for k := range r.KeysIter() {
					if !known[k] {
						lateErr = fmt.Errorf("field %q first appears at record %d, after the %d-record sample the schema header was inferred from; the header is authoritative downstream, so the field would be dropped silently — set SSQL_SCHEMA_SAMPLE to at least %d, or give the field a value in an earlier record", k, n, len(sample), n)
						return
					}
				}
				okShape = r.Schema()
			}
			if !yield(r) {
				return
			}
		}
	}

	var w io.Writer = os.Stdout
	if options.w != nil {
		w = options.w
	}
	if schemaMode() {
		// Schema mode is the header, typed from the sample, and no rows:
		// stopping here stops the reader (the deferred stop), so a source
		// with no schema branch of its own (arrow, xlsx, wav, -sample, a
		// list of files) reads its sample, not every row it holds, and
		// writes no rows for the next stage to process (DFC170 §2.4).
		return lib.WriteJSONLWithSchemaOrdered(w, schema, func(func(ssql.Record) bool) {})
	}
	if err := lib.WriteJSONLWithSchemaOrdered(w, schema, allRecords); err != nil {
		return err
	}
	return lateErr
}

// sampleTypesEvery reports whether every named field has shown a value
// somewhere in the sample (checking only the newest record against what
// is still missing would be cheaper; the sample is one record long in the
// common case, so this stays simple).
func sampleTypesEvery(sample []ssql.Record, fields []string) bool {
	for _, f := range fields {
		seen := false
		for _, r := range sample {
			if r.HasValue(f) {
				seen = true
				break
			}
		}
		if !seen {
			return false
		}
	}
	return true
}

// capitalizeFieldType renders a -type name as the suffix of the
// ssql.FieldType constant generated code uses. It asks ssql.ParseFieldType,
// the one table of type names; its own copy of that table lacked "time"
// for a release (DFC128 D1), so `from csv -type ts time` generated
// FieldTypeAuto and record-mode time comparisons silently matched nothing.
// fieldTypeGoExpr is the ssql.FieldType a -type name denotes, as Go
// source: the constant, or ssql.DecimalType(S) for decimal:S (DFC155 E).
func fieldTypeGoExpr(typeName string) string {
	if ft, err := ssql.ParseFieldType(typeName); err == nil && ft.IsDecimal() {
		return fmt.Sprintf("ssql.DecimalType(%d)", ft.Scale())
	}
	return "ssql.FieldType" + capitalizeFieldType(typeName)
}

func capitalizeFieldType(typeName string) string {
	ft, err := ssql.ParseFieldType(typeName)
	if err != nil || ft == ssql.FieldTypeAuto {
		return "Auto"
	}
	if ft == ssql.FieldTypeJSON {
		return "JSON" // the constant is FieldTypeJSON (emitted "Json" until 2026-10-10: a compile error)
	}
	return strings.ToUpper(ft.String()[:1]) + ft.String()[1:]
}

// checkTypeOverrideColumns refuses a type override naming a column the
// header does not have: a typo there used to be accepted silently (the
// override simply never applied), which `run -check` inherited. headers
// nil means the header could not be read; nothing is checked then. The
// overrides are merged from three places, and each missing column is
// blamed on the one that named it: the schema sidecar (sidecarColumns),
// a -format (which implies time; fromTimeFormats), else -type. without
// is how to read the file without its sidecar, for the message.
func checkTypeOverrideColumns(headers []string, overrides map[string]string, cmd, without string) error {
	if headers == nil || len(overrides) == 0 {
		return nil
	}
	var typed, formatted []string
	bySidecar := map[string][]string{}
	for col := range overrides {
		if slices.Contains(headers, col) {
			continue
		}
		if src, ok := sidecarColumns[col]; ok {
			bySidecar[src] = append(bySidecar[src], col)
		} else if _, ok := fromTimeFormats[col]; ok {
			formatted = append(formatted, col)
		} else {
			typed = append(typed, col)
		}
	}
	var msgs []string
	list := func(cols []string) string {
		slices.Sort(cols)
		return strings.Join(cols, ", ")
	}
	if len(typed) > 0 {
		msgs = append(msgs, "-type names column(s) not in the header: "+list(typed))
	}
	if len(formatted) > 0 {
		msgs = append(msgs, "-format names column(s) not in the header: "+list(formatted))
	}
	for _, src := range slices.Sorted(maps.Keys(bySidecar)) {
		msgs = append(msgs, fmt.Sprintf("the schema sidecar %s names column(s) not in the header: %s — correct the sidecar, or %s", src, list(bySidecar[src]), without))
	}
	if len(msgs) == 0 {
		return nil
	}
	return fmt.Errorf("%s: %s (available: %s)", cmd, strings.Join(msgs, "; "), strings.Join(headers, ", "))
}
