package commands

import (
	"fmt"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
)

// Cursor-context analysis for the interactive keybindings (Ctrl-X f field
// completion, Ctrl-X h help-at-cursor). The bash bindings used to split the line
// on the last "|" with `${line%|*}` / `${line##*|}`, which is NOT paren-aware:
// a "|" inside a process substitution `<(ssql … | ssql …)` was mistaken for a
// top-level pipe, producing a malformed upstream. These helpers do the split
// in Go (paren-aware, unit-tested) and the bindings call them via the
// `-cursor-stage` / `-complete-source` protocol flags.

// splitTopLevelPipes splits s on "|" at paren depth 0, so pipes inside
// <(...) / (...) are left intact. Always returns at least one segment.
func splitTopLevelPipes(s string) []string {
	var segs []string
	for _, sp := range topLevelStageSpans(s) {
		segs = append(segs, s[sp[0]:sp[1]])
	}
	return segs
}

// topLevelStageSpans is splitTopLevelPipes as byte ranges of s, for a
// caller that needs to know where each stage is (the language server's
// diagnostics).
func topLevelStageSpans(s string) [][2]int {
	var segs [][2]int
	depth, start := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == '|' && depth == 0:
			// `||` is the shell's OR, not a pipe; and a `|` inside quotes
			// (`-if-expr 'a || b'`) is expression text.
			if i+1 < len(s) && s[i+1] == '|' {
				i++
				continue
			}
			segs = append(segs, [2]int{start, i})
			start = i + 1
		}
	}
	return append(segs, [2]int{start, len(s)})
}

// SplitPipeline divides a shell line into the part before the ssql
// pipeline, the maximal contiguous run of `ssql …` stages, and the part
// after it — so Ctrl-X r/Ctrl-X g can compile the ssql stages alone and leave
// the rest of the line where the user typed it: `cat x | ssql from csv -
// | ssql count | tee n.txt` → ("cat x |", "ssql from csv - | ssql count",
// "| tee n.txt"). A redirection on the last ssql stage (`ssql to table >
// out.txt`) moves to the suffix. Until v4.97.0 the bindings evaluated the
// WHOLE line under SSQL_MODE=typed, so a trailing `| less` received code
// fragments (and, with a pipe on its stdout, passed them on like cat), a
// `| head -3` truncated the fragment stream, and `> out.txt` swallowed it.
// Pipes are split paren- and quote-aware (a `<(ssql …)` process
// substitution stays inside its stage). ssql stages separated by a
// non-ssql stage cannot be compiled as one program: an error naming the
// stage in the middle.
func SplitPipeline(line string) (prefix, segment, suffix string, err error) {
	segs := splitTopLevelPipes(line)
	isSSQL := func(seg string) bool {
		toks := tokenizeStage(strings.TrimSpace(seg))
		return len(toks) > 0 && (toks[0] == "ssql" || toks[0] == "ssql_gpu")
	}
	first, last := -1, -1
	for i, seg := range segs {
		if isSSQL(seg) {
			if first == -1 {
				first = i
			}
			last = i
		}
	}
	if first == -1 {
		return "", "", "", fmt.Errorf("no ssql stage on the line")
	}
	for i := first; i <= last; i++ {
		if !isSSQL(segs[i]) {
			between := strings.TrimSpace(segs[i])
			hint := ""
			if toks := tokenizeStage(between); len(toks) > 0 && toks[0] == "tee" {
				// The commonest interloper: a checkpoint. ssql has its own.
				hint = fmt.Sprintf(" — for a checkpoint inside a compiled pipeline use `ssql %s` (schema-headed JSONL, replay with `ssql from FILE`)", between)
			}
			return "", "", "", fmt.Errorf("the ssql stages are not contiguous — %q sits between them, so they cannot compile as one program%s", between, hint)
		}
	}
	var lastStage string
	lastStage, suffix = splitTrailingRedirect(segs[last])
	trimmed := func(ss []string) []string {
		out := make([]string, len(ss))
		for i, s := range ss {
			out[i] = strings.TrimSpace(s)
		}
		return out
	}
	middle := append(trimmed(segs[first:last]), lastStage)
	segment = strings.Join(middle, " | ")
	if first > 0 {
		prefix = strings.Join(trimmed(segs[:first]), " | ") + " |"
	}
	if last+1 < len(segs) {
		rest := strings.Join(trimmed(segs[last+1:]), " | ")
		if suffix != "" {
			suffix += " "
		}
		suffix += "| " + rest
	}
	return prefix, segment, strings.TrimSpace(suffix), nil
}

