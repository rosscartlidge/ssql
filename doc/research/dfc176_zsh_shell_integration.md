# zsh Support: Tab, the Ctrl-X Keys and the Help Pager in macOS's Default Shell

Reference: DFC176
Created: 2026-12-15
Last modified: 2026-12-18

[Back to Index](./README.md)

## 1. Why now

On 2026-12-15 a friend of Ross installed ssql on a Mac with
`brew install ssql`. The install worked, but the shell integration did not
apply. macOS has used **zsh** as its default shell since Catalina (2019).
The only bash it ships is 3.2, from 2007, and the key bindings need bash 4
or later (`READLINE_LINE`, `mapfile`). A Mac user who runs
`eval "$(ssql -shell-init)"` today either sees errors (zsh has no `bind`,
and no `complete` until `bashcompinit` is loaded) or gets bindings that do
nothing (bash 3.2).

The same day, every ssql key became Ctrl-X and a character, the same in
every keymap (CHANGELOG, v4.148.13). One small key table now generates all
the bindings, which makes a second shell much cheaper to add than it would
have been under the old Alt and single-Ctrl scheme.

This doc covers:
- what the bash integration consists of;
- what zsh offers in its place;
- three ways to support zsh, and which one to pick.

Prior art:
- `bash-pipeline-completion-options.md` §Option D noted that zsh and fish
  "have richer completion APIs that may expose the full line", and left it
  there.
- `go-cli-frameworks-comparison.md` lists autocli's single-shell (bash-only)
  support as a gap.
- No earlier doc designs zsh support.

## 2. What the bash integration is

`ssql -shell-init` concatenates the table `ShellIntegrations`
(`cmd/ssql/commands/shell_integration.go`). The scripts are about 600
lines of bash. Most of the intelligence already lives in ssql itself,
behind protocol flags, as DFC115 requires:

| Piece | Bash mechanism | ssql protocol it calls |
|---|---|---|
| Tab: commands, flags, fields, values | autocli's `complete -F _autocli_complete` (`COMP_WORDS`, `compgen`, its own `<(…)` word walk) | `-complete N ARGS…` |
| Ctrl-X f fields and values | `bind -x`; `READLINE_LINE`/`READLINE_POINT`; strips the `Use-Ctrl-X-f` placeholder, picks the value or field phase, quotes, takes the longest common prefix, inserts | `-cursor-stage`, `-complete`, `-value-sample`, `-complete-source`, then `SSQL_MODE=schema … \| generate schema` |
| Ctrl-X o optimise | `bind -x`; runs the line under `SSQL_MODE=record` | `generate ssql` |
| Ctrl-X h help, Ctrl-X ? the key list | `bind -x`; `_ssql_show_help`: a tmux popup, otherwise the pager when the text is long, otherwise inline | `-cursor-stage`, `-help-at-cursor` |
| Ctrl-X g the Go | `bind -x` | `-split-pipeline`, `generate go` |
| Ctrl-X r compile and run | `bind -x`; `mapfile`, `PIPESTATUS`, timing | `-split-pipeline`, `generate go -build` |
| Ctrl-X Ctrl-E edit | `bind -x` lays the line out, then bash's `edit-and-execute-command` | `-pretty-line` |

So a port has two parts:
- **glue**, which reads and writes the line and binds keys, and is specific
  to each shell;
- **logic left in the shell**: placeholder stripping, the choice between the
  value and field phases, quoting, the longest common prefix, and the
  popup/pager/inline choice. This part is about 150 lines of bash that zsh
  would need again in its own dialect.

## 3. What zsh gives us

Facts below are from the zsh 5.9 manual: Zsh Line Editor §18.5–18.6,
Completion System §20.5, Completion Widgets §19.2. They were read
2026-12-15. zsh is not installed on the dev machine, so none of this has
been run yet.

- **Widgets replace `bind -x`.**
  - `zle -N name fn` turns a function into a widget.
  - `bindkey -M emacs|viins|vicmd '^Xf' name` binds a key to it in one
    keymap.
  - Inside a widget, `BUFFER` is the whole line, and `LBUFFER`, `RBUFFER`
    and `CURSOR` (equal to `$#LBUFFER`) can be assigned. These are the
    `READLINE_LINE`/`READLINE_POINT` pair, plus a split we currently do by
    hand.
