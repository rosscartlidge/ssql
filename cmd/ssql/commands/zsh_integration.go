package commands

import (
	"fmt"
	"regexp"
	"strings"
)

// The zsh shell integration (DFC176 phase 4): `eval "$(ssql -shell-init
// zsh)"` in ~/.zshrc. Every key's logic is ssql -keypress (keypress.go),
// the same answers bash's glue applies; this is zsh's glue. Each key is
// a zle widget named after the bash function in KeyBindings, bound in the
// emacs, viins and vicmd keymaps from the same table (ZshKeyBindLines),
// so the keys cannot drift between the shells.
//
// Where zsh differs from bash, on purpose:
//   - the editor key is Ctrl-X Ctrl-E only: zsh's vi command mode keeps v
//     (visual-mode), and zsh's edit-command-line puts the edited text back
//     on the line rather than running it, as zsh users expect;
//   - ^Xg (list-expand) and ^Xr (history-incremental-search-backward) in
//     the emacs keymap, and compsys's ^Xh and ^X? (_complete_help,
//     _complete_debug), are taken, as bash's Ctrl-X keys are. compinit
//     binds those two only where they are still unbound, so ours stand
//     whether it runs before this eval or after (TestZshKeysPTY runs both).

// zshKeymaps are the zsh keymaps every action key is bound in.
var zshKeymaps = []string{"emacs", "viins", "vicmd"}

var readlineCtrl = regexp.MustCompile(`\\C-(.)`)

// zshSeq is a readline key sequence (\C-xf) as bindkey writes it (^Xf).
func zshSeq(seq string) string {
	return readlineCtrl.ReplaceAllStringFunc(seq, func(m string) string {
		return "^" + strings.ToUpper(m[3:])
	})
}

// ZshKeyBindLines is the body of _ssql_bind_keys: every KeyBindings row
// bound to its widget in every zsh keymap, and the paste guard.
func ZshKeyBindLines() string {
	var b strings.Builder
	for _, m := range zshKeymaps {
		for _, kb := range KeyBindings {
			fmt.Fprintf(&b, "    bindkey -M %s '%s' %s\n", m, zshSeq(kb.Seq), kb.Fn)
		}
		// A paste while Ctrl-X waits for its key stays a paste
		// (TestZshPasteAfterCtrlXPTY), as in bash.
		fmt.Fprintf(&b, "    bindkey -M %s '^X^[[200~' bracketed-paste\n", m)
	}
	return b.String()
}

// zshGuardEnd ends the quoted here-document the zsh script is read from.
const zshGuardEnd = "__SSQL_ZSH_END__"

// ZshShellInit is `ssql -shell-init zsh`: autocli's zsh Tab completion
// (completion, from GenerateZshCompletionScript), the glue and every key.
// Read through a quoted here-document and eval'd only in zsh, so bash,
// handed it by mistake, says which line to use and parses none of it.
func ZshShellInit(completion string) string {
	return "IFS= read -r -d '' __ssql_script <<'" + zshGuardEnd + "'\n" +
		completion + zshGlue + ZshKeyBindLines() + zshBindTail + "\n" + zshGuardEnd + "\n" +
		`if [ -z "${ZSH_VERSION-}" ]; then
    echo 'ssql: this script is for zsh; in bash use: eval "$(ssql -shell-init)"' >&2
else
    eval "$__ssql_script"
fi
unset __ssql_script
`
}

