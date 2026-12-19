package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSchemaModePipeline runs real SSQL_MODE=schema subprocesses end to
// end: a source emits a schema header, transforms rewrite it, and
// `generate schema` prints the field list — the engine behind the bash
// completion shim.
func TestSchemaModePipeline(t *testing.T) {
	bin := buildSSQLForTypedTest(t)
	dir := t.TempDir()
	csv := filepath.Join(dir, "people.csv")
	if err := os.WriteFile(csv, []byte("name,dept,salary\nAlice,eng,100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// from tsv auto-detects the delimiter (first non-identifier header
	// byte); schema mode must use the SAME rule — it used to hard-split
	// on tab, so a pipe-delimited file completed one bogus
	// "name|age|dept" field.
	tabTSV := filepath.Join(dir, "tab.tsv")
	if err := os.WriteFile(tabTSV, []byte("name\tage\tdept\nAlice\t30\tEng\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pipeTSV := filepath.Join(dir, "pipe.tsv")
	if err := os.WriteFile(pipeTSV, []byte("name|age|dept\nAlice|30|Eng\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name     string
		pipeline string
		want     []string
	}{
		{"source", "from csv " + csv, []string{"name", "dept", "salary"}},
		{"rename", "from csv " + csv + " | " + bin + " rename -as name person", []string{"person", "dept", "salary"}},
		{"exclude", "from csv " + csv + " | " + bin + " exclude salary", []string{"name", "dept"}},
		{"group-by", "from csv " + csv + " | " + bin + " group-by dept -count n", []string{"dept", "n"}},
		// pivot's columns come from its data: no header, "unknown", which
		// the next stage passes on rather than refusing every field it
		// names. The case was `pivot dept salary` until 2026-11-15, a
		// grammar error the runner's missing pipefail turned into the
		// expected nil (DFC170 §2.2).
		{"pivot undeterminable", "from csv " + csv + " | " + bin + " pivot -row dept -col name -val salary", nil},
		{"after pivot, still undetermined", "from csv " + csv + " | " + bin + " pivot -row dept -col name -val salary | " + bin + " where -if x eq 1 | " + bin + " include x", nil},
		{"group-by rollup", "from csv " + csv + " | " + bin + " group-by name dept -count n -rollup",
			[]string{"name", "dept", "n", "name_n", "name_dept_n"}},
		{"group-by cube", "from csv " + csv + " | " + bin + " group-by name dept -count n -cube",
			[]string{"name", "dept", "n", "name_n", "dept_n", "name_dept_n"}},
		// The stages after -- run in a child per file; in schema mode the
		// children wrote headers the row merge dropped, and the stage wrote
		// no schema at all until 2026-11-15 (DFC170 §2.4).
		{"multi-file pushdown", "from csv " + csv + " " + csv + " -- group-by dept -count n", []string{"dept", "n"}},
		{"multi-file", "from csv " + csv + " " + csv, []string{"name", "dept", "salary"}},
		// A signal command computes on a zero signal in schema mode and
		// answers with exec's header; it refused ("no signal data
		// found") until 2026-11-15 (DFC170 §2.4).
		{"fft", "from csv " + csv + " | " + bin + " fft -field salary -phase", []string{"index", "frequency", "magnitude", "phase"}},
		{"fft then ifft", "from csv " + csv + " | " + bin + " fft -field salary -phase | " + bin + " ifft -magnitude magnitude -phase phase", []string{"index", "signal"}},
		{"convolve", "from csv " + csv + " | " + bin + " convolve -field salary -auto", []string{"index", "salary_autoconv"}},
		{"correlate", "from csv " + csv + " | " + bin + " correlate -field salary -auto", []string{"index", "lag", "correlation"}},
		{"spectrogram", "from csv " + csv + " | " + bin + " spectrogram -field salary", []string{"time_index", "time", "frequency", "magnitude"}},
		{"tsv tab", "from tsv " + tabTSV, []string{"name", "age", "dept"}},
		{"tsv pipe-delimited", "from tsv " + pipeTSV, []string{"name", "age", "dept"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			script := "set -o pipefail; (export SSQL_MODE=schema; " + bin + " " + c.pipeline + ") | " + bin + " generate schema"
			out, err := exec.Command("bash", "-c", script).Output()
			if err != nil {
				t.Fatalf("pipeline failed: %v", err)
			}
			var got []string
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if line != "" {
					got = append(got, line)
				}
			}
			if !equalStrings(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Schema mode carries TYPES from a delimited source (a sampled read with
// the source's own config, so -type holds) through the rules: a
// surviving field keeps its type, rename moves it, a created field is
// "any". `generate schema -data` puts the list on the wire as
// (field, type) records, so it can flow into any sink.
func TestSchemaModeTypesAndData(t *testing.T) {
	bin := buildSSQLForTypedTest(t)
	dir := t.TempDir()
	csv := filepath.Join(dir, "people.csv")
	if err := os.WriteFile(csv, []byte("name,dept,salary,rate,hired\nAlice,eng,100,1.5,2026-01-05T09:00:00Z\nBob,ops,90,2,2026-02-01T09:00:00Z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Nested sources: the paths inside an object follow its field, to
	// depth, from a JSON array file and from a JSONL file whose header
	// already types the field json (the latter listed none until
	// 2026-10-09).
	nestedJSON := filepath.Join(dir, "n.json")
	if err := os.WriteFile(nestedJSON, []byte(`[{"id":1,"addr":{"city":"NYC","geo":{"lat":40.7}},"tags":["go"]}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedJSONL := filepath.Join(dir, "n.jsonl")
	if err := os.WriteFile(nestedJSONL, []byte(`{"_schema":{"fields":["id","addr","tags"],"types":{"id":"int","addr":"json","tags":"json"}}}
{"id":1,"addr":{"city":"NYC","geo":{"lat":40.7}},"tags":["go"]}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedWant := "field,type\nid,int\naddr,json\ntags,json\naddr.city,string\naddr.geo,json\naddr.geo.lat,float\n"
	// DFC146: a sidecar typing every column makes schema mode sample-free.
	// The package declares types the data contradicts (amount is text,
	// id a float); a sampled read would say int/int, so the output proves
	// no row was read.
	sidecarDir := filepath.Join(dir, "sc")
	os.MkdirAll(sidecarDir, 0o755)
	sidecarCSV := filepath.Join(sidecarDir, "s.csv")
	if err := os.WriteFile(sidecarCSV, []byte("id,amount\n1,10\n2,20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sidecarDir, "datapackage.json"), []byte(`{"resources":[{"path":"s.csv","schema":{"fields":[{"name":"id","type":"number"},{"name":"amount","type":"string"}]}}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name     string
		pipeline string
		want     string
	}{
		{"source types", "ssql from csv " + csv, "field,type\nname,string\ndept,string\nsalary,int\nrate,float\nhired,string\n"},
		{"nested paths from a json array", "ssql from json " + nestedJSON, // an array file's columns keep the object's key order (sorted until 2026-10-14)
			"field,type\nid,int\naddr,json\ntags,json\naddr.city,string\naddr.geo,json\naddr.geo.lat,float\n"},
		{"nested paths from a headed jsonl", "ssql from jsonl " + nestedJSONL, nestedWant},
		{"nested paths survive a stage", "ssql from jsonl " + nestedJSONL + " | ssql where -if addr.geo.lat gt 1", nestedWant},
		{"sidecar types without a sample", "ssql from csv " + sidecarCSV, "field,type\nid,float\namount,string\n"},
		{"sidecar under the user's -type", "ssql from csv " + sidecarCSV + " -type id int", "field,type\nid,int\namount,string\n"},
		{"-no-sidecar samples", "ssql from csv " + sidecarCSV + " -no-sidecar", "field,type\nid,int\namount,int\n"},
		{"bare from reads the sidecar", "ssql from " + sidecarCSV, "field,type\nid,float\namount,string\n"},
		{"-type holds", "ssql from csv " + csv + " -type hired time | ssql include name hired", "field,type\nname,string\nhired,time\n"},
		{"rename moves the type; aggregates from the registry", "ssql from csv " + csv + " | ssql rename -as salary pay | ssql group-by dept -count n -sum pay total -min pay lo -max rate hi -first name who -expr 'max(pay)' e", "field,type\ndept,string\nn,int\ntotal,int128\nlo,int\nhi,float\nwho,string\ne,any\n"}, // -sum of an int column is an int128 (DFC155 C),
		{"cast retypes", "ssql from csv " + csv + " | ssql cast -type salary float -type hired time | ssql include salary hired", "field,type\nsalary,float\nhired,time\n"},
		{"rollup copies carry the base type", "ssql from csv " + csv + " | ssql group-by dept name -count n -rollup", "field,type\ndept,string\nname,string\nn,int\ndept_n,int\ndept_name_n,int\n"},
		{"through a sink", "ssql from csv " + csv + " | ssql exclude rate | ssql to table", "field,type\nname,string\ndept,string\nsalary,int\nhired,string\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			script := bin + " generate schema -pipeline " + shellQuoteForTest(strings.ReplaceAll(c.pipeline, "ssql ", bin+" ")) + " -data | " + bin + " to csv"
			out, err := exec.Command("bash", "-c", script).CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v\n%s", script, err, out)
			}
			if string(out) != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", out, c.want)
			}
		})
	}
}

func shellQuoteForTest(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// TestSchemaModeUndeterminedSideInput: a side input in a <( … ) whose
// columns schema mode cannot know (a pivot's come from the data) writes no
// header. The stage reading it cannot tell that from a stage that failed,
// so it refuses, but it said only "a stage inside it failed", wrong advice
// the FAQ pre-flight and Ctrl-X f passed on (TODO triage 2026-12-19, item 5).
func TestSchemaModeUndeterminedSideInput(t *testing.T) {
	bin := corpusBin(t)
	dir := t.TempDir()
	for name, body := range map[string]string{
		"l.csv": "k,w\n1,p\n",
		"r.csv": "k,v\n1,a\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pivot := `<(` + bin + ` from r.csv | ` + bin + ` pivot -row k -col v -val v)`
	for _, stage := range []string{
		"join " + pivot + " -on k k",
		"union -file " + pivot,
	} {
		out, err := joinPushdownRun(t, dir, "export SSQL_MODE=schema; "+bin+" from l.csv | "+bin+" "+stage)
		if err == nil || !strings.Contains(out, "depend on the data (pivot)") {
			t.Errorf("%s: want a refusal naming the pivot case, got err=%v:\n%s", stage, err, out)
		}
	}
}
