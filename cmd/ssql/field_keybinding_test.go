package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestFieldKeybinding exercises the `bind -x` field-completion function.
// It sets READLINE_LINE/READLINE_POINT and calls the function directly —
// valid because READLINE_LINE is a plain variable the function reads, and
// real bash populates it with the entire line (pty-verified), which is
// exactly what we set here. (Contrast with COMP_LINE, which bash scopes to
// the current command — the reason Tab completion can't work.)
func TestFieldKeybinding(t *testing.T) {
	bin := buildSSQLForTypedTest(t)
	dir := t.TempDir()
	csv := filepath.Join(dir, "a.csv")
	if err := os.WriteFile(csv, []byte("name,dept,salary\nA,x,1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(binDir, "ssql")); err != nil {
		t.Fatal(err)
	}

	run := func(line string) string {
		script := fmt.Sprintf(`
export PATH=%q:$PATH
eval "$(ssql -field-keybinding)" 2>/dev/null
READLINE_LINE=%q
READLINE_POINT=${#READLINE_LINE}
_ssql_complete_field >/dev/null 2>&1
printf '%%s' "$READLINE_LINE"
`, binDir, line)
		out, err := exec.Command("bash", "-c", script).Output()
		if err != nil {
			t.Fatalf("run %q: %v", line, err)
		}
		return string(out)
	}

	base := "ssql from csv " + csv
	cases := []struct{ in, want string }{
		// unique prefix → complete + trailing space
		{base + " | ssql group-by d", base + " | ssql group-by dept "},
		{base + " | ssql group-by sa", base + " | ssql group-by salary "},
		// rename upstream is honoured — offers the new name
		{base + " | ssql rename -as name person | ssql group-by p",
			base + " | ssql rename -as name person | ssql group-by person "},
		// ambiguous (name/dept/salary, no common prefix) → line unchanged (lists instead)
		{base + " | ssql group-by ", base + " | ssql group-by "},
		// no upstream pipe → no-op
		{"ssql group-by ", "ssql group-by "},
	}
	// VALUE phase: at a value slot Ctrl-X f completes actual values from
	// the pipeline's source file (no AUTOCLI_CACHE_FILE tab-dance).
	friends := filepath.Join(dir, "friends.csv")
	if err := os.WriteFile(friends,
		[]byte("name,age,school\nPeter Allworth,46,Knox\nJames Dunn,46,Knox\nRoss Cartlidge,45,SSBHS\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fbase := "ssql from csv " + friends
	cases = append(cases,
		// unique value → complete + trailing space
		struct{ in, want string }{base + " | ssql where -if dept eq ", base + " | ssql where -if dept eq x "},
		// unique value with partial typed
		struct{ in, want string }{fbase + " | ssql where -if school eq SS", fbase + " | ssql where -if school eq SSBHS "},
		// unique SPACED value: partial replaced by the single-quoted value
		struct{ in, want string }{fbase + " | ssql where -if name eq Pet", fbase + " | ssql where -if name eq 'Peter Allworth' "},
		// ambiguous values, no common prefix → line unchanged (lists instead)
		struct{ in, want string }{fbase + " | ssql where -if name eq ", fbase + " | ssql where -if name eq "},
		// field slot still does FIELD completion, not values
		struct{ in, want string }{fbase + " | ssql where -if sc", fbase + " | ssql where -if school "},
		// Tab-inserted placeholders are deleted and completed for real —
		// the VALUE token must be cleaned whole (it ends with the field
		// token; wrong ordering would leave "Values-" behind).
		struct{ in, want string }{base + " | ssql where -if dept eq Values-Use-Ctrl-X-f ", base + " | ssql where -if dept eq x "},
		struct{ in, want string }{base + " | ssql group-by Use-Ctrl-X-f ", base + " | ssql group-by "},
	)
	// Nested data (DFC144 Level 2): Ctrl-X f names paths to depth
	// (addr.geo.lat, not just addr.geo), samples values through the
	// path walk, and single-quotes a value the shell would mangle (a
	// JSON list's brackets and quotes, an apostrophe) — not only a
	// spaced one.
	nested := filepath.Join(dir, "n.json")
	if err := os.WriteFile(nested, []byte(`[{"id":1,"name":"ann","addr":{"city":"NYC","geo":{"lat":40.7}},"tags":["go","rust"],"note":"it's"},
{"id":2,"name":"bob","addr":{"city":"SF","geo":{"lat":37.7}},"tags":["go","rust"],"note":"it's"}]`), 0o644); err != nil {
		t.Fatal(err)
	}
	nbase := "ssql from json " + nested
	cases = append(cases,
		struct{ in, want string }{nbase + " | ssql where -if addr.c", nbase + " | ssql where -if addr.city "},
		struct{ in, want string }{nbase + " | ssql where -if addr.g", nbase + " | ssql where -if addr.geo"}, // addr.geo / addr.geo.lat: common prefix
		struct{ in, want string }{nbase + " | ssql sort addr.geo.l", nbase + " | ssql sort addr.geo.lat "},
		struct{ in, want string }{nbase + " | ssql where -if addr.city eq N", nbase + " | ssql where -if addr.city eq NYC "},
		struct{ in, want string }{nbase + " | ssql where -if tags eq ", nbase + ` | ssql where -if tags eq '["go","rust"]' `},
		struct{ in, want string }{nbase + " | ssql where -if note eq ", nbase + ` | ssql where -if note eq 'it'\''s' `},
	)
	// Values of a column an upstream stage makes or narrows come from
	// the upstream's own output, not from the last file it names (Ross,
	// 2026-11-02: `… | ssql join kind.csv -on a_kind kind -as kind_name
	// a_kind_name … | ssql where -if a_kind_name eq ^O` listed field names,
	// because relationship.csv, the last file, has no such column).
	edges := filepath.Join(dir, "edges.csv")
	if err := os.WriteFile(edges, []byte("src,dst\nAAA,B\nAAA,C\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kinds := filepath.Join(dir, "kinds.csv")
	if err := os.WriteFile(kinds, []byte("k,kname\nx,Xray\ny,Yankee\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases = append(cases,
		struct{ in, want string }{base + " | ssql join " + kinds + " -on dept k -as kname kn | ssql where -if kn eq ",
			base + " | ssql join " + kinds + " -on dept k -as kname kn | ssql where -if kn eq Xray "},
		struct{ in, want string }{base + " | ssql update -set tag hi | ssql where -if tag eq ",
			base + " | ssql update -set tag hi | ssql where -if tag eq hi "},
		// the upstream narrows the values: one name left, not three
		struct{ in, want string }{fbase + " | ssql where -if school eq SSBHS | ssql where -if name eq ",
			fbase + " | ssql where -if school eq SSBHS | ssql where -if name eq 'Ross Cartlidge' "},
		// traverse -start is a value of the field -from names, read from
		// the edges upstream (DFC161 §11): AAA is the one src value.
		struct{ in, want string }{"ssql from csv " + edges + " | ssql traverse -from src -to dst -start ",
			"ssql from csv " + edges + " | ssql traverse -from src -to dst -start AAA "},
		// No values (here the source is missing) means no suggestions,
		// never the field names: at a value slot a name is a wrong answer
		// that looks like the bug above (Ross, 2026-11-02, run from the
		// wrong directory). `include` names its field without reading,
		// so a field fallback would complete `d` to `dept`.
		struct{ in, want string }{"ssql from csv " + filepath.Join(dir, "missing.csv") + " | ssql include dept | ssql where -if dept eq d",
			"ssql from csv " + filepath.Join(dir, "missing.csv") + " | ssql include dept | ssql where -if dept eq d"},
	)
	for _, c := range cases {
		if got := run(c.in); got != c.want {
			t.Errorf("in=%q\n got=%q\nwant=%q", c.in, got, c.want)
		}
	}
	// An upstream that writes is never run by a keypress: `tee` falls back
	// to sampling the source file, and its file is not created.
	teeOut := filepath.Join(dir, "tee_must_not_exist.jsonl")
	teeLine := base + " | ssql tee " + teeOut + " | ssql where -if dept eq "
	if got, want := run(teeLine), teeLine+"x "; got != want {
		t.Errorf("tee upstream:\n got=%q\nwant=%q", got, want)
	}
	if _, err := os.Stat(teeOut); err == nil {
		t.Errorf("Ctrl-X f ran an upstream tee: %s was written", teeOut)
	}

	// Regression (user-found): tab-completing a filename exports
	// AUTOCLI_CACHE_FILE into the shell, which blinded the value-slot
	// detector (the plain -complete probe returned values instead of the
	// <VALUE> marker). The probe now clears the cache. Exporting a cache
	// for the WRONG file also pins that the pipeline-derived source wins
	// over a stale cache.
	runWithCache := func(line, cacheFile string) string {
		script := fmt.Sprintf(`
export PATH=%q:$PATH
export AUTOCLI_CACHE_FILE=%q
eval "$(ssql -field-keybinding)" 2>/dev/null
READLINE_LINE=%q
READLINE_POINT=${#READLINE_LINE}
_ssql_complete_field >/dev/null 2>&1
printf '%%s' "$READLINE_LINE"
`, binDir, cacheFile, line)
		out, err := exec.Command("bash", "-c", script).Output()
		if err != nil {
			t.Fatalf("runWithCache %q: %v", line, err)
		}
		return string(out)
	}
	in := base + " | ssql where -if dept eq "
	want := base + " | ssql where -if dept eq x "
	if got := runWithCache(in, csv); got != want { // matching cache
		t.Errorf("cache=own file:\n got=%q\nwant=%q", got, want)
	}
	if got := runWithCache(in, friends); got != want { // STALE cache
		t.Errorf("cache=stale (friends.csv):\n got=%q\nwant=%q", got, want)
	}
}

// TestFieldKeybindingEmitted confirms `-field-keybinding` emits the
// function and the bind.
func TestFieldKeybindingEmitted(t *testing.T) {
	bin := buildSSQLForTypedTest(t)
	out, err := exec.Command(bin, "-field-keybinding").Output()
	if err != nil {
		t.Fatalf("-field-keybinding: %v", err)
	}
	for _, want := range []string{"_ssql_complete_field", "READLINE_LINE", "_ssql_key field", "command ssql -keypress",
		`bind -m emacs -x '"\C-xf": _ssql_complete_field'`,
		`bind -m vi-insert -x '"\C-xf": _ssql_complete_field'`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("keybinding script missing %q", want)
		}
	}
}
