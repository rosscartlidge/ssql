# tmux for the ssql Codelab

tmux is optional for the [CLI Codelab](cli-codelab.md): without it,
ssql's Ctrl-X h, Ctrl-X g and Ctrl-X r answers open in your pager (long ones) or
print below the prompt (short ones), and everything works. With it they
open as popups over your command line and vanish when you are done, and
your session survives closing the terminal. tmux is a terminal multiplexer:
a program that runs a shell inside your terminal window, can draw over
it, and keeps that shell alive if your terminal closes. You need about
five things from it; this page is those five, with the settings that
make it behave like the terminal you already know.

## 1. Install and start

```bash
sudo apt-get install -y tmux        # Debian/Ubuntu (24.04 already has it); macOS: brew install tmux
tmux -V                             # 3.2 or newer for the popups
```

Start a **named** session — the name is how you come back to it:

```bash
tmux new -s ssql
```

Your prompt returns with a green status bar along the bottom showing
`[ssql]`: you are in a bash shell inside tmux. Everything in the codelab
is typed here.

## 2. Make the mouse work like a normal terminal

By default tmux ignores the mouse, so the wheel does nothing and a
drag-select does the terminal's own selection, which cannot see the
scrolled-off lines. Turn the mouse on, once, in `~/.tmux.conf`:

```bash
cat >> ~/.tmux.conf <<'TMUXCONF'
set -g mouse on                  # wheel scrolls, drag selects, click focuses a pane
set -g history-limit 50000       # how many lines the wheel can scroll back through
set -s set-clipboard on          # a drag-select also goes to the system clipboard where the terminal allows it
set -sg escape-time 10           # Esc registers at once (default 500 ms feels stuck in vi mode)
TMUXCONF
tmux source-file ~/.tmux.conf    # apply to the running session (new sessions read it anyway)
```

What you get:

- **Scrolling.** The mouse wheel scrolls back through output. So do
  PageUp and PageDown after `Ctrl-b [`. Press `q` to jump back to the
  bottom, or just type.
- **Copying.** Drag to select; releasing the button copies. Paste inside
  tmux with `Ctrl-b ]`. Whether it also lands on your system clipboard
  depends on the terminal: it does in xterm, kitty, WezTerm, iTerm2 and
  most modern terminals; GNOME Terminal and Konsole ignore that request.
  On those, hold **Shift** while dragging — the selection then belongs
  to the terminal, not tmux, and copies as it always did. To make every
  tmux selection reach the clipboard on Linux instead, add one line
  (needs `xclip` on X11; on Wayland use `wl-copy` in its place):

  ```bash
  echo 'bind -T copy-mode MouseDragEnd1Pane send -X copy-pipe-and-cancel "xclip -selection clipboard -in"' >> ~/.tmux.conf
  ```

- **Pasting into tmux** from outside works as usual: middle-click or the
  terminal's paste shortcut.

The `escape-time` line is for Esc: tmux waits `escape-time` milliseconds
to decide whether an Escape starts a key sequence, so at the default
500 ms leaving insert mode in vi feels stuck; at 10 ms it is instant.
ssql's keys are all Ctrl-X and a letter, which tmux passes straight
through.

## 3. Leave and come back

Your session keeps running when you disconnect from it — close the
terminal, lose the SSH connection, come back tomorrow.

```bash
# inside tmux: detach (the session keeps running)
Ctrl-b d

# from any terminal later:
tmux ls                  # what sessions exist
tmux attach -t ssql      # back where you were, output and all
```

`tmux new -A -s ssql` attaches if the session exists and creates it if
not — a good line to alias. To rename a session from inside it,
`Ctrl-b $`. To end it for good, type `exit` in its last shell.

## 4. More than one shell

Handy in the codelab's section 4, where `ssql serve` needs a terminal
of its own:

```
Ctrl-b c        new window (a tab; the status bar numbers them)
Ctrl-b n / p    next / previous window
Ctrl-b %        split the current window side by side
Ctrl-b "        split top and bottom
Ctrl-b arrow    move between panes (or click, with the mouse on)
Ctrl-b x        close the current pane
```

## 5. If something looks wrong

- **The popups do not float.** tmux is older than 3.2 (`tmux -V`), or
  the shell you are typing in is not inside tmux (`echo $TMUX` is
  empty). Without tmux a long answer opens in your pager (`q` to return)
  and a short one prints inline — everything still works, tmux just
  looks nicer.
- **Ctrl-X h does nothing.** The shell has not loaded the bindings:
  `bind -X | grep _ssql` lists them; run `eval "$(ssql -shell-init)"`
  (and check it is in `~/.bashrc`). Since v4.148.13 there are no Alt keys;
  Alt-h was the old help key.
- **Colours look off** after enabling the mouse. Add
  `set -g default-terminal "tmux-256color"` to `~/.tmux.conf`.
- **A setting did not take.** `~/.tmux.conf` is read when the tmux
  *server* starts; `tmux source-file ~/.tmux.conf` applies it now, or
  `tmux kill-server` and start again.

Back to the [CLI Codelab](cli-codelab.md#1-setup).
