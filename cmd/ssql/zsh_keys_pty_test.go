package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLineCompletion: given the line (zsh's AUTOCLI_LINE), Tab at a field
// or value slot fed by a pipe answers the upstream's real fields or
// values; without it (bash), or when the upstream is not all ssql, the
// placeholder stays for Ctrl-X f (DFC176 phase 4, commands/tab_line.go).
func TestLineCompletion(t *testing.T) {
	bin := buildSSQLForTypedTest(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "p.csv"), []byte("name,dept,age\nAnn,eng,30\nBob,ops,25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The upstream runs as the shell would run it, so the `ssql` it names
	// is the one on PATH: put this build there, not whatever is installed
	// (the macOS runner has none; here it was ~/go/bin's).
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(binDir, "ssql")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, line string
		args       []string
		want       string
	}{
		{"fields", "ssql from csv p.csv | ssql group-by ", []string{"2", "group-by", ""}, "name\ndept\nage\n"},
		{"fields-partial", "ssql from csv p.csv | ssql group-by de", []string{"2", "group-by", "de"}, "dept\n"},
		{"fields-after-a-stage", "ssql from csv p.csv | ssql rename -as name who | ssql group-by w", []string{"2", "group-by", "w"}, "who\n"},
		{"values", "ssql from csv p.csv | ssql where -if name eq B", []string{"5", "where", "-if", "name", "eq", "B"}, "Bob\n"},
		{"no-line-placeholder", "", []string{"2", "group-by", ""}, "Use-Ctrl-X-f\n"},
		{"not-all-ssql-placeholder", "cat p.csv | ssql from csv | ssql group-by ", []string{"2", "group-by", ""}, "Use-Ctrl-X-f\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(bin, append([]string{"-complete"}, c.args...)...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "AUTOCLI_LINE="+c.line, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("-complete: %v", err)
			}
			if string(out) != c.want {
				t.Errorf("got %q, want %q", out, c.want)
			}
		})
	}
}

// zshKeysDriver drives an interactive zsh (ssql -shell-init zsh) in a real
// pty through one case's steps, then presses F12, which a test widget
// bound in every keymap answers by writing $BUFFER to a file. It prints
// {"screen": …, "buffer": …}. Steps: {"t": text} typed, {"k": keys} sent
// raw, {"p": seconds} paused, {"w": text, "s": seconds} waited for on the
// screen (or any of a list of texts).
const zshKeysDriver = `
import json, os, pty, re, select, sys, time
zdot, dump, steps = sys.argv[1], sys.argv[2], json.loads(sys.argv[3])

screen = ""
def read_for(fd, secs):
    global screen
    end = time.time() + secs
    while time.time() < end:
        r, _, _ = select.select([fd], [], [], 0.05)
        if r:
            try:
                d = os.read(fd, 65536)
            except OSError:
                return
            if not d:
                return
            screen += d.decode("utf-8", "replace")

def clean(s):
    s = re.sub(r"\x1b\[[0-9;?]*[A-Za-z]|\x1b[=>]", "", s)
    return re.sub(r".\x08", "", s)

try:
    pid, fd = pty.fork()
except OSError as e:
    print("SKIP:", e); sys.exit(0)
if pid == 0:
    os.environ["ZDOTDIR"] = zdot
    os.execvp("zsh", ["zsh", "-d", "-i"])   # -d: no /etc rc files (Debian's runs compinit)
import fcntl, struct, termios
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", 50, 400, 0, 0))
end = time.time() + 10
while time.time() < end and "% " not in clean(screen):
    read_for(fd, 0.1)
for st in steps:
    if "t" in st:
        os.write(fd, st["t"].encode()); read_for(fd, 0.3)
    elif "k" in st:
        os.write(fd, st["k"].encode()); read_for(fd, 0.1)
    elif "p" in st:
        read_for(fd, st["p"])
    elif "w" in st:
        wants = st["w"] if isinstance(st["w"], list) else [st["w"]]
        end = time.time() + st.get("s", 10)
        while time.time() < end and not any(w in clean(screen) for w in wants):
            read_for(fd, 0.1)
read_for(fd, 1.0)
if os.path.exists(dump):
    os.remove(dump)
os.write(fd, b"\x1b[24~")
end = time.time() + 5
while time.time() < end and not os.path.exists(dump):
    read_for(fd, 0.1)
read_for(fd, 0.2)
buf = open(dump).read() if os.path.exists(dump) else None
os.write(fd, b"\x03")
read_for(fd, 0.2)
os.write(fd, b"exit\r")
read_for(fd, 0.3)
print(json.dumps({"screen": clean(screen), "buffer": buf}))
`

// zshPty is a zsh with ssql -shell-init zsh, in one keymap and compinit
// order, ready to run cases.
type zshPty struct {
	t                          *testing.T
	py, driver, dir, csv, dump string
	bin                        string
}

