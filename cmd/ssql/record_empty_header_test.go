package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRecordProgramWritesTheHeaderForNoRows: a generated record program
// whose result has no rows wrote nothing (`to tsv`) or one empty line
// (`to csv`), where exec, typed, DuckDB and rust write the header. Each
// stage's fragment now carries the header its own schema mode predicts,
// asked in-process at generation time, and the sink writes it when no row
// arrives (TODO triage 2026-12-19, item 3).
func TestRecordProgramWritesTheHeaderForNoRows(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "e.csv"), []byte("id,dept,salary\n1,a,10\n2,b,20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSQL_MODULE_DIR", mustRepoRoot(t))
	for _, c := range []struct{ name, stages string }{
		{"where", "where -if id gt 99"},
		{"where_update_include", "where -if id gt 99 | update -set-expr k 'salary * 2' | include k dept"},
		{"where_group_by", "where -if id gt 99 | group-by dept -sum salary total"},
		{"rename", "where -if id gt 99 | rename -as dept d"},
	} {
		for _, sink := range []string{"to csv", "to tsv"} {
			t.Run(c.name+"/"+sink, func(t *testing.T) {
				stages := bin + " from e.csv | " + bin + " " + replacePipes(c.stages, bin) + " | " + bin + " " + sink
				want, err := joinPushdownRun(t, dir, stages)
				if err != nil || want == "" {
					t.Fatalf("exec: %v\n%q", err, want)
				}
				got, err := joinPushdownRun(t, dir, "(export SSQL_MODE=record; "+stages+") | "+bin+" generate go -run")
				if err != nil {
					t.Fatalf("record program: %v\n%s", err, got)
				}
				if got != want {
					t.Errorf("record program differs from exec:\nexec   %q\nrecord %q", want, got)
				}
			})
		}
	}
}

func replacePipes(stages, bin string) string {
	out := ""
	for _, r := range stages {
		if r == '|' {
			out += "| " + bin
			continue
		}
		out += string(r)
	}
	return out
}
