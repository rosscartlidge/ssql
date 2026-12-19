package ssql

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

// DetectTSVSeparator detects the field separator from a TSV header line.
// It returns the first character that cannot be part of a valid identifier
// (letters, digits, underscore, not starting with digit).
// If no separator is found, returns tab as default.
func DetectTSVSeparator(header string) rune {
	for i, r := range header {
		if !isIdentifierChar(r, i == 0) {
			return r
		}
	}
	return '\t' // default to tab if no separator found
}

// isIdentifierChar returns true if r is valid in an identifier at the given position.
// First character cannot be a digit.
func isIdentifierChar(r rune, isFirst bool) bool {
	if r >= 'a' && r <= 'z' {
		return true
	}
	if r >= 'A' && r <= 'Z' {
		return true
	}
	if r == '_' {
		return true
	}
	if !isFirst && r >= '0' && r <= '9' {
		return true
	}
	return false
}

// ReadTSV reads records from a TSV file. The separator is auto-detected
// from the header line; column types are sampled as for [ReadCSV].
func ReadTSV(filename string) (iter.Seq[Record], error) {
	return ReadTSVWithConfig(filename, DefaultTSVConfig())
}

// ReadTSVWithConfig is [ReadTSV] with explicit column types
// (CSVConfig.TypeOverrides / DefaultType / InferRows). A Delimiter of 0
// means auto-detect from the header, the TSV default.
func ReadTSVWithConfig(filename string, cfg CSVConfig) (iter.Seq[Record], error) {
	file, err := OpenInput(filename)
	if err != nil {
		return nil, err
	}
	return ReadTSVFromReaderWithConfig(file, cfg), nil
}

// DefaultTSVConfig is [DefaultCSVConfig] with the delimiter left to
// header auto-detection (Delimiter 0).
func DefaultTSVConfig() CSVConfig {
	cfg := DefaultCSVConfig()
	cfg.Delimiter = 0
	return cfg
}

// ReadTSVFromReader reads TSV records from an io.Reader.
// The separator is auto-detected from the header line.
func ReadTSVFromReader(r io.Reader) iter.Seq[Record] {
	return ReadTSVFromReaderWithConfig(r, DefaultTSVConfig())
}

// ReadTSVFromReaderWithSeparator reads TSV records with a specific separator.
// If sep is 0, the separator is auto-detected from the header line.
func ReadTSVFromReaderWithSeparator(r io.Reader, sep rune) iter.Seq[Record] {
	cfg := DefaultTSVConfig()
	cfg.Delimiter = sep
	return ReadTSVFromReaderWithConfig(r, cfg)
}

// ReadTSVFromReaderWithConfig reads delimited text without quoting
// rules (a field is everything between separators) and types columns
// exactly as [ReadCSVFromReader] does: TypeOverrides / DefaultType when
// set, else inferred from the first InferRows data rows; a later cell
// that does not fit is a *CellError and this reader PANICS with it (the
// same fail-fast contract as the CSV reader; there is no coerced zero
// and no silently mixed column). Empty cells are absent for non-string
// columns (DFC124). cfg.Delimiter 0 = auto-detect from the header (the
// first non-identifier rune, default tab); blank lines are skipped. If
// r is an io.Closer it is closed when the sequence ends.
func ReadTSVFromReaderWithConfig(r io.Reader, cfg CSVConfig) iter.Seq[Record] {
	return func(yield func(Record) bool) {
		if closer, ok := r.(io.Closer); ok {
			defer closer.Close()
		}
		tr := &tsvRowReader{sc: bufio.NewScanner(r), sep: cfg.Delimiter}
		tr.sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		readRows(tr, cfg, func(rec Record, err error) bool {
			if err != nil {
				var ce *CellError
				if errors.As(err, &ce) {
					panic(ce)
				}
				return false
			}
			return yield(rec)
		})
	}
}

// tsvRowReader is the [rowReader] for delimited text: the header line
// fixes the separator (auto-detected when sep is 0), data lines are
// split on it with no quote handling, blank lines are skipped. The row
// slice is reused between calls.
type tsvRowReader struct {
	sc         *bufio.Scanner
	sep        rune
	headerDone bool
	row        []string
}

func (t *tsvRowReader) Read() ([]string, error) {
	for t.sc.Scan() {
		line := t.sc.Text()
		if !t.headerDone {
			t.headerDone = true
			if t.sep == 0 {
				t.sep = DetectTSVSeparator(line)
			}
			return strings.Split(line, string(t.sep)), nil
		}
		if line == "" {
			continue
		}
		t.row = t.row[:0]
		sep := string(t.sep)
		for {
			i := strings.Index(line, sep)
			if i < 0 {
				t.row = append(t.row, line)
				break
			}
			t.row = append(t.row, line[:i])
			line = line[i+len(sep):]
		}
		return t.row, nil
	}
	if err := t.sc.Err(); err != nil {
		return nil, err
	}
	return nil, io.EOF
}

// WriteTSV writes records to a TSV file with tab separator.
func WriteTSV(records iter.Seq[Record], filename string) error {
	return WriteTSVWithSeparator(records, filename, '\t')
}

// WriteTSVWithSeparator writes records to a TSV file with a custom separator.
func WriteTSVWithSeparator(records iter.Seq[Record], filename string, sep rune) error {
	file, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	return WriteTSVToWriterWithSeparator(records, file, sep)
}

// WriteTSVToWriter writes records as TSV to an io.Writer with tab separator.
func WriteTSVToWriter(records iter.Seq[Record], w io.Writer) error {
	return WriteTSVToWriterWithSeparator(records, w, '\t')
}