func newZshPty(t *testing.T) *zshPty {
	t.Helper()
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("zsh not installed")
	}
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	bin := buildSSQLForTypedTest(t)
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bin, filepath.Join(binDir, "ssql")); err != nil {
		t.Fatal(err)
	}
	csv := filepath.Join(dir, "p.csv")
	if err := os.WriteFile(csv, []byte("name,dept,age\nAnn,eng,30\nBob,ops,25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(dir, "driver.py")
	if err := os.WriteFile(driver, []byte(zshKeysDriver), 0o644); err != nil {
		t.Fatal(err)
	}
	return &zshPty{t: t, py: py, driver: driver, dir: dir, csv: csv, dump: filepath.Join(dir, "buffer"), bin: binDir}
}

// zdot writes a ZDOTDIR whose .zshrc sets the keymap, runs compinit
// before or after the eval (or not at all), and binds the F12 dump.
func (z *zshPty) zdot(name, keymap, compinit, extra string) string {
	d := filepath.Join(z.dir, name)
	if err := os.MkdirAll(d, 0o755); err != nil {
		z.t.Fatal(err)
	}
	ci := "autoload -Uz compinit && compinit -u -D\n"
	rc := "PS1='%% '\nPATH=" + z.bin + ":$PATH\nunset TMUX\nexport SSQL_POPUP=inline\nKEYTIMEOUT=1\n" + extra
	if keymap != "emacs" {
		rc += "bindkey -v\n"
	} else {
		rc += "bindkey -e\n"
	}
	if compinit == "first" {
		rc += ci
	}
	rc += "eval \"$(ssql -shell-init zsh)\"\n"
	if compinit == "after" {
		rc += ci
	}
	rc += "_t_dump() { print -rn -- \"$BUFFER\" > " + z.dump + " }\nzle -N _t_dump\n"
	for _, m := range []string{"emacs", "viins", "vicmd"} {
		rc += "bindkey -M " + m + " '^[[24~' _t_dump\n"
	}
	if err := os.WriteFile(filepath.Join(d, ".zshrc"), []byte(rc), 0o644); err != nil {
		z.t.Fatal(err)
	}
	return d
}

type zshStep map[string]any

// run drives one case and returns the screen and the final buffer.
func (z *zshPty) run(zdot string, steps []zshStep) (screen, buffer string) {
	z.t.Helper()
	arg, _ := json.Marshal(steps)
	out, err := exec.Command(z.py, z.driver, zdot, z.dump, string(arg)).CombinedOutput()
	got := strings.TrimSpace(string(out))
	if strings.HasPrefix(got, "SKIP:") {
		z.t.Skipf("pty unavailable: %s", got)
	}
	if err != nil {
		z.t.Fatalf("driver: %v\n%s", err, got)
	}
	var res struct {
		Screen string  `json:"screen"`
		Buffer *string `json:"buffer"`
	}
	if err := json.Unmarshal([]byte(got), &res); err != nil {
		z.t.Fatalf("driver output: %v\n%s", err, got)
	}
	if res.Buffer == nil {
		z.t.Fatalf("the F12 dump never ran; screen:\n%s", res.Screen)
	}
	return res.Screen, *res.Buffer
}

// ctrlX is Ctrl-X, a human pause, then key: the chord must survive
// KEYTIMEOUT=1 in every keymap.
func ctrlX(key string) []zshStep {
	return []zshStep{{"k": "\x18"}, {"p": 0.3}, {"k": key}}
}

func steps(parts ...[]zshStep) []zshStep {
	var out []zshStep
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func typed(s string) []zshStep { return []zshStep{{"t": s}} }

// toVicmd leaves insert mode (zsh moves the cursor back one, as vi does).
var toVicmd = []zshStep{{"k": "\x1b"}, {"p": 0.3}}

// TestZshKeysPTY drives every ssql key in a real zsh, in emacs, vi insert
// and vi command mode, with compinit run before the eval and after it:
// the twin of the bash pty tests, over the same -keypress answers.
func TestZshKeysPTY(t *testing.T) {
	z := newZshPty(t)
	csv := z.csv
	two := "ssql from csv " + csv + " | ssql where -if age gt 20 | ssql where -if dept eq eng | ssql limit 2"

	type check func(t *testing.T, screen, buffer string)
	bufferIs := func(want string) check {
		return func(t *testing.T, screen, buffer string) {
			if buffer != want {
				t.Errorf("line %q, want %q\nscreen:\n%s", buffer, want, screen)
			}
		}
	}
	screenHas := func(wants ...string) check {
		return func(t *testing.T, screen, buffer string) {
			for _, w := range wants {
				if !strings.Contains(screen, w) {
					t.Errorf("screen lacks %q:\n%s", w, screen)
				}
			}
		}
	}
	optimised := func(t *testing.T, screen, buffer string) {
		if strings.Count(buffer, "ssql where") != 1 || !strings.Contains(buffer, "age gt 20") || !strings.Contains(buffer, "dept eq eng") {
			t.Errorf("Ctrl-X o did not merge the wheres: %q\nscreen:\n%s", buffer, screen)
		}
	}
	both := func(cs ...check) check {
		return func(t *testing.T, screen, buffer string) {
			for _, c := range cs {
				c(t, screen, buffer)
			}
		}
	}

	field := "ssql from csv " + csv + " | ssql group-by de"
	value := "ssql from csv " + csv + " | ssql where -if name eq B"
	cases := []struct {
		name     string
		keymaps  []string // emacs, viins, vicmd
		steps    func(keymap string) []zshStep
		check    check
		compinit []string // first, after
	}{
		{"ctrl-x-f-field", []string{"emacs", "viins"}, func(string) []zshStep { return steps(typed(field), ctrlX("f")) },
			bufferIs(field + "pt "), []string{"first", "after"}},
		{"ctrl-x-f-value", []string{"emacs", "viins"}, func(string) []zshStep { return steps(typed(value), ctrlX("f")) },
			bufferIs(value + "ob "), []string{"first"}},
		{"ctrl-x-f-list", []string{"emacs"}, func(string) []zshStep {
			return steps(typed("ssql from csv "+csv+" | ssql group-by "), ctrlX("f"))
		}, screenHas("name dept age"), []string{"first"}},
		{"ctrl-x-o", []string{"emacs", "viins", "vicmd"}, func(km string) []zshStep {
			s := typed(two)
			if km == "vicmd" {
				s = steps(s, toVicmd)
			}
			return steps(s, ctrlX("o"), []zshStep{{"p": 2}})
		}, optimised, []string{"first"}},
		{"ctrl-x-h", []string{"emacs", "viins"}, func(string) []zshStep {
			return steps(typed("ssql from csv "+csv+" | ssql group-by"), ctrlX("h"))
		}, screenHas("group-by"), []string{"first", "after"}},
		{"ctrl-x-?", []string{"emacs", "viins", "vicmd"}, func(km string) []zshStep {
			s := typed("ssql")
			if km == "vicmd" {
				s = steps(s, toVicmd)
			}
			return steps(s, ctrlX("?"))
		}, both(screenHas("ssql key bindings", "Ctrl-X Ctrl-E"), func(t *testing.T, screen, _ string) {
			if strings.Contains(screen, "v in command mode") {
				t.Errorf("zsh's key list offers vi's v, which zsh keeps for visual-mode")
			}
		}), []string{"first", "after"}},
		{"ctrl-x-g", []string{"emacs"}, func(string) []zshStep {
			return steps(typed("ssql from csv "+csv+" | ssql to csv"), ctrlX("g"), []zshStep{{"w": "package main", "s": 20}})
		}, screenHas("package main"), []string{"first"}},
		{"ctrl-x-r", []string{"emacs"}, func(string) []zshStep {
			return steps(typed("ssql from csv "+csv+" | ssql to csv"), ctrlX("r"), []zshStep{{"w": []string{"[ssql: compiled in", "ssql: pipeline failed"}, "s": 180}})
		}, func(t *testing.T, screen, buffer string) {
			// The key ran to its end: the program's output and timing, or,
			// where the generated program cannot build (no Go toolchain or
			// module cache, as on a CI runner), the failure page. The bash
			// test checks only the notice, for the same reason.
			if !strings.Contains(screen, "[ssql: compiling typed pipeline and running") {
				t.Errorf("no compile notice:\n%s", screen)
			}
			ran := strings.Contains(screen, "[ssql: compiled in") && strings.Contains(screen, "Ann,eng,30")
			t.Logf("Ctrl-X r compiled and ran the program: %v", ran)
			if !ran && !strings.Contains(screen, "ssql: pipeline failed") {
				t.Errorf("Ctrl-X r neither ran nor said why:\n%s", screen)
			}
			if buffer != "ssql from csv "+csv+" | ssql to csv" {
				t.Errorf("the line changed: %q", buffer)
			}
		}, []string{"first"}},
		{"paste-after-ctrl-x", []string{"emacs", "viins"}, func(string) []zshStep {
			return []zshStep{{"k": "\x18"}, {"p": 0.3}, {"k": "\x1b[200~echo PASTED\r\x1b[201~"}}
		}, bufferIs("echo PASTED\n"), []string{"first"}},
		{"tab-field", []string{"emacs", "viins"}, func(string) []zshStep { return steps(typed(field), []zshStep{{"k": "\t"}, {"p": 2}}) },
			bufferIs(field + "pt "), []string{"first", "after"}},
		{"tab-value", []string{"emacs"}, func(string) []zshStep { return steps(typed(value), []zshStep{{"k": "\t"}, {"p": 2}}) },
			bufferIs(value + "ob "), []string{"first"}},
	}
	for _, c := range cases {
		for _, km := range c.keymaps {
			for _, ci := range c.compinit {
				name := c.name + "/" + km + "/compinit-" + ci
				t.Run(name, func(t *testing.T) {
					zd := z.zdot(strings.NewReplacer("/", "_", "?", "q").Replace(name), km, ci, "")
					screen, buffer := z.run(zd, c.steps(km))
					c.check(t, screen, buffer)
				})
			}
		}
	}
}

// TestZshEditKeyPTY: Ctrl-X Ctrl-E lays the pipeline out one stage to a
// line and opens it in $VISUAL through zsh's edit-command-line, which
// puts the edited text back on the line.
func TestZshEditKeyPTY(t *testing.T) {
	z := newZshPty(t)
	pipeline := "ssql from csv " + z.csv + " | ssql where -if age gt 20 | ssql include name dept | ssql sort name | ssql to csv"
	want, err := exec.Command(filepath.Join(z.bin, "ssql"), "generate", "pretty", "-pipeline", pipeline).Output()
	if err != nil {
		t.Fatal(err)
	}
	seen := filepath.Join(z.dir, "seen.txt")
	editor := filepath.Join(z.dir, "editor.sh")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\ncp \"$1\" "+seen+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, km := range []string{"emacs", "viins", "vicmd"} {
		t.Run(km, func(t *testing.T) {
			os.Remove(seen)
			zd := z.zdot("edit-"+km, km, "first", "export VISUAL="+editor+"\n")
			s := typed(pipeline)
			if km == "vicmd" {
				s = steps(s, toVicmd)
			}
			_, buffer := z.run(zd, steps(s, []zshStep{{"k": "\x18"}, {"p": 0.3}, {"k": "\x05"}, {"p": 2}}))
			got, err := os.ReadFile(seen)
			if err != nil {
				t.Fatalf("the editor never ran: %v", err)
			}
			if strings.TrimRight(string(got), "\n") != strings.TrimRight(string(want), "\n") {
				t.Errorf("the editor got:\n%s\nwant:\n%s", got, want)
			}
			if buffer != strings.TrimRight(string(want), "\n") {
				t.Errorf("the line after editing is %q, want the laid-out pipeline", buffer)
			}
		})
	}
}

// TestZshShellInitWithoutCompinit: a ~/.zshrc that never runs compinit (a
// new Mac's is empty) still gets Tab: autocli's script starts it with
// compinit -i at the first prompt. The keys work regardless.
func TestZshShellInitWithoutCompinit(t *testing.T) {
	z := newZshPty(t)
	field := "ssql from csv " + z.csv + " | ssql group-by de"
	zd := z.zdot("no-compinit", "emacs", "none", "")
	if _, buffer := z.run(zd, steps(typed(field), ctrlX("f"))); buffer != field+"pt " {
		t.Errorf("Ctrl-X f without compinit: line %q", buffer)
	}
	if screen, buffer := z.run(zd, steps(typed(field), []zshStep{{"k": "\t"}, {"p": 2}})); buffer != field+"pt " {
		t.Errorf("Tab without compinit: line %q\nscreen:\n%s", buffer, screen)
	}
}

// TestShellInitZshRefusesBash: bash handed the zsh script names the bash
// line and defines nothing; an unknown shell is an error.
func TestShellInitZshRefusesBash(t *testing.T) {
	bin := buildSSQLForTypedTest(t)
	script, err := exec.Command(bin, "-shell-init", "zsh").Output()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("bash", "--norc", "-c", `eval "$1"; declare -F _ssql_key && echo DEFINED; true`, "x", string(script)).CombinedOutput()
	if err != nil || !strings.Contains(string(out), `in bash use: eval "$(ssql -shell-init)"`) || strings.Contains(string(out), "DEFINED") {
		t.Errorf("bash did not refuse the zsh script (err=%v):\n%s", err, out)
	}
	if zsh, err := exec.LookPath("zsh"); err == nil {
		f := filepath.Join(t.TempDir(), "init.zsh")
		os.WriteFile(f, script, 0o644)
		if out, err := exec.Command(zsh, "-n", f).CombinedOutput(); err != nil {
			t.Errorf("zsh -n: %v\n%s", err, out)
		}
	}
	if out, err := exec.Command(bin, "-shell-init", "fish").CombinedOutput(); err == nil || !strings.Contains(string(out), `unknown shell "fish"`) {
		t.Errorf("-shell-init fish: err=%v\n%s", err, out)
	}
}
