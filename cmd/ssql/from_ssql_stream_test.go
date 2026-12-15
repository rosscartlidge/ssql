package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestFromDelimitedRefusesSSQLStream: `… | ssql from csv` reads ssql's own
// stream as CSV. The FAQ's model wrote it inside a join's <(…) (2026-12-08):
// from csv failed on a "bare \" in non-quoted-field" that named nothing,
// and from tsv read the JSON as rows of mangled cells and exited 0. Both
// now refuse it and say to leave the stage out, in exec and in schema mode
// (which the FAQ's pre-check and Ctrl-X f run); real CSV and TSV on stdin
// still read.
func TestFromDelimitedRefusesSSQLStream(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.csv"), []byte("t,x\n1,2\n3,4\n"), 0o644)
	run := func(env, pipe string) (string, error) {
		cmd := exec.Command("bash", "-c", "set -o pipefail; "+pipe)
		cmd.Dir = dir
		if env != "" {
			cmd.Env = append(os.Environ(), env)
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, format := range []string{"csv", "tsv"} {
		for _, env := range []string{"", "SSQL_MODE=schema"} {
			pipe := bin + " from a.csv | " + bin + " from " + format + " | " + bin + " to csv"
			if env != "" {
				pipe = bin + " from a.csv | " + bin + " from " + format + " | " + bin + " generate schema"
			}
			out, err := run(env, pipe)
			if want := "leave out `ssql from " + format + "`"; err == nil && env == "" || !strings.Contains(out, want) {
				t.Errorf("from %s %s over ssql's stream: err=%v, want %q in:\n%s", format, env, err, want, out)
			}
		}
	}
	if out, err := run("", "cat a.csv | "+bin+" from csv | "+bin+" to csv"); err != nil || out != "t,x\n1,2\n3,4\n" {
		t.Errorf("CSV on stdin: %v %q", err, out)
	}
	if out, err := run("", "printf 't\\tx\\n1\\t2\\n' | "+bin+" from tsv | "+bin+" to csv"); err != nil || out != "t,x\n1,2\n" {
		t.Errorf("TSV on stdin: %v %q", err, out)
	}
}

// TestNoSchemaHeaderAdvice: a <( … ) that writes no _schema line ended in
// a `to` stage (or failed). join's advice, `<(ssql from jsonl /dev/fd/63)`,
// suits a headerless .jsonl file, not a substitution: the FAQ's model
// followed it by adding a `from csv` inside the <( … ) (2026-12-08). The
// substitution is now told to end before its `to`; a file keeps its advice.
func TestNoSchemaHeaderAdvice(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.csv"), []byte("k,x\n1,2\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "plain.jsonl"), []byte("{\"k\":1,\"y\":3}\n"), 0o644)
	for _, c := range []struct{ pipe, want string }{
		{"B from a.csv | B join <(B from a.csv | B to jsonl) -using k", "End the <( … ) at the stage before the `to`"},
		{"B from a.csv | B union -file <(B from a.csv | B to jsonl)", "End the <( … ) at the stage before the `to`"},
		{"B from a.csv | B join plain.jsonl -using k", "<(ssql from jsonl plain.jsonl)"},
	} {
		cmd := exec.Command("bash", "-c", "set -o pipefail; "+strings.ReplaceAll(c.pipe, "B ", bin+" "))
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), c.want) {
			t.Errorf("%s: err=%v, want %q in:\n%s", c.pipe, err, c.want, out)
		}
	}
}
