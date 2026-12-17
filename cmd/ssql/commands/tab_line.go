package commands

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	ssql "github.com/rosscartlidge/ssql/v4"
)

// Tab with the whole line (DFC176 phase 4). bash's completion sees only the
// current command, so at a field or value slot fed by a pipe Tab answers a
// placeholder (Use-Ctrl-X-f) and Ctrl-X f does the work. zsh's completion
// script passes the line up to the cursor (autocli's AUTOCLI_LINE, read as
// cf.LineEnv), so there Tab can answer for real:
//
//   - a value slot: the upstream's values, sampled as Ctrl-X f samples
//     them (ValueSample: only ssql commands that write nothing, 10 k
//     records, 2 s, else the source file);
//   - a field slot: the upstream's schema, run here only when every
//     command in it is ssql and writes nothing (upstreamSafeToRun), within
//     valueSampleTimeout.
//
// Anything else keeps the placeholder, and Ctrl-X f, which runs the
// upstream in the user's own shell, still completes it.

// HandleLineCompletion answers `-complete POS ARGS…` when the shell gave
// the line; handled is false otherwise, and autocli answers as usual.
func HandleLineCompletion(args []string, root func() *cf.Command) (stdout string, handled bool) {
	line := os.Getenv(cf.LineEnv)
	if len(args) < 2 || args[0] != "-complete" || line == "" {
		return "", false
	}
	pos, err := strconv.Atoi(args[1])
	if err != nil {
		return "", false
	}
	cands := lineCompletion(root(), args[2:], pos, line)
	if cands == nil {
		return "", false
	}
	return strings.Join(cands, "\n") + "\n", true
}

// lineCompletion is the candidates for args at pos given the line up to
// the cursor, or nil when autocli's own answer stands.
func lineCompletion(root *cf.Command, args []string, pos int, line string) []string {
	plain := completeWithCache(root, args, pos, "")
	partial := ""
	if pos >= 1 && pos <= len(args) {
		partial = args[pos-1]
	}
	switch {
	case onlyToken(plain, ValueHintToken):
		src := ValueSample(line, root)
		if src == "" {
			return nil
		}
		var vals []string
		for _, v := range completeWithCache(root, args, pos, src) {
			if !completionNoise(v) && strings.HasPrefix(v, partial) {
				vals = append(vals, v)
			}
		}
		if len(vals) == 0 {
			return nil
		}
		return vals
	case onlyToken(plain, FieldHintToken):
		var names []string
		for _, f := range upstreamFieldNames(CompleteSource(line, root)) {
			if strings.HasPrefix(f, partial) {
				names = append(names, f)
			}
		}
		if len(names) == 0 {
			return nil
		}
		return names
	}
	return nil
}

// onlyToken reports whether cands is exactly the one placeholder.
func onlyToken(cands []string, token string) bool {
	return len(cands) == 1 && cands[0] == token
}

// upstreamFieldNames is the schema src produces, from a schema-mode run
// of it into `ssql generate schema`, or nil when src may not run here,
// fails or takes longer than valueSampleTimeout.
func upstreamFieldNames(src string) []string {
	if src == "" || !upstreamSafeToRun(src) {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), valueSampleTimeout)
	defer cancel()
	// Ctrl-X f's run (keypress.go), with ssql itself as the generator.
	cmd := exec.CommandContext(ctx, "bash", "-c", "(export SSQL_MODE=schema; "+src+") 2>/dev/null | "+ssql.ShellQuote(self)+" generate schema")
	cmd.Env = append(os.Environ(), "SSQL_MODE=", "SSQLGO=")
	var out bytes.Buffer
	cmd.Stdout = &out
	inOwnProcessGroup(cmd)
	if err := cmd.Run(); err != nil || ctx.Err() != nil {
		return nil
	}
	var names []string
	for _, f := range strings.Split(out.String(), "\n") {
		if f = strings.TrimSpace(f); f != "" {
			names = append(names, f)
		}
	}
	return names
}
