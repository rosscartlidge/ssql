package commands

// ssqlKeyGlue is the bash half of the -keypress protocol (keypress.go,
// DFC176), embedded by every key-binding script so each eval stands
// alone (sourcing several redefines it identically). _ssql_key ACTION asks
// ssql what the key does to the line and applies the answer; when the
// answer is a command to run, it runs it here — in the user's shell, its
// directory, its process substitutions — and hands the result back. The
// display functions (_ssql_show_help: tmux popup, pager or inline) stay in
// the shell: showing text is the shell's business, deciding it is ssql's.
const ssqlKeyGlue = ssqlPopupFunc + `
# _ssql_ask ARGS…: ssql -keypress ARGS, applied: the new line and cursor,
# a candidate list under the prompt, or a page. It declares nothing — the
# caller's locals receive the reply (_ssql_run, _ssql_src, _ssql_seg …).
_ssql_ask() {
    _ssql_set= _ssql_how= _ssql_run=
    eval "$(command ssql -keypress "$@" 2>/dev/null)"
    if [[ -n "$_ssql_set" ]]; then
        READLINE_LINE=$_ssql_line
        READLINE_POINT=$_ssql_point
    fi
    case "$_ssql_how" in
        list) printf '\n%s\n' "$_ssql_show" ;;
        page) _ssql_show_help "$_ssql_show" ;;
    esac
}

# _ssql_key ACTION: one key. A reply that names a command to run (the
# upstream's schema, the optimiser, the generated Go) is run here and its
# output, exit status and stderr go back with -continue.
_ssql_key() {
    local _ssql_set _ssql_line _ssql_point _ssql_how _ssql_show _ssql_run _ssql_src
    _ssql_ask "$1" "$READLINE_POINT" "$READLINE_LINE"
    [[ -n "$_ssql_run" ]] || return 0
    local _ssql_err _ssql_out _ssql_rc
    _ssql_err=$(mktemp) || return
    _ssql_out=$(eval "$_ssql_run" 2>"$_ssql_err")
    _ssql_rc=$?
    _ssql_ask "$1" -continue "$_ssql_rc" "$_ssql_err" "$READLINE_POINT" "$READLINE_LINE" <<< "$_ssql_out"
    rm -f "$_ssql_err"
}
`
