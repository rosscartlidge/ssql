package commands

import cf "github.com/rosscartlidge/autocli/v4"

// FieldHintToken is what Tab inserts at a field position it can't resolve
// itself (the cross-pipe case): a self-documenting, shell-metacharacter-free
// placeholder telling the user to press Ctrl-X f. The Ctrl-X f binding
// (_ssql_complete_field) recognises this exact token, deletes it, and
// completes from the live upstream schema. Single source of truth — wired into
// autocli's FieldCompleter via init() and matched by -keypress field
// (keypress.go; TestFieldHintTokenConsistent enforces the match).
const FieldHintToken = "Use-Ctrl-X-f"

// ValueHintToken is the same idea for field-VALUE positions (cross-pipe,
// where Tab has no source file to sample now that the persistent
// AUTOCLI_CACHE_FILE export is gone): Tab inserts it, Ctrl-X f recognises
// it, deletes it, and completes values from the pipeline's own source.
// Deliberately NOT a suffix-collision with FieldHintToken handling: the
// binding's placeholder cleanup must test this LONGER token first, since
// it ends with the field token.
const ValueHintToken = "Values-Use-Ctrl-X-f"

func init() {
	// Make autocli's field-name and value hints the actionable Ctrl-X f
	// placeholders rather than the bare "<FIELD>"/"<VALUE>". Runs before
	// any completion executes.
	cf.FieldNameHint = FieldHintToken
	cf.FieldValueHint = ValueHintToken
}

// FieldKeybindingScript is the bash `bind -x` keybinding emitted by
// `ssql -field-keybinding`. Users install it once:
//
//	eval "$(ssql -field-keybinding)"      # add to ~/.bashrc
//
// and then, at a field position inside a pipeline, press Ctrl-X f:
//
//	ssql from data.csv | ssql rename -as name person | ssql group-by <Ctrl-X f>
//	  → completes from  person dept …  (the schema flowing in from the upstream)
//
// A chord whose prefix has no binding of its own waits for the second
// key however long it takes; readline's keyseq-timeout (which vi users
// lower for a snappy Esc) applies only to a prefix that is also a key.
// vi-insert binds Ctrl-X to self-insert, so the scripts unbind it
// (KeyBindLines). Until 2026-12-15 this was Ctrl-O, a single key, on the
// belief that every chord depended on the timeout; that took bash's
// operate-and-get-next.
//
// Why a keybinding and not Tab completion: bash scopes a completion
// function's COMP_LINE/COMP_WORDS to the command under the cursor, so a
// `complete -F` function cannot see the upstream pipeline. A `bind -x`
// binding can — READLINE_LINE holds the entire line. The binding runs the
// upstream under SSQL_MODE=schema (which transforms a schema header
// instead of data, so it reads only file headers — near-instant) and
// completes the field name from the result. See
// doc/research/bash-pipeline-completion-options.md.
var FieldKeybindingScript = `# ssql field-completion keybinding — install with:
#   eval "$(ssql -field-keybinding)"
# Then inside a pipeline, at a field position, press Ctrl-X f.
# Rebind elsewhere by changing the bind lines at the bottom.

` + ssqlKeyGlue + `
# Ctrl-X f: ssql reads the whole line (-keypress field). On a value slot
# it completes from a sample of the upstream's output; on a field slot it
# asks this shell to run the upstream under SSQL_MODE=schema, then
# completes from the names. It deletes Tab's Use-Ctrl-X-f placeholder
# first, quotes a value the shell would split, and lists the candidates
# when there is more than one.
_ssql_complete_field() { _ssql_key field; }

# Bind in every keymap so it works whether you are in emacs or vi mode
# (a bare bind installs only into the keymap active when sourced).
` + KeyBindLines("_ssql_complete_field")
