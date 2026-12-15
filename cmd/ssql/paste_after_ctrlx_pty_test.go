package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// pastePtyDriver: a paste that lands while the Ctrl-X prefix waits for
// its second key must still be a paste. The terminal wraps a paste in
// ESC [200~ … ESC [201~ so readline inserts it as text and a newline in it
// runs nothing; with Ctrl-X pending, readline took the ESC as the second
// key, inserted "[200~" literally and ran the pasted lines as typed (Ross,
// 2026-12-16, vi mode, the day Ctrl-X became a prefix in vi-insert).
//
// In each keymap: type "echo ", press Ctrl-X, pause, paste
// "X$((6*7))\nZZQ\n". Before Enter nothing may run (no X42, no "command
// not found"); after Enter the pasted text runs, so X42 appears — the
// paste arrived intact. Prints "KEYMAP: PASS|FAIL"; "SKIP: <reason>" if
// no usable pty.
const pastePtyDriver = `
import os, pty, time, select, re, sys
binDir = sys.argv[1]

def run(keymap):
    pid, fd = pty.fork()
    if pid == 0:
        os.environ.pop("TMUX", None)
        os.environ["PS1"] = "P$ "
        os.execvp("bash", ["bash", "--norc", "--noprofile", "-i"])
    def send(s): os.write(fd, s.encode()); time.sleep(0.4)
    def drain(t=0.3):
        o = b""
        while select.select([fd], [], [], t)[0]:
            try: o += os.read(fd, 65536)
            except OSError: break
        return re.sub(r'\x1b\[[0-9;?]*[A-Za-z~]|\x1b[A-Za-z=>]', '', o.decode(errors="replace"))
    time.sleep(0.6); drain()
    send("export PATH=%s:$PATH\n" % binDir); drain()
    send("bind 'set enable-bracketed-paste on'; bind 'set keyseq-timeout 1'\n"); drain()
    send('eval "$(ssql -shell-init)"\n'); drain(1.0)
    if keymap != "emacs":
        send("set -o vi\n"); drain()
    send("echo ")
    if keymap == "vi-command":
        os.write(fd, b"\x1b"); time.sleep(0.3)
    drain()
    os.write(fd, b"\x18"); time.sleep(0.3)
    os.write(fd, b"\x1b[200~X$((6*7))\nZZQ\n\x1b[201~")
    during = drain(1.0)
    os.write(fd, b"\r")
    after = drain(1.5)
    os.write(fd, b"\x03exit\n"); time.sleep(0.2); os.close(fd)
    ok = "X42" not in during and "command not found" not in during and "X42" in after
    if not ok:
        print("%s during=%r after=%r" % (keymap, during[-300:], after[-300:]))
    return ok

try:
    res = {m: run(m) for m in ("emacs", "vi-insert", "vi-command")}
except Exception as e:
    print("SKIP:", e); sys.exit(0)
for m, ok in res.items():
    print("%s: %s" % (m, "PASS" if ok else "FAIL"))
sys.exit(0 if all(res.values()) else 1)
`

// TestPasteAfterCtrlXPTY: a bracketed paste straight after the Ctrl-X
// prefix is still a paste, in emacs, vi-insert and vi-command.
func TestPasteAfterCtrlXPTY(t *testing.T) {
	t.Parallel()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available — skipping real-pty paste test")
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
	if err := os.WriteFile(driver, []byte(pastePtyDriver), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command(py, driver, binDir).CombinedOutput()
	got := string(out)
	if strings.HasPrefix(strings.TrimSpace(got), "SKIP:") {
		t.Skipf("pty unavailable: %s", strings.TrimSpace(got))
	}
	for _, m := range []string{"emacs", "vi-insert", "vi-command"} {
		if !strings.Contains(got, m+": PASS") {
			t.Fatalf("a paste after Ctrl-X ran as typed input in a real pty (err=%v):\n%s", err, got)
		}
	}
}
