package main

import (
	"fmt"
	"github.com/rosscartlidge/ssql/v4"
	"os"
	"path/filepath"
	"strings"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/commands"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/version"
)

// Flags that support +flag negation with arguments.
// Boolean flags all support + negation automatically.
var negatableArgFlags = map[string]bool{
	"-if":       true,
	"-if-expr":  true,
	"-if-field": true,
	"-if-macro": true,
}

// ssqlPrefixHandler interprets +flag as negation of -flag.
// Boolean flags: +desc → false (instead of true).
// Arg flags -if, -if-expr: +if → adds _negated: true to the arg map.
// Other arg flags with +: error (unsupported negation).
func ssqlPrefixHandler(flagName string, hasPlus bool, value interface{}) interface{} {
	if !hasPlus {
		return value
	}
	// Boolean flags: negate
	if b, ok := value.(bool); ok {
		return !b
	}
	// Multi-arg flags: only -if and -if-expr support negation
	if m, ok := value.(map[string]any); ok {
		if !negatableArgFlags[flagName] {
			fmt.Fprintf(os.Stderr, "Error: +%s is not supported — only +if, +if-field and +if-expr support negation\n", flagName[1:])
			os.Exit(1)
		}
		m["_negated"] = true
		return m
	}
	return value
}

func buildRootCommand() *cf.Command {
	cmd := cf.NewCommand("ssql").
		Version(version.Version).
		Description("Unix-style data processing tools").
		PrefixHandler(ssqlPrefixHandler).
		// An argument no command declares is a typo, not a no-op:
		// `ssql distinct addr.city` and `ssql count foo` ran as the bare
		// command until 2026-10-09 (autocli v4.21.0).
		StrictPositionals().

		// Root global flags
		Flag("-verbose", "-v").
		Bool().
		Global().
		Help("Enable verbose output").
		Done()

	// Register all subcommands
	cmd = commands.RegisterVersion(cmd)
	cmd = commands.RegisterCodelab(cmd)
	cmd = commands.RegisterMacro(cmd)
	cmd = commands.RegisterFunctions(cmd)
	cmd = commands.RegisterConventions(cmd)
	cmd = commands.RegisterFrom(cmd)
	cmd = commands.RegisterLimit(cmd)
	cmd = commands.RegisterSample(cmd)
	cmd = commands.RegisterOffset(cmd)
	cmd = commands.RegisterTee(cmd)
	cmd = commands.RegisterSort(cmd)
	cmd = commands.RegisterResample(cmd)
	cmd = commands.RegisterTop(cmd)
	cmd = commands.RegisterDistinct(cmd)
	cmd = commands.RegisterCount(cmd)
	cmd = commands.RegisterDescribe(cmd)
	cmd = commands.RegisterUnpivot(cmd)
	cmd = commands.RegisterFill(cmd)
	cmd = commands.RegisterExtract(cmd)
	cmd = commands.RegisterExplode(cmd)
	cmd = commands.RegisterFlatten(cmd)
	cmd = commands.RegisterWhere(cmd)
	cmd = commands.RegisterUpdate(cmd)
	cmd = commands.RegisterCast(cmd)
	cmd = commands.RegisterInclude(cmd)
	cmd = commands.RegisterExclude(cmd)
	cmd = commands.RegisterRename(cmd)
	cmd = commands.RegisterGroupBy(cmd)
	cmd = commands.RegisterPivot(cmd)
	cmd = commands.RegisterWindow(cmd)
	cmd = commands.RegisterJoin(cmd)
	cmd = commands.RegisterTraverse(cmd)
	cmd = commands.RegisterUnion(cmd)
	cmd = commands.RegisterExcept(cmd)
	cmd = commands.RegisterIntersect(cmd)
	cmd = commands.RegisterMerge(cmd)
	cmd = commands.RegisterFFT(cmd)
	cmd = commands.RegisterIFFT(cmd)
	cmd = commands.RegisterConvolve(cmd)
	cmd = commands.RegisterCorrelate(cmd)
	cmd = commands.RegisterSpectrogram(cmd)
	cmd = commands.RegisterTo(cmd)
	cmd = commands.RegisterGenerate(cmd)
	cmd = commands.RegisterServe(cmd)
	cmd = commands.RegisterLsp(cmd)
	cmd = commands.RegisterRun(cmd)

	// Root handler (when no subcommand specified)
	return cmd.Handler(func(ctx *cf.Context) error {
		fmt.Println("ssql - Unix-style data processing tools")
		fmt.Println()
		fmt.Println("Use -help to see available subcommands")
		fmt.Println()
		// One line per shell, nothing more (Ross, 2026-12-17: the list of
		// per-key flags confused more than it helped). The individual
		// -*-keybinding flags still work; Ctrl-X ? lists the keys.
		binaryName := filepath.Base(os.Args[0])
		fmt.Println("Shell integration (Tab completion and the Ctrl-X keys): add one line")
		fmt.Printf("  to ~/.bashrc:  eval \"$(%s -shell-init)\"\n", binaryName)
		fmt.Printf("  to ~/.zshrc:   eval \"$(%s -shell-init zsh)\"\n", binaryName)
		fmt.Println("Then Ctrl-X ? lists the keys.")
		return nil
	}).Build()
}

