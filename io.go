package ssql

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// jsonBufferPool provides reusable buffers for fast JSON encoding
var jsonBufferPool = sync.Pool{
	New: func() any {
		// Start with 4KB buffer - large enough for most records
		buf := make([]byte, 0, 4096)
		return &buf
	},
}

// ============================================================================
// I/O OPERATIONS WITH DUAL ERROR HANDLING
// ============================================================================

// ============================================================================
// CSV OPERATIONS
// ============================================================================

// CSVConfig configures CSV reading and writing
type CSVConfig struct {
	HasHeaders    bool
	Delimiter     rune
	Comment       rune
	Fields        []string             // Optional: fields to write (nil = auto-detect all fields in alphabetical order)
	TypeOverrides map[string]FieldType // Optional: override auto-detection for specific fields
	DefaultType   FieldType            // Optional: default type for all fields (FieldTypeAuto = auto-detect)
	InferRows     int                  // Leading data rows sampled to infer column types (0 = DefaultInferRows)
	TimeFormats   map[string]string    // Optional: a time column's pattern (strftime "%d/%m/%Y" or a Go layout), when its cells are not RFC 3339 (DFC147 §7.2)
	TimeFormat    string               // Optional, writing: render every time with this pattern on the pipeline zone's wall clock (to csv -time-format); "" = RFC 3339 Nano
	EmptyAsZero   bool                 // Optional, reading: an empty numeric or boolean cell is the type's zero (0, false) instead of absent — `from csv -empty zero`

	// EmptyFields is the header to write when Fields is nil and no record
	// arrives, so an empty result still names its columns. A generated
	// record program passes the stream's header as schema mode predicts it.
	EmptyFields []string
}

// CSVConfigWithTimeFormat is the default config with an output time
// pattern — what a generated program passes for `to csv -time-format`.
// WithEmptyFields is c with the header to write when no record arrives
// (generated record programs name the columns schema mode predicts).
func (c CSVConfig) WithEmptyFields(fields ...string) CSVConfig {
	c.EmptyFields = fields
	return c
}

func CSVConfigWithTimeFormat(pattern string) CSVConfig {
	c := DefaultCSVConfig()
	c.TimeFormat = pattern
	return c
}

// FieldType represents the type to use when parsing CSV fields
type FieldType int

const (
	FieldTypeAuto   FieldType = iota // Auto-detect type (default)
	FieldTypeString                  // Always treat as string
	FieldTypeInt                     // Parse as int64
	FieldTypeFloat                   // Parse as float64
	FieldTypeBool                    // Parse as bool
	FieldTypeTime                    // Parse as time.Time (ParseTime's forms); the `time` wire type (DFC128 D1)
	FieldTypeJSON                    // A nested value (array or object) held as its JSON text, a JSONString; the `json` wire type (DFC144 Level 0)
	FieldTypeInt128                  // Parse as Int128: the `int128` wire type, DuckDB's HUGEINT (DFC155 C)
	FieldTypeInet                    // Parse as Inet: the `inet` wire type, an IP address or prefix (DFC162 §4 I2)

	// FieldTypeDecimal is the flag bit of a `decimal:S` type: the scale
	// rides in the low bits (DecimalType, Scale), so a FieldType in flight
	// keeps it — a scale is part of the type's identity, unlike a time
	// pattern (DFC155 E). Never a case label: test IsDecimal first.
	FieldTypeDecimal FieldType = 1 << 8
)

// DecimalType is the FieldType of a `decimal:scale` column.
func DecimalType(scale int) FieldType { return FieldTypeDecimal | FieldType(scale&0xff) }

// IsDecimal reports whether ft is a decimal type of some scale.
func (ft FieldType) IsDecimal() bool { return ft&FieldTypeDecimal != 0 }

// Scale is a decimal type's scale (0 for any other type).
func (ft FieldType) Scale() int {
	if !ft.IsDecimal() {
		return 0
	}
	return int(ft &^ FieldTypeDecimal)
}

// ParseWireType splits a wire type name into its base and, for
// `decimal:S`, its scale: ("decimal", 2) for "decimal:2", (s, 0) for any
// other name, ("decimal", -1) for a bare "decimal". Every switch on a
// wire type string consults it first, since a parameterised name is no
// case label.
func ParseWireType(s string) (base string, scale int) {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "decimal" {
		return "decimal", -1
	}
	if rest, ok := strings.CutPrefix(t, "decimal:"); ok {
		n, err := strconv.Atoi(rest)
		if err != nil || n < 0 {
			return "decimal", -1
		}
		return "decimal", n
	}
	return t, 0
}

// DefaultCSVConfig provides sensible defaults for CSV processing
func DefaultCSVConfig() CSVConfig {
	return CSVConfig{
		HasHeaders:    true,
		Delimiter:     ',',
		Comment:       '#',
		Fields:        nil,           // Auto-detect fields
		TypeOverrides: nil,           // No overrides
		DefaultType:   FieldTypeAuto, // Auto-detect types
		InferRows:     DefaultInferRows,
	}
}

// ParseFieldType converts a string type name to FieldType
// Supported values: "auto", "string", "int", "float", "bool"
func ParseFieldType(s string) (FieldType, error) {
	if base, scale := ParseWireType(s); base == "decimal" {
		switch {
		case scale < 0:
			return FieldTypeAuto, fmt.Errorf("field type %q: a decimal needs its scale, the digits after the point: decimal:2", s)
		case scale > MaxDecimalScale:
			return FieldTypeAuto, fmt.Errorf("field type %q: the scale is past %d", s, MaxDecimalScale)
		}
		return DecimalType(scale), nil
	}
	// ssql:domain scalar
	switch strings.ToLower(s) {
	case "auto":
		return FieldTypeAuto, nil
	case "string", "str", "text":
		return FieldTypeString, nil
	case "int", "integer", "int64":
		return FieldTypeInt, nil
	case "float", "float64", "double", "number":
		return FieldTypeFloat, nil
	case "bool", "boolean":
		return FieldTypeBool, nil
	case "time", "timestamp", "datetime", "date":
		// One type: Go has no separate date, and a DATE is midnight UTC
		// (what `from parquet` already does for DuckDB DATE columns).
		return FieldTypeTime, nil
	case "json":
		return FieldTypeJSON, nil
	case "int128", "hugeint":
		return FieldTypeInt128, nil
	case "inet":
		return FieldTypeInet, nil
	default:
		return FieldTypeAuto, fmt.Errorf("unknown field type: %q (use: auto, string, int, int128, decimal:S, float, bool, time, json, inet)", s)
	}
}

// FieldTypeName returns the string name for a FieldType
func (ft FieldType) String() string {
	if ft.IsDecimal() {
		return "decimal:" + strconv.Itoa(ft.Scale())
	}
	// ssql:domain scalar
	switch ft {
	case FieldTypeString:
		return "string"
	case FieldTypeInt:
		return "int"
	case FieldTypeFloat:
		return "float"
	case FieldTypeBool:
		return "bool"
	case FieldTypeTime:
		return "time"
	case FieldTypeJSON:
		return "json"
	case FieldTypeInt128:
		return "int128"
	case FieldTypeInet:
		return "inet"
	default:
		return "auto"
	}
}

// ============================================================================
// CSV OPERATIONS WITH IO.READER/IO.WRITER
// ============================================================================

// ReadCSVFromReader reads CSV data from an io.Reader and returns an iterator.
//
// Column types come from the header's TypeOverrides / DefaultType when
// set, otherwise they are inferred from the first CSVConfig.InferRows
// data rows (DefaultInferRows when zero) — int → float → bool → string,
// the narrowest type every non-empty sampled value fits. A later cell
// that does not fit its column's type is a *CellError, and this unsafe
// reader PANICS with it (its documented fail-fast contract): silently
// coercing it to 0 would hand downstream a value the data never held.
// Use ReadCSVSafeFromReader to receive the error instead. A malformed
// row (encoding/csv error) ends the stream, as before.
func ReadCSVFromReader(reader io.Reader, config ...CSVConfig) iter.Seq[Record] {
	cfg := DefaultCSVConfig()
	if len(config) > 0 {
		cfg = config[0]
	}
	return func(yield func(Record) bool) {
		readCSVRows(reader, cfg, func(r Record, err error) bool {
			if err != nil {
				// A malformed row (a bare quote in an unquoted field, a
				// wrong field count) is an error, not the end of the file:
				// returning false here ended the read silently, so a CSV
				// with one bad row read as its rows before it, exit 0
				// (DFC133 class; found 2026-09-22). The panic reaches the
				// CLI's recover and the generated program's, which print
				// it as an Error and exit 1, as *CellError already did.
				panic(err)
			}
			return yield(r)
		})
	}
}

// ReadCSVSafeFromReader reads CSV data from an io.Reader with error
// handling: malformed rows and cells that do not fit their column's
// inferred type (*CellError) are yielded as errors and the read
// continues with the next row. See ReadCSVFromReader for the typing
// rules.
func ReadCSVSafeFromReader(reader io.Reader, config ...CSVConfig) iter.Seq2[Record, error] {
	cfg := DefaultCSVConfig()
	if len(config) > 0 {
		cfg = config[0]
	}
	return func(yield func(Record, error) bool) {
		readCSVRows(reader, cfg, yield)
	}
}

// WriteCSVToWriter writes records as CSV to an io.Writer
func WriteCSVToWriter(sb iter.Seq[Record], writer io.Writer, config ...CSVConfig) error {
	cfg := DefaultCSVConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	csvWriter := csv.NewWriter(writer)
	csvWriter.Comma = cfg.Delimiter

	var fields []string
	var recordsBuffer []Record
	materialized := false

	// Determine fields to write
	if cfg.Fields != nil {
		// Use explicitly provided fields
		fields = cfg.Fields
	} else {
		// Auto-detect: materialize all records to collect the field names,
		// in order of first appearance (a record's own order is its
		// schema's, so a CSV read and filtered keeps its header order; a
		// field a later record adds goes at the end). Sorting here made
		// every generated record program's output alphabetical, whatever
		// `include` said (until 2026-09-23).
		materialized = true
		var order columnOrder
		for record := range sb {
			recordsBuffer = append(recordsBuffer, record)
			prev := ""
			for field, val := range record.All() {
				// Skip complex fields (iter.Seq, Record) and internal metadata fields
				if isIterSeq(val) || strings.HasPrefix(field, "_") {
					continue
				}
				if _, isRecord := val.(Record); isRecord {
					continue
				}
				order.add(field, prev)
				prev = field
			}
		}
		fields = order.fields
		if len(recordsBuffer) == 0 && cfg.EmptyFields != nil {
			fields = cfg.EmptyFields
		}
	}

	// Write headers if enabled
	if cfg.HasHeaders {
		if err := csvWriter.Write(fields); err != nil {
			return fmt.Errorf("failed to write CSV headers: %w", err)
		}
	}

	// Write data rows. Once materialized the source must not be iterated
	// again: an EMPTY result used to fall back to the original sequence,
	// re-reading a CSV whose file was already closed ("failed to read CSV
	// headers: file already closed" from every generated record program
	// whose filter matched nothing; found 2026-09-23).
	dataSource := sb
	if materialized {
		// Use buffered records if we materialized for field detection
		dataSource = func(yield func(Record) bool) {
			for _, record := range recordsBuffer {
				if !yield(record) {
					return
				}
			}
		}
	}

	for record := range dataSource {
		row := make([]string, len(fields))
		for i, field := range fields {
			if value, exists := Get[any](record, field); exists {
				row[i] = formatValueIn(value, cfg.TimeFormat)
			}
		}

		if err := csvWriter.Write(row); err != nil {
			return fmt.Errorf("failed to write CSV row: %w", err)
		}
	}

	csvWriter.Flush()
	return csvWriter.Error()
}

