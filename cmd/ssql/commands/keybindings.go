package commands

import (
	"fmt"
	"strings"
)

// KeyBinding describes one member of the ssql readline action-key family.
// This table is the SINGLE SOURCE OF TRUTH: the emitters' `bind` lines
// (KeyBindLines) and the Ctrl-X ? cheat-sheet (KeyBindingsHelp, embedded
// in HelpKeybindingScript) are both generated from it, and
// keybindings_test.go checks every emitted script binds each row in each
// keymap — so the help can never silently drift from the actual bindings.
//
// Every action key is Ctrl-X and a character, the same in emacs,
// vi-insert and vi-command (Ross, 2026-12-15). Until then the family was
// Ctrl-O, Ctrl-T and four Alt keys: an Alt key sends ESC, which in vi
// leaves insert mode, so the Alt keys were emacs-only with a Ctrl-X twin
// for vi (2026-11-03); they also need the Mac's Option key set to act as
// Meta; and Ctrl-O and Ctrl-T took bash's operate-and-get-next and
// transpose-chars. One prefix works everywhere and takes nothing.
type KeyBinding struct {
	Key     string // human label, e.g. "Ctrl-X g"
	Seq     string // readline key sequence bound, e.g. \C-xg
	ViKey   string // an Edit row's vi command-mode key label ("" otherwise)
	ViSeq   string // its sequence, e.g. v
	Fn      string // bash function bound, e.g. _ssql_show_go
	Emitter string // flag that emits the binding script, e.g. -code-keybinding
	Desc    string // one-line description for the cheat-sheet
	// Edit marks a key that takes over bash's own editor key (Seq in
	// emacs, ViSeq in vi command mode only, where v is a command): Fn
	// rewrites the line on the hidden editRewriteSeq, then bash's
	// edit-and-execute-command runs on editOpenSeq, so bash still opens
	// $VISUAL and runs the file on exit. A bind -x function cannot call a
	// readline command, so the key is a macro of the two.
	Edit bool
}

// The hidden sequences an Edit row's macro is made of, unbound in a
// default bash in both emacs and vi-command.
const (
	editRewriteSeq = `\C-x\C-p`
	editOpenSeq    = `\C-x\C-q`
)

// KeyBindings is the ordered family. Order here is the display order in the
// Ctrl-X ? cheat-sheet. When you add a binding, add it here — the
// cheat-sheet and the bind lines follow, and the consistency test checks
// the scripts. Avoid Ctrl-X e (bash's call-last-kbd-macro) and the Ctrl-X
// keys bash binds by default (bind -p | grep C-x).
var KeyBindings = []KeyBinding{
	{Key: "Ctrl-X f", Seq: "\\C-xf", Fn: "_ssql_complete_field", Emitter: "-field-keybinding", Desc: "complete a field name or value from the upstream pipeline"},
	{Key: "Ctrl-X o", Seq: "\\C-xo", Fn: "_ssql_optimise_pipeline", Emitter: "-optimise-keybinding", Desc: "optimise the ssql pipeline on the line, in place"},
	{Key: "Ctrl-X h", Seq: "\\C-xh", Fn: "_ssql_help_at", Emitter: "-help-keybinding", Desc: "help for the flag / command under the cursor"},
	{Key: "Ctrl-X g", Seq: "\\C-xg", Fn: "_ssql_show_go", Emitter: "-code-keybinding", Desc: "show the typed Go this pipeline generates (without running)"},
	{Key: "Ctrl-X r", Seq: "\\C-xr", Fn: "_ssql_typed_run", Emitter: "-run-keybinding", Desc: "compile the pipeline as typed Go and run it"},
	{Key: "Ctrl-X ?", Seq: "\\C-x?", Fn: "_ssql_help_keys", Emitter: "-help-keybinding", Desc: "list these key bindings"},
	{Key: "Ctrl-X Ctrl-E", Seq: "\\C-x\\C-e", ViKey: "v in command mode", ViSeq: "v", Fn: "_ssql_pretty_line", Emitter: "-edit-keybinding", Desc: "open the line in your editor, the ssql pipeline laid out one stage to a line", Edit: true},
}

// retiredKeys are the family's keys before 2026-12-15. A shell that
// sourced an older script still holds them; re-sourcing gives each back
// where it is still bound to ssql's function, with bash's default where
// bash has one (from bind -m KEYMAP -p in a bash --norc).
var retiredKeys = []struct {
	Seq, Fn string
	Default map[string]string // keymap → readline command
}{
	{`\C-o`, "_ssql_complete_field", map[string]string{"emacs": "operate-and-get-next", "vi-insert": "self-insert"}},
	{`\C-t`, "_ssql_optimise_pipeline", map[string]string{"emacs": "transpose-chars", "vi-insert": "transpose-chars", "vi-command": "transpose-chars"}},
	{`\eg`, "_ssql_show_go", nil},
	{`\er`, "_ssql_typed_run", nil},
	{`\eh`, "_ssql_help_at", nil},
	{`\eH`, "_ssql_help_keys", nil},
	{`\C-xH`, "_ssql_help_keys", nil},
}