// zshGlue is the zsh half of the -keypress protocol and the widgets.
const zshGlue = `
# ssql keys for zsh (DFC176): every key asks ssql -keypress what to do to
# the line and applies the answer here. Ctrl-X ? lists the keys.

# Show text: a tmux popup inside tmux; the pager when it would not fit
# below the prompt; else under the prompt. SSQL_POPUP=inline|pager forces.
_ssql_show_help() {
    emulate -L zsh
    [[ -n $1 ]] || return 0
    local tmpf
    if [[ -n $TMUX ]]; then
        tmpf=$(mktemp) || { zle -I; print -r -- "$1"; return }
        print -r -- "$1" > $tmpf
        local w=84 h=24 cw ch
        cw=$(tmux display-message -p '#{client_width}' 2>/dev/null)
        ch=$(tmux display-message -p '#{client_height}' 2>/dev/null)
        [[ $cw == <-> ]] && (( w > cw )) && w=$cw
        [[ $ch == <-> ]] && (( h > ch )) && h=$ch
        tmux display-popup -w $w -h $h -E "\${PAGER:-less -R} < '$tmpf'; rm -f '$tmpf'"
    elif [[ ${SSQL_POPUP:-auto} != inline && -t 1 ]] && _ssql_needs_pager "$1"; then
        tmpf=$(mktemp) || { zle -I; print -r -- "$1"; return }
        print -r -- "$1" > $tmpf
        zle -I
        ${=${PAGER:-less -R}} < $tmpf
        rm -f $tmpf
    else
        zle -I
        print -r -- "$1"
    fi
}

# Would this text scroll the prompt away? Or the pager was asked for.
_ssql_needs_pager() {
    [[ ${SSQL_POPUP:-auto} == pager ]] && return 0
    local -a lines
    lines=("${(@f)1}")
    (( $#lines > ${LINES:-24} - 3 ))
}

# A codegen error without the per-stage re-reports; else its first line.
_ssql_clean_err() {
    local cleaned
    cleaned=$(grep -v -e 'reading code fragments: code generation failed' \
                      -e 'assembling code fragments: no code fragments' <<< "$1")
    if [[ -n $cleaned ]]; then
        print -rn -- "$cleaned"
    else
        print -rn -- "${${(f)1}[1]}"
    fi
}

# _ssql_ask ARGS…: ssql -keypress ARGS, applied: the new line and cursor,
# a candidate list under the prompt, or a page. The caller's locals
# receive the reply.
_ssql_ask() {
    _ssql_set= _ssql_how= _ssql_run=
    eval "$(SSQL_SHELL=zsh command ssql -keypress "$@" 2>/dev/null)"
    if [[ -n $_ssql_set ]]; then
        BUFFER=$_ssql_line
        CURSOR=$_ssql_point
    fi
    case $_ssql_how in
        (list) zle -M "$_ssql_show" ;;
        (page) _ssql_show_help "$_ssql_show" ;;
    esac
}

# _ssql_key ACTION: one key. A reply that names a command to run (the
# upstream's schema, the optimiser, the generated Go) is run here, in the
# user's shell, and its output, status and stderr go back with -continue.
_ssql_key() {
    emulate -L zsh
    local _ssql_set _ssql_line _ssql_point _ssql_how _ssql_show _ssql_run _ssql_src
    _ssql_ask $1 $CURSOR "$BUFFER"
    [[ -n $_ssql_run ]] || return 0
    local _ssql_err _ssql_out _ssql_rc
    _ssql_err=$(mktemp) || return
    _ssql_out=$(eval "$_ssql_run" 2>$_ssql_err)
    _ssql_rc=$?
    _ssql_ask $1 -continue $_ssql_rc $_ssql_err $CURSOR "$BUFFER" <<< "$_ssql_out"
    rm -f $_ssql_err
}

_ssql_complete_field() { _ssql_key field }
_ssql_optimise_pipeline() { _ssql_key optimise }
_ssql_help_at() { _ssql_key help }
_ssql_help_keys() { _ssql_key keys }
_ssql_show_go() { _ssql_key go }

# The editor key: the pipeline laid out one stage to a line, then zsh's
# own edit-command-line ($VISUAL, else $EDITOR).
autoload -Uz edit-command-line
zle -N edit-command-line
_ssql_pretty_line() {
    _ssql_key edit
    zle edit-command-line
}

# Ctrl-X r: compile the line's ssql stages as typed Go and run the program
# in the line's own pipeline (-keypress run splits it), timed.
_ssql_typed_run() {
    emulate -L zsh
    zmodload -F zsh/datetime p:EPOCHREALTIME 2>/dev/null
    local _ssql_set _ssql_line _ssql_point _ssql_how _ssql_show _ssql_run
    local _ssql_prefix= _ssql_seg= _ssql_suffix=
    _ssql_ask run $CURSOR "$BUFFER"
    [[ -n $_ssql_seg ]] || return 0
    zle -I
    print -r -- '[ssql: compiling typed pipeline and running…]'
    local errf bin t0 t1 t2 rc
    errf=$(mktemp) && bin=$(mktemp) || return
    t0=$EPOCHREALTIME
    (export SSQL_MODE=typed; eval "$_ssql_seg") 2>$errf \
        | command ssql generate go -build $bin 2>>$errf
    rc=${pipestatus[2]}
    if (( rc != 0 )); then
        _ssql_show_help "ssql: pipeline failed (could not generate or compile)

$(_ssql_clean_err "$(<$errf)")"
        rm -f $errf $bin
        return 0
    fi
    t1=$EPOCHREALTIME
    eval "$_ssql_prefix \"\$bin\" $_ssql_suffix" 2>>$errf
    rc=$?
    t2=$EPOCHREALTIME
    if (( rc != 0 )); then
        _ssql_show_help "ssql: pipeline failed (exit $rc)

$(_ssql_clean_err "$(<$errf)")"
    else
        printf '[ssql: compiled in %.3fs, ran in %.3fs]\n' $(( t1 - t0 )) $(( t2 - t1 ))
        [[ -s $errf ]] && print -r -- "$(<$errf)"
    fi
    rm -f $errf $bin
}

zle -N _ssql_complete_field
zle -N _ssql_optimise_pipeline
zle -N _ssql_help_at
zle -N _ssql_help_keys
zle -N _ssql_show_go
zle -N _ssql_pretty_line
zle -N _ssql_typed_run

# Every key, in every keymap (generated from ssql's key table).
_ssql_bind_keys() {
`

// zshBindTail closes _ssql_bind_keys and binds.
const zshBindTail = `}
_ssql_bind_keys`