// ============================================================================
// CSV FILE CONVENIENCE FUNCTIONS
// ============================================================================

// ReadCSV reads CSV from a file and returns an iterator of Records.
// This is the primary way to load CSV data in ssql.
//
// CSV values are automatically parsed to appropriate types:
//   - Integers (like "1", "42", "-100") become int64
//   - Decimals (like "1.5", "3.14") become float64
//   - Explicit "true"/"false" strings become bool (NOT "1"/"0")
//   - Everything else stays as string
//
// Returns error if file cannot be opened.
//
// Example:
//
//	// Read CSV with default settings (has headers, comma delimiter)
//	data, err := ssql.ReadCSV("sales.csv")
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Process the data
//	for record := range data {
//	    region := ssql.GetOr(record, "region", "")
//	    amount := ssql.GetOr(record, "amount", float64(0))
//	    fmt.Printf("%s: %.2f\n", region, amount)
//	}
//
//	// Custom configuration
//	config := ssql.CSVConfig{
//	    HasHeaders: false,
//	    Delimiter:  '\t',
//	}
//	data, err := ssql.ReadCSV("data.tsv", config)
func ReadCSV(filename string, config ...CSVConfig) (iter.Seq[Record], error) {
	file, err := OpenInput(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", filename, err)
	}

	seq := func(yield func(Record) bool) {
		defer file.Close()

		// Use the io.Reader version
		for record := range ReadCSVFromReader(file, config...) {
			if !yield(record) {
				return
			}
		}
	}

	return seq, nil
}

// ReadCSVSafe reads CSV with error handling
func ReadCSVSafe(filename string, config ...CSVConfig) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		file, err := OpenInput(filename)
		if err != nil {
			if !yield(Record{}, fmt.Errorf("failed to open file %s: %w", filename, err)) {
				return
			}
			return
		}
		defer file.Close()

		// Use the io.Reader version
		for record, err := range ReadCSVSafeFromReader(file, config...) {
			if !yield(record, err) {
				return
			}
		}
	}
}

// WriteCSV writes records to a CSV file.
// Field names are auto-detected and sorted alphabetically unless specified in config.
//
// Example:
//
//	// Write processed data to CSV
//	result := ssql.Where(func(r ssql.Record) bool {
//	    age := ssql.GetOr(r, "age", int64(0))
//	    return age > 25
//	})(data)
//
//	err := ssql.WriteCSV(result, "filtered.csv")
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Custom field order
//	config := ssql.CSVConfig{
//	    Fields: []string{"name", "age", "salary"},
//	}
//	err := ssql.WriteCSV(result, "output.csv", config)
func WriteCSV(sb iter.Seq[Record], filename string, config ...CSVConfig) error {
	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", filename, err)
	}
	defer file.Close()

	// Wrap in buffered writer for performance
	writer := bufio.NewWriter(file)
	defer writer.Flush()

	// Use the io.Writer version
	if err := WriteCSVToWriter(sb, writer, config...); err != nil {
		return err
	}

	return writer.Flush()
}

// ============================================================================
// JSON OPERATIONS WITH IO.READER/IO.WRITER
// ============================================================================

// ReadJSONFromReader reads JSON records from an io.Reader (one JSON object per line)
// Field types are inferred from the first record and applied consistently to all records.
func ReadJSONFromReader(reader io.Reader) iter.Seq[Record] {
	return func(yield func(Record) bool) {
		scanner := bufio.NewScanner(reader)
		lineNumber := int64(0)

		// Track field types from first record
		var fieldTypes map[string]FieldType

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				lineNumber++
				continue
			}

			// Skip schema header lines
			if len(line) > 10 && strings.Contains(line[:min(20, len(line))], `"_schema"`) {
				lineNumber++
				continue
			}

			var rawRecord Record
			if err := json.Unmarshal([]byte(line), &rawRecord); err != nil {
				// For simple API, skip invalid JSON lines
				lineNumber++
				continue
			}

			// First valid record - infer field types
			if fieldTypes == nil {
				fieldTypes = make(map[string]FieldType)
				for key, value := range rawRecord.All() {
					fieldTypes[key] = inferJSONFieldType(value)
				}
			}

			// Coerce fields to consistent types
			record := MakeMutableRecord()
			for key, value := range rawRecord.All() {
				if ft, ok := fieldTypes[key]; ok {
					record.put(key, coerceToType(value, ft))
				} else {
					// New field not seen in first record - infer and lock its type
					fieldTypes[key] = inferJSONFieldType(value)
					record.put(key, value)
				}
			}

			// Add line number metadata
			record.put("_line_number", lineNumber)
			lineNumber++

			if !yield(record.Freeze()) {
				return
			}
		}
	}
}

// inferJSONFieldType determines FieldType from a JSON-parsed value
func inferJSONFieldType(value any) FieldType {
	// ssql:domain fixed: a JSON value is never a time
	switch x := value.(type) {
	case float64, int64:
		return FieldTypeFloat // this reader's numbers are floats, as encoding/json's were
	case Int128:
		return FieldTypeInt128 // a literal past int64: exact, never a double
	case Decimal:
		return DecimalType(x.Scale())
	case Inet:
		return FieldTypeInet
	case bool:
		return FieldTypeBool
	case string:
		return FieldTypeString
	case []any, map[string]any, Record:
		return FieldTypeAuto // Preserve complex types as-is
	default:
		return FieldTypeAuto // Preserve unknown types as-is
	}
}

// coerceToType converts a value to the target FieldType
func coerceToType(value any, targetType FieldType) any {
	if targetType.IsDecimal() {
		if out, ok := CastValue(value, targetType); ok {
			return out
		}
		return value // unparsable input keeps its value, as a time does
	}
	if d, isDec := value.(Decimal); isDec {
		// A decimal into another declared type: the cast's rules.
		if out, ok := CastValue(d, targetType); ok {
			return out
		}
	}
	// ssql:domain scalar
	switch targetType {
	case FieldTypeInet:
		if out, ok := CastValue(value, targetType); ok {
			return out
		}
		return value // unparsable input keeps its value, as a time does
	case FieldTypeTime:
		// Unparsable input keeps its value: a header that says `time`
		// must not turn a string it cannot read into a zero time.
		if t, ok := ParseTime(value); ok {
			return t
		}
		return value
	case FieldTypeFloat:
		// ssql:domain fixed: this reader's JSON values are numbers, strings and bools (never a decimal or a time)
		switch v := value.(type) {
		case float64:
			return v
		case int64:
			return float64(v)
		case Int128:
			return v.Float64()
		case bool:
			if v {
				return float64(1)
			}
			return float64(0)
		case string:
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				return f
			}
			return float64(0)
		default:
			return float64(0)
		}
	case FieldTypeInt128:
		// ssql:domain fixed: this reader's JSON values are numbers, strings and bools (never a decimal or a time)
		switch v := value.(type) {
		case Int128:
			return v
		case int64:
			return Int128From(v)
		case float64:
			if w, ok := Int128FromFloat(v); ok {
				return w
			}
			return value
		case string:
			if w, err := ParseInt128(strings.TrimSpace(v)); err == nil {
				return w
			}
			return value
		default:
			return value
		}
	case FieldTypeInt:
		// ssql:domain fixed: this reader's JSON values are numbers, strings and bools (never a decimal or a time)
		switch v := value.(type) {
		case float64:
			return int64(v)
		case int64:
			return v
		case Int128:
			if i, ok := v.Int64(); ok {
				return i
			}
			return v // too wide for the declared int: keep the value, never wrap
		case bool:
			if v {
				return int64(1)
			}
			return int64(0)
		case string:
			if i, err := strconv.ParseInt(v, 10, 64); err == nil {
				return i
			}
			return int64(0)
		default:
			return int64(0)
		}
	case FieldTypeBool:
		switch v := value.(type) {
		case bool:
			return v
		case float64:
			return v != 0
		case string:
			switch strings.ToLower(v) {
			case "true", "1", "yes", "y", "on":
				return true
			default:
				return false
			}
		default:
			return false
		}
	case FieldTypeString:
		switch v := value.(type) {
		case string:
			return v
		case float64:
			return strconv.FormatFloat(v, 'g', -1, 64)
		case int64:
			return strconv.FormatInt(v, 10)
		case bool:
			return strconv.FormatBool(v)
		default:
			return fmt.Sprintf("%v", v)
		}
	default:
		return value
	}
}

// ReadJSONSafeFromReader reads JSON records from an io.Reader with error handling
// Field types are inferred from the first record and applied consistently to all records.
func ReadJSONSafeFromReader(reader io.Reader) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		scanner := bufio.NewScanner(reader)
		lineNumber := int64(0)

		// Track field types from first record
		var fieldTypes map[string]FieldType

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				lineNumber++
				continue
			}

			var rawRecord Record
			if err := json.Unmarshal([]byte(line), &rawRecord); err != nil {
				if !yield(Record{}, fmt.Errorf("failed to parse JSON on line %d: %w", lineNumber, err)) {
					return
				}
				lineNumber++
				continue
			}

			// First valid record - infer field types
			if fieldTypes == nil {
				fieldTypes = make(map[string]FieldType)
				for key, value := range rawRecord.All() {
					fieldTypes[key] = inferJSONFieldType(value)
				}
			}

			// Coerce fields to consistent types
			record := MakeMutableRecord()
			for key, value := range rawRecord.All() {
				if ft, ok := fieldTypes[key]; ok {
					record.put(key, coerceToType(value, ft))
				} else {
					// New field not seen in first record - infer and lock its type
					fieldTypes[key] = inferJSONFieldType(value)
					record.put(key, value)
				}
			}

			record.put("_line_number", lineNumber)
			lineNumber++

			if !yield(record.Freeze(), nil) {
				return
			}
		}

		// Check for scanner errors
		if err := scanner.Err(); err != nil {
			yield(Record{}, fmt.Errorf("error reading input: %w", err))
		}
	}
}

