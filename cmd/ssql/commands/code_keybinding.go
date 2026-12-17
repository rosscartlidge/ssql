package commands

// CodeKeybindingScript is the bash `bind -x` keybinding emitted by
// `ssql -code-keybinding`. Install once:
//
//	eval "$(ssql -code-keybinding)"         # add to ~/.bashrc
//
// then, with an ssql pipeline on the line, press Ctrl-X g to view the typed Go
// it generates — without running it:
//
//	ssql from data.csv | ssql where -if age gt 25 | ssql to table<Ctrl-X g>
//	  → (the generated `package main … ssql.ReadCSV… Where… ` Go, in a popup)
//
// The inspection sibling of Ctrl-X r (run): Ctrl-X g shows the *same* typed
// Go that Ctrl-X r would compile and run, so you can peek before firing —
// peek with Ctrl-X g, run with Ctrl-X r. Unlike Ctrl-X r it reads no data and does not compile:
// it runs the line under SSQL_MODE=typed to emit the codegen fragment stream
// and pipes that through `ssql generate go`, so it's near-instant even on
// huge files. Display reuses the shared popup (tmux `display-popup`, or inline
// when not in tmux); the generated program scrolls in the pager.
var CodeKeybindingScript = `# ssql show-generated-code keybinding — install with:
#   eval "$(ssql -code-keybinding)"
# Then, with an ssql pipeline on the line, press Ctrl-X g. Rebind below.

` + ssqlKeyGlue + `
# Ctrl-X g: ssql splits off the line's run of ssql stages (a producer
# before them or a pager after them is the shell's business), this shell
# runs them under SSQL_MODE=typed into generate go, and ssql turns the
# result — the program, or the failing stage's own message with the
# downstream re-reports dropped — into the page shown (-keypress go).
_ssql_show_go() { _ssql_key go; }

# Bind in every keymap (generated from the KeyBindings table: Ctrl-X and a
# key, the same in emacs and vi).
` + KeyBindLines("_ssql_show_go")
