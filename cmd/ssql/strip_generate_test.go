package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// TestStripGenerateFlag: the recorded command line loses the -generate flag
// and nothing spelled like it. A flag's argument spelled -generate was
// dropped until 2026-12-20 (TODO triage item 4: `where -if name eq
// -generate` became `where -if name eq`, which generate ssql printed and
// generate sql refused); an -arg VALUE was dropped until DFC134 §5.2.
func TestStripGenerateFlag(t *testing.T) {
	lib.SetFlagRemover(buildRootCommand().WithoutFlag)
	cases := []struct{ in, want string }{
		{"where -if name eq -generate", "where -if name eq -generate"},
		{"where -if name eq -g -generate", "where -if name eq -g"},
		{"where -g -if name eq x", "where -if name eq x"},
		{"exclude -arg -generate", "exclude -arg -generate"},
		{"exclude -arg -g -generate", "exclude -arg -g"},
		{"exclude -arg -arg -generate", "exclude -arg -arg"},
		{"from csv f.csv -columns -generate -generate", "from csv f.csv -columns -generate"},
		{"update -set note -g -generate", "update -set note -g"},
		{"sort -arg -desc -generate", "sort -arg -desc"},
	}
	for _, c := range cases {
		if got := lib.StripGenerateFlag(strings.Fields(c.in)); !slices.Equal(got, strings.Fields(c.want)) {
			t.Errorf("StripGenerateFlag(%q) = %q, want %q", c.in, strings.Join(got, " "), c.want)
		}
	}
}
