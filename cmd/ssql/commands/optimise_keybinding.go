package commands

// OptimiseKeybindingScript is the bash `bind -x` keybinding emitted by
// `ssql -optimise-keybinding`. Install once:
//
//	eval "$(ssql -optimise-keybinding)"   # add to ~/.bashrc
//
// then, with an ssql pipeline on the line, press Ctrl-X o to replace it in
// place with its optimised form — merged adjacent `where` clauses,
// `sort … | limit N` → `top`, filters pushed into `from ssh`, column
// projection, and so on:
//
//	ssql from x.csv | ssql where -if a gt 1 | ssql where -if b eq y | ssql sort -desc s | ssql limit 5  <C-t>
//	  → ssql from x.csv | ssql where -if b eq y -if a gt 1 | ssql top 5 -field s
//
// The rewrite is `ssql generate ssql` (the pipeline optimiser) run over
// the line under SSQL_MODE=record. It reads no data — it operates on the
// codegen fragment stream — so it's near-instant even on huge files.
// Reversible with readline undo (Ctrl-_ in emacs, u in vi).
var OptimiseKeybindingScript = `# ssql in-situ pipeline optimiser — install with:
#   eval "$(ssql -optimise-keybinding)"
# Then, with an ssql pipeline on the line, press Ctrl-X o to rewrite it to
# its optimised form. Undo with Ctrl-_ (emacs) or u (vi). Rebind below.

` + ssqlKeyGlue + `
# Ctrl-X o: this shell runs the line under SSQL_MODE=record into
# generate ssql, and ssql puts the rewrite on the line (-keypress optimise).
_ssql_optimise_pipeline() { _ssql_key optimise; }

# Bind in every keymap (generated from the KeyBindings table: Ctrl-X and a
# key, the same in emacs and vi).
` + KeyBindLines("_ssql_optimise_pipeline")
