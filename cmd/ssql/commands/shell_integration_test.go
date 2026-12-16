package commands

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// emitterDefRe matches a top-level definition of a shell-integration script
// emitter, e.g. `const FieldKeybindingScript = ...` or `var HelpKeybindingScript = …`.
var emitterDefRe = regexp.MustCompile(`(?m)^(?:const|var)\s+(\w+(?:Keybinding|Helpers)Script)\b`)

// TestShellIntegrationsCoverEmitters is the drift guard: every emitter
// const/var defined in the package must be wired into the ShellIntegrations
// table, so `ssql -shell-init` and the bare-`ssql` hint pick it up. Add a new
// *KeybindingScript without adding it to the table → this fails.
func TestShellIntegrationsCoverEmitters(t *testing.T) {
	table, err := os.ReadFile("shell_integration.go")
	if err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range emitterDefRe.FindAllStringSubmatch(string(src), -1) {
			name := m[1]
			if seen[name] {
				continue
			}
			seen[name] = true
			if !strings.Contains(string(table), name) {
				t.Errorf("emitter %s is not referenced in the ShellIntegrations table (shell_integration.go) — add it so -shell-init includes it", name)
			}
		}
	}
	if len(seen) == 0 {
		t.Fatal("no *KeybindingScript / *HelpersScript emitters found — regex or layout changed")
	}
}

// TestShellScriptGuard: every emitted shell script is wrapped so that a
// shell it cannot run in prints why and binds nothing, instead of
// failing on its own mid-way (zsh has no bind or complete; bash 3.2,
// macOS's /bin/bash, has no READLINE_LINE). zsh is detected by
// ZSH_VERSION, which a bash with that variable set stands in for here;
// bash 3.2 itself is checked by the macOS CI job (DFC176).
func TestShellScriptGuard(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	body := "_ssql_guard_probe() { :; }\n# a body with 'quotes', $vars and \"doubles\"\n"
	script := GuardShellScript(body)
	run := func(env ...string) string {
		cmd := exec.Command(bash, "--norc", "-c", `eval "$1"; type -t _ssql_guard_probe || echo undefined`, "x", script)
		cmd.Env = append(os.Environ(), env...)
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if got := run(); !strings.Contains(got, "function") {
		t.Errorf("bash 4+: the guarded body did not run:\n%s", got)
	}
	got := run("ZSH_VERSION=5.9")
	if !strings.Contains(got, "undefined") || !strings.Contains(got, "-shell-init zsh") {
		t.Errorf("zsh: want the zsh message and nothing defined, got:\n%s", got)
	}
	for _, si := range ShellIntegrations {
		if strings.Contains(si.Script, shellGuardEnd) {
			t.Errorf("%s contains the guard's heredoc delimiter %q", si.Flag, shellGuardEnd)
		}
	}
}
