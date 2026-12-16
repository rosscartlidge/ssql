package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// helpPtyDriver drives a real pty: spawns interactive bash, sources
// `ssql -help-keybinding`, types an ssql command with the cursor on the
// "-sum" flag, and checks Ctrl-X h prints the flag's help inline in both
// emacs and vi modes (in vi in command mode as well as insert mode), and
// Ctrl-X ? lists the keys — and that ESC h, typed in one write, is NOT
// help in either mode: the Alt keys were retired 2026-12-15, and in vi
// ESC h is leaving insert mode and moving left. That is exactly why a pty
// is mandatory. TMUX is unset so the binding takes the inline-print
// branch we can scrape. Prints "MODE: PASS|FAIL" per mode; "SKIP:
// <reason>" + exit 0 if no usable pty.
const helpPtyDriver = `
import os, pty, time, select, re, sys
binDir = sys.argv[1]

def run(vi):
    pid, fd = pty.fork()
    if pid == 0:
        os.environ.pop("TMUX", None)
        os.execvp("bash", ["bash", "--norc", "--noprofile", "-i"])
    def send(s): os.write(fd, s.encode()); time.sleep(0.4)
    def drain():
        o = b""
        while select.select([fd], [], [], 0.3)[0]:
            try: o += os.read(fd, 4096)
            except OSError: break
        return o
    time.sleep(0.6); drain()
    send("export PATH=%s:$PATH\n" % binDir); drain()
    send("unset TMUX; export SSQL_POPUP=inline\n"); drain()
    send("bind 'set keyseq-timeout 1'\n"); drain()
    # A shell that sourced an older script holds ESC h in the vi maps;
    # sourcing this one must take it back.
    send("bind -m vi-insert -x '\"\\eh\": _ssql_help_at'\n"); drain()
    send('eval "$(ssql -help-keybinding)"\n'); drain()
    if vi:
        send("set -o vi\n"); drain()
    send("ssql group-by dept -sum")
    time.sleep(0.5)
    def fire(keys):
        os.write(fd, keys)
        time.sleep(0.9)
        out = drain().decode(errors="replace")
        return re.sub(r'\x1b\[[0-9;?]*[A-Za-z]|\x1b[A-Za-z]', '', out)
    # ESC h is not help in either mode: no Alt key is bound any more, and
    # a shell that sourced an older script (the stale vi-insert ESC h
    # above) has it taken back. In vi it is leaving insert mode, then h.
    got = fire(b"\x1bh")
    ok = "Sum field values" not in got
    if not ok:
        print("%s: ESC h showed help: %r" % ("vi" if vi else "emacs", got[-400:]))
    # Ctrl-X, a pause a person leaves, then the key: vi-insert binds
    # Ctrl-X itself (self-insert), and an ambiguous prefix waits only
    # keyseq-timeout before inserting ^X (Ross, 2026-11-03: "you havent
    # set the ^X combinations in vi-insert mode").
    def ctrl_x(k, want, leak):
        os.write(fd, b"\x18"); time.sleep(0.3)
        got = fire(k)
        # Keep reading for up to 6 s: a CI Mac answers slower than here.
        deadline = time.time() + 6
        while want not in got and time.time() < deadline:
            got += fire(b"")
        ok = want in got and leak not in got
        if not ok:
            print("%s: Ctrl-X %s: %r" % ("vi" if vi else "emacs", k.decode(), got[-400:]))
        return ok
    def both():
        return ctrl_x(b"h", "Sum field values", "-sumh") and ctrl_x(b"?", "ssql key bindings", "-sum?")
    # vi: ESC h left insert mode, so this is vi-command; then back into
    # insert mode with a, where Ctrl-X is the ambiguous one.
    ok = ok and both()
    if vi:
        os.write(fd, b"a"); time.sleep(0.3); drain()
        ok = ok and both()
    os.write(fd, b"\x03\n"); time.sleep(0.2); os.close(fd)
    return ok

try:
    ok_e = run(False)
    ok_v = run(True)
except Exception as e:
    print("SKIP:", e); sys.exit(0)
print("emacs:", "PASS" if ok_e else "FAIL")
print("vi:", "PASS" if ok_v else "FAIL")
sys.exit(0 if (ok_e and ok_v) else 1)
`

// TestHelpKeybindingPTY exercises the help-at-cursor and key-list bindings
// through a real pseudo-terminal in both emacs and vi modes under a low
// keyseq-timeout — the conditions a Ctrl-X key must survive.
func TestHelpKeybindingPTY(t *testing.T) {
	t.Parallel()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available — skipping real-pty help test")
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
	driver := filepath.Join(dir, "driver.py")
	if err := os.WriteFile(driver, []byte(helpPtyDriver), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command(py, driver, binDir).CombinedOutput()
	got := string(out)
	if strings.HasPrefix(strings.TrimSpace(got), "SKIP:") {
		t.Skipf("pty unavailable: %s", strings.TrimSpace(got))
	}
	if err != nil || !strings.Contains(got, "emacs: PASS") || !strings.Contains(got, "vi: PASS") {
		t.Fatalf("help keybinding failed in a real pty (err=%v):\n%s", err, got)
	}
}