// splitTrailingRedirect cuts an unquoted, top-level output redirection
// (`> f`, `>> f`, `2> f`, `&> f`) off the end of a stage: the stage text
// before it, and the redirection text (or "").
func splitTrailingRedirect(stage string) (string, string) {
	depth := 0
	var quote byte
	for i := 0; i < len(stage); i++ {
		c := stage[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == '>' && depth == 0:
			cut := i
			// include a preceding fd/ampersand (`2>`, `&>`) in the redirect
			if cut > 0 && (stage[cut-1] == '2' || stage[cut-1] == '1' || stage[cut-1] == '&') && (cut == 1 || stage[cut-2] == ' ' || stage[cut-2] == '\t') {
				cut--
			}
			return strings.TrimSpace(stage[:cut]), strings.TrimSpace(stage[cut:])
		}
	}
	return strings.TrimSpace(stage), ""
}

// enclosingProcsub returns the content of the innermost UNCLOSED "<(" in s
// (text up to the cursor) and true — i.e. the cursor is inside a process
// substitution — or "" and false when the cursor is at top level.
func enclosingProcsub(s string) (string, bool) {
	type frame struct {
		start  int
		isProc bool
	}
	var stack []frame
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			stack = append(stack, frame{i + 1, i > 0 && s[i-1] == '<'})
		case ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	for j := len(stack) - 1; j >= 0; j-- {
		if stack[j].isProc {
			return s[stack[j].start:], true
		}
	}
	return "", false
}

// firstProcsub returns the content of the first complete <(...) in s, or "".
func firstProcsub(s string) string {
	i := strings.Index(s, "<(")
	if i < 0 {
		return ""
	}
	depth := 0
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[i+2 : j]
			}
		}
	}
	return ""
}

// tokenizeStage splits a stage on whitespace at paren depth 0, keeping a
// <(...) process substitution as a single token.
func tokenizeStage(s string) []string {
	toks, _ := tokenizeStageOpen(s)
	return toks
}

// tokenizeStageOpen is tokenizeStage plus whether the text ended inside an
// unclosed quote — the cursor is then still within that last word, and
// trailing whitespace belongs to it rather than starting a new word.
func tokenizeStageOpen(s string) ([]string, bool) {
	var toks []string
	var cur strings.Builder
	depth := 0
	flush := func() {
		if cur.Len() > 0 {
			toks = append(toks, cur.String())
			cur.Reset()
		}
	}
	var quote byte // inside '…' or "…": spaces do not split (an -if-expr with spaces is ONE word)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
			cur.WriteByte(c)
		case c == '\'' || c == '"':
			quote = c
			cur.WriteByte(c)
		case c == '(':
			depth++
			cur.WriteByte(c)
		case c == ')':
			if depth > 0 {
				depth--
			}
			cur.WriteByte(c)
		case (c == ' ' || c == '\t') && depth == 0:
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return toks, quote != 0
}

// rightFieldCompleter marks an argument that names a field of a
// command's SIDE source, its FILE or <(…)> — join's -on 2nd, -as 1st and
// -asof-on 2nd. Tab can't see that source, so it hints Ctrl-X f; Ctrl-X f finds
// the slot by this declaration (rightFieldSlot), so a new side-field
// flag, or a new two-input command, needs no second list to drift from.
type rightFieldCompleter struct{}

func (rightFieldCompleter) Complete(cf.CompletionContext) ([]string, error) {
	return []string{FieldHintToken}, nil
}

// rightFieldSlot reports whether the cursor (end of stage) sits on an
// argument declared with rightFieldCompleter, by the completion
// engine's own parse (DFC116 F4): those fields come from the stage's
// side source (the FILE or <(…)>), not the upstream pipeline. It
// replaced a hand-walker of join's flags that knew only -on and -as, so
// -asof-on and the traversal's flags completed the LEFT side's fields
// (found by Ross: `join flights.csv -on city src -follow ^O`).
func rightFieldSlot(stage string, tree *cf.Command) bool {
	args, pos, ok := stageCursorArgs(stage)
	if !ok {
		return false
	}
	ctx, path := tree.AnalyzeCursor(args, pos)
	if len(path) != 1 || ctx.FlagSpec == nil {
		return false
	}
	cs := ctx.FlagSpec.ArgCompleters
	if ctx.ArgIndex < 0 || ctx.ArgIndex >= len(cs) {
		return false
	}
	_, right := cs[ctx.ArgIndex].(rightFieldCompleter)
	return right
}

// upstreamOf returns everything before the last top-level pipe of s (the full
// upstream pipeline whose schema flows into the final stage), or "" if there
// is no top-level pipe.
func upstreamOf(s string) string {
	segs := splitTopLevelPipes(s)
	if len(segs) < 2 {
		return ""
	}
	return strings.TrimSpace(strings.Join(segs[:len(segs)-1], "|"))
}