- **A completion function sees the whole line.** The manual: "Inside
  completion widgets … these parameters are available read-only." That
  means `BUFFER` and `LBUFFER`.
  - This is the limitation that forced Ctrl-X f to exist in bash. There, Tab
    sees only the current simple command, so it cannot reach the upstream
    pipeline (`bash-pipeline-completion-options.md` §2).
  - In zsh, Tab could do what Ctrl-X f does: pass `$LBUFFER` to
    `ssql -complete-source` and offer the real field names, with no
    placeholder.
- **Output from a widget needs care.**
  - A widget that prints over the prompt corrupts the display.
  - The idioms are `zle -M "text"` for a message under the prompt, and
    `zle -I` to clear the display first when a pager or popup will take the
    terminal.
  - The tmux popup path should work unchanged.
- **Ctrl-X Ctrl-E** has no default binding. zsh ships `edit-command-line`
  as an autoloadable contrib function (`autoload -U edit-command-line;
  zle -N edit-command-line`). We would lay the line out with
  `-pretty-line`, then call it.
- **Dialect differences** a port must respect:
  - arrays start at 1;
  - `read -A`, not `read -a`;
  - `${(f)"$(<file)"}`, not `mapfile`;
  - `$pipestatus`, not `$PIPESTATUS`;
  - `${(q)x}`, not `printf %q`;
  - no `compgen`.
  - The script should start with `emulate -L zsh` in each function, so a
    user's `setopt` choices can't change it.

### 3.1 The Ctrl-X keys collide with zsh's defaults

| Key | zsh default | Where |
|---|---|---|
| Ctrl-X f | none | |
| Ctrl-X o | none (`^X^O` is overwrite-mode, a different key) | |
| Ctrl-X h | `_complete_help` | compsys, when `compinit` has run |
| Ctrl-X ? | `_complete_debug` | compsys, when `compinit` has run |
| Ctrl-X g | `list-expand` (also `^XG`) | emacs keymap |
| Ctrl-X r | `history-incremental-search-backward` (also `^R`) | emacs keymap |
| Ctrl-X Ctrl-E | none | |
| viins / vicmd | no `^X` bindings, so `^X` is free as a prefix | |

- **Four of our six keys take a zsh default.** bash had the same problem
  with Ctrl-X g (glob-list-expansions), and we took that key anyway.
- The two compsys keys are debugging aids for people who write completion
  functions.
- `^Xr` duplicates `^R`, and `^Xg` duplicates `^XG`.
- **Recommendation: keep the keys identical across shells.** The point of
  2026-12-15 was one scheme everywhere: the docs, the playground and the
  FAQ name the same keys. Give the old bindings back on re-source, the way
  `retiredKeys` does in bash. `bindkey -L` prints the current binding, so
  the script can record the old one and restore it.
- **Must check:** compinit installs `_complete_help` through
  `#compdef -k` when it runs. If the user runs `compinit` *after* our eval,
  it may rebind Ctrl-X h back. The fix is to document "eval after compinit"
  and test both orders in the pty test.

## 4. Options

### A. A zsh script beside the bash one

