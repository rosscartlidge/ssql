package commands

// ShellIntegration is one piece of ssql's optional shell wiring, each sourced
// with `eval "$(ssql FLAG)"`. This table is the SINGLE SOURCE OF TRUTH:
//
//   - `ssql -shell-init` concatenates every integration into one eval;
//   - the bare-`ssql` hint lists them (with -shell-init as the recommended
//     one-liner);
//   - main.go's intercept loop dispatches the const-script ones.
//
// So adding an integration here wires it everywhere at once. A drift test
// (TestShellIntegrationsCoverEmitters) fails if a new *KeybindingScript /
// *HelpersScript emitter isn't added to this table.
type ShellIntegration struct {
	Flag   string // e.g. "-field-keybinding"
	Desc   string // one-line summary for the bare-ssql hint
	Script string // the emitted bash; "" = generated elsewhere (autocli completion)
}

// ShellIntegrations is the ordered list. -completion-script has an empty
// Script because autocli generates it at runtime (it depends on the binary
// name); main.go fills it in for -shell-init.
var ShellIntegrations = []ShellIntegration{
	{"-completion-script", "tab completion: commands, flags, fields", ""},
	{"-field-keybinding", "Ctrl-X f: pipeline-aware field and value completion", FieldKeybindingScript},
	{"-optimise-keybinding", "Ctrl-X o: optimise the pipeline in place", OptimiseKeybindingScript},
	{"-help-keybinding", "Ctrl-X h: help under cursor · Ctrl-X ?: list key bindings", HelpKeybindingScript},
	{"-code-keybinding", "Ctrl-X g: show the typed Go the pipeline generates", CodeKeybindingScript},
	{"-run-keybinding", "Ctrl-X r: compile the pipeline as typed Go and run it", RunKeybindingScript},
	{"-edit-keybinding", "Ctrl-X Ctrl-E (vi: v): edit the line in your editor, the pipeline laid out", EditKeybindingScript},
}

// shellGuardEnd ends the quoted heredoc GuardShellScript wraps a body in;
// no script may contain it (TestShellScriptGuard).
const shellGuardEnd = "__SSQL_SCRIPT_END__"

// GuardShellScript wraps an emitted bash script so a shell that cannot
// run it says why and binds nothing, instead of failing part-way: zsh has
// no bind or complete, and bash 3.2 (macOS's /bin/bash) has no
// READLINE_LINE (DFC176). The body is read from a quoted heredoc and
// eval'd only in bash 4+, so no other shell ever parses it, and it stays
// verbatim in the output (TestShellInitIncludesAll). A guard cannot just
// `return`: the script runs under eval, outside any function.
func GuardShellScript(body string) string {
	return "IFS= read -r -d '' __ssql_script <<'" + shellGuardEnd + "'\n" +
		body + "\n" + shellGuardEnd + "\n" +
		`if [ -n "${ZSH_VERSION-}" ]; then
    echo 'ssql: this script is for bash; in zsh use: eval "$(ssql -shell-init zsh)"' >&2
elif [ "${BASH_VERSINFO[0]:-0}" -lt 4 ]; then
    echo "ssql: the shell integration needs bash 4 or later, this is bash ${BASH_VERSION-?} (macOS: brew install bash)" >&2
else
    eval "$__ssql_script"
fi
unset __ssql_script
`
}
