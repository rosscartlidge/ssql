package commands

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	cf "github.com/rosscartlidge/autocli/v4"
)

// needsShellQuote: a value the shell would split or expand, which a
// completion inserts single-quoted (the Ctrl-X f rule; the language
// server uses it too). Here, not in lsp.go, because the slim build
// (playground, WebVM) has keypress and not the language server.
var needsShellQuote = regexp.MustCompile(`[^A-Za-z0-9._/:@%+=,-]`)

// The -keypress protocol (DFC176): what one ssql key does to the line,
// decided here, so a shell's key binding is glue that reads the line,
// asks, and applies the answer. bash's glue is the *KeybindingScript
// emitters; a zsh twin needs only its own glue. Before 2026-12-16 the
// logic (placeholder stripping, the value or field phase, quoting, the
// common prefix, the messages) was ~150 lines of bash a second shell
// would have had to copy.
//
//	ssql -keypress ACTION POINT LINE
//	ssql -keypress ACTION -continue RC ERRFILE POINT LINE   (stdin: RUN's output)
//
// POINT is the cursor in characters, as bash's READLINE_POINT and zsh's
// CURSOR count. The answer is shell assignments both shells eval (each
// value $'…'-quoted), all optional:
//
//	_ssql_set=1 _ssql_line=… _ssql_point=N   the new line and cursor
//	_ssql_how=list|page _ssql_show=…          text to show: a candidate list
//	                                          under the prompt, or a page
//	                                          (popup, pager or inline)
//	_ssql_run=… _ssql_src=…                   a command to run in the user's
//	                                          shell ($_ssql_src is the
//	                                          pipeline text it evals); its
//	                                          stdout, exit status and stderr
//	                                          file go back with -continue
//	_ssql_prefix=… _ssql_seg=… _ssql_suffix=… Ctrl-X r's split of the line
//
// Running the user's pipeline stays in the user's shell: its directory,
// its process substitutions, a non-ssql producer, exactly as the bash
// `eval "$src"` did.
//
// ACTION is one of field, optimise, help, keys, go, run, edit; an unknown
// one fails loudly.

// keypressReply is one answer; shell renders it.
type keypressReply struct {
	set   bool
	line  string
	point int // characters
	how   string
	show  string
	run   string
	vars  [][2]string // further assignments, in order
}

func (r *keypressReply) setLine(line string, point int) {
	r.set, r.line, r.point = true, line, point
}

func (r *keypressReply) page(text string) { r.how, r.show = "page", text }

func (r *keypressReply) addVar(name, value string) {
	r.vars = append(r.vars, [2]string{name, value})
}

// shell is the reply as assignments for bash or zsh to eval.
func (r keypressReply) shell() string {
	var b strings.Builder
	if r.set {
		fmt.Fprintf(&b, "_ssql_set=1 _ssql_line=%s _ssql_point=%d\n", ansiQuote(r.line), r.point)
	}
	if r.how != "" {
		fmt.Fprintf(&b, "_ssql_how=%s _ssql_show=%s\n", r.how, ansiQuote(r.show))
	}
	for _, v := range r.vars {
		fmt.Fprintf(&b, "%s=%s\n", v[0], ansiQuote(v[1]))
	}
	if r.run != "" {
		fmt.Fprintf(&b, "_ssql_run=%s\n", ansiQuote(r.run))
	}
	return b.String()
}

