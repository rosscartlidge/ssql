package commands

import (
	"bufio"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// readAuxInput opens a side-input FILE (join/merge/union) with the same
// extension-inferred convenience `from FILE` provides: .csv and .tsv
// (delimiter auto-detected) read directly through the package readers,
// .json reads as JSON lines, and .jsonl / process substitutions carry
// the wire format (schema header REQUIRED for bare .jsonl — a headerless
// file silently loses field information, the bug the old always-JSONL
// rule guarded against). Parquet/arrow still route via process
// substitution. Returns records plus a schema (field order from the
// file header where there is one; types from the first record).
func readAuxInput(path string) (iter.Seq[ssql.Record], *lib.Schema, error) {
	format := ""
	if fi, ok := formatForPath(path); ok && fi.DirectAux {
		format = fi.Name
	}
	if st, err := os.Stat(path); err == nil && !st.Mode().IsRegular() {
		format = "wire" // process substitution / FIFO: wire format
	}
	ext := strings.ToLower(filepath.Ext(path)) // csv-vs-tsv split below

	switch format {
	case "csv", "tsv":
		// typed as `from FILE` types it: its schema sidecar, if any
		overrides, formats, err := sideFileTyping(path)
		if err != nil {
			return nil, nil, err
		}
		cfg, err := sideCSVConfig(overrides, formats, format == "tsv")
		if err != nil {
			return nil, nil, fmt.Errorf("%s: sidecar %w", path, err)
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, nil, fmt.Errorf("opening %s: %w", path, err)
		}
		var headers []string
		var records iter.Seq[ssql.Record]
		if format == "csv" {
			headers, _ = readCSVHeadersFromReader(f)
			f.Seek(0, 0)
			records = ssql.ReadCSVFromReader(f, cfg)
		} else {
			line, _ := bufio.NewReader(f).ReadString('\n')
			headers = splitDelimHeader(strings.TrimRight(line, "\r\n"))
			f.Seek(0, 0)
			records = ssql.ReadTSVFromReaderWithConfig(f, cfg)
		}
		records = closeAfter(records, f)
		return withPeekedSchema(records, headers)

	case "json":
		// array or lines, as `from json` reads it (this branch read lines
		// only until v4.108, so a `to json` side file — an array — matched
		// nothing: "right field not found (available: )")
		records, err := ssql.ReadJSONAuto(path)
		if err != nil {
			return nil, nil, fmt.Errorf("opening %s: %w", path, err)
		}
		return withPeekedSchema(records, nil)

	case "wire", "jsonl":
		f, err := os.Open(path)
		if err != nil {
			return nil, nil, fmt.Errorf("opening %s: %w", path, err)
		}
		sr := lib.ReadJSONLWithSchema(f)
		if err := ssql.StreamZoneMismatch(); err != nil {
			return nil, nil, err
		}
		if format == "jsonl" {
			// Bare .jsonl needs the schema header (e.g. `ssql tee`
			// output); a headerless file must fail LOUDLY.
			// Peek-free check isn't possible before iterating, so the
			// caller checks sr.Schema == nil — preserve that contract.
		}
		return closeAfter(sr.Records, f), sr.Schema, nil

	default:
		return nil, nil, fmt.Errorf("%s: %s files aren't read directly yet — use process substitution: <(ssql from %s)",
			path, ext, path)
	}
}

// splitDelimHeader parses a delimited header line with the shared
// delimiter detection (first non-identifier byte, default tab).
func splitDelimHeader(line string) []string {
	d := string(lib.DetectDelimInHeader(line))
	return strings.Split(line, d)
}

// closeAfter closes c when the sequence finishes (or is abandoned).
func closeAfter(records iter.Seq[ssql.Record], c interface{ Close() error }) iter.Seq[ssql.Record] {
	return func(yield func(ssql.Record) bool) {
		defer c.Close()
		for r := range records {
			if !yield(r) {
				return
			}
		}
	}
}

// withPeekedSchema builds a lib.Schema from the header field order (or,
// when nil, alphabetically from the first record) with types inferred
// from the first record, re-yielding it so the stream is unchanged.
func withPeekedSchema(records iter.Seq[ssql.Record], headers []string) (iter.Seq[ssql.Record], *lib.Schema, error) {
	next, stop := iter.Pull(records)
	first, ok := next()
	if !ok {
		stop()
		schema := lib.NewSchema()
		for _, h := range headers {
			schema.AddField(h, "string")
		}
		return func(yield func(ssql.Record) bool) {}, schema, nil
	}

	fields := headers
	if len(fields) == 0 {
		for k := range first.All() {
			fields = append(fields, k)
		}
		slices.Sort(fields) // alphabetical for determinism
	}
	schema := lib.NewSchema()
	for _, f := range fields {
		v, _ := ssql.Get[any](first, f)
		schema.AddField(f, auxTypeString(v))
	}

	seq := func(yield func(ssql.Record) bool) {
		defer stop()
		if !yield(first) {
			return
		}
		for {
			r, ok := next()
			if !ok {
				return
			}
			if !yield(r) {
				return
			}
		}
	}
	return seq, schema, nil
}

func auxTypeString(v any) string {
	// ssql:domain scalar
	switch x := v.(type) {
	case int64, int:
		return "int"
	case ssql.Int128:
		return "int128"
	case ssql.Decimal:
		return lib.WireDecimal(x.Scale())
	case float64:
		return "float"
	case bool:
		return "bool"
	case time.Time:
		return "time"
	case ssql.Inet:
		return lib.TypeInet
	case string:
		return "string"
	default:
		return "string"
	}
}

// noSchemaHeader is the error for an auxiliary input (a join's right side,
// union -file, a start file) with no _schema line. A headerless .jsonl file
// loses its types, so it is read through `from jsonl`. A process
// substitution is different: it is empty because a stage inside it failed,
// or it ends in a `to` stage that writes plain rows. The FAQ's model,
// told to wrap `<(… | ssql to jsonl)` in `from jsonl /dev/fd/63`
// (2026-12-08), added a `from csv` inside it instead and never recovered.
//
// In schema mode an empty <( … ) is also what a stage whose columns come
// from the data (a pivot) writes. It still refuses: the reader cannot see
// the <( … )'s exit status, so it cannot tell that from a failure, and
// TestSchemaModeRejectsUnknownFields holds schema mode to exec's refusals.
// The message names both (TODO triage 2026-12-19, item 5).
func noSchemaHeader(what, file string) error {
	procsub := strings.HasPrefix(file, "/dev/fd/") || strings.HasPrefix(file, "/proc/self/fd/")
	if procsub && schemaMode() {
		return fmt.Errorf("%s %s, a <( … ), wrote no _schema line in schema mode: a stage inside it failed (its error is above), "+
			"or its columns depend on the data (pivot), which schema mode cannot predict without running it", what, file)
	}
	if procsub {
		return fmt.Errorf("%s %s, a <( … ), wrote no _schema line: a stage inside it failed (its error is above), "+
			"or it ends in a `to` stage such as `to jsonl`, which writes plain rows. End the <( … ) at the stage before the `to`: "+
			"every ssql stage writes the stream the next one reads", what, file)
	}
	return fmt.Errorf("%s %s has no schema header — pipe through ssql first: <(ssql from jsonl %s)", what, file, file)
}