`ssql -shell-init zsh` emits zsh glue and a zsh copy of the shell-side
logic. The Tab function is a `compdef` function that calls `ssql -complete`.
autocli generates the bash Tab script today, so zsh Tab output would be
written either in autocli (Ross's module) or in ssql.

- Cost: roughly 400 lines of new zsh, plus one pty test per key.
- Risk: the shell-side logic of §2 then exists twice, in two dialects. That
  is exactly the second implementation DFC115 warns drifts.

### B. bashcompinit

zsh's `autoload bashcompinit && bashcompinit` emulates
`complete`/`compgen`/`COMP_WORDS`, so autocli's bash Tab function could run
under zsh almost unchanged.

- It covers Tab only. The key bindings still need native widgets.
- Its word splitting is zsh's, not bash's. The `<(…)` walk in
  `_autocli_complete` looks for a separate `<(` word, which bash produces;
  whether zsh produces the same word is unknown until it's tested.
- It also throws away zsh's real advantage, the whole-line Tab of §3.
- Good as a stopgap, not as the design.

### C. Move the shell-side logic into ssql, then write thin glue per shell (recommended)

Give ssql one new protocol surface:

```
ssql -keypress ACTION POINT LINE
```

ACTION is `field`, `optimise`, `help`, `keys`, `go`, `run` or `edit`.
ssql prints shell assignments, and the widget evals them:

```
_ssql_line=$'ssql from x.csv | ssql where -if age '   # absent = line unchanged
_ssql_point=37
_ssql_show=$'age\tname\tsalary'                       # text to display, if any
_ssql_how=list                                       # list | page | exec
```

- **The glue becomes about 10 lines a key, per shell.**
  - bash maps `_ssql_line`/`_ssql_point` to `READLINE_LINE`/`READLINE_POINT`.
  - zsh maps them to `BUFFER`/`CURSOR`.
  - Each shell displays `_ssql_show` its own way: printf in bash;
    `zle -M`, or `zle -I` and the pager, in zsh.
  - Both bash and zsh support `$'…'` quoting, so one output format serves
    both, including the multi-line buffer that `-pretty-line` produces.
  - Evaluating output from the command we are running is the pattern of
    direnv and starship. ssql is the authority on itself, so this is the
    same trust as running it at all.
- **Placeholder stripping, the value and field phases, quoting and the
  longest common prefix move to Go.** There they get unit tests: today they
  are tested only through a pty.
  - The pty tests stay, one per shell, but test only the glue.
- **Ctrl-X r stays in the shell.** It runs the user's pipeline in the
  user's shell, with their working directory, environment and job control.
  `-keypress run` can return the split (`exec` with the prefix, segment and
  suffix), and the glue runs it.
- **Tab in zsh is native.** A `_ssql` completion function sends `$LBUFFER`
  to the same field path, so Tab completes upstream field names directly.
  - Ctrl-X f stays as a binding, so the keys match across shells. In zsh it
    becomes the same as Tab at a field slot.
  - The bash Tab script remains autocli's.
- **fish and others become cheap later.** Not proposed.

Cost:
- the Go side is roughly the 150 lines of logic moved, plus their tests;
- the bash glue shrinks;
- the zsh glue is new, about 120 lines;
- a zsh pty test per key.

Under the feature pause (2026-11-15), this is a feature, so it waits for
Ross's go-ahead.

### D. Document only

Tell Mac users to run `brew install bash` and either `chsh` to it or
`exec bash`. This costs nothing and works today. It is worth shipping now
whatever we choose, as a doc note in `doc/install.md` and `doc/cli-shell.md`.

## 5. Recommendation

1. **Now (docs, no code):**
   - Add the note from option D to `doc/install.md` and `doc/cli-shell.md`.
   - Make the bash script fail loudly instead of silently:
     - under zsh, print "ssql -shell-init is bash; zsh support: DFC176" and
       return, using a `[ -n "$ZSH_VERSION" ]` guard at the top;
     - under bash before 4.0, print "needs bash 4+, `brew install bash`".
2. **Then option C in two steps:**
   - **C1:** add `-keypress` and move the bash glue onto it, with no change
     a user can see. The existing pty tests are the oracle: they must stay
     green, unchanged.
   - **C2:** add `ssql -shell-init zsh` and zsh pty tests.
3. **Selecting the shell:**
   - Keep it explicit: `eval "$(ssql -shell-init zsh)"`.
   - ssql cannot see which shell evals its output. `$SHELL` is the login
     shell, not the current one.
   - The bash script's zsh guard (step 1) names the right command.

## 6. Testing

- **zsh pty tests,** the twin of `TestFieldKeybindingPTY`:
  - real zsh, in emacs, viins and vicmd (`bindkey -v`, then Esc);
  - Ctrl-X, a 0.3 s pause, then the letter;
  - `KEYTIMEOUT=1`, zsh's keyseq-timeout, in hundredths of a second;
  - check that no `^X` lands in the buffer;
  - compinit run both before and after the eval (§3.1).
- **zsh is not installed on the dev machine.** `sudo apt install zsh` is
  Ross's step.
  - The tests skip when zsh is absent, and a release gate requires it.
  - The CI Ubuntu image can `apt install zsh`.
  - A macOS runner has zsh 5.9 built in. A `macos-latest` job running the
    zsh pty tests would also be the first test of ssql on macOS at all.
- **Go unit tests for `-keypress`:**
  - the placeholder cases;
  - a value that needs quoting;
  - a longest common prefix that would need quoting (insert nothing);
  - a value slot with no values (offer nothing; Ross, 2026-11-02).
  - These are today's pty assertions, moved to the protocol.

## 7. Questions for Ross — answered 2026-12-16

1. **Option C**: the `-keypress` protocol, bash moved onto it first, then
   thin zsh glue.
2. **zsh Tab completes the real upstream fields**; Ctrl-X f stays, so the
   keys match bash.
3. **zsh Tab completion is generated in autocli**, so every autocli program
   gets it; ssql reads the whole line autocli passes (`AUTOCLI_LINE`).
4. **A macOS CI job runs the Mac-relevant tests on every push to main**
   (`.github/workflows/macos.yml`), added before the rest so it guards it.

The phases (guard, CI, `-keypress`, autocli, `-shell-init zsh`, docs and
a minor release) are in the plan of 2026-12-16; §8 records what was built.

## 8. Built (2026-12-16 to 2026-12-18, released in v4.149.0)

- **Phase 0, the guard.** `-shell-init` and every key script refuse zsh and
  bash before 4, out loud, and bind nothing.
- **Phase 1, the macOS CI job** (`.github/workflows/macos.yml`). Its first
  run found that bash 5.3 lists `bind -x` bindings in a new form, so the
  give-back of the retired keys missed them; and that Ctrl-X r timed with
  GNU-only `date +%s%N` (now `EPOCHREALTIME`).
- **Phase 2, `ssql -keypress ACTION POINT LINE`** (`commands/keypress.go`).
  The answer is `$'…'` assignments both shells eval; a command to run in
  the user's shell comes back with `-continue RC ERRFILE`. The bash scripts
  became glue, and every bash pty test passed unedited.
- **Phase 3, autocli v4.24.0/v4.25.0**: `-completion-script zsh`, passing
  `AUTOCLI_LINE` (`CompletionContext.Line`), collapsing a finished `<(…)`,
  registering through `compdef` or a one-shot precmd hook that runs
  `compinit -i` when nothing else did.
- **Phase 4, `ssql -shell-init zsh`** (`commands/zsh_integration.go`):
  widgets over `-keypress`, bound from `KeyBindings` in emacs, viins and
  vicmd. Measured, not assumed:
  - zsh has bash's paste-after-Ctrl-X bug; `'^X^[[200~'` is bound to
    `bracketed-paste` in every keymap;
  - compinit binds `^Xh` and `^X?` only where they are unbound, so ours
    survive either order and the planned re-bind hook was dead code;
  - Debian's `/etc/zsh/zshrc` runs compinit, so tests use `zsh -d`, or a
    missing-compinit bug passes;
  - Ctrl-X Ctrl-E is zsh's `edit-command-line` (back to the prompt, not
    run) and vicmd `v` stays visual mode.

  Tab with the line (`commands/tab_line.go`) answers real upstream fields
  and values where bash gets `Use-Ctrl-X-f`. Bare `ssql` gives one line per
  shell.
- **Phase 5, docs and the FAQ.** A zsh section in `doc/cli-shell.md`; the
  install page, README and codelab give both lines. The FAQ's prompt names
  the zsh line, a `doc-zsh-completion` case asks it, and the setup
  recogniser accepts `-shell-init zsh` and `zsh` fences. Found on the way:
  the FAQ read the key list from `-help-keybinding`'s script, which phase 2
  emptied (it now evals `-keypress keys`), and the slim build had not
  compiled since phase 2 (`keypress.go` used a name only `lsp.go` defined),
  so the playground deploy failed four pushes running; `TestSlimBuildCompiles`
  now builds both slim targets.

