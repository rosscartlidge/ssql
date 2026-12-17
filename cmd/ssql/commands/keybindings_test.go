package commands

import (
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// bindLineRe matches a readline action bind, e.g.
//
//	bind -m emacs -x '"\eg": _ssql_show_go'
//
// capturing the keymap, the key sequence and the bound bash function.
var bindLineRe = regexp.MustCompile(`bind -m ([\w-]+) -x '"([^"]+)": (\w+)'`)

// emittedScripts is every key-binding script ssql emits.
func emittedScripts() []string {
	return []string{FieldKeybindingScript, OptimiseKeybindingScript, CodeKeybindingScript, RunKeybindingScript, HelpKeybindingScript, EditKeybindingScript}
}

// TestKeyBindingsInSync is the anti-drift guard over the scripts as
// emitted. Every key bound must be a KeyBindings row's; every action row
// is bound to the same key in emacs, vi-insert and vi-command; and no
// ESC-prefixed key is bound in a vi keymap, where ESC leaves insert mode
// and ESC h is the cursor moving left (Ross, 2026-11-03, set -o vi).
func TestKeyBindingsInSync(t *testing.T) {
	bound := map[[3]string]bool{}
	for _, script := range emittedScripts() {
		for _, m := range bindLineRe.FindAllStringSubmatch(script, -1) {
			bound[[3]string{m[1], m[2], m[3]}] = true
		}
	}
	if len(bound) == 0 {
		t.Fatal("no bind lines matched in the emitted scripts — layout or regex changed")
	}
	want := map[[3]string]bool{}
	for _, kb := range KeyBindings {
		if kb.Edit {
			// The rewrite is bound on the hidden sequence in emacs and
			// vi-command only; TestEditKeyIsAMacro checks the macro.
			want[[3]string{"emacs", editRewriteSeq, kb.Fn}] = true
			want[[3]string{"vi-command", editRewriteSeq, kb.Fn}] = true
			continue
		}
		for _, m := range []string{"emacs", "vi-insert", "vi-command"} {
			want[[3]string{m, kb.Seq, kb.Fn}] = true
		}
	}
	for k := range bound {
		if !want[k] {
			t.Errorf("bound in an emitted script but not in KeyBindings: %s %q → %s — add it to commands/keybindings.go", k[0], k[1], k[2])
		}
		if k[0] != "emacs" && strings.HasPrefix(k[1], `\e`) {
			t.Errorf("%s binds the ESC-prefixed %q (%s): ESC leaves insert mode in vi, so ESC+key must stay vi editing", k[0], k[1], k[2])
		}
	}
	for k := range want {
		if !bound[k] {
			t.Errorf("KeyBindings wants %s %q → %s but no emitted script binds it", k[0], k[1], k[2])
		}
	}
}

// TestActionKeysAreCtrlX pins the family to one rule, Ctrl-X and a
// letter, the same in every keymap (Ross, 2026-12-15): Alt keys work only
// in emacs mode, and only where the terminal sends Option as Meta, and
// Ctrl-O and Ctrl-T took bash's operate-and-get-next and transpose-chars.
func TestActionKeysAreCtrlX(t *testing.T) {
	want := map[string]string{
		"_ssql_complete_field":    `\C-xf`,
		"_ssql_optimise_pipeline": `\C-xo`,
		"_ssql_help_at":           `\C-xh`,
		"_ssql_help_keys":         `\C-x?`,
		"_ssql_show_go":           `\C-xg`,
		"_ssql_typed_run":         `\C-xr`,
	}
	got := map[string]string{}
	for _, kb := range KeyBindings {
		if kb.Edit {
			continue
		}
		if got[kb.Fn] != "" {
			t.Errorf("%s has two keys, %q and %q", kb.Fn, got[kb.Fn], kb.Seq)
		}
		got[kb.Fn] = kb.Seq
	}
	for fn, seq := range want {
		if got[fn] != seq {
			t.Errorf("%s is on %q, want %q", fn, got[fn], seq)
		}
	}
	for fn, seq := range got {
		if want[fn] == "" {
			t.Errorf("%s (%q) is not in this test's table", fn, seq)
		}
	}
}

// TestRetiredKeysAreGivenBack: re-sourcing the scripts in a shell that
// sourced an older one gives back each retired key still bound to ssql's
// function, with bash's default where it has one (Ctrl-O, Ctrl-T), and
// binds none of them.
func TestRetiredKeysAreGivenBack(t *testing.T) {
	all := strings.Join(emittedScripts(), "\n")
	for _, r := range retiredKeys {
		for _, m := range []string{"emacs", "vi-insert", "vi-command"} {
			guard := `bind -m ` + m + ` -X 2>/dev/null | grep -F '"` + r.Seq + `"' | grep -qwF '` + r.Fn + `'`
			if !strings.Contains(all, guard) {
				t.Errorf("no script gives back %s %q (%s); want a line with %s", m, r.Seq, r.Fn, guard)
			}
			if d := r.Default[m]; d != "" && !strings.Contains(all, `bind -m `+m+` '"`+r.Seq+`": `+d+`'`) {
				t.Errorf("%s %q is not given back its default %s", m, r.Seq, d)
			}
		}
	}
	for _, m := range bindLineRe.FindAllStringSubmatch(all, -1) {
		for _, r := range retiredKeys {
			if m[2] == r.Seq {
				t.Errorf("%s binds the retired %q to %s", m[1], m[2], m[3])
			}
		}
	}
}

// TestKeyBindingsHelpListsAll confirms the generated cheat-sheet lists every
// binding (key label + description).
func TestKeyBindingsHelpListsAll(t *testing.T) {
	help := KeyBindingsHelp()
	for _, kb := range KeyBindings {
		if !strings.Contains(help, kb.Key) {
			t.Errorf("cheat-sheet missing key %q", kb.Key)
		}
		if !strings.Contains(help, kb.Desc) {
			t.Errorf("cheat-sheet missing description for %q", kb.Key)
		}
	}
}

// TestHelpKeybindingEmbedsCheatSheet ties Ctrl-X ? to the table: the help
// script asks -keypress keys, whose page is exactly the generated
// cheat-sheet.
func TestHelpKeybindingEmbedsCheatSheet(t *testing.T) {
	if !strings.Contains(HelpKeybindingScript, "_ssql_help_keys() { _ssql_key keys; }") {
		t.Error("HelpKeybindingScript's Ctrl-X ? does not ask -keypress keys")
	}
	if r := keypressFor("").keys(); r.show != KeyBindingsHelp() {
		t.Error("-keypress keys is not KeyBindingsHelp() — generation is broken")
	}
}

// TestEditKeyIsAMacro: an Edit row's key is bound, in emacs and in vi
// command mode only, to the macro of its rewrite and bash's own editor
// command — a bind -x alone would rewrite the line and never open the
// editor, and v bound in vi-insert would stop the letter v being typed.
func TestEditKeyIsAMacro(t *testing.T) {
	n := 0
	for _, kb := range KeyBindings {
		if !kb.Edit {
			continue
		}
		n++
		for _, want := range []string{
			`bind -m emacs '"` + editOpenSeq + `": edit-and-execute-command'`,
			`bind -m emacs '"` + kb.Seq + `": "` + editRewriteSeq + editOpenSeq + `"'`,
			`bind -m vi-command '"` + editOpenSeq + `": vi-edit-and-execute-command'`,
			`bind -m vi-command '"` + kb.ViSeq + `": "` + editRewriteSeq + editOpenSeq + `"'`,
		} {
			if !strings.Contains(EditKeybindingScript, want) {
				t.Errorf("EditKeybindingScript lacks %s", want)
			}
		}
		if strings.Contains(EditKeybindingScript, "vi-insert") {
			t.Errorf("an editor key is bound in vi-insert, where %q is text", kb.ViSeq)
		}
	}
	if n == 0 {
		t.Fatal("no Edit row in KeyBindings")
	}
}

// TestRetiredKeysGivenBackInEveryBindFormat runs the give-back lines
// against a fake bind that lists -x bindings the way bash 5.2 does
// ("\eh": "fn") and the way bash 5.3 does (key and command separated by
// whitespace — its CHANGES, 5.3-alpha 3.aa/3.bb). Matching only the 5.2
// form left a re-sourced bash 5.3 holding the old keys (the first macOS
// CI run, Homebrew's bash 5.3, 2026-12-16).
func TestRetiredKeysGivenBackInEveryBindFormat(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	const fake = `bind() { case " $* " in *" -X "*) printf '%s\n' "$FAKE_X";; *" -r "*) echo "REMOVED $*";; esac; }`
	for _, format := range []string{`"\eh": "_ssql_help_at"`, `"\eh" "_ssql_help_at"`} {
		cmd := exec.Command(bash, "--norc", "-c", fake+"\n"+KeyBindLines("_ssql_help_at"))
		cmd.Env = append(os.Environ(), "FAKE_X="+format)
		out, _ := cmd.CombinedOutput()
		for _, m := range keymaps {
			if want := `REMOVED -m ` + m + ` -r \eh`; !strings.Contains(string(out), want) {
				t.Errorf("bind -X listing %s: %s was not given back:\n%s", format, m, out)
			}
		}
	}
	// A key bound to something else is left alone.
	cmd := exec.Command(bash, "--norc", "-c", fake+"\n"+KeyBindLines("_ssql_help_at"))
	cmd.Env = append(os.Environ(), `FAKE_X="\eh" "my_own_widget"`)
	if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), `-r \eh`) {
		t.Errorf("a user's own Esc h binding was removed:\n%s", out)
	}
}
