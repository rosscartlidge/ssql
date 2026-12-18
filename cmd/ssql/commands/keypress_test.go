package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// The -keypress protocol's decisions, tested here instead of only through
// a pty (DFC176): the pty tests still drive the bash glue end to end.

func keypressFor(line string) *keypress {
	return &keypress{root: testCursorTree, line: line, point: utf8.RuneCountInString(line)}
}

// keypressCSV writes a small CSV whose names include one a shell would
// split, and returns its path.
func keypressCSV(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "people.csv")
	if err := os.WriteFile(p, []byte("name,dept,salary\nAnn Lee,eng,1\nAnn Ma,eng,2\nBob,ops,3\nLee Ann,ops,4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func varOf(r keypressReply, name string) string {
	for _, v := range r.vars {
		if v[0] == name {
			return v[1]
		}
	}
	return ""
}

func TestKeypressFieldPhaseAsksTheShell(t *testing.T) {
	r := keypressFor("ssql from csv x.csv | ssql group-by de").field()
	if r.set || r.how != "" {
		t.Errorf("first step should only ask for the schema, got %+v", r)
	}
	if got := varOf(r, "_ssql_src"); got != "ssql from csv x.csv" {
		t.Errorf("_ssql_src = %q, want the upstream", got)
	}
	for _, want := range []string{"SSQL_MODE=schema", `eval "$_ssql_src"`, "generate schema"} {
		if !strings.Contains(r.run, want) {
			t.Errorf("_ssql_run %q lacks %q", r.run, want)
		}
	}
	// The first stage has no upstream: nothing to do.
	if r := keypressFor("ssql from csv x.csv -").field(); r.run != "" || r.set {
		t.Errorf("first stage: want nothing, got %+v", r)
	}
}

func TestKeypressFieldNames(t *testing.T) {
	cont := func(line, names string) keypressReply {
		k := keypressFor(line)
		k.cont, k.out = true, names
		return k.field()
	}
	line := "ssql from csv x.csv | ssql group-by de"
	if r := cont(line, "name\ndept\nsalary"); !r.set || r.line != line+"pt " || r.point != utf8.RuneCountInString(line)+3 {
		t.Errorf("unique match: got %+v", r)
	}
	line = "ssql from csv x.csv | ssql group-by "
	r := cont(line, "a_kind\na_name\nz_kind")
	if r.set || r.how != "list" || r.show != "a_kind a_name z_kind" {
		t.Errorf("no common prefix beyond the partial: want only the list, got %+v", r)
	}
	r = cont(line+"a", "a_kind\na_name\nz_kind")
	if !r.set || r.line != line+"a_" || r.how != "list" || r.show != "a_kind a_name" {
		t.Errorf("common prefix: want it inserted and the two listed, got %+v", r)
	}
	if r := cont(line+"q", "a_kind\na_name"); r.set || r.how != "" {
		t.Errorf("no match: want nothing, got %+v", r)
	}
}

func TestKeypressStripsThePlaceholders(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"ssql from csv x.csv | ssql group-by " + FieldHintToken, "ssql from csv x.csv | ssql group-by "},
		{"ssql from csv x.csv | ssql group-by " + FieldHintToken + " ", "ssql from csv x.csv | ssql group-by "},
		// The value token ends with the field token: tested first, or
		// "Values-" would be left behind.
		{"ssql from csv x.csv | ssql where -if name eq " + ValueHintToken, "ssql from csv x.csv | ssql where -if name eq "},
		{"ssql from csv x.csv | ssql where -if name eq " + ValueHintToken + " ", "ssql from csv x.csv | ssql where -if name eq "},
	} {
		r := keypressFor(tc.line).field()
		if !r.set || r.line != tc.want || r.point != utf8.RuneCountInString(tc.want) {
			t.Errorf("%q: got line %q point %d, want %q", tc.line, r.line, r.point, tc.want)
		}
	}
	// Text after the cursor survives the cut.
	k := keypressFor("ssql from csv x.csv | ssql group-by " + FieldHintToken + " | ssql to table")
	k.point = utf8.RuneCountInString("ssql from csv x.csv | ssql group-by " + FieldHintToken)
	if r := k.field(); r.line != "ssql from csv x.csv | ssql group-by  | ssql to table" {
		t.Errorf("text after the cursor: got %q", r.line)
	}
}