// ansiQuote quotes s as $'…', which bash and zsh both read: a newline or
// a quote inside stays one word, and nothing in it expands.
func ansiQuote(s string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\':
			b.WriteString(`\\`)
		case c == '\'':
			b.WriteString(`\'`)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\t':
			b.WriteString(`\t`)
		case c < 0x20 || c == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// HandleKeypress answers `-keypress …`; handled is false for any other
// argv. stdin is read only by -continue.
func HandleKeypress(args []string, root func() *cf.Command, stdin io.Reader) (stdout, stderr string, code int, handled bool) {
	if len(args) == 0 || args[0] != "-keypress" {
		return "", "", 0, false
	}
	usage := "usage: ssql -keypress ACTION POINT LINE | ssql -keypress ACTION -continue RC ERRFILE POINT LINE\n"
	if len(args) < 4 {
		return "", usage, 2, true
	}
	action, rest := args[1], args[2:]
	k := keypress{root: root}
	if rest[0] == "-continue" {
		if len(rest) != 5 {
			return "", usage, 2, true
		}
		rc, err := strconv.Atoi(rest[1])
		if err != nil {
			return "", fmt.Sprintf("ssql -keypress: invalid exit status %q\n", rest[1]), 2, true
		}
		k.cont, k.rc = true, rc
		if rest[2] != "" {
			if b, err := os.ReadFile(rest[2]); err == nil {
				k.errText = strings.TrimRight(string(b), "\n")
			}
		}
		out, _ := io.ReadAll(stdin)
		k.out = strings.TrimRight(string(out), "\n")
		rest = rest[3:]
	} else if len(rest) != 2 {
		return "", usage, 2, true
	}
	point, err := strconv.Atoi(rest[0])
	if err != nil {
		return "", fmt.Sprintf("ssql -keypress: invalid point %q\n", rest[0]), 2, true
	}
	k.line = rest[1]
	k.point = max(0, min(point, utf8.RuneCountInString(k.line)))
	do, ok := keypressActions[action]
	if !ok {
		return "", fmt.Sprintf("ssql -keypress: unknown action %q (field, optimise, help, keys, go, run, edit)\n", action), 2, true
	}
	return do(&k).shell(), "", 0, true
}

// keypress is one request: the line, the cursor, and on -continue what
// the shell's run of _ssql_run produced.
type keypress struct {
	root    func() *cf.Command
	line    string
	point   int
	cont    bool
	rc      int
	out     string // the run's stdout, trailing newlines trimmed as $(…) does
	errText string // its stderr
}

var keypressActions = map[string]func(*keypress) keypressReply{
	"field":    (*keypress).field,
	"optimise": (*keypress).optimise,
	"help":     (*keypress).help,
	"keys":     (*keypress).keys,
	"go":       (*keypress).goCode,
	"run":      (*keypress).run,
	"edit":     (*keypress).edit,
}

// before is the line up to the cursor.
func (k *keypress) before() string {
	return string([]rune(k.line)[:k.point])
}

// insertAt puts text at the cursor and moves the cursor past it.
func (r *keypressReply) insertAt(line string, point int, text string) {
	rs := []rune(line)
	r.setLine(string(rs[:point])+text+string(rs[point:]), point+utf8.RuneCountInString(text))
}

// cursorPartial is the word being typed: the text after the last space or
// pipe before the cursor (bash's ${line##*[ |]}).
func cursorPartial(before string) string {
	return before[strings.LastIndexAny(before, " |")+1:]
}

// field is Ctrl-X f: complete a field value from the upstream's sample
// when the cursor is on a value slot, else a field name from the
// upstream's schema (asked of the shell: _ssql_run, then -continue).
func (k *keypress) field() keypressReply {
	var r keypressReply
	if k.cont {
		return k.fieldNames()
	}
	before := k.before()
	partial := cursorPartial(before)
	// Tab inserts a placeholder where it cannot see the pipeline (and bash
	// adds a space after it): delete it and complete for real. The value
	// token first — it ends with the field token, so the shorter match
	// would leave "Values-" behind.
	cut := 0
	for _, ph := range []string{ValueHintToken, FieldHintToken} {
		if partial == ph {
			cut = utf8.RuneCountInString(ph)
			break
		}
		if partial == "" && strings.HasSuffix(before, ph+" ") {
			cut = utf8.RuneCountInString(ph) + 1
			break
		}
	}
	if cut > 0 {
		rs := []rune(k.line)
		k.line = string(rs[:k.point-cut]) + string(rs[k.point:])
		k.point -= cut
		r.setLine(k.line, k.point)
		before, partial = k.before(), ""
	}
	root := k.root()
	// The value phase: where Tab answers the value placeholder (no source
	// at hand), complete values from a sample of the upstream's output.
	if stage := CursorTopLevelStage(before); strings.HasPrefix(stage, "ssql") {
		words := strings.Fields(stage)
		args := append([]string{}, words[1:]...)
		pos := len(words) - 1
		if strings.TrimRight(stage, " \t\n") != stage {
			pos = len(words)
			args = append(args, "")
		}
		// Probe with no sampling source: the placeholder appears only then.
		if slices.Contains(completeWithCache(root, args, pos, ""), ValueHintToken) {
			src := ValueSample(before, root)
			if src == "" {
				return r
			}
			vpartial := strings.TrimPrefix(partial, "'")
			// A quote typed by hand opens the value: complete what follows
			// it (the bash version passed the quote on and matched nothing).
			if len(args) > 0 {
				args[len(args)-1] = strings.TrimPrefix(args[len(args)-1], "'")
			}
			var vals []string
			for _, v := range completeWithCache(root, args, pos, src) {
				if completionNoise(v) {
					continue
				}
				if strings.HasPrefix(v, vpartial) {
					vals = append(vals, v)
				}
			}
			switch len(vals) {
			case 0:
				// A value slot with no values offers nothing: a field name is
				// never a value (Ross, 2026-11-02).
			case 1:
				v := vals[0]
				if needsShellQuote.MatchString(v) {
					// A value the shell would split or expand replaces the typed
					// partial, single-quoted, so it parses as one argument.
					rs := []rune(k.line)
					start := k.point - utf8.RuneCountInString(partial)
					q := "'" + strings.ReplaceAll(v, "'", `'\''`) + "' "
					r.setLine(string(rs[:start])+q+string(rs[k.point:]), start+utf8.RuneCountInString(q))
				} else {
					r.insertAt(k.line, k.point, trimRunes(v, vpartial)+" ")
				}
			default:
				ins := trimRunes(commonPrefix(vals), vpartial)
				if needsShellQuote.MatchString(ins) {
					ins = "" // never insert a prefix the shell would mangle
				}
				if ins != "" {
					r.insertAt(k.line, k.point, ins)
				}
				r.how, r.show = "list", strings.Join(vals, " ")
			}
			return r
		}
	}
	// The field phase: the schema of the command feeding the cursor (paren
	// aware: a pipe inside <(…), a join's right side; cursor_context.go),
	// run by the shell in schema mode.
	src := CompleteSource(before, root)
	if src == "" {
		return r
	}
	r.addVar("_ssql_src", src)
	r.run = `(export SSQL_MODE=schema; eval "$_ssql_src") 2>/dev/null | command ssql generate schema 2>/dev/null`
	return r
}

// fieldNames is Ctrl-X f's second half: the upstream's field names (one
// per line on stdin) matched against the word being typed.
func (k *keypress) fieldNames() keypressReply {
	var r keypressReply
	partial := cursorPartial(k.before())
	var matches []string
	for _, f := range strings.Split(k.out, "\n") {
		if f != "" && strings.HasPrefix(f, partial) {
			matches = append(matches, f)
		}
	}
	switch len(matches) {
	case 0:
	case 1:
		r.insertAt(k.line, k.point, trimRunes(matches[0], partial)+" ")
	default:
		if ins := trimRunes(commonPrefix(matches), partial); ins != "" {
			r.insertAt(k.line, k.point, ins)
		}
		r.how, r.show = "list", strings.Join(matches, " ")
	}
	return r
}

// optimise is Ctrl-X o: the line rewritten by `generate ssql -as-written`,
// run by the shell under SSQL_MODE=record. -as-written keeps the rewrite in
// the user's terms, as explore and serve do: without it every from gained
// the zone it resolved (`-tz Australia/Sydney`; Peter, 2026-12-18).
func (k *keypress) optimise() keypressReply {
	var r keypressReply
	if !strings.Contains(k.line, "ssql") {
		return r
	}
	if !k.cont {
		r.addVar("_ssql_src", k.line)
		r.run = `(export SSQL_MODE=record; eval "$_ssql_src") 2>/dev/null | command ssql generate ssql -as-written 2>/dev/null`
		return r
	}
	if k.out != "" && k.out != k.line {
		r.setLine(k.out, utf8.RuneCountInString(k.out))
	}
	return r
}

// help is Ctrl-X h: help for the word under the cursor.
func (k *keypress) help() keypressReply {
	var r keypressReply
	before := k.before()
	if !strings.HasPrefix(CursorTopLevelStage(before), "ssql") {
		return r
	}
	out, errOut, code, _ := HandleCursorProtocol([]string{"-help-at-cursor", before}, k.root)
	text := strings.TrimRight(out+errOut, "\n")
	if code != 0 || text == "" {
		if text == "" {
			text = "<no output>"
		}
		text = "ssql: no help available here\n\n" + text
	}
	r.page(text)
	return r
}

// keys is Ctrl-X ?: the key list.
func (k *keypress) keys() keypressReply {
	var r keypressReply
	r.page(keyBindingsHelpFor(os.Getenv("SSQL_SHELL"))) // zsh's glue says SSQL_SHELL=zsh
	return r
}

// goCode is Ctrl-X g: the typed Go the line's ssql stages generate, from
// the shell's run of them under SSQL_MODE=typed.
func (k *keypress) goCode() keypressReply {
	var r keypressReply
	if !strings.Contains(k.line, "ssql") {
		return r
	}
	if !k.cont {
		prefix, seg, suffix, err := SplitPipeline(k.line)
		if err != nil || seg == "" {
			why := strings.TrimRight(prefix+"\n"+seg+"\n"+suffix, "\n")
			if err != nil {
				why = fmt.Sprintf("ssql: %v", err)
			}
			r.page("ssql: cannot generate Go for this line\n\n" + why)
			return r
		}
		r.addVar("_ssql_src", seg)
		r.run = `(export SSQL_MODE=typed; eval "$_ssql_src") | command ssql generate go`
		return r
	}
	if k.rc != 0 || k.out == "" {
		msg := cleanCodegenErr(k.errText)
		if msg == "" {
			msg = "<no output — is this a complete ssql pipeline?>"
		}
		r.page("ssql: cannot generate Go for this pipeline\n\n" + msg)
		return r
	}
	r.page(k.out)
	return r
}

// run is Ctrl-X r's first step: the line split into the shell prefix,
// the ssql stages to compile, and the shell suffix. Compiling, running
// and timing stay in the shell — they run the user's pipeline.
func (k *keypress) run() keypressReply {
	var r keypressReply
	if !strings.Contains(k.line, "ssql") {
		return r
	}
	prefix, seg, suffix, err := SplitPipeline(k.line)
	if err != nil {
		r.page(fmt.Sprintf("ssql: cannot compile this line\n\nssql: %v", err))
		return r
	}
	r.addVar("_ssql_prefix", prefix)
	r.addVar("_ssql_seg", seg)
	r.addVar("_ssql_suffix", suffix)
	return r
}

// edit is the editor key's rewrite: the ssql pipeline laid out one stage
// to a line (PrettyLine); a line it cannot lay out stays as it is.
func (k *keypress) edit() keypressReply {
	var r keypressReply
	if !strings.Contains(k.line, "ssql") {
		return r
	}
	if pretty, err := PrettyLine(k.line, k.root(), PrettyLineWidth); err == nil && pretty != "" {
		r.setLine(pretty, utf8.RuneCountInString(pretty))
	}
	return r
}

// cleanCodegenErr drops the generic "code generation failed" lines a
// failing stage's successors add, keeping the stage's own message; if
// nothing else is left, the first line.
func cleanCodegenErr(msg string) string {
	var kept []string
	for _, l := range strings.Split(msg, "\n") {
		if strings.Contains(l, "reading code fragments: code generation failed") ||
			strings.Contains(l, "assembling code fragments: no code fragments") {
			continue
		}
		kept = append(kept, l)
	}
	if s := strings.TrimRight(strings.Join(kept, "\n"), "\n"); s != "" {
		return s
	}
	first, _, _ := strings.Cut(msg, "\n")
	return first
}

// completeWithCache is autocli's completion of args at pos (the program
// name at 0, not in args) with AUTOCLI_CACHE_FILE set to cache for the
// call: the sampling source value completers read ("" for none).
func completeWithCache(root *cf.Command, args []string, pos int, cache string) []string {
	prev, had := os.LookupEnv("AUTOCLI_CACHE_FILE")
	os.Setenv("AUTOCLI_CACHE_FILE", cache)
	defer func() {
		if had {
			os.Setenv("AUTOCLI_CACHE_FILE", prev)
		} else {
			os.Unsetenv("AUTOCLI_CACHE_FILE")
		}
	}()
	c, err := root.Complete(args, pos)
	if err != nil {
		return nil
	}
	return c
}

// completionNoise is a completion line that is not a candidate: empty, a
// directive, a <hint>, or a placeholder.
func completionNoise(v string) bool {
	return v == "" || v == FieldHintToken || v == ValueHintToken || strings.HasPrefix(v, "{") ||
		(strings.HasPrefix(v, "<") && strings.HasSuffix(v, ">"))
}

// commonPrefix is the longest common prefix of words, in whole characters.
func commonPrefix(words []string) string {
	p := []rune(words[0])
	for _, w := range words[1:] {
		wr := []rune(w)
		n := 0
		for n < len(p) && n < len(wr) && p[n] == wr[n] {
			n++
		}
		p = p[:n]
	}
	return string(p)
}

// trimRunes is s without its first len(prefix) characters (bash's
// ${s:${#prefix}}).
func trimRunes(s, prefix string) string {
	rs := []rune(s)
	n := min(utf8.RuneCountInString(prefix), len(rs))
	return string(rs[n:])
}
