package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// exprFlagStages is, for every flag whose argument -spec-json marks as an
// expression, a stage reading a missing field (bad) and the same stage
// reading the input's own (good), over name,dept,wage. A fold's INIT must
// make an object, so the stages are written, not generated; the coverage
// check below fails on an expression flag the table lacks.
var exprFlagStages = map[string]struct{ bad, good string }{
	"update -set-expr":      {`update -set-expr d 'nope * 2'`, `update -set-expr d 'wage * 2'`},
	"update -if-expr":       {`update -if-expr 'nope > 1' -set d 1`, `update -if-expr 'wage > 120' -set d 1`},
	"where -if-expr":        {`where -if-expr 'nope > 1'`, `where -if-expr 'wage > 120'`},
	"group-by -expr":        {`group-by dept -expr 'sum(nope) / count()' t`, `group-by dept -expr 'sum(wage) / count()' t`},
	"group-by -stream-expr": {`group-by dept -stream-expr '{s:0}' '{s: s + nope}' 's' t`, `group-by dept -stream-expr '{s:0}' '{s: s + wage}' 's' t`},
	"window -stream-expr":   {`window -order wage -stream-expr '{s:0}' '{s: s + nope}' 's' t`, `window -order wage -stream-expr '{s:0}' '{s: s + wage}' 's' t`},
}

// TestSchemaModeRejectsUnknownExprFields is TestSchemaModeRejectsUnknownFields
// for expressions: an expression naming a missing field is refused by exec
// over rows and by schema mode over the header alone, which is what the
// FAQ checks a visitor's columns with (DFC169 §12.23). The field check ran
// at the first record only, so until 2026-11-29 schema mode accepted it.
// The good stage passes both, so the check refuses nothing exec accepts.
// (Exec over a header-only CSV is not a lane: its source writes no header
// when there are no rows, so no stage after it has one to check; TODO.)
func TestSchemaModeRejectsUnknownExprFields(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	rows := filepath.Join(dir, "rows.csv")
	header := filepath.Join(dir, "header.csv")
	if err := os.WriteFile(rows, []byte("name,dept,wage\nann,cs,100\nbob,cs,150\ncat,maths,300\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(header, []byte("name,dept,wage\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Coverage: every expression flag the CLI describes has stages.
	out, err := exec.Command(bin, "-spec-json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Subcommands map[string]struct {
			Flags []struct {
				Names []string `json:"names"`
				Args  []struct {
					Expression bool `json:"expression"`
				} `json:"args"`
			} `json:"flags"`
		} `json:"subcommands"`
	}
	if err := json.Unmarshal(out, &spec); err != nil {
		t.Fatal(err)
	}
	var described []string
	for cmd, sub := range spec.Subcommands {
		for _, f := range sub.Flags {
			for _, a := range f.Args {
				if a.Expression {
					described = append(described, cmd+" "+f.Names[0])
					break
				}
			}
		}
	}
	sort.Strings(described)
	if len(described) == 0 {
		t.Fatal("-spec-json marks no argument as an expression: the coverage check would pass on nothing")
	}
	for _, d := range described {
		if _, ok := exprFlagStages[d]; !ok {
			t.Errorf("%s takes an expression and has no stages in exprFlagStages: add a bad and a good one", d)
		}
	}

	run := func(file, stage string, schema bool) error {
		pipeline := bin + " from " + file + " | " + bin + " " + stage
		var env []string
		if schema {
			pipeline += " | " + bin + " generate schema"
			env = []string{"SSQL_MODE=schema"}
		}
		_, err := schemaFieldRun(pipeline, append(env, "TZ=UTC"))
		return err
	}
	for _, name := range described {
		st, ok := exprFlagStages[name]
		if !ok {
			continue
		}
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			t.Parallel()
			for _, lane := range []struct {
				what   string
				file   string
				schema bool
			}{
				{"exec over rows", rows, false},
				{"schema mode", header, true},
			} {
				if err := run(lane.file, st.bad, lane.schema); err == nil || !strings.Contains(err.Error(), "nope") {
					t.Errorf("%s accepts a missing field: %v\n  stage: %s", lane.what, err, st.bad)
				}
				if err := run(lane.file, st.good, lane.schema); err != nil {
					t.Errorf("%s refuses a field the input has: %v\n  stage: %s", lane.what, err, st.good)
				}
			}
		})
	}
}