func TestKeypressValues(t *testing.T) {
	csv := keypressCSV(t)
	base := "ssql from csv " + csv + " | ssql where -if name eq "
	// A unique value the shell would split replaces the partial, quoted.
	// (The word being typed is the text after the last space, as it was in
	// bash, so a partial never holds a space.)
	r := keypressFor(base + "Le").field()
	if want := base + "'Lee Ann' "; !r.set || r.line != want || r.point != utf8.RuneCountInString(want) {
		t.Errorf("quoted value: got %q (point %d), want %q", r.line, r.point, want)
	}
	// An opening quote typed by hand is tolerated.
	if r := keypressFor(base + "'Le").field(); r.line != base+"'Lee Ann' " {
		t.Errorf("value after a typed quote: got %q", r.line)
	}
	// A plain unique value is completed in place.
	if r := keypressFor(base + "B").field(); r.line != base+"Bob " {
		t.Errorf("plain value: got %q", r.line)
	}
	// A common prefix the shell would mangle is not inserted; the values are listed.
	r = keypressFor(base + "An").field()
	if r.set || r.how != "list" || r.show != "Ann Lee Ann Ma" {
		t.Errorf("prefix needing quotes: want only the list, got %+v", r)
	}
	// A value slot with no match offers nothing — never field names.
	if r := keypressFor(base + "Zed").field(); r.set || r.how != "" || r.run != "" {
		t.Errorf("no value: want nothing, got %+v", r)
	}
}

func TestKeypressOptimise(t *testing.T) {
	if r := keypressFor("echo hi").optimise(); r.run != "" || r.set {
		t.Errorf("a line without ssql: want nothing, got %+v", r)
	}
	line := "ssql from csv x.csv | ssql where -if a gt 1 | ssql where -if b gt 2"
	r := keypressFor(line).optimise()
	if varOf(r, "_ssql_src") != line || !strings.Contains(r.run, "SSQL_MODE=record") || !strings.Contains(r.run, "generate ssql -as-written") {
		t.Errorf("first step: got %+v", r)
	}
	k := keypressFor(line)
	k.cont, k.out = true, "ssql from csv x.csv | ssql where -if a gt 1 -if b gt 2"
	if r := k.optimise(); !r.set || r.line != k.out || r.point != utf8.RuneCountInString(k.out) {
		t.Errorf("rewrite: got %+v", r)
	}
	k.out = line
	if r := k.optimise(); r.set {
		t.Errorf("unchanged line: want nothing, got %+v", r)
	}
}

func TestKeypressHelpAndKeys(t *testing.T) {
	r := keypressFor("ssql group-by dept -sum").help()
	if r.how != "page" || !strings.Contains(r.show, "Sum") {
		t.Errorf("help at -sum: got %+v", r)
	}
	if r := keypressFor("echo hi").help(); r.how != "" {
		t.Errorf("help off an ssql stage: want nothing, got %+v", r)
	}
	if r := keypressFor("").keys(); r.how != "page" || r.show != KeyBindingsHelp() {
		t.Errorf("keys: want the KeyBindingsHelp page, got %+v", r)
	}
}

func TestKeypressGo(t *testing.T) {
	line := "cat x.csv | ssql from csv | ssql to table | less"
	r := keypressFor(line).goCode()
	if varOf(r, "_ssql_src") != "ssql from csv | ssql to table" || !strings.Contains(r.run, "SSQL_MODE=typed") {
		t.Errorf("first step: want the ssql stages only, got %+v", r)
	}
	k := keypressFor(line)
	k.cont, k.rc = true, 1
	k.errText = "ssql where: unknown operator badop\nreading code fragments: code generation failed\nassembling code fragments: no code fragments"
	r = k.goCode()
	if r.how != "page" || !strings.HasPrefix(r.show, "ssql: cannot generate Go for this pipeline") ||
		!strings.Contains(r.show, "badop") || strings.Contains(r.show, "code generation failed") {
		t.Errorf("failure: got %q", r.show)
	}
	k.rc, k.out, k.errText = 0, "package main", ""
	if r := k.goCode(); r.show != "package main" {
		t.Errorf("success: got %+v", r)
	}
	k.out = ""
	if r := k.goCode(); !strings.Contains(r.show, "is this a complete ssql pipeline") {
		t.Errorf("no output: got %q", r.show)
	}
}

