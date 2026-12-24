package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInvalidRegexFailsInEveryLane: a pattern Go's RE2 cannot compile (a
// lookahead, an unclosed group) is an error naming the pattern, in every
// lane. Until 2026-12-25 exec matched nothing and exited 0 (`where -if ip
// regex '^(?!10)'`, from a FAQ answer): the pattern was compiled per row and
// a compile error read as "no match". An -if-field pattern is a row value,
// and a bad one is an error too, as DuckDB and Postgres raise it; so is a
// replaceRegex pattern (it returned the input unchanged, exit 0).
func TestInvalidRegexFailsInEveryLane(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ips.csv"), []byte("ip,n,p\n10.1.1.1,1,(\n8.8.8.8,2,^8\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSQL_MODULE_DIR", mustRepoRoot(t))
	stages := map[string]string{
		"where -if":       bin + " where -if ip regex '^(?!10)'",
		"update -if":      bin + " update -if ip regex '^(?!10)' -set n 9",
		"where -if-field": bin + " where -if-field ip regex p",
		"replaceRegex":    bin + ` update -set-expr x 'replaceRegex(ip, "^(?!10)", "-")'`,
	}
	for name, stage := range stages {
		pipe := bin + " from ips.csv | " + stage + " | " + bin + " to csv"
		lanes := map[string]string{
			"exec":   pipe,
			"record": "(export SSQL_MODE=record; " + pipe + ") | " + bin + " generate go -run",
			"typed":  "(export SSQL_MODE=typed; " + pipe + ") | " + bin + " generate go -run",
		}
		if name != "where -if-field" && name != "replaceRegex" {
			// A literal pattern is refused while the SQL is generated; a
			// row's pattern is the engine's to refuse when it runs.
			lanes["sql"] = "(export SSQL_MODE=record; " + pipe + ") | " + bin + " generate sql"
		}
		for lane, script := range lanes {
			out, err := joinPushdownRun(t, dir, script)
			if err == nil {
				t.Errorf("%s, %s: exit 0, want an error\n%s", name, lane, out)
				continue
			}
			want := "(?!10)"
			if name == "where -if-field" {
				want = "regex"
			}
			if !strings.Contains(out, want) || !strings.Contains(strings.ToLower(out), "invalid") {
				t.Errorf("%s, %s: the error should say the pattern %q is invalid:\n%s", name, lane, want, out)
			}
		}
	}
}