// WriteJSONToWriter writes records as JSON to an io.Writer (one object per line)
func WriteJSONToWriter(sb iter.Seq[Record], writer io.Writer) error {
	encoder := json.NewEncoder(writer)
	for record := range sb {
		// Convert complex fields for JSON compatibility
		jsonRecord := MakeMutableRecord()
		for key, value := range record.All() {
			switch v := value.(type) {
			case JSONString:
				// Parse JSONString back to structured data to avoid double-encoding
				if parsed, err := v.Parse(); err == nil {
					jsonRecord.put(key, parsed)
				} else {
					// Fallback to string if parsing fails
					jsonRecord.put(key, string(v))
				}
			default:
				if isIterSeq(value) {
					// Convert iter.Seq to array for JSON
					jsonRecord.put(key, materializeSequence(value))
				} else {
					jsonRecord.put(key, value)
				}
			}
		}

		if err := encoder.Encode(jsonRecord.Freeze()); err != nil {
			return fmt.Errorf("failed to write JSON record: %w", err)
		}
	}

	return nil
}

// ============================================================================
// JSON FILE CONVENIENCE FUNCTIONS
// ============================================================================

// ReadJSON reads JSON records from a file (one JSON object per line - JSONL format).
// This is useful for working with log files, data exports, and streaming JSON data.
//
// Returns error if file cannot be opened.
//
// Example:
//
//	// Read JSONL file
//	data, err := ssql.ReadJSON("events.jsonl")
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Process events
//	for record := range data {
//	    eventType := ssql.GetOr(record, "type", "")
//	    timestamp := ssql.GetOr(record, "timestamp", "")
//	    fmt.Printf("%s: %s\n", timestamp, eventType)
//	}
func ReadJSON(filename string) (iter.Seq[Record], error) {
	file, err := OpenInput(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", filename, err)
	}

	seq := func(yield func(Record) bool) {
		defer file.Close()

		// Use the io.Reader version. NOTE: this legacy reader parses
		// nested arrays/objects into structured values ([]any / map),
		// unlike ParseJSONLine's JSONString representation — swapping
		// in ReadJSONLFromReader here breaks that public contract
		// (TestJSONComplexTypesRoundTrip). The faster reader can only
		// land together with a nested-type decision; see TODO.
		for record := range ReadJSONFromReader(file) {
			if !yield(record) {
				return
			}
		}
	}

	return seq, nil
}

// ReadJSONSafe reads JSON with error handling
func ReadJSONSafe(filename string) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		file, err := OpenInput(filename)
		if err != nil {
			if !yield(Record{}, fmt.Errorf("failed to open file %s: %w", filename, err)) {
				return
			}
			return
		}
		defer file.Close()

		scanner := bufio.NewScanner(file)
		lineNum := 0
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}

			var record Record
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				if !yield(Record{}, fmt.Errorf("invalid JSON on line %d: %w", lineNum, err)) {
					return
				}
				continue
			}

			// Add line metadata
			record = SetImmutable(record, "_line_number", int64(lineNum))
			lineNum++

			if !yield(record, nil) {
				return
			}
		}

		if err := scanner.Err(); err != nil {
			yield(Record{}, fmt.Errorf("error reading file: %w", err))
		}
	}
}

// WriteJSON writes records as JSON (one object per line)
func WriteJSON(sb iter.Seq[Record], filename string) error {
	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", filename, err)
	}
	defer file.Close()

	// Wrap in buffered writer for performance
	writer := bufio.NewWriter(file)
	defer writer.Flush()

	// Use the io.Writer version
	if err := WriteJSONToWriter(sb, writer); err != nil {
		return err
	}

	return writer.Flush()
}

// ============================================================================
// FAST JSON ENCODING (AVOIDS REFLECTION)
// ============================================================================

// ReadJSONLFromReader reads JSONL records from r. Counterpart to
// WriteJSONLWithInferredSchemaToWriter — reads the standard ssql
// wire format. If the first line is a `{"_schema":…}` header, it's
// parsed and used for per-field type coercion; otherwise records
// are read with per-record type inference.
//
// Unlike ReadJSONFromReader, this helper does NOT inject a synthetic
// `_line_number` field. Use it when consuming streams that have
// already been processed (SSH push-down output, generated-Go remote
// pipelines, JSONL written by `ssql ... | ssql to jsonl`).
func ReadJSONLFromReader(r io.Reader) iter.Seq[Record] {
	return readJSONL(r, nil)
}

// ReadJSONLFromReaderSkipInvalid is ReadJSONLFromReader for input the
// caller KNOWS is dirty (a log with stray lines): a line that is not JSON
// is skipped and counted in *skipped instead of stopping the read. The
// CLI's `from jsonl -skip-invalid`. An over-long line is still an error —
// the scanner cannot resynchronise after one.
func ReadJSONLFromReaderSkipInvalid(r io.Reader, skipped *int64) iter.Seq[Record] {
	if skipped == nil {
		skipped = new(int64)
	}
	return readJSONL(r, skipped)
}

// CloseWhenDone closes c when the sequence has been fully read or
// abandoned. A lazy reader returned from a function cannot be paired with
// `defer f.Close()` in that function — the file is closed before anyone
// reads it. Generated `join` did exactly that: with a small side file the
// data was already buffered and it appeared to work; past the buffer it
// silently truncated the join's right side, because the read error was
// ignored (found when the readers became strict, DFC133).
func CloseWhenDone[T any](seq iter.Seq[T], c io.Closer) iter.Seq[T] {
	return func(yield func(T) bool) {
		defer c.Close()
		for v := range seq {
			if !yield(v) {
				return
			}
		}
	}
}

// LineError is a line of JSON Lines input that cannot be read: not JSON,
// or longer than MaxJSONLineBytes. The readers panic with it (the
// iterator has no error channel — the CSV reader's *CellError precedent);
// it is an error, so the CLI and generated programs report one `Error:`
// line. Until DFC133 such a line was SKIPPED: `update -set-expr z
// '0.0/0.0'` once wrote a bare NaN, and the next stage dropped the whole
// row without a word. Between ssql stages a malformed line is a bug
// somewhere; in a user's file it is data that would otherwise vanish.
type LineError struct {
	Line int64  // 1-based, counting a `_schema` header line
	Text string // the start of the offending line
	Err  error
}

func (e *LineError) Error() string {
	if errors.Is(e.Err, bufio.ErrTooLong) {
		return fmt.Sprintf("JSON Lines input: line %d is longer than %d MB — everything after it would be lost", e.Line, MaxJSONLineBytes>>20)
	}
	if e.Text == "" {
		// Not a malformed line: the READ failed (a closed file, a broken
		// pipe). Saying "is not JSON" here would send people to the data.
		return fmt.Sprintf("JSON Lines input: read failed after line %d: %v — everything after it would be lost", e.Line-1, e.Err)
	}
	hint := "fix the input, or read a file you know is dirty with `ssql from jsonl FILE -skip-invalid`"
	if strings.HasPrefix(strings.TrimSpace(e.Text), "[") {
		hint = "this looks like a JSON ARRAY, not JSON Lines — read it with `ssql from json FILE` (or `ssql from json -` on a pipe)"
	}
	return fmt.Sprintf("JSON Lines input: line %d is not JSON (%v): %s — %s", e.Line, e.Err, e.Text, hint)
}

func (e *LineError) Unwrap() error { return e.Err }

// MaxJSONLineBytes is the longest line the JSON Lines readers accept. One
// record is one line, and `group-by -collect` can make a long one; the
// buffer grows only as needed. It was 1 MB, and — worse — an over-long
// line ended the read SILENTLY, dropping every record after it.
const MaxJSONLineBytes = 64 << 20

// NewLineError builds a LineError, keeping only the start of the line.
func NewLineError(line int64, text []byte, err error) *LineError {
	const keep = 80
	t := string(text)
	if len(t) > keep {
		t = t[:keep] + "…"
	}
	return &LineError{Line: line, Text: t, Err: err}
}

func readJSONL(r io.Reader, skipped *int64) iter.Seq[Record] {
	return func(yield func(Record) bool) {
		br := bufio.NewReader(r)

		// Read first line; might be a {"_schema":…} header.
		firstLine, _ := br.ReadBytes('\n')
		var schema *Schema
		var wireTypes []FieldType
		var firstIsHeader bool
		if len(bytes.TrimSpace(firstLine)) > 0 {
			schema, wireTypes, firstIsHeader = parseSchemaHeaderLineTypes(firstLine)
		}

		// Build the iterator source: if first line was the schema
		// header, read the rest. Otherwise treat the first line as
		// a data record (re-prepend).
		var src io.Reader = br
		var lineNo int64
		if firstIsHeader {
			lineNo = 1
		} else if len(firstLine) > 0 {
			src = io.MultiReader(bytes.NewReader(firstLine), br)
		}

		scanner := bufio.NewScanner(src)
		scanner.Buffer(make([]byte, 0, 64*1024), MaxJSONLineBytes)

		var cache schemaCache // headerless input: share one Schema across same-shaped records
		for scanner.Scan() {
			lineNo++
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			var record Record
			var err error
			if schema != nil {
				record, err = ParseJSONLineWithSchemaTypes(line, schema, wireTypes)
			} else {
				var mut MutableRecord
				mut, err = ParseJSONLineWithNulls(line)
				if err == nil {
					record = cache.freeze(mut)
				}
			}
			if err != nil {
				if skipped == nil {
					panic(NewLineError(lineNo, line, err))
				}
				*skipped++
				continue
			}
			if !yield(record) {
				return
			}
		}
		if err := scanner.Err(); err != nil {
			panic(NewLineError(lineNo+1, nil, err))
		}
	}
}

// schemaCache freezes headerless records without building a Schema per
// record (the #1 performance rule): while consecutive records carry the
// same field set — every row of an NDJSON export — they share one
// Schema. A record with a different field set gets its own schema, which
// becomes the cached one.
type schemaCache struct {
	schema *Schema
}

func (c *schemaCache) freeze(m MutableRecord) Record {
	if c.schema != nil && len(m.fields) == len(c.schema.fields) {
		match := true
		for _, f := range c.schema.fields {
			if _, ok := m.fields[f]; !ok {
				match = false
				break
			}
		}
		if match {
			values := make([]any, c.schema.Width())
			for i, f := range c.schema.fields {
				values[i] = m.fields[f]
			}
			return Record{schema: c.schema, values: values}
		}
	}
	record := m.Freeze()
	c.schema = record.schema
	return record
}

// parseSchemaHeaderLine returns (schema, true) if line is a
// `{"_schema":…}` header, or (nil, false) otherwise. The schema's
// fields/types are inferred from the header's `fields` and `types`
// maps. Errors return (nil, false) — callers treat the line as a
// data record in that case.
func parseSchemaHeaderLine(line []byte) (*Schema, bool) {
	schema, _, ok := parseSchemaHeaderLineTypes(line)
	return schema, ok
}