// CursorTopLevelStage returns the current pipeline stage at the cursor —
// paren-aware. If the cursor is inside a process substitution, the stage is the
// current stage WITHIN that procsub. Leading whitespace is trimmed; a trailing
// space is preserved (the bindings use it to tell "on a new empty word").
func CursorTopLevelStage(before string) string {
	scope := before
	if p, ok := enclosingProcsub(before); ok {
		scope = p
	}
	segs := splitTopLevelPipes(scope)
	return strings.TrimLeft(segs[len(segs)-1], " \t")
}

// ExprArgAtCursor reports whether the cursor sits on an expression
// argument of an expression-bearing flag — so the Ctrl-X h help can
// append the function reference. Derived from the builders'
// Arg(...).Expression() declarations via the completion engine's own
// cursor analysis (DFC116 F3): the hand-maintained (command, flag,
// argIdx) table this replaces silently missed any newly added expr
// flag. args is COMP_WORDS minus the program name; pos is the
// COMP_WORDS cursor index (program at 0) — the same shape
// autocli's -help-at / Complete use.
func ExprArgAtCursor(tree *cf.Command, args []string, pos int) bool {
	ctx, _ := tree.AnalyzeCursor(args, pos)
	return ctx.FlagSpec != nil && ctx.ArgIndex >= 0 &&
		ctx.ArgIndex < len(ctx.FlagSpec.ArgExpr) && ctx.FlagSpec.ArgExpr[ctx.ArgIndex]
}

// ValueSourceFile returns the data file feeding the cursor position, for
// field-VALUE sampling, or "": the upstream's source file (upstreamFile).
// It only reads, so the browser consumers (the playground, serve's
// /api/cursor) use it. This replaces the AUTOCLI_CACHE_FILE
// tab-completion dance for consumers that can see the whole pipeline —
// bash Tab can't, which is why the cache exists at all.
func ValueSourceFile(before string, tree *cf.Command) string {
	src := CompleteSource(before, tree)
	if src == "" {
		return ""
	}
	return upstreamFile(src)
}

// ValueSample is ValueSourceFile for the terminal's Ctrl-X f (-value-sample).
// The upstream is the authority on the values that reach the cursor: a
// column a join, update or rename makes exists in no file, and a where
// narrows what does. So an upstream of more than one stage is run and its
// first records are the sample (sampleUpstream), when it is safe to run
// on a keypress; otherwise the source file. Until 2026-11-02 Ctrl-X f always
// sampled the last file the upstream named: Ross's `… | ssql join
// relationship.csv -using relationship | … | ssql where -if a_kind_name
// eq ^O` sampled relationship.csv, found no a_kind_name, and listed field
// names. Never on serve's allow-list: a browser does not get to run
// pipelines on the server through the cursor protocol.
func ValueSample(before string, tree *cf.Command) string {
	src := CompleteSource(before, tree)
	if src == "" {
		return ""
	}
	if len(splitTopLevelPipes(src)) > 1 {
		if f, ok := sampleUpstream(src); ok {
			return f
		}
	}
	return upstreamFile(src)
}

// CompleteSource returns the shell command whose `SSQL_MODE=schema` output
// should drive field-NAME completion at the cursor, or "" if none applies:
//   - cursor inside a process substitution → that procsub's internal upstream;
//   - cursor at a side-field slot (join) → the side source (procsub or file);
//   - otherwise → the upstream pipeline feeding the current stage.
func CompleteSource(before string, tree *cf.Command) string {
	if p, ok := enclosingProcsub(before); ok {
		return upstreamOf(p)
	}
	segs := splitTopLevelPipes(before)
	stage := strings.TrimLeft(segs[len(segs)-1], " \t")
	// A field slot inside a `from` stage itself (-columns on parquet/
	// arrow): the fields come from the stage's OWN file — synthesize a
	// bare read of it (bare, so ALL columns are offered even after
	// some are picked). Found by Ross: `from parquet X -columns ^O`
	// fell through to upstreamOf, which is empty for a first stage.
	if f, fmtSub := fromOwnFileFieldSlot(stage, tree); f != "" {
		if fmtSub != "" {
			return "ssql from " + fmtSub + " " + f
		}
		return "ssql from " + f
	}
	if rightFieldSlot(stage, tree) {
		if ps := firstProcsub(stage); ps != "" {
			return strings.TrimSpace(ps)
		}
		// Direct-file right side (v4.62's `join kind.csv`): the fields
		// come from that file, so the source is a synthesized read of
		// it. Without this the slot fell through to the UPSTREAM and
		// completed the left side's fields (found by Ross: `join
		// kind.csv -on a_kind ^O` offered shuffled.csv's fields).
		if f := sideFile(stage, tree); f != "" {
			return "ssql from " + f
		}
	}
	return upstreamOf(before)
}