// keymaps are the readline keymaps every action key is bound in.
var keymaps = []string{"emacs", "vi-insert", "vi-command"}

// Label is the row's keys as the help shows them.
func (kb KeyBinding) Label() string {
	if kb.ViKey == "" {
		return kb.Key
	}
	return kb.Key + " / " + kb.ViKey
}

// KeyBindLines is the bind lines for the bash function fn: the retired
// keys it held given back, then every row that binds it, on its Seq in
// every keymap.
func KeyBindLines(fn string) string {
	var b strings.Builder
	for _, r := range retiredKeys {
		if r.Fn != fn {
			continue
		}
		for _, m := range keymaps {
			// Match the quoted key and the function as separate words:
			// bash 5.2 lists `"\eh": "fn"`, bash 5.3 `"\eh" "fn"`
			// (TestRetiredKeysGivenBackInEveryBindFormat).
			fmt.Fprintf(&b, `bind -m %s -X 2>/dev/null | grep -F '"%s"' | grep -qwF '%s' && { bind -m %s -r '%s'`, m, r.Seq, fn, m, r.Seq)
			if d := r.Default[m]; d != "" {
				fmt.Fprintf(&b, `; bind -m %s '"%s": %s'`, m, r.Seq, d)
			}
			b.WriteString("; }\n")
		}
	}
	for _, kb := range KeyBindings {
		if kb.Fn != fn {
			continue
		}
		if kb.Edit {
			b.WriteString(editBindLines(kb))
			continue
		}
		// vi-insert binds Ctrl-X itself (self-insert), so Ctrl-X h is
		// ambiguous there: readline waits only keyseq-timeout for the h
		// and then inserts ^X (Ross, 2026-11-03). Unbind it while it is
		// still that plain default — removing it once ssql's keys hang
		// off it would remove them too.
		b.WriteString(`bind -m vi-insert -p 2>/dev/null | grep -qxF '"\C-x": self-insert' && bind -m vi-insert -r '\C-x'` + "\n")
		for _, m := range keymaps {
			fmt.Fprintf(&b, "bind -m %s -x '\"%s\": %s'\n", m, kb.Seq, fn)
			// A paste while Ctrl-X waits for its key is still a paste:
			// the terminal sends it as ESC [200~ … ESC [201~, and without
			// this readline takes the ESC as Ctrl-X's key, inserts
			// "[200~" and runs the pasted lines as typed (Ross,
			// 2026-12-16; TestPasteAfterCtrlXPTY). The pending Ctrl-X is
			// dropped. 2>/dev/null: readline before 7 has no such command.
			fmt.Fprintf(&b, `bind -m %s '"\C-x\e[200~": bracketed-paste-begin' 2>/dev/null`+"\n", m)
		}
	}
	return b.String()
}

// editBindLines binds an Edit row: in emacs and vi-command, Fn on the
// hidden rewrite sequence, bash's editor command on the hidden open
// sequence, and the row's key as the macro of the two.
func editBindLines(kb KeyBinding) string {
	var b strings.Builder
	for _, m := range []struct{ keymap, key, open string }{
		{"emacs", kb.Seq, "edit-and-execute-command"},
		{"vi-command", kb.ViSeq, "vi-edit-and-execute-command"},
	} {
		fmt.Fprintf(&b, "bind -m %s -x '\"%s\": %s'\n", m.keymap, editRewriteSeq, kb.Fn)
		fmt.Fprintf(&b, "bind -m %s '\"%s\": %s'\n", m.keymap, editOpenSeq, m.open)
		fmt.Fprintf(&b, "bind -m %s '\"%s\": \"%s%s\"'\n", m.keymap, m.key, editRewriteSeq, editOpenSeq)
	}
	return b.String()
}

// KeyBindingsHelp renders the Ctrl-X ? cheat-sheet body shown by _ssql_help_keys.
// Generated from KeyBindings so it can never drift from the actual family. The
// text is embedded in a bash double-quoted string, so descriptions must stay
// free of ", $, ` and \ (plain English — review + tests keep them so).
func KeyBindingsHelp() string {
	return keyBindingsHelpFor("bash")
}

// keyBindingsHelpFor is the cheat-sheet as shell shows it: zsh keeps its
// vi command mode v (visual-mode), so an Edit row is its Ctrl-X key only.
func keyBindingsHelpFor(shell string) string {
	var b strings.Builder
	b.WriteString("ssql key bindings (emacs and vi mode alike)\n\n")
	for _, kb := range KeyBindings {
		label := kb.Label()
		if shell == "zsh" {
			label = kb.Key
		}
		fmt.Fprintf(&b, "  %-18s %s\n", label, kb.Desc)
	}
	b.WriteString("\nRun 'ssql' with no arguments for the line that turns them on in bash or zsh.")
	return b.String()
}

