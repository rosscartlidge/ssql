package commands

import cf "github.com/rosscartlidge/autocli/v4"

// FieldHintToken is what Tab inserts at a field position it can't resolve
// itself (the cross-pipe case): a self-documenting, shell-metacharacter-free
// placeholder telling the user to press Ctrl-X f. The Ctrl-X f binding
// (_ssql_complete_field) recognises this exact token, deletes it, and
// completes from the live upstream schema. Single source of truth — wired into
// autocli's FieldCompleter via init() and matched literally in
// FieldKeybindingScript (TestFieldHintTokenConsistent enforces the match).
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

# Longest common prefix of the arguments.
# True when a completed value must be single-quoted to survive the
# shell: anything beyond the characters a bare word keeps as-is.
_ssql_needs_quote() {
    [[ "$1" == *[^A-Za-z0-9._/:@%+=,-]* ]]
}

_ssql_lcp() {
    local prefix="$1" s
    shift
    for s in "$@"; do
        while [[ "$s" != "$prefix"* ]]; do
            prefix="${prefix%?}"
            [[ -z "$prefix" ]] && { printf ''; return; }
        done
    done
    printf '%s' "$prefix"
}

_ssql_complete_field() {
    # READLINE_LINE is the whole line; take everything up to the cursor.
    local line="${READLINE_LINE:0:$READLINE_POINT}"
    # The partial word under the cursor (after the last space or pipe).
    local partial="${line##*[ |]}"
    # When Tab can't resolve field names or values itself (the cross-pipe
    # case) it inserts the "Use-Ctrl-X-f" / "Values-Use-Ctrl-X-f" placeholder;
    # bash appends a space after that unique completion. Detect either
    # placeholder right before the cursor, delete it, and complete for
    # real. The VALUE token is tested FIRST — it ends with the field token,
    # so the shorter match would leave "Values-" behind.
    local _ph _cut=0
    for _ph in "Values-Use-Ctrl-X-f" "Use-Ctrl-X-f"; do
        if [[ "$partial" == "$_ph" ]]; then
            _cut=${#_ph}                   # cursor sits right after it
            break
        elif [[ -z "$partial" && "$line" == *"$_ph " ]]; then
            _cut=$(( ${#_ph} + 1 ))        # …followed by bash's trailing space
            break
        fi
    done
    if (( _cut > 0 )); then
        READLINE_LINE="${READLINE_LINE:0:$((READLINE_POINT-_cut))}${READLINE_LINE:$READLINE_POINT}"
        READLINE_POINT=$(( READLINE_POINT - _cut ))
        line="${READLINE_LINE:0:$READLINE_POINT}"
        partial=""
    fi
    # VALUE phase: when the cursor sits on a field-VALUE slot (the Tab
    # engine answers "Values-Use-Ctrl-X-f" there when no source is at hand),
    # complete actual values from the file feeding this pipeline — unlike
    # Tab, this binding sees the whole line. Field slots answer Use-Ctrl-X-f
    # instead and fall through to schema-mode field completion below.
    local vstage
    vstage=$(command ssql -cursor-stage "$line" 2>/dev/null)
    if [[ "$vstage" == ssql* ]]; then
        local -a vwords
        read -ra vwords <<< "$vstage"
        local vpos
        local -a vargs=("${vwords[@]:1}")
        if [[ "$vstage" =~ [[:space:]]$ ]]; then
            vpos=${#vwords[@]}
            vargs+=("")
        else
            vpos=$(( ${#vwords[@]} - 1 ))
        fi
        # Probe with the cache CLEARED: the marker only appears when no
        # sampling source is set (a stale AUTOCLI_CACHE_FILE exported by an
        # old shell would make the probe return values instead of the
        # marker and blind the detector).
        local vplain
        vplain=$(AUTOCLI_CACHE_FILE= command ssql -complete "$vpos" "${vargs[@]}" 2>/dev/null)
        if [[ $'\n'"$vplain"$'\n' == *$'\nValues-Use-Ctrl-X-f\n'* ]]; then
            local vsrc
            vsrc=$(command ssql -value-sample "$line" 2>/dev/null)
            if [[ -n "$vsrc" ]]; then
                # Match against the partial, tolerating an opening quote.
                local vpartial="${partial#\'}"
                local -a vals=()
                local vl
                while IFS= read -r vl; do
                    [[ -z "$vl" || "$vl" == \{* || "$vl" == \<*\> ]] && continue
                    [[ "$vl" == "Use-Ctrl-X-f" || "$vl" == "Values-Use-Ctrl-X-f" ]] && continue
                    [[ "$vl" == "$vpartial"* ]] && vals+=("$vl")
                done < <(AUTOCLI_CACHE_FILE="$vsrc" command ssql -complete "$vpos" "${vargs[@]}" 2>/dev/null)
                local vn=${#vals[@]}
                if (( vn == 1 )); then
                    local vv="${vals[0]}" vinsert
                    if _ssql_needs_quote "$vv"; then
                        # A value the shell would split or expand (a space,
                        # a JSON list's brackets and quotes): replace the
                        # typed partial with the whole value single-quoted
                        # so it parses as one arg.
                        local vq="${vv//\'/\'\\\'\'}"
                        READLINE_LINE="${READLINE_LINE:0:$((READLINE_POINT-${#partial}))}'$vq' ${READLINE_LINE:$READLINE_POINT}"
                        READLINE_POINT=$(( READLINE_POINT - ${#partial} + ${#vq} + 3 ))
                    else
                        vinsert="${vv:${#vpartial}} "
                        READLINE_LINE="${READLINE_LINE:0:$READLINE_POINT}${vinsert}${READLINE_LINE:$READLINE_POINT}"
                        READLINE_POINT=$(( READLINE_POINT + ${#vinsert} ))
                    fi
                    return
                elif (( vn > 1 )); then
                    local vlcp vinsert
                    vlcp="$(_ssql_lcp "${vals[@]}")"
                    vinsert="${vlcp:${#vpartial}}"
                    # Never insert an unquoted prefix the shell would
                    # mangle — just list.
                    _ssql_needs_quote "$vinsert" && vinsert=""
                    printf '\n%s\n' "${vals[*]}"
                    if [[ -n "$vinsert" ]]; then
                        READLINE_LINE="${READLINE_LINE:0:$READLINE_POINT}${vinsert}${READLINE_LINE:$READLINE_POINT}"
                        READLINE_POINT=$(( READLINE_POINT + ${#vinsert} ))
                    fi
                    return
                fi
            fi
            # A value slot with no values (no source, the upstream failed,
            # nothing matches the partial) offers nothing: a field name is
            # never a value, and listing them looked like a bug (Ross,
            # 2026-11-02, a line run from the wrong directory).
            return
        fi
    fi

    # Ask ssql which command's schema feeds this cursor position. This is
    # paren-aware: it handles a pipe INSIDE a process substitution, the cursor
    # being inside a <(…), and a join's right-side field (which comes from the
    # join's <(…) source, not the upstream pipeline). See cursor_context.go.
    local src
    src=$(command ssql -complete-source "$line" 2>/dev/null)
    [[ -n "$src" ]] || return

    local fields
    fields=$( (export SSQL_MODE=schema; eval "$src") 2>/dev/null \
              | command ssql generate schema 2>/dev/null )
    [[ -n "$fields" ]] || return

    # Keep the fields that match what's typed so far.
    local matches=() f
    while IFS= read -r f; do
        [[ -n "$f" && "$f" == "$partial"* ]] && matches+=("$f")
    done <<< "$fields"
    local n=${#matches[@]}
    (( n == 0 )) && return

    local insert
    if (( n == 1 )); then
        insert="${matches[0]:${#partial}} "        # unique → complete + space
    else
        local lcp
        lcp="$(_ssql_lcp "${matches[@]}")"
        insert="${lcp:${#partial}}"                # extend to common prefix
        printf '\n%s\n' "${matches[*]}"            # …and list the candidates
    fi

    if [[ -n "$insert" ]]; then
        READLINE_LINE="${READLINE_LINE:0:$READLINE_POINT}${insert}${READLINE_LINE:$READLINE_POINT}"
        READLINE_POINT=$(( READLINE_POINT + ${#insert} ))
    fi
}

# Bind in every keymap so it works whether you are in emacs or vi mode
# (a bare bind installs only into the keymap active when sourced).
` + KeyBindLines("_ssql_complete_field")