func TestKeypressRunSplits(t *testing.T) {
	r := keypressFor("cat x.csv | ssql from csv | ssql to table | head -3").run()
	if varOf(r, "_ssql_prefix") != "cat x.csv |" || varOf(r, "_ssql_seg") != "ssql from csv | ssql to table" || varOf(r, "_ssql_suffix") != "| head -3" {
		t.Errorf("split: got %+v", r.vars)
	}
	r = keypressFor("ssql from csv x.csv | sort | ssql to table").run()
	if r.how != "page" || !strings.Contains(r.show, "cannot compile this line") || varOf(r, "_ssql_seg") != "" {
		t.Errorf("mixed pipeline: want a page and no split, got %+v", r)
	}
}

// TestKeypressEdit: a line without ssql stays as it is. Laying a pipeline
// out describes it by running ssql — in a unit test that is the test
// binary — so the rewrite itself is left to the editor key's own tests.
func TestKeypressEdit(t *testing.T) {
	if r := keypressFor("echo hi").edit(); r.set {
		t.Errorf("a line without ssql stays: got %+v", r)
	}
}

func TestCleanCodegenErr(t *testing.T) {
	if got := cleanCodegenErr("real one\nreading code fragments: code generation failed\nreal two"); got != "real one\nreal two" {
		t.Errorf("got %q", got)
	}
	if got := cleanCodegenErr("reading code fragments: code generation failed: x\nmore"); got != "more" {
		t.Errorf("got %q", got)
	}
	only := "assembling code fragments: no code fragments"
	if got := cleanCodegenErr(only); got != only {
		t.Errorf("everything filtered: want the first line, got %q", got)
	}
}

// TestKeypressReplyEvalsInBash: the reply is assignments bash reads back
// exactly — quotes, newlines, backslashes, dollars and UTF-8 intact, and
// nothing expanded.
func TestKeypressReplyEvalsInBash(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	tricky := "it's \"q\" $HOME `x` \\n\\\\ tab\there\nline two é ✓ \x01"
	r := keypressReply{}
	r.setLine(tricky, 7)
	r.page("a\nb")
	r.addVar("_ssql_src", tricky)
	r.run = `echo "$_ssql_src"`
	script := "eval \"$1\"; printf '%s|%s|%s|%s|%s' \"$_ssql_line\" \"$_ssql_point\" \"$_ssql_how\" \"$_ssql_src\" \"$_ssql_run\""
	out, err := exec.Command(bash, "--norc", "-c", script, "x", r.shell()).Output()
	if err != nil {
		t.Fatal(err)
	}
	want := tricky + "|7|page|" + tricky + "|" + `echo "$_ssql_src"`
	if string(out) != want {
		t.Errorf("bash read back\n%q\nwant\n%q", out, want)
	}
}

func TestHandleKeypressArgs(t *testing.T) {
	root := testCursorTree
	if _, errOut, code, ok := HandleKeypress([]string{"-keypress", "bogus", "0", "x"}, root, nil); !ok || code != 2 || !strings.Contains(errOut, "unknown action") {
		t.Errorf("unknown action: code %d %q", code, errOut)
	}
	if _, _, code, _ := HandleKeypress([]string{"-keypress", "keys", "x", "line"}, root, nil); code != 2 {
		t.Errorf("bad point: code %d", code)
	}
	if _, _, _, ok := HandleKeypress([]string{"-cursor-stage", "x"}, root, nil); ok {
		t.Error("another flag was taken as -keypress")
	}
	// A point past the end is clamped, not a panic.
	if out, _, code, _ := HandleKeypress([]string{"-keypress", "field", "999", "ssql from csv x.csv | ssql group-by "}, root, nil); code != 0 || !strings.Contains(out, "_ssql_run=") {
		t.Errorf("clamped point: code %d %q", code, out)
	}
	// -continue reads the run's stdout and stderr file.
	errf := filepath.Join(t.TempDir(), "err")
	os.WriteFile(errf, []byte("ssql where: bad thing\n"), 0o644)
	out, _, code, _ := HandleKeypress([]string{"-keypress", "go", "-continue", "1", errf, "0", "ssql from csv x.csv | ssql to table"}, root, strings.NewReader(""))
	if code != 0 || !strings.Contains(out, "bad thing") {
		t.Errorf("-continue: code %d %q", code, out)
	}
}