// WriteTSVToWriterWithSeparator writes records as TSV to an io.Writer with a custom separator.
func WriteTSVToWriterWithSeparator(records iter.Seq[Record], w io.Writer, sep rune) error {
	return WriteTSVOptsToWriter(records, w, TSVConfig{Separator: sep})
}

// TSVConfig configures the TSV writers: the separator (0 = tab) and the
// pattern time values are rendered with (to tsv -time-format; "" = RFC
// 3339 Nano).
type TSVConfig struct {
	Separator  rune
	TimeFormat string
	// Fields is the column list, in order. Given, the header is written
	// even when there are no rows (`to tsv` passes the stream's _schema
	// fields); nil takes the columns from the first record.
	Fields []string
	// EmptyFields is the header to write when Fields is nil and no record
	// arrives (a generated record program passes the header schema mode
	// predicts).
	EmptyFields []string
}

// TSVCellError reports a value a TSV file cannot hold: one with the
// separator or a line break in it. TSV has no quoting, so such a value
// would split the row into more columns (or rows) than the header names;
// until 2026-12-12 it did, exit 0. Every lane refuses it. column is the
// column's name; for a column NAME holding one, value is the name itself.
func TSVCellError(column, value string, sep rune) error {
	i := strings.IndexFunc(value, func(r rune) bool { return r == sep || r == '\n' || r == '\r' })
	if i < 0 {
		return nil
	}
	what, esc := "a line break", `\n`
	if r, _ := utf8.DecodeRuneInString(value[i:]); r == sep {
		what, esc = fmt.Sprintf("the separator %q", sep), string(sep)
		if sep == '\t' {
			what, esc = "a tab", `\t`
		}
	} else if r == '\r' {
		esc = `\r`
	}
	shown := value
	if len(shown) > 40 {
		shown = shown[:40] + "…"
	}
	return fmt.Errorf("to tsv: column %q has a value holding %s (%q); TSV has no quoting, so the row would gain columns — write CSV instead (to csv), or take it out first: update -set-expr %s 'replace(%s, \"%s\", \" \")'",
		column, what, shown, column, column, esc)
}

// tsvBadChars is the set TSVCellError looks for, for a fast first test.
func tsvBadChars(sep rune) string { return string(sep) + "\n\r" }

// WriteTSVOpts writes records to a file per the config.
func WriteTSVOpts(records iter.Seq[Record], filename string, cfg TSVConfig) error {
	file, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	return WriteTSVOptsToWriter(records, file, cfg)
}

// WriteTSVOptsToWriter writes records as TSV per the config.
func WriteTSVOptsToWriter(records iter.Seq[Record], w io.Writer, cfg TSVConfig) error {
	sep := cfg.Separator
	if sep == 0 {
		sep = '\t'
	}
	buf := bufio.NewWriter(w)
	defer buf.Flush()

	sepStr := string(sep)
	bad := tsvBadChars(sep)
	fields := cfg.Fields
	headerWritten := false
	writeHeader := func() error {
		for _, f := range fields {
			if strings.ContainsAny(f, bad) {
				return TSVCellError(f, f, sep)
			}
		}
		if _, err := buf.WriteString(strings.Join(fields, sepStr)); err != nil {
			return err
		}
		headerWritten = true
		return buf.WriteByte('\n')
	}
	if fields != nil {
		if err := writeHeader(); err != nil {
			return err
		}
	}

	for record := range records {
		if !headerWritten {
			// No column list given: the first record's fields
			fields = record.Keys()
			if err := writeHeader(); err != nil {
				return err
			}
		}

		// Write values in field order
		for i, field := range fields {
			if i > 0 {
				if _, err := buf.WriteString(sepStr); err != nil {
					return err
				}
			}
			val, _ := Get[any](record, field)
			cell := formatTSVValue(val, cfg.TimeFormat)
			if strings.ContainsAny(cell, bad) {
				return TSVCellError(field, cell, sep)
			}
			if _, err := buf.WriteString(cell); err != nil {
				return err
			}
		}
		if err := buf.WriteByte('\n'); err != nil {
			return err
		}
	}
	if !headerWritten && cfg.EmptyFields != nil {
		fields = cfg.EmptyFields
		return writeHeader()
	}

	return nil
}

// formatTSVValue formats a value for TSV output.
func formatTSVValue(v any, timeFormat string) string {
	if v == nil {
		return ""
	}
	// ssql:domain fixed: every other scalar through displayValueIn
	switch val := v.(type) {
	case string:
		return val
	case int64:
		return strconv.FormatInt(val, 10)
	case Decimal:
		return val.String()
	case float64:
		if !finite(val) {
			return "" // a non-finite number is absent, as JSON's null (DFC153)
		}
		// Use minimal precision that preserves the value
		return strconv.FormatFloat(val, 'f', -1, 64)
	case bool:
		if val {
			return "true"
		}
		return "false"
	default:
		return displayValueIn(v, timeFormat)
	}
}

// ExtractFieldsFromTSV reads the header of a TSV file and returns the field names.
func ExtractFieldsFromTSV(filename string) ([]string, error) {
	file, err := OpenInput(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return nil, fmt.Errorf("empty TSV file")
	}

	header := scanner.Text()
	sep := DetectTSVSeparator(header)
	return strings.Split(header, string(sep)), nil
}

// finite reports whether f is a number a sink writes: ±Inf and NaN are
// absent in every lane (DFC153), an empty cell in CSV and TSV and null in
// JSON.
func finite(f float64) bool { return f-f == 0 }
