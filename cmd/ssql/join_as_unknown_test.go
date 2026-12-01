package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestJoinAsUnknownRightFieldIsLoud: `join … -as RIGHT NEW` naming a right
// field the right side lacks copied nothing, exit 0, in every lane; the
// stage after it refused NEW instead, which pointed nowhere near the
// mistake. Found by the DFC169 FAQ harness: a model reversed -as's
// arguments (`-as src_name name`). resolveJoin, the one check every lane
// shares, now refuses it.
func TestJoinAsUnknownRightFieldIsLoud(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("flights.csv", "src,dst,mins\nSYD,MEL,90\n")
	write("cities.csv", "city,name\nSYD,Sydney\nMEL,Melbourne\n")
	pipe := bin + " from flights.csv | " + bin + " join cities.csv -on src city -as src_name name | " + bin + " to csv"
	for _, lane := range []struct{ name, script string }{
		{"exec", pipe},
		{"schema", "export SSQL_MODE=schema; " + pipe},
		{"record", "export SSQL_MODE=record; " + pipe + " | " + bin + " generate go"},
		{"typed", "export SSQL_MODE=typed; " + pipe + " | " + bin + " generate go"},
		{"sql", "export SSQL_MODE=record; " + pipe + " | " + bin + " generate sql"},
	} {
		cmd := exec.Command("bash", "-c", "set -o pipefail; "+lane.script)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), `join -as: right field "src_name" not found (available: city, name)`) {
			t.Errorf("%s: want a loud refusal of the unknown -as field, got err=%v\n%s", lane.name, err, out)
		}
	}
}

// TestJoinAsKeyCopyIsLoud: `-as KEY NEW` on an inner join's own right key
// copies the left key under a new name. The FAQ's model wrote it meaning
// the looked-up name (`-on a_kind kind -as kind a_kind_name`), got the ids
// back, and its review called them right (DFC169 §12.30). Every lane
// refuses it; a left join keeps it, where it is empty on no match.
func TestJoinAsKeyCopyIsLoud(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("unm.csv", "id,a_kind\nx1,1\nx2,3\n")
	write("kind.csv", "kind,kind_name\n1,router\n2,switch\n")
	for _, join := range []string{"-on a_kind kind -as kind a_kind_name", "-using kind -as kind k2"} {
		pipe := bin + " from unm.csv | " + bin + " rename a_kind kind | " + bin + " join kind.csv " + join + " | " + bin + " to csv"
		if strings.HasPrefix(join, "-on") {
			pipe = bin + " from unm.csv | " + bin + " join kind.csv " + join + " | " + bin + " to csv"
		}
		for _, lane := range []struct{ name, script string }{
			{"exec", pipe},
			{"schema", "export SSQL_MODE=schema; " + pipe},
			{"record", "export SSQL_MODE=record; " + pipe + " | " + bin + " generate go"},
			{"typed", "export SSQL_MODE=typed; " + pipe + " | " + bin + " generate go"},
			{"sql", "export SSQL_MODE=record; " + pipe + " | " + bin + " generate sql"},
		} {
			cmd := exec.Command("bash", "-c", "set -o pipefail; "+lane.script)
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err == nil || !strings.Contains(string(out), "is the right side's join key") {
				t.Errorf("%s, %s: want a loud refusal of the key copy, got err=%v\n%s", join, lane.name, err, out)
			}
		}
	}
	// A left join keeps it: the copy is empty where nothing matched.
	cmd := exec.Command("bash", "-c", "set -o pipefail; "+bin+" from unm.csv | "+bin+" join kind.csv -type left -on a_kind kind -as kind matched | "+bin+" to csv")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "x1,1,1") {
		t.Errorf("a left join's key copy: err=%v\n%s", err, out)
	}
}
