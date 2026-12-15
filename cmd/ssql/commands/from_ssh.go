package commands

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/version"
)

func registerFromSSH(cmd *cf.SubcommandBuilder) {
	zoneFlag(cmd.Subcommand("ssh")).
		Description("Read from a remote file via SSH.").
		Example("ssql from ssh server /data/logs.csv | ssql to table", "Read remote CSV").
		Example("ssql from ssh server /data/logs.csv -- where -if status eq error", "Push filter to remote").
		Example("ssql from ssh server /data/logs.csv -- where -if age gt 25 + group-by -field dept -count", "Push multi-step pipeline to remote").
		Flag("HOST").
		String().
		CompleterFunc(completeSSHHost).
		Global().
		Help("SSH host (from ~/.ssh/config or user@host)").
		Done().
		Flag("PATH").
		String().
		CompleterFunc(completeSSHPath).
		Global().
		Help("Remote file path").
		Done().
		Flag("-gpu").
		Bool().
		Global().
		Default(false).
		Help("Use ssql_gpu on the remote machine").
		Done().
		Flag("-remote-bin").
		String().
		Global().
		Default("").
		Help("Absolute path of ssql on the remote host (default: resolved there from /usr/bin, /usr/local/bin, ~/go/bin, ~/.local/bin)").
		Done().
		Flag("-generate", "-g").
		Bool().
		Global().
		Default(false).
		Help("Generate Go code instead of executing").
		Done().
		Handler(func(ctx *cf.Context) error {
			if err := resolveFromZone(ctx); err != nil {
				return err
			}
			host, _ := ctx.GlobalFlags["HOST"].(string)
			path, _ := ctx.GlobalFlags["PATH"].(string)
			gpu, _ := ctx.GlobalFlags["-gpu"].(bool)
			generate, _ := ctx.GlobalFlags["-generate"].(bool)
			remoteBinOverride, err := remoteBinFlag(ctx)
			if err != nil {
				return err
			}
			remoteBin := sshRemoteBin(gpu, remoteBinOverride)

			if host == "" || path == "" {
				return fmt.Errorf("usage: ssql from ssh HOST PATH [-- <remote-pipeline>]")
			}
			if schemaMode() {
				// The remote file's schema, asked of the remote ssql (it
				// answered nothing before; DFC149 §4.5 with catalogs).
				sch, err := shardSchema(ssql.CatalogEntry{Host: host, Path: path}, remoteBin, ssql.SplitOnPlus(ctx.RemainingArgs))
				if err != nil {
					return err
				}
				return writeSchemaModeOutputTyped(os.Stdout, sch.Fields, sch.Types)
			}

			// If RemainingArgs present (after --), it's a push-down pipeline.
			// In codegen mode (SSQLGO set), the generated Go ships the
			// .ssql script to the remote and runs ssql generate go -script
			// -run there — so local and remote run the same mode. In CLI
			// mode, it's the v4.27 baseline: ssql … | ssql … chain on the
			// remote.
			if len(ctx.RemainingArgs) > 0 {
				if shouldGenerate(generate) {
					if typedMode() {
						return generateFromSSHTypedCode(host, path, remoteBin, ctx.RemainingArgs)
					}
					return generateFromSSHRemoteCode(host, path, remoteBin, ctx.RemainingArgs)
				}
				return executeFromSSHRemote(host, path, remoteBin, ctx.RemainingArgs)
			}

			// Simple remote read
			if shouldGenerate(generate) {
				if typedMode() {
					return generateFromSSHTypedCode(host, path, remoteBin, nil)
				}
				return generateFromSSHCode(host, path, remoteBin)
			}
			return executeFromSSH(host, path, remoteBin)
		}).
		Done()
}