// parseSchemaHeaderLineTypes is parseSchemaHeaderLine that also returns
// the header's declared wire types, slot by slot (SchemaWireTypes), for
// ParseJSONLineWithSchemaTypes.
func parseSchemaHeaderLineTypes(line []byte) (*Schema, []FieldType, bool) {
	var hdr struct {
		Schema struct {
			Fields []string          `json:"fields"`
			Types  map[string]string `json:"types"`
			TZ     string            `json:"tz"`
		} `json:"_schema"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(line), &hdr); err != nil {
		return nil, nil, false
	}
	AdoptStreamZone(hdr.Schema.TZ)
	if len(hdr.Schema.Fields) == 0 {
		// Not a schema header (or an empty one — treat as data).
		return nil, nil, false
	}
	schema := NewSchema(hdr.Schema.Fields)
	return schema, SchemaWireTypes(schema, hdr.Schema.Types), true
}

// SchemaWireTypes maps a `_schema` header's types to the slots of schema:
// result[i] is the declared FieldType of schema field i, FieldTypeAuto
// where the header names none or a type this reader does not know. It is
// the types argument of ParseJSONLineWithSchemaTypes.
func SchemaWireTypes(schema *Schema, types map[string]string) []FieldType {
	wire := make([]FieldType, schema.Width())
	for i, f := range schema.fields {
		if ft, err := ParseFieldType(types[f]); err == nil {
			wire[i] = ft
		}
	}
	return wire
}

// ParseSchemaHeaderFields extracts the field list from a `_schema`
// header line (`{"_schema":{"fields":[...],...}}`). Second return is
// false when the line isn't a schema header. Exported for consumers of
// the schema-mode protocol (e.g. completion asking `from` for a
// file's fields).
func ParseSchemaHeaderFields(line []byte) ([]string, bool) {
	sch, ok := parseSchemaHeaderLine(line)
	if !ok {
		return nil, false
	}
	return sch.Fields(), true
}

// WriteJSONLWithInferredSchemaToWriter writes records as JSONL prefixed
// with a `{"_schema":{"fields":[...],"types":{...}}}` header inferred
// from the first record. Field order is alphabetical (deterministic).
//
// Wire format matches the standard ssql CLI output (the same header
// the multi-process pipeline produces between stages), so consumers
// reading the result can use the schema to preserve types.
//
// Used by `ssql generate go` as the JSONL fallback sink when a typed-
// mode pipeline has no explicit `to ...` stage. Particularly important
// for `ssql from ssh -remote`, where the local side reads the remote
// program's stdout and benefits from the schema header arriving from
// the remote rather than being inferred locally (which adds a spurious
// `_line_number` column).
//
// Empty input → no header is written (consistent with the rest of the
// JSONL writers). Errors mid-stream are returned immediately.
func WriteJSONLWithInferredSchemaToWriter(sb iter.Seq[Record], writer io.Writer) error {
	next, stop := iter.Pull(sb)
	defer stop()

	first, ok := next()
	if !ok {
		return nil
	}

	// Field list + types map from the first record, in the record's
	// own (schema) order — the header must carry field order across
	// wire hops, not scramble it (alphabetizing here cost column
	// order on every tee/from round-trip; found by the DFC108
	// cut-point equivalence gate).
	fields := make([]string, 0, 16)
	for k := range first.All() {
		fields = append(fields, k)
	}
	types := make(map[string]string, len(fields))
	for _, f := range fields {
		v, _ := Get[any](first, f)
		types[f] = inferJSONType(v)
	}

	// Emit the schema header. Using encoding/json directly keeps the
	// ssql package free of cross-package dependencies on cmd/ssql/lib.
	hdr, err := json.Marshal(wireSchemaHeader(fields, types))
	if err != nil {
		return fmt.Errorf("marshaling _schema header: %w", err)
	}
	hdr = append(hdr, '\n')
	if _, err := writer.Write(hdr); err != nil {
		return err
	}

	// Write the first record, then the rest, using the same fast
	// encoding path WriteJSONFastToWriter uses.
	bufPtr := jsonBufferPool.Get().(*[]byte)
	buf := *bufPtr
	defer func() {
		*bufPtr = buf[:0]
		jsonBufferPool.Put(bufPtr)
	}()
	writeOne := func(r Record) error {
		buf = buf[:0]
		buf = r.AppendJSON(buf)
		buf = append(buf, '\n')
		_, err := writer.Write(buf)
		return err
	}
	if err := writeOne(first); err != nil {
		return err
	}
	for {
		r, ok := next()
		if !ok {
			return nil
		}
		if err := writeOne(r); err != nil {
			return err
		}
	}
}

// inferJSONType returns the schema type string for an interface value.
// Types match the existing CLI _schema header format ("string", "int",
// "float", "bool", "json"). Unknown types fall back to "string".
func inferJSONType(v any) string {
	// ssql:domain scalar
	switch x := v.(type) {
	case int64, int, int32:
		return "int"
	case Int128:
		return "int128"
	case Decimal:
		return DecimalType(x.Scale()).String()
	case float64, float32:
		return "float"
	case bool:
		return "bool"
	case string:
		return "string"
	case JSONString, []any, Record, map[string]any:
		return "json"
	case time.Time:
		return "time" // the wire type (DFC128 D1); was "string" until DFC147
	case Inet:
		return "inet"
	default:
		return "string"
	}
}

// WriteJSONFastToWriter writes records as JSONL using fast encoding (no reflection).
// This is 2-5x faster than WriteJSONToWriter for typical workloads.
// Uses pre-computed JSON field prefixes and direct buffer manipulation.
func WriteJSONFastToWriter(sb iter.Seq[Record], writer io.Writer) error {
	// Get a buffer from the pool
	bufPtr := jsonBufferPool.Get().(*[]byte)
	buf := *bufPtr
	defer func() {
		// Return buffer to pool (reset length, keep capacity)
		*bufPtr = buf[:0]
		jsonBufferPool.Put(bufPtr)
	}()

	for record := range sb {
		// Reset buffer for each record
		buf = buf[:0]

		// Encode record to buffer
		buf = record.AppendJSON(buf)
		buf = append(buf, '\n')

		// Write buffer to output
		if _, err := writer.Write(buf); err != nil {
			return fmt.Errorf("failed to write JSON record: %w", err)
		}
	}

	return nil
}

// WriteJSONFast writes records as JSONL to a file using fast encoding.
// This is 2-5x faster than WriteJSON for typical workloads.
func WriteJSONFast(sb iter.Seq[Record], filename string) error {
	file, err := os.Create(filename)
	if err != nil {
		return fmt.Errorf("failed to create file %s: %w", filename, err)
	}
	defer file.Close()

	// Wrap in buffered writer for performance
	writer := bufio.NewWriter(file)
	defer writer.Flush()

	// Use the fast writer
	if err := WriteJSONFastToWriter(sb, writer); err != nil {
		return err
	}

	return writer.Flush()
}

// ReadJSONFastFromReader reads JSONL from an io.Reader using fast parsing (no reflection).
// This is 3-5x faster than ReadJSONFromReader for typical workloads.
// Uses manual JSON parsing instead of encoding/json reflection-based unmarshaling.
// Caches and reuses schemas when consecutive records have the same fields.
func ReadJSONFastFromReader(reader io.Reader) iter.Seq[Record] {
	return func(yield func(Record) bool) {
		scanner := bufio.NewScanner(reader)
		// Increase buffer size for long lines
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		lineNumber := int64(0)

		// Schema caching: reuse schema when fields match
		var cache schemaCache

		for scanner.Scan() {
			line := scanner.Bytes()

			// Skip empty lines
			isEmpty := true
			for _, c := range line {
				if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
					isEmpty = false
					break
				}
			}
			if isEmpty {
				lineNumber++
				continue
			}

			// Parse using fast parser
			mutableRecord, err := ParseJSONLine(line)
			if err != nil {
				// Skip invalid JSON lines (matching behavior of ReadJSONFromReader)
				lineNumber++
				continue
			}

			// Add line number metadata
			mutableRecord.put("_line_number", lineNumber)
			lineNumber++

			record := cache.freeze(mutableRecord)

			if !yield(record) {
				return
			}
		}
	}
}

// ReadJSONFastSafeFromReader reads JSONL with error handling using fast parsing.
// Caches and reuses schemas when consecutive records have the same fields.
func ReadJSONFastSafeFromReader(reader io.Reader) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		scanner := bufio.NewScanner(reader)
		// Increase buffer size for long lines
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		lineNumber := int64(0)

		// Schema caching: reuse schema when fields match
		var cache schemaCache

		for scanner.Scan() {
			line := scanner.Bytes()

			// Skip empty lines
			isEmpty := true
			for _, c := range line {
				if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
					isEmpty = false
					break
				}
			}
			if isEmpty {
				lineNumber++
				continue
			}

			// Parse using fast parser
			mutableRecord, err := ParseJSONLine(line)
			if err != nil {
				if !yield(Record{}, fmt.Errorf("failed to parse JSON on line %d: %w", lineNumber, err)) {
					return
				}
				lineNumber++
				continue
			}

			// Add line number metadata
			mutableRecord.put("_line_number", lineNumber)
			lineNumber++

			record := cache.freeze(mutableRecord)

			if !yield(record, nil) {
				return
			}
		}

		// Check for scanner errors
		if err := scanner.Err(); err != nil {
			yield(Record{}, fmt.Errorf("error reading input: %w", err))
		}
	}
}

// ReadJSONFast reads JSONL from a file using fast parsing.
// This is 3-5x faster than ReadJSON for typical workloads.
func ReadJSONFast(filename string) (iter.Seq[Record], error) {
	file, err := OpenInput(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", filename, err)
	}

	seq := func(yield func(Record) bool) {
		defer file.Close()

		// Use the fast reader
		for record := range ReadJSONFastFromReader(file) {
			if !yield(record) {
				return
			}
		}
	}

	return seq, nil
}

// ReadJSONFastSafe reads JSONL with error handling using fast parsing.
func ReadJSONFastSafe(filename string) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		file, err := OpenInput(filename)
		if err != nil {
			if !yield(Record{}, fmt.Errorf("failed to open file %s: %w", filename, err)) {
				return
			}
			return
		}
		defer file.Close()

		for record, err := range ReadJSONFastSafeFromReader(file) {
			if !yield(record, err) {
				return
			}
		}
	}
}

// ============================================================================
// TEXT LINE OPERATIONS
// ============================================================================

// ReadLines reads text lines from a file
// Returns error if file cannot be opened (Sources always return errors)
func ReadLines(filename string) (iter.Seq[Record], error) {
	file, err := OpenInput(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", filename, err)
	}

	seq := func(yield func(Record) bool) {
		defer file.Close()

		for record := range ReadLinesFromReader(file) {
			if !yield(record) {
				return
			}
		}
	}

	return seq, nil
}

// RangeRecords yields count records of one int64 field: start, start+step,
// … — a row generator for fixtures, demos and benchmarks that needs no
// input (DFC154). Records share one schema. Backs `ssql from range N`;
// every other column is an expression on the number (`update -set-expr`).
// count <= 0 yields nothing; step may be negative.
func RangeRecords(start, step, count int64, field string) iter.Seq[Record] {
	return func(yield func(Record) bool) {
		schema := NewSchema([]string{field})
		for i := int64(0); i < count; i++ {
			if !yield(NewRecordFromSchema(schema, []any{start + i*step})) {
				return
			}
		}
	}
}

// ReadLinesFromReader yields one record per text line: line_number
// (1-based, like sed/awk/grep -n) and line. Records share one schema.
// Backs `ssql from lines`; pair with ExtractRecords to turn text into
// fields.
func ReadLinesFromReader(r io.Reader) iter.Seq[Record] {
	return func(yield func(Record) bool) {
		schema := NewSchema([]string{"line_number", "line"})
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024) // long lines happen in logs
		var n int64
		for scanner.Scan() {
			n++
			if !yield(NewRecordFromSchema(schema, []any{n, scanner.Text()})) {
				return
			}
		}
	}
}

// ReadLinesSafe reads text lines with error handling
func ReadLinesSafe(filename string) iter.Seq2[Record, error] {
	return func(yield func(Record, error) bool) {
		file, err := OpenInput(filename)
		if err != nil {
			if !yield(Record{}, fmt.Errorf("failed to open file %s: %w", filename, err)) {
				return
			}
			return
		}
		defer file.Close()

		scanner := bufio.NewScanner(file)
		lineNum := 0
		for scanner.Scan() {
			lineNum++ // 1-based, like sed/awk/grep -n
			record := NewRecord(map[string]any{
				"line":        scanner.Text(),
				"line_number": int64(lineNum),
			})

			if !yield(record, nil) {
				return
			}
		}

		if err := scanner.Err(); err != nil {
			yield(Record{}, fmt.Errorf("error reading file: %w", err))
		}
	}
}

// ============================================================================
// UTILITY FUNCTIONS
// ============================================================================

// parseValue attempts to parse a string value into appropriate Go types
func parseValue(s string) any {
	s = strings.TrimSpace(s)

	// Try integer first (before boolean to avoid "1"/"0" being parsed as bool)
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if w, err := ParseInt128(s); err == nil {
		return w // an integer past int64 is exact, not a float (DFC155 C)
	}

	// Try float
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}

	// Try boolean (only for explicit true/false, not 1/0)
	if s == "true" || s == "false" {
		if b, err := strconv.ParseBool(s); err == nil {
			return b
		}
	}

	// Default to string
	return s
}

// displayValue renders a value for the human-facing sinks (table,
// markdown): %v, except a time, which is RFC 3339 like everywhere else —
// Go's Time.String() ("2026-01-02 10:30:00 +0000 UTC") is a debug form.
func displayValue(value any) string { return displayValueIn(value, "") }

// displayValueIn is displayValue with a sink's -time-format pattern
// (FormatTimePattern; "" is RFC 3339).
func displayValueIn(value any, timeFormat string) string {
	if t, ok := value.(time.Time); ok {
		return FormatTimePattern(t, timeFormat)
	}
	return fmt.Sprintf("%v", value)
}

// DisplayOptions configures the table and markdown writers: column order
// and selection as DisplayTableWithFields takes them, the width cap, the
// streaming sample size (0 = buffer every row for exact widths), and the
// time pattern a sink renders time columns with (DFC147 §7.3).
type DisplayOptions struct {
	MaxWidth      int
	Fields        []string
	OnlySpecified bool
	Sample        int
	TimeFormat    string
}

// DisplayTableOpts prints records as a table per the options.
func DisplayTableOpts(w io.Writer, records iter.Seq[Record], o DisplayOptions) {
	if o.Sample > 0 {
		displayTableStreaming(w, records, o)
		return
	}
	displayTableBuffered(w, records, o)
}

// formatValue converts a value to string for output. A missing value
// (nil slot — DFC124) renders as an empty cell, never "<nil>".
func formatValue(value any) string { return formatValueIn(value, "") }

// formatValueIn is formatValue with a sink's time pattern.
func formatValueIn(value any, timeFormat string) string {
	if value == nil {
		return ""
	}
	// ssql:domain scalar
	switch v := value.(type) {
	case string:
		return v
	case JSONString:
		return string(v) // For CSV, output the raw JSON string
	case int:
		return strconv.Itoa(v)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case Int128:
		return v.String()
	case Decimal:
		return v.String()
	case Inet:
		return v.String()
	case float32:
		if !finite(float64(v)) {
			return "" // a non-finite number is absent, as JSON's null (DFC153)
		}
		return strconv.FormatFloat(float64(v), 'g', -1, 32)
	case float64:
		if !finite(v) {
			return "" // a non-finite number is absent, as JSON's null (DFC153)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case time.Time:
		// RFC 3339, the wire form — never Go's Time.String(), which
		// nothing parses back (DFC128 F3) — or the sink's pattern.
		return FormatTimePattern(v, timeFormat)
	case []any:
		// Format slice as comma-separated values (for Collect aggregation results)
		var stringValues []string
		for _, val := range v {
			stringValues = append(stringValues, fmt.Sprintf("%v", val))
		}
		return strings.Join(stringValues, ",")
	default:
		// Check if it's an iter.Seq type and materialize it
		if isIterSeq(value) {
			return formatIterSeq(value)
		}
		return fmt.Sprintf("%v", v)
	}
}

// formatIterSeq materializes an iter.Seq and formats it as a comma-separated string
func formatIterSeq(value any) string {
	// Materialize the sequence using the existing function
	values := materializeSequence(value)

	// Convert to strings and join
	var stringValues []string
	for _, val := range values {
		stringValues = append(stringValues, fmt.Sprintf("%v", val))
	}

	return strings.Join(stringValues, ",")
}

// ============================================================================
// COMMAND OUTPUT OPERATIONS
// ============================================================================

// CommandConfig configures command output parsing
type CommandConfig struct {
	HasHeaders    bool   // Whether first line contains column headers
	TrimSpaces    bool   // Whether to trim leading/trailing spaces from fields
	SkipEmpty     bool   // Whether to skip empty lines
	HeaderPattern string // Optional regex pattern to identify header line
}

// DefaultCommandConfig provides sensible defaults for command output parsing
func DefaultCommandConfig() CommandConfig {
	return CommandConfig{
		HasHeaders: true,
		TrimSpaces: true,
		SkipEmpty:  true,
	}
}

// ReadCommandOutput reads command output with column-aligned data
// Returns error if file cannot be opened (Sources always return errors)
func ReadCommandOutput(filename string, config ...CommandConfig) (iter.Seq[Record], error) {
	cfg := DefaultCommandConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	file, err := OpenInput(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to open file %s: %w", filename, err)
	}

	seq := func(yield func(Record) bool) {
		defer file.Close()

		scanner := bufio.NewScanner(file)

		var columnPositions []ColumnInfo
		lineNum := 0
		headerProcessed := false

		for scanner.Scan() {
			line := scanner.Text()

			// Skip empty lines if configured
			if cfg.SkipEmpty && strings.TrimSpace(line) == "" {
				continue
			}

			// Process header line
			if cfg.HasHeaders && !headerProcessed {
				columnPositions = parseHeaderLine(line)
				headerProcessed = true
				lineNum++
				continue
			}

			// Parse data line
			record := parseDataLine(line, columnPositions, cfg.TrimSpaces)
			record = SetImmutable(record, "_line_number", int64(lineNum))
			record = SetImmutable(record, "_raw_line", line)

			lineNum++

			if !yield(record) {
				return
			}
		}
	}

	return seq, nil
}

// ReadCommandOutputSafe reads command output with error handling
func ReadCommandOutputSafe(filename string, config ...CommandConfig) iter.Seq2[Record, error] {
	cfg := DefaultCommandConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	return func(yield func(Record, error) bool) {
		file, err := OpenInput(filename)
		if err != nil {
			if !yield(Record{}, fmt.Errorf("failed to open file %s: %w", filename, err)) {
				return
			}
			return
		}
		defer file.Close()

		scanner := bufio.NewScanner(file)

		var columnPositions []ColumnInfo
		lineNum := 0
		headerProcessed := false

		for scanner.Scan() {
			line := scanner.Text()

			// Skip empty lines if configured
			if cfg.SkipEmpty && strings.TrimSpace(line) == "" {
				continue
			}

			// Process header line
			if cfg.HasHeaders && !headerProcessed {
				columnPositions = parseHeaderLine(line)
				if len(columnPositions) == 0 {
					if !yield(Record{}, fmt.Errorf("failed to parse header line: %s", line)) {
						return
					}
					continue
				}
				headerProcessed = true
				lineNum++
				continue
			}

			// Parse data line
			record, parseErr := parseDataLineSafe(line, columnPositions, cfg.TrimSpaces)
			if parseErr != nil {
				if !yield(Record{}, fmt.Errorf("error parsing line %d: %w", lineNum, parseErr)) {
					return
				}
				continue
			}

			record = SetImmutable(record, "_line_number", int64(lineNum))
			record = SetImmutable(record, "_raw_line", line)

			lineNum++

			if !yield(record, nil) {
				return
			}
		}

		if err := scanner.Err(); err != nil {
			yield(Record{}, fmt.Errorf("error reading file: %w", err))
		}
	}
}

// ============================================================================
// TABLE DISPLAY
// ============================================================================

// DisplayTable formats and prints records as a table to stdout.
// Columns are sorted alphabetically and sized to fit content.
// Long values are truncated with "..." if they exceed maxWidth.
//
// Example:
//
//	records := ssql.ReadCSV("data.csv")
//	ssql.DisplayTable(records, 50)
func DisplayTable(records iter.Seq[Record], maxWidth int) {
	DisplayTableWithFieldsTo(os.Stdout, records, maxWidth, nil, false)
}

// DisplayTableTo is like [DisplayTable] but writes to the given writer.
func DisplayTableTo(w io.Writer, records iter.Seq[Record], maxWidth int) {
	DisplayTableWithFieldsTo(w, records, maxWidth, nil, false)
}

// DisplayTableWithFields formats and prints records as a table with field ordering control.
// If fieldOrder is non-empty, those fields appear first in the specified order.
// If onlySpecified is true, only the fields in fieldOrder are displayed.
// Otherwise, remaining fields are appended in alphabetical order.
// Long values are truncated with "..." if they exceed maxWidth.
//
// Example:
//
//	records := ssql.ReadCSV("data.csv")
//	// Show name and age first, then other fields alphabetically
//	ssql.DisplayTableWithFields(records, 50, []string{"name", "age"}, false)
//	// Show only name and age
//	ssql.DisplayTableWithFields(records, 50, []string{"name", "age"}, true)
func DisplayTableWithFields(records iter.Seq[Record], maxWidth int, fieldOrder []string, onlySpecified bool) {
	DisplayTableWithFieldsTo(os.Stdout, records, maxWidth, fieldOrder, onlySpecified)
}

// resolveDisplayColumns builds the column list shared by the table and
// markdown writers: explicit fieldOrder first (existing fields only),
// then — unless onlySpecified — the remaining fields alphabetically;
// with no fieldOrder, the schema-declared natural order (alphabetical
// fallback).
func resolveDisplayColumns(columnSet map[string]bool, allRecords []Record, fieldOrder []string, onlySpecified bool) []string {
	var columns []string
	if len(fieldOrder) > 0 {
		specifiedSet := make(map[string]bool)
		for _, field := range fieldOrder {
			if columnSet[field] || pathHeadIn(columnSet, field) {
				columns = append(columns, field)
				specifiedSet[field] = true
			}
		}
		if !onlySpecified {
			var remaining []string
			for col := range columnSet {
				if !specifiedSet[col] {
					remaining = append(remaining, col)
				}
			}
			slices.Sort(remaining)
			columns = append(columns, remaining...)
		}
		return columns
	}
	return naturalColumnOrder(columnSet, allRecords)
}

// WriteMarkdownTo writes records as a GitHub-flavored Markdown table:
// a header row, an alignment row (numeric/bool columns right-aligned via
// `---:`), and one row per record. Pipes are escaped and newlines become
// <br> so cells can't break the table. Column selection/ordering follows
// the same rules as [DisplayTableWithFields].
func WriteMarkdownTo(w io.Writer, records iter.Seq[Record], fieldOrder []string, onlySpecified bool) error {
	return WriteMarkdownOpts(w, records, DisplayOptions{Fields: fieldOrder, OnlySpecified: onlySpecified})
}

// WriteMarkdownOpts is WriteMarkdownTo with DisplayOptions (a time pattern).
func WriteMarkdownOpts(w io.Writer, records iter.Seq[Record], o DisplayOptions) error {
	fieldOrder, onlySpecified := o.Fields, o.OnlySpecified
	var allRecords []Record
	columnSet := make(map[string]bool)
	for record := range records {
		allRecords = append(allRecords, record)
		for field := range record.All() {
			columnSet[field] = true
		}
	}
	if len(allRecords) == 0 {
		return nil
	}
	columns := resolveDisplayColumns(columnSet, allRecords, fieldOrder, onlySpecified)

	rightAlign := make(map[string]bool, len(columns))
	for _, col := range columns {
		rightAlign[col] = true
	}
	for _, record := range allRecords {
		for field, value := range record.All() {
			if !isNumericOrBoolValue(value) {
				rightAlign[field] = false
			}
		}
	}

	esc := func(s string) string {
		s = strings.ReplaceAll(s, "|", `\|`)
		s = strings.ReplaceAll(s, "\r\n", "<br>")
		s = strings.ReplaceAll(s, "\n", "<br>")
		return s
	}

	var b strings.Builder
	b.WriteString("|")
	for _, col := range columns {
		b.WriteString(" " + esc(col) + " |")
	}
	b.WriteString("\n|")
	for _, col := range columns {
		if rightAlign[col] {
			b.WriteString("---:|")
		} else {
			b.WriteString("---|")
		}
	}
	b.WriteString("\n")
	for _, record := range allRecords {
		values := make(map[string]any, len(columns))
		for field, value := range record.All() {
			values[field] = value
		}
		b.WriteString("|")
		for _, col := range columns {
			cell := ""
			if v, ok := values[col]; ok {
				cell = esc(displayValueIn(v, o.TimeFormat))
			}
			b.WriteString(" " + cell + " |")
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// DisplayTableWithFieldsTo is like [DisplayTableWithFields] but writes to the given writer.
func DisplayTableWithFieldsTo(w io.Writer, records iter.Seq[Record], maxWidth int, fieldOrder []string, onlySpecified bool) {
	displayTableBuffered(w, records, DisplayOptions{MaxWidth: maxWidth, Fields: fieldOrder, OnlySpecified: onlySpecified})
}

func displayTableBuffered(w io.Writer, records iter.Seq[Record], o DisplayOptions) {
	maxWidth, fieldOrder, onlySpecified := o.MaxWidth, o.Fields, o.OnlySpecified
	// Collect records and determine columns
	var allRecords []Record
	columnSet := make(map[string]bool)

	for record := range records {
		allRecords = append(allRecords, record)
		for field := range record.All() {
			columnSet[field] = true
		}
	}

	if len(allRecords) == 0 {
		return // No records to display
	}

	columns := resolveDisplayColumns(columnSet, allRecords, fieldOrder, onlySpecified)

	// Calculate max width for each column, and decide alignment:
	// columns whose values are all numeric/bool are right-justified;
	// any non-numeric value forces the column to left-justified.
	colWidths := make(map[string]int)
	colRightAlign := make(map[string]bool, len(columns))
	for _, col := range columns {
		colWidths[col] = len(col) // Start with header width
		colRightAlign[col] = true // assume right-align until proven otherwise
	}

	for _, record := range allRecords {
		for field, value := range record.All() {
			strValue := displayValueIn(value, o.TimeFormat)
			if len(strValue) > colWidths[field] {
				colWidths[field] = capWidth(len(strValue), maxWidth)
			}
			if !isNumericOrBoolValue(value) {
				colRightAlign[field] = false
			}
		}
	}

	// Print header
	for i, col := range columns {
		if i > 0 {
			fmt.Fprint(w, "   ")
		}
		fmt.Fprintf(w, "%-*s", colWidths[col], col)
	}
	fmt.Fprintln(w)

	// Print separator line
	totalWidth := 0
	for i, col := range columns {
		if i > 0 {
			totalWidth += 3 // separator spacing
		}
		totalWidth += colWidths[col]
	}
	fmt.Fprintln(w, strings.Repeat("-", totalWidth))

	// Print data rows
	for _, record := range allRecords {
		for i, col := range columns {
			if i > 0 {
				fmt.Fprint(w, "   ")
			}

			// Get value as any type
			var strValue string
			if value, exists := Get[any](record, col); exists {
				strValue = displayValueIn(value, o.TimeFormat)
			} else {
				strValue = ""
			}

			strValue = truncateCell(strValue, maxWidth)

			if colRightAlign[col] {
				fmt.Fprintf(w, "%*s", colWidths[col], strValue)
			} else {
				fmt.Fprintf(w, "%-*s", colWidths[col], strValue)
			}
		}
		fmt.Fprintln(w)
	}
}

// isNumericOrBoolValue reports whether v is a numeric or boolean
// type — anything that should be right-justified in a table.
func isNumericOrBoolValue(v any) bool {
	// ssql:domain numeric+bool
	switch v.(type) {
	case int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64, Int128, Decimal,
		bool:
		return true
	}
	return false
}

// DisplayTableStreaming prints records as a formatted table in streaming mode.
// Samples the first sampleSize records to determine column widths, then streams
// remaining records without buffering. This uses O(sampleSize) memory instead of
// O(all records). Prints to stdout.
func DisplayTableStreaming(records iter.Seq[Record], maxWidth int, sampleSize int, fieldOrder []string, onlySpecified bool) {
	DisplayTableStreamingTo(os.Stdout, records, maxWidth, sampleSize, fieldOrder, onlySpecified)
}

// DisplayTableStreamingTo prints records as a formatted table in streaming mode,
// writing to the specified writer. Samples the first sampleSize records to determine
// column widths, then streams remaining records without buffering.
func DisplayTableStreamingTo(w io.Writer, records iter.Seq[Record], maxWidth int, sampleSize int, fieldOrder []string, onlySpecified bool) {
	displayTableStreaming(w, records, DisplayOptions{MaxWidth: maxWidth, Sample: sampleSize, Fields: fieldOrder, OnlySpecified: onlySpecified})
}

func displayTableStreaming(w io.Writer, records iter.Seq[Record], o DisplayOptions) {
	maxWidth, sampleSize, fieldOrder, onlySpecified := o.MaxWidth, o.Sample, o.Fields, o.OnlySpecified
	if sampleSize <= 0 {
		sampleSize = 100
	}

	// Use iter.Pull for two-phase iteration
	next, stop := iter.Pull(records)
	defer stop()

	// Phase 1: sample records to determine columns and widths
	var sample []Record
	columnSet := make(map[string]bool)
	for range sampleSize {
		record, ok := next()
		if !ok {
			break
		}
		sample = append(sample, record)
		for field := range record.All() {
			columnSet[field] = true
		}
	}

	if len(sample) == 0 {
		return
	}

	// Build column list
	columns := buildColumnOrderWithSample(columnSet, fieldOrder, onlySpecified, sample)

	// Calculate column widths AND alignment from the sample. Note:
	// streaming mode commits to alignment after the sample — if a
	// later non-numeric value lands in a "right" column we just
	// keep right-aligning it (truncating widths is the same trade).
	colWidths, colRightAlign := calculateColumnWidthsAndAlignment(columns, sample, maxWidth, o.TimeFormat)

	// Print header and separator
	printTableHeader(w, columns, colWidths)
	printTableSeparator(w, columns, colWidths)

	// Print sampled records
	for _, record := range sample {
		printTableRow(w, columns, colWidths, colRightAlign, record, maxWidth, o.TimeFormat)
	}

	// Phase 2: stream remaining records
	for {
		record, ok := next()
		if !ok {
			break
		}
		printTableRow(w, columns, colWidths, colRightAlign, record, maxWidth, o.TimeFormat)
	}
}

// buildColumnOrder builds an ordered column list from a set of discovered columns
func buildColumnOrder(columnSet map[string]bool, fieldOrder []string, onlySpecified bool) []string {
	return buildColumnOrderWithSample(columnSet, fieldOrder, onlySpecified, nil)
}

// buildColumnOrderWithSample is like [buildColumnOrder] but uses
// `sample` records' schema as the natural-order hint when no
// explicit field order is given. Each record's schema field list
// (the order in which the JSONL/CSV producer declared columns) is
// preferred over alphabetical sort.
func buildColumnOrderWithSample(columnSet map[string]bool, fieldOrder []string, onlySpecified bool, sample []Record) []string {
	var columns []string
	if len(fieldOrder) > 0 {
		specifiedSet := make(map[string]bool)
		for _, field := range fieldOrder {
			if columnSet[field] || pathHeadIn(columnSet, field) {
				columns = append(columns, field)
				specifiedSet[field] = true
			}
		}
		if !onlySpecified {
			var remaining []string
			for col := range columnSet {
				if !specifiedSet[col] {
					remaining = append(remaining, col)
				}
			}
			slices.Sort(remaining)
			columns = append(columns, remaining...)
		}
	} else {
		columns = naturalColumnOrder(columnSet, sample)
	}
	return columns
}

// naturalColumnOrder returns the columns in `columnSet` ordered by:
// (1) the first record's schema field order (if any), then
// (2) any remaining columns alphabetically.
//
// Records without a schema fall back to fully alphabetical, matching
// the historical behaviour of `DisplayTable`. Used by `to table`
// codegen so that Record-mode generated programs produce the same
// column order as the interactive CLI pipeline.
func naturalColumnOrder(columnSet map[string]bool, records []Record) []string {
	var order columnOrder
	for _, r := range records {
		sch := r.Schema()
		if sch == nil {
			continue
		}
		prev := ""
		for _, f := range sch.Fields() {
			if !columnSet[f] {
				continue
			}
			order.add(f, prev)
			prev = f
		}
	}
	return order.fields
}

// columnOrder merges the field orders of a stream of records into one
// column list: a record's own order is its schema's (header order, or the
// order `include` named), and a field first seen in a LATER record is
// placed after the field that precedes it there, so a column absent from
// the first row (`window -lag`'s prev on row 1) still lands where the
// stage put it rather than at the end. (Until 2026-09-23 the writers
// sorted, so every record-mode output was alphabetical.)
type columnOrder struct {
	fields []string
	seen   map[string]bool
}

func (c *columnOrder) add(field, prev string) {
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	if c.seen[field] {
		return
	}
	c.seen[field] = true
	if prev != "" {
		for i, f := range c.fields {
			if f == prev {
				c.fields = slices.Insert(c.fields, i+1, field)
				return
			}
		}
	}
	// No known predecessor (the record's first field, or one whose
	// predecessor is a skipped column): append.
	c.fields = append(c.fields, field)
}

// calculateColumnWidths calculates the maximum display width for each column
func calculateColumnWidths(columns []string, records []Record, maxWidth int, timeFormat string) map[string]int {
	colWidths := make(map[string]int)
	for _, col := range columns {
		colWidths[col] = len(col) // Start with header width
	}
	for _, record := range records {
		for field, value := range record.All() {
			strValue := displayValueIn(value, timeFormat)
			if len(strValue) > colWidths[field] {
				colWidths[field] = capWidth(len(strValue), maxWidth)
			}
		}
	}
	return colWidths
}

// calculateColumnWidthsAndAlignment is like calculateColumnWidths but
// also decides per-column alignment. A column is right-aligned when
// every sampled value is numeric/bool; any non-numeric value in the
// sample forces it to left-aligned.
func calculateColumnWidthsAndAlignment(columns []string, records []Record, maxWidth int, timeFormat string) (map[string]int, map[string]bool) {
	colWidths := make(map[string]int)
	colRight := make(map[string]bool, len(columns))
	for _, col := range columns {
		colWidths[col] = len(col)
		colRight[col] = true
	}
	for _, record := range records {
		for field, value := range record.All() {
			strValue := displayValueIn(value, timeFormat)
			if len(strValue) > colWidths[field] {
				colWidths[field] = capWidth(len(strValue), maxWidth)
			}
			if !isNumericOrBoolValue(value) {
				colRight[field] = false
			}
		}
	}
	return colWidths, colRight
}

// printTableHeader prints the column headers
func printTableHeader(w io.Writer, columns []string, colWidths map[string]int) {
	for i, col := range columns {
		if i > 0 {
			fmt.Fprint(w, "   ")
		}
		fmt.Fprintf(w, "%-*s", colWidths[col], col)
	}
	fmt.Fprintln(w)
}

// printTableSeparator prints the separator line below the header
func printTableSeparator(w io.Writer, columns []string, colWidths map[string]int) {
	totalWidth := 0
	for i, col := range columns {
		if i > 0 {
			totalWidth += 3
		}
		totalWidth += colWidths[col]
	}
	fmt.Fprintln(w, strings.Repeat("-", totalWidth))
}

// printTableRow prints a single data row. colRight selects per-column
// alignment: right-justified when true (numeric/bool), left-justified
// when false.
func printTableRow(w io.Writer, columns []string, colWidths map[string]int, colRight map[string]bool, record Record, maxWidth int, timeFormat string) {
	for i, col := range columns {
		if i > 0 {
			fmt.Fprint(w, "   ")
		}
		var strValue string
		if value, exists := Get[any](record, col); exists {
			strValue = displayValueIn(value, timeFormat)
		}
		strValue = truncateCell(strValue, maxWidth)
		if colRight[col] {
			fmt.Fprintf(w, "%*s", colWidths[col], strValue)
		} else {
			fmt.Fprintf(w, "%-*s", colWidths[col], strValue)
		}
	}
	fmt.Fprintln(w)
}

// ============================================================================
// COMMAND EXECUTION
// ============================================================================

// ExecCommand executes a command and returns its output as a stream of Records.
// Parses column-aligned output (like ps, df, ls -l) into structured data.
//
// Returns error if command cannot be started.
//
// Example:
//
//	// Get process information
//	data, err := ssql.ExecCommand("ps", []string{"-efl"})
//	if err != nil {
//	    log.Fatal(err)
//	}
//
//	// Find processes using lots of memory
//	highMem := ssql.Where(func(r ssql.Record) bool {
//	    rss := ssql.GetOr(r, "RSS", int64(0))
//	    return rss > 100000  // More than 100MB
//	})(data)
//
//	// Count by user
//	byUser := ssql.Aggregate("procs", map[string]ssql.AggregateFunc{
//	    "count": ssql.Count(),
//	})(ssql.GroupByFields("procs", "UID")(data))
func ExecCommand(command string, args []string, config ...CommandConfig) (iter.Seq[Record], error) {
	cfg := DefaultCommandConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	cmd := exec.Command(command, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("failed to create stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start command: %w", err)
	}

	seq := func(yield func(Record) bool) {
		defer func() { _ = cmd.Wait() }()

		scanner := bufio.NewScanner(stdout)

		var columnPositions []ColumnInfo
		lineNum := 0
		headerProcessed := false

		for scanner.Scan() {
			line := scanner.Text()

			// Skip empty lines if configured
			if cfg.SkipEmpty && strings.TrimSpace(line) == "" {
				continue
			}

			// Process header line
			if cfg.HasHeaders && !headerProcessed {
				columnPositions = parseHeaderLine(line)
				headerProcessed = true
				lineNum++
				continue
			}

			// Parse data line
			record := parseDataLine(line, columnPositions, cfg.TrimSpaces)
			record = SetImmutable(record, "_line_number", int64(lineNum))
			record = SetImmutable(record, "_raw_line", line)
			record = SetImmutable(record, "_command", command)

			lineNum++

			if !yield(record) {
				return
			}
		}
	}

	return seq, nil
}

// ExecCommandSafe executes a command with error handling
func ExecCommandSafe(command string, args []string, config ...CommandConfig) iter.Seq2[Record, error] {
	cfg := DefaultCommandConfig()
	if len(config) > 0 {
		cfg = config[0]
	}

	return func(yield func(Record, error) bool) {
		cmd := exec.Command(command, args...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			if !yield(Record{}, fmt.Errorf("failed to create stdout pipe: %w", err)) {
				return
			}
			return
		}

		if err := cmd.Start(); err != nil {
			if !yield(Record{}, fmt.Errorf("failed to start command: %w", err)) {
				return
			}
			return
		}
		defer func() {
			if waitErr := cmd.Wait(); waitErr != nil {
				yield(Record{}, fmt.Errorf("command failed: %w", waitErr))
			}
		}()

		scanner := bufio.NewScanner(stdout)

		var columnPositions []ColumnInfo
		lineNum := 0
		headerProcessed := false

		for scanner.Scan() {
			line := scanner.Text()

			// Skip empty lines if configured
			if cfg.SkipEmpty && strings.TrimSpace(line) == "" {
				continue
			}

			// Process header line
			if cfg.HasHeaders && !headerProcessed {
				columnPositions = parseHeaderLine(line)
				if len(columnPositions) == 0 {
					if !yield(Record{}, fmt.Errorf("failed to parse header line: %s", line)) {
						return
					}
					continue
				}
				headerProcessed = true
				lineNum++
				continue
			}

			// Parse data line
			record, parseErr := parseDataLineSafe(line, columnPositions, cfg.TrimSpaces)
			if parseErr != nil {
				if !yield(Record{}, fmt.Errorf("error parsing line %d: %w", lineNum, parseErr)) {
					return
				}
				continue
			}

			record = SetImmutable(record, "_line_number", int64(lineNum))
			record = SetImmutable(record, "_raw_line", line)
			record = SetImmutable(record, "_command", command)

			lineNum++

			if !yield(record, nil) {
				return
			}
		}

		if err := scanner.Err(); err != nil {
			yield(Record{}, fmt.Errorf("error reading command output: %w", err))
		}
	}
}

// ============================================================================
// COMMAND OUTPUT PARSING HELPERS
// ============================================================================

// ColumnInfo holds information about a column's position and name
type ColumnInfo struct {
	Name  string
	Start int
	End   int // -1 for last column (extends to end of line)
}

// parseHeaderLine extracts field names by splitting on whitespace
func parseHeaderLine(line string) []ColumnInfo {
	if strings.TrimSpace(line) == "" {
		return nil
	}

	// Split header on whitespace to get field names
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return nil
	}

	// Create ColumnInfo entries (positions not used in new whitespace-based parsing)
	var columns []ColumnInfo
	for _, field := range fields {
		columns = append(columns, ColumnInfo{
			Name:  field,
			Start: -1, // Not used in whitespace-based parsing
			End:   -1, // Not used in whitespace-based parsing
		})
	}

	return columns
}

// parseDataLine extracts field values by splitting on whitespace
// Assigns 1:1 with header fields, with remaining tokens going to last field
func parseDataLine(line string, columns []ColumnInfo, _ bool) Record {
	record := MakeMutableRecord()

	if len(columns) == 0 {
		return record.Freeze()
	}

	// Split data line on whitespace
	tokens := strings.Fields(line)

	// Assign tokens to header fields
	for i, col := range columns {
		if i < len(tokens) {
			if i == len(columns)-1 {
				// Last field gets all remaining tokens joined with spaces
				remainingTokens := tokens[i:]
				value := strings.Join(remainingTokens, " ")
				record.put(col.Name, parseCommandValue(value))
			} else {
				// Regular field gets single token
				record.put(col.Name, parseCommandValue(tokens[i]))
			}
		} else {
			// No more tokens, use empty string
			record.put(col.Name, "")
		}
	}

	return record.Freeze()
}

// parseDataLineSafe is like parseDataLine but returns errors
func parseDataLineSafe(line string, columns []ColumnInfo, _ bool) (Record, error) {
	if len(columns) == 0 {
		return Record{}, fmt.Errorf("no column information available")
	}

	record := MakeMutableRecord()

	// Split data line on whitespace
	tokens := strings.Fields(line)

	// Assign tokens to header fields
	for i, col := range columns {
		if i < len(tokens) {
			if i == len(columns)-1 {
				// Last field gets all remaining tokens joined with spaces
				remainingTokens := tokens[i:]
				value := strings.Join(remainingTokens, " ")
				record.put(col.Name, parseCommandValue(value))
			} else {
				// Regular field gets single token
				record.put(col.Name, parseCommandValue(tokens[i]))
			}
		} else {
			// No more tokens, use empty string
			record.put(col.Name, "")
		}
	}

	return record.Freeze(), nil
}

// parseCommandValue parses command output values with integer priority over boolean
func parseCommandValue(s string) any {
	s = strings.TrimSpace(s)

	// Empty string
	if s == "" {
		return ""
	}

	// Try integer first (before boolean to avoid "1"/"0" being parsed as bool)
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i
	}
	if w, err := ParseInt128(s); err == nil {
		return w
	}

	// Try float
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}

	// Try boolean (only for explicit true/false, not 1/0)
	if s == "true" || s == "false" {
		if b, err := strconv.ParseBool(s); err == nil {
			return b
		}
	}

	// Default to string
	return s
}

// ============================================================================
// CHANNEL OPERATIONS
// ============================================================================

// ToChannel converts an iterator to a channel. The sequence is pulled in
// a goroutine of its own, so a pipeline failure there cannot reach the
// receiver: the channel simply closes early. Prefer ToChannelErr, which
// reports that failure, or ToChannelWithErrors(Safe(seq)).
//
// Deprecated: a stage failure is lost; use ToChannelErr.
func ToChannel[T any](sb iter.Seq[T]) <-chan T {
	ch, _ := ToChannelErr(sb)
	return ch
}

// ToChannelErr converts an iterator to a channel and a wait function.
// The sequence is pulled in a goroutine; when the channel closes — the
// sequence ended, or a stage panicked — wait returns nil or that
// failure as an error. Until DFC142 step 1 a stage panic in the
// goroutine tore the process down from there, bypassing every recover.
//
//	ch, wait := ssql.ToChannelErr(records)
//	for r := range ch { … }
//	if err := wait(); err != nil { … }
func ToChannelErr[T any](sb iter.Seq[T]) (<-chan T, func() error) {
	ch := make(chan T)
	var g panicGroup
	g.Go(func() {
		defer close(ch)
		for item := range sb {
			ch <- item
		}
	})
	return ch, func() error {
		g.waitQuiet()
		return g.captured()
	}
}

// ToChannelWithErrors converts an error-aware iterator to channels. The
// sequence is pulled in a goroutine; a stage panic there is delivered on
// the error channel (as the error it carries) instead of crashing the
// process (DFC142 step 1).
func ToChannelWithErrors[T any](sb iter.Seq2[T, error]) (<-chan T, <-chan error) {
	itemCh := make(chan T)
	errCh := make(chan error, 1)

	go func() {
		defer close(itemCh)
		defer close(errCh)
		defer func() {
			if r := recover(); r != nil {
				errCh <- panicError(r)
			}
		}()

		for item, err := range sb {
			if err != nil {
				errCh <- err
				return
			}
			itemCh <- item
		}
	}()

	return itemCh, errCh
}

// FromChannelSafe creates an error-aware iterator from channels
func FromChannelSafe[T any](itemCh <-chan T, errCh <-chan error) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		itemChClosed := false
		errChClosed := false

		for {
			// If both channels are closed, we're done
			if itemChClosed && errChClosed {
				return
			}

			select {
			case item, ok := <-itemCh:
				if !ok {
					itemChClosed = true
					// Continue to drain error channel if it's still open
					continue
				}
				if !yield(item, nil) {
					return
				}
			case err, ok := <-errCh:
				if !ok {
					errChClosed = true
					// Continue to drain item channel if it's still open
					continue
				}
				var zero T
				if !yield(zero, err) {
					return
				}
			}
		}
	}
}

// ReadJSONAuto reads JSON from a file, auto-detecting JSON array vs JSONL format
func ReadJSONAuto(filename string) (iter.Seq[Record], error) {
	// Read all file content to detect format
	data, err := ReadInput(filename)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %w", filename, err)
	}

	// Trim whitespace
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		// Return empty sequence
		return func(yield func(Record) bool) {}, nil
	}

	// Check if it starts with '[' (JSON array)
	if data[0] == '[' {
		// Parse as JSON array: one element at a time through the same
		// fast parser the JSONL readers use, so each record keeps the
		// object's key order (until 2026-10-14 the array was decoded into
		// maps and the columns came out sorted: a DuckDB export written
		// id,note,ts,amount read as amount,id,note,ts).
		dec := json.NewDecoder(bytes.NewReader(data))
		if _, err := dec.Token(); err != nil { // the opening [
			return nil, fmt.Errorf("failed to parse JSON array: %w", err)
		}
		var elements []json.RawMessage
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil {
				return nil, fmt.Errorf("failed to parse JSON array: %w", err)
			}
			elements = append(elements, raw)
		}
		return func(yield func(Record) bool) {
			var cache schemaCache
			for _, raw := range elements {
				m, err := ParseJSONLineWithNulls(raw)
				if err != nil {
					continue
				}
				if !yield(cache.freeze(m)) {
					return
				}
			}
		}, nil
	}

	// Otherwise parse as JSONL — through the wire-format reader, from the
	// bytes already in hand: it honours a `_schema` header, shares one
	// Schema across same-shaped records, and does not inject the synthetic
	// `_line_number` that ReadJSON adds. The array branch above never
	// added it, so the same data used to look different by export shape —
	// and `generate go` (which reads files through this function) disagreed
	// with the interpreted pipeline (DFC128 D2; caught by the
	// jsonl_null_in_first_record equivalence case).
	return ReadJSONLFromReader(bytes.NewReader(data)), nil
}

// WriteJSONPretty writes records as a pretty-printed JSON array
func WriteJSONPretty(sb iter.Seq[Record], filename string) error {
	// Collect all records
	var recordMaps []map[string]any
	for record := range sb {
		data := make(map[string]any)
		for k, v := range record.All() {
			data[k] = convertRecordValueForJSON(v)
		}
		recordMaps = append(recordMaps, data)
	}

	// Marshal as pretty JSON
	jsonBytes, err := json.MarshalIndent(recordMaps, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal JSON: %w", err)
	}

	// Write to file
	if err := os.WriteFile(filename, append(jsonBytes, '\n'), 0644); err != nil {
		return fmt.Errorf("failed to write file %s: %w", filename, err)
	}

	return nil
}

// convertRecordValueForJSON converts ssql Record values to JSON-friendly types
func convertRecordValueForJSON(v any) any {
	// ssql:domain scalar
	switch val := v.(type) {
	case Record:
		// Convert nested Record to map
		result := make(map[string]any)
		for k, subv := range val.All() {
			result[k] = convertRecordValueForJSON(subv)
		}
		return result
	case int64, float64, bool, string, nil, Int128, Decimal, Inet:
		return val
	case time.Time:
		return val.Format(time.RFC3339Nano) // as `to jsonl` writes it; %v was Go's Time.String
	default:
		return fmt.Sprintf("%v", v)
	}
}

// TeeFile writes every record to filename as schema-headed JSONL (the
// pipeline wire format) while passing it through unchanged — Unix tee
// for record streams: snapshot an intermediate result mid-pipeline.
// (Distinct from [Tee]/[LazyTee], which split a stream into copies.)
//
//	teed := ssql.TeeFile("checkpoint.jsonl")(records)
//
// fieldOrder, if given, sets the header's field order (otherwise
// alphabetical from the first record); value types are inferred from
// the first record. The file is created when iteration starts (empty
// input yields an empty file) and closed when the stream ends. Backs
// `ssql tee FILE`. Write errors terminate the process — silently losing
// a requested snapshot would be worse.
func TeeFile(filename string, fieldOrder ...string) Filter[Record, Record] {
	return func(records iter.Seq[Record]) iter.Seq[Record] {
		return func(yield func(Record) bool) {
			die := func(err error) {
				fmt.Fprintf(os.Stderr, "ssql tee: %v\n", err)
				os.Exit(1)
			}
			f, err := os.Create(filename)
			if err != nil {
				die(err)
			}
			defer f.Close()
			w := bufio.NewWriter(f)
			defer func() {
				if err := w.Flush(); err != nil {
					die(err)
				}
			}()

			wroteHeader := false
			var buf []byte
			for r := range records {
				if !wroteHeader {
					wroteHeader = true
					fields := fieldOrder
					if len(fields) == 0 {
						// Record order, not alphabetical — the header
						// carries field order across wire hops.
						for k := range r.All() {
							fields = append(fields, k)
						}
					}
					types := make(map[string]string, len(fields))
					for _, fld := range fields {
						v, _ := Get[any](r, fld)
						types[fld] = inferJSONType(v)
					}
					hdr, err := json.Marshal(wireSchemaHeader(fields, types))
					if err != nil {
						die(err)
					}
					hdr = append(hdr, '\n')
					if _, err := w.Write(hdr); err != nil {
						die(err)
					}
				}
				buf = buf[:0]
				buf = r.AppendJSON(buf)
				buf = append(buf, '\n')
				if _, err := w.Write(buf); err != nil {
					die(err)
				}
				if !yield(r) {
					return
				}
			}
		}
	}
}

// capWidth is a column's width under a cap: maxWidth ≤ 0 means no cap
// (`to table -max-width 0` — show every value in full).
func capWidth(n, maxWidth int) int {
	if maxWidth <= 0 {
		return n
	}
	return min(n, maxWidth)
}

// truncateCell shortens a cell to maxWidth with a trailing "..." — the
// same rule as typed.writeTableLines. maxWidth ≤ 0 disables truncation;
// a cap too small for the ellipsis (1–3) hard-truncates, so no width can
// make the slice go negative (until v4.100.1 `-max-width 0`, 1, 2 and any
// negative panicked with "slice bounds out of range").
func truncateCell(s string, maxWidth int) string {
	if maxWidth <= 0 || len(s) <= maxWidth {
		return s
	}
	if maxWidth > 3 {
		return s[:maxWidth-3] + "..."
	}
	return s[:maxWidth]
}

// pathHeadIn reports whether a dotted path's longest leading segment is
// one of the columns, so `to table addr.city` shows the path (its cells
// come from Get, which resolves paths — DFC144 Level 2).
func pathHeadIn(columns map[string]bool, path string) bool {
	for i := strings.LastIndexByte(path, '.'); i > 0; i = strings.LastIndexByte(path[:i], '.') {
		if columns[path[:i]] {
			return true
		}
	}
	return false
}

// wireSchemaHeader is the `_schema` header line's value for the root
// package's writers (generated programs' JSONL sink, TeeFile): fields,
// types and the pipeline's zone (DFC147 §5.7), so a stream a generated
// program writes carries the zone exactly as the CLI's does.
func wireSchemaHeader(fields []string, types map[string]string) any {
	header := struct {
		Schema struct {
			Fields []string          `json:"fields"`
			Types  map[string]string `json:"types"`
			TZ     string            `json:"tz,omitempty"`
		} `json:"_schema"`
	}{}
	header.Schema.Fields = fields
	header.Schema.Types = types
	header.Schema.TZ = StreamZoneName()
	return &header
}