func main() {
	var err error
	// Paren-aware cursor-context protocol (-complete-source, -cursor-stage,
	// -help-at) for the Ctrl-X f / Ctrl-X h keybindings — shared with the browser
	// playground via commands.HandleCursorProtocol. WriteString (not
	// fmt.Print) because the text may contain %. See commands/cursor_context.go
	// for why the bash split couldn't do this itself.
	// -keypress: what an ssql key does to the line, for the shell glue
	// (bash, and zsh's twin; DFC176).
	// Tab from zsh, which passes the line: real upstream fields and values
	// where bash's Tab answers a placeholder (commands/tab_line.go).
	if out, ok := commands.HandleLineCompletion(os.Args[1:], buildRootCommand); ok {
		os.Stdout.WriteString(out)
		return
	}
	if out, errOut, code, ok := commands.HandleKeypress(os.Args[1:], buildRootCommand, os.Stdin); ok {
		os.Stdout.WriteString(out)
		os.Stderr.WriteString(errOut)
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	if out, errOut, code, ok := commands.HandleCursorProtocol(os.Args[1:], buildRootCommand); ok {
		os.Stdout.WriteString(out)
		os.Stderr.WriteString(errOut)
		if code != 0 {
			os.Exit(code)
		}
		return
	}

	// Shell-integration scripts (eval'd in ~/.bashrc). All driven by the
	// commands.ShellIntegrations table — the single source of truth — so a new
	// integration is wired everywhere at once. -completion-script is handled by
	// autocli, not here; the const-script ones (keybindings)
	// are intercepted before autocli. WriteString (not fmt.Print) because the
	// bash bodies contain literal %s that vet would flag as Printf directives.
	// Root flags: only the FIRST argument can be one. Scanning every
	// argument made a VALUE spelled like one (`where -if name eq
	// -shell-init`) print the script instead of filtering (DFC134).
	for _, a := range os.Args[1:min(2, len(os.Args))] {
		// -shell-init: emit EVERYTHING in one eval (completion + every script).
		// Every script is wrapped by GuardShellScript: zsh and bash 3.2
		// get a message instead of a half-bound shell (DFC176).
		if a == "-shell-init" || a == "--shell-init" {
			shell := "bash"
			if len(os.Args) > 2 {
				shell = os.Args[2]
			}
			switch shell {
			case "bash":
			case "zsh":
				os.Stdout.WriteString(commands.ZshShellInit(buildRootCommand().GenerateZshCompletionScript()))
				return
			default:
				fmt.Fprintf(os.Stderr, "ssql -shell-init: unknown shell %q (bash, zsh)\n", shell)
				os.Exit(2)
			}
			var body strings.Builder
			body.WriteString(buildRootCommand().GenerateCompletionScript())
			for _, si := range commands.ShellIntegrations {
				if si.Script != "" {
					body.WriteString(si.Script)
				}
			}
			os.Stdout.WriteString(commands.GuardShellScript(body.String()))
			return
		}
		for _, si := range commands.ShellIntegrations {
			if si.Script != "" && (a == si.Flag || a == "-"+si.Flag) {
				os.Stdout.WriteString(commands.GuardShellScript(si.Script))
				return
			}
		}
	}
	// A panic from deep in a pipeline (an aggregation expression that
	// produced a map, a reader's CellError that no command recovered) is
	// an error to the user, not a goroutine dump — the same rule generated
	// programs follow. SSQL_DEBUG=1 keeps the trace.
	root := buildRootCommand()
	lib.SetFlagRemover(root.WithoutFlag) // the -generate stripper reads argv through the parser
	stamping := commands.StampsStageSchema(os.Args[1:])
	if stamping {
		lib.HoldLastFragment()
	}
	if os.Getenv("SSQL_DEBUG") == "" {
		err = ssql.Run(func() error { return root.Execute(os.Args[1:]) })
	} else {
		err = root.Execute(os.Args[1:]) // a panic keeps its trace
	}
	if stamping {
		stamp := stageSchema
		if err != nil {
			stamp = nil
		}
		if ferr := lib.FlushHeldFragment(stamp); ferr != nil && err == nil {
			err = ferr
		}
	}
	if err != nil {
		if commands.ReportGenerateFailure(os.Args[1:], err) {
			os.Exit(1) // relayed an earlier stage's failure; it already said why
		}
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