// completeSSHHost completes SSH host names from ~/.ssh/config and warms
// the connection when a single host is matched.
func completeSSHHost(ctx cf.CompletionContext) ([]string, error) {
	hosts := parseSSHConfigHosts()
	if len(hosts) == 0 {
		return []string{"<host>"}, nil
	}

	var matches []string
	partial := strings.ToLower(ctx.Partial)
	for _, h := range hosts {
		if strings.HasPrefix(strings.ToLower(h), partial) {
			matches = append(matches, h)
		}
	}

	// Single match — warm the SSH connection in the background
	if len(matches) == 1 {
		exec.Command("ssh", "-o", "ConnectTimeout=3", "-N", "-f", matches[0]).Start()
	}

	if len(matches) == 0 {
		return []string{"<host>"}, nil
	}
	return matches, nil
}

// parseSSHConfigHosts reads Host entries from ~/.ssh/config.
func parseSSHConfigHosts() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	f, err := os.Open(home + "/.ssh/config")
	if err != nil {
		return nil
	}
	defer f.Close()

	var hosts []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(strings.ToLower(line), "host ") {
			for _, h := range strings.Fields(line)[1:] {
				// Skip wildcards and patterns
				if strings.ContainsAny(h, "*?") {
					continue
				}
				hosts = append(hosts, h)
			}
		}
	}
	return hosts
}

// completeSSHPath completes the PATH arg for `from ssh`. We can't cheaply
// enumerate remote files, so this just echoes the partial.
//
// It used to SSH-fetch the remote header (`head -1`) to seed a downstream
// field-NAME cache. That cross-pipe name cache was removed (it went stale the
// moment the pipeline renamed/aggregated/joined and then completed the wrong
// names) — so the remote round-trip is gone too. Field names downstream now
// come from the pipeline-aware path, e.g. ssql's Ctrl-X f binding.
func completeSSHPath(ctx cf.CompletionContext) ([]string, error) {
	if ctx.Partial == "" {
		return []string{"<remote-path>"}, nil
	}
	return []string{ctx.Partial}, nil
}

// executeFromSSH runs a simple remote read via SSH. remoteBin is a bare
// name (resolved on the remote) or the -remote-bin absolute path.
func executeFromSSH(host, path, remoteBin string) error {
	remoteCmd := ssql.BuildRemoteCommand(remoteBin, path, "", nil)
	return runSSHAndStreamJSONL(host, remoteCmd)
}

// executeFromSSHRemote runs a remote pipeline via SSH with push-down.
func executeFromSSHRemote(host, path, remoteBin string, pipelineArgs []string) error {
	remoteCmd := ssql.BuildRemoteCommand(remoteBin, path, "", ssql.SplitOnPlus(pipelineArgs))
	return runSSHAndStreamJSONL(host, remoteCmd)
}

