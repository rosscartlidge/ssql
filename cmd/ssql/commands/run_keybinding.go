package commands

// RunKeybindingScript is the bash `bind -x` keybinding emitted by
// `ssql -run-keybinding`. Install once:
//
//	eval "$(ssql -run-keybinding)"          # add to ~/.bashrc
//
// then, with an ssql pipeline on the line, press Ctrl-X r to compile it as
// typed Go and run it — the compiled-native result without losing the line
// you're editing:
//
//	ssql from big.csv | ssql where -if age gt 25 | ssql to table<Ctrl-X r>
//	  → (compiles the typed pipeline, runs it, output streams below the prompt,
//	     then a "[ssql: compiled in …, ran in …]" line reports how fast it ran)
//
// Unlike the other action keys (Ctrl-X f field completion, Ctrl-X o
// optimise, Ctrl-X h and Ctrl-X ? help), this one is NOT instant and DOES read data: it runs a
// real `go build` (a second or more) and executes the program against the
// data. The win is speed on large inputs — the compiled typed/parallel form
// is far faster than the interpreted pipeline. It compiles ONLY the run of
// ssql stages (`ssql -split-pipeline`) with `ssql generate go -build`, then
// runs the program inside the rest of the line as typed — `cat x | ssql … |
// less` pages the compiled output, `… > out.txt` writes it — so it needs a
// Go toolchain on PATH and the ssql module in the build cache (present
// after `go install …/cmd/ssql@vX.Y.Z`); without them it prints a clear
// error. Output streams wherever the line sends it; readline redraws your
// line underneath.
var RunKeybindingScript = `# ssql convert-to-typed-and-run keybinding — install with:
#   eval "$(ssql -run-keybinding)"
# Then, with an ssql pipeline on the line, press Ctrl-X r. Rebind below.

` + ssqlKeyGlue + `
# Milliseconds since the epoch: bash 5's EPOCHREALTIME, else whole seconds
# (date +%s%N is GNU's; a Mac's date prints the N).
_ssql_now_ms() {
    if [[ -n "${EPOCHREALTIME-}" ]]; then
        local us=${EPOCHREALTIME/[.,]/}
        printf '%s' $(( 10#$us / 1000 ))
    else
        printf '%s' $(( $(date +%s) * 1000 ))
    fi
}

_ssql_typed_run() {
    # ssql splits the line (-keypress run): the shell prefix feeding stdin,
    # the run of ssql stages to compile, and the suffix (a pager, a head, a
    # redirection), which stay exactly where they were typed. A line that
    # cannot compile comes back as a page saying why, and no split.
    local _ssql_set _ssql_line _ssql_point _ssql_how _ssql_show _ssql_run \
          _ssql_prefix= _ssql_seg= _ssql_suffix=
    _ssql_ask run "$READLINE_POINT" "$READLINE_LINE"
    [[ -n "$_ssql_seg" ]] || return
    # Compiling takes a moment and reads data — say so before the pause.
    printf '\n[ssql: compiling typed pipeline and running…]\n'
    # Generate typed Go from the ssql stages and build it into a temp binary.
    # Stage stderr and generate/compile errors go to a temp file; on failure
    # they show in a popup instead of an inline error wall.
    local errf bin t0 t1 t2
    errf=$(mktemp) && bin=$(mktemp) || return
    t0=$(_ssql_now_ms)
    (export SSQL_MODE=typed; eval "$_ssql_seg") 2>"$errf" \
        | command ssql generate go -build "$bin" 2>>"$errf"
    local rc=${PIPESTATUS[1]}
    if (( rc != 0 )); then
        _ssql_show_help "ssql: pipeline failed (could not generate or compile)

$(_ssql_clean_err "$(<"$errf")")"
        rm -f "$errf" "$bin"; return
    fi
    t1=$(_ssql_now_ms)
    # Run the program in the user's own pipeline: prefix | program suffix.
    # Its stdout STREAMS wherever the line sends it; readline redraws after.
    eval "$_ssql_prefix \"$bin\" $_ssql_suffix" 2>>"$errf"
    rc=$?
    t2=$(_ssql_now_ms)
    if (( rc != 0 )); then
        _ssql_show_help "ssql: pipeline failed (exit $rc)

$(_ssql_clean_err "$(<"$errf")")"
    else
        printf '[ssql: compiled in %d.%03ds, ran in %d.%03ds]\n' \
            $(( (t1 - t0) / 1000 )) $(( (t1 - t0) % 1000 )) \
            $(( (t2 - t1) / 1000 )) $(( (t2 - t1) % 1000 ))
        [[ -s "$errf" ]] && printf '%s\n' "$(<"$errf")"
    fi
    rm -f "$errf" "$bin"
}

# Bind in every keymap (generated from the KeyBindings table: Ctrl-X and a
# key, the same in emacs and vi).
` + KeyBindLines("_ssql_typed_run")
