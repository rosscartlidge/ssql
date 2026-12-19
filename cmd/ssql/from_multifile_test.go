package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMultiFilePushdownFailsLoudly: `from csv a b -- STAGES` runs the stages
// on each file in a child. A child that failed (a missing file, a field one
// file lacks) was reported on stderr and skipped: the other files' rows, exit
// 0 (TODO triage 2026-12-19, item 1). Ordered and -unordered both.
func TestMultiFilePushdownFailsLoudly(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"good.csv":  "a,b\n1,x\n2,y\n",
		"other.csv": "a,c\n3,z\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct{ name, args string }{
		{"missing_file", "good.csv nope.csv -- where -if a gt 0"},
		{"missing_file_unordered", "-unordered good.csv nope.csv -- where -if a gt 0"},
		{"unknown_field_in_one", "good.csv other.csv -- where -if b eq x"},
		{"unknown_field_unordered", "-unordered good.csv other.csv -- where -if b eq x"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := joinPushdownRun(t, dir, bin+" from csv "+c.args)
			if err == nil {
				t.Fatalf("exit 0 with a failing file:\n%s", out)
			}
			if !strings.Contains(out, "from: file ") {
				t.Errorf("the error should name the file:\n%s", out)
			}
		})
	}
	if out, err := joinPushdownRun(t, dir, bin+" from csv good.csv good.csv -- where -if a gt 1"); err != nil {
		t.Fatalf("two good files: %v\n%s", err, out)
	} else if strings.Count(out, `"a":2`) != 2 {
		t.Errorf("two good files should give the row twice:\n%s", out)
	}
}
