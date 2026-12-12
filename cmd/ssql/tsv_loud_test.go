package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestTSVRefusesWhatItCannotHold: TSV has no quoting, so a value holding
// the separator or a line break split its row into more columns than the
// header names, exit 0, in every lane (TODO 2026-11-07, fixed 2026-12-12).
// Each lane now refuses it: exec and generated Go through
// ssql.TSVCellError, DuckDB through the COPY's guard (tsvCopyGuard).
// A clean file still writes, and -separator moves the test to its own
// character.
func TestTSVRefusesWhatItCannotHold(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("tab.csv", "a,b\n\"x\ty\",2\n")
	write("nl.csv", "a,b\n\"x\ny\",2\n")
	write("pipe.csv", "a,b\nx|y,2\n")
	write("ok.csv", "a,b\nx y,2\n")
	run := func(pipe string) (string, error) {
		c := exec.Command("bash", "-c", "set -o pipefail; "+pipe)
		c.Dir = dir
		out, err := c.CombinedOutput()
		return string(out), err
	}
	tsv := func(file, opt string) string {
		return bin + " from " + file + " | " + bin + " to tsv" + opt
	}

	for _, c := range []struct{ file, opt, holding string }{
		{"tab.csv", "", "a tab"},
		{"nl.csv", "", "a line break"},
		{"pipe.csv", " -separator '|'", `the separator '|'`},
	} {
		out, err := run(tsv(c.file, c.opt))
		if err == nil || !strings.Contains(out, `column "a" has a value holding `+c.holding) {
			t.Errorf("exec %s%s: err=%v\n%s", c.file, c.opt, err, out)
		}
	}
	// A tab is a plain character under another separator, and a clean
	// value is written as it was.
	if out, err := run(tsv("tab.csv", " -separator '|'")); err != nil || out != "a|b\nx\ty|2\n" {
		t.Errorf("a tab under -separator '|': err=%v %q", err, out)
	}
	if out, err := run(tsv("ok.csv", "")); err != nil || out != "a\tb\nx y\t2\n" {
		t.Errorf("a clean file: err=%v %q", err, out)
	}

	for _, mode := range []string{"record", "typed"} {
		out, err := runGeneratedPipeline(t, bin, dir, mode, tsv("tab.csv", ""))
		if err == nil || !strings.Contains(out, `column "a" has a value holding a tab`) {
			t.Errorf("%s: err=%v\n%s", mode, err, out)
		}
	}

	if duck, err := exec.LookPath("duckdb"); err == nil {
		for _, c := range []struct{ file, opt string }{{"tab.csv", ""}, {"pipe.csv", " -separator '|'"}} {
			out, err := run("(export SSQL_MODE=record; " + tsv(c.file, c.opt) + " out.tsv) | " + bin + " generate sql | " + duck)
			if err == nil || !strings.Contains(out, "a value holds the separator or a line break") {
				t.Errorf("duckdb %s%s: err=%v\n%s", c.file, c.opt, err, out)
			}
		}
		out, err := run("(export SSQL_MODE=record; " + tsv("ok.csv", "") + " ok.tsv) | " + bin + " generate sql | " + duck + " && cat ok.tsv")
		if err != nil || out != "a\tb\nx y\t2\n" {
			t.Errorf("duckdb, a clean file: err=%v %q", err, out)
		}
	}

	// The rust lane builds DataFusion: opt-in, as the equivalence lane is.
	if os.Getenv("SSQL_RUST_LANE") == "1" {
		out, err := run("(export SSQL_MODE=record; " + tsv("tab.csv", "") + ") | " + bin + " generate rust -run")
		if err == nil || !strings.Contains(out, `has a value holding the separator or a line break`) {
			t.Errorf("rust: err=%v\n%s", err, out)
		}
	}
}

// TestZeroRowsStillDescribeTheirColumns: a CSV with a header and no rows
// wrote nothing in exec, not even a _schema line, so no stage after it
// checked a field (`update -set-expr d 'nope'` exited 0) and `to csv`
// wrote an empty file; and `to tsv` wrote nothing for no rows where `to
// csv` wrote the header (found 2026-11-29 and 2026-11-08, fixed
// 2026-12-12).
func TestZeroRowsStillDescribeTheirColumns(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	for name, body := range map[string]string{"hdr.csv": "a,b\n", "hdr.tsv": "a\tb\n", "rows.csv": "a,b\nx,2\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(pipe string) (string, error) {
		c := exec.Command("bash", "-c", "set -o pipefail; "+pipe)
		c.Dir = dir
		out, err := c.CombinedOutput()
		return string(out), err
	}
	for _, src := range []string{"hdr.csv", "hdr.tsv"} {
		if out, err := run(bin + " from " + src); err != nil || !strings.HasPrefix(out, `{"_schema":{"fields":["a","b"]`) {
			t.Errorf("from %s: err=%v %q", src, err, out)
		}
		if out, err := run(bin + " from " + src + " | " + bin + " update -set-expr d 'nope'"); err == nil || !strings.Contains(out, "unknown field(s): nope") {
			t.Errorf("from %s | update with an unknown field: err=%v %q", src, err, out)
		}
		for sink, want := range map[string]string{"csv": "a,b\n", "tsv": "a\tb\n"} {
			if out, err := run(bin + " from " + src + " | " + bin + " to " + sink); err != nil || out != want {
				t.Errorf("from %s | to %s: err=%v %q, want %q", src, sink, err, out, want)
			}
		}
	}
	// Rows filtered away: the header from the stream's _schema line.
	none := bin + " from rows.csv | " + bin + " where -if b gt 5 | " + bin + " to tsv"
	if out, err := run(none); err != nil || out != "a\tb\n" {
		t.Errorf("exec, no rows left: err=%v %q", err, out)
	}
	if out, err := runGeneratedPipeline(t, bin, dir, "typed", none); err != nil || out != "a\tb\n" {
		t.Errorf("typed, no rows left: err=%v %q", err, out)
	}
}
