package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestNonFiniteIsAnEmptyCellInEveryLane: a non-finite number is absent in
// every lane (CLAUDE.md, DFC153). Exec drops it at the update, so `to csv`
// writes an empty cell; a generated program kept the float, and its CSV and
// TSV writers printed +Inf and NaN (JSON already wrote null). Found with
// the typed lane's constant `0.0 / 0.0` (TODO triage 2026-12-19, item 7).
func TestNonFiniteIsAnEmptyCellInEveryLane(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "z.csv"), []byte("a,b\n1,0\n0,0\n2,4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSQL_MODULE_DIR", mustRepoRoot(t))
	for _, sink := range []string{"to csv", "to tsv"} {
		stages := bin + " from z.csv | " + bin + " update -set-expr q 'a / b' -set-expr n '0.0 / 0.0' | " + bin + " " + sink
		want, err := joinPushdownRun(t, dir, stages)
		if err != nil {
			t.Fatalf("exec %s: %v\n%s", sink, err, want)
		}
		for _, mode := range []string{"record", "typed"} {
			got, err := joinPushdownRun(t, dir, "(export SSQL_MODE="+mode+"; "+stages+") | "+bin+" generate go -run")
			if err != nil {
				t.Fatalf("%s %s: %v\n%s", mode, sink, err, got)
			}
			if got != want {
				t.Errorf("%s %s differs from exec:\nexec:\n%s\n%s:\n%s", mode, sink, want, mode, got)
			}
		}
	}
}