// buildRemoteSSQLScript turns a from-ssh-pushdown invocation into a
// multi-line .ssql script:
//
//	ssql from PATH
//	| ssql STAGE1
//	| ssql STAGE2
//	...
//
// Path and per-stage args are quoted with ssql.ShellQuote — the
// script is exec'd by bash on the remote, so the same quoting rules
// the existing BuildRemoteCommand uses apply.
//
// As of v4.41.2 the JSONL fallback in the typed assembler emits a
// {"_schema":...} header inferred from the typed output type and
// uses lowercase CSV-style field names — same wire format the
// baseline `--` pushdown produces — so we no longer need to
// auto-append `| ssql to jsonl`. The script ends naturally at the
// user's last stage.
func buildRemoteSSQLScript(path string, pipelineGroups [][]string) string {
	var sb strings.Builder
	// `# require: vX.Y.Z` lets the remote `ssql generate go -script`
	// pre-flight check refuse the script if the remote ssql is older
	// than the local one that produced it. Without this, version skew
	// surfaces as a confusing mid-pipeline failure (a stage uses a
	// flag the remote doesn't know). With it the remote errors at
	// load time with a clear "this ssql (vA) needs vB or newer".
	sb.WriteString("# require: v")
	sb.WriteString(version.Version)
	sb.WriteString("\n")
	sb.WriteString("ssql from ")
	sb.WriteString(ssql.ShellQuote(path))
	if z := ssql.StreamZoneName(); z != "" {
		sb.WriteString(" -tz " + ssql.ShellQuote(z)) // the local pipeline's zone (DFC147 §5.7)
	}
	sb.WriteString("\n")
	for _, group := range pipelineGroups {
		sb.WriteString("| ssql ")
		for i, arg := range group {
			if i > 0 {
				sb.WriteString(" ")
			}
			sb.WriteString(ssql.ShellQuote(arg))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// runSSHAndStreamJSONL executes an SSH command and streams JSONL output.
func runSSHAndStreamJSONL(host, remoteCmd string) error {
	cmd := exec.Command("ssh", host, remoteCmd)
	cmd.Stderr = os.Stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("ssh pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ssh start: %w", err)
	}

	records := readJSONSchemaAware(stdout)
	writeErr := writeWithInferredSchema(records, writeWithInferredSchemaOptions{})

	waitErr := cmd.Wait()
	if writeErr != nil {
		return writeErr
	}
	if waitErr != nil {
		return fmt.Errorf("ssh: %w", waitErr)
	}
	return nil
}

// sshRemoteBin returns the binary to run on the remote: the -remote-bin
// override (an absolute path) when given, else the bare name, which
// ssql.RemoteBinPrologue resolves on the remote from the places each
// install method uses (/usr/bin, /usr/local/bin, ~/go/bin, ~/.local/bin).
// Uses full path to prevent PATH manipulation attacks on remote machines.
func sshRemoteBin(gpu bool, override string) string {
	if override != "" {
		return override
	}
	if gpu {
		return "ssql_gpu"
	}
	return "ssql"
}

// remoteBinFlag reads and validates -remote-bin: empty, or an absolute
// path (the shell-injection rule: nothing on the remote may depend on
// that shell's PATH).
func remoteBinFlag(ctx *cf.Context) (string, error) {
	v, _ := ctx.GlobalFlags["-remote-bin"].(string)
	if v != "" && !strings.HasPrefix(v, "/") {
		return "", fmt.Errorf("-remote-bin must be an absolute path on the remote host, got %q", v)
	}
	return v, nil
}

// sshPlainLandingCode renders the Record-mode landing for a simple
// SSH remote read: exec ssh, stream the remote JSONL into outVar as
// iter.Seq[ssql.Record]. Shared by the record generator (outVar
// "records") and the typed generator (outVar "recordsRaw", converted
// downstream).
func sshPlainLandingCode(host, path, remoteBin, outVar string) (string, []string, []lib.CodeParam) {
	params := []lib.CodeParam{
		{Name: "host", Default: host, Help: "SSH host", VarName: "flagHost"},
		{Name: "path", Default: path, Help: "remote file path", VarName: "flagPath"},
	}

	code := fmt.Sprintf(`remoteCmd := ssql.BuildRemoteCommand(%q, *flagPath, "", nil)
	sshCmd := exec.Command("ssh", *flagHost, remoteCmd)
	sshCmd.Stderr = os.Stderr
	sshStdout, err := sshCmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("%%w", err)
	}
	if err := sshCmd.Start(); err != nil {
		return fmt.Errorf("%%w", err)
	}
	defer sshCmd.Wait()
	%s := ssql.ReadJSONLFromReader(sshStdout)`, remoteBin, outVar)

	imports := []string{"fmt", "os", "os/exec"}
	return code, imports, params
}

// generateFromSSHCode generates Go code for SSH remote read.
func generateFromSSHCode(host, path, remoteBin string) error {
	code, imports, params := sshPlainLandingCode(host, path, remoteBin, "records")
	frag := fromInitFragment("records", code, imports)
	frag.Params = params
	return lib.WriteCodeFragment(frag)
}

// generateFromSSHRemoteCode emits an init fragment that runs the
// pushdown pipeline on the remote host. v4.42 codegen-symmetric
// design (see remote-go-execution-proposal.md rev 4):
//
// The generated Go embeds the .ssql script as a `const` string and
// inlines a small ssh-and-cat-and-run helper. Whatever mode SSQLGO
// is at codegen time (record/typed/parallel) is propagated to the
// remote via `ssql generate go -script -mode $mode -run`. So:
//
//	(SSQLGO=record …) | ssql generate go -run   →  remote runs record-mode Go
//	(SSQLGO=typed  …) | ssql generate go -run   →  remote runs typed-parallel Go
//
// Local-side, the fragment produces an `iter.Seq[ssql.Record]` from
// the remote's JSONL output (parsed via ssql.ReadJSONLFromReader,
// which strips the `{"_schema":…}` header the remote emits via the
// v4.41.2 schema-aware JSONL fallback). Downstream local stages
// see the same wire shape they would in the v4.27 baseline path.
//
// Self-contained: the .ssql script is baked into the generated
// source as a const, so the resulting binary is a single artifact
// — no sibling files to ship.
func generateFromSSHRemoteCode(host, path, remoteBin string, pipelineArgs []string) error {
	// The remote runs `ssql generate go` whatever -gpu says: ssql_gpu
	// vs ssql is a runtime choice on the remote, not something the
	// generator picks — so only a -remote-bin PATH carries through.
	if !strings.HasPrefix(remoteBin, "/") {
		remoteBin = "ssql"
	}
	code, imports, params := sshScriptLandingCode(host, path, remoteBin, pipelineArgs, "records")
	frag := fromInitFragment("records", code, imports)
	frag.Params = params
	return lib.WriteCodeFragment(frag)
}

// sshScriptLandingCode renders the Record-mode landing for a
// pushed-down SSH pipeline: ship the embedded .ssql script to the
// remote, run it there via `ssql generate go -script -mode … -run`,
// and stream the remote JSONL into outVar as iter.Seq[ssql.Record].
// Shared by the record generator (outVar "records") and the typed
// generator (outVar "recordsRaw", converted downstream).
func sshScriptLandingCode(host, path, remoteBin string, pipelineArgs []string, outVar string) (string, []string, []lib.CodeParam) {
	pipelineGroups := ssql.SplitOnPlus(pipelineArgs)
	script := buildRemoteSSQLScript(path, pipelineGroups)
	remoteMode := pipelineModeFromEnv()

	params := []lib.CodeParam{
		{Name: "host", Default: host, Help: "SSH host", VarName: "flagHost"},
		// path stays embedded in the script (which is a const), but
		// we still expose -input so users can override at runtime
		// (e.g. when the binary is pointed at a different remote
		// file with the same schema).
	}

	// Indent each line of the .ssql script for the Go raw-string
	// literal. We use a backtick-delimited string for clarity.
	scriptLiteral := "`" + strings.TrimRight(script, "\n") + "`"

	// The remote command: `trap 'rm -f X' EXIT; cat > X && ssql
	// generate go -script X -mode $mode -run`. Built at runtime so
	// the temp path is unique per invocation.
	code := fmt.Sprintf(`const remoteSSQLScript = %s
	const remoteSSQLMode = %q
	remoteSSQLPath := fmt.Sprintf("/tmp/ssql-remote-%%d-%%d.ssql", os.Getpid(), time.Now().UnixNano())
	remoteSSQLCmd := ssql.RemoteScriptCommand(%q, remoteSSQLPath, remoteSSQLMode)
	sshCmd := exec.Command("ssh", "-o", "BatchMode=yes", *flagHost, remoteSSQLCmd)
	sshCmd.Stdin = strings.NewReader(remoteSSQLScript)
	sshCmd.Stderr = os.Stderr
	sshStdout, err := sshCmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("%%w", err)
	}
	if err := sshCmd.Start(); err != nil {
		return fmt.Errorf("%%w", err)
	}
	defer sshCmd.Wait()
	%s := ssql.ReadJSONLFromReader(sshStdout)`, scriptLiteral, remoteMode, remoteBin, outVar)

	imports := []string{"fmt", "os", "os/exec", "strings", "time"}
	return code, imports, params
}

// pipelineModeFromEnv returns the canonical mode name to pass to the
// remote `ssql generate go -mode …` based on the local mode env var
// (SSQL_MODE, or its deprecated SSQLGO alias — see modeEnv).
// 1/true/record → "record"; typed/parallel → "typed".
// We're called only from the codegen path so the mode is non-empty.
func pipelineModeFromEnv() string {
	switch modeEnv() {
	case "typed", "parallel":
		return "typed"
	default:
		return "record"
	}
}