// sideFile returns a two-input stage's direct-file side argument — the
// FILE positional its builder declares (join), bound by the
// completion engine's parse (DFC116 F4) — or "" when the side is a
// procsub or absent.
func sideFile(stage string, tree *cf.Command) string {
	args, pos, ok := stageCursorArgs(stage)
	if !ok {
		return ""
	}
	ctx, path := tree.AnalyzeCursor(args, pos)
	if len(path) != 1 {
		return ""
	}
	f, _ := ctx.GlobalFlags["FILE"].(string)
	if f == "" || strings.HasPrefix(f, "-") || strings.HasPrefix(f, "<(") {
		return ""
	}
	if fi, ok := formatForPath(f); ok && fi.DirectAux {
		return f
	}
	return ""
}

// fromOwnFileFieldSlot reports the (file, format-subcommand) of a
// `from` stage whose cursor sits on a field slot answered by the
// stage's OWN file (e.g. parquet -columns). Derived (DFC116 F4): the
// cursor's flag spec declares FieldsFromFlag("FILE") and the engine's
// parse binds the FILE positional — this replaces a hand-walker that
// kept its own copy of from's flag arities (the valueFlags map),
// which silently misclassified any newly added value-taking flag.
func fromOwnFileFieldSlot(stage string, tree *cf.Command) (string, string) {
	args, pos, ok := stageCursorArgs(stage)
	if !ok {
		return "", ""
	}
	ctx, path := tree.AnalyzeCursor(args, pos)
	if len(path) == 0 || path[0] != "from" {
		return "", ""
	}
	if ctx.FlagSpec == nil || ctx.FlagSpec.FieldsFromFlag != "FILE" {
		return "", ""
	}
	// FILE is variadic on from parquet (several files share one schema,
	// so the first names it) and single elsewhere.
	files := parquetFileArgs(ctx.GlobalFlags["FILE"])
	if len(files) == 0 {
		return "", ""
	}
	file := files[0]
	fmtSub := ""
	if len(path) > 1 {
		fmtSub = path[1]
	}
	return file, fmtSub
}

// stageCursorArgs converts a stage's text (ending at the cursor) into
// the argv/pos shape AnalyzeCursor takes: argv minus the program
// word, ending with the word under the cursor ("" after a trailing
// space, as COMP_WORDS has it); pos = the COMP_WORDS cursor index.
func stageCursorArgs(stage string) ([]string, int, bool) {
	toks := tokenizeStage(stage)
	if len(toks) < 2 || toks[0] != "ssql" {
		return nil, 0, false
	}
	pos := len(toks) - 1
	if strings.HasSuffix(stage, " ") || strings.HasSuffix(stage, "\t") {
		// The cursor is on a new empty word, which COMP_WORDS carries:
		// without it the engine reads the slot before (the result name
		// of `-lowest-sum mins ` looked like its field).
		toks = append(toks, "")
		pos = len(toks) - 1
	}
	return toks[1:], pos, true
}

// exprFunctionCandidates names what the cursor may be on in an
// expression argument cut at the cursor, most specific first: the
// identifier being typed or just finished (`upper`, `upper(`), then the
// innermost call the cursor is inside (`bucket(ts, ` → bucket). The
// caller keeps the first that is a known function — `upper(trim(name`
// yields [name trim], and name is a field, so trim's entry is shown.
func exprFunctionCandidates(uptoCursor string) []string {
	var out []string
	isIdent := func(c byte) bool {
		return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
	}
	identBefore := func(end int) string {
		start := end
		for start > 0 && isIdent(uptoCursor[start-1]) {
			start--
		}
		name := uptoCursor[start:end]
		if name == "" || (name[0] >= '0' && name[0] <= '9') {
			return ""
		}
		return name
	}
	s := strings.TrimRight(uptoCursor, " \t")
	// A name at (or just before an open paren at) the cursor.
	if strings.HasSuffix(s, "(") {
		if name := identBefore(len(s) - 1); name != "" {
			out = append(out, name)
		}
		s = s[:len(s)-1] // the call it opens is not "around" the cursor
	} else if len(s) > 0 && isIdent(s[len(s)-1]) {
		if name := identBefore(len(s)); name != "" {
			out = append(out, name)
		}
	}
	// Then the innermost unclosed call around the cursor.
	depth := 0
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			if depth == 0 {
				if name := identBefore(i); name != "" {
					out = append(out, name)
				}
				return out
			}
			depth--
		}
	}
	return out
}

