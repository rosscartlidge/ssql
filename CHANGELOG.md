# Changelog

All notable changes to ssql will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [4.149.4] - 2026-12-25

### Fixed
- **A `regex` pattern that does not compile matched nothing.** `where -if ip regex '^(?!10)'` (a lookahead, which Go's RE2 syntax lacks) printed no rows and exited 0, in `where` and `update`. It is now an error naming the pattern, before any row is read, in exec, generated Go and `generate sql`; an `-if-field` pattern read from a row fails the same way when it does not compile. A literal pattern is also compiled once instead of once per row: a regex filter over a million rows went from 4.1 s to 0.5 s.
- **`replaceRegex` with a pattern that does not compile returned the string unchanged**, exit 0. It is now an error naming the pattern.
- **Regex patterns were compiled once per row in three more places**, now once per pattern (one shared cache): a generated record program's `where -if FIELD regex PAT` (the pattern is a flag of the program; a million rows 4.1 s → 0.35 s), `replaceRegex` (5.6 s → 4.0 s), and a typed program's `-if-field` pattern.

## [4.149.3] - 2026-12-21

### Fixed
- **A flag value spelled `-generate` or `-g` disappeared from generated code.** `where -if tag eq -generate` filtered correctly when run, but `generate ssql` printed `where -if tag eq` and `generate sql` refused the condition: recording each stage dropped every word spelled like the `-generate` flag. It now asks the command's own parser which words are that flag (autocli v4.26.0), so a value, or an `-arg` value, spelled that way stays.

## [4.149.2] - 2026-12-19

### Fixed
- **A multi-file `from` with stages carried on past a file that failed.** `ssql from csv a.csv b.csv -- where …` printed a.csv's rows and exited 0 when b.csv was missing or lacked a field the stages used. The first failing file is now the command's error, with or without `-unordered`.
- **`generate sql` missed blank text cells.** `where -if note eq ''` found a row with an empty `note` in ssql and generated Go, and nothing in DuckDB, Postgres or DataFusion, which read an empty CSV cell as NULL; `ne x` missed it the same way. A condition now compares a CSV text column as `COALESCE(note, '')`, in `generate rust` too. A column of ISO dates or date-times, which the engines read as dates, is not covered.
- **Schema mode gave the wrong reason for a `<( … )` whose columns depend on the data.** With a `pivot` inside a join's right side, it said only that a stage inside had failed, and Ctrl-X f and `run -check` passed that on. It still refuses, since a failure looks the same from outside, but now names both causes. The same for `union`, `merge`, the set operations and `traverse`.
- **A generated program wrote `+Inf` and `NaN` into CSV and TSV.** `update -set-expr q 'a / b'` with `b` zero gives no value in ssql (an empty cell); a generated program printed the float. The CSV and TSV writers now write an empty cell, as the JSON writer already wrote null. Typed codegen also compiled `0.0 / 0.0` and `x / 0` into Go that Go refuses ("division by zero"); a constant zero divisor now compiles.
- **A generated record-mode program wrote no header when no row matched.** `to csv` wrote one empty line and `to tsv` nothing, where ssql, typed programs and SQL write the header. Each stage now asks its own schema mode for its columns while the program is generated (in the same process, about 1 ms a stage), and the sink writes them when no row arrives.

### Documentation
- **A sort with ties under `generate sql`.** The codelab now says that ssql's sort is stable and an engine's is not, so `sort dept | limit 1` may pick a different tied row in SQL; end the sort key with an id when the choice matters.

## [4.149.1] - 2026-12-18

### Fixed
- **Ctrl-X o wrote the time zone into the line.** Optimising `ssql from emp.csv | …` gave `ssql from emp.csv -tz Australia/Sydney | …`: the rewrite pinned the zone `from` resolved, as the explore page's preview did until v4.120.2. The key now rewrites in your terms (`generate ssql -as-written`): a `-tz` you typed stays, and none is added. Found by Peter on a Mac; bash had it too.
- **`group-by` with no field and no aggregate did nothing, quietly.** It printed one empty record and exited 0, and `generate go` failed with an internal message ("Subset: projection produced an empty schema"). It now refuses in every mode and says what it needs: fields to group by, an aggregate such as `-count n`, or both.

## [4.149.0] - 2026-12-18

### Added
- **zsh, macOS's own shell: `eval "$(ssql -shell-init zsh)"` in `~/.zshrc`.** Tab completion and every Ctrl-X key, in emacs and vi mode, with the same keys and the same answers as bash (each key asks `ssql -keypress`, DFC176). Tab does more than in bash: zsh passes the whole line, so at a field or value slot after a pipe Tab lists the upstream's real fields and values where bash offers `Use-Ctrl-X-f` (only when every command upstream is ssql and writes nothing, within 2 seconds; otherwise Ctrl-X f still does it). It works whether `~/.zshrc` runs `compinit` before the line, after it, or not at all (a new Mac's `~/.zshrc` is empty: the script then starts it with `compinit -i`). Two differences from bash, both zsh's own conventions: the editor key is Ctrl-X Ctrl-E only (vi command mode keeps `v` for visual mode), and the edited line comes back to the prompt rather than running.

### Changed
- **Bare `ssql` gives one setup line per shell.** It no longer lists the seven per-key flags under it (they still work); Ctrl-X ? lists the keys, and its last line points to that setup line.
- **The shell scripts refuse a shell they cannot run in, out loud.** `ssql -shell-init` and every key-binding script now print why and bind nothing under zsh or under bash older than 4 (macOS's `/bin/bash` is 3.2), instead of failing part-way through. The install and shell guides say bash 4 or later, and give the zsh line for a Mac.

### Fixed
- **Ctrl-X f completes a value after a quote you typed yourself.** `where -if name eq 'Le` then Ctrl-X f now gives `'Lee Ann' `; the opening quote used to reach the completer with the value and match nothing.
- **Ctrl-X r's timing line works on a Mac.** It timed with `date +%s%N`, which only GNU date understands; it now uses bash's own clock (`EPOCHREALTIME`).
- **On bash 5.3, re-sourcing the script left the pre-v4.148.13 keys bound.** bash 5.3 lists `bind -x` bindings in a new form, which the give-back did not recognise, so a shell that had the old Ctrl-O, Ctrl-T or Alt keys kept them after `eval "$(ssql -shell-init)"`. Found by the new macOS CI job, which runs Homebrew's bash 5.3.

## [4.148.14] - 2026-12-16

### Fixed
- **A paste straight after Ctrl-X ran the pasted lines.** A terminal wraps a paste in markers so bash inserts it as text, but while Ctrl-X waited for its second key the opening marker was taken as that key: `[200~` landed in the line and each pasted line ran as if typed. bash's own Ctrl-X prefix did this in emacs mode already; v4.148.13 made Ctrl-X a prefix in vi insert mode too, where a paste had been safe. `ssql -shell-init` now binds Ctrl-X followed by a paste to the paste itself, in emacs and vi mode, so the paste is inserted and the pending Ctrl-X is dropped.

## [4.148.13] - 2026-12-15

### Changed
- **The shell keys are now all Ctrl-X and a key, the same in emacs and vi mode:** Ctrl-X f completes a field name or value (was Ctrl-O), Ctrl-X o optimises the pipeline (was Ctrl-T), Ctrl-X h is help at the cursor (was Alt-h), Ctrl-X g shows the generated Go (was Alt-g), Ctrl-X r compiles and runs it (was Alt-r), and Ctrl-X ? lists the keys (was Alt-H). Alt keys only worked in emacs mode, and on a Mac only with Option set to act as Meta; Ctrl-O and Ctrl-T took bash's own operate-and-get-next and transpose-chars. Re-running `eval "$(ssql -shell-init)"` in an open shell gives the old keys back to bash. Tab's reminder in a field slot is now `Use-Ctrl-X-f`. The playground and the explore page use the same keys (Ctrl-X with text selected is still cut), and the FAQ names them.

## [4.148.12] - 2026-12-15

### Fixed
- `generate sql` and `generate rust`: a float cast to a decimal (`cast -type x decimal:S`, `decimal(x, S)`) now rounds the way exec and generated Go do, by the float's shortest spelling. DuckDB and DataFusion rounded the binary value (`9.995` became `9.99`, not `10.00`) and lost digits past 2^53 (`1.2345678901234567e16` became `12345678901234567.68`); Postgres kept 15 significant digits.

## [4.148.11] - 2026-12-14

### Changed
- Playground: a links bar under the heading (GitHub, Install, the ten-minute codelab, Why ssql, Performance; each opens in a new tab) and a one-line description of what ssql is. A first visit now shows a join, a grouped aggregate, an expression and a sort, already run, where it used to show `ssql from employees.csv | ssql to table` waiting for Run.

### Fixed
- Homebrew on macOS: the cask now removes the quarantine attribute after install. The binary is not signed or notarized, and Homebrew quarantines every cask download, so Gatekeeper could refuse the first run of `ssql` with "Apple could not verify ssql is free of malware".

## [4.148.10] - 2026-12-14

### Fixed
- `to explore`: numbers a double cannot hold (an int64 past 2^53, an int128, a decimal past about 15 digits) were rounded by the browser. The grid showed the wrong digits, and the rows the page handed back to the engine carried them, so a `where` on the exact value found nothing. The page now keeps such a number as its text: it shows every digit, sorts exactly and goes back to the engine as the same number. Charts still plot it as a double.

## [4.148.9] - 2026-12-13

### Security

- **`ssql serve` could be driven by any web page its user visited.**
  `/api/execute` ran a pipeline sent cross-site as `text/plain` (a
  request browsers send without a preflight), `to csv PATH` and `tee`
  included; a request under another `Host` name was answered in full,
  so DNS rebinding could read results; and `GET /explore?pipeline=…`, a
  link or an `<img>`, ran writers too. serve now refuses cross-site
  POSTs (Go's `CrossOriginProtection`; curl and scripts still work),
  answers only a `Host` that names the machine (IP, `localhost`, its
  host name, `HOST.TAILNET.ts.net`; 421 otherwise), and holds an
  `/explore` link's pipeline to the readonly check. The readonly check
  also learned `generate … FILE`, `-catalog-used`, `serve`, `lsp` and
  `codelab`.
- **The explore page:** a share link no longer runs its server pipeline
  when opened (it fills it in and waits for **Run server pipeline**),
  and no longer carries the page's `?token=`. Every CDN script and
  stylesheet in the explore and chart pages carries a SHA-384
  `integrity` hash, and React is pinned to 18.3.1 instead of `@18`.

### Fixed

- **The explore builder and grid write `-arg` for a column named like a
  flag.** A column whose name began with `-` or `+` went bare into
  `sort`'s and `group-by`'s field slots: `sort -x` failed as an unknown
  flag, and `group-by +` read the `+` as a clause separator and answered
  wrongly with exit 0. The page now writes `sort -arg -x`, so the bar's
  text is also right to paste into a terminal (`ssqlUIPositional` in the
  shared UI layer).

## [4.148.8] - 2026-12-12

### Fixed

- **`to tsv` refuses a value it cannot hold.** TSV has no quoting, so a
  value with the separator (a tab, or the `-separator` character) or a
  line break in it split its row into extra columns, exit 0, in every
  lane. Exec, generated Go, DuckDB's `COPY` and `generate rust` now
  stop with an error naming the column, and say to write CSV or to
  replace the character first. A column name holding one is refused
  too. `ssql.TSVCellError` is the check; `ssql.TSVConfig` gains
  `Fields`.
- **A CSV or TSV with a header and no rows describes its columns.** It
  wrote nothing, not even a `_schema` line, so no stage after it checked
  a field (`update -set-expr d 'nope'` exited 0) and `to csv` wrote an
  empty file. It now writes the `_schema` line (types `any`, as schema
  mode predicts them) and no rows.
- **`to tsv` writes the header when there are no rows**, as `to csv`
  does, in exec and in generated typed programs. (A generated record
  program that does not know its columns still writes nothing.)

## [4.148.7] - 2026-12-08

### Fixed

- **`from csv` and `from tsv` refuse ssql's own stream** (JSON Lines that
  starts with a `_schema` line), in a run and in schema mode, and say to
  leave the stage out: every ssql stage already reads the stage before
  it. `… | ssql from csv` failed on a "bare \" in non-quoted-field" that
  named nothing, and `… | ssql from tsv` read the JSON as rows of
  mangled cells and exited 0.
- **An input with no `_schema` line that is a `<( … )`** (a join's right
  side, `union -file`, `merge`, the set operations, `traverse
  -start-file`) is now told what is wrong: a stage inside it failed, or
  it ends in a `to` stage such as `to jsonl`, which writes plain rows. The
  advice `<(ssql from jsonl /dev/fd/63)` was meant for a headerless
  `.jsonl` file, which keeps it.

### Added

- **Docs and playground:** `doc/cli-signal-processing.md` and a new
  playground example put the original and the low-passed signal on one
  chart (a join by `index`). The FAQ lists the question among its
  examples.

## [4.148.6] - 2026-12-06

### Fixed

- **`ifft` places each row at its bin by the `index` field** (`fft` writes
  it), so a bin a `where` dropped is zero. It read the rows as bins 0, 1,
  2… whatever their index, so `fft | where -if frequency ge 10 | ifft`, a
  high-pass, moved every remaining frequency down (a 20 Hz tone came back
  at about 12 Hz) and shortened the signal, exit 0. Exec and generated Go
  share the reader (`ssql.SpectrumBins`); a repeated, negative or
  fractional index is an error, and `IFFTFilter` no longer swallows one.
  Input without an index is read in row order, as before. Dropping the
  highest bins (a low-pass or band-pass written as a `where`) still
  shortens the signal: set those magnitudes to 0 with `update`.
- **`doc/cli-signal-processing.md`:** the low-pass and band-pass examples
  zero their bins with `update` (they shortened the signal), and the
  section says how `ifft` places bins. Found through the FAQ: a visitor's
  high-pass answer copied the doc and was marked verified (DFC169
  §12.34).

## [4.148.5] - 2026-12-02

### Changed

- **`join -as KEY NEW` on an inner join's own right key is refused**
  (`-on a_kind kind -as kind a_kind_name`, `-using kind -as kind k2`), in
  every lane. In an inner join the copy always equals the left key, so it
  is a mistake for the column meant, usually a name or label. A left,
  right or full join keeps it, empty where nothing matched. Found by the
  FAQ, whose model wrote it meaning the looked-up name and called the
  ids it got back right (DFC169 §12.31).

### Fixed

- **The playground draws charts again.** A chart showed as a white box.
  Chrome leaves a sandboxed frame blank when its `srcdoc` is cleared and
  set in the same task, so each chart now gets a fresh frame. The chart
  file is found from what the pipeline wrote, not by parsing `-o`.
- **`to explore` in the playground makes the full workspace.** A page
  made there was the light viewer, with no engine. The playground now
  hands its own engine to `to explore` (`wasm.Engine`), so the page runs
  pipelines like one made by an installed ssql.

## [4.148.4] - 2026-11-29

### Security

- **A chart page ran script from a field name.** `to chart`'s page put
  field names, and the heatmap's hovered values, into `innerHTML`
  unescaped, so a column named `<img src=x onerror=…>` ran its script.
  Every value now goes through an escaping helper, and `to animate`'s
  error is set as text. In the playground, chart output was shown in a
  same-origin frame and a link runs its pipeline automatically, so a
  crafted link could run script in the playground's page. The chart frame
  is now sandboxed (`allow-scripts allow-downloads`, an opaque origin).
  `scripts/playground-test.sh` checks both, and all three checks were
  watched failing on the old code (DFC169 §12.16).

### Added

- **Playground workspace links (`#w=`)** carry a pipeline and the files
  it reads, raw-deflated in the URL fragment, so no server ever sees the
  data. The page writes the files into its virtual filesystem, the way an
  upload does, runs the pipeline, and says which files came with the link
  and which sample each replaces. File names are checked (letters,
  digits, `_ - .`, a .csv/.tsv/.json/.jsonl extension, no `..`). At most 8
  files and 256 KB, inflated, are accepted. A bad link loads nothing and
  says why. The FAQ uses these links for answers over a visitor's pasted
  files.
- **`signal.csv` in the playground**, a 100 Hz signal (t, amplitude),
  with an fft example. It was the FAQ's one sample the playground lacked,
  so signal answers had no playground link.
- **`cast.csv` in the playground: six degrees of Kevin Bacon.** 12,090
  rows of which actor was in which film, real casts from Wikidata (CC0):
  popular films plus all of Kevin Bacon's. `traverse -from actor -to
  movie -both -start "Kevin Bacon" -path route` finds the films linking
  him to anyone in it (Marilyn Monroe: JFK, Jack Lemmon, Some Like It
  Hot). A playground example shows it, and `scripts/fetch-cast-data.sh`
  rebuilds the file. The CLI codelab has a section on it ("Six degrees of
  Kevin Bacon: an undirected graph") over a 31-row slice in the codelab
  data, so `ssql codelab` ships it. It then runs the same pipeline on the
  full file, read by `from` from the playground's URL
  (`https://rosscartlidge.github.io/ssql/data/cast.csv`).

### Changed

- **A stray argument after a flag names the flag** (autocli v4.23.2):
  `window -rank salary dept_rank` said only "window takes no positional
  arguments"; it now leads with "-rank takes 1 argument (result), so
  \"dept_rank\" is left over". Every command gets it; the FAQ's model
  took two corrections without finding the fix from the old wording.

### Fixed

- **Schema mode accepted an unknown field inside an expression.** Every
  expression flag (`update -set-expr`/`-if-expr`, `where -if-expr`,
  `group-by -expr`/`-stream-expr`, `window -stream-expr`) checked its
  field names only at the first row, so schema mode, Ctrl-O and `run
  -check`, which have no rows, passed `update -set-expr diff
  'top_earner_wage - avg_wage'` after a group-by that made no
  `top_earner_wage`. Each now checks against the input header before any
  row, in exec too, and says which flag and expression: `update -set-expr
  diff 'top_earner_wage - avg_wage' references unknown field(s):
  top_earner_wage (available: …)`. Found by Ross through the FAQ, which
  had called the pipeline checked (DFC170 §7).
- **A `let` binding failed as an unknown field.** `update -set-expr d
  'let x = wage; x * 2'` stopped at the first row with "unknown field(s):
  x", in exec and in generated record code. A name a `let` declares is not
  a field. (`generate sql` has no `let` and refuses it, as before.)
- **`group-by -help` says FIELDS may be left out**: with none, the whole
  input is one group. The CLI codelab shows it with "who earns the most,
  and how far above the average".

## [4.148.3] - 2026-11-23

### Fixed

- **An `update` expression that read a column the same update creates
  failed late and without the fix.** Every assignment of one update sees
  the row as it entered (`ssql conventions -category evaluation`), so
  `update -set-expr amt '…' -set-expr check 'amt * 3'` is an error, but
  exec reported only "expression references unknown field(s): amt" at the
  first row, and schema mode (Ctrl-O, `run -check`, the FAQ's pre-flight)
  accepted it. Both now refuse up front, as `generate sql` already did,
  saying this update creates the field and to pipe into a second update.

## [4.148.2] - 2026-11-23

### Fixed

- **Schema mode said `flatten` makes no new columns.** Its keys are data,
  so unless the input header already lists `FIELD.key` (a JSONL source's
  does), schema mode cannot know them, but it answered a header without
  them. A stage after it that named a key, such as `cast -type payload
  json | flatten payload | group-by payload.user_id`, was refused by
  schema mode, `run -check` and Ctrl-O while the pipeline ran fine. The
  answer is now "unknown" (no header). A field whose type can never hold
  an object (a `string` from `extract`, say) is refused up front, as the
  run refuses it, and JSON text in a string gets the hint `cast -type
  FIELD json first` in both. Found by the DFC169 FAQ, whose model was told
  three times that `payload.user_id` did not exist.

## [4.148.1] - 2026-11-21

### Fixed

- **`group-by -count order_id count` got the wrong hint.** SQL's
  `COUNT(col)` habit makes `-count` take `order_id` as the new column's
  name, which leaves `count` as an unknown group-by field. The error then
  said "flags need the dash". It now says what `-count` took and suggests
  `-count count`, both when the pipeline runs and in schema mode. Found by
  the DFC169 FAQ, whose model followed the old hint the wrong way twice.
- **`join -as RIGHT NEW` with a right field the right side lacks copied
  nothing, exit 0**, in every lane; the stage after it refused NEW, far
  from the mistake. It now fails with the right side's fields and the
  argument order. Found by the DFC169 FAQ harness, when a model wrote
  `-as src_name name` with the arguments reversed.
- **A CSV/TSV column with no values (all blank, or a header with no rows)
  broke typed code generation**, which inferred it as a nullable
  `*string`:
  - `where`, `sort`, `-max`, `update -set` and `cast` refused it;
  - `to jsonl` wrote `null` where exec writes `""`;
  - `fill -default` wrote `<nil>`.

  It is now a `string` of empty values, as exec reads it. Found by the
  DFC169 FAQ, when a visitor pasted a header with no rows.
- **Typed `group-by` counted a blank text cell as a value.** `-min`,
  `-first`, `-last`, `-any`, `-mode`, `-count-distinct` and `-string-agg`
  over a text column with blanks gave `""` or an extra distinct value.
  Exec and SQL skip a blank as missing (DFC124). The typed lanes now skip
  it too.

## [4.148.0] - 2026-11-15

### Fixed

Schema mode (`SSQL_MODE=schema`, `generate schema`, Ctrl-O, `run -check`) is
now held to exec's own output header by three gates (DFC170). They found:

- **Unknown fields passed silently.** group-by, fill, update, exclude,
  include, window, explode, flatten, describe, extract, resample, pivot,
  unpivot and rename answered schema mode before their own field check:
  `group-by department` gave `n`, exit 0. Each now checks first, as exec
  does.
- **An undetermined schema read as an empty one.** After `pivot`, the
  next stage refused every field it named ("unknown field x (available:
  )"). Unknown is now no header, as in exec, and `generate schema` says
  so on stderr.
- **Wrong names and types.** The `-arg FIELD` form, a path into a list
  (`include tags.0`), group-by's result order, `from jsonl -type`,
  resample's value types, explode's element type, and a column an
  `update -set-expr` retypes (`inet(ip)`). Most commands now answer schema
  mode with exec's own header code; the hand-written argument parsers
  that remain (serve's completion walk) are held to it by a shadow test,
  which found update's `-s`/`-e`/`-b` and group-by's `-e` adding nothing,
  and join treated as passing its left side through.
- **Sources read all their data.** arrow, xlsx, wav, `-sample` and lists
  of files wrote every row in schema mode, and a stage after them
  processed them: an arrow file followed by `sort` took 3 s and 480 MB
  on 3 M rows, now 0.1 s. Schema mode writes the header and stops.
- **`from csv a b -- STAGES` wrote no schema at all** in schema mode.
- **`update -set-expr` columns are typed in schema mode** from the
  expression, by the same transpiler that types them in generated typed
  code, where they were "any" (or the old column's type when the
  expression overwrote one).
- **The signal commands refused schema mode** ("no signal data found");
  they now answer with exec's header.
- **convolve, correlate and ifft accepted a missing column** in exec,
  record and typed code, and printed a signal of zeros with exit 0. They
  now refuse it, as fft and spectrogram did.

## [4.147.0] - 2026-11-15

### Changed (breaking)

- **Parquet, Arrow and XLSX are packages of their own**: `github.com/rosscartlidge/ssql/v4/parquet`, `…/arrow` and `…/xlsx`. The root and `typed` packages no longer import Apache Arrow, Parquet or excelize, so a program links them only when it imports the format, and `ssql generate go` imports exactly the formats a pipeline reads or writes. A generated CSV program now links in 0.6 s at 11.5 MB, against 1.5 s and 46 MB before. The old names are gone, with no forwarders: ssql has no outside users yet, so this is a minor release ([DFC168](doc/research/dfc168_heavy_formats_as_packages.md)). The renames:

  | Before | Now |
  |---|---|
  | `ssql.ReadParquet`, `ReadParquetColumns`, `ReadParquetFiles`, `ReadParquetFromReader` | `parquet.Read`, `ReadColumns`, `ReadFiles`, `ReadFrom` |
  | `ssql.WriteParquet`, `WriteParquetToWriter`, `ParquetWriteOption` | `parquet.Write`, `WriteTo`, `WriteOption` |
  | `ssql.WithRowGroupSize`, `WithCompression`, `WithColumnTypes` | `parquet.WithRowGroupSize`, `WithCompression`, `WithColumnTypes` |
  | `ssql.CheckParquetSchemas`, `ParquetRowCount`, `ParquetSchemaFields` | `parquet.CheckSchemas`, `RowCount`, `SchemaFields` |
  | `typed.ReadParquet[T]`, `ReadParquetSafe`, `ReadParquetFiles`, `ReadParquetParallel`, `ReadParquetFilesParallel`, `ReadParquetFromReaderAt`, `ReadParquetSafeFromReaderAt` | `parquet.ReadTyped[T]`, `ReadTypedSafe`, `ReadTypedFiles`, `ReadTypedParallel`, `ReadTypedFilesParallel`, `ReadTypedFromReaderAt`, `ReadTypedSafeFromReaderAt` |
  | `typed.WriteParquet[T]`, `WriteParquetToWriter` | `parquet.WriteTyped[T]`, `WriteTypedTo` |
  | `Stream[T].WriteParquet`, `Stream[T].WriteParquetToWriter` | `parquet.WriteStream(s, …)`, `parquet.WriteStreamTo(s, …)` |
  | `typed.ParquetOption`, `ParquetStrict`, `ParquetColumns`, `typed.WithRowGroupSize`, `typed.WithCompression` | `parquet.Option`, `Strict`, `Columns`, `parquet.WithRowGroupSize`, `parquet.WithCompression` |
  | `typed.ParquetSource`, `ParquetConstant`, `ReadParquetSources`, `ReadParquetSourcesParallel`, `CatalogParquetSources` | `parquet.Source`, `Constant`, `ReadSources`, `ReadSourcesParallel`, `CatalogSources` |
  | `ssql.ReadArrow`, `ReadArrowFromReader`, `WriteArrow`, `WriteArrowToWriter`, `ArrowWriteOption`, `WithArrowColumnTypes`, `ReadAtSeeker` | `arrow.Read`, `ReadFrom`, `Write`, `WriteTo`, `WriteOption`, `WithColumnTypes`, `ReadAtSeeker` |
  | `ssql.ExtractSignalFromArrow`, `ExtractSignalFromArrowReader` | `arrow.ExtractSignal`, `ExtractSignalFrom` |
  | `ssql.ReadXLSX`, `WriteXLSX`, `ReadXLSXSheetNames`, `XLSXConfig`, `DefaultXLSXConfig` | `xlsx.Read`, `Write`, `SheetNames`, `Config`, `DefaultConfig` |

- **A catalog's local Parquet shards are read in process only when package parquet is linked**: `ssql.ProcessCatalogShards` on a local Parquet shard in a program that does not import it fails, naming the import to add (`import _ "github.com/rosscartlidge/ssql/v4/parquet"`). The CLI and generated catalog programs link it.
- **`HTTPFile.SetPrefetchMaxRange`** sets one file's coalesced prefetch request size; it replaces a package variable that tests reassigned.

### Fixed

- **A generated `to xlsx` program did not compile**: its error branch named an undefined `ctx`. No test had built one; `TestGeneratedProgramLinksOnlyItsFormats` builds and runs a program per format, in record and typed mode.

## [4.146.0] - 2026-11-11

### Added

- **`ssql conventions -category sidecar`**, and [CSV Schema Sidecars](doc/csv-sidecars.md), a reference for the file that types a CSV: the smallest `datapackage.json` and CSVW file that work, where ssql looks and what overrides it, the type map, the `ssqlType` key ssql adds for decimals, int128 and inet, date formats, what is refused, and writing one.

### Fixed

- **Help at the cursor headed a nested command by its last word**: Alt-h, and hover in `ssql lsp`, on `ssql from csv …` showed "ssql csv - Read CSV…" where `-help` says "ssql from csv". Fixed in autocli v4.23.1 (`HelpAt` now shares `-help`'s heading).
- **A file given directly to `join`, `traverse -start-file`, `union`, `merge`, `except` or `intersect` ignored its schema sidecar** in every lane, so `join a.csv` read a declared `decimal:2` or text column by sampling where `join <(ssql from csv a.csv)` read the declared type. A named side file is now read as `from FILE` reads it. In `generate sql` the same bug hit bare `ssql from a.csv` (it was the bare file, typed by the engine's sniffing), and `union -file a.csv` was refused with a message about JSONL; both now translate as `from csv`. ([DFC146](doc/research/dfc146_csv_schema_sidecars.md))
- **A schema sidecar naming a column the file does not have was blamed on `-type`**: "-type names column(s) not in the header", for a flag the user never gave. The message now names the sidecar (or `-format`, or `-type`, whichever named the column) and the way past it. A file given to `join` and the other side-input commands is checked the same way, and `from tsv FILE -type TYPO int` is refused instead of silently ignored outside schema mode.
- **The API reference said a sidecar's non-ISO date format is refused**; it has been honoured as the column's cell pattern since DFC147.

## [4.145.0] - 2026-11-10

### Added

- **Bash's editor key opens the pipeline laid out** (`ssql -edit-keybinding`, part of `-shell-init`): Ctrl-X Ctrl-E, or `v` in vi command mode, opens the line in `$VISUAL` with its ssql pipeline one stage to a line within 80 columns, and bash runs it when you save and quit, as before. Text around the pipeline stays where it was; a line that is not ssql, is half typed, or holds a `$(…)` opens unchanged. ([DFC167](doc/research/dfc167_editor_pretty_and_lsp.md))
- **`ssql lsp`, a language server for the ssql pipelines in shell files**: completion of `ssql` where a stage starts, of commands, flags, and the fields and values flowing in from upstream (and of fields and functions inside an expression), hover with a flag's or command's help, a mark on a stage that would be refused with the stage's own message, and formatting with `generate pretty`. `ssql lsp -nvim-config` prints the Neovim (0.11+) configuration. It runs nothing that holds a `$(…)`, a redirection or a command other than ssql, and nothing that reaches another host while you type. ([DFC167](doc/research/dfc167_editor_pretty_and_lsp.md))

### Fixed

- **Ctrl-O's value completion could run a command substitution inside double quotes**: the guard deciding whether the upstream may run skipped everything quoted, but bash still runs `$(…)` and backticks in `"…"`, and an unquoted `\'` opened a "quote" bash never saw. Both now keep the upstream from running.

## [4.144.0] - 2026-11-10

### Added

- **`ssql generate pretty`: the pipeline as written, one stage to a line, within 80 columns** (`-width N`). A long stage breaks between its clauses (a flag the command declares, or a clause separator), and a process substitution is laid out in place. The output is a bash pipeline: it runs the same, reads back through `-pipeline` and `-script` to the same stages, and formats to itself. An argument longer than a line, such as a long quoted expression, cannot be split without changing it, so its line runs over and a warning names it.

### Changed

- **`generate rust -run` compiles the program in a few seconds:** without optimisation, while DataFusion keeps its own. The lookup pipeline compiles in 6 s where it took 16 s, with the same run time. A large CSV or TSV output runs slower (14.6 M rows to a CSV file: 9.1 s against 4.0 s). `-build` still optimises fully. ([DFC157](doc/research/dfc157_generate_rust.md) §3.4)

### Fixed

- **A `-script` or `-pipeline` written with backslash line continuations passed a stage a word with a leading space** (`update -set-expr a x \` then `-set-expr b y` gave update the argument `" -set-expr"`), because the lines were joined with a space and the kept backslash escaped it. The continuation is now dropped before the join.
- **`generate rust` rebuilt DataFusion, for minutes, whenever any of its ~280 dependencies published a patch release,** and kept every old build (ten copies, 9 GB, in two weeks). The dependency versions are now pinned in ssql (the ones the rust lane tests) and every build uses them. The old builds can be removed with `rm -rf ~/.cache/ssql/rust/target`, at the cost of one DataFusion build.

## [4.143.0] - 2026-11-09

### Added

- **`generate rust` writes `to json FILE` and `to jsonl FILE`** with Arrow's JSON writer, where it refused them. A time is an RFC 3339 instant with its `Z`, also on stdout (it had none, which a reader other than ssql takes as local time). `to json` is a JSON array, every key in every object, `[]` for no rows; exec indents it, Arrow does not. A float is spelled `1.0e20` where exec writes `1e+20`.
- **`generate rust` writes `to csv FILE` and `to tsv FILE`** with Arrow's CSV writer, where it refused them before. A time is an RFC 3339 instant (`…Z`), as DuckDB's `COPY` writes it: the same time when read back, without the cell's own offset. A float is spelled `1e20` and `2.0` where exec writes `1e+20` and `2`. `-time-format`, `-sidecar` and a separator of more than one byte are refused. A file that cannot be created is named in the error.

### Fixed

- **`generate rust`'s `to json` printed JSONL, and so did `to markdown` and every other sink it has no writer for.** `to json` writes a JSON array; the others are refused, naming the sinks it writes.
- **`generate rust`'s `to csv` wrote nothing for no rows** where exec writes the header, and **its `to tsv` printed JSONL.** Both now go through the same writer.
- **`generate rust` ignored `to csv -time-format`** on stdout and wrote its own format. It is refused, with the reason; a sink now stamps its options for stdout too, so a backend can see them.
- **`to tsv -separator ab` wrote `a`, and a multi-byte character wrote its first byte,** silently. A separator is one character, decoded whole: `-separator →` works, and `ab` is an error.

- **`generate go -run` and `generate rust -run` leave nothing behind, also when interrupted.** Ctrl-C (or SIGTERM, SIGHUP) is passed on to the build or the program; ssql waits for it, removes the build, and then dies of the same signal, so a shell loop around it stops. Before, an interrupted run left its ~47 MB Go build in `/tmp`, and every Rust run left its ~170 MB binary in `~/.cache/ssql/rust/target`. DataFusion's own build stays there as the cache. `-build` keeps only the binary it was asked for.
- **Two `generate rust -run`s at once could each run the other's program:** both built to `target/release/ssqlgen`. Each build now has its own package name.

## [4.142.0] - 2026-11-07

### Added

- **`group-by -collect` has a typed form,** parallel, each group's list in file order. **Library:** `ssql.TimeText`, `ssql.CollectList`.

### Changed

- **A `where` on a joined column now moves into the side table in `generate go`, `generate sql`, `generate rust` and `generate ssql`.** It reaches past an `include` or `exclude` that keeps its column, across a chain of joins, and through `-as`, and a lookup whose clauses share one table is split into one join per clause so that a filter restricts only its own. On the 1.2 GB lookup pipeline the typed program went from 1.02 s and 15.5 s of CPU to 0.90 s and 13.3 s. A filter that drops nothing costs about 11% more CPU and 700 MB more memory on 14.6 M rows, with the same wall time (DFC165 §9).
- **A time turned into text is on the pipeline zone's clock in every lane:** `cast -type t string`, `-string-agg`, `-collect`, `string(t)`, and a time read as text, as RFC 3339 (`hour()` and `format()` already read that zone; SQL cannot see the offset a cell carried). Writers do not convert: `from csv | to csv` keeps each cell's own offset.
- **A generated program whose stage reads its input's order runs serially** where it would otherwise lose it (below). `generate go -explain` names the stage.

### Fixed

- **After a parallel stage, `limit`, `limit -last`, `offset`, `sample`, `resample`, `group-by -presorted` and a fold, every record-path stage (such as `fill -down`), and `to table` and `to lines`, read rows in the order the parallel shards delivered them,** not file order, so typed programs could answer differently from exec: `where | limit -last 2` returned rows from whichever shard finished last.
- **Library mode and JSON-array sources hand shards batches, not runs of the input,** so `-first`, `-last`, `-string-agg`, `-mode`, `-arg-*`, a window and a sort's ties over them were not in arrival order. Those pipelines now take the serial plan.
- **The optimiser moved a `where` on a name the join does not produce into the right file,** so `join k.csv -on a kind -as kind_name x | where -if kind_name eq Y`, which fails in exec, ran under `generate ssql` and answered. The same with `-suffix` and `-exclude-right`. It now stays and fails.
- **`-first`, `-last`, `-collect` and `-string-agg` gave wrong answers over a large input in `generate sql` and `generate rust`,** different from run to run, because an engine keeps no row order unless it promises to: over 3 M rows `-first` answered 954250 where the answer is 0, on DuckDB and DataFusion, and Postgres plans `array_agg` in parallel by default. They now translate only where the order is guaranteed: after a `sort` on every engine, as `first(x ORDER BY key)`; on DuckDB with no sort, through `row_number() OVER ()`, which its documentation promises and which costs about the serial plan (`-first` and `-last` over 14.6 M rows, 0.83 → 3.95 s; a typed program takes 0.58 s in file order). Everywhere else they are refused with the reason and the way out.
- **`limit` and `offset` with no `sort` are refused on Postgres and DataFusion, and on every engine after a stage whose output order it does not promise** (a join, `group-by`, `distinct`, a sample). DuckDB documents the order through a single source, `where` and projections, so those stay.
- **The optimiser deleted a `sort` before `group-by -collect`,** so every generated lane listed the file's order where exec listed the sorted one.
- **A join's `<(…)` side that could not be translated became the literal table `/dev/fd/63`.** It now fails, with the side's reason.
- **Postgres rejected a join's filtered right side after a subquery:** both took the alias `__q` ("table name specified more than once"). Each side now has its own.
- **DataFusion called the key ambiguous in `join a -using k | join b -using k`.** The first join is now nested in that dialect.
- **A join's right side with a `where` gave one left row its matches in an order that changed from run to run** in typed programs: it was a parallel read fanned in with `Serial()`. It now keeps file order with `Stream.InOrder()`, still reading in parallel.
- **`to csv FILE` under `generate sql` printed the rows and wrote nothing, exit 0,** in every dialect, for every file sink; `generate rust` did the same on everything but Parquet. On DuckDB `to csv`, `to tsv`, `to json`, `to jsonl` and `to parquet` with a file are now a `COPY … TO`, and the file reads back as exec's. A time in CSV or TSV is RFC 3339 in UTC, the instant rather than the cell's own offset; in JSON it is DuckDB's `2024-03-05 01:02:03+00`. Postgres, DataFusion and rust refuse a file they do not write yet. In SQL, so do `to xlsx`, `to arrow`, `to wav`, `to lines FILE`, `to markdown -output`, `to chart`, `to animate`, `to explore`, `-sidecar` and `-time-format`.
- **`string(t)` of a time printed Go's `Time.String()`** in exec, which nothing parses back.
- **SQL `-string-agg`, `-collect`, `cast` and `string()` of a time** printed the engine's own text.

## [4.141.0] - 2026-11-06

### Added

- **`resample` and `bucket()` over int128 and decimal.** A decimal or int128 value is resampled as a float, as typed code already did; a decimal or int128 epoch axis keeps its type, and `bucket()` of one is exact at its own scale (a width finer than a decimal's scale is an error).
- **Library:** `ssql.IntoColumn` and `ssql.SetLiteral` (update `-set`'s literal-into-column rule, shared by the interpreter and generated code), `ssql.TextOf`, `ssql.BucketInt128`, `ssql.BucketDecimal`, `ssql.WelfordOf`, `Welford.SampleVariance`, `ResampleConfig.CheckFields`.

### Changed

- **A `-lag-default`/`-lead-default` default fills only past the partition's edge,** as SQL's `LAG(x, n, d)` does: a neighbour that exists with a missing value stays missing (it took the default).
- **Statistics match DuckDB's arithmetic to the bit:** `-percentile` and `-median` interpolate as `lo·(1−d) + hi·d`, `-variance` and `-stddev` are a plain Welford pass (the typed lane folds a group's values once rather than merging shard states), and a variance or deviation of one value has none, as SQL's `var_samp` is NULL (it was 0). Postgres and DataFusion compute some of these with other formulas and can differ in the last digit.
- **SQL refuses a sum or average of a bool or a time, and a quantile or deviation of a non-number,** at generation, as the interpreter does; DuckDB answered them.
- **A missing value sorts first ascending and last descending in every lane:** the SQL says `ASC NULLS FIRST` / `DESC NULLS LAST` in `sort`, `top`, `window -order` and `limit -last`, and generated Rust sorts the same way (the engines put NULL last ascending).
- **`resample` skips a record with no timestamp** (counted on stderr; it was an error), as the SQL lane and pandas do, and refuses a `-value` that is the `-time` field.

### Fixed

- **SQL `group-by -first`/`-last`/`-any` skip a missing value,** as exec does; they took a NULL row's NULL. `-collect` skips one too, lists an empty group as `[]`, and lists an address as its text.
- **SQL `-arg-max`/`-arg-min` skip a row with no BY** on Postgres and DataFusion, where DESC put the NULL first.
- **`window -min` over a running or sliding frame was missing at a row whose own value was missing** in exec.
- **SQL `bucket()` floored a negative epoch toward zero** (-3 s bucketed to 0, not -86400); float epochs follow exec's nanosecond arithmetic exactly, and resample's float or decimal axis no longer rounds 30.25 s to 30.
- **`update -set` of a literal into a float column wrote text in SQL,** into a decimal or inet column was refused by typed code, and into a json column wrote text in record code; one library rule now types the literal by its column everywhere, and the optimiser no longer prunes away the source column that decides that type.
- **`update -set-field` of a decimal** wrote a string header and dropped the scale (9.50 came out 9.5).
- **`describe` of an int128 column** gave its max as -9223372036854775808; SQL called a decimal column float.
- **SQL inet results of `window -mode`/`-arg-*` and `unpivot`** printed DuckDB's INET struct.
- **`extract`** read a time or an address as text in exec but typed code refused it; its no-match error now starts `Error:`.
- **`generate rust` reads a declared time as a timestamp,** so it sorts by instant, not by spelling (a pipeline zone other than UTC is refused).

## [4.140.0] - 2026-11-06

### Added

- **A type × operation matrix** (`SSQL_MATRIX=1 go test ./cmd/ssql -run TestTypeOperationMatrix`, a pre-tag gate). It runs every declarable type × every argument that takes a field (read from `ssql -spec-json`) × every lane. It checks four things: a cell works or every lane refuses it loudly, the lanes agree, an input column keeps its type, and the lanes' refusals agree. Gaps it found and that are not fixed yet are listed by name and in TODO ([DFC163](doc/research/dfc163_type_operation_matrix_and_domain_lint.md) §7).

### Changed

- **`-sum` and `-avg` of a string, bool, time or json column are an error,** as in generated typed code and in every SQL engine. They silently gave 0. In the library, `ssql.Sum`/`ssql.Avg` over string values refuse too, even numeric text such as `"2"` (it was parsed).
- **Bools are ordered, false before true, everywhere.** `group-by -min/-max/-arg-*` of a bool column work, and so do typed `sort`, `top`, `where -if b lt true` and `window -order b`; they refused or did not compile.
- **A json value compares only with `eq` and `ne`,** by its canonical text, so `[1, 2]` equals `[1,2]`. Sorting, `top`, min/max and `lt` on a json column are an error naming the way out (a path such as `x.a`). `where -if-field j eq j` works; it was refused.

### Fixed

- **Times in different zones sorted by their text,** so 09:00+11:00 sorted after 23:30Z. They sort by instant, as typed code and SQL already did.
- **An empty cell in a column declared `time` was an error;** it is missing, as for every other declared type.
- **Typed code wrote a json column's derived values as strings** (`window -first/-lag/-mode`, `group-by -first/-mode`, `unpivot`, `update -set-field`), and `cast -type j string` stayed nested.
- **`update -set j [1]` stored the text `"[1]"` in a json column;** it stores the array, and text that is not JSON is an error.

## [4.139.0] - 2026-11-05

### Added

- **A domain lint for type switches (`make vet`).** A switch over record values that names a time, int128, decimal or inet declares the types it handles with `// ssql:domain D` (`scalar`, `ordered`, `numeric`, `exact`, `wide`, a union, or `fixed: reason`), and `internal/lint/typedomain` fails one that is missing an annotation or an arm. A new scalar type starts in the lint's domain table, and `make vet` then lists every switch that must handle it. Every type since `time` shipped bugs of this shape; annotating the 194 existing sites found the twelve below ([DFC163](doc/research/dfc163_type_operation_matrix_and_domain_lint.md) §6).

### Changed

- **`int128(x)` of a decimal truncates toward zero** (`int128(-2.75)` is `-2`), as `int()` and `cast -type x int128` do. It was an error in every lane.

### Fixed

- **Typed `group-by -string-agg` on a decimal or inet column generated Go that did not compile** (an unused `strconv` import).
- **`generate sql`: a window function's result over an inet column** (`-lag`, `-lead`, `-first`, `-last`, `-nth-value`, `-min`, `-max`) printed DuckDB's INET struct instead of the address, and `-lag-default ip 1 1.1.1.1` was an error. Such results now keep their field's kind.
- **Typed `cast -type F decimal:S` turned text that is not a number into 0**, where exec and record codegen refuse it. It now stops with the same error as the other lanes.
- **`from jsonl -type F string` over a time column wrote Go's time text** (`2026-01-31 12:00:00 +0000 UTC`); it now writes RFC 3339, as `cast` does.
- **`serve`'s schema listing called an int128, decimal or inet column `string`.**
- **A `window` clause's new columns now come out in the order the flags were written, in every lane.** Exec grouped them by function, and generated programs used Go map order (`ssql.Window` ranged over a map); `-presorted` put `-lead` results last. SQL already kept the written order.
- **`generate sql` (Postgres): `-string-agg` over an inet column** wrote `10.0.0.1/32`; it now writes the address as ssql does.
- **`generate rust`: a JSONL file with ssql's `_schema` header** gained an all-null row, and `-type` on a JSON source was silently ignored. The header row is now dropped, and `-type` on a JSON source is refused, as in the datafusion dialect.
- **Library:**
  - `ssql.Hash` (via `StableKey`) gave one instant two hashes in two zones;
  - `WriteJSONPretty` wrote a time as Go's text;
  - `GetOr(r, f, false)` did not convert a decimal;
  - `TableFieldsFromRecords` left a decimal column untyped without a header;
  - a chart did not treat a decimal column as numeric;
  - a comparison message called a decimal `ssql.Decimal` instead of a number.

## [4.138.0] - 2026-11-04

### Added

- **UUID functions: `uuid4()`, `uuid5(ns, name)` and `uuid7()`.** `uuid4()` is a random id and `uuid7()` a time-ordered one, whose text sorts by creation to the millisecond. `uuid5(ns, name)` is the name-based UUID: the same inputs give the same id in every lane, on every run, and in Python's `uuid.uuid5`. `ns` is `dns`, `url`, `oid`, `x500` or any UUID. A UUID is its canonical lower-case text: no type is needed, because that text sorts in 128-bit order. All three work in exec and `generate go` (record, typed, parallel). In `generate sql`, `uuid4()` translates in every dialect, and `uuid7()` and `uuid5()` translate on DuckDB; Postgres and DataFusion refuse them ([DFC162](doc/research/dfc162_uuid_and_ip_address_types.md) §8).
- **An `inet` column type for IP addresses and prefixes.** Declare it with `-type ip inet` on `from csv/tsv/json/jsonl`, `cast -type ip inet`, a `_schema` header, a sidecar, or `inet(x)`; it is never inferred. An inet column sorts, compares, groups, joins and takes min/max as an address, in DuckDB's and Postgres's order (IPv4 before IPv6, then network, prefix length, address), where text put `10.0.0.9` before `9.0.0.1`. `10.0.0.1` and `10.0.0.1/32` are one value, as are `::1` and `0:0:0:0:0:0:0:1`; a prefix keeps its host bits. A literal beside an inet is read as an address (`where -if ip lt 10.0.0.0`). It has no arithmetic: `-sum`, `-avg`, `ip + 1` and a cast to a number are errors. Files hold it as text. Works in exec and `generate go` (record, typed, parallel), and in `generate sql` on DuckDB and Postgres; DataFusion and `generate rust` refuse it ([DFC162](doc/research/dfc162_uuid_and_ip_address_types.md) §9).
- **IP functions:** `isip(s)`, `ip(x)` (canonical text), `inet(x)`, `ipfamily(x)`, `ipint(x)` (the address as an int128, IPv6 in two's complement), `ipkey(x)` (a text key in inet order), `ipnet(x, bits)` (the network, an inet) and `ipin(x, prefix)`. `ssql functions -category ip` lists them. `ipint` is refused on Postgres.

### Fixed

- **`from jsonl -type F decimal:S` and `-type F time` left the column as text**, with no error: the converted value was dropped. `fill` and `unpivot` likewise turned a time or a decimal into text. All three now set a value by its own type through one helper.
- **`update -set-expr x 'decimal(x)'` (or `inet(x)`) retyped the values but not the header,** so the next stage read the column as its old type (an inet column sorted as text). The header now follows the value an expression writes into an existing column.
- **Typed `top -field` on a decimal or a time column generated Go that did not compile** (`typed.TopBy` needs an ordered type). Sort, top, window and group-by extremes now read one table of how each type compares.
- **Record codegen for `update -set-expr` with an int128 or decimal result** could emit a call with no setter name, which did not compile; such a result now takes the expression engine's path.
- **Typed `from ssh` with a time column** generated a field default that did not compile.
- **`sort -spill` refused int128 and decimal columns**; it now spills them.
- **`generate sql`: `rename` dropped a column's known kind,** so a renamed int lost DataFusion's checked arithmetic.

- **`generate sql`: `+` on strings is `||`.** `"x" + string(n)` was emitted as a numeric `+`, which DuckDB rejects. A string literal, a text column or a string-valued function on either side now makes it concatenation, in every dialect.

## [4.137.2] - 2026-11-03

### Fixed

- **Parquet files with a struct, list or map column read correctly.** The readers gave pqarrow top-level field indices where it takes leaf-column indices. A nested field is several leaves, so every column after the first nested one was read wrong, without an error. A struct lost fields, a later column disappeared, and a map column panicked the reader. Both the record reader and the typed (serial and parallel) readers now map fields to their leaves ([DFC162](doc/research/dfc162_uuid_and_ip_address_types.md) §1).
- **A nested Parquet or Arrow column is a `json` value**, as `from json` reads one ([DFC144](doc/research/dfc144_non_scalar_values.md) Level 0). Before, it was a string of Arrow's text. A struct is an object in field order, a list an array, and a map an object keyed by its keys' text, as DuckDB's `to_json` writes it (Arrow's own text gave a map as a list of key/value pairs). Typed codegen gives such a column a string field holding the JSON. Before, it refused the file.
- **A Parquet UUID column reads as its canonical text** (`6ba7b810-9dad-11d1-80b4-00c04fd430c8`), not base64, in every lane.

## [4.137.1] - 2026-11-03

### Fixed

- **vi mode: Esc h is the cursor moving left again, not ssql help.** The Alt keys (Alt-h, Alt-H, Alt-g, Alt-r) were bound in the vi keymaps too, and Alt sends Esc, so Esc h typed quickly in insert mode ran help instead of leaving insert mode and moving left; Esc g and Esc r ran the Go view and the typed run. In vi mode those actions are now **Ctrl-X h, Ctrl-X H, Ctrl-X g and Ctrl-X r**, and nothing Esc-prefixed is bound in a vi keymap. Re-sourcing `ssql -shell-init` removes the old bindings from a running shell. bash binds Ctrl-X on its own in vi-insert (inserting a literal ^X), which made Ctrl-X h ambiguous: readline waited only `keyseq-timeout` (500 ms) for the h and then inserted ^X. The script removes that default before binding the Ctrl-X keys. Emacs mode keeps the Alt keys and gains the Ctrl-X ones, so one set works in both. The `bind` lines are now generated from the key table, and a test fails if an Esc-prefixed key is ever bound in a vi keymap.

## [4.137.0] - 2026-11-03

### Changed

- **`traverse` takes the edges as its stream, and the starts as flags** ([DFC161](doc/research/dfc161_graph_traversal_join_follow.md) §11). `… seeds … | ssql traverse EDGES.csv -from NODE SRC -to DST` (v4.136) is now `… edges … | ssql traverse -from SRC -to DST -start NODE`, with `-start` repeatable and `-start-file FILE` (CSV/TSV/JSON, a `_schema` JSONL, or `<(…)`) for a list. The edge list is usually the big table and the starts a handful of values, so the edges belong on stdin, and filtering them is a `where` before `traverse` instead of a procsub. A start file's start column must have the `-from` field's name (`rename -as` it first), and its other columns come through on every route. Each output row is now SRC (the start), DST (the node reached), then the results, so the start is no longer overwritten. Each distinct start is walked once. A `-start` value is converted to the type of the edges' SRC column, and a value that does not convert is an error. The old grammar is now an error. Library additions: `ssql.FollowConfig.StartField`, `ssql.FollowEdges`, `ssql.FollowStarts`, `typed.FollowEdgesParallel`, `typed.FollowStarts`. The playground's `cities.csv` gained `name` and `state` columns, and the codelab has its own copy.

## [4.136.1] - 2026-11-02

### Fixed

- **Ctrl-O on a value now completes the values of a column an upstream stage makes.** `… | ssql join kind.csv -on a_kind kind -as kind_name a_kind_name … | ssql where -if a_kind_name eq ^O` listed field names. Value completion sampled the last file the upstream named (here `relationship.csv`, which has no `a_kind_name`), so a column from `join -as`, `update` or `rename` had no values, and a `where` upstream didn't narrow them. Ctrl-O now runs the upstream (the new `-value-sample` protocol verb) and samples its first 10,000 records. That takes 0.04 s on the 1.2 GB example with `limit 10`, and 0.14 s without it. It only does this when every command is an ssql command that writes nothing (no `tee`, `to`, redirection or command substitution) and the run finishes within 2 s; otherwise it samples the source file as before. The scan of the source file also no longer mistakes a command word for a file (a file named `ssql` in the current directory was "the source"). `serve`'s cursor endpoint keeps the read-only `-value-source`.
- **Ctrl-O at a value with no values to offer now offers nothing**, instead of falling back to field names. A line run from a directory without its input files listed the field names, which looked like the bug above.

## [4.136.0] - 2026-11-02

### Changed

- **Graph traversal is its own command: `traverse`** ([DFC161](doc/research/dfc161_graph_traversal_join_follow.md) §10). `join FILE -on NODE SRC -follow DST …` (v4.135) is now `traverse FILE -from NODE SRC -to DST …`; the modes and results are unchanged (`-fewest-hops`, `-lowest-sum FIELD NAME`, `-all-paths`, `-depth`, `-sum`, `-path`, `-max-depth`, `-both`), and so is every lane's output. `join -follow` is removed and is now an unknown-flag error. Two reasons: nobody looking for graphs or routes looks in `join`, and about half of `join -help` was refused in either mode. The library keeps `ssql.Follow` and `typed.Follow`.
- **A lookup join honours `-type`.** A join with `-as`, or with several `-on` clauses separated by `-`, ran `ssql.LookupJoin` whatever `-type` said, so even an explicit `-type inner` kept every unmatched row with that clause's fields missing. The default `-type inner` now drops a row unless every clause matches (the new `ssql.InnerLookupJoin`). `-type left` keeps the old behaviour, and `-type right` / `full`, which a lookup has no form for, are refused. **Results change** for a lookup whose keys don't all match: add `-type left` to keep the old output.

### Added

- **Typed and SQL forms for lookup joins.** `join kind.csv -on a_kind kind -as kind_name a_kind_name - -on z_kind kind -as kind_name z_kind_name` was refused by typed mode ("only single-clause joins without -as renames") and by `generate sql`. Typed and parallel now emit `typed.LookupJoin` / `typed.LookupJoinParallel`: one key pair per clause, the right side indexed once per clause. A pipeline of this shape over a 1.2 GB file took 2.8 s typed against 88 s exec. A clause that copies every right field, or keys of different types across clauses, runs that stage in record mode. `generate sql` joins the side once per clause (`JOIN … AS __r0 ON …`), so DuckDB is an independent oracle for the lookup, and `generate rust` runs that SQL.

- **`scripts/bench-engines.sh` has a lookup row and runs every lane on request.** The eighth pipeline is Ross's lookup join (`-kinds`, `-rels`; by default `kind.csv` and `relationship.csv` beside the Parquet file). `-engines` also takes `record` and `exec`, and `-only` runs a subset of rows. Measured in DFC158 §3.15: typed 1.03 s, DuckDB 1.04 s, generated Rust 2.45 s (its joins build on the big side), exec 86 s and record 125 s. Exec beats record because its process-per-stage pipeline keeps about four cores busy; pinned to one core, exec loses by 1.6×.

### Fixed

- **`generate sql` translated only the last clause of a multi-clause join.** `join FILE -on a k - -on b k` became one join on `b`; it now goes through the lookup translation above (or is refused when a clause has no `-as`).
- **A join `-as` onto an existing name overwrote it silently.** A rename onto a left field, or two renames onto one name, is now refused in every lane. In the other direction, a lookup whose clauses all name their fields no longer refuses a right column it never copies as a "collision".
- **A typed join's merged struct lost a decimal column's scale** from its tag. It now uses the shared struct renderer.

- **`generate ssql` printed a dead procsub for a side file it did not know.** The optimiser rebuilt `<(…)` from its func fragment only for `join`, so another command reading a side pipeline was replayed with the generation run's `/dev/fd/N`. Found by `traverse`'s first equivalence run.

## [4.135.1] - 2026-11-01

### Added

- **A graph example in the playground**: the quickest route from Sydney with `join -follow -lowest-sum`, over new sample files `flights.csv` and `cities.csv`. The playground deploy now copies `data/` to gh-pages too; it never had, and the page refuses to start when a listed data file is missing, so a new sample file would have broken it.

### Fixed

- **Ctrl-O on a join's right-side fields**: after `-follow`, the field of `-lowest-sum` and `-sum`, and the 2nd field of `-asof-on`, Ctrl-O completed the LEFT side's fields. The slot was a hand-written list that knew only `-on` and `-as`; the right-side arguments now declare it and Ctrl-O reads the declaration through the completion engine. The engine also gets the empty word under the cursor, without which it read the slot before (the result name of `-lowest-sum mins ` looked like its field).

## [4.135.0] - 2026-11-01

### Added

- **Graph traversal: `join -follow`** ([DFC161](doc/research/dfc161_graph_traversal_join_follow.md)). The seeds are the stream and the edges the join's file; the join runs to a fixpoint, each round joining the routes the last round found to the edges again. `ssql from seeds.csv | ssql join flights.csv -on city src -follow dst -depth hops` lists every city reachable from each seed by the fewest hops (the default, a BFS); `-lowest-sum mins total` keeps each city's cheapest route (Dijkstra; an absent or negative weight is an error); `-all-paths` every route that never revisits a city. `-sum FIELD NAME` totals an edge field (an integer total is an int128), `-path NAME` lists the cities visited, `-max-depth N` bounds the hops, `-both` makes the graph undirected. Ties are broken by value, never by file order, so every lane keeps the same row. All six lanes: exec and record call `ssql.Follow`; typed and parallel `typed.Follow` / `typed.FollowParallel` (one walk, `internal/follow`, behind both; `-path` runs in record mode); `generate sql` writes a recursive CTE — every mode on DuckDB (`USING KEY` for the keyed modes), `-all-paths` on Postgres and DataFusion, which have no keyed recursion and refuse the rest by name; `generate rust` runs that SQL. A codelab section ("Graphs: follow a join until it stops") and `flights.csv` in the codelab data.

### Fixed

- **A typed program whose join fell back to record mode over a CSV side file did not compile.** The typed renderer kept the side reader's `return fmt.Errorf(...)`, which the record renderer rewrites to a panic in a function returning an iterator; a join on a dotted path key against a CSV file hit it.

- **`generate sql` let an update read a field it creates.** An update's assignments all see the row as it entered (`ssql conventions -category evaluation`), so `update -set t 100 -set-expr u 't + 1'` is an error in exec, record and typed; the SQL put both in one select list, where DuckDB resolves the earlier alias and returned `u = 101` (Postgres and DataFusion failed in their own words). Every dialect now refuses a condition, expression, `-set-field` or `has`/`getOr` that names a field the same update creates, and says to pipe into a second update.

- **Integer overflow on DataFusion still wrapped over a column an earlier `update` computed.** `update -set-expr c 'b * 2' | update -set-expr d 'a + c'` gave a wrapped `d` from `generate sql -dialect datafusion` and `generate rust` where exec stopped: the translator only checked operands whose kind it could see, and it knew source columns only. `update` now records an integer result's kind (`-set-expr` over ints, an integer `-set`, `-set-field` of an int), and a column overwritten with something else loses the int claim. Join and fold scopes, parameters and unsampled sources remain (TODO).

## [4.134.0] - 2026-10-30

### Added

- **`generate rust` builds windows over a frame and every group-by aggregate as DataFrame calls.** An aggregate over a frame is `WindowFunction::new(sum_udaf(), …)` with its `WindowFrame` (bound once per clause), the definition DataFusion's SQL planner resolves the name to; first/last/nth value, lag and lead with a default, median, stddev, variance, string-agg, percentile, arg-max/arg-min, first, last and collect are builders. Only expressions and time-width RANGE frames are still parsed text ([DFC157](doc/research/dfc157_generate_rust.md) §7c).
- **A Generate Rust button in the playground.**
- **`generate rust` and `generate sql -dialect datafusion` in the overflow and interchange gates.** `TestIntOverflowEveryLane` has DataFusion and rust rows; `TestRustInterchange` sends ssql's Parquet through a generated program and reads its Parquet and CSV back. `make lanes` runs every interchange test (its filter matched none).

- **`generate rust` builds every stage from DataFrame calls.** A rollup or cube is one aggregate per grouping set joined to the detail rows on its keys (absent keys matching), a keyed `except`/`intersect` an anti/semi join, `unpivot` a union of one branch per column, `sample` a sort or filter on `random()`, `-empty zero` a `coalesce` per numeric column. They ran as SQL text over a registered view before; `from range` keeps one SQL line as its source, the stages after it calls ([DFC157](doc/research/dfc157_generate_rust.md) §7b).

- **`generate rust` reads TSV, JSONL and declared types.** The DataFrame API's readers take what DataFusion's SQL file table cannot, so `generate rust` no longer refuses a `.tsv` (its delimiter), a `.jsonl` (its extension), or `-type` / a schema sidecar / an integer column past int64 (a declared schema built from the header and ssql's own sampled kinds). A declared decimal is read as text and cast, because DataFusion's CSV reader truncates extra digits where ssql rounds. `generate sql -dialect datafusion` still refuses all three ([DFC157](doc/research/dfc157_generate_rust.md) §7a).

- **Arg-max and arg-min over a window frame run typed.** `typed.ArgMaxOf(get, by)` / `ArgMinOf` (and Ptr forms): the field at the row with the extreme BY, ties to the first in frame order, absent when no row has both — the last registry aggregates `window` exposes that ran on the record path in a typed program (first, last, any and collect are group-by flags only).
- **Count-distinct and string-agg over a window frame run typed.** `typed.CountDistinctOf` and `typed.StringAggOf` (and their Ptr forms) join the frame statistics in the typed lane, counting under the same key as the record path (`ssql.DistinctKey`, now exported) and formatting values as `ssql.AggValueString`; the registry aggregates still on the record path over a frame are first, last, any, collect, arg-max and arg-min.

### Fixed

- **Integer overflow on DataFusion wrapped instead of failing.** DataFusion's int64 `+ - *` and unary minus wrap (`9223372036854775807 + 1` was `-9223372036854775808`) where every other lane stops; `generate sql -dialect datafusion` and `generate rust` now compute an integer operation in `DECIMAL(38,0)` and cast back to `BIGINT`, which raises. Operands whose kind the translator cannot see keep DataFusion's operator (TODO).
- **A `generate rust` program ending in `to parquet` did not compile** (`DataFrameWriteOptions` was not imported), since v4.128.0.
- **`trunc` and `sign` of a decimal column in `generate sql`.** They were wrapped in the non-finite guard, which DataFusion evaluates by casting infinity to the decimal and failing ("Overflowing on inf"); a decimal has no infinity, so the guard is left off.
- **A shard's panic could go unraised in the channel-based `typed.Parallel`.** A panicking goroutine's own defers run before the group's recover stores the panic, so a consumer that drained the channel the defer closed, in that gap, read no panic and returned normally — about one run in a hundred under the race detector. `shardGroup.rethrow` waits for the goroutine first; the JSON scanner and `ParallelBatched` had the same gap.

### Changed

- **Generated typed windows read plainly.** Each window function is one constructor — `typed.AvgOf(func(r T) int64 { return r.N })`, `typed.CountRows[T]()`, `typed.LagOf(get, 1).WithDefault(0)`, `typed.MedianOf(get)` — and the package builds the readers; one order field is its typed key alone, the comparator derived in the package. Before, the program spelled two reader closures per numeric function and a comparator repeating the key. The struct-literal form still works. An `update` with one unconditional clause no longer wraps its assignments in a block. (Ross, 2026-10-29: the generated code must stay easy to read, with the complexity of optimisation in the packages.)

## [4.133.0] - 2026-10-29

### Changed

- **`window -presorted` means something in the typed lane.** `typed.WindowPresorted` takes the partitions as contiguous runs of the input (one parallel scan, no partition index), sorts nothing, writes the results at the input positions, and reads the parallel sort's rows in place — `sort | window` copies nothing, with or without the flag. Unsorted input is an error naming the row, as in the other lanes. Ross's 10 M-row `sort n | window -presorted` program 2.2 → 1.9 s, 1.1 GB ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.14). Clauses that do not share their partition and order take the materialised form.
- **The typed `sort` runs on every core and feeds a parallel consumer.** `typed.SortParallelBy` and `SortParallelFunc` take the source's Stream — shards materialised concurrently with no channel, an index sorted by a typed key in chunks on every core and merged, the rows gathered in parallel — and produce an ordered Stream, so the stage after a `sort` runs its parallel form and a serial one still sees the order. Until now the sort was the one typed barrier that fanned the source in through a channel and sorted on one core: 3.5 s of a 5.5 s program on 10 M rows, now 2.2 s for the whole program ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.13). The parallel sort is stable (ties in input order), as exec's is. `-spill` keeps its record-mode form.

## [4.132.0] - 2026-10-29

### Added

- **Median, percentile, stddev, variance and mode over a window frame run typed.** `typed.WAgg` (`typed/window_agg.go`) is the typed form of the registry statistics over a frame, with the record path's arithmetic (`ssql.QuantileCont`, Welford, ties to the first seen); until now they fell to the record path, where `-presorted` streams and the streaming window refuses a frame with rows after the current one, so `window -presorted -preceding 5 -following 5 -median n m` failed with "streaming window does not yet support Following > 0" in typed mode. Count-distinct, string-agg, first/last/any, collect and arg-max/min still take the record path. `TestWindowFrameAggregates`, `TestTypedWindowFrameStatistics`, the `window_rolling_stats_bounded` equivalence case.

### Fixed

- **`-presorted` refuses input that is not sorted.** The streaming forms behind `group-by -presorted` and `window -presorted` (and `typed.GroupByOrdered`) detected a key change and nothing else, so on input whose groups were interleaved every run became its own group and the output was wrong without a word. A key that returns after another has ended, or a window order field that goes backwards within a partition, is now an error naming the row: "window -presorted: row 3 returns to d=a, which ended earlier — the input is not sorted by d; sort it first, or drop -presorted". One comparison per row and a set of the keys seen. `TestPresortedRefusesUnsortedInput`, `TestGroupByOrderedRefusesReturningKey`.
- **A compile failure under `generate go -run` from a checkout build says why.** A binary built from a checkout emits what its templates know, and the program compiles against the released module at the binary's version, which may not have it yet ("undefined: typed.WindowRow"); the error now adds a note naming the build and `SSQL_MODULE_DIR`.

### Changed

- **The typed window's results are typed columns in output order.** One column per window function (`[]int64`, `[]float64`, `[]ssql.Int128` or `[]any` by the function), written at the row's output position by the partition that decides the order — no boxed value per row, no scatter by input row, no gather of the results. The `build` function of `typed.Window` and `typed.WindowParallel` takes a `typed.WindowRow` (`Int`, `Float`, `Wide`, `Value`, `Values`) instead of a `[]any`; generated programs use the reader matching each result's type. The benchmark window 4.07 → 3.24 s ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.12).

## [4.131.0] - 2026-10-29

### Changed

- **The typed window's output is a parallel Stream.** `typed.WindowParallel` produces an ordered `Stream` whose shards are contiguous ranges of the window's output order, one per core, so a group-by or a per-shard sink after a `window` runs in parallel and a `sort`, `limit` or `to table` after it still sees the window's order (`Serial()` on an ordered Stream walks the shards in sequence, no channel). The benchmark window (14.6 M rows, `window … -sum | group-by -max`) 5.0 → 4.07 s, peak RSS 4.7 → 4.1 GB ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.11). `WindowParallel`'s return type changed from `iter.Seq[O]` to `Stream[O]`; `typed.Window` is unchanged.

### Fixed

- **The release workflow checks out without blobs.** `fetch-depth: 0` pulled every `.deb` and wasm ever committed, 5.5 GB per run, and one release sat in checkout for 15 minutes; `filter: blob:none` keeps every commit and tag for goreleaser and fetches only the files of the tagged tree.
- **A stage after a sink is refused at generation time.** `count`, `to csv` and the other sinks consume the records and write their result, so nothing can follow them; exec said so, but `generate go` in record and typed mode emitted code that did not compile and the SQL and Rust formats assembled nonsense. The reader every stage uses now reports "ssql count is a sink — it consumes the records and writes its result, so no stage can follow it" from the stage that followed, in every generate format. `TestStageAfterSinkIsRefused`.

## [4.130.0] - 2026-10-29

### Added

- **`scripts/bench-engines.sh FILE.parquet`** — the engine table of `doc/performance.md` §1a, repeatable: the seven pipelines through the typed Go program, DuckDB and the generated Rust program, best of N, whole-process wall and peak RSS, output to /dev/null, printed in the table's format with the output row counts checked across engines ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §4 item 7). Column names are options; the CSV twin is written once into the cache.

### Changed

- **The typed window's serial phases run on every core** ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.10): the shards copy into their own ranges of one slice, the partition index is built as ranges and merged in order (the same first-seen order and ascending indices, each partition's slice at its exact length), and the rows and their results are gathered into output order on every core before one sequential emit, instead of a random row read per emitted row. Same output; the benchmark window 8.0 → 5.1 s, under DataFusion's 5.8 (typed Go 9.6 s in the 4.129.0 table). `TestPartitionIndexRangesMatchOnePass`, `TestWindowParallelLargeMatchesReference`.
- **The typed window sorts a partition by a typed key** ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.9): a clause ordered by one string, int64 or float64 column carries that field as its own type (`WindowClause.KeyString/KeyInt/KeyFloat`, emitted by `generate go` beside `Compare`), and the partition is sorted as (key, index) pairs that move together — a string key with its first eight bytes as one integer compared first — instead of comparing rows. Same order, ties in input order (`TestWindowKeySortMatchesCompare`). The benchmark window 9.0 → 8.5 s; the sort is off the critical path now and the serial phases are the next unit (TODO).
- **The typed Parquet readers decode in batches and stream column chunks** (`typed/io_parquet.go`; [DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.8). Both readers read whole row groups into one Arrow table — the serial one the whole file — so a parallel scan of the 14.6 M-row benchmark file held 5.3 GB live and 7.4 GB resident (the memory the first table charged to the CSV sink; the sink holds 238 MB). They now take a record reader over the same row groups, 64 K rows a batch, released before the next, and the parquet layer streams a column chunk through a 4 MB buffer instead of reading it whole: the scan runs at about 4 GB resident, 2.3 GB live, same output and same time, and the README cube is faster (0.30 → 0.25 s, 700 → 500 MB). `TestReadParquetBatchesAreInvisible`.

### Fixed

- **`generate rust` left a dead sort in the program** ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.7): a stage's output order rendered as a `.sort()` before an aggregate that never reads it — the DataFrame API keeps a sort it is given, a global merge-sort of every row, where the SQL engines drop the same ORDER BY inside a subquery. The renderer now leaves out a layer's sort when the layer has no limit of its own and its consumer is an aggregate with no arrival-order function (first, last, collect, string-agg; mode, arg-max and arg-min for their ties). The benchmark window: 14.4 s → 5.8 s, same output. `TestGenerateRustDeadSort`.
- **`generate rust -build PATH` built nothing on a pipeline the optimiser rewrites.** The re-execution that applies the rewrite carried `-run`, `-func` and `-time` but not `-build`, so a pruned Parquet read printed the program to stdout and exited 0 with no binary (since 4.128.0; the benchmark driver found it). `TestGenerateRustBuildSurvivesOptimiser`.

## [4.129.0] - 2026-10-28

### Added

- **`from csv -columns` / `from tsv -columns`**, with the Parquet source's semantics: the named columns in the order named, an unknown or repeated name a loud error listing the header. Every lane honours it — exec and record mode project, the typed struct holds only those columns (so the zero-copy scanner decodes and clones only those), `generate sql` makes it the SELECT list, `generate rust` a `select_columns`, and `SSQL_MODE=schema` answers with the projection. Refused with `--` pushdown and `-records`.

### Changed

- **The typed window is 3.8× faster: 35 s → 9.2 s on the 14.6 M-row running sum** ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.5; DataFusion 5.7 s). The profile said the sort was 21 s of the 35: `sort.SliceStable`'s symmerge through a reflection swapper, one partition at a time, after a serial read of the source. Now each partition is sorted by pdqsort with the row index as the tiebreak (the one stable order, far fewer moves), partitions sort and evaluate concurrently, a large partition's sort is chunked across cores and merged pairwise, the results are one flat slice, the template keys an int partition through `strconv` and compares strings once (`strings.Compare`), and the window takes the source's parallel Stream (`typed.WindowParallel`, the shards materialised concurrently in shard order) instead of making the planner read the source serially. Same output, row for row: `TestWindowParallelMatchesWindow`, `TestSortIdxMatchesStable`, the window equivalence cases. The Parquet reader's shards are now contiguous runs of row groups (they were round-robin), so shard order is file order for every parallel source and a parallel CSV/JSON sink over a Parquet read writes the rows in file order.
- **The optimiser's column pruning reaches CSV and TSV sources** ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.4). The rule that adds `-columns` to a `from parquet` read now adds it to a single local CSV/TSV file when every column the pipeline uses is in the header and the header has more (`csv-column-pruning` in `-explain`; a bare `from F.csv` becomes `from csv F.csv -columns …`). The 14.6 M-row `group-by relationship -count` over the 1.23 GB file: 1.05 s with every column in the struct, 0.39 s with the one it uses (DataFusion 0.24 s, DuckDB 0.71 s).

- **The typed parallel CSV reader is a zero-copy scanner** (`typed/csv_scan.go`; DFC084 §1 revisited). Each shard used to hand its byte range to `encoding/csv`, which built one record buffer per row and sliced every field out of it: on the 14.6 M-row, 1.23 GB benchmark file that was 14.6 M allocations and a collector that never stopped (a third of all CPU), and the reader indexed every newline of the file in one serial pass before any shard started. Now the shards are byte ranges cut at a newline, each finds its own lines with `bytes.IndexByte`, and a line is split into views of the mapped file — quoted fields included, a doubled quote unescaped into a per-shard scratch — with one `strings.Clone` per string column the struct keeps and nothing for columns it does not have; only a malformed line goes through `encoding/csv`, for its error, and the schema decoder visits only the columns that have a field. `group-by relationship -count` over that file as a one-column struct: 1.55 s → 0.39 s (DataFusion 0.24 s, DuckDB 0.71 s); with the full seven-column struct 1.63 s → 1.05 s. Pinned by `TestReadCSVParallelMatchesSerial` (every CSV shape against the serial `encoding/csv` reader, in every shard count) and the equivalence suite.

### Fixed

- **A `cast` serialised the whole typed program.** Its typed template declared itself serial-only, so the planner downgraded the source read before it and every parallel-capable stage after it to their serial forms: `from parquet | cast -type relationship decimal:2 | group-by a_kind -sum` ran 1.29 s on 14.6 M rows where the parallel group-by alone ran 0.15 s. A cast is a per-row map; the template now emits `typed.StreamSelect` with `typed.Select` as the serial alternative, as `update`, `include`, `rename` and `exclude` already did, and the pipeline runs in 0.23 s with identical output ([DFC158](doc/research/dfc158_performance_measured_fixed_next.md) §3.3; `TestTypedCastKeepsPipelineParallel`). One visible consequence: a strict cast that fails on several rows names the first bad value its shard meets, not the first in file order.
- **A window over the default frame was quadratic in the partition size, in exec and in the typed program.** `computeWindowFunc` and `typed.windowValue` computed each row's value by scanning that row's frame, and over UNBOUNDED PRECEDING → CURRENT ROW the frame always starts at the partition's first row: 50 k rows took 53 s in exec and 9 s typed, doubling the rows quadrupled the time, and the 14.6 M-row running sum of DFC157 §4 was still running at a 30-minute cap. The sums, averages, counts, extremes and the ranks (rank, dense rank, percent rank, cume dist) over the running frame are now carried across the sorted partition in one pass — the same operations in the same order as the scan, so every value is byte-identical (`TestWindowRunningMatchesPerRow` pins the two paths against each other; the equivalence window cases pin the lanes) — and the whole-partition frame is computed once. 50 k rows: 0.15 s exec, 0.02 s typed; a million rows: 2.3 s and 0.25 s. The fold had this since DFC156; the scale gate (DFC113) gains its first window cases, exec and typed.

## [4.128.0] - 2026-10-27

### Added

- **`ssql generate rust`: the pipeline as a Rust program on Apache DataFusion's DataFrame API** ([DFC157](doc/research/dfc157_generate_rust.md), revisiting DFC132's "no Rust backend" now that the DataFusion oracle lane is green over the whole suite). One DataFrame call per stage — `read_csv`, `filter(col("status").eq(lit("active")))`, `aggregate(vec![col("dept")], vec![agg::avg(col("salary")).alias(…)])`, `sort`, `limit`, `join`, `union` — with the flag stages rendered as builders and the expression-language stages (`-if-expr`, `-set-expr`, `-expr`) handed to DataFusion's own expression parser as the SQL text the datafusion dialect renders, so the expression language keeps its one translation. A stage with no DataFrame form yet (the rollup/cube emulation, a keyed except/intersect, unpivot, sample, `from range`) runs as one `ctx.sql` step over the DataFrame so far; what `-dialect datafusion` refuses, this refuses the same way. `-run` and `-build PATH` compile with cargo through a cache crate under `~/.cache/ssql/rust` (the first build compiles DataFusion: minutes, once; the binary is about 170 MB); `-func NAME` emits the function alone; `-optimise` (default) applies the pipeline optimiser as `generate go` and `generate sql` do; the sink picks `main`'s output (`to table` shows, `to csv`/`to jsonl` stream to stdout, `to parquet FILE` writes). Measured on the 14.6 M-row file: DataFusion runs every workload faster than the typed Go program — the cube in 0.19 s against 0.32 s, a CSV group-by in 0.24 s against 1.63 s, a 10 M-row triple join in 0.26 s against 0.89 s (`doc/performance.md` §1a).
- **The `rust` lane of the equivalence gate** (`SSQL_RUST_LANE=1`, cargo present): every case's program built into one crate and one binary, run by case name, held to the exec oracle like every lane and to the datafusion lane in particular (same engine). `make lanes` runs it with the Postgres and DataFusion lanes.
- **`TestSQLSnapshot`** (`SSQL_SQL_SNAPSHOT=write|check DIR`): pins the SQL every equivalence case renders in every dialect, the gate that proved the assembler refactor behind `generate rust` (the layer tree kept beside the rendered text) changed no byte of `generate sql` output.

## [4.127.1] - 2026-10-27

### Fixed

- **The DataFusion oracle lane runs the whole equivalence suite again** (DataFusion 55 through its Python bindings, `SSQL_DATAFUSION_PYTHON`). Its first run since September found: an integer `SUM` wraps past 2^63 there (18446744073709551613 came back as −3), so an integer column is summed as `DECIMAL(38,0)` in group-by and window sums; the domain guard around `sqrt`/`ln`/`acos` did not short-circuit a vectorised call, so the guard now sits on the argument; `hash()`'s xor is `^` (its parser has no `#`); `sha1` is refused (it has md5 and sha224–512); a CSV column holding an integer literal past int64 and an http source refuse with their reasons, and three cases that depend on ssql's CSV reader trimming or typing differently from DataFusion's are skipped on that lane by name.
- **The Postgres oracle lane runs the whole equivalence suite again** (Ross: "lets fix the postgres cases"). Its first full run since v4.101 had 24 cases Postgres rejected, four causes: the harness enclosed the `SET timezone` statement inside its `row_to_json` wrapper (nineteen time cases never reached the engine); a window `-avg`'s float cast enclosed the function instead of the whole `OVER` expression; `exp`, `sinh` and `cosh` raise `value out of range: overflow` on Postgres where DuckDB returns Infinity — the argument is guarded and the result is the same absent value; `log2` and two-argument `log` do not exist over doubles there — both are ratios of natural logarithms. No lane disagreed on a value; every case now runs.

## [4.127.0] - 2026-10-27

### Added

- **A fixed-point decimal type, `decimal:S`** ([DFC155](doc/research/dfc155_big_numbers.md) E, DECIMAL(38,S); Ross: "cant wait to have decimals"), in every lane — exec, `generate go` record, typed and parallel, `generate sql`. A column is decimal only by declaration (`cast -type price decimal:2`, `from csv f -type price decimal:2`, a `_schema` header, a sidecar `ssqlType`), never inferred from `12.34`; reading text into a scale rounds half away from zero. `+ - %` are exact at the larger scale, `*` at the summed scale, `/` and `-avg` are floats, comparisons exact across scales, sums a decimal at the column's scale; `decimal(x)` and `decimal(x, scale)` in expressions; `round(d, n)`, `floor`, `ceil`, `trunc`, `int()` by the engines' rules; a result past 38 digits is a loud `decimal overflow` naming the operands. Typed structs take `ssql.Decimal` with the scale in the tag (`ssql:"price,decimal:2"`); the root API has `ssql.Decimal` with checked arithmetic, `Cmp`, `Rescale`, `ParseDecimal`, `DecimalType(scale)` on `FieldType`.

### Changed

- **A Parquet or Arrow `DECIMAL(p,s)` column with a scale is now a `decimal:s` column** (it was the value's text); `DECIMAL(p,0)` stays `int128`. A typed `ssql:` tag's name is the part before the first comma, as `encoding/json` reads its tag (the `csv:"x,omitempty"` fallback was read whole before).
- **A float literal in generated SQL is `CAST(1.5 AS DOUBLE)`**: DuckDB typed a bare `1.5` as `DECIMAL(2,1)`, so `n * 1.5` was a `DECIMAL(21,1)` there and a float in every other lane.

### Fixed

- **`-avg` on Postgres (and DataFusion) was an exact NUMERIC** where ssql, the typed lane and DuckDB average as a float: the dialect now casts `AVG` to `DOUBLE PRECISION` for group-by and window averages. Found by running the int128 and decimal cases on the rig's Postgres lane for the first time (the forms shipped in v4.122.0 and v4.125.0 were documented text; the lane confirms them now).
- **A join kept the right side's value of the key column** where the two sides spell the same key differently (a `decimal:2` `1.00` beside an int `1`): the merge now keeps the left's value when the two are equal, as the typed lane always assigned it. Integer keys never showed it.

## [4.126.0] - 2026-10-26

### Added

- **`-stream-expr` folds translate to SQL as a recursive CTE** ([DFC156](doc/research/dfc156_fold_sql_recursive_cte.md); Ross: "duckdb has recursive CTEs - so it can do our fibonacci example"). `window -stream-expr` over the default frame and `group-by -stream-expr` were the two stages `generate sql` refused outright; now each partition is aggregated once into an ordered list of its rows and the recursion indexes it — linear where a join per step was quadratic — with `INIT` as the anchor, `EVERY` the step and `FINAL` read per row or at the last row. The Fibonacci fold runs in all five lanes, in HUGEINT to fib(184) with DuckDB raising the same overflow at fib(185). The order is `-order`, a `sort` before the `group-by` or a `from range` column; a fold without one, or over a bounded frame, refuses with the reason. DuckDB for now; Postgres and DataFusion refuse (§3). Documented cost: 50–200 µs per step in the engine, so short partitions.
- **Playground example: the golden ratio** — consecutive Fibonacci ratios converging on φ, with the alternating sign of the error and the row where float64 stops seeing a difference; `from range`, a fold, `-lag-default` and `sqrt()` in one pipeline with no file (Ross's, 2026-10-25).

### Fixed

- **The optimiser dropped a `sort` before a `group-by` whose aggregates read the rows' order** (`-first`, `-last`, `-any`, `-string-agg`, `-mode`, `-arg-max`/`-arg-min`, a `-stream-expr` fold): the dead-sort rule saw group-by as an order reset. Those flags now declare the command an order consumer (`lib.DeclareOrderWhenFlag`, which takes several flags per command), so the sort stays in every lane that applies the optimiser (`generate go`, `generate sql`, `run`). Found building DFC156: the fold's SQL needs that ORDER BY to see the order at all.

## [4.125.0] - 2026-10-25

### Added

- **A 128-bit integer type, `int128`** ([DFC155](doc/research/dfc155_big_numbers.md) C, DuckDB's HUGEINT), in every lane — exec, `generate go` record, typed and parallel, and `generate sql`. A column is int128 because it was declared so, never because a value overflowed: `cast -type COL int128`; a CSV or JSON integer literal past int64 (it was read as a float, rounded past 2^53); or an integer sum (below). Int64 beside int128 widens to int128, int128 beside a float is a float; `+ - * %` are exact and an int128 overflow is an error naming the operands (`integer overflow: … does not fit an int128`), as DuckDB raises it; `/` and `**` are floats, as for every integer. In expressions `int128(x)` widens an integer, a whole float or a digit string — the way to write a literal past int64, which the expression compiler refuses. Comparisons between an int64 and an int128 are exact where a float64 detour rounded. `ssql.Int128` in the library (a comparable two-word value: group and join keys, sort keys, typed struct fields with no allocation). The Fibonacci fold in int128 state is exact to fib(184), the largest Fibonacci number in 128 bits: `window -stream-expr '{a:int128(0), b:int128(1)}' '{a:b, b:a+b}' 'b' fib`.
- **Parquet and Arrow hold an int128 as `DECIMAL(38,0)`**, which DuckDB and Spark read as a number; a `DECIMAL(p,0)` column reads back as an int128 (it was text), and a UINT64 value past 2^63 reads exactly instead of wrapping. A value with 39 digits refuses on write, naming itself. The SQL lane declares a sampled wide CSV column HUGEINT (Postgres `NUMERIC(39,0)`, DataFusion `DECIMAL(38,0)`, documented).
- **Playground: a Generate JSON button** beside Generate SQL — the pipeline as a document for `ssql run` (`generate json`: a JSON list of stages, each the stage's own argv), the form a program or a config file carries a pipeline in.
- **Playground example: the nested pipeline as JSON** — the same `-collect` lists, whole, through `to json` (the table truncates a long list cell).

### Changed

- **Every integer sum is an int128**: `group-by -sum`, `-avg` (a float of the exact sum), `window -sum`/`-avg` running and sliding, `pivot -func sum` and `sum()` in an expression accumulate an int64 column in an int128 and emit one — DuckDB's `SUM(BIGINT) → HUGEINT`, the one widening every engine makes — so an integer sum never overflows in practice where v4.123 stopped past 2^63. The wire type of an integer sum is `int128` (was `int`), a typed program's sum field is an `ssql.Int128`, and `ssql.Sum` returns an Int128 for integer data. Printed digits do not change. The accumulate step is cheaper than the checked int64 add it replaces (an int64 sum cannot overflow an int128, so no overflow branch).
- **`from range` in SQL renders `generate_series` with an inclusive end** in every dialect (the half-open `range()` stop did not fit a BIGINT when the last row was MaxInt64).
- **The equivalence harness compares integers exactly**: every lane's integer literals keep their digits (DuckDB's quoted HUGEINT too), so a wrong digit past 2^53 is a difference — until now every number was parsed as a float64, which could not see one.

## [4.124.0] - 2026-10-23

### Added

- **Six playground examples for what shipped since August**: the Fibonacci window fold over `from range` (no data file; 92 rows shows the overflow guard) and the same fold as a line chart, synthetic data with `hash()` buckets and `sqrt()`, monthly revenue with `month()` on a time column, a product × month `pivot`, and `-collect` lists indexed in an expression.

### Fixed

- **A pipeline error in the browser no longer kills the playground**: the library reports a mid-stream failure (the Fibonacci fold overflowing at 92 rows, a cell that does not fit its column, a cast that cannot convert) as a panic that the pipeline's driver turns into an error, and the CLI and every generated program do, through `ssql.Run`. The playground's exec shim did not, so the first such error exited the wasm program and every later run failed with "Go program has already exited" until a reload. The shim recovers like the CLI now: the error is shown in red and the next run works. Same engine behind `to explore -wasm`. Pinned by the playground e2e harness (`scripts/playground-test.sh`, now a pre-tag gate).

## [4.123.2] - 2026-10-22

### Fixed

- **A pivot cell keeps the kind of its values**: `pivot -func sum` of an integer column is an exact int64 (an overflow is an error, as everywhere since [DFC155](doc/research/dfc155_big_numbers.md) B), `min`/`max` keep the integer, `avg` is a float of the exact sum, and an empty cell is 0 in the column's kind; a float column sums with Neumaier compensation like every other sum. Every cell was a float64 summed without compensation, so an integer cell rounded past 2^53 (2^53+1 and 2^53+2 summed to 18014398509481984; now 18014398509481987) and a long float column drifted. With this, no sum in ssql rounds silently.

## [4.123.1] - 2026-10-22

### Fixed

- **The overflow rule reaches every integer sum and negation** (the batch after [DFC155](doc/research/dfc155_big_numbers.md) B): `sum()` inside an aggregation or per-row expression (`group-by -expr 'sum(n)'`, `sum(xs)`, `sum(xs, # * 2)`) is checked in the expression VM, so the exec and record lanes stop where typed already did; unary minus of the one int64 that cannot be negated is an error in every lane; `window -sum` and `-avg` of an integer column accumulate exactly in int64, running and sliding, and the sum is an int on the wire (they were floats, rounded past 2^53). Pinned per lane by `TestIntOverflowEveryLane`.
- **`generate sql` on a source read from stdin refuses with a message** (`from jsonl: SQL translation needs a file`) instead of panicking with `index out of range`.

## [4.123.0] - 2026-10-22

### Changed

- **Integer overflow is an error in every lane** ([DFC155](doc/research/dfc155_big_numbers.md) B): an int64 `+`, `-` or `*` whose exact result does not fit stops the pipeline with the operands in the message (`integer overflow: 9223372036854775807 + 1 does not fit an int64`), as DuckDB, Postgres and DataFusion already did, instead of wrapping to a wrong number nobody was told about: the Fibonacci fold gave `-6246583658587674878` at row 92 in exec, record and typed codegen. The expression VM routes `+ - *` through checked functions (an AST patch, since `expr.Operator` cannot see ssql's untyped env), the typed lane emits `exprfn.Add/Sub/Mul`, the SQL lane needed nothing. Measured cost: 60 ns per three operators in the VM lanes (2.5% of a per-row `update` step), under 0.2% of a typed row.
- **A nested value's integers keep their digits past 2^53**: the parser behind `explode`, `flatten` and a dotted path (`o.n`, `fib[1]`) decoded JSON numbers as float64 and recovered whole numbers only within 2^53, so a list element 9007199254740993 exploded to 9007199254740992 and a larger one came out a float in scientific notation (Ross's Fibonacci list from fib(79) on). Numbers are decoded as text now: an integer literal that fits is the exact int64, anything else a float64. Every Go lane; pinned by `TestWideIntegersThroughNestedValues`.
- **`group-by -sum` of an integer column is an integer**, accumulated exactly in int64 (an overflow is the same error) and typed `int` on the wire; it was a float, exact only to 2^53 and quietly rounded past it (`-sum` of 9007199254740993 and 9007199254740994 gave 18014398509481988; now 18014398509481987, which is also what DuckDB's HUGEINT sum and the typed lane said). `-avg` of integers is a float of the exact integer sum. Library callers of `ssql.Sum` get an `int64` for an all-integer field where they got a `float64`.

## [4.122.0] - 2026-10-22

### Added

- **`hash(n[, seed])`, a reproducible integer mix in every lane** ([DFC154](doc/research/dfc154_range_source.md) §6): a 32-bit mix of an integer (lowbias32 over the folded input, a seed term xored in) that exec, `generate go` and `generate sql` on DuckDB, Postgres and DataFusion all compute identically, so `from range N | update -set-expr key 'hash(n) % 10' -set-expr amount 'hash(n, 1) % 500'` is a fixture with spread and no file. The SQL form uses only `&`, `>>`, `*` and xor with every product below 2^63, so no engine overflows; a literal seed folds to its constant. `ssql functions -category hash` and `doc/EXPRESSIONS.md` document it beside the digests.
- **`md5`, `sha1` and `sha256` translate to SQL and transpile to typed Go**: they were VM-only (`generate sql` refused them, the typed lane fell back to the interpreter). Now each engine's own function (hex-encoded where it returns bytes); Postgres refuses `sha1` by design (pgcrypto). One implementation in `exprfn` behind the VM helpers and the generated code.

## [4.121.3] - 2026-10-21

### Fixed

- **An aggregation result keeps its type**: `group-by -stream-expr` and `-expr` results, and the carried value of `-min`/`-max`/`-first`/`-last`/`-mode`/`-arg-max`, were coerced to float64 in exec and the typed lane, so an integer fold rounded past 2^53 (Ross's Fibonacci fold gave fib(92) as 7540113804746346000). An int result is now int64 in every lane, exact to 2^63, and the exec header types the column from the first result (`int`, `float`, `string`), so the value survives the pipe boundary; the typed aggregator's result struct takes the fold's own type. Library callers of `ExprAgg`, `StreamExprAgg`, `MinOf`/`MaxOf`, `ArgMax`/`ArgMin`, `First`/`Last` and `Mode` get an `int64` where they got a whole-number `float64`.

### Added

- **`window -stream-expr INIT EVERY FINAL NAME`**: group-by's fold over a window frame, in every lane. Over the default frame the state carries from row to row — a recurrence in one stage (`ssql from range 10 | ssql window -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib` is Fibonacci per row, where group-by needed `-collect` and `explode`); a bounded or RANGE frame restarts the fold at the frame's first row; a nil FINAL is the absent value. exec and record codegen share `ssql.WStreamExpr` (`-presorted` streams it with a running state or a ring of the frame re-folded), typed lowers it to a state struct and `typed.WFold`, `generate sql` refuses loudly, schema mode sees the result. The fold engine compiles its three expressions once and is shared with `StreamExprAgg`, which recompiled them for every group. `doc/EXPRESSIONS.md` gained a Folds section; the codelab shows the fold in both commands.
- **Row generator `from range N`** ([DFC154](doc/research/dfc154_range_source.md)): N rows of one int column `n` = 1 … N (`-start S`, `-step K`, `-field NAME`), a source that reads nothing — fixtures, demos and benchmarks become pipelines every lane runs and the equivalence gate pins. exec and `generate go` record share `ssql.RangeRecords`; typed gets `typed.Range`/`typed.RangeParallel` (the first shard-aware synthetic source, the row struct rendered inline for `-field`); `generate sql` renders DuckDB's and DataFusion's `range()` and Postgres's `generate_series`; `-records` answers the count; schema mode types `n` as int for Ctrl-O.

## [4.121.2] - 2026-10-20

### Fixed

- `include` refuses a field listed twice (`include a b a`): exec and record codegen kept the first occurrence, `generate sql` emitted the column twice, and typed codegen did not compile ("AKind redeclared"). One loud message in the command, before any lane sees it

## [4.121.1] - 2026-10-20

### Added

- **Numeric functions** ([DFC153](doc/research/dfc153_numeric_functions.md)): `sqrt cbrt exp ln log10 log2 log(b, x) pow`, `sin cos tan asin acos atan atan2 sinh cosh tanh asinh acosh atanh`, `degrees radians pi()`, `sign trunc round(x, places)`, `isnan isinf isfinite`, `gcd lcm factorial`, `gamma lgamma` — DuckDB's set under DuckDB's names, in every lane: the expression VM, native record and typed codegen, and `generate sql` (Postgres and DataFusion refuse the ones they lack by design). No one-argument `log`: it is base 10 in SQL and natural in Go, so `ln`, `log10`, `log2` or `log(b, x)`. A result that is not a number is absent in every lane; the SQL translation wraps the domain errors DuckDB and Postgres would raise (`TRY`, domain guards) and nulls an infinity. `ssql functions -category math` and `doc/EXPRESSIONS.md` list them

### Fixed

- `generate sql`: a division by zero is absent, as in exec and generated Go; the DuckDB lane printed `inf` (DFC153 §4.2)
- `typed.WriteJSONLToWriter` writes a NaN or infinite float as `null` (DFC133) instead of refusing the row, so a library-mode program that divides by zero still writes its output

## [4.121.0] - 2026-10-20

### Added

- **Expression macros** ([DFC152](doc/research/dfc152_expression_macros.md)):
  `~/.config/ssql/macros` (or `$SSQL_MACROS`) holds named expressions with
  typed parameters, `add3(x int, y int, z int) = x + y + z`, called as
  `update -set-macro FIELD NAME FIELD...` or `where|update -if-macro NAME
  FIELD...` (`+if-macro` negates). The name completes on Tab and every
  argument is a field slot (Ctrl-O), which a quoted expression cannot
  offer. The command expands a call to `-set-expr`/`-if-expr` plus one
  `-param-field` per argument before anything reads the clause, so every
  lane runs the expansion unchanged and generated Go, SQL and ssql carry
  it (`generate ssql -as-written` keeps the call). Bodies compile at load
  (`ssql macro check` reports the line); `ssql macro list` shows what is
  defined. Needs autocli v4.22.0, whose `Arg(...).Repeat(f)` lets the
  macro definition tell the parser and the completer how many fields
  follow the name.

### Changed

- **A field parameter may be named like the column it views when the
  expression is closed** (every identifier a declared parameter):
  `-if-expr 'price < cost * 1.1' -param-field price float price
  -param-field cost float cost` no longer reports a collision, since no
  column is in play. A static `-param` named like a column, or any
  expression that also names a column, keeps the DFC134 error. Every
  macro body is closed, which is what makes `margin(price, cost)` on
  columns `price` and `cost` work.

### Fixed
- The same `-param` name in two clauses of one `where` or `update` stage is two parameters in record and typed codegen (`-param-lo`, `-param-lo2`, each with its clause's default), as it always was in exec and `generate sql`: both clauses shared one Go variable and the second value won, so `where -if-expr 'v > lo' -param lo int 90 + -if-expr 'v < lo' -param lo int 70` kept every row above 70
- Typed codegen falls back to record mode, with the reason in `-explain`, when an `update` sets a new field only under a condition: exec leaves the field absent on the other rows (DFC124 §3) and a typed struct cannot, so it held the zero value. A final unconditional clause that sets the field too (and every clause before it) keeps the stage typed
- `generate sql` translates a conditional set of a new column when every row gets a value (an unconditional final clause, every earlier clause setting it too) as an exact CASE, and refuses only the gap shape; it also now knows `+` as `update`'s clause separator — the second clause's sets were folded into the first clause's condition, so `update -if … -set name X + -set name Y` never applied Y in DuckDB, and a second clause's `-param` was read into the first (no multi-clause update case ran in the DuckDB lane before); the where translator and the per-clause parameter reader accept the legacy bare `-` separator as well, which autocli still parses
- The new columns of one `update` clause land in the order the flags were written, in every lane: exec applied `-set`, then `-set-field`, then `-set-expr`; record codegen `-set`, `-set-expr`, `-set-field`; typed `-set-field`, `-set`, `-set-expr`; `generate sql` argv order. One reader (`clauseSets`) of autocli v4.23.0's per-clause flag order (`Clause.Order`) now feeds all three Go lanes, and a lowered `-set-macro` keeps its place among the clause's `-set-expr`
- `generate sql` on a parquet source now knows the file's columns (as it does a CSV header), so `update -set-field who name` on a new column is an added select expression rather than a `* REPLACE` DuckDB rejects, and a conditional set of a new column gets ssql's own refusal instead of DuckDB's binder error
- `generate sql` refuses a `window` whose result depends on row order (a frame that is not the whole partition, or a ranking, offset, first/last function) when it has no `-order`: exec and the go lanes run over the rows as they arrive, which SQL cannot see, and DuckDB silently made the whole partition the frame (70.25 on every row where exec had 40, 48.75, 70.25). A frame unbounded both ways (`-preceding -1 -following -1`) translates without `-order`, ordered by the partition keys as a no-op that keeps DuckDB v1.5.0 off a path that fails over CSV reads. The `-order` help says so
- `generate ssql` column pruning (`from parquet … -columns`) no longer drops a column `update` reads through `-set-field`, `-if-field`, `-param-field` or a `+if`/`+if-expr` spelling, and no longer projects a column a stage creates (`update -set x`, a window result, a `rename` new name) as if the file had it (both found 2026-10-20 from the schema-rule gap below)
- Schema-mode completion (Ctrl-O) downstream of `update` now sees the field a `-set-macro` or `-set-field` creates: the `update` schema rule listed only `-set`, `-set-expr` and `-set-bucket` (found by Ross on the first macro pipeline, 2026-10-20)


## [4.120.4] - 2026-10-18

### Added

- **`from csv|tsv -empty zero`: a blank numeric or boolean cell read as
  0 or false** instead of as a missing value, in every lane. The default
  stays DFC124's: an empty cell is absent, and a typed program refuses
  it (`column "sales": "" is not int64`) because a struct cannot hold
  absence — which left a sheet with blank cells no typed form at all,
  since `fill` runs after the reader has already failed. The flag is
  the user's word that a blank means nothing to add: the record reader
  writes the zero (`CSVConfig.EmptyAsZero`), a typed program reads
  through `typed.EmptyAsZero()` / `DelimEmptyAsZero()` (the field's
  bytes cleared on the branch the decoder already took), `generate
  sql` COALESCEs the numeric and boolean columns over the source. Text
  columns are `""` either way; time and json columns stay missing.
  Equivalence cases `empties_zero_*` run every lane unskipped, with
  DuckDB as the independent oracle (watched failing with the typed
  option and the SQL projection each disabled).

## [4.120.3] - 2026-10-18

### Added

- **`from catalog` in the typed lane** (DFC149 §4.6). A catalog whose
  pruned shards are all Parquet files on this host, with no pushdown,
  now compiles under `SSQL_MODE=typed` to a typed program: the shards
  are read in-process by `typed.ReadParquetSourcesParallel` over
  `typed.CatalogParquetSources(entries, shardField)`, the row type the
  first shard's Parquet schema plus the columns the catalog adds
  (`-shard-field`, the hive keys, a catalog CSV's own columns) as
  string fields set on every row of each file. The program re-reads
  and prunes the catalog when it runs (the filters are its flags, as in
  the record form). Before, a catalog source compiled the whole program
  as records: the seven rail partitions took 0.57 s as a record program
  and take 0.08 s typed; the six 500k-row scale partitions 3.1 s and
  0.17 s. A shard on another host or in another format, `--` pushdown,
  or a catalog pruned to nothing keep the record form, and `generate go`
  now says so on stderr instead of silently handing back a record
  program. New typed API: `ParquetSource`, `ParquetConstant`,
  `ReadParquetSources`, `ReadParquetSourcesParallel`,
  `CatalogParquetSources`; root `CatalogLocalParquet` is exported.

## [4.120.2] - 2026-10-16

### Fixed

- **The explore page's optimise preview reported every pipeline as
  rewritten.** Since v4.114.0 the from stage pins the zone it resolved
  (`-tz NAME`) into every generate target, so `generate ssql` always
  differed from the bar by that flag: a no-op pipeline showed a
  before/after and Apply wrote the zone into the bar. `generate ssql
  -as-written` renders the rewrite in the user's terms — the resolved
  zone is left off, a `-tz` you typed stays — and the explore page,
  the playground and `serve`'s `/api/optimize` ask for it. The explore
  end-to-end gains a case that a typed `-tz` survives Apply.

## [4.120.1] - 2026-10-16

### Fixed

- **`from URL` now reads in every lane.** The generated programs
  (`generate go` in record, typed and parallel mode) handed the URL to
  `os.Open` and failed with "no such file or directory"; the typed
  schema sampler failed one step earlier. `from URL` was an exec-only
  feature that looked tested, because the HTTP tests covered exec
  alone. Every file reader in the root and typed packages now opens
  through one helper, `ssql.OpenInput` (a URL streams its body, a file
  opens as itself; `ReadInput` and `OpenInputAt` are the slurp and
  random-access forms, the latter what the Parquet readers need). The
  parallel readers shard a URL's body in memory the way they shard a
  mapping. Six `url_*` equivalence cases (CSV, bare form, TSV, JSONL, a
  JSON array file, Parquet) read the fixture directory over an
  in-test HTTP server in every lane; the DuckDB lane runs when its
  httpfs extension is installed. The slim build refuses a URL in the
  generated form with the same "not in this build" message as exec.

## [4.120.0] - 2026-10-15

### Changed

- **The slim build drops `net/http`** (DFC151). It was a third of the
  browser wasm — TLS, x509, `net` and the HTTP client and server —
  pulled in by the URL source and by `serve`'s protocol file, which
  was never gated although `serve` is a stub in slim. The playground
  and the embedded explore engine go from 28.3 MB raw / 6.47 MB
  gzipped to 19.4 / 4.52; `from https://…` in a slim binary refuses
  with "URL sources are not in this build". `go/format` is out too
  (library-mode gofmt, never reached in a browser). The stage chain
  `run` shares with `serve` moved to its own file.

### Added

- **Two gates on the slim build**: `TestSlimBuildDependencies` runs
  `go list -deps -tags slim` for every target and names the import
  chain of any forbidden package; `scripts/wasm-budget.sh` fails
  `make explore-wasm` and `make playground` over `WASM_BUDGET_MB`
  (5 MB gzipped, a ceiling, not a baseline).

### Removed

- **The `ssql-slim_*` archives and the WASI tarball** from releases
  (zero downloads over three releases). `make wasi` builds the WASI
  binary locally; the browser playground is the slim build that ships.

## [4.119.0] - 2026-10-15

### Added

- **`generate sql` applies the optimiser** (`-optimise`, on by default;
  `+O` translates the pipeline as typed; `-explain` prints the rules).
  `from catalog -hive GLOB | where -if day eq D` now names the one
  surviving file where it named every file with a `WHERE` (DuckDB
  pruned by partition, so the answer was the same; a catalog with its
  own metadata columns was read whole). The rules are those `generate
  ssql` prints and `generate go` applies, minus the shard pushdowns
  (`from catalog -- …`), which the translator refuses by design. The
  SQL's header comment records the pipeline as typed and the rules.
  DFC149 §4.6.

### Fixed

- **Padded CSV cells in the typed lane.** Every lane trims a cell
  before typing it, except that typed inference (`SampleCSVSchema`)
  and the typed decoder parsed the raw cell: a column holding `  7`
  became a `string` field, `where -if n gt 7` compared lexically, and
  the record lane shared the wrong type through the sampled advisory
  types its expression transpiler trusts. Both trim now. Equivalence
  cases `padded_numeric_cells_are_numbers` (every lane) and
  `padded_text_cells_are_trimmed` (DuckDB keeps a text cell's padding
  and is skipped by design; the codelab's cast paragraph says so).

## [4.118.0] - 2026-10-15

### Added

- **`from catalog` reads a local Parquet shard in-process** (DFC149
  §4.4). A shard on this machine, in Parquet, with no `-- stage`
  pushdown, is read by the Parquet reader instead of a child ssql
  writing JSONL that the parent parses back — per shard, in exec and in
  generated programs, so a catalog that mixes hosts still reads its
  local Parquet shards directly. Seven partition files: 3.0 s → 0.9 s;
  six 500k-row partitions: 8.9 s → 2.2 s against 1.9 s for the plain
  glob read. Metadata is attached through one output schema per file,
  not a mutable copy per record. Scale case
  `catalog-hive-local-fast-path`. A missing or unreadable local shard
  is now the command's error (exit 1); the subprocess path printed and
  went on.

- **`generate sql` translates `from catalog`** (DFC149 §4.6, DuckDB
  dialect) when every pruned shard is a local Parquet file: the
  catalog is expanded and pruned as the SQL is generated, so the SQL
  names the surviving files. A `-hive` layout reads as
  `read_parquet([files], hive_partitioning=true,
  hive_types_autocast=false)`, DuckDB deriving the key as text; a
  catalog's own columns and `-shard-field` are literals per file,
  `UNION ALL`. A shard on another host or in another format, `--`
  pushdown and `-catalog-used` are refused as before. The hive view
  over seven partition files answers in 0.04 s under `generate sql
  -run` against 0.99 s in exec. The DuckDB lane now runs for the hive
  equivalence cases, the independent oracle for the derived column.

- **`count` has a SQL translation**: the row count of the query so far,
  in a column named `count`.

### Fixed

- **Generated record-mode programs stop on an unknown field.** Exec
  checks every stage's fields against the first record; the record lane
  checked nothing, so `where -if nosuch eq 1` filtered everything out,
  `sort nosuch` passed rows through and `group-by nosuch` grouped on an
  empty column, all exit 0 (the typed lane refuses at generate time).
  Every record stage that validates fields in exec now chains
  `ssql.RequireFields` in front of its filter, and the program stops
  with exec's message: `where references unknown field(s): nosuch
  (available: …)`. `TestRecordCodegenUnknownFieldIsLoud` runs a bad and
  a good invocation of each stage. Library: `ssql.RequireFields`,
  `ssql.MissingFields`, `ssql.UnknownFieldsError` (the one wording,
  shared with exec).
- **`group-by` accepted an empty result or field name** (`-sum age ''`
  silently produced no aggregate; `-count ''` a column named `""`).
  Both are errors now.
- **`generate sql`: a `window -order F` followed by `limit N` carried no
  ORDER BY**, so DuckDB's LIMIT could take different rows from exec's.
  The last window clause's partition and order are the query's ORDER
  BY. Equivalence case `window_order_limit`.
- **A JSON array file keeps its key order.** `from json` on an array
  (a DuckDB or Postgres export) decoded each object into a map, so the
  columns came out sorted: `id,note,ts,amount` read as
  `amount,id,note,ts`. JSON Lines had kept the order since v4.84; the
  array readers (exec and generated programs) now go through the same
  parser. Equivalence case `json_array_column_order`.
- **The typed lane no longer infers an RFC 3339 CSV column as a time.**
  Exec and the SQL lane (whose `read_csv` candidates exclude
  timestamps) keep the string unless `-type F time`, `-format` or a
  sidecar declares it; typed alone made it a `time.Time`, so `ts >
  since` compared chronologically in one lane and lexically in the
  others. One rule now. Equivalence case `csv_iso_time_stays_string`.
- **`correlate` full mode emits `lag`** beside `index` (lag zero where
  the signals align; `-x lag` charts directly). Exec renders its records
  through the library's `CorrelationRecords`/`LagRecords`, which the
  filters generated programs call also use.
- `ssql union -help` said extra files must be JSONL; they may be csv,
  tsv, json or schema-headed jsonl, as the flag help already said.
- `scripts/test-ai-prompts.sh` wrote fix requests with empty ids and
  prompts: its field separator was `|||`, which `IFS` reads as "any
  `|`". One separator character now. Two dead scripts that depended on
  a `test-output/` directory are removed.
- **The optimiser's aggregation pushdown gave wrong results over
  several shards.** `catalog-aggregation-pushdown` (and its `merge
  -catalog` twin) shipped a `group-by` after a pushed `where` into the
  shards and deleted it from the parent, so a key that spans shards
  came out once per shard, with the shard's metadata appended, in every
  optimising lane (`generate go`, `generate ssql`, and since v4.117.0
  `run`); a key that was a catalog or hive column failed on the shard.
  The rule now splits the stage: the shard aggregates over the keys it
  holds and the parent re-aggregates every key (`-count`/`-sum` partials
  are summed, `-min`/`-max` take the extreme; metadata keys are grouped
  in the parent only). An aggregate with no merge form (`-avg`,
  `-count-distinct`, …), an expression or rollup/cube leaves the
  `group-by` where it is. A `where` that reads a metadata column is no
  longer pushed into shards that lack it. Equivalence cases
  `catalog_pushdown_groupby`, `catalog_hive_pushdown_groupby_key`,
  `catalog_pushdown_groupby_avg`; `TestCatalogAggregationPushdown` pins
  the rewrite.
- **`from catalog -hive GLOB` attached the derived key twice to every
  record** (`"day":"…","day":"…"`) through the in-process fast path
  above: the glob form has no header, so its columns were the sorted
  metadata keys, read after the keys had joined the map. Invisible to
  JSON readers, found by the SQL lane's literal form. Fixed in
  `DeriveHiveMetadata`; pinned in `TestCatalogLocalParquetFastPath`.
- **A catalog's metadata columns came in a different order on every
  record**, and `-catalog-used` wrote its columns in a different order
  on every run: enrichment ranged a map. `CatalogEntry.Columns` now
  carries the catalog's header order, then the hive keys, and every
  record and the written catalog follow it (the order schema mode
  promised).

## [4.117.0] - 2026-10-14

### Added

- **`run` applies the optimiser's rules before executing a document.**
  The stages describe themselves once (`SSQL_MODE=record`, no data
  read), the rewrites `generate ssql` prints are applied — a `where` on
  a catalog or hive column into `-if` on the `from` stage, Parquet
  column pruning, sort+limit as `top`, dead sorts dropped — and the
  result runs as a document again, checked like the one given, with no
  shell. Measured on seven partition files: a named view
  `[["from","catalog","-hive",GLOB],["where","-if","day","eq","2023-05-16"]]`
  opened every file (3.1 s); it now opens one (0.57 s). So a view is
  pruned every time it runs, not when it was generated (DFC148 §4.6),
  and `run` reads only the columns the query uses. `-explain` names
  the rules and the pipeline that ran, or why the document ran as
  written; `+O` / `+optimise` runs it as written; a codegen `SSQL_MODE`
  in the environment skips it (the stages are describing themselves
  for a `generate`). `-print` is unchanged: the document as written.
  The run-document test's oracle — the optimised run against the
  as-written shell form — now also checks that the rules preserve
  results. Internals: `cmdWords` is the one rendering of an optimised
  stage (shell text and document share it), `optimizePipelineCmds`.

## [4.116.0] - 2026-10-14

### Fixed

- **A generated program with local catalog shards ran itself for each
  shard — a fork bomb.** `generate go -run` names its program `ssqlgen`,
  and the local-shard resolution (v4.93.0) took any executable named
  `ssql*` for ssql, so each shard ran the whole program, which ran its
  shards, … Every generated program now marks itself
  (`ssql.MarkGeneratedProgram()`, the first statement of its main) and
  the name rule is exact (`ssql`, `ssql_gpu`, a test build `ssql_*`).
  Found running `from catalog -hive` through `generate go -run`; the
  test harness names its programs `prog`, which is why no gate saw it.
- **A generated program printed a shard's error and exited 0.** The
  catalog runtime wrote `Error: shard …` to stderr and let the program
  finish with partial output and success; it now fails the program (exit
  1, through its `ssql.Run`), with `-keep-going` too — every shard ran,
  but the output is partial.
- **`date()` of a null was an error, and the error thinned the output
  instead of ending it.** On the DFC148 train data, `update -set-expr
  time 'date(departure_time)'` stopped at the first station with no
  departure: `invalid date <nil>`, and the records after it passed
  through WITHOUT the field, so the Error line scrolled off above a full
  table with blanks from that row on (exit 1 all along). Now `date(null)`
  is an absent value, as `hour()`, `date_trunc()` and the other time
  functions already read a null; and an expression that does fail ends
  the stage's output at that record and names it (`record 7: evaluating
  expression for field "time": …`). `where -if-expr` likewise: it printed
  "Error evaluating expression", dropped the row and exited 0 — a silent
  wrong answer — and now fails the run; a comparison whose operand is
  null on the row is no match, quietly, as in SQL and in the compiled
  lanes (`runtime.IsAbsentValueError`). The generated record program's
  filter dropped a row on ANY evaluation error; it now fails as exec
  does. A nil expression result (`hour(x)` on a null) was stored as the
  empty STRING in exec and as the text `<nil>` by record programs — a
  mixed column that `where -if h eq ''` matched; it is a nil slot now
  (the field with no value) in both.
- **A column named like a calendar function (`year`, `month`, `day`,
  `hour`, …) could not be used bare in an expression:** `month == 2`
  failed to compile ("mismatched types func(interface {}) int64 and
  string"). The field-when-bare, function-when-called rule (v4.94.0)
  covered expr-lang's own builtins (`date`, `len`, `type`, …) but not
  ssql's compile-time functions — and `year=`/`month=`/`day=` are the
  usual keys of a hive layout. Now the same rule in every lane
  (`fields_named_like_time_functions` in the equivalence corpus).
- **`ssql conventions -category data` named two date functions by their
  pre-release names** (`trunc`, `format`); they are `date_trunc` and
  `strftime`, as `ssql functions -category date` lists them.

### Added

- **[Catalogs and Views](doc/cli-codelab-catalog.md)**, a codelab: a
  catalog CSV, pruning, `-catalog-used`, pushdown and the optimiser's
  lift; a hive layout built with `to parquet` and read with `-hive`;
  pipeline documents (`generate json`, `run -check`, `-print`, `generate
  ssql -json`, `generate sql -json`); and a table of views selected with
  `where`, written with `to lines`, run with `run -stdin`, including a
  view that selects a view. Every block runs in the L2 doc gate;
  `./codelab-run.sh catalog` runs it against an install. The main
  codelab's sections 8 and 9 point to it; the LLM prompt and the
  troubleshooting guide cover `-hive`, `to lines`, `run -stdin` and the
  new error messages.
- **`from catalog -hive`: a hive layout is a derived catalog** (DFC149
  §4.1/§4.2). Each `key=value` directory in a shard's path becomes a
  string column on the shard's records and an exact column for pruning,
  as a catalog CSV's own columns are: `ssql from catalog -hive
  'sales/year=*/region=*/*.parquet' | ssql where -if year eq 2026` opens
  only the 2026 files, because the optimiser lifts the `where` into
  `-if` (it already did for catalog columns). FILE is a catalog CSV
  whose rows' paths are hive layouts, or, as here, a glob of data files
  (a synthesised local row). `-catalog-used` writes the derived catalog,
  ready to edit into hosts or ranges. The DuckDB "view-only mode" post's
  `read_parquet('…/year=*/*.parquet', hive_partitioning=true)` step
  (DFC148 §4.2) is `[["from","catalog","-hive","rail/services/day=*/*.parquet"]]`,
  and moving the files to three machines is a CSV with a `host` column.
  Rules, each an error naming the file: every file must have the same
  keys in the same order; a key that is also a catalog column, or a
  column of the file, is a clash; a path with no `key=value` directory
  has nothing to derive. Values are strings in every lane (DuckDB's own
  inference is uneven: `n=1.5` stays VARCHAR); `cast -type year int`
  types one. Every lane but SQL (DFC149 §4.6 is the later slice).
  Library: `ssql.LoadCatalog` (the one way a catalog becomes entries —
  exec, schema mode, generated programs and the optimiser share it),
  `ssql.DeriveHiveMetadata`, `ssql.IsGlobPath`, `CatalogEntry.HiveKeys`;
  `ExpandCatalogGlobs` gives each expanded file its own metadata map.
- **`from catalog` and `from ssh` answer schema mode.** `SSQL_MODE=schema`
  printed nothing for either (exit 0, no header), so completion, the
  typed lane and the optimiser were blind to them. A catalog now answers
  with its first pruned shard's own schema — asked of the shard command,
  local or over ssh, with the pushdown stages applied, so a shard-side
  `group-by` shows its output — plus `-shard-field` and the catalog's
  exact metadata columns as strings, in header order (range `_from`/`_to`
  columns prune only and are not fields); `from ssh` with the remote
  file's schema. First slice of DFC149. Library: `ssql.CatalogColumns`
  (a catalog's metadata columns and range bases, the one reader of the
  catalog header — the optimiser's copy lacked `bin`), `ssql.ShardBin`.
- **`to lines FIELD`**, the twin of `from lines`: one record's field as
  one line of text, rendered as `to csv` would (a string as itself, a
  `json` value as its JSON text, a time in RFC 3339). Its reason to
  exist is **named views** (DFC148 §4.4, Ross's design): a table with a
  name column and a pipeline column — a CSV at a URL, a Parquet file, a
  database — holds many run documents, `where` selects one, `to lines
  pipeline` writes it, and `ssql run -stdin` runs it. Every lane: exec,
  record and typed codegen (`ssql.WriteLines`, `typed.WriteLines`, both
  with `ToWriter` forms; `ssql.FormatValue` is the shared rendering).
  `run -stdin` now names a second document on its input ("a second
  document follows the first") instead of reporting trailing content.
  Library: the old `ssql.WriteLines(records, filename)`, which wrote a
  fixed `line` field, now takes the field: `WriteLines(records, field,
  filename)`.

## [4.115.0] - 2026-10-12

### Added

- **`from parquet` reads several files as one stream.** `from parquet
  a.parquet b.parquet`, or a quoted glob such as `from parquet
  'sales/year=*/*.parquet'`, which ssql expands each time the pipeline
  runs (so a run document or a generated program picks up new files, as
  DuckDB's `read_parquet('…/*.parquet')` does). Bare `from` routes
  Parquet lists and globs the same way. The files must share one schema
  (columns, order and types); a mismatch names the file and the column.
  A glob that matches nothing, and `**`, are errors. Every backend:
  exec, record and typed codegen (`ssql.ReadParquetFiles`,
  `typed.ReadParquetFiles`, `typed.ReadParquetFilesParallel`, whose
  shards share out every file's row groups), and `generate sql`
  (`read_parquet([…], hive_partitioning=false)`). New library API:
  `ssql.ReadParquetFiles`, `ssql.CheckParquetSchemas`,
  `ssql.ExpandFilePatterns`. This is the DuckDB "view-only mode" post's
  layout-change step: a run document over one file can switch to a
  partitioned directory and its consumers' queries do not change.
  `-columns` field completion reads the first file (autocli v4.21.2,
  whose field completer now accepts a variadic FILE).

### Fixed

- **`to parquet` and `to arrow` wrote times as text.** A time column
  (DuckDB's DATE or TIMESTAMP, or any `-type F time`) was written as a
  string column holding Go's `2023-05-15 00:00:00 +0000 UTC`, which
  DuckDB saw as VARCHAR and ssql read back as a string. Times are now
  timestamps (microseconds, UTC), the same type the typed lane writes.
  The record writers also took every column's type from the first
  record only: a column null in row 1 became a string, a float after an
  int was truncated to an int, and a field that first appeared in a
  later record was dropped. Each column is now typed from all of its
  values, and the `_schema` header's types are used for columns with no
  values. An empty result writes a valid zero-row file with the header's
  columns; with no input at all the sinks fail with "nothing to write"
  and leave no file, where they used to leave a 0-byte file that the
  next reader could not open. Library: `ssql.WithColumnTypes`,
  `ssql.WithArrowColumnTypes`; `WriteArrow` takes options; with no
  records and no declared columns, `WriteArrowToWriter` and
  `WriteParquetToWriter` now return an error instead of nil (they wrote
  zero bytes, which is not a valid file).
- **Generated `to parquet`, `to arrow` and `to wav` programs did not
  compile.** Their error branch referred to an undefined `ctx`; typed
  `to parquet` also emitted the parallel form after a serial source
  (`records.WriteParquet undefined`). It now offers both forms to the
  planner, as `to csv` does. Schema mode reports Parquet timestamp and
  date columns as `time` (it said `string` while the data was a time).
- **Generated record programs read a JSONL header's `time` columns as
  strings.** `ssql.ReadJSONAuto` and `ReadJSONLFromReader` took the
  field list from a `_schema` header and ignored its types, so a tee'd
  file's time column was a string in `generate go` record mode (and
  `to parquet` there wrote VARCHAR) where exec had a time. They now
  coerce by the header's types, as each stage's stdin reader does
  (`ssql.SchemaWireTypes`, shared by both).
- **Typed programs read a missing or null JSONL value as 0.** A row
  `{"id":1}` or `{"id":1,"n":null}` under an `int64` column became
  `n = 0` (a time column, year 1), where exec reads the value as
  absent: `to csv` printed `1,0` against exec's `1,`. A plain struct
  field cannot hold absence, so the generated reader now fails the read
  naming the line, the typed CSV readers' rule for an empty cell
  (DFC124); remedies are `-type n string`, `fill`, or record mode.
  Library: `typed.RequireValues()`, a `JSONOption` that every typed JSON
  and JSON Lines reader now accepts; without it the readers keep
  `encoding/json`'s zero values.

- **`ssql run doc | ssql limit 3` reported an error.** When the reader
  after `run` exited early, the document's last stage died of SIGPIPE
  writing to `run`'s stdout, and `run` printed `Error: run: stage 1 (…):
  signal: broken pipe` and exited 1. It now ends as the same stage would
  in a shell pipeline: silently, killed by SIGPIPE (status 141).
- **A pipeline stage killed by a signal other than SIGPIPE passed
  silently.** `run` and `serve` excused an upstream stage's death by any
  signal as "its consumer exited early", so one taken by the OOM killer
  (SIGKILL) did not fail the pipeline. Only SIGPIPE is excused now.
- **The optimiser pruned Parquet columns that reached the output.**
  `from parquet F | sort id | to csv` was rewritten to `from parquet F
  -columns id …` and printed one column — in `generate ssql`, the ⚙
  Optimise flow and every compiled lane (exec was right). Pruning now
  requires a stage that narrows the record (`include`, `group-by`).
- **`generate sql` for `from parquet F -columns a`** read the column
  names as more files and the query used `read_csv` over all of them;
  `-columns` is now the projection.
- **DuckDB added a partition column to a Parquet file under a
  `key=value/` directory** (its hive auto-detection), a column only the
  SQL lane had. `generate sql` turns hive partitioning off for such a
  path; ssql derives no partition columns.
- **Parquet `-columns` order**: the record reader returned the selected
  columns in the file's order, while the typed reader, schema mode and
  the SQL projection kept the order given; all keep the order given now,
  and an unknown column is refused by name (it was skipped unless none
  matched).
- **The typed Parquet readers dropped errors.** `typed.ReadParquet` and
  `typed.ReadParquetParallel` yielded nothing for a missing or unreadable
  file, so a generated program printed an empty result; they panic with a
  `*typed.ReadError` now, as the CSV readers do.
- **Bare `from` with several files suggested `from csv`** whatever their
  format; it names the right subcommand, or says the format is read one
  file at a time.

- **`generate sql` printed a query with no FROM, and exited 0, after an
  earlier stage failed.** A stage whose arguments the grammar refused
  (`rename a z` without `-as`) exited before writing the error fragment
  that generate mode uses to carry a failure down the pipe. The next
  stage read the empty stream as the start of a pipeline, and `generate
  sql`, `generate ssql` and `generate json` assembled what was left;
  only `generate go` already refused a chain with no source. Now any
  command failing in generate mode writes an error fragment, the stages
  in between pass the original on without re-reporting it, and every
  generator fails with one line naming the stage that broke. `generate
  sql` also refuses a chain that does not begin at `from` (what a crashed
  stage leaves). `generate json` printed an empty message for a failed
  stage; it now prints the stage and its error.

- **Remote Parquet was slow over a long round trip.** `from parquet
  https://…` fetched each column chunk with its own Range request, one
  after another, so the time was latency × chunks: 13.5s for DuckDB's
  1.6MB `train_services.parquet` from Australia (34 requests at ~350ms),
  where curl took 0.5s. The reader now works out the selected chunks'
  byte ranges from the footer, merges adjacent ones (up to 4MB a
  request) and fetches them concurrently (16 in flight) before decoding:
  3 requests and 2.4s, DuckDB's own time for the same query. Column
  pruning still fetches only the selected columns. New library API:
  `HTTPFile.Prefetch`, `HTTPFile.DropPrefetched`, `ByteRange`. The
  prefetched bytes are held until the row groups are decoded, so peak
  memory for a remote read grows by the compressed size of the columns
  read.

## [4.114.1] - 2026-10-11

### Fixed

- **`ssql functions` listed five date functions** (`now`, `date`,
  `duration`, `timezone`, `bucket`) after v4.114.0 added seventeen; only
  `-category date` had been updated, and its grouped lines (`year(ts)
  month(ts) …` on one line) hid most of them from the per-function
  lookup. The concise listing names all 22, the detailed one gives each
  its own line, and `TestFunctionEntry` now gates both directions: every
  function in any category is in the concise listing, and every function
  the expression engine binds (ssql's compile-time functions and the
  runtime's helpers) has an entry in both.

## [4.114.0] - 2026-10-11

### Added

- **CSV schema sidecars (DFC146).** A delimited file's column types can
  be stated once, beside it, in a standard file: W3C CSV on the Web
  metadata (`X.csv-metadata.json`, or `csv-metadata.json` in the
  directory) or a Frictionless Data Package (`datapackage.json` naming
  the file). `from csv`, `from tsv` and the bare `from FILE` find it and
  take its types instead of sampling — in exec, schema mode (now
  sample-free when every column is typed), `-sample`/`-last`, record and
  typed programs, and `generate sql` (DuckDB `read_csv(types=…)`, the
  Postgres table's column types; DataFusion refuses). Your own `-type`
  wins; `-no-sidecar` ignores it; `-sidecar FILE` names one elsewhere.
  `to csv FILE -sidecar` writes a Frictionless package beside the output
  (merging into an existing one), and `generate schema -datapackage`
  prints a pipeline's schema in that form, so a CSV round trip keeps its
  types. Types map integer → int, number → float, boolean → bool,
  date/datetime → time, object/array → json; a `dialect` without a
  header row or with another delimiter, and a date `format` the reader
  cannot honour, are refused with the remedy rather than silently
  mis-typed. Library: `FindTableSchema`, `ReadTableSchema`,
  `ParseTableSchema`, `WriteDatapackage`, `WriteCSVSidecar`,
  `TableSchemaJSON`.
- **Calendar functions (DFC147).** `year(ts)`, `month`, `day`, `hour`,
  `minute`, `second`, `dow` (Sunday 0), `doy`, `week` (ISO), `quarter`,
  `epoch`; `date_trunc(ts, unit)`; `date_add(ts, n, unit)` (months and
  years clamp to the month's end, as DuckDB and Postgres do);
  `date_diff(unit, start, end)` (unit boundaries crossed, DuckDB's
  `date_diff`); `tz(ts, zone)`; `now()` in the pipeline zone. DuckDB's
  names and argument orders. Every function accepts a `time` or anything
  `date()` reads, in every lane: the expression VM, typed and record
  programs (native Go, a `time.Time` column no longer forces the VM
  fallback), and `generate sql` for DuckDB and Postgres (the engine's
  own functions, the zone named explicitly in every call; DataFusion
  serves a UTC pipeline). `update -set-bucket NAME SOURCE month` is the
  flag form of `date_trunc`. A time is an instant in SQL too:
  `-type`/`cast … time` columns are `TIMESTAMPTZ`, so a cell's offset is
  no longer lost.
- **The pipeline's time zone.** Reading a time's calendar needs a zone,
  and the zone is chosen once, where the stream starts, and carried in
  the `_schema` header (`"tz"`): `from … -tz ZONE` (IANA name, Tab
  completes it), else `TZ`, else `/etc/localtime`, as `date(1)` and
  DuckDB resolve it. Every later command adopts the header's zone and
  never reads its own environment; `tee` keeps it; `from ssh` sends it
  to the remote `from`; two inputs naming different zones are refused.
  `generate sql`, `generate go`, `generate json` and `generate ssql`
  freeze the resolved name into their output (the SQL pins its session
  to UTC and names the zone in each calendar call), so a serialised
  pipeline answers the same wherever it runs. `TZ=UTC ssql …` pins a
  run; the playground uses the browser's zone. `ssql conventions
  -category data` states the rule; `lib.Schema.TZ`, `ssql.ResolveZone`,
  `ssql.StreamZone` in the library.
- **strftime patterns everywhere a time pattern is given (DFC147 §6).**
  `strftime(ts, "%Y-%m-%d %H:%M")` formats on the pipeline zone's wall
  clock, `strptime(text, "%d/%m/%Y")` parses, and
  `date(text, pattern)` takes a `%` pattern too — the language DuckDB,
  Python and DataFusion share, converted once to a Go layout; a pattern
  without `%` is still a Go layout. Supported directives are listed in
  doc/EXPRESSIONS.md; the rest are refused by name. Every lane: VM,
  typed and record programs, DuckDB `strftime`/`strptime`, Postgres
  `to_char`/`to_timestamp`, DataFusion `to_char`/`to_timestamp`.
- **`-format COL PATTERN` on `from csv`, `from tsv`, bare `from` and
  `cast`** reads a time column whose cells are not RFC 3339 (`-type COL
  time` is implied) — in exec, record and typed programs (a per-column
  `typed.TimeFormat` reader option) and `generate sql` (DuckDB
  `read_csv(timestampformat=…)`, one pattern per read; `strptime` for
  `cast`; Postgres `to_timestamp`). A schema sidecar's date `format`
  (Frictionless strftime, CSVW's `dd/MM/yyyy`) is now honoured through
  the same map instead of refused (DFC146 §5). Library:
  `CSVConfig.TimeFormats`, `CastFieldFormat`, `MustParseTimeLayout`,
  `TableSchema.TimeFormats`.
- **`-time-format PATTERN` on `to csv`, `to tsv`, `to table` and `to
  markdown`** renders every time column with the pattern on the
  pipeline zone's wall clock — `2026-01-05` instead of
  `2026-01-05T00:00:00Z` — without changing the column's type, in exec,
  record and typed programs. `resample -time-format` takes a strftime
  pattern as well as a Go layout. Library: `CSVConfig.TimeFormat`,
  `TSVConfig`/`WriteTSVOpts`, `DisplayOptions`/`DisplayTableOpts`/
  `WriteMarkdownOpts`, `FormatTimePattern`, `typed.OutputTimeFormat`.

### Fixed

- **Header properties survived no stage.** `cast`, `fill`, `extract`,
  `flatten`, `unpivot`, `resample` and `describe` rebuilt their output
  `_schema` from a struct literal and `Clone()` copied only fields and
  types, so the audio `sample_rate` (and now the zone) was dropped at
  any of them; they derive the output schema from the input's
  (`lib.Schema.Derive`), and `TestHeaderPropertiesSurvive` pipes a
  stamped stream through every command.
- **A `time` column's wire type in a tee'd file and in a generated
  program's JSONL was `string`** (`inferJSONType` did not know
  `time.Time`); it is `time`.
- **Text parsed through a pattern is a wall clock in the pipeline
  zone.** `-format`, `cast -format`, `strptime` and `date(text, pattern)`
  read `05/01/2026 09:15` as that time in the pipeline's zone (`-tz`,
  `TZ`), as the person who wrote it meant; an ISO export through
  `date(v)`, `-type … time` or `cast -type … time` stays UTC when it
  names no zone (DFC128). `date(text, layout)` used to read a Go-layout
  text as UTC; the three-argument form with a zone is unchanged.
- **`generate sql` let DuckDB infer DATE and TIMESTAMP columns from a
  CSV** that ssql reads as text (ssql never infers a time without
  `-type`), so a later `cast -format` met a DATE; `read_csv` is now
  pinned to ssql's four inferred types (`auto_type_candidates`), and a
  JSONL source's `_schema` header row no longer appears as a row of
  NULLs in an unfiltered DuckDB result.
- **A typed program's `to table` printed a time column in Go's debug
  form** (`2026-01-05 10:30:00 +0000 UTC`) when columns were selected;
  it prints RFC 3339 like the CLI.
- **`from csv -type COL json` reads the cell as a nested value.** The
  declaration was accepted and the cell stayed text, so `addr.city`
  never resolved and completion listed no paths; the reader now takes a
  JSON array or object cell as its `JSONString` (any other text in the
  column is a cell error), the typed sampler types the column as json,
  and record codegen emits the right constant (it wrote `FieldTypeJson`,
  a compile error).
- **`generate sql` translates the from stage's `-type`.** It was ignored
  (the `cast_text_to_int_and_bool` equivalence case had skipped the
  duckdb lane for that reason); DuckDB now reads the file with the
  declared types. What that skip really hid: DuckDB's `CAST AS BOOLEAN`
  does not read `yes`/`off` as ssql's cast does — the skip stays, with
  its true reason.

- **Ctrl-O completes nested data: names to depth, values through the
  path walk.** Field names: schema mode listed an object's keys one
  level deep and only for a JSON array file; it now walks to depth three
  (`addr.geo.lat`, not just `addr.geo`; lists are not walked) from every
  source whose field is `json` — a JSONL file with a `_schema` header
  and a delimited source listed none. Values: the sampler could not open
  a `.json` array file at all (every field answered `<VALUE>`), printed
  Go syntax for a list or object from a `.jsonl` (`[go rust]`), and knew
  no dotted paths. Local csv/tsv/json/jsonl now sample through ssql's
  own readers like parquet and URLs already did, so `addr.city eq
  <Ctrl-O>` offers `NYC`, `tags.0` offers the elements and `tags`
  offers the JSON text — which the binding single-quotes, as it does
  any value the shell would mangle (an apostrophe too), not only a
  spaced one.

- **A stray positional argument is an error.** `ssql distinct addr.city`
  and `ssql count foo` ran as the bare command and dropped the argument;
  every command now refuses an argument it does not declare, naming it
  (`unexpected argument "foo": count takes no positional arguments`).
  autocli v4.21.0's `StrictPositionals`, opted into at ssql's root;
  declared and variadic positionals are unaffected. It caught a codelab
  block on the way: `from parquet … -columns name salary` had been
  reading `name` alone (`-columns` takes one column per flag).
- **`generate go -pipeline` / `-script` / `-json` honour `SSQL_MODE`.**
  Without `-mode` the stages ran typed whatever the shell's `SSQL_MODE`
  said; they now run under it (record or typed; parallel as typed's
  alias), else typed. An explicit `-mode` still wins.

## [4.113.3] - 2026-10-09

### Fixed

- **Dotted paths in every field position** (a survey after `join -on`
  rejected one). `join -on` / `-using` / `-asof-on` and the set-operation
  keys accept a path; `describe` and `unpivot` read a path (both reported
  nothing for one, without an error); the typed lane falls back to record
  mode for a path in `include`, `update -if`, `top`, `window`, `extract`,
  `where -if-field`, `unpivot`, `join` and `to table` (which silently
  dropped the column). A path as a WRITE target — `cast -type`, `rename
  -as`, `exclude`, `fill`, `update -set`, `from -type` — is refused by
  name with the way to do it (`cast` left the data alone while the
  schema header claimed the new type).
- **A record-only stage inside a process substitution** (`join <(… |
  flatten addr | …)`) in typed mode now gets its typed→record adapters,
  and the subprocess function returns what its last stage produces; the
  generated program did not compile before.
- `lib.Schema.HasField` accepts a field listed without a type (unpivot's
  mixed value column), which the next stage refused as unknown while
  listing it as available; a nested value carried by `unpivot -id` or
  `fill` stays `json` instead of becoming text.

### Added

- **`ssql conventions -category nested`.** The structured-value
  conventions in the binary: the one `json` type, dotted paths wherever a
  field name goes and that a path is never a write target, lists and
  objects inside expressions, `explode`/`flatten`/`-collect`, aggregates
  that do not nest in `group-by -expr`, and what `generate sql`
  translates. The overview gained a "Structured values" section.
- **Nested aggregates in the Structured Data codelab.** Two new blocks:
  per-city totals over each row's list (`sum(sum(scores))`,
  `max(len(tags))`, a closure's own `sum(#)`) and per-customer order
  statistics over the `items` list in place, no explode needed.

## [4.113.2] - 2026-10-09

### Fixed

- **Nested aggregates in `group-by -expr`.** Aggregates no longer nest
  (SQL's rule): `sum`, `count`, `avg`, `min`, `max`, `first`, `last`
  are lifted over the group only at the top level of the expression.
  Inside an aggregate's argument, or inside a closure, the same names are
  expr's ordinary list functions over the row's own values, so
  `sum(sum(scores))` totals every row's list, `max(max(scores))` is the
  best score, `avg(sum(scores))` the mean row total and
  `len(filter(scores, sum(#) > 10))` counts rows by their total. Before,
  every `sum(…)` at any depth was rewritten over the records and a nested
  one failed with `invalid operation: map[string]interface {} + int`.
  Scope is computed once on a pre-parse of the expression (top-down,
  keyed by source position) because expr's patcher walks bottom-up.

## [4.113.1] - 2026-10-09

### Added

- **Typed codegen for JSON array files.** `from json FILE.json` (a JSON
  array, the shape an API export or `to json` writes) in `SSQL_MODE=typed`
  now keeps the pipeline typed: the sampler reads the first elements for
  the row struct (`lib.SampleJSONSchema`, which reports the file's shape)
  and the program reads with the new `typed.ReadJSON` /
  `typed.ReadJSONParallel` (one goroutine scans the document into
  elements with `encoding/json`'s Decoder and hands them to decoding
  shards in batches; `typed.ReadJSONFromReader` for an `io.Reader`).
  Errors are `*typed.ReadError` with `Row` the 1-based element index.
  Array files took the record path before, so the typed and parallel
  lanes skipped every array-file equivalence case — which is how the
  `REPLACE` bug below stayed hidden. The array-file cases now run every
  Go lane, four more array-file cases (`explode`, `flatten`, a path in
  `group-by`, `group-by -expr` over lists) were added, and the scale gate
  gained `generate-go-run-json-array-typed` over a 3M-element array.

### Fixed

- `generate sql` on a JSON **array** file emitted `SELECT * REPLACE (… AS
  new)` for a column an `update -set-expr` creates, which DuckDB
  refuses (`Column "new" in REPLACE list not found`): the translator's
  column seeding read the file as JSON Lines and so knew no columns.
  Schema mode and the translator now share one array-or-lines reader
  (`openJSONSource`); pinned by the `nested_array_file_new_path_column`
  equivalence case. Found re-measuring DFC136 §7b against v4.113.0.

## [4.113.0] - 2026-10-08

### Changed
- **One representation of a nested value: `JSONString`** (DFC144 Level
  0). Every reader — the JSONL wire, `from json` on a JSON array file,
  `ssql.ReadJSON`, `Record.UnmarshalJSON` — now turns a nested array or
  object into a `JSONString` holding its text (compacted, keys in
  source order), and `group-by -collect` emits its list as one. Until
  now the value's Go type depended on the reader (`[]any` and a nested
  `Record` from an array file, with random key order; `[]any` and
  `map[string]any` from the library reader; text on the wire), and a
  `-collect` list was text after one pipe. Library callers that read
  `[]any`/`map[string]any` back from `ReadJSON` read a `JSONString` and
  call `Parse()`.
- **`json` is the schema type of a nested value, everywhere**: inferred
  for a `JSONString`, preserved across hops, accepted by
  `ParseFieldType` (`FieldTypeJSON`), shown by `SSQL_MODE=schema`
  (which also now samples a JSON array file instead of returning no
  names), mapped by typed codegen to a `string` field that the
  typed→Record boundary writes back as JSON (`ssql.JSONOrNull`).
  `cast -type F json` validates the text.

- **Expressions see nested values** (DFC144 Level 1). A `json` field
  is the list or object it holds inside `where -if-expr`, `update
  -set-expr` and `group-by -expr`: `len(tags)` counts elements,
  `tags[0]` and `tags[-1]` index, `addr.city` reads a key, `"go" in
  tags` tests membership, and every array and map function applies. A
  list or map result (`split`, `filter`, a map literal) is stored as a
  `json` value the next stage can open again. Only the fields an
  expression names are parsed. In the typed lane the transpiler refuses
  such fields so the VM handles them; `generate sql` translates member
  access, indexing, `in` over a list and `sort`/`uniq`/`flatten`/`join`
  for DuckDB (`struct_extract`, `list_extract`, `list_contains`,
  `list_*`) and refuses them by name elsewhere. Before: `len(tags)` on
  `["go","rust"]` was 13, `tags[0]` was 91, `addr.city` errored.
- **`explode FIELD [-keep-empty]`** and **`flatten FIELD [-depth N] [-keep]`**
  (DFC144 Level 2): one row per element of a JSON list (SQL UNNEST, the
  inverse of `group-by -collect`; an empty or missing list gives no row,
  `-keep-empty` one row with no value); an object's keys as columns
  `FIELD.key`, keys fixed by the first row (a later row with a new key
  fails naming it, as a STRUCT would). Record-shaped stages; the planner
  inserts the boundary in a typed pipeline. `generate sql` translates
  `explode` to DuckDB's `unnest`; `flatten` and `-keep-empty` are refused
  by name. Library: `ssql.Explode`, `ssql.FlattenField`.
- **Dotted paths as field names** (DFC144 Level 2): `addr.city`, `tags.0`
  (0-based; negative from the end) wherever a field name goes — `where
  -if`, `sort`, `group-by`, `include`, `to table`, the aggregates —
  resolved by `ssql.Get` on the JSON text; a literal field containing a
  dot wins. A typed pipeline falls back to record mode for the stage
  that names a path. `SSQL_MODE=schema` lists a JSON source's nested
  names (`addr.city: string`), so Ctrl-O completes them; `cast -type F
  json` and schema mode on a JSON array file work.
- `generate sql` knows a JSON source's columns (from its first
  object), so `update -set-expr` of a new field is an added column
  rather than a `* REPLACE` DuckDB rejects.

### Fixed
- Two `update -set-expr` (or two `where -if-expr`) stages in one
  generated program declared the same hoisted variable
  (`exprEval1 redeclared`); names are stage-indexed now.
- A typed program with a parallel source and a record-fallback
  expression stage imported Go's `runtime` and ssql's expression runtime
  under one name and did not compile; parallel sources now pass `0`
  (every core) and import nothing.
- The typed expression runtime's coercers exited the process on a type
  mismatch; they panic with an error, which a program reports and a
  library returns (DFC142).
- `to json` double-encoded nested values (`"tags": "[\"x\"]"`); they are
  emitted as JSON.
- `Record.Equal` panicked on a `[]any` value; grouping by an in-memory
  `[]any` would have panicked; `isValueType` disagreed with the `Value`
  constraint (DFC144 §1.5 c, d, e).
- A typed program's `to jsonl` of a `from jsonl` source with a nested
  field that was missing on some rows wrote invalid JSON (an empty
  value in place of the field).
- **Library output is gofmt-clean**: `generate go -package` formats the
  file with `go/format` before writing it (stage templates indent for a
  `run()` body; in a library they sit one level deeper). v4.112.0 users
  run `gofmt -w` on the generated file once (DFC143 §4.2).

## [4.112.0] - 2026-10-06

### Added
- **Library mode: `ssql generate go -package NAME [-func NAME]`** (DFC142
  §5a shape 2). The pipeline is assembled as an importable function
  `func F(in iter.Seq[Row], p FParams) iter.Seq2[Out, error]` instead of
  a `package main`: the source stage becomes the input sequence (a
  `FFromCSV`/`FFromTSV(r io.Reader, p)` reader form is added for a
  delimited-file source), every `-param` and lifted literal becomes a
  field of `FParams` (`FDefaults()` holds the pipeline's literals), the
  sink is dropped, and the body runs under `ssql.Safely` so a stage
  failure ends the sequence with an error. Generated type names are
  prefixed with the function name so several pipelines can share a
  package. Works in record and typed mode. In typed mode the planner
  runs as for a program: the input enters the `Stream` runtime through
  the new **`typed.ParallelBatched`** (rows cross to the shards in
  batches of 1024, so a caller-owned sequence parallelises without the
  per-row channel that made `typed.Parallel` slower than serial) and a
  `Shards` field (0 = every core) sets the width; when no stage has a
  parallel form the input is used as is. `-package` is incompatible
  with `-run`/`-build`; the optimiser forwards both flags.
- **Every generated row struct carries `json` tags** with the pipeline's
  column names (group-by results, joins, update, cast, projection,
  extract, resample, unpivot, rollup), so a library caller's
  `encoding/json` emits the same names the CLI does.
- `TestStageCodeNeverExits`: a generated stage (init or stmt fragment)
  must not call `os.Exit`; `TestLibraryMode` and a `go-lib` lane in
  `TestPipelineEquivalence` compile and run the library form against the
  exec lane.

### Fixed
- **`LazyTee` dropped values for a slow consumer**: its broadcast loop
  had a `default:` branch that discarded a value whenever a consumer's
  buffer was full (a 1,000-element source delivered 201 and 150). It
  now blocks, the backpressure its doc promised.
- **Generated stage code no longer exits the process.** Twenty emitters
  (side-file reads in join/union/merge/set-ops, the sampled, Parquet,
  XLSX, WAV, SSH and catalog sources, the four signal commands, resample,
  extract without `-skip`, update's expression error) printed to stderr
  and called `os.Exit(1)`; they now return the error from `run()` or
  panic with it, which `ssql.Run` reports identically in a program and
  `ssql.Safely` delivers in a library. The four signal commands and the
  typed `to table FIELDS` sink also referenced `ctx.Stdout()`/`ctx.Stderr()`,
  names that do not exist in a generated program.
- `generate go -help` examples say `SSQL_MODE=typed` (`parallel` is a
  deprecated alias).

## [4.111.0] - 2026-10-05

### Added
- **`ssql.Recover`, `ssql.Run`, `ssql.Safely`, `ssql.ToChannelErr`**
  (DFC142 steps 1-4): the library reports a mid-stream failure by
  panicking with an `error` value; these are the one place a program
  turns that into an ordinary error. `defer ssql.Recover(&err)` or
  `ssql.Run(fn)` around the loop that drives the pipeline; `Safely`
  turns any `Filter` into a `FilterWithErrors` whose last element is
  `(zero, err)` on failure; `ToChannelErr` is `ToChannel` with a
  `wait()` that reports the failure (`ToChannel` is deprecated: a
  failure there was lost). The CLI's `main`, every generated program's
  `main()` and `recoverCellError` now share `Run`/`Recover`.

### Fixed
- **Four helpers let a stage panic escape every recover**: `LazyTee`,
  `Timeout`, `ToChannel` and `ToChannelWithErrors` pulled their input in
  a goroutine with no recover, so a bad cell inside them killed the
  process even under a caller's recover. They capture and re-raise in
  the consumer (`panicGroup`, the root copy of typed's shard capture);
  `ToChannelWithErrors` delivers it on the error channel; the catalog
  remote-shard goroutines report it as that shard's error. `Timeout`
  also called `yield` from its producer goroutine, which the
  range-over-func contract forbids; it now forwards over a channel.
- **Every panic value is an `error`**: seven sites panicked with a
  string (`WindowFuncCode`, `DescribeWindowFunc`, `WAggregate`,
  `MustStreamWindow`, `JSONString.MustParse`, two in `lib/op.go`), so a
  generic recover could not convert them uniformly.
  `TestPanicValuesAreErrors` scans the sources for the pattern.
- **Record-mode `to csv` and `to tsv` generated code ignored the
  writer's error**, so a program whose output file could not be created
  exited 0 with nothing written (`to tsv` in every mode, since it has
  only the record emission). Two corpus cases
  (`sink_unwritable_csv_fails`, `sink_unwritable_tsv_fails`) assert a
  non-zero exit in every lane.

### Changed
- **`generate go -run` prints its "compiling against local module"
  notice only with `-explain`.** Whoever set `SSQL_MODULE_DIR` knows;
  the line was landing in the combined output of anything that captures
  the program's output. `doc/codelab-data/codelab-run.sh` and the
  `cmd/ssql` test package now set `SSQL_MODULE_DIR` to the checkout, so
  generated programs under test compile against the source being tested
  rather than the last release (where a new export such as `ssql.Run`
  does not exist yet).
- **`generate sql` lowered `x == nil` / `x != nil` to `x = NULL` /
  `x <> NULL`**, which SQL never evaluates true, so a pipeline guarding
  a `window -lag` result with `where -if-expr 'prev != nil'` returned
  every row in exec, record and typed and NO rows through DuckDB,
  PostgreSQL or DataFusion (found by comparing `ssql run` with
  `ssql generate sql -run` on the codelab's sensor-delta pipeline).
  A nil comparison is now `IS NULL` / `IS NOT NULL`, the lowering
  `has(f)` already used. Two equivalence cases (`window_lag_nil_guard`,
  `window_lag_eq_nil`) pin every lane; both fail on the DuckDB lane
  without the fix.

## [4.110.0] - 2026-09-30

### Added
- **`ssql run -check` validates field references, not only grammar**
  (DFC138 §4a). The source stage answers its header under schema mode;
  every later stage runs on that header alone, so a field a stage reads
  that no earlier stage produced is refused with the stage number and
  the fields available there (`stage 3 (where): where references
  unknown field(s): amount (available: n, status)`), nested pipelines
  included. Fields a stage creates are visible downstream; nothing runs
  on data and no sink file is written.

### Fixed
- **`where` and `update` checked field names against the first record
  rather than the schema header**, so a typo on a header-only input
  passed silently. Both now validate against the header up front (and
  fail before reading a row); the first-record check remains for
  headerless input.
- **`from csv|tsv -type COLUMN TYPE` on a column the header does not
  have was accepted silently** (the override never applied). It is
  refused with the available columns, in exec and in schema mode.

### Changed
- **User documentation cleanup, batches 1-2 of DFC140** (26 files
  audited against v4.109.0). Removed from `doc/`: `cli-debugging.md`
  (every jq recipe broken by the `_schema` header; its role is now the
  "Quick Diagnostics" section of `cli-troubleshooting.md`, which uses
  ssql itself — `describe`, `generate schema -data`, `count`, `tee`,
  `generate json | run -check -stdin`), the script-generated
  `ai-test-results.md` / `ai-fix-request.md` (now written under
  `/tmp/ssql-ai-test-results/`), and the maintainer files
  `AI-PROMPT-README.md` (folded into DFC042), `VALIDATION.md` (now
  `claude/doc-validation.md`), `ai-test-cases.md` (now
  `scripts/testdata/`), `ai-prompt-improvements.md` (archive).
  `cli-troubleshooting.md` Issues 1-8 rewritten around the errors ssql
  now raises (unknown fields, wrong-kind literals), `cast`, `-spill` and
  `-not`; `EXPRESSIONS.md` corrected (`-if-expr`, not `-expr`; AND within
  a clause; expression errors fail the pipeline); `library-tour.md`,
  `performance.md`, `typed-codelab.md`, `codelab-intro.md`,
  `install.md`, `cli-shell.md`, `cli-codelab-serve.md` and the doc index
  fixed as DFC140 §2-§3 list. `cli-signal-processing.md`'s shell loops
  no longer concatenate one `_schema` header per iteration (phantom
  rows); `TestCodelabLoopHasOneSchema` pins the row count.
- **`doc/performance.md` is the single source for every benchmark**
  (DFC140 batch 3). Each table names its machine and date; the cube,
  the projected group-by and the 1 M-row three-model comparison were
  re-measured on the Core Ultra 9 275HX on 2026-09-29 (cube 0.28 s vs
  DuckDB 0.96 s; the default typed program is now the planner-parallel
  one at 0.14 s, 14.6× the interactive pipeline). The 0.15 s / 0.32 s
  disagreement between typed-reference and performance.md was two
  machines, now both named. typed-reference, typed-codelab and the
  README quote one line and link.
- **`doc/typed-reference.md` restructured** (DFC140 batch 4). The
  Phase-1.5 status box and the 140-line Roadmap are gone (history is
  DFC141 in doc/research); in their place a "What falls back to Record"
  list. APIs that were documented only inside the Roadmap have
  sections: `Strict`, `HashJoinSized`, `SortBy`/`SortByDesc`/
  `SortByStable`/`SortByFunc`, `Distinct`, `Concat`, `Union`, `Window`
  with its clause/spec/frame types and `WindowKind` constants, and a
  `Stream[T]` section (`Parallel`, `Stream.Where`, `Serial`,
  `SerialCount`, the parallel readers and sinks). `ReadCSV` shows its
  `...CSVOption` parameter; `ReadJSONLParallel` is listed; the JSONL
  section describes the positional decoder instead of `encoding/json`;
  "Text lines" sits with the other I/O; no version or date stamps remain.
- **`doc/api-reference.md` rewritten** (DFC140 batch 5): 18 sections in
  pipeline order (core types, record helpers, iterators, transform,
  filter, limit, order, aggregate, reshape, joins and set ops, window and
  time, composition, I/O, signal, charts, errors, and an appendix for the
  CLI/codegen-support exports). Every signature now matches `go doc`:
  `TimeSeq`/`BoolSeq` are setters; the seven nonexistent `MutableRecord`
  methods and `SetAny` are gone; `Value` lists only the sequence types
  that exist; `JoinPredicate` is an interface; `AggregateFunc` returns
  `AggregateResult`; `Min`/`Max` take `OrderedValue`; `Materialize`,
  `MaterializeJSON`, `TailTSVFile`, `CSVConfig`, `CommandConfig`,
  `ChartConfig` and `ExploreConfig` show their real parameters and
  fields; `SortRecords` and `Mode` have signatures; the ten non-compiling
  examples are fixed; the duplicated MutableRecord, ReadLines, JSONL and
  Best Practices sections appear once; Installation & Setup is gone
  (doc/install.md). doc-check Check 11 now requires a signature line per
  export (`scripts/api-coverage.sh`), not a bare mention.
- **The LLM prompts corrected** (DFC140 batch 6). `doc/ai-cli-generation.md`
  is rewritten with every command and flag checked against `-help`: `to
  json` is a JSON array and `to jsonl` the lines; `to chart` takes
  `-output`; `correlate -field F -with G`; `distinct` has no flags; a
  raw CSV is fine on the right of `join`; aggregate results are named by
  the flag (`-sum amount total` → `total`); the `generate go -pipeline`
  form is primary; the table covers all ~40 commands including except,
  intersect, window, pivot, unpivot, top, sample, tee, describe,
  extract, fill, resample, run and every `from`/`to` format.
  `doc/ai-code-generation.md`: `ReadWAV`/`ExtractSignalFromWAV`/`WriteWAV`
  and the chart, heatmap, explorer and animation calls now have their
  real signatures (config before file name; fields in the config);
  Parquet, lines, `TeeFile`, `AsofJoin`, `Except`/`Intersect` and a short
  `ssql/typed` section added; `parallel` marked as a deprecated alias.
  `doc/ai-human-guide.md` is one page covering both prompts (was 648
  lines with invented success stories and wrong tool commands). Six CLI
  test cases added to `scripts/testdata/ai-test-cases.md`.
- **The API references are complete again, and gated.** `doc/api-reference.md`
  and `doc/typed-reference.md` now mention every exported function and
  method (about 130 record-package and 23 typed exports had accumulated
  undocumented: the DFC135 comparison primitives, `Without`,
  `AggregateOrdered`, the statistical and positional aggregates, the
  remaining window functions, parquet, WAV, HTTP, sampling, catalog and
  remote helpers; typed set operations, ASOF, `HashJoinMultiParallel`,
  `DistinctParallel`, `FromRecords`, `ParallelFromSlice`, the reader/writer
  variants). `make doc-check` Check 11 (`scripts/api-coverage.sh`) fails
  when an export is missing from its reference, with
  `doc/api-reference-exclude.txt` for the deliberate exemptions.

## [4.109.0] - 2026-09-29

### Changed
- **Every `generate` target shares one set of source flags** (DFC139
  §7): `-pipeline`, `-script`, `-json` and `-mode` are declared once
  and appear on `go`, `sql`, `ssql`, `json` AND `schema` with the same
  help. `generate sql|ssql|json -script FILE` now work (they refused
  `-script` by omission), and `ssql generate schema -pipeline '…'` /
  `-script` / `-json` list the fields a pipeline produces without the
  `export SSQL_MODE=schema` dance. `-mode` is accepted everywhere and
  must be the mode the target consumes (`record` for sql/ssql/json,
  `schema` for schema; `go` defaults to `typed`); another value is
  refused loudly rather than ignored. A drift test pins that every
  target carries the four.

- **`ssql generate schema … -data`** puts the field list on the wire as
  `(field, type)` records, so `ssql generate schema -pipeline '…' -data |
  ssql to table` shows a pipeline's output columns and types. Schema
  mode now carries TYPES: a CSV/TSV source samples 200 rows with its
  own config (so `-type` holds) instead of reporting every column as
  `any`; a field that survives a stage keeps its type, `rename` moves
  it, `cast -type` retypes it, and a `group-by` aggregate's result has
  the type the aggregate registry gives it (`-count` int, `-sum`/`-avg`
  float, `-min`/`-max`/`-first` the field's own), rollup copies
  included; an `-expr` result is `any`.

### Fixed
- **A CSV source over 1 MB lost its header in the peeking reader**:
  `peekDelimitedHeader` (the header peek for `from csv -` on stdin,
  `from https://` bodies, and now schema mode) asked for one byte past
  what had arrived, which on a regular file is the whole 1 MB buffer,
  overshot its limit and gave up before looking for the newline. Schema
  mode on a 1.2 GB CSV listed no fields (found by Ross); an HTTP CSV
  body that arrived in one large read fell back to the records' own
  column order. It now searches everything buffered, up to the limit.
- **Sinks did not pass the schema through in `SSQL_MODE=schema`**: a
  pipeline ending in `to csv` (any `to` sink) ran the sink for real on
  the schema header, so `generate schema` after a sink listed nothing.
  Every `to` sink now passes the schema through unchanged (identity),
  and writes no file.

## [4.108.0] - 2026-09-27

### Added
- **Out-of-core `sort` and `group-by`** (DFC137 §1), opt-in with
  `-spill DIR [-memory SIZE]`: `sort` writes stably sorted runs of at
  most SIZE (default 1G) under DIR and k-way merges them, deleting the
  run directory when done, when the consumer stops early, and on
  SIGINT/SIGTERM; `group-by -spill` is that sort on the group fields
  followed by the presorted streaming aggregation, so every aggregate
  (median, percentile, mode included) works unchanged. The result is
  byte-identical to the in-memory form. Runs are gob-encoded, so a time
  stays a time. Library `ssql.SortRecordsSpill`, `ssql.SpillConfig`,
  `ssql.ParseMemorySize`. Record codegen makes the same one call, with
  the directory as the program's own `-spill` flag; typed codegen
  falls back to record for the stage with a plan note; `generate sql`
  drops the flags (spilling is the engine's job). On the 3M-row scale
  fixture: in memory 20 s / 1.0 GB RSS; `-memory 16M` 33 s / 100 MB.
  The scale gate has a `sort-spill` ceiling; equivalence cases
  `sort_spill_ordered` and `group_by_spill`; the random tester spills
  half its sorts and a third of its group-bys.
- **`sort` is stable** (`ssql.SortFunc` uses `slices.SortedStableFunc`),
  so equal keys keep input order in every lane and the in-memory and
  spilling forms agree on ties.
- **ASOF join** (DFC137 §2), a mode on `join`: `ssql from trades.csv |
  ssql join quotes.csv -using sym -asof ts` gives each trade the quote
  in force at its time, the nearest right row at or before (`-after`:
  at or after; `-strict`: never at) within the same key, no farther
  than `-tolerance` (a duration for time fields, a number otherwise).
  `-asof-on LEFT RIGHT` for different names; the equality part
  (`-using`/`-on`) is optional; `-type left` keeps unmatched rows. Ties
  on the right time take the last in input order (SQL engines pick
  any). Every lane: `ssql.AsofJoin` in exec and record codegen,
  `typed.AsofJoin[Parallel]` (the right side indexed once, left shards
  probe it), `generate sql` as DuckDB's `ASOF [LEFT] JOIN` with a
  same-named key/time `EXCLUDE`d and `-tolerance` as a WHERE after the
  match (other dialects refuse). The `generate ssql` optimiser no longer
  pushes a right-side `where` into an ASOF or left join's source (the
  match depends on which right rows exist). Six equivalence cases on
  shuffled fixtures with hand goldens; the random tester draws ASOF
  self-joins. Codelab §5 has an alarms-against-readings example.
- **`except` and `intersect`** (DFC137 §3): the two set operations
  `union` lacked, in every lane. `ssql from a.csv | ssql except -file
  b.csv` keeps the rows of stdin not in the file (SQL `EXCEPT`);
  `intersect` the rows in both. With `-using FIELD` (repeat for a
  composite key) or `-on LEFT RIGHT` they become the anti-join and
  semi-join: the left row comes out unchanged, nothing from the right is
  added (`ssql from customers.csv | ssql except -file orders.csv -using
  customer_id` is "customers with no order"). Distinct by default;
  `-all` keeps duplicate left rows, and in the whole-row form is
  `EXCEPT ALL` / `INTERSECT ALL`. An absent key matches nothing: except
  keeps the row, intersect drops it (DFC124). `-file` takes csv/tsv/json,
  schema-headed jsonl, or `<(pipeline)`, repeated to apply each in turn.
  Library: `ssql.Except`, `ssql.Intersect`, `ssql.FieldsKey`,
  `ssql.WholeRow`; `typed.Except`, `typed.Intersect`, `typed.ExceptAll`,
  `typed.IntersectAll`, `typed.ExceptParallel`, `typed.IntersectParallel`.
  Typed codegen probes the shared key set per shard (the distinct form
  composes `DistinctParallel`); `generate sql` emits `EXCEPT` /
  `INTERSECT [ALL]` with the source projected to the left side's columns
  BY NAME, and the keyed forms as NULL-safe `NOT EXISTS` / `EXISTS`.
  Equivalence cases with goldens on shuffled fixtures with duplicates,
  a differently ordered right header and an absent key; the random
  differential tester draws self-`except`/`intersect` stages.

### Fixed
- **`join FILE.json` (and `union`/`merge` with a `.json` side file) read
  the file as JSON Lines**, so a `to json` file, which is an array,
  matched nothing ("right field not found (available: )"). Side files
  now use the array-or-lines reader `from json` uses.
- **A stage other than `from`/`where` inside a `join`/`union` `<(…)>`
  source was silently dropped by `generate sql`**: `join <(ssql from
  x.csv | ssql include a b)` joined the whole file. Side pipelines now go
  through the same translator as the main one, and a stage it cannot
  translate refuses loudly.
- **`generate sql` quoted too few reserved words**: a column called
  `at` (or `asof`, `interval`, `user`, `left`, `with`, …) was emitted
  bare and failed to parse. The reserved list now covers DuckDB's.
- **A `join -on L R` right key whose name differs from the left's is an
  ordinary right column** for the collision rule (it is added to the
  row): a left field of that name is now refused instead of overwritten.
- **A `join` field collision is refused in every lane.** A non-key
  column present on both sides was refused by exec ("use -as, -suffix,
  or -exclude-*") but silently merged by generated code: record let the
  right side win, typed the left, and `generate sql` emitted two columns
  of one name. The merge rules now live in one resolver that every lane
  calls with the field names it can see (a named file's header, a
  `<(pipeline)>`'s columns folded through its stages, a typed schema).
  Record codegen also honours `-suffix`, `-exclude-left` and
  `-exclude-right`, which generation mode had dropped; typed and SQL
  refuse those flags loudly instead of ignoring them. `ssql.Without` is
  the record primitive behind `exclude` and `-exclude-left` in both
  lanes.
- **`join -type left|right|full` was ignored by `generate sql`** (every
  join was inner) and **`join -on L R` rendered `ON t1.L = t2.R`** with
  aliases nothing defined, a binder error in every engine. The join kind
  is emitted; `-on` folds the left side as `__l` and aliases the source
  `__r` (same-name `-on` is `USING`). Pinned by `join_left_type` and
  `join_on_different_names`.
- **Typed `join` lost rows on a one-to-many right side**: it emitted
  `typed.HashJoin`, which keeps the last right row per key, so a
  customer with two orders joined to one. Now `HashJoinMulti` and the
  new `HashJoinMultiParallel`, one output row per match, as every other
  lane. Pinned by `join_one_to_many`.
- **Typed `join` ignored `-type`** and emitted an inner join for left,
  right and full. It now refuses those loudly: an unmatched row's right
  fields are absent, which a typed struct cannot hold (DFC124 §3); use
  `SSQL_MODE=record`.
- **`RecordKey` keyed the same row differently from two files whose
  headers are in different orders** since v4.107.0 kept column order on
  schemas, so `union` and `distinct` no longer deduplicated across such
  sources. Keys are in field-name order again (a sorted index cached per
  schema). Pinned by `union_dedupes_across_column_order`.
- **`generate sql` matched `union` columns by position**, SQL's rule,
  where ssql matches by name: a source file with the same columns in
  another order produced nonsense rows. Sources are now projected to the
  left side's columns by name when they are known.
- **Two `union` stages in one pipeline**: the SQL translation re-read
  the first stage's `<(…)` sources for the second (func fragments were
  accumulated across stages). Scoped per stage.
- **`… | ssql limit N | ssql union …` produced `LIMIT n UNION`**, a
  syntax error; the ordered or limited left side is folded into a
  subquery first (also for except/intersect).
- **Typed `union` with a `<(pipeline)` source failed to compile**
  (`typed.Union` takes one row type; the inner pipeline yields its own).
  A compatible source is rebuilt as the left type by field name.

## [4.107.0] - 2026-09-23

### Changed
- **Column order is the same in every lane, and it is the order you
  asked for.** A generated record program's output was alphabetical
  whatever `include` said (Ross: "why the field order change"): the CSV
  reader sorted its header into the schema, `MutableRecord.Freeze`
  sorted the map's keys, and the writers sorted the union of names.
  Now a record keeps its field order through every mutation, the CSV
  reader keeps header order, `include a b c` yields `a b c` in exec,
  record and typed (`ssql.Project`), a field a stage adds lands at the
  end, `join` gives left's columns then right's new ones, and
  `group-by`'s result columns come out in the order their flags were
  typed (built-ins as typed, then `-expr`, then `-stream-expr`; exec,
  record and typed used the aggregate registry's order, SQL the command
  line's). The writers place a column first seen on a later row after
  its predecessor there (`window -lag`'s column on row 2). The
  equivalence gate now compares column order across lanes instead of
  normalising it away. Library: `ssql.AggregateOrdered`, `ssql.NamedAgg`,
  `RollupConfig.Ordered`, `ssql.Project`; `Aggregate(map)` emits sorted.
- **A `-if` literal that is not of the field's kind is an error in every
  lane** (`where -if age gt abc` on a numeric `age`, `-if ok eq maybe` on
  a bool, `-if age contains 3`; and `-if-field` over two kinds). Until
  now exec was silently false, record codegen read `abc` as 0 and
  filtered `age > 0`, typed codegen and DuckDB were loud: three
  behaviours for one command. The rule is `-param`'s: the operand's kind
  is the field's kind, and a value not of that kind is an error, not a
  coercion. Unchanged and consistent: a fractional literal on an int
  column compares as a number, a numeric-looking literal on a text
  column compares as text, an empty literal against a non-text field is
  false. One `ssql.LiteralOp` / `ssql.FieldOp` serves exec and generated
  record code; a runtime re-parameterisation (`./prog -age-gt abc`) is
  loud too.

- **`generate go -build PATH` no longer prints "Compiled binary written
  to PATH"** on success: the caller named the path, and the line was noise
  in scripts (`go build -o` is silent too).

### Fixed
- **A generated record program with `to csv` failed on an empty result**
  ("file already closed"): the CSV writer re-iterated the source after
  materialising it for the header.

## [4.106.0] - 2026-09-23

### Added
- **Field references in value slots** (DFC135): `where`/`update
  -if-field FIELD OP FIELD` compares two fields with the ten `-if`
  operators (either side absent is false; `+if-field` negates);
  `update -set-field FIELD SOURCE` copies a column, type and absence
  included; `-param-field NAME TYPE FIELD` binds a column per row as a
  variable of the clause's expressions, viewed as TYPE, so expression
  text stays fixed whether a name is a literal or a column, and columns
  whose names are not identifiers (`1st`, `a.b`) become reachable. In
  every lane: exec and record codegen share `ssql.FieldOp` /
  `ssql.CopyField`; typed codegen compares struct fields natively;
  `generate sql` renders the columns (`CAST` when a declared type
  differs). This replaces DFC101's `@field` sigil: a slot's kind is fixed
  by the flag, never by a value's spelling, so `-if token eq "@token"`
  is a comparison with the text `@token`.

### Fixed
- **`update` filled a new field with the type's zero on rows no clause
  matched** (`false`, `0`, `""`), where record codegen leaves it absent and
  `generate sql` refuses the case as untranslatable. Exec now leaves it
  absent (DFC124).
- **`generate sql`: an `-if-expr` written after the `-set` it guards in
  the same `update` clause was ignored**, making the assignment
  unconditional. Conditions are now read from the completed clause.
- **`generate ssql`'s where rewrites dropped flags they did not model**
  (`-param`, `-param-field`, `-if-field`), e.g. canonicalising
  `-if-expr 'k >= "b"' -param-field k string 1st` into `-if k ge b`.
  A `where` carrying anything beyond `-if`/`-if-expr`/`+` is now left
  alone by those rules.
- **`update` did not validate the fields its conditions read**: `-if
  nosuchfield eq 1` matched nothing silently. Unknown fields in `-if`,
  `-if-field`, `-set-field`'s source and `-param-field` are loud now.
- **A `-param-field` whose column is absent compared as nil** (`l != r`
  was true; SQL's NULL made it false). An absent field parameter gives
  the expression no value: a condition is false, a set assigns nothing.

## [4.105.0] - 2026-09-22

### Added
- **`generate go|sql|ssql|json -json FILE`: a pipeline document as the
  fragment source.** The shell-free twin of `-pipeline` and `-script`:
  the document is validated whole and run by the same runner as `ssql
  run`, under the generation mode, and its fragments are generated from.
  `ssql generate sql -json report.json -dialect postgres` and `ssql
  generate go -json report.json -build ./report` need no shell and no
  `SSQL_MODE`. `-mode` applies to `go`. The three source flags are
  mutually exclusive.
- **Injection fuzz** (DFC134 §6): the random differential tester now
  draws SQL-injection strings (apostrophes, comment markers, statement
  terminators, LIKE metacharacters, shell and CSV quoting) as cell values
  and in every literal slot (`-if`, `-set`, `-param`), and SQL-hostile
  column names (reserved words, dashes, dots, a leading digit), running
  the generated SQL in DuckDB against the interpreter. Equivalence case
  `sql_injection_strings_are_data` pins the property in every lane.

### Fixed
- **`ssql frob` printed the banner and exited 0.** A bare word that names
  no command is an unknown command now (autocli v4.20.0), whether or not
  the root has a handler; `run -check` and `generate -json` inherit it,
  so a misspelt command in a document is refused before anything runs.
- **Generated Go could be broken by a value containing `*/`.** The
  program's header repeats the pipeline inside a block comment; a `-set`
  value `fine */` ended the comment and the rest compiled as code. The
  sequence is now split in the header.
- **`generate sql`: `contains`/`startswith`/`endswith` with `%`, `_` or
  `\` in the value matched the wrong rows.** The pattern escaped them
  with a backslash but declared no `ESCAPE`, and DuckDB has no default
  escape character; `contains '%'` matched a literal backslash. `ESCAPE
  '\'` is emitted and a backslash in the value is escaped too.
- **`generate sql`: DuckDB's CSV sniffer took an apostrophe as the quote
  character.** A cell `'; DROP TABLE t; --` merged two rows into one. The
  generated `read_csv` now pins `quote='"', escape='"'` and the
  delimiter; types are still inferred.
- **`generate sql`: a column name with a leading digit or non-ASCII
  letters was emitted bare** (`SELECT 1st` is the literal 1 aliased
  `st`). `quoteIdent` quotes anything that is not a plain identifier.

## [4.104.0] - 2026-09-22

### Added
- **`-arg VALUE`, the flag form of a positional argument, on every
  command** (autocli v4.18.0, DFC134 §5.2). A bare argument beginning with
  `-` or `+` is read as a flag, so a column called `-generate` switched
  `include` into code generation and a column called `-desc` could not be
  sorted by. `ssql include -arg name -arg -generate`, `ssql sort -arg
  -desc -desc`, `ssql from -arg -weird.csv` now work. Programs that build
  pipelines from data should write every positional this way: a flag's
  arguments are bound by count and never read as syntax. Advertised in
  `-spec-json` as `positionalFlag`.

- **`ssql run DOC`: run a pipeline document with no shell** (DFC134 §5.1).
  The document is the pipeline as argv, a JSON list of stages each a list
  of argument strings; a nested list in an argument's place is a nested
  pipeline whose output the stage reads as a file (the shell's `<(…)`,
  without the shell). Every stage is validated against the real command
  grammar (autocli v4.19.0 `Command.Check`) before any starts, so an
  invalid document fails whole with the stage named and a sink at the end
  never runs. `-check` validates only, `-print` renders the shell form,
  `-stdin` reads the document from stdin. Stages inherit the environment,
  so `SSQL_MODE=record ssql run doc.json | ssql generate go` works as
  from a typed pipeline. `serve -readonly` refuses `run`. Codelab §9.
- **`generate json`: the pipeline as a document for `ssql run`.** Emits
  one JSON stage per line from each fragment's own argv (`Op.Argv`, never
  parsed shell text); a process substitution becomes a nested pipeline.
  `run -print` is the other direction, and the round trip document → shell
  → `generate json` is byte-identical (pinned by `TestRunDocument`).
- **`-param NAME TYPE VALUE`: expression parameters** on `where` and
  `update` (DFC134 §5.3). NAME becomes a variable of the clause's
  `-if-expr` / `-set-expr` expressions; the value is data whatever it
  contains, so `-if-expr 'name == who' -param who string "$INPUT"` cannot
  be steered by `$INPUT` the way splicing it into the text can. TYPE is
  declared (`string`, `int`, `float`, `bool`, `time`), never inferred;
  scope is the clause; a name that is also a field, or a parameter no
  expression uses, is an error. In every lane: the interpreter binds the
  value; `generate go` lifts each parameter into a `-param-NAME` flag of
  the compiled program, so the binary is a prepared statement re-runnable
  with new values; `generate sql` renders a literal of the declared type.

### Fixed
- **A malformed CSV row ended the read silently.** A bare `"` in an
  unquoted field, or a row with the wrong number of fields, made
  `from csv` return the rows before it and exit 0. It is an error now, in
  exec and generated programs alike.
- **`generate sql` rendered a later `update` clause as unconditional.**
  `update -if a gt 1 -set x 2 - -set y 9` set `y` on every row; update is
  first-match-wins, so the else-clause applies only where no earlier
  clause matched. Each field's CASE now carries NOT(earlier clause) for an
  earlier clause that did not set that field.
- **`generate sql` read `from csv F -type COL time` as two files** (`-type`
  takes two arguments; the translator's table said one).
- **Record codegen for `from csv -type COL time` emitted `FieldTypeAuto`**
  (a second copy of the type-name table lacked `time`), so the column
  stayed text in that lane and time comparisons matched nothing. The copy
  is gone; it asks `ssql.ParseFieldType`.
- **Typed codegen's CSV reader accepted only RFC 3339 times**, so `-type
  COL time` over a date-only column failed in typed mode and read
  everywhere else. It now accepts the forms `ssql.ParseTime` does.
- **A value spelled like a root flag printed a shell script.** `ssql where
  -if name eq -shell-init` (or `-field-keybinding`, …) emitted the bash
  integration script instead of filtering: `main` looked for those flags in
  every argument. Only the first argument can be one now.
- **`generate ssql` turned an ascending two-key sort into a descending
  `top`** when the second key was a column called `-desc` (`sort -arg name
  -arg -desc | limit 2` became `top 2 -field name`); since the optimiser
  runs ahead of `generate go`, every generated lane was wrong. The sort
  reader now understands `-arg`, and fuses only a single-key, single-clause
  descending sort (a multi-key `sort -desc a b | limit N` is no longer
  fused either: `top` cannot express the tie-break).
- **`generate sql` silently dropped a positional given with `-arg`** when
  it began with `-` or `+` (`include -arg name -arg -desc` produced `SELECT
  name`). Ordinary values through `-arg` translate as the bare form; names
  the translators cannot express are refused with an error.
- **Generation mode corrupted the recorded stage** of `exclude -arg
  -generate`: the `-generate` stripper removed the VALUE and left a dangling
  `-arg`. One shared `lib.StripGenerateFlag` now serves both the fragment's
  `Op` and its command string.

## [4.103.0] - 2026-09-20

### Added
- **Random differential testing** (`SSQL_FUZZ=<n>`, DFC133):
  `TestRandomDifferential` generates adversarial tables and valid random
  pipelines, runs the interpreter against DuckDB executing `generate
  sql`, and shrinks any disagreement to the smallest pipeline and table
  that still disagree. About 70 pipelines a second; 10,000 across five
  seeds agree. **Native fuzz targets** for the JSON line parsers, the CSV
  reader, `ParseTime`, the expression translators and the command
  splitter (`go test -fuzz`). Between them they found the defects above.
- Library: `ssql.ZeroPaddedNumber`; `ssql.CastValue`, `ssql.CastField`,
  `ssql.MustCast`, `*ssql.CastError`; `ssql.ReadJSONLFromReaderSkipInvalid`,
  `*ssql.LineError`, `ssql.MaxJSONLineBytes`. `ssql.ReadJSONLFromReader`
  now panics with a `*LineError` on a malformed line (it skipped it);
  `ssql.MustParseTime` panics with an error, not a string.
- **Two opt-in bug-finding gates** (`SSQL_SWEEP=1`, DFC133).
  `TestRowOrderSweep` reruns the equivalence corpus with the input rows
  reordered and adversarial rows appended, in CSV, JSONL and JSON-array
  form, and requires the same rows and the same header whichever row is
  first — no second implementation needed. `TestCrashSweep` drives every
  command and flag from `ssql -spec-json` with degenerate values and
  inputs and asserts no runtime error, no hang, well-formed output and
  that an unknown field is an error. Their first runs found the seven
  defects listed under Fixed.
- Library: `Record.HasValue(field)` (the field exists AND has a value),
  `MutableRecord.Null(field)`, `ssql.ParseJSONLineWithNulls`.
- **`resample` over a time column** (DFC128 D1, second unit). After `cast
  -type ts time` — or reading a header that says `time` — `resample -time
  ts …` works in every lane: time in, time out, on the same epoch grid and
  with the same values as the string and numeric forms (it used to fail
  with "unsupported type time.Time"). `-from`/`-to` take any form the
  shared time parser reads; a bound that is not a time, or a time column
  mixed with epochs, is an error. The typed template carries a
  `time.Time` field through its record shim.
- **`generate sql` translates `resample` over a time column.** String
  timestamps were, and are, refused in SQL; a `cast … time` upstream now
  gives the translator a TIMESTAMP, which it runs through the existing
  integer grid as epoch microseconds with the unit pinned and returns as
  a TIMESTAMP (`epoch_us` / `make_timestamp`). DuckDB only, like the rest
  of `resample`'s SQL.

### Changed — stricter about bad data

Three behaviours that quietly produced a wrong answer now stop the
pipeline and say why. Each has an explicit, non-silent way to be lenient.

- **`cast` of a value that is not of the target type is an error.**
  `cast -type score int` over `N/A` stored `0`, and `maybe` cast to bool
  stored `false` — the behaviour DFC124 removed from the CSV reader,
  because the information is gone before any later stage can see it. It
  now stops, in the interpreter and in generated programs alike, with one
  line: `cast: field "score" value "N/A" is not an int — fix the data, or
  use -invalid missing …`. **`cast -invalid missing`** keeps the row,
  leaves such values without a value (never a zero), and reports how many
  there were. `generate sql` renders it as `TRY_CAST` (DuckDB, DataFusion;
  refused for Postgres). Defined conversions still convert: `"2.9"` → int
  is 2, a bool is 1 or 0.
- **A line that is not JSON is an error.** Every JSON Lines reader — `from
  jsonl`, `from FILE.jsonl`, and every stage's stdin — used to SKIP a line
  it could not parse. That is what turned a bare `NaN` into vanished rows.
  It now stops with the line number and the start of the line. **`from
  jsonl FILE -skip-invalid`** (and `from json`) reads a file you know is
  dirty and reports how many lines it skipped. Also an error now: a bad
  element in a JSON array (was dropped), and a JSON array piped into a
  stage (`cat data.json | ssql where …` gave an EMPTY result, exit 0 — the
  message now names `from json`).
- **A JSON Lines record longer than 1 MB silently ended the read**, and
  every record after it was lost: nothing checked the scanner's error.
  The limit is 64 MB and crossing it is an error naming the line.
- **An aggregate over no values has no value.** A group in which a field
  is missing from every row used to give `""` for `-min`/`-max`/
  `-median`/`-first`/… and `0` for `-avg`. The `""` was a present string:
  a following `where -if m le 2` compared it and matched. The result
  field is now present without a value (SQL's NULL): sinks show an empty
  cell, and a condition on it is false. `-sum` of nothing is still 0 and
  `-count` still 0 — those are real answers — and `generate sql` renders
  `COALESCE(SUM(x), 0)` to agree. Library: `ssql.Avg` no longer returns
  `0.0` for an empty group. Aggregates also apply DFC124's definition of
  missing in full: an empty text cell is skipped by `-min`/`-max` and not
  counted by `-count-distinct`.
- **A CSV/TSV column of zero-padded numbers is text.** `02134` and `007`
  were typed int and read as 2134 and 7 — the zeros gone for good. A
  zero-padded number is an identifier; the column stays text in every
  lane (record reader, typed sampler, SQL sampler), as DuckDB's sniffer
  does. `0`, `0.5` and `-0.25` are still numbers; `from csv F -type zip
  int` overrides.

### Fixed
- **Generated `join FILE.jsonl` silently truncated a large side file.**
  Record-mode generated code opened the side file and deferred its close
  inside the function that returned the lazy reader, so the file was
  closed before it was read. A small file was already buffered and
  appeared to work; a 450 KB side file joined **214 of 20,000 rows**,
  exit 0, because the read error was ignored. Present in v4.102.0 and
  earlier; the interpreter was never affected. Found the moment the
  readers stopped ignoring read errors. New `ssql.CloseWhenDone`.
- **A bad time in a generated program printed a Go stack trace**:
  `MustParseTime` panicked with a string, and generated programs turn a
  panic into an `Error:` line only when it is an error. Every cast failure
  is a `*CastError` now.
- `cast` is one conversion in every lane (`ssql.CastField`). Generated
  record code used to carry its own sixty-line copy of the rules per
  field, which is how it drifted. `generate sql` truncates a fraction
  when casting to int, as ssql does (`2.9` → 2); SQL's `CAST` rounds.
- **Rows vanished when an expression produced NaN or infinity.** `update
  -set-expr z '0.0/0.0'` wrote the bare word `NaN`, which is not JSON;
  the next stage skipped the unparseable line and the whole row was gone,
  exit 0. JSON has no NaN or Infinity: they are written as `null` (no
  value) and the row survives. Negative zero is written as `0`.
- **`update -set zip 02134` on a text column** stored `"2134"` in the
  interpreter and the NUMBER 2134 in generated record code. A literal
  written into a text column is the token as typed.
- **`generate sql` typed literals by their spelling.** `where -if code eq
  12` on a text column rendered `code = 12` and DuckDB refused to cast
  the column; `update -set code 12` mixed VARCHAR and INTEGER in a CASE.
  The translator now knows each source column's kind and renders the
  literal for the column it meets. `update`'s SQL negation also follows
  ssql's rule (`NOT COALESCE((…), FALSE)`), as `where`'s already did.
- **`cast` of an empty text cell** gave `0` / `false`; it stays missing.
- The two JSON line parsers disagreed on a duplicate key whose later
  value is null (`{"a":true,"a":null}`); last value wins in both.
- **`join` silently matched nothing when the key was an integer column
  on one side and a float column on the other** — which happens as soon
  as one file has a single `2.5` in the key column, because the reader
  types the whole column float. The hash key printed both sides alike,
  then the confirming comparison used the raw values, where an integer 3
  and a float 3 are unequal: every row vanished, exit 0. Numbers now
  compare as numbers (and a number never equals text). Typed mode, which
  refused such a join, widens a numeric key instead. Found by the new
  row-order sweep (DFC133).
- **A CSV/TSV header's column type depended on the first row**: an empty
  cell in row one wrote that column's type as `string` although the
  reader had typed it float. `from` reads on until every column has shown
  a value (one record for clean data, as before).
- **`from json` arrays coerced each column to the type of its first
  value**, so a column holding `12` and `"12"` came out all numbers or
  all strings depending on element order, and filters kept or lost rows
  accordingly. Each value keeps its own type, exactly as `from jsonl`.
- **`sample N` and `limit -last N` panicked for an absurd N**
  (`makeslice: cap out of range`).
- **Unknown field names were accepted** by every `window` function's
  input field, `exclude`, `rename -as`, `fill -default` (which silently
  added a column) and `fft`/`spectrogram -field` (an unknown field read
  as a signal of zeros). All are errors now, naming the available fields.
- **A NULL in a later row of a JSON array's integer column became `0`.**
  `from json` typed each column from the first element and fell through
  to a zero for a value it could not convert — so `{"n":null}` read as
  `n = 0`, matched `n ge 0`, and was added into sums. NULL is now NULL in
  a column of any type, and a null never locks or takes a column's type
  (a column NULL in the first element used to be locked as a string).
- **`where` on a column whose first row is NULL failed** with the
  self-contradicting `unknown field(s): score (available: id, score)`.
  Validation looked for a VALUE in the first record; it now asks the
  record's schema. The same fix closes the long-standing report of
  `update -if … -set nick X | where -if nick …` failing that way. A field
  that really is unknown is still an error.
- **A column that is NULL in every record lost its name.** JSON nulls are
  now kept on the wire-format path as valueless fields (a nil slot: `Get`
  reports it absent, the writers skip it), so the header and every sink
  keep the column, typed `string` like an all-empty CSV column. A
  nullable column that is NULL throughout the schema sample and gets a
  value later is simply in the header, instead of a late-field error.
  Rows that differ only in which values are null now share one Schema.
- **Generated Go matched rows that have no value.** A condition on an
  absent value is false for every operator — the interpreted `where` and
  `update -if` have always worked that way, and so does SQL. Record-mode
  generated code compared a default zero instead, so `-if n ge 0` and
  `-if n ne 5` matched (and `update -if` updated) rows with an empty `n`.
  Both emitters now guard with the new `Record.HasValue`.
- **`generate sql` dropped rows under a negated condition on a NULL.**
  `where +if n ge 0` keeps a row with no `n` in ssql (the condition is
  false, so its negation is true); SQL's `NOT (n >= 0)` is NULL there.
  Negations (`+if`, `-not`, `-invert`) now render as
  `NOT COALESCE((…), FALSE)`.
- `generate sql`'s linear interpolation for `resample` multiplied before
  dividing where the Go implementation divides first — the same real
  number, a different float64 in the last place (`166.66666666666669` vs
  `…66`). The SQL now uses the Go association, for numeric epochs too.
  Found by the new `resample_time_linear` equivalence case.

## [4.102.0] - 2026-09-19

### Added
- **`time` is a wire type** (DFC128 D1). `ssql cast -type ts time` makes
  a column a time in every lane; the `_schema` header carries `"time"`,
  so the next stage — another process — reads it back as a time, not a
  string. On a time column `where -if ts ge 2026-02-01` compares
  instants, `sort` is chronological whatever form each row was written
  in, `bucket(ts, "1h")` returns a time, and expressions get the time's
  methods (`ts.Year()`, `ts.Sub(other)`). Also `from csv FILE -type ts
  time`. It travels as RFC 3339 and renders that way in every sink. A
  value that is not a time, or a `where` operand that is not one, **stops
  the pipeline** with a message naming it. `timestamp`, `datetime` and
  `date` are aliases: one type, a bare date being midnight UTC.
  Readers do not auto-detect times; the type is explicit, like every
  other cast.
- **ssql's own `date()`**, replacing expr-lang's. It reads every form
  `cast` and `GetOr[time.Time]` read — so Postgres's zoneless JSON
  timestamp (`2026-01-02T10:30:00`) and CSV `timestamptz`
  (`2026-01-01 23:30:00+00`), which the old one rejected, now parse —
  and keeps `date(str, layout[, zone])`. It is bound at compile time, so
  a column named `date` still works: `date(date)`.
- Library: `ssql.ParseTime`, `ssql.MustParseTime`, `ssql.FieldTypeTime`,
  `ssql.ExprDate()`, `ssql.ExprCompiledFunctions`.
- `generate sql`: `cast … time` is `CAST(… AS TIMESTAMP)`, and `bucket()`
  over such a column is the engine's bucketing pinned to the Unix epoch
  (`time_bucket`; `date_bin` on Postgres and DataFusion) so it lands on
  the same grid as every other lane.
- **Interchange gates** (DFC128 D6): `TestDuckDBInterchange` (runs when
  `duckdb` is installed) and `TestPostgresInterchange`
  (`SSQL_TEST_PG_HOST`) execute every claim the codelab makes about
  moving data to and from the two engines — `COPY … TO` in both JSON
  shapes, `duckdb -json` on a pipe, `row_to_json`, `json_agg`, `\copy`
  CSV both ways, `to jsonl`/`to json` into `read_json_auto` and into a
  `jsonb` column — with a NULL in the first row, both Postgres timestamp
  types and a whole-number float, asserting row counts, exact field
  sets, column order and that a `time` column arrives as a TIMESTAMP.
- Typed mode: `cast` to and from `time.Time`; `where` gained all six
  comparisons on a time field (it had `eq`/`ne` only, against a literal
  that silently became the zero time when it did not parse — the operand
  is now validated at generation time); `sort` accepts a time field.

### Changed
- Codelab §2 gains **"Coming back the other way"**: reading DuckDB's
  `COPY … TO` (one object per line, or `ARRAY true`) and `duckdb -json`,
  and Postgres's `row_to_json` and `\copy … TO STDOUT CSV HEADER`, plus
  loading ssql output into Postgres — with what happens to NULLs, dates
  and column order (DFC128 D5).

### Fixed
- **A time stored by generated code became unreadable text.** Record-mode
  `update -set-expr t 'now()'` (or `date(…)`) stored Go's `Time.String()`
  form where the interpreted pipeline stored a time; `GetOr(r, f, "")` of
  a time, the TSV writer, and the table/markdown/JSON sinks printed the
  same debug form. All render RFC 3339 now. Found by the new time
  equivalence cases.
- **CSV on a pipe, and TSV always, came out with columns in alphabetical
  order.** `psql -c "\copy … TO STDOUT CSV HEADER" | ssql from csv -`
  turned `id,note,amount` into `amount,id,note`: the reader's schema is
  name-sorted and only the CSV *file* path re-read the header for the
  order. The header row is now peeked without consuming the stream (it
  waits for the first newline only, so a live stream is not held), for
  CSV on stdin and over HTTP and for TSV from any source. Found while
  verifying the codelab's new Postgres and DuckDB return-trip commands
  (DFC128 D5), all of which were run as written.
- **A JSON column that was NULL in the first record was silently
  dropped from the output** (DFC128 F1/D3). A JSON `null` is an absent
  field, `from json`/`from jsonl` inferred the `_schema` header from the
  first record alone, and the header is authoritative downstream — so
  `to csv`, `to table`, `to markdown` and `to json` lost the column and
  every value in it, which bites any SQL export with a nullable column.
  The header is now the union of the fields over the first 1000 records,
  in first-seen order, with int and float widening to float. A field that
  first appears after the sample **fails the pipeline** with a message
  naming the field, the record number and the remedy
  (`SSQL_SCHEMA_SAMPLE=N`; `1` restores first-record inference for live
  streams) instead of vanishing. Sources with their own header (CSV, TSV,
  Parquet) are untouched. Only the interpreted lane was affected —
  generated Go and the SQL lanes already kept the column; equivalence
  case `jsonl_null_in_first_record` now holds them together.
- **`generate go` and the interpreted pipeline disagreed on JSONL
  files**: `ssql.ReadJSONAuto` still injected `_line_number` on its JSONL
  branch (never on its array branch). It now reads JSONL through the
  wire-format reader — no synthetic field, `_schema` headers honoured —
  found by the new equivalence case on its first run.
- **A leading `_line_number` column on every headerless JSONL input.**
  Reading another tool's NDJSON — a DuckDB `COPY … TO 'f.jsonl'`, a psql
  `row_to_json` stream — through `from jsonl`, `from FILE.jsonl` or a
  bare stage on stdin grew a synthetic `_line_number` field, an artifact
  of the library's raw-JSON helpers that nothing in the CLI ever read.
  Headerless input now goes through the non-injecting reader, which
  shares one Schema across same-shaped records like the reader it
  replaced, and yields exactly its own fields (DFC128 D2). Of the
  library's helpers only `ReadJSONAuto`'s JSONL branch changed (above).
- **`fft`, `ifft`, `convolve`, `correlate` and `spectrogram` wrote no
  `_schema` header**, so the next stage read them as headerless JSONL —
  which is where users actually met `_line_number` (`fft … | to table`
  led with it, and the signal codelab described it as "the row counter
  every ssql stream carries"). They now write the header like every
  other command (DFC128 D4); the codelab's tables are corrected. The
  header also let `to chart` validate that codelab's cross-correlation
  example, which had been charting `-x lag` — a field full correlation
  never emits — onto a silently empty axis; it now uses `index` and
  explains lag = index − (N−1).
- **A time written into an existing string field was unreadable.**
  `update -set-expr ts 'date(ts)'` on a string column stored Go's
  `Time.String()` form (`2026-01-02 10:30:00 +0000 UTC`), which neither
  ssql, DuckDB nor Postgres parses back; it is now RFC 3339
  (`2026-01-02T10:30:00Z`), the same form a new field gets (DFC128 F3).

## [4.101.0] - 2026-09-17

### Added
- **`generate sql -dialect duckdb|postgres|datafusion`** (DFC132 §4). The
  same pipeline fragments render for three engines; `duckdb` is the
  default and its output is unchanged. The dialect changes only the
  spellings where the engines differ and refuses loudly ("has no postgres
  translation") what an engine cannot do:
  - **Sources.** DuckDB and DataFusion read `FROM 'file.csv'`. Postgres
    cannot read a file in a query, so each source becomes a table named
    after the file and the header carries a `CREATE TABLE … ; \copy …`
    prologue (column types inferred from a 1000-row sample: BIGINT,
    DOUBLE PRECISION, BOOLEAN, DATE for ISO dates, else TEXT). Multi-file
    sources become `UNION ALL`; `from lines` and `from -last` stay DuckDB-only.
  - **Aggregates.** `-first/-last/-any/-arg-max/-arg-min/-mode/-median/
    -percentile/-string-agg/-collect` take the engine's form
    (`(array_agg(x ORDER BY y DESC))[1]`, `mode() WITHIN GROUP`,
    `percentile_cont(p) WITHIN GROUP`, `array_agg`, `first_value(x ORDER
    BY y)` on DataFusion, …); DataFusion has no `mode`; Postgres has no
    ordered-set or DISTINCT aggregates over a window frame.
  - **`SELECT *` rewrites** (`exclude`, `rename`, `cast`, `update`,
    `fill`) use DuckDB's `* EXCLUDE/RENAME/REPLACE` where the engine has
    them and an explicit column list otherwise (Postgres always,
    DataFusion for `rename`) — possible while the translator knows the
    source's columns, refused otherwise.
  - Also per dialect: regex (`~`, `regexp_like`), `USING SAMPLE` →
    `ORDER BY random() LIMIT N` / `WHERE random() < p`, `UNPIVOT` →
    aliased `UNION ALL` with NULLs dropped, subquery aliases (Postgres
    requires them), all identifiers quoted (Postgres and DataFusion fold
    unquoted names to lower case), expr-lang `/` cast to a float division
    (Postgres and DataFusion truncate integers), `contains`/`endsWith`
    without the DuckDB functions on Postgres. `describe`, `extract` and
    `resample` remain DuckDB-only.
  - **`-run`** picks the engine's CLI: `duckdb`, `psql` (loads the
    sources into TEMP tables first; honours `PGHOST`/`PGDATABASE`/…) or
    `datafusion-cli`.
  - **Two more oracle lanes in `TestPipelineEquivalence`**, opt-in like
    the SSH rig: `SSQL_DATAFUSION_PYTHON=/path/to/python` (a Python with
    the `datafusion` package) and `SSQL_TEST_PG_HOST=ssql-node1` (psql
    over ssh, fixtures fed through `\copy … FROM STDIN` into TEMP
    tables, rows back as `row_to_json`). 107 of the 119 cases agree
    byte-for-byte across DuckDB, Postgres and DataFusion; the rest are
    by-design refusals (logged as lane skips) or documented engine
    differences (Postgres's unstable sort makes arrival-order
    `first`/`string_agg` and tie order undefined; its `mode()` breaks
    ties by value). First run of the lanes found and fixed: integer
    division, NULLs surviving the portable unpivot, DataFusion's
    `.tsv`/`.jsonl` extensions, and TEXT dates under an INTERVAL RANGE
    frame.

### Changed
- `generate sql` parenthesises each null-safe join comparison in the
  `-rollup`/`-cube` emulation, `(a IS NOT DISTINCT FROM b) AND …`:
  DataFusion parses the bare form as `a IS NOT DISTINCT FROM (b AND c)`
  and rejects it; DuckDB and Postgres accept both. With that one change
  the generated SQL runs on DataFusion 54 for six of eight sampled
  pipelines, identical to DuckDB, and the README cube in 0.16–0.20 s
  there (DFC132 records the "should ssql generate Rust?" decision: no —
  DataFusion via `generate sql` is the Rust-ecosystem answer).

### Fixed
- **`to table -max-width 0` (and 1, 2, or any negative) panicked** with
  "slice bounds out of range" after printing the header — the truncation
  sliced `width−3` for the ellipsis. Now `0` means **no truncation** (every
  value in full), a positive cap must be at least 3 and anything else is a
  validated error at the flag; the record-mode renderers share one
  `truncateCell` rule with the typed table writer (which already handled
  0), so exec, record and typed lanes agree. Review question from a
  codelab reader.

## [4.100.0] - 2026-09-16

### Added
- **`window -cume-dist R`, `-nth-value F N R`, `-lag-default F N DEFAULT R`,
  `-lead-default F N DEFAULT R`, `-count-field F R`** (DFC130 unit 1) —
  the rest of SQL's ranking and offset families: CUME_DIST (fraction of
  the partition with an order value ≤ this row's, ties together),
  NTH_VALUE over the frame (absent until the frame holds n rows),
  LAG/LEAD with SQL's third argument (a typed literal: `0` is a number,
  `none` a string), and COUNT(field), the non-null count where `-count`
  is COUNT(*). Exec, record codegen, `generate sql` (`CUME_DIST()`,
  `NTH_VALUE(f, n)`, `LAG(f, n, default)`, `COUNT(f)`), and the
  `-presorted` streaming path for all but CUME_DIST (which needs the
  partition size, like NTILE and PERCENT_RANK — refused with the reason).
  Library: `ssql.WCumeDist`, `WNthValue`, `WLagDefault`, `WLeadDefault`,
  `WCountField`.

- **Every aggregate is a window function** (DFC130 unit 2): `window
  -stddev F R`, `-variance F R`, `-median F R`, `-percentile F P R`,
  `-count-distinct F R`, `-string-agg F SEP R`, `-mode F R`, `-arg-max F
  BY R`, `-arg-min F BY R` — the group-by aggregate registry applied over
  the frame, so a rolling stddev, a rolling distinct count or a rolling
  string-agg use the same code as the group-by flags. Exec, record
  codegen (the library renders its own constructor,
  `ssql.WAggregate(ssql.WAggSpec{…})`) and `generate sql`
  (`stddev_samp(f) OVER …`, `quantile_cont`, `count(DISTINCT f)`,
  `string_agg`, `mode`, `arg_max`). Sample stddev/variance of a one-row
  frame are absent — SQL's NULL. Materialised path only: `-presorted`
  refuses these with the reason (the aggregates have no Remove yet).

- **RANGE frames** (DFC130 unit 3): `window -range-preceding V` /
  `-range-following V` select the rows whose single `-order` value lies
  within V of the current row's — a number for a numeric field
  (`-order salary -range-preceding 10000`), a duration for a time field
  (`-order ts -range-preceding 5m`; `d` for days is accepted), or
  `unbounded`. Peers (equal order values) are always in the frame, as in
  SQL's `RANGE … CURRENT ROW`; `-range-preceding 0` is "this row and its
  peers". Every window function works over a RANGE frame (it resolves per
  row to an exact ROWS frame). Exec, record codegen and `generate sql`
  (`RANGE BETWEEN 10000 PRECEDING AND CURRENT ROW`, `INTERVAL '300
  seconds' PRECEDING`). Loud: two order fields, mixing with
  `-preceding`/`-following`, a duration on a numeric field or a number on
  a time field, a text order field. Not streamable yet (`-presorted`
  refuses). `ssql.WindowFrame` gained `Range`, `RangeTime`,
  `RangePreceding`, `RangeFollowing`.
- The library's time conversion (`GetOr(r, f, time.Time{})`, `date()`
  consumers such as `resample` and RANGE frames) now accepts a plain
  `YYYY-MM-DD` date as midnight UTC — the form DuckDB and Postgres DATE
  exports and CSV date columns use.

- **A typed lane for `window`** (DFC130 unit 4): `generate go` now emits
  one `typed.Window` call over the row struct — partition key, order
  comparator, RANGE key and per-function field closures generated from the
  typed schema, and an output struct of the input's fields plus one per
  result (ranks and counts `int64`, percentages and sums `float64`,
  first/last/min/max the field's type, LAG/LEAD/NTH_VALUE nullable
  pointers unless a default is given). The typed runtime
  (`typed/window.go`) mirrors `ssql.Window`'s arithmetic — partitions in
  first-seen order, ROWS and RANGE frames, every ranking, offset and
  native aggregate function — and the twenty-one window equivalence cases
  are its gate. Until now a typed pipeline paid the typed→Record boundary
  at every window stage. Shapes that stay on the record path, each with
  its reason under `-explain`: registry aggregates over a frame, a RANGE
  frame over a text order column, a LAG/LEAD default of another type, a
  nullable partition or order field, a result that overwrites an input
  field.

### Changed
- `window -sum` / `-avg` (materialised and streaming) use the same
  compensated summation as group-by (DFC129).

### Fixed
- **`generate go` lost NTILE's argument**: every generated program called
  `ssql.WNtile(0)`, so `window -ntile 4 q` put every row in tile 1 under
  record and typed codegen while exec and SQL were right. The CLI was
  formatting the unexported function struct with `%v` and parsing the
  text back; the library now renders its own constructor call
  (`ssql.WindowFuncCode`) and reports its source field and result type
  (`WindowFuncField`, `WindowFuncResultKind`) — DFC115. Found by the
  DFC130 unit-0 gate.
- **`generate sql` for `window` left the default frame implicit**, so
  DuckDB applied SQL's RANGE default and included the current row's
  PEERS: a running sum or LAST_VALUE over tied order values differed from
  ssql's documented ROWS frame. The frame is now always rendered.
- **`generate sql` for `window` did not recognise `+`** as the clause
  separator (only a bare `-`), so a two-clause window collapsed into one
  and the second clause's `-desc` re-sorted the first. `+desc` (autocli's
  negated bool) is honoured too.

### Internal
- `window` now has twenty-one cases in the N-way equivalence gate (it had none):
  ranking, offset, running and moving aggregates, unbounded frame, the
  default frame with ties, two clauses, global ranking with ties, and the
  `-presorted` streaming path (DFC130 unit 0).

## [4.99.0] - 2026-09-15

### Added
- **`group-by -first F R`, `-last F R`, `-any F R`, `-count-distinct F R`,
  `-string-agg F SEP R`** (DFC129 phase 1) — the standard aggregates
  people type from memory, in every lane: exec, record and typed codegen
  (mergeable accumulators, so the parallel group-by stays parallel;
  first/last rely on the shard-ordered merge, so on a file they equal
  file order), and `generate sql` (`first`, `last`, `any_value`,
  `COUNT(DISTINCT f)`, `string_agg(f, 'sep')`). first/last/any keep the
  field's type; count-distinct is an `int`; string-agg formats non-string
  values the same way in every lane (`ssql.AggValueString`). Under
  `-rollup`/`-cube` the order-sensitive four take the record path so
  parent levels are joined in row order, as exec does. Library:
  `ssql.FirstOf`, `LastOf`, `CountDistinct`, `StringAgg`.

- **`group-by -median F R`, `-percentile F P R`, `-stddev F R`, `-variance
  F R`, `-mode F R`** (DFC129 phase 2), every lane. median/percentile are
  the continuous quantile (DuckDB `median` / `quantile_cont`, Postgres
  `percentile_cont`), one shared interpolation (`ssql.QuantileCont`);
  stddev/variance are the SAMPLE statistics (n−1) like every SQL
  engine's, computed with Welford's single pass (`ssql.Welford`, whose
  Merge the typed parallel lane uses — a parallel merge can differ from
  the serial pass in the last digit on arbitrary data, as `-avg` can);
  mode keeps the field's type and breaks ties by first arrival. P is
  validated once for every lane (`-percentile: P must be a number
  between 0 and 1`). All five stay on the typed rollup path under
  `-rollup`/`-cube`. Library: `ssql.Median`, `Percentile`, `StdDev`,
  `Variance`, `Mode`.

- **`group-by -arg-max FIELD BY R` and `-arg-min FIELD BY R`** (DFC129
  phase 3): the value of FIELD from the record where BY is largest or
  smallest — `-arg-max name salary top_earner` is "who earns the most".
  BY orders like `-min` (numbers, strings, times); the carried FIELD keeps
  its type; ties keep the first arrival, as DuckDB's `arg_max` does. Every
  lane, with BY validated (an unknown BY is loud in exec and typed) and
  counted as a read column by the optimiser's projection pruning; SQL
  emits `arg_max(field, by)`. Under `-rollup`/`-cube` it takes the record
  path like the other order-sensitive aggregates. Library: `ssql.ArgMax`,
  `ArgMin`.

### Changed
- **`-sum`, `-avg` and the Welford variance use compensated summation**
  (Neumaier's variant of Kahan; `ssql.CompensatedSum`) in every Go lane
  — exec, record codegen, and the typed lane for float columns (integer
  columns already sum exactly in int64). A long sum of floats is now
  accurate to about one unit in the last place instead of drifting;
  `1e16 + 1 − 1e16` is 1, where plain addition (and DuckDB's `SUM`) gives
  0. Not associative — a parallel merge can still differ from the serial
  pass in the last bit — but both are now within an ulp of the true sum.

### Fixed
- **The optimiser dropped a `sort` feeding `group-by -presorted`.**
  group-by is declared order-resetting, but `-presorted` groups
  contiguous runs and so consumes the order the sort provides; the
  dead-sort rule removed it and every codegen lane (and the optimised
  exec lane) then grouped row by row. Commands can now declare a
  flag-conditional order behaviour (`lib.DeclareOrderWhenFlag`); group-by
  declares `-presorted` as order-consuming, stamped on the fragment's Op
  and honoured by the Op-less argv fallback. Found by the DFC129 phase-1
  equivalence case `groupby_first_last_presorted_serial`.
- **`group-by -min` / `-max` on a string (or time) field** printed `0`
  for every group in exec and record codegen (`Min[float64]` coerced the
  string to its zero and said nothing), while the typed lane refused
  loudly and `generate sql` answered correctly. New library aggregates
  `ssql.MinOf` / `ssql.MaxOf` keep the field's type — numbers, strings,
  times — and fail loudly on unorderable or mixed kinds; the typed lane
  now accepts strings and times for min/max; the result's wire type is
  the field's own (`-min name` → `string`, `-min salary` → `int`).
  Equivalence case `groupby_min_max_string` pins all lanes (DFC129 §2).
- `group-by -collect` under `SSQL_MODE=typed` fell back to record codegen
  like every other unhandled shape instead of exiting with "drop
  -typed for now".
- `doc/ai-code-generation.md` showed `ssql.First("field")` /
  `ssql.Last("field")` without their required type parameter.

### Internal
- Built-in group-by aggregates are described once, in the `aggDefs`
  registry (`cmd/ssql/commands/group_by_specs.go`): flag decoding, the
  exec aggregator, the record-codegen call, the wire type, the SQL
  function and the flag arity the optimiser and schema walker use are
  all derived from it. Adding an aggregate used to touch nine files
  (DFC129 §6; phase 0 of the plan).

## [4.98.1] - 2026-09-14

### Fixed
- **`go install …@v4.98.0` failed** with `create zip: malformed file
  path "doc/codelab-data/select 1 as a, 'x' as b"`: a stray DuckDB
  database (a `duckdb` call had taken its SQL as a filename) was swept
  into 9ecffec by `git add doc/`. It was never embedded, so the 4.98.0
  binaries run correctly — but the Go module zip refuses the quote in
  the name, so `go install …@v4.98.0` fails, and so do `generate go
  -run` / `-build` and Alt-r from a 4.98.0 binary, which pin the module
  at the binary's version. Removed; a new
  root test, `TestModuleZipPaths`, runs every tracked path through
  `golang.org/x/mod/zip.CheckFiles` (the proxy's own rules) so a bad
  path fails the unit gate before a tag exists.

## [4.98.0] - 2026-09-14

### Added
- **Popups without tmux.** Outside tmux, an Alt-h / Alt-g / Alt-r answer
  longer than the terminal opens in `$PAGER` (less: `q` restores the
  line); short answers print inline as before. `SSQL_POPUP=inline` or
  `pager` overrides the choice. tmux is now the nicer experience rather
  than a requirement (DFC127 §3).

### Changed
- **`doc/tmux-for-ssql.md`** — a five-minute tmux page for codelab readers
  (review feedback): install and a named session, the `~/.tmux.conf`
  lines that make the wheel scroll and drag-select copy like a normal
  terminal (`mouse on`, `history-limit`, `set-clipboard`, plus
  `escape-time 10` so Alt-h/g/r register at once), the Shift-drag /
  `xclip` clipboard routes for terminals that ignore OSC 52, detach and
  reattach, windows and panes for `ssql serve`, and troubleshooting.
  Linked from the codelab for people who already use tmux.
- Codelab §2: for other tools, end with `to jsonl` (DuckDB `COPY … TO`
  / `read_json_auto` NDJSON, Postgres `row_to_json`) or `to json`
  (DuckDB `ARRAY true`, Postgres `json_agg`) so the `_schema` line is
  left out — with the header in, DuckDB reads one phantom row (review).
- DFC127: a Bubble Tea terminal UI is discussed and parked — the shell
  is the pipeline builder; a console TUI over SSH is a GopherCon-scale
  unit, revisited at planning.
- Codelab: tmux is no longer a setup step. Completion and help are
  introduced as working in a plain terminal (the pager fallback makes
  that true), with a one-line pointer to the tmux page for people who
  already use it.

### Fixed
- **Alt-h inside a quoted expression with spaces** (`-if-expr 'salary >
  1000 && bucket(ts, `) showed only the flag's help: the binding split
  the stage with bash's `read -ra`, which ignores quotes, so the cursor
  was never on the expression argument. A new `ssql -help-at-cursor
  BEFORE` protocol call finds the stage and the word under the cursor
  quote-aware, in one place.

## [4.97.0] - 2026-09-10

### Added
- **Alt-h shows the function under the cursor.** Inside an expression
  argument, with the cursor on a function name or inside its
  parentheses, the help popup shows that function's entry (signature,
  description, example) with a pointer to the full reference; elsewhere
  in the expression it shows the full reference as before. `ssql
  functions NAME` prints the same entry at the prompt. The detailed
  reference gained `bucket()`, which it had never listed.

### Changed
- Codelab: the chart is written beside the data instead of `/tmp`, with
  `xdg-open` / `open` as the way to view it and the reason — a snap
  browser's private `/tmp` cannot see files written there (review).
- **Signal-processing codelab, reader's pass** (the same treatment the CLI
  codelab got in review): it opens on the CPU and meets the GPU last —
  the two clone-and-build GPU recipes moved under Performance Tips with
  the reason a clone is needed there (the CUDA code is built from source;
  every other install route is CPU-only); a Setup section states the
  prerequisites (`ssql`, `python3` for the generated test signals, an
  empty directory, how to open the charts) and that the CLI codelab is
  assumed; the spectrogram "output formats" block no longer prints
  thousands of rows to the terminal; the autocorrelation tip no longer
  calls an FFT O(n²). The shipped runner takes `signal` as a name
  (`./codelab-run.sh signal`) and `scripts/codelab-mint.sh` runs both
  codelabs, with `-b BINARY` to exercise a pre-release build (DFC126).

### Fixed
- **Alt-r and Alt-g act on the `ssql` stages only.** Both bindings
  evaluated the whole line under `SSQL_MODE=typed`, so a trailing
  `| less` received code fragments (and, its stdout being a pipe, passed
  them on like `cat` — the pager was silently dropped), `| head -3`
  truncated the fragment stream, and `> out.txt` swallowed it. A new
  `ssql -split-pipeline LINE` protocol call divides the line, paren- and
  quote-aware, into prefix / ssql stages / suffix; Alt-r builds the
  program from the stages alone (`generate go -build`) and runs it inside
  the rest of the line as typed, Alt-g generates from the stages alone.
  ssql stages interrupted by another command are refused, naming it (a
  shell `tee` in the middle is pointed at `ssql tee FILE`, which compiles). The
  pipe splitter also learned that `||` and a `|` inside quotes are not
  stage boundaries (Ctrl-O and Alt-h use the same splitter).

## [4.96.0] - 2026-09-10

### Added
- **`where -not` and `where -invert`.** `-not` inside a clause negates the
  whole clause — `where -not -if dept eq Sales -if age gt 30` is NOT (Sales
  AND over 30) without the De Morgan rewrite into two clauses — and
  `-invert` negates the whole `where`, keeping the rows the filter would
  drop (grep's `-v`; the letter itself is the root `-verbose` alias).
  `update` takes `-not` on its clauses too. In every lane; a `-not` with
  nothing to negate is a parse-time error. Suggested by Ross from codelab
  review; the optimiser leaves negated `where` stages exactly as written.

### Fixed
- **Optimiser `where-merge` changed the meaning of `where A + B | where C`.**
  Concatenating the argument lists turned (A OR B) AND C into A OR (B AND
  C); on the codelab data that was 5 rows instead of 4 in every
  generated-Go lane. Consecutive `where` stages now merge only when both
  are a single clause.
- **`generate sql` lost the parentheses around a multi-clause `where`**
  when another `where` followed it — the same wrong result in DuckDB (the
  merge had masked it). An OR of clauses is now one parenthesised term.

### Changed
- Codelab: section 2 adds `-not` and `-invert` with runnable blocks and
  row counts; the reference line lists the full `where` grammar.
- Codelab: section 2 explains `where`'s clause grammar — `-if … -if …`
  within a clause is AND, `+` between clauses is OR, `+if` is NOT — with
  three runnable blocks and their row counts (review feedback).

## [4.95.0] - 2026-09-10

### Added
- **`update -set-bucket FIELD SOURCE WIDTH`** — the flag spelling of
  `-set-expr FIELD 'bucket(SOURCE, "WIDTH")'`: a new field holding the
  source timestamp snapped down to the width (`-set-bucket minute ts 1m`).
  Same implementation as the expression and `resample`; Tab completes
  the fields, a bad width fails at parse time, and it works in every lane.
  From codelab review ("bucket is very important").
- **`bucket()` translates to SQL** — a `CASE` that reads the epoch unit
  from the value's magnitude (s/ms/µs/ns, as the Go lanes do) and snaps
  with `%`; numeric epochs only. `generate sql` on the codelab's
  downsampling block now runs in DuckDB and agrees with the other lanes.

### Fixed
- `generate sql`: a bare `from FILE.csv` (or `.tsv`) now seeds column
  tracking from the header like `from csv FILE`, so `update -set-expr NEW …`
  emits an added column instead of `* REPLACE` of a column that does not
  exist ("Binder Error: Column … in REPLACE list not found").

### Changed
- Codelab: section 5's downsampling block uses `-set-bucket`, with the
  expression form named as the general case.
- Codelab: section 2 shows the JSON Lines that flow between stages (the
  `_schema` header and a record per line), says it is every pipeline's
  default output, and lists the readers by extension and the `to` sinks;
  the reference list gained `to markdown` (review feedback).
- Codelab: the first try-it line is `ssql <TAB><TAB>` — bash lists
  ambiguous completions on the second Tab — with the readline setting
  that lists on the first offered as an optional `~/.bashrc` line (first
  review comment).

### Added
- **`scripts/codelab-mint.sh` (`make codelab-mint`)** does the CLI codelab
  from scratch in a fresh Ubuntu 24.04 LXD container as a novice would —
  Setup verbatim from the doc, the interactive keys through a real pty,
  the shipped self-test runner, and the blocks it skips — against the
  published release (DFC126). Its first run found the v4.94.2 fix.

## [4.94.2] - 2026-09-08

### Fixed
- **`generate go -run` / `-build` work on a stock older Go.** The temp
  module's `go` line was the bare minor `go 1.23`; an older Go (Ubuntu
  24.04's 1.22) tries to download a toolchain literally named go1.23,
  which does not exist — "go: download go1.23 for linux/amd64: toolchain
  not available" on the codelab's first `generate go -run`. The line is
  now the full version of the toolchain ssql was built with, which for a
  `go install` user is the one already in their module cache. Found by
  doing the codelab from scratch in a fresh Ubuntu 24.04 container.

### Changed
- Codelab: Setup says the prebuilt binary covers everything but section 7,
  and section 7 says what its first run downloads and how long it takes;
  the SQL block is marked as needing DuckDB.

## [4.94.1] - 2026-09-08

### Fixed
- **`generate go -script` / `-pipeline` run their `ssql` stages with the
  running binary, not the first `ssql` on PATH.** On a host with a stale
  second ssql ahead on PATH, a shipped script's stages ran under the old
  version, the new assembler ignored their fragments, and the remote
  program failed with "undefined: records" while the `# require:` check
  had passed (it ran in the new binary). Found on the SSH rig after the
  v4.94.0 tag; the optimiser's re-execution already substituted the
  executable.

## [4.94.0] - 2026-09-08

### Fixed
- **Aggregation expressions can produce strings, bools and times; `max`/`min`
  order them.** `group-by -expr 'max(date)' latest` failed with "invalid
  argument for max (type string)" and a `-stream-expr` whose result was a
  string with "need a numeric result" — both as a Go panic trace. The
  aggregation environment's `max`/`min` now order numbers, strings and
  times over the group, `first`/`last` take the group's first or last
  value in arrival order, all four accept an expression (`max(price *
  qty)`), numeric results stay float64, and string, bool and time
  results are kept as is; a map- or list-valued result is still
  refused, with a message that says what is accepted. In every Go lane.
- **The CLI reports an internal panic as one `Error: …` line**, exit 1,
  instead of a goroutine dump — the rule generated programs already
  followed. `SSQL_DEBUG=1` keeps the trace.
- **A field named like an expr function (`date`, `len`, `type`, `max`, …)
  works as a field in expressions.** `where -if-expr 'date >= "2026-02-01"'`
  failed to compile ("mismatched types func(...) and string") because
  expr's checker resolved the bare name to the `date()` builtin. The rule
  is now *field when bare, function when called* — the rule generated Go
  already applied — in the interpreter, generated code, SQL and
  aggregation expressions; `date(date)` still calls the function. A
  missing field with such a name is still reported as unknown. Fields
  named like the ssql helpers (`has`, `getOr`, `bucket`, `sha*`, `md5`,
  `replaceRegex`) remain shadowed (documented).
- **Remote ssql is found wherever it was installed.** `from ssh`,
  `from catalog` shards and `merge -catalog` ran `/usr/bin/ssql` on the
  remote — the .deb's location, and nothing else's: a host where ssql
  came from `go install` (`~/go/bin`) or a tarball (`/usr/local/bin`)
  failed with a bare "bash: /usr/bin/ssql: No such file or directory".
  The remote command now starts with a prologue that picks the first
  executable among `/usr/bin/ssql`, `/usr/local/bin/ssql`,
  `$HOME/go/bin/ssql` and `$HOME/.local/bin/ssql` — a fixed list of
  absolute paths, so nothing depends on the remote shell's PATH — and,
  when none exists, prints one line naming the host, the paths tried
  and the remedies (exit 127). New `-remote-bin PATH` on `from ssh` and
  `from catalog` (absolute; validated) and an optional catalog `bin`
  column name the binary explicitly, per run or per host. Generated
  programs build the same command through `ssql.BuildRemoteCommand` /
  `ssql.RemoteScriptCommand`, so they resolve the same way.

## [4.93.0] - 2026-09-08

### Fixed
- **`from catalog` local shards run the ssql you have.** A catalog row
  with host `local` (or this machine's hostname) exec'd `/usr/bin/ssql`,
  the absolute path the SSH rows must use — so for anyone who installed
  with `go install`, every local shard failed with "bash: /usr/bin/ssql:
  No such file or directory". Local rows now run the current executable
  when it is ssql, or the ssql on PATH from inside a generated program.

### Changed
- **Codelab section 8 runs.** The catalog example is no longer skipped:
  `ssql codelab` now writes `shards.csv` over `orders.csv` split by month
  (two `local` shards), and the section shows the read, metadata pruning
  with `-if`, `-shard-field` origin tagging, and `--` pushdown against
  it. The reference line names `-shard-field` (the codelab said `-source`).

## [4.92.0] - 2026-09-07

### Changed
- **`limit` and `sample` dials: no value = pass-through, `0` = no records.**
  `ssql limit` (no N) and `ssql sample` (no N, no `-percent`) pass every
  record through and vanish from generated go/sql/ssql — the way to keep
  a preview stage in a pipeline and dial it off is to delete the number.
  `limit 0` is now SQL's LIMIT 0 (no records; useful for a header-only
  `to csv`) and `sample 0` keeps no rows (USING SAMPLE 0 ROWS), in every
  lane. Until now `limit 0` / `sample 0` were the pass-through dials,
  which collided with SQL and `head -n 0`. Pinned by the
  `limit_bare_passthrough` / `limit_zero_is_empty` / `sample_*`
  equivalence cases and `TestBareLimitSkipsGeneration`.
- **Typed readers reject empty cells in non-nullable fields.** An empty
  CSV/TSV cell in a typed `int64`/`float64`/`bool`/`time.Time` field is a
  fatal `*typed.ReadError` (`column "Age": "" is not int64`) instead of
  a silent zero value that disagreed with the record lane's absent
  field (DFC124 (a)). `string` fields keep `""`, pointer fields take
  `nil`, as before. Zero cost — the decoder already branched on the
  empty string. Remedies: a pointer field, `-type COL string`, or `fill`.

### Added
- **`ssql codelab` ships the codelab runner.** `codelab-run.sh` moved
  from `scripts/` to `doc/codelab-data/` and is written out with the
  data; run `./codelab-run.sh` there and every block of the tutorial
  executes against your installed `ssql` (fetching the codelab for that
  version) — an install self-test. Inside the repository it still builds
  from the checkout for `make doc-test` / `TestCodelabRuns`.

### Fixed
- **`resample` is quiet on ordinary input.** The codelab's six-row
  example printed three stderr notes: the epoch unit detected as
  seconds (the obvious reading of a 10-digit epoch — now noted only
  when ms/µs/ns is detected) and, per value field, one grid point
  clamped at the leading edge (inherent to an epoch-aligned grid,
  which starts before the first observation). The clamp note now fires
  only when a field's clamped points exceed that inherent edge, as one
  line naming each such field with its count (DFC121 amended).
- **Generated `join FILE` no longer crashes with a nil-pointer error when
  the right-hand file cannot be opened.** The assembler rewrote every
  right-source error block to `return nil`, handing the join a nil
  sequence; it now panics with the open error, which the generated
  main reports as `Error: opening nope.csv: … no such file` with exit 1.
  Right-hand `.jsonl` files are read schema-aware (a `_schema` header
  is not a record), matching union and merge.

## [4.91.0] - 2026-09-07

### Changed
- **Typed readers fail fast — no more silently wrong rows.** On a file
  whose column samples as int and later holds `1.5`, the typed CSV
  reader kept the row with the cell zeroed, the typed JSONL reader
  dropped the row, and every typed reader turned a missing file into an
  empty stream — all with exit status 0, while `ssql from csv` had
  errored since v4.88.0. `typed.ReadCSV`, `ReadCSVParallel`,
  `ReadDelim*` and `ReadJSONL*` now panic with a `*typed.ReadError`
  naming the reader, file, row (CSV/TSV) or line (JSONL), column and
  value; the `*Safe` readers yield it. Every fan-out consumer (`Serial`,
  `SerialCount`, `GroupByParallel`, the per-shard sinks, top-k,
  distinct, `Parallel`'s feeder) re-raises a shard's panic in the
  caller's goroutine, so a generated program prints `Error: …` and exits
  1 instead of dying with a goroutine trace. Decode errors now read
  `column "v": "1.5" is not int64` in both readers. Library callers who
  relied on the lenient behaviour should use the `*Safe` readers.
- **TSV columns are typed like CSV columns.** `ssql.ReadTSV*` typed each
  value on its own (a column could be int on one row and float on the
  next, and an empty cell was `""`); it now shares the CSV reader's
  sampled column typing, `*CellError` fail-fast contract and
  absent-empties rule (DFC124). New: `ReadTSVWithConfig`,
  `ReadTSVFromReaderWithConfig`, `DefaultTSVConfig`; `SampleTSVFile` and
  `TailTSVFile` take an optional `CSVConfig`.

### Added
- **`ssql codelab [DIR]`** writes the CLI codelab's sample data (embedded
  in the binary from `doc/codelab-data/`, 44 KB) into a directory, default
  `ssql-codelab`; existing files are never overwritten without `-force`.
  The tutorial's setup used to be "clone the repository" — gigabytes of
  history and baked artifacts for ten small files. `scripts/codelab-run.sh`
  now stages its throwaway copy through the same command, so the gate
  proves the setup step too (DFC125). The setup section also gained real
  install steps: the `apt-get` line, why any Go 1.21+ is enough (`go
  install` fetches the Go 1.26 toolchain itself — verified on a stock
  Ubuntu 24.04 Go 1.22), and the `$HOME/go/bin` PATH line that `go
  install` never mentions.
- **`-type FIELD TYPE` on `from tsv` and `from jsonl`** (and
  `-default-type` on `from tsv`), the remedy the reader error names.
  JSONL lines type themselves, so `-type` there is a strict per-record
  coercion (`ssql.CoerceFieldTypes`, new): int↔float when exact, strings
  parsed with the CSV cell rules, a fraction into int or a bool into a
  number is a `*CellError`. Typed codegen honours `-type` /
  `-default-type` for csv, tsv and jsonl (it refused them before, so the
  exec error's advice had no typed form); the struct field takes the
  named type. `-sample` and `-last` generated code now carry the
  overrides (they dropped them silently).

### Fixed
- **`union -file X.jsonl` / `merge X.jsonl` generated code compiled for
  the first time** with a regular (non-procsub) side file — union's
  template referenced a `ctx` that does not exist in generated programs,
  merge inlined the file read into a statement fragment the assembler
  treats as a filter expression. Both read the side file schema-aware
  now, so a tee'd file's `_schema` header is no longer a phantom record.
- Generated struct comments say where the types came from and how to
  override them; `TypeOverrides` render in sorted order (stable source).

## [4.90.0] - 2026-09-06

### Changed
- **`typed.ReadJSONLParallel` — JSONL reads across every core.** The
  CSV twin's shape (mmap, SIMD newline index, one shard per run of
  lines), a `_schema` header skipped, the positional decoder in each
  shard; `from jsonl` in typed mode emits dual templates so the planner
  keeps the Stream form when a downstream stage (where, join, group-by,
  per-shard sinks) accepts it. The 3M-row typed JSONL group-by: 0.21 s
  and 280 MB — two releases ago it was 14.8 s and 3.9 GB, and it is now
  faster than the same rows read as CSV (0.27 s). Rows within a shard
  keep file order; cross-shard order is the consumer's, as for CSV.
- **`typed.ReadJSONL` decodes positionally — 3.6× encoding/json.** The
  type is reflected over ONCE into a key → field plan built from the CSV
  reader's own field decoders; each line is then walked once and values
  written straight into the struct (`typed/jsonl_fast.go`). The 3M-row
  typed JSONL group-by drops from 4.25 s to 1.13 s (it was 14.8 s two
  releases ago); the micro-benchmark reads 157 MB/s against 44 MB/s with
  a third of the allocations. Types with slice, map or nested-struct
  fields fall back to encoding/json, and a differential test holds the
  two decoders to identical results on everything both accept. Two
  deliberate extensions, pinned: a string field accepts any JSON value
  as its raw text (exec stores nested values the same way), and an
  `ssql` tag names the key when there is no `json` tag, so a CSV-reader
  struct reads JSONL unchanged. An empty string is not a time (as in
  encoding/json; null is how a missing time is spelled).
- **`from jsonl FILE` has a typed form.** A typed compile of any JSONL
  pipeline used to fall back to record mode for the WHOLE program: a
  3M-row group-by took 14.8 s and 3.9 GB, four times slower than the
  interpreted pipeline it was meant to beat. The row struct is now
  inferred from the file (`lib.SampleJSONLSchema`: the `_schema` header
  when present, else a sample of lines — int64 → float64 → bool →
  string, nested values as JSON text) and read with `typed.ReadJSONL`,
  which now skips a leading `_schema` line: 4.25 s and 25 MB. Generated
  structs carry `json` tags beside `ssql` tags so one struct serves
  every reader and writer. JSON arrays keep the record path (noted under
  `-explain`). Still serial and reflection-based — the positional and
  parallel forms that would bring it to CSV speed (0.27 s) are the next
  steps (typed-codegen roadmap §9).

### Fixed

## [4.89.0] - 2026-09-05

### Changed
- **`generate go` optimises by default; `+O` turns it off.** The
  rewrites `generate ssql` prints (parquet column pruning, predicate
  pushdown, dead-sort elimination, sort+limit→top, …) now run before
  code is generated unless `+O` / `+optimise` is given. A compiled
  program is where speed matters most, and the flag nobody remembered
  cost 6× the time and 12× the memory on a parquet cube (1.73 s /
  8.6 GB unpruned → 0.27 s / 0.69 GB pruned; DuckDB on the generated
  SQL 0.95 s / 2.7 GB). The generated header records both the pipeline
  as typed and the one implemented, with the rules between them; a
  pipeline no rule improves takes a zero-cost fast path with
  byte-identical output to `+O`; the optimised re-execution names the
  running binary rather than `ssql` on PATH; the browser build skips
  the optimiser. Pinned by `optimise_default_test.go` and a scale-gate
  case (`generate-go-run-optimised`).
- **`group-by -rollup` / `-cube` reach every lane, and the typed lane
  is fast.** `generate sql` used to refuse them; it now renders exec's
  enrichment (one row per detail group, every grouping set's aggregates
  as prefixed columns — not SQL's subtotal rows) as one subquery per
  grouping set joined to the detail set with NULL-safe keys, so AVG,
  MIN and MAX are exact where a window rewrite would not be. Typed
  codegen no longer ejects to the record `ssql.Rollup` fallback: a
  parallel detail group-by carries the aggregator's mergeable state and
  the new `typed.RollupEnrich` merges detail groups into each set. On
  Ross's 14.6M-row parquet cube over three fields: record fallback
  36.7 s at 9.7 GB → native typed 1.7 s; DuckDB on the generated SQL
  0.95 s; outputs identical. `-collect` and expression aggregations
  keep the record fallback, named under `-explain`. The grouping sets
  and prefix rule are exported (`ssql.RollupGroupingSets`,
  `ssql.RollupFieldPrefix`) so the lanes share exec's definition; the
  cube and a three-field rollup are equivalence cases with DuckDB as
  oracle.

### Fixed

## [4.88.0] - 2026-09-05

### Changed
- **The CLI codelab is rewritten as a guided path, and it runs**
  ([DFC125](doc/research/dfc125_codelab_guided_path.md)). Nobody had
  ever done the old one — 113 blocks assuming ~30 data files with no
  setup section and inconsistent schemas; 74 of 106 blocks failed when
  finally executed. Now: a checked-in fixture world (`doc/codelab-data/`),
  a runner (`scripts/codelab-run.sh`, wired into `go test` as
  `TestCodelabRuns` and into `make doc-test`) that executes every bash
  block in a throwaway copy of the fixtures and fails on a non-zero exit
  or empty output (blocks that need a remote host or a key press are
  skipped ONLY by an explicit `# codelab: skip — reason` first line),
  and Ross's arc: confidence first — setup with `-shell-init` in tmux as
  the second step, look at a file, answer questions, save and share —
  then time series, speed, code generation (entered only through
  `generate go -run -pipeline`), and distributed data last. 39 blocks
  run, 6 skip with reasons, 0 fail; sabotage-verified (a renamed fixture
  column fails 10 blocks). The SSH-console runbook moved to
  `doc/cli-codelab-serve.md`.
- **Every codelab on the learning path runs, and stays run** (DFC125 §4;
  Ross: "make sure they're correct and keep it that way"). A recommended
  order — CLI codelab → Signal Processing (optional) → SSH console
  (optional) → Getting Started (Go `Record`) → Typed codelab → references
  — is written into `README.md`, `doc/README.md`, and each codelab's
  header. Two runners gate all four codelabs on `make doc-test` and in
  `TestCodelabRuns`: `scripts/codelab-run.sh [DOC]` (now parametrised)
  for the CLI docs, and the new `scripts/codelab-go-run.sh DOC` for the
  Go docs (programs `go run` in a throwaway module replacing ssql/v4
  with the checkout; fragments must parse; bash blocks run alongside).
  Running them found: the Getting Started Quick Demo did not compile;
  the signal guide used `-kernel moving-average`, passed custom kernels
  through `-kernel`, charted `convolved` where convolve emits
  `FIELD_convolved`, and set `SSQLGO=record` on one stage of a
  pipeline (all fixed; 34 blocks run, 13 skip with reasons); the typed
  codelab's `SSQL_MODE=typed ssql from …` example had the same
  one-stage env bug (now `generate go -mode typed -pipeline`). The
  advanced tutorial (11 of 13 programs pre-v4) is archived to
  `doc/archive/`; its group-by/join, windows, and infinite-stream
  content was ported, verified, and folded into Getting Started.
  Runner lessons: blocks run under `set -e -o pipefail` (a trailing
  `echo` had masked a failing pipeline through a sabotage), and exit
  141 from a SIGPIPE'd upstream stage is not a failure.
- **SSH operator console catches up and refuses source-less lines**
  (Ross: "the ssh server might need a little maintenance"). The
  console (`ssql serve DATA.csv`) has its own command list and had
  silently missed every command added this week; it now registers
  `describe`, `unpivot`, `fill`, `extract`, `resample`, `sample`, and
  the DSP transforms, and a drift test (`TestServeConsoleRegistration`)
  fails for any CLI command that is neither registered there nor
  excluded WITH a reason — a new command must be placed deliberately.
  A pipeline whose first stage is a transform (`where … | to table`, or
  a bare `to table`) used to run and print nothing — stage 0 reads an
  empty stdin by the shell's design — and now refuses with the fix
  spelled out: *pipeline has no source … start with from-loaded*. This
  rides on a new pre-execution hook in autocli (`shell.Options.Validate`,
  shell v0.5.0 / ssh v0.1.14); the shell stays host-agnostic.
- **The codelab gains an "SSH operator console" section** — the first
  written runbook for `ssql serve`'s SSH side (keys, connecting, the
  in-session grammar, `from-loaded`, built-ins).

### Fixed
- **CSV column types are inferred from a sample of rows, and a cell that
  does not fit is an error — never a silent zero** (DFC124 §3). The
  record reader typed each column from the FIRST row only: a file
  opening `0,0` made both columns int, and every later `.062789` was
  truncated to `0` with no error (the whole signal-processing codelab
  saw zeros; `N/A` in an int column became 0 the same way). Now the
  first 1000 rows (`CSVConfig.InferRows`, `DefaultInferRows`) decide
  each column's type — int → float → bool → string, the narrowest that
  fits — matching the typed lane's sampler and DuckDB's sniffer. A
  later mismatch is a `*ssql.CellError` naming row, column, value, and
  how the type was decided; `ssql from csv` exits 1 with the `-type`
  override in the message, generated programs report it as `Error:`
  and exit 1 (the assembled `main` recovers the readers' fail-fast
  panic), and the `*Safe` readers yield it. `-sample` types its rows
  together (each sampled line used to be typed alone); XLSX samples
  the same way. Int columns no longer truncate `1.5` to 1.
- **`where -if` compared an int field against a fractional operand as
  false.** `age gt 29.5` on an int column parsed the operand as an int,
  failed, and dropped every row — while `-if-expr`, the record/typed
  codegen, and SQL all compared numerically. Found by the new
  `int_first_row_floats_survive` equivalence case (four lanes right,
  exec wrong); pinned by `where_int_field_float_operand`.
- **A `_schema` header's float type is honoured for whole-number
  values.** JSON writes 2.0 as `2`, and the schema-aware JSONL reader
  handed the next stage `int64(2)` under a column declared float; the
  declared wire types now coerce at parse time
  (`ParseJSONLineWithSchemaTypes`).
- **`to chart` fails loudly on an unknown axis field.** A typo in `-x`,
  `-y`, `-z`, or `-color` produced an empty chart and exit 0; it now
  errors like every other command, naming the field and the available
  ones (`TestToChartUnknownFieldLoud`). Found because every convolution
  chart in the signal-processing guide had been silently empty.
- **`cast` was broken in plain exec** — it read stdin with the
  schema-unaware JSONL reader, so the `_schema` header became a record,
  validation failed with "unknown field … (available: _line_number,
  _schema)", and rows passed through UNCHANGED with a non-zero exit. It
  had only ever been exercised through codegen (the corpus), never in
  the exec lane; the codelab runner found it in its first hour. Now uses
  the schema-aware reader/writer and carries the new types downstream;
  pinned by a new equivalence case in every lane.
- `ssql.Limit`'s godoc example had been displaced by `TakeLast`'s (v4.85)
  — restored (the doc-test tier caught it; that tier is now part of the
  routine).
- `describe -help` said unrestricted output is in "first-seen order";
  it is sorted by name (the v4.86 contract).

## [4.87.0] - 2026-09-03

### Added
- **`from csv|tsv|jsonl FILE -last N` — the seek-based tail at the
  source** (Ross, after finding `from csv shuffled.csv | limit -last 10`
  reads all 14.6M rows). Seeks to the end and reads only the last N
  lines: 0.01s vs ~20s, identical rows and order (pinned against
  `| limit -last N` for csv and tsv at several N, plus the equivalence
  and DuckDB lanes). Types are inferred from the tail rows; URLs fall
  back to a full streaming read; stdin/multi-file/pushdown/`-sample`
  combinations refuse loudly. The optimiser rewrites `from … F | limit
  -last N` into the source form (`limit-last-to-source`, the tail twin
  of sort-limit-to-top). `generate sql`: ordered `read_csv(parallel=
  false)` + reversed LIMIT for a single CSV/TSV (correct, not fast),
  loud refusal otherwise. Scale-gated: the 3M-row tail must finish in
  1s (it takes 0.01s). Recorded principle: a flag belongs on `from` only
  when the SOURCE can do something the pipe stage cannot — which is why
  there is no `-limit` or `-skip`.

## [4.86.0] - 2026-09-03

### Changed
- **An empty CSV/TSV cell in a numeric or boolean column is now
  MISSING, not zero** ([DFC124](doc/research/dfc124_missing_values.md)).
  The record reader used to run a per-column fast parser whose error
  fallback returned the zero value, so `Bob,5,` read as `feb: 0` — a
  value the data does not contain — and `describe` reported `missing 0`
  with a mean pulled toward zero while DuckDB (NULL) told the truth.
  The record model has one representation of missing: the field is
  absent (JSON `null` already read that way). Empty numeric/bool cells
  are now absent (`GetOr` yields the default, JSON writes `null`,
  CSV/table write an empty cell, round-trips preserve the empties);
  empty text cells stay `""` and commands treat them as missing
  (`describe` did; `unpivot` now skips them too). Gated by a new
  empties fixture in the equivalence corpus against the DuckDB oracle;
  sabotage-verified. Known gap, recorded not hidden: the typed reader
  still writes zero values (its cases are skipped by name in the gate)
  — pointer inference for partially-empty columns is the next step.
  Also recorded: unparsable non-empty cells (`N/A` in an int column)
  still become 0 silently, and record CSV typing looks at the first
  row only — both follow-ups in DFC124 §3.

### Added
- **`ssql from lines` + `ssql extract` — text in, fields out** (DFC122
  Tier 1, the last unit; the grep→awk gap). `from lines` reads raw text
  as records (`line_number`, 1-based like sed/grep -n, and `line`;
  `.log`/`.txt` infer it; stdin works). `extract -field F -re REGEX`
  turns every `(?P<name>…)` group into a string field, replacing the
  source field (`-keep` retains it); a non-matching record is a LOUD
  error unless `-skip` drops it; a pattern with no named groups is
  refused. Every lane: exec, record codegen, a typed template
  (synthesized struct, regex compiled once; unnamed groups are made
  non-capturing so submatch indices line up; `typed.Line` +
  `typed.ReadLines` are the typed source), and `generate sql` — `from
  lines` as a single-column `read_csv` with `row_number()`, `extract`
  as DuckDB `regexp_extract` + `regexp_matches`, translated only with
  `-skip` (SQL cannot fail on a non-matching row). Declared
  order-transparent. Equivalence-pinned in all lanes incl. the DuckDB
  oracle on a log fixture with a genuinely non-matching line;
  sabotage-verified.
- **API: `ssql.ReadLines` numbers lines from 1** (was 0) — one
  convention with `from lines`, sed, awk, and grep -n. Unused outside
  its own test before this release.
- **`ssql fill` — carry values down, default the missing** (DFC122 Tier
  1, item 5; the last Tier-1 verb bar `extract`). `-down FIELD` carries
  the last non-missing value forward over gaps; `-default FIELD VALUE`
  gives missing values a constant typed by the field's schema type.
  Down runs before default (a leading gap takes the default). Missing
  is DFC124's one definition (absent/null/empty). Declared
  order-consuming (`-down` reads the previous record — the first verb
  where the parallel form would be semantically wrong, not merely
  unavailable), so a sort before it is live. Record-shaped by design
  (typed structs cannot hold a missing value); typed pipelines re-enter
  record mode via the planner boundary. `generate sql`: `COALESCE` and
  `LAST_VALUE(x IGNORE NULLS) OVER (ORDER BY …)` via `SELECT *
  REPLACE`, refusing loudly for `-down` without a preceding sort (the
  `limit -last` contract). Three equivalence pins incl. the DuckDB
  oracle; sabotage-verified (disabling the carry fails both the unit
  table and the duckdb lane).
- **`ssql unpivot` — wide to long, pivot's inverse** (DFC122 Tier 1,
  item 3; the SQL name — DuckDB/SQL Server/Oracle say UNPIVOT — not
  pandas' `melt`, which the help text points at). `-id` fields copy to
  every row, each `-value` field becomes a row with its name in `-col`
  (default `name`) and value in `-val` (default `value`); no `-value`
  folds every non-id column sorted by name; absent/null values produce
  no row (SQL UNPIVOT's default). Every lane: exec, record codegen, a
  typed template with a synthesized output struct when the folded
  fields share a Go type (all-numeric → float64; mixed types re-enter
  record mode via the planner boundary), and `generate sql` via
  DuckDB's native `UNPIVOT`. Declared order-transparent (row-local).
  An `-id` that collides with `-col`/`-val` refuses loudly — the corpus
  found the silent overwrite. Two equivalence pins incl. the duckdb
  oracle; sabotage-verified (dropping the last value field fails both
  the unit table and the duckdb lane — the Go lanes share one
  implementation, so only the independent oracle could see it).

## [4.85.0] - 2026-09-03

### Added
- **`SSQL_MODULE_DIR` for `generate go -run`/`-build`** — the generated
  program compiles against the released ssql module at the running
  binary's version, so a library function added since the last release
  is `undefined` there until it ships (Ross hit this with `describe`).
  Setting `SSQL_MODULE_DIR=/path/to/ssql` adds a `replace` directive to
  the local checkout — explicit, never inferred — and says so on
  stderr.
- **`ssql describe` — profile every field** (DFC122 Tier 1, item 2; the
  explorer's first command). One row per field: type (the most general
  kind seen), count, missing (absent/null/empty), exact distinct, and
  for numeric fields min/max/mean/median (median = middle value or mean
  of the two middles). Numeric stats are ABSENT on non-numeric fields,
  not zero. `describe FIELD…` restricts and orders; unrestricted output
  is sorted by field name — the only order identical across exec,
  generated code, and SQL (record iteration order differs between
  them, which the equivalence gate surfaced). Record-shaped by design
  (heterogeneous rows are the record model's home turf; typed
  pipelines re-enter record mode at this stage via the planner
  boundary, as pivot does). `generate sql` translates it — exact
  `count(DISTINCT)`, `median`, DuckDB type names mapped to ssql's —
  and refuses loudly when the translator doesn't know the source
  columns. The duckdb equivalence lane caught two bugs while building
  it (lane-dependent row order; a silently-dropped FIELDS list), and
  fails on sabotage of the type vocabulary. Bare `from x.csv` now
  seeds the SQL translator's column list too (only `from csv x.csv`
  did before).
- **`limit -last N` — the tail** (DFC122 Tier 1, item 1). The last N
  records in arrival order, kept under the SQL verb rather than a new
  `tail` command (ssql's data verbs are SQL-flavored; `limit` IS head;
  and "head"/"tail" already name the workspace's pipeline halves).
  A ring buffer of N records — O(N) memory on any input — in every
  lane: exec, record and typed codegen (`ssql.TakeLast` /
  `typed.TakeLast`, both barriers), and `generate sql`, which takes N
  under the REVERSED order then restores the original order — and
  refuses loudly when no sort precedes it, since SQL has no arrival
  order. `sort -desc x | limit -last N` is deliberately NOT rewritten
  to `top` (it is the N smallest, in descending order). Equivalence-
  pinned three ways incl. the duckdb oracle; sabotage-verified (an
  off-by-one in the ring failed both the unit table and the duckdb
  lane).

## [4.84.0] - 2026-09-03

### Changed
- **Generated programs run the pipeline in `run() error`** (DFC123
  slice 4) — `main()` parses flags, calls `run()`, and reports its
  error with exit 1; every fragment's `return fmt.Errorf(...)` is now
  legal as emitted in both record and typed programs. This replaces
  the assemblers' textual rewriting of error returns
  (`fixErrorHandling`, deleted) — the mechanism behind the v4.81.0
  typed-sink compile failure — and the nine `from` templates that had
  hard-coded the old stderr+exit idiom now emit idiomatic error
  returns. Generated output is more readable and standard Go.
- **Order behavior is declared by each command** — where/include/
  exclude/rename/cast/update declare themselves order-transparent
  and sort/top/group-by/resample order-resetting via
  `lib.DeclareOrder` in their Register functions, stamped onto the
  fragment `Op`; the dead-sort rule reads the command's own
  declaration (the by-kind table survives only as the fallback for
  fragments from older ssql). Anything undeclared conservatively
  consumes order. Sabotage-verified: a command falsely declaring
  itself transparent fails the liveness equivalence pin.

### Fixed
- **Builder-chain source formatting restored** — a `gofmt -w` during
  the v4.83.0 bindings work flattened the hierarchical autocli
  builder-chain indentation and stripped the blank lines between flag
  blocks in 28 command files (the convention is gofmt-incompatible
  by design). Restored via 3-way merge, verified gofmt-equal to the
  flattened versions (no semantic change). Source-only; no runtime
  effect.

### Added
- **Dead-sort elimination in the optimiser (DFC123 §7)** — a sort
  whose order is reset (by a later sort, top, group-by, or resample)
  before anything order-sensitive sees the rows is removed by
  `generate ssql` / `-optimise` / the workspace's optimize preview:
  `sort a | where … | sort b` drops `sort a`. Order-consuming stages
  (limit, window, tee, sinks — and conservatively anything
  unclassified) keep the sort: `sort a | limit 5 | sort b` is
  untouched, since limit selects WHICH rows by position. Faithful
  because ssql sort is documented-unstable (tie order unspecified
  either way — now a pinned decision). The common cleanup for
  workspace pipelines that accumulate sorts from grid clicks.
  Equivalence-pinned in both directions and sabotage-verified —
  including a second liveness pin added when the first sabotage
  slipped past rule-composition masking.

## [4.83.0] - 2026-09-03

### Fixed
- **`generate sql` reads the stage's own argv (DFC123 slice 3)** —
  the SQL translator's dispatch (and its join func-body sites) now
  consumes the fragment's structured Op instead of re-tokenizing the
  shell-quoted Command string, killing the same embedded-quote
  mangling there (`where -if name eq O'Brien` now yields
  `WHERE name = 'O''Brien'`, verified against DuckDB). resample
  additionally records its full semantic config on the Op
  (every-ns, values, fill, unit — defaults applied by the command
  itself), and the translator prefers that over re-implementing the
  flag grammar; one shared lowering produces byte-identical SQL from
  either path, and poisoning the stamped config fails the duckdb
  equivalence lane (sabotage-verified).
- **`generate ssql` no longer mangles values with embedded quotes** —
  the optimiser re-tokenized the shell-quoted Command string with a
  parser that cannot represent an embedded single quote, so
  `where -if name eq O'Brien` came back as `"OBrien"`: a silently
  different pipeline. Fragments now carry a structured `Op`
  descriptor (Kind + the stage's own argv, stamped at emission —
  DFC123 slice 2) and the optimiser consumes it directly; the
  Command-string parse survives only as the fallback for fragments
  from older ssql (SSH version skew degrades to old behavior, never
  a wrong parse). Sabotage-verified: forcing the fallback reproduces
  the mangling.

### Changed
- **Variable bindings are assembler-owned (DFC123 slice 1)** — the
  code assemblers now run a binding-resolution pass
  (`lib.ResolveBindings`) that assigns unique variable names across
  the fragment chain, rewriting code Go-token-aware (strings,
  comments, and selector fields untouched). The 28 per-command
  `uniqueVarName` call sites are deleted; commands emit their
  readable base names and collisions are structurally impossible at
  assembly. Generated output is unchanged for collision-free
  pipelines; colliding pipelines get the same `name2` disambiguation
  as before. Sabotage-verified against the v4.50.1 collision bug.

## [4.82.0] - 2026-09-02

### Added
- **`-pipeline '...'` on every generate command** — one-shot codegen
  with the pipeline as a single quoted string, replacing the
  `ssqlgen` shell helper (which needed a bashrc install and, Ross
  found, wasn't earning its keep): `ssql generate go -run -pipeline
  'ssql from x.csv | ssql to table'`. `generate go` honors `-mode`
  (default typed) and is mutually exclusive with `-script`;
  `generate sql`/`generate ssql` run the string in record mode. The
  string gets `-script`'s preprocessing, so `# comments` and
  leading-`|` continuations work.

### Removed
- **`ssql -shell-helpers` and the `ssqlgen` bash function** — "they
  are no help :-)" (Ross). `-pipeline` (above) is the replacement and
  needs no bashrc install. `-shell-init` no longer emits it; the
  keybinding integrations are untouched.

### Fixed
- **Record-only sinks compile in typed/parallel mode again** (found
  by Ross: `generate go -mode typed` on a pipeline ending in
  `to chart` died with "too many return values") — the typed
  assembler emitted final fragments verbatim, so a record sink's
  `return fmt.Errorf(...)` landed in `func main()`, which has no
  error return. Final and init fragments now go through the same
  fixErrorHandling rewrite the record assembler uses (stderr +
  os.Exit(1)), with the `os` import added on demand, and
  fixErrorHandling now rewrites EVERY occurrence, not just the
  first. Corpus case `record_sink_in_typed_pipeline_chart` pins all
  three modes (sabotage-verified: reverting the fix fails typed).

## [4.81.0] - 2026-09-01

### Added
- **`generate sql` translates `resample` (closing DFC121 resolution
  #4)** — the DuckDB translation builds an epoch-aligned
  `generate_series` grid and fills it with `ASOF JOIN`s: previous is
  one backward asof, next one forward, linear both plus the
  interpolation arithmetic; duplicate timestamps dedup to the
  highest value (`max` per ts) and edges clamp to the first/last
  observation — the exact ssql semantics, now arbitrated by the
  equivalence gate's duckdb lane (the two skips are gone; the lane
  was sabotage-verified by skewing the ASOF comparator). Epoch-unit
  auto-detection runs IN SQL off `max(abs(ts))` with Go's exact
  thresholds; `-time-unit` pins it. v1 refuses loudly on string
  timestamps (`-time-format`) and `-from`/`-to` — use `generate go`.

## [4.80.0] - 2026-09-01

### Added
- **`ssql resample` — time-series gridding (DFC121)** — snap a
  timestamp field onto a regular EPOCH-ALIGNED grid and carry
  numeric fields onto it: `resample -time ts -every 1m -value cpu
  [-fill previous|next|linear]`. Previous (LOCF, the default), next
  (backfill), and linear interpolation, per the industry-standard
  trio; edges clamp to the nearest observation, loudly. Epoch units
  auto-detect with a stderr announcement (`-time-unit` overrides);
  string timestamps (RFC3339/SQL datetime/`-time-format`) round-trip
  in their input family. Duplicate timestamps keep the highest value
  (deterministic across parallel shards, counted loudly). Works in
  every Go lane — exec, record, typed, parallel — through ONE shared
  implementation (the typed template re-enters typed with a
  synthesized output struct), gated by two new equivalence cases and
  a 3M-row scale budget. `generate sql` skips resample for now (the
  DuckDB ASOF translation is the queued follow-up).
- **`bucket(ts, "5m")` expression function** — snaps a timestamp to
  its epoch-aligned bucket in expressions, sharing the exact snap
  arithmetic with resample (one implementation, differential-gated
  across VM and transpiled code). Downsampling is composition:
  `update -set-expr b 'bucket(ts, "5m")' | group-by b -avg cpu cpu`,
  and gap-filling a downsampled series is resample applied after —
  both halves land on the same epoch grid by construction.

## [4.79.0] - 2026-08-31

### Fixed
- **Orphaned chart-stage fields heal loudly** (found by Ross, in two
  rounds) — when a data-stage change invalidates the trailing
  `to chart` stage's fields, the panel first drew a silent blank;
  a pure refusal then left the TEXT naming a dead field while the
  chart auto-picked valid axes — inconsistent. The always-written
  law wins: the stage is rewritten to the auto-picked fields and
  the status announces the correction ("stage updated: -x name →
  -x dept"). `to animate` keeps a hard loud refusal (a vanished
  frame field cannot be guessed), with the available-field
  vocabulary in the message. Round three (Ross's rename repro)
  hardened the heal: the stage must FULLY spell a drawable chart —
  absent axes are filled in, not just invalid ones — and the heal
  validates its picks against the actual rows (a stale React ref
  once healed a dead field to another dead field).

### Changed
- **One renderer, both worlds for animate (DFC119 Phase C)** — the
  workspace panel and the standalone `to animate` artifact now
  render through the same embedded ssql-ui-viz.js module, so the
  animation Copy CLI hands out is pixel-for-pixel the one on screen.
  The module absorbed the superset of both old players: step /
  first / last buttons, scrubber, speed select, a loop TOGGLE, and
  keyboard shortcuts (Space, arrows, Home/End, L) — the workspace
  gains the full player it never had, and the artifact's bespoke
  frame JS plus the Go-side frame grouping are deleted. Heatmap
  color scales stay pinned to the global z-range across frames.
  (The `to chart` artifact turns out to be Chart.js + five CDN
  dependencies — its migration onto the shared module is scoped as
  its own TODO.)


### Added
- **`to animate` renders live in the workspace (DFC119 Phase B)** —
  end the bar with `| ssql to animate -frame f -x … -y …` and the
  chart area becomes a Plotly frames animation (play/pause, frame
  slider, `-fps` honored; heatmap needs `-z`, histogram renders
  bars), while the data stages fill the grid as usual. Missing
  `-frame`/axes refuse loudly. The architecture's acceptance test
  held: the diff is ONE declaration line in the command, ONE
  renderer registration, zero edits to dispatch/decoder/controls.

## [4.78.0] - 2026-08-30

### Added
- **Chart config is a pipeline stage (DFC119 Phase A)** — end the
  bar with `| ssql to chart -type pie -x dept -y n` and the
  workspace strips the stage from execution, decodes it via the
  engine's own `-spec-json` (autocli v4.17.0 `.DisplaySink()`
  metadata — no list of visual commands exists in the page), and
  drives the chart panel from it. The panel's controls now EDIT that
  stage through the model, and every run writes the stage the panel
  is showing (nothing implicit — Ross's call), so chart state rides
  share links and Copy CLI by construction. Grid gestures insert
  their stages before the trailing sink. A stage the
  spec can't decode executes normally — errors stay loud. In a
  plain terminal `to chart` behaves exactly as before.

### Fixed
- **Three error-message truths from one typo** (Ross ran `group-by
  relationship count count` in a served head): the sample-seed hint
  named the wrong flag (`-seed` for `from … -sample`, whose flag is
  `-sample-seed` — context-aware now); serve buried the actual error
  under stage-0's seed notice (failing stage's stderr now leads,
  stages labelled); and a dashless aggregate name now gets pointed
  at its flag ("count" looks like the -count flag) with the
  unknown-field list deduplicated.

### Removed
- **HTTPFile readahead: built, benchmarked, deleted** (closing
  DFC112). The premise was false — arrow already reads whole column
  chunks (18 requests/22MB on the 1.2GB pruned group-by) and the
  "7s vs 0.15s" gap was exec-vs-typed-compiled engines, not
  transport (local exec: 6.97s). Kept: an HTTPFile request counter
  and a premise gate that reopens the question if a future reader
  goes chatty.


### Fixed
- **Chart X/Y picks survive head and bar reruns** — the
  preserve-if-still-valid check compared against the FIRST render's
  selections (stale closure), so any rerun whose output lacked the
  page's initial field clobbered the user's choice even when it was
  still valid. Third stale-closure bug in the grid callbacks; all
  now go through refs.

### Added
- **"Reset local pipeline" on schema change** — when the server
  pipeline produces different fields and the local pipeline's rerun
  fails with an unknown-field error, the error panel explains what
  happened and offers a one-click reset (bar → `ssql from
  data.jsonl`, rerun). The default stays persistence + loud failure
  — reset is the user's choice at exactly the useful moment, and
  ordinary tail failures never offer it.

## [4.77.0] - 2026-08-28

### Added
- **Grid clicks write real ssql into the bar (DFC118 Phase 2)** —
  a column sort or filter now parses the bar's pipeline, replaces
  the stages the grid previously added (never touching anything you
  typed or edited — user text always wins), prints the result into
  the bar, and reruns it through the one run path. The GUI teaches
  the CLI: click a filter, watch the bar spell it. The parallel
  grid-ops path, the `grid:` truth line, and Copy CLI's side-channel
  append are all deleted — the bar is the single truth, so Copy CLI
  and Share reproduce the screen by construction.
- **DFC118 Phase 1: the pipeline model** — foundations for the
  bijective builder, no UI change. autocli v4.16.0 grew `-spec-json`
  (machine-readable command-tree dump: flag metadata, expression
  marks, completer kinds with static enums inline — where's operator
  list came through with `regex`, which the removed widget builder's
  hand-copied list never had). The workspace gained
  `ssqlUIParseModel`/`ssqlUIPrintModel` — stages as argv via the run
  path's own tokenizer, opaque-text escape hatch for procsubs and
  comments — with round-trip laws property-tested in the harness.

### Fixed
- **Empty quoted args survive browser execution** — `where -if note
  eq ''` silently dropped the `''` in the workspace tokenizer, so
  terminal and browser disagreed on arity. Found by the model
  round-trip corpus on its first run.

## [4.76.0] - 2026-08-27

### Fixed
- **Grid clicks compose with bar/head results** — column filter/sort
  ops ran over the page's ORIGINAL embedded data, silently discarding
  whatever the bar (or a server head) had produced; clearing the last
  filter also left stale rows. Grid ops now apply over the current
  rows and clearing restores them. Found during the DFC118
  discussion of the "invisible third segment".

### Changed
- **Explore's default chart type is bar** (was line) — the X-axis
  auto-pick prefers a categorical field, and a line through unordered
  categories is spaghetti; bar is reasonable for every first render.
  Line remains one click away for genuine series.

### Added
- **The grid's ssql segment is visible** — clicking filters/sorts
  shows the real stages under the grid (`grid: | ssql where -if dept
  eq Eng | ssql sort salary`), and **Copy CLI appends them**, so the
  copied command reproduces exactly the rows on screen. Interim
  truthfulness until DFC118's unified model folds clicks into the
  bar itself.

## [4.75.0] - 2026-08-27

### Removed
- **The explore widget builder and its JS fallback (DFC117)** — the
  menu-driven step widgets (8 op types with hand-copied operator and
  agg-func vocabularies, no completion, a fraction of the commands)
  went unused in real sessions and were a third grammar surface;
  with wasm present they only serialized into the pipeline bar
  anyway. Also removed `jsAggregation`, the no-wasm "fallback" that
  implemented single group-by with non-ssql coercion (strings became
  0) — the class DFC107 eliminated. Explore is now head + grid + bar,
  all backed by the real engine; `-light` pages are honestly
  grid-browsing-only and engine load failure says so instead of
  impersonating semantics.

### Changed
- **Explore workspace is single-column, full width** — the left
  panel (Fields list, Statistics, Pipeline box) is gone; the grid,
  chart, head, and bar span the page. The head input matches the
  grid's width with its controls in a row beneath it; the run buttons
  name the split — "Run server pipeline" / "Run local pipeline" —
  and both optimizer buttons read "⚙ Optimise".
- **Explore head input and pipeline bar are multi-line** — the head
  becomes a 2-row textarea, the bar grows to 3 rows, both resizable;
  Enter runs, Shift+Enter inserts a newline, and pipelines broken at
  pipes across lines parse identically. Copy CLI normalizes newlines
  so the pasted command is one line.
- **Server heads carry an implicit visible row cap (10,000)** — a
  head emitting millions of rows crashed the browser tab (found by
  Ross). The EXECUTED pipeline gets a trailing `limit 10000`; the
  input text is untouched, and the status says "capped … refine the
  head with where/sample/limit" when the cap bites — truncate
  visibly, never silently.

## [4.74.0] - 2026-08-26

### Changed
- **Cursor grammar derived from flag declarations (DFC116 F3+F4,
  autocli v4.15.0)** — the Alt-h expression detector and Ctrl-O's
  own-file/join-right slot resolution now derive from what the
  command builders declare (`Arg(...).Expression()`, FieldsFromFlag,
  the FILE positional) via autocli's exported `AnalyzeCursor` — the
  completion engine's own parse — instead of hand-maintained grammar
  tables in cursor_context.go. The deleted `valueFlags` arity map had
  already drifted (it listed `-sample` for parquet, a line-format
  flag). New expr-bearing flags now get Alt-h's function reference by
  declaration, automatically.
- **Format authority table (DFC116 F1+F2)** — extension→format
  knowledge lived in twelve places (from routing, aux inputs, serve
  suggestions and /api/files listing, -records, completion hooks,
  typed-join codegen, and five identical read blocks across the DSP
  commands); it now lives once, in `commands/format_table.go`,
  colocated with `from`. Includes the capability facts consumers were
  restating — which formats support byte-offset `-sample` (serve had
  its own copy of that flag grammar), which are direct-aux-readable,
  which are binary. Behavior preserved; a new format registers in one
  place and every consumer inherits it. Bonus: `.ndjson` now routes
  identically everywhere (bare `from` previously handled it only by
  accidental fallback) and serve file listings derive from the table.

## [4.73.0] - 2026-08-26

### Added
- **Tab field completion for parquet and http URLs** (autocli
  v4.14.x host hooks) — `from parquet FILE -columns <Tab>` now
  completes real column names from the footer instead of the
  `Use-Ctrl-O` hint, for local files AND http(s) URLs (footer over
  Range). Completion asks the command: the hook execs
  `SSQL_MODE=schema ssql from FILE` — the same protocol Ctrl-O and
  serve use — so any format `from` can route works with zero grammar
  duplication (DFC115).
- **Value completion for parquet** — sampling a parquet column for
  `-if FIELD eq <Tab>`/Ctrl-O values now works (column-pruned via
  `ReadParquetColumns`, and over http it fetches only that column's
  byte ranges). URL sources for csv/tsv/jsonl value sampling stream
  the first records.

### Fixed
- **Same-command field completion had silently died** — completing a
  flag's field argument (`from catalog data.csv -if <Tab>`) returned
  the hint instead of the file's fields: autocli's completion context
  parses the words before the cursor, that prefix necessarily ends
  mid-flag, the strict parse failed and threw away the already-parsed
  FILE positional. autocli v4.14.1 keeps the longest parseable prefix
  (regression-pinned there and in `TestFieldCompletionSources` here).
- **`from https://…` — cloud reads with zero SDKs (DFC112)** — any
  http(s) URL is a source, including presigned S3/GCS/Azure URLs
  (auth stays your cloud CLI's problem: `aws s3 presign …`). Plain
  streaming works everywhere (`from URL | …`); wherever the server
  honours Range, random access works too: **byte-offset `-sample`**
  (the parallel draws become concurrent Range requests — 19ms to
  sample a remote 1.2GB CSV, same seed selecting the identical rows
  as the local file), **parquet with `-columns`** (footer + only the
  touched column chunks — the cloud-optimized read), and **parquet
  `-records`** (footer, instant). Loud refusals everywhere honesty
  requires: no-Range servers (streaming still offered), expired
  presigned URLs (403 message says to re-presign), remote CSV
  `-records` (a count would download the file), extension-less URLs.

## [4.72.0] - 2026-08-26

### Added
- **The scale gate (DFC113)** — `SSQL_SCALE=1 go test ./cmd/ssql -run
  TestScaleBudgets`: wall-time budget assertions on a cached ~120MB
  generated fixture, covering the known scale traps (parquet/csv
  schema mode, byte-offset sampling, `-records`, the serve early-exit
  and records-cache, exec/jsonl scan amplification). Opt-in like the
  triples gate; on the pre-tag checklist; sabotage-verified
  (reintroducing the parquet full-decode tripped it). Catches the bug
  class that output oracles pass — five fixture-invisible bugs in one
  week motivated it.
- **Parallel seek draws in byte-offset sampling** — `-sample`'s N
  seeks now run in worker batches (admission stays sequential by draw
  index, so a seed selects the identical rows); no change on local
  disk, but on high-latency storage (FUSE cloud mounts) it divides
  the dominant N×RTT cost by the worker count.
- **`serve -readonly`** — rejects HTTP pipelines that write files
  (`tee`, `to FMT FILE`, `-o`, `generate -run/-build`) with loud 403s;
  conservative by design (unclassifiable bare tokens after a `to`
  format also reject). Recommended alongside tokenless tailnet binds.
- **`from … -records`** — print only the record count that exact
  invocation would produce, computed the cheapest way the format
  allows: parquet footer (instant), newline scan for csv/tsv/jsonl
  (`_schema` header excluded), `-sample N` interplay handled by
  from's own flag grammar, multi-file sums; stdin and JSON arrays
  refuse loudly (`use | ssql count`). Like completion, help, and
  schema mode, the answer lives in the command that owns the format —
  serve's throughput display now execs `-records` instead of
  re-parsing from-args with a copy of the grammar (which had
  accumulated three drift bugs in a week). Serve caches counts by
  stage argv, invalidated by a fingerprint of the served directory.

## [4.71.0] - 2026-08-25

### Fixed
- **Agg-less `group-by` (and `distinct`) now run parallel in typed
  mode** — `group-by relationship` with no aggregations was
  SerialOnly (14.6M rows through one core: 6.7s) while the `-count`
  form ran GroupByParallel (1.5s) — a gap the new rows/s display
  made visible immediately. New `typed.DistinctParallel` (per-shard
  parallel dedupe, tiny serial merge) dual-templated into both
  commands: 6.7s → 1.5s on the motivating pipeline. (Served ⚡ typed
  heads pick this up at the next release — their compiles pin the
  published module.)
- **`from parquet FILE` heads showed no rows/s** — the input-row
  analyzer knew the bare `from X.parquet` spelling but mistook the
  `parquet` subcommand word for the file; and `-columns` values were
  read as extra files (same class). Both fixed — the column-pruned
  parquet head now shows its true throughput (0.18s over 14.6M rows
  ≈ 81M rows/s).

### Added
- **The workspace ready text names its build** — `Engine ready … (ssql
  v4.70.0)` — so "is this tab/serve stale?" is answerable at a glance
  (prompted by a rows/s sighting that turned out to be a pre-upgrade
  serve process still running).

## [4.70.0] - 2026-08-24

### Added
- **Parquet field-name completion answers from the footer** — Tab or
  Ctrl-O after a parquet source used to decode the ENTIRE file to
  list its columns (schema mode had no parquet branch and fell
  through to a full read — 14.6M rows to answer a metadata question,
  on every completion probe). It now reads the footer: O(footer),
  real wire types (parquet stores them — `int`/`float`/`bool`/
  `string` instead of `any`), `-columns` respected. Ctrl-O works on
  `from parquet X -columns ` itself too (found by Ross): a field slot
  inside a `from` stage now resolves against the stage's OWN file —
  first stages have no upstream, so the old protocol answered
  nothing. Value completion for parquet (data sampling) is queued
  separately — it needs an autocli extension hook.
- **Head runs show throughput** — the workspace status now reads e.g.
  `Head OK — 14.6M → 40 rows in 1.65s (8.9M rows/s)`: input rows over
  wall time, the number that shows what a run actually did. Zero
  per-run overhead: line formats get a one-time newline count cached
  by (path, size, mtime); parquet reads the exact count from its
  footer; `-sample N` sources report N; an early `limit` caps it;
  anything unknowable omits the input side rather than guess.

## [4.69.0] - 2026-08-23

### Added
- **⚙ Optimize in the served workspace** — both the head and the tail
  bar gain an Optimize button: the rewrite (filter merges, sort+limit
  → top, ssh/catalog pushdown) previews in the output panel with
  before/after — and named rewrite annotations for the head — plus an
  Apply action; inputs are never silently rewritten, and an
  already-optimal pipeline says so. Head optimizes server-side via the
  new `POST /api/optimize` (where ssh pushdown is real); the tail
  optimizes in-browser through the wasm engine. Composes with ⚡ typed
  heads (apply-then-run keys the compile cache on the optimized text).
- **Copy CLI's browser-only-file warning shows synchronously** — a
  slow or blocked clipboard no longer delays it.
- **`ssql sample` — seeded random row sampling (DFC110)** —
  `sample N` (exact count, reservoir) or `sample -percent P`
  (Bernoulli, streaming); `sample 0` is the pass-through dial like
  `limit 0`. `-seed` makes the selection reproducible and
  byte-identical across every backend (exec and generated record/
  typed code share one spec-stable RNG in the ssql package —
  `ssql.SampleN`/`ssql.SamplePercent`); when omitted, the chosen seed
  prints to stderr so any exploratory sample can be re-run.
  `generate sql` translates unseeded sampling to DuckDB
  `USING SAMPLE` and refuses `-seed` loudly (no cross-engine
  deterministic equivalent).
- **`from csv/tsv/jsonl -sample N` — byte-offset sampling at the source** —
  the exact `sample` stage must read its whole input (21s on a 1.2GB
  CSV); `-sample` picks random byte offsets and seeks instead: 14ms
  for 1000 rows, whole-file representative, seeded-deterministic
  (same spec-stable RNG; `-sample-seed`), at the price of approximate
  uniformity (probability ∝ line length — documented). Falls back to
  the exact reservoir on small files. The served workspace's big-file
  redirect opens with `from csv X -sample 1000` — fast AND
  representative, replacing prefix-biased `limit`.

## [4.68.0] - 2026-08-20

### Changed
- **`GET /` goes straight to the workspace** — the click-a-file index
  page is gone; the root redirects to an empty workspace whose head
  prefills `ssql from ` so Tab immediately completes the server's
  files. `to explore` gains `-allow-empty` (a deliberately blank page;
  empty input stays a loud error without it). Server mode is now
  decided by the /api/health probe, not URL parameters.

### Fixed
- **Dead placeholder hints where completion actually works** (audit
  prompted by the join fix): join's `-on`/`-as` right-side args now
  hint the actionable `Use-Ctrl-O` instead of `<right-field>` (Ctrl-O
  resolves them from the right source since the CompleteSource fix),
  and `merge -if` gained real completers — field names from the
  `-catalog` CSV's header (`FieldsFromFlag`), values via sampling
  (`FieldValuesFrom`) — replacing inert `<field>`/`<value>`. The
  remaining angle-bracket hints are all invented-name or non-field
  slots, correctly non-completable.
- **Browser Tab on the join's right-side `-on` field did nothing** —
  the engine hints `<right-field>` there, which the browser's
  field-completion trigger set didn't recognize (Ctrl-O in the CLI
  worked; browser Tab stayed silent). The trigger vocabulary now
  covers `<field>`/`<right-field>` alongside `Use-Ctrl-O`/`<FIELD>`;
  invented-name hints (`<field-name>`, `<result-field>`) stay
  non-completable.
- **Empty workspace crashed on the first head run** — the zero-record
  page marshaled `DATA`/`SCHEMA` as `null` (Go nil-slice JSON), and two
  null dereferences (`DATA.length` at load; `SCHEMA.summary.fieldTypes`
  in the field list after the head populated fields) crashed the React
  app — grid and charts vanished while the bar kept working. Both
  null-coalesced; the harness now exercises the real zero-record
  artifact end to end (head run → rows AND columns appear).

### Added
- **Mobile-friendly workspace layout** — at phone widths the page goes
  single-column with the data grid above the builder panel, bars and
  buttons wrap, inputs jump to 16px (defusing iOS zoom-on-focus), and
  the layout uses dynamic-viewport heights so mobile URL bars don't
  fight it. Swipes over the chart scroll the PAGE (Plotly drag-pan is
  disabled at phone widths — taps still show tooltips — and the chart
  frame gets touch-action: pan-y), so the table below the graph is
  reachable — and visible: the grid switches to autoHeight on phones
  (fixed-height mode collapsed its rows viewport to 0px, leaving only
  the pagination footer) with a 20-row page size. Pairs with the existing tap-to-accept completion.
- **Tailscale-friendly serve** — `-listen-http tailscale:8080` binds
  this machine's Tailscale address without looking it up, and binding
  a Tailscale address (100.64/10 or fd7a:115c:a1e0::/48) is allowed
  WITHOUT `-token`, with a loud startup notice naming the trust
  assumption (a tailnet is WireGuard-authenticated; shared nodes and
  other tailnet users are included — add `-token` for defense in
  depth). Any other non-loopback bind still refuses without a token.
- **🔗 Share links for the served workspace** — one click copies a URL
  that restores the whole setup: head pipeline, ⚡ typed toggle, loaded
  server files, and the tail. The setup rides the URL fragment
  (base64url JSON — never sent to the server); opening the link
  reloads the side files, runs the head, and re-runs the tail.
  One-way restore at load only — no live hash sync.
- **⚡ typed heads: compile-and-run on the server** — the head row's
  new toggle sends `engine=typed`: the server renders the head to a
  `.ssql` script, compiles it via `generate go -mode typed` into a
  per-user cache (keyed by script + version), and runs the native
  binary. On a 1.2GB CSV group-by: exec 23.4s → 3.3s first run (incl.
  1.6s one-time compile) → **1.65s cached** (14×). Compile failures
  are loud 422s; the status line reports compiled-vs-cached honestly.
  The cut-point equivalence gate gained a typed-head lane. Every head
  run now reports rows + wall time in the status ("Head OK — 90 rows
  in 1.69s (typed, cache hit)"), so the exec-vs-typed difference is
  visible, with a "try ⚡ typed" hint on slow exec runs.

### Fixed
- **Join right-side field completion with direct files** — `ssql join
  kind.csv -on a_kind <Ctrl-O>` completed the *upstream's* fields; the
  right-side slot only knew the procsub form. It now synthesizes
  `ssql from kind.csv` as the completion source, fixing the CLI's
  Ctrl-O, the workspace bar, and the served head input in one place.

## [4.67.0] - 2026-08-20

### Fixed
- **Stale field-name completion after a head re-run** — the tail's
  field cache is keyed by pipeline text, so a head run that changed
  `data.jsonl`'s schema kept completing the OLD fields. The cache now
  clears whenever the virtual FS is rewritten (head runs, uploads, bar
  runs that create files).
- **Serve pipelines deadlocked when a downstream stage exited early** —
  `ssql from big.csv | ssql limit 10` over `/api/execute` hung forever
  (instant in a shell): the stage chain kept the parent's copies of
  intermediate pipe ends open, so producers never got EPIPE and blocked
  on the full 64KB pipe buffer. Stages now own their pipe ends
  exclusively (like a shell), and chain status uses shell semantics —
  upstream death by SIGPIPE after an early-exiting consumer is normal
  termination, not failure.
- **The served index no longer opens huge files whole** — data files
  over 32MB open with a VISIBLE `ssql limit 1000` stage in the head
  input (edit or remove it there); direct `?file=` hits redirect to the
  same sampled form. A 1.2GB CSV used to become a multi-GB page.

### Added
- **⎘ Copy CLI** — in a served workspace, one click copies the composed
  head + tail as a single ssql pipeline runnable in the server's data
  directory (the tail's `from data.jsonl` splices onto the head; a tail
  reading a real file copies as-is). Files that exist only in the
  browser (uploads) get a loud warning in the status line.
- **Charts fit long labels and the frame is resizable** — Plotly
  `automargin` grows the axes to fit long category labels (rotating
  when crowded) instead of clipping; the chart frame has a drag handle
  (bottom edge) for when dense charts need more room.
- **Server files load into the workspace for joins** — in a served
  workspace, a multi-select list of the serve directory's data files
  (with sizes; oversized entries visible but disabled) loads the
  selected side tables into the browser FS in one go, each under its
  own name, so the tail can `ssql join kind.csv -using k` directly
  (new `GET /api/raw`, allow-listed; files >32MB refuse loudly —
  reduce those through a head pipeline).
- **Head-input completion in the served workspace** — the server-head
  input now has the full completion/help stack (Tab, as-you-type
  suggestions, Alt-h help, value sampling) backed by the serve host via
  `/api/cursor`: subcommands, flags, operators, SERVER file paths and
  sampled values all complete in the browser. `ssql-ui.js`'s machinery
  became a factory (`ssqlUIBindCompletion`) usable over any input +
  executor, sync (wasm) or async (HTTP); `/api/cursor` accepts an
  allow-listed `env` (`AUTOCLI_CACHE_FILE` only) for value sampling.
  Pipeline-aware FIELD-NAME completion works too: the new
  `POST /api/schema-fields` runs the upstream pipeline server-side
  under `SSQL_MODE=schema` (headers only, no data read) — so Tab on
  `-if ` in the head completes the upstream's actual output fields.

## [4.66.0] - 2026-08-19

### Added
- **`ssql serve` HTTP protocol (DFC108 / DFC079 Phase 2)** — `ssql serve
  -listen-http ADDR -dir DIR` serves stateless per-request pipelines:
  - `POST /api/execute` — `{"pipeline": "ssql … | ssql …"}` streamed, or
    `?mode=buffered` for a JSON envelope. Strict no-shell tokenizer:
    redirection, process substitution, backticks, `$()`, `;`/`&` are
    loud errors. Per-stage self-exec — exec-lane semantics exactly.
  - `POST /api/cursor` — completion/help/value-sampling over HTTP.
  - `GET /` and `GET /explore?file=X|?pipeline=…` — the served explore
    workspace, byte-identical to a local `to explore` artifact, with the
    head pipeline run server-side at page-generation time.
  - Loopback by default; refuses non-loopback bind without `-token`.
- **The split pipeline divider** — in a served workspace, a head input
  appears above the pipeline bar: the head (including `from ssh …
  -- pushdown`) runs on the server, its result replaces the page's
  `data.jsonl`, and the local wasm tail re-runs instantly. Cut-point
  equivalence is gated: splitting a pipeline at any stage must produce
  the same result as running it in one place.

### Fixed
- **`from`/`tee` no longer alphabetize field order** — JSONL output now
  preserves the record's own column order across wire hops (`tee
  out.jsonl` → `from out.jsonl` used to scramble columns; visible in
  `to table`/`to csv` column order). Found by the new cut-point
  equivalence gate.
- **`update -set-expr` schema header typed numeric results as
  `string`** — the new field's type is now refined from the first
  computed value.

## [4.65.0] - 2026-08-18

### Added
- **Typed pipelines over SSH sources (DFC109)** — `SSQL_MODE=typed`
  now works with `from ssh` (plain and pushdown forms). The struct is
  synthesized at generate time by sampling the remote's `_schema`
  header (exec run over a 200-row source prefix — exact wire types,
  no value inference); the Record landing enters the typed runtime
  via new `typed.FromRecords` (lazy, serial) or
  `typed.FromRecordsParallel` (materialize + shard) with a readable
  per-field converter closure. The planner's parallelism-reach logic
  picks the form. Sampling failure is a loud generate-time error —
  never a silent Record-mode downgrade.

### Fixed
- **`from ssh` generated code parsed JSONL 4× slower than the CLI** — the
  plain form's landing used the legacy per-line `json.Unmarshal` reader
  (schema built per record); now uses the schema-cached
  `ReadJSONLFromReader` like the pushdown form. 3M-row benchmark:
  record-mode 22.7s→5.7s, typed 20.7s→4.9s (remote side alone is 3.9s,
  so typed downstream now rides within ~1s of the wire floor).
- **`typed.ParallelFromSlice` out-of-bounds panic** when round-up
  chunking pushed a shard's start past the slice end (e.g. 50 rows
  across 24 shards). Latent since the primitive landed; exposed by
  small SSH results entering the parallel runtime.

## [4.64.0] - 2026-08-18

### Fixed
- **Explore builder field clicks registered only every second time** — the
  old sidebar string input kept a two-way steps↔string↔URL-hash sync whose
  lossy round-trip (a `where` step with an empty value drops its field)
  clobbered alternating clicks via the `hashchange` listener. The string
  input and the entire sync loop are removed; the pipeline bar is the one
  text view.

### Changed
- **Explore's step builder and pipeline bar are one pipeline** — every
  builder change regenerates the bar text (`ssql from data.jsonl | …`),
  so the clicks and the CLI syntax are always in sync (and the builder
  doubles as a syntax teacher); both run through one path. Editing the
  bar directly isn't reverse-parsed — last writer wins. Spaced values
  are quoted in the generated text.
- **`to explore` embeds the engine by default** — the full workspace
  (~5MB page) is now what you get; `-light` produces the old ~1MB
  grid-only viewer. Slim builds downgrade to light gracefully with a
  note instead of erroring.

## [v4.63.0] - 2026-08-16

### Changed
- **`to explore -wasm` runs the real engine** (DFC107) — the TinyGo
  mini-engine (a third, hand-written implementation of ssql semantics,
  never differentially tested) is gone. Explore embeds the same slim
  playground WASM, gzipped (~3.4MB inlined, decompressed in-browser),
  and every UI op — filters, sorts, group-by, distinct, limit, compute
  expressions (now full expr-lang), pivot, window — translates to real
  CLI stages through `ssqlExec`. TinyGo leaves the toolchain entirely.
  Slim builds error loudly on `-wasm` (a wasm can't embed itself).
  New e2e gate: `scripts/explore-test.sh` drives the generated page
  headless through every op type.
- **Explore gains the playground's pipeline bar** — a textarea above the
  grid with the full interactive stack: as-you-type completion (including
  your own data's field names and values), Alt-h / "? Help", and
  "Run → grid" (any pipeline's result replaces the grid rows;
  "Reset data" restores). The whole layer is one shared file now —
  `ssql-ui.js`, extracted from the playground and embedded into explore
  pages — so browser completion/help can never fork. Explore pages are
  full workspaces: **Upload file** adds more datasets to the in-page
  filesystem (join them directly by name), the file list shows what's
  available, and files a run creates (`tee`, `to csv`, `to markdown -o`)
  appear in a download bar.

## [v4.62.0] - 2026-08-16

### New Features
- **`join`/`merge`/`union` read files directly** — `ssql join
  customers.csv -using id` now works without process substitution:
  `.csv`/`.tsv`/`.json` are extension-inferred through the same readers
  `from FILE` uses (shared `readAuxInput`), in exec and every codegen
  mode (typed join gained `.tsv` right sides via the shared delimiter
  detection). Bare `.jsonl` still requires a `_schema` header — the
  headerless case silently loses field information (and union used to
  let it slip through; it now errors loudly like merge always did).
  Pinned by a direct≡procsub equivalence pair with shared goldens.

### Bug Fixes
- **`generate ssql` of a union with process substitution replayed a
  dead file descriptor** — the rendered pipeline contained the literal
  `/dev/fd/N` from generation time, so re-running it silently produced
  left-side-only rows (masked by union's old warn-and-continue). The
  renderer now reconstructs `-file <(inner pipeline)` from the func
  fragments, as join always did.

## [v4.61.0] - 2026-08-16

### New Features
- **Playground suggestions at every position (mobile-complete)** — the
  passive popup now appears at empty words too: after `from csv ` the
  file list shows unprompted, after a field the operators, after `eq `
  the sampled values. Tap (or Tab) to accept — which makes the full
  completion system usable on phones, where there is no Tab key.
- **`ssql tee FILE`** — Unix tee for pipelines: writes the stream to
  FILE as schema-headed JSONL (replayable with `ssql from FILE`, and
  directly usable by join/merge/union) while passing every record
  through unchanged. Backed by the new `ssql.TeeFile` package filter
  (distinct from the stream-splitting `Tee`/`LazyTee`); works in all
  codegen modes (typed lanes via the Phase B boundary; a native
  `typed.TeeFile` is tracked in TODO). In the playground the snapshot
  lands in the Files bar for download.
- **Playground: completion as you type** — suggestions appear
  automatically while typing (debounced), IDE-style: typing filters the
  popup, Tab or click accepts, Escape dismisses it for the current word,
  and Enter keeps meaning newline until you arrow into the list. Covers
  the same engine as Tab: commands, flags, operators, files, and
  pipeline-aware field names (cached schema runs); large-file value
  sampling stays Tab-only so typing never stutters. This also makes
  completion usable on mobile, where there is no Tab key. The program
  word itself never completes (accepting used to replace "ssql" with a
  subcommand); the subcommand list pops right after "ssql " — and the
  prefix is boilerplate the UI supplies: at a stage start ("| fr", a bare
  "| ", a bare "|", an empty box, or the first word of the pipeline)
  completion offers subcommands directly and acceptance inserts "ssql "
  for you — preserving the pipe and spacing.
- **`ssql to markdown`** — a GitHub-flavored Markdown table sink for
  paste-ready results in READMEs, issues, and PRs: header + alignment
  row (numeric/bool columns right-aligned), pipes escaped, newlines →
  `<br>`; `FIELDS`/`-only` column control like `to table`. Backed by
  the new `ssql.WriteMarkdownTo`; works in exec, record, typed, and
  parallel modes (typed lanes reach the Record sink via the Phase B
  boundary) and in the playground. `-o report.md` writes a file instead
  of stdout — in the playground it lands in the download bar. New
  example buttons cover the stdout table and creating CSV/Markdown
  files.
- **Playground: download created files** — a run that writes files into
  the virtual FS (`to csv out.csv`, `to chart`, …) now shows a
  "Files created" bar with per-file download buttons (binary-safe via
  the polyfill's new byte reader; the executor's tmp/procsub plumbing is
  excluded). Fixed on the way: closing a read-only fd rewrote the file
  in the polyfill's store.

## [v4.60.0] - 2026-08-12

### New Features
- **The persistent value-completion cache is gone** (autocli v4.13.0,
  now required) — tab-completing a filename no longer exports
  `AUTOCLI_CACHE_FILE` into the shell, closing the stale-cache hole
  (values offered from a previously-completed file). Cross-pipe value
  slots hint the actionable `Values-Use-Ctrl-O` token, mirroring the
  field-name `Use-Ctrl-O`; Ctrl-O deletes either placeholder and
  completes from the pipeline's own source. In-stage value completion
  is unaffected. The completion script also sheds its jq-based JSON
  directive machinery.
- **Ctrl-O now completes field VALUES too** — the CLI keybinding is
  position-aware: at a value slot (`where -if dept eq <C-o>`) it
  completes actual data values from the file feeding the pipeline (the
  new `-value-source` protocol flag — no AUTOCLI_CACHE_FILE tab-dance),
  quoting spaced values (`'Peter Allworth'`); at field slots it behaves
  exactly as before. (Bash Tab can't see across pipes — the whole reason
  Ctrl-O exists.) The playground's
  value-source derivation now shares this Go implementation. Real-pty
  tested in emacs + vi for both phases.

### Bug Fixes
- **Playground value completion no longer requires tab-completing the
  file path first** — the value source is now derived from the pipeline
  itself (via `-complete-source` + the virtual FS), so typed, pasted, or
  shared pipelines complete values too; a stale cache from an earlier
  pipeline can't win over the file the current one reads. Values
  containing spaces ("Peter Allworth") are quoted on insertion.
- **Field AND value completion work for non-tab "TSV" files** — pipe-,
  semicolon-, colon-delimited files (which `from tsv` reads fine via
  delimiter auto-detection) silently broke completion: schema mode
  hard-split headers on tab (fixed in ssql), and autocli's value sampler
  hard-coded '\t' (fixed in autocli v4.12.1, now required). Field names,
  values, playground and CLI all agree with the readers now.
- **Field completion works after `group-by -rollup`/`-cube`** — the
  schema op treated rollup output as undeterminable and returned an
  empty schema, killing Ctrl-O / playground field completion downstream.
  The enriched schema is fully determinable from argv (group keys + one
  prefixed copy of each result per grouping set — the exec handler's own
  `computeGroupingSetsForSchema`); only pivot is truly data-dependent.
- **Playground Tab completion no longer shows protocol directives as
  candidates** — completing a data-file path surfaced the engine's
  `{"type":"field_cache",...}` line in the popup. The playground now
  consumes protocol lines instead of displaying them — and gained
  **field-value completion** (`where -if country eq <Tab>` → real
  values) on the way, previously CLI-only.
- **Schema mode now honours `from tsv`'s delimiter auto-detection** — the
  schema-mode branch hard-split headers on tab, so Ctrl-O / playground
  field completion on a pipe- (or colon-, semicolon-, …) delimited file
  offered one bogus concatenated field. Detection is now a single shared
  rule (`lib.DetectDelimInHeader`) used by typed sampling and schema
  mode alike, and the header is parsed with proper quote handling.

### New Features (playground & pipeline)
- **Playground "Generate Typed Go" button** — generates the typed-mode
  program (derived row structs, `typed.*` runtime, planner-selected
  parallel forms) alongside the existing record-mode Generate Go. The
  header now also announces Tab completion and the "? Help" button so
  the interactive features are discoverable without scrolling.
- **Playground pipeline-aware field completion** — Tab at a field
  position now completes real field names from the live upstream
  pipeline (the stages before the cursor run in schema mode, so after a
  `group-by dept -count cnt` it offers `dept` and `cnt`, not the raw CSV
  columns). This is the CLI's Ctrl-O — but better placed: the browser
  sees the whole pipeline, so plain Tab triggers it automatically
  (Ctrl-O is also bound for CLI parity). Under the hood: `ssqlExec`
  gained a per-invocation env argument (the WASM process env is frozen
  at startup, so `SSQL_MODE=schema` is set/restored around each call).
- **Playground Tab completion** — Tab in the pipeline textarea completes
  subcommands, flags, operators, formats, and files (the virtual FS's
  sample datasets and uploads), driven by the CLI's own completion
  engine (`-complete`) through the WASM bridge. Bash-style behaviour:
  single candidates insert directly, multiple extend to the longest
  common prefix and open a popup at the caret (arrows/Tab cycle,
  Enter/click accept, Esc dismisses). Field-name slots show the honest
  hint (pipeline-aware names are the next step). Fixed on the way:
  the WASM fs polyfill treated `./x`, `/x`, and `x` as different files,
  which made Go's `os.ReadDir` silently return empty listings.
- **Playground help-at-cursor** — a "? Help" button (and Alt-h inside the
  pipeline textarea) shows contextual help for the command or flag at the
  caret, exactly like the CLI's Alt-h keybinding: paren-aware stage
  extraction, autocli help-at, and the expression-function reference on
  expression arguments. The cursor-context protocol
  (`-cursor-stage`/`-help-at`/`-complete-source`) moved to
  `commands.HandleCursorProtocol`, shared by the CLI and the playground
  WASM — one implementation, no drift. New headless end-to-end gate:
  `scripts/playground-test.sh` (drives the real page in headless Chrome;
  also covers share links).
- **Playground share links** — the browser playground gained a Share
  button that encodes the current pipeline into the URL fragment
  (`#p=<base64url>`) and copies the link; opening a shared link
  preloads the pipeline and runs it automatically. Unicode-safe,
  malformed links ignored gracefully.
- **`group-by -rollup` / `-cube` now work in typed and parallel mode**
  (previously a hard error: "not yet supported in typed mode; drop
  -typed"). The stage ejects to the record `ssql.Rollup` path through
  the Phase B typed→Record boundary — the typed (parallel) CSV parse
  upstream is kept, and the fallback is surfaced under `-explain`
  ("record fallback (-rollup / -cube have no typed form)"). Gated by
  the `groupby_cube_typed_eject` equivalence case with a hand-checked
  golden. (`generate sql` still refuses rollup/cube loudly —
  translation tracked in TODO.)
- **`limit 0` means no limit** (previously an error): all records pass
  through, so a pipeline can keep a `limit N` sampling stage and dial it
  to `0` for full runs instead of deleting it. `offset 0` gets the same
  treatment. In code generation (`generate go` / `sql` / `ssql`) a
  zero-valued `limit`/`offset` stage emits no fragment at all — it
  vanishes from the generated program. Gated by the
  `limit_zero_passthrough` equivalence case (all lanes incl. DuckDB, with
  golden) and `TestLimitZeroSkipsGeneration`.

## [v4.59.0] - 2026-08-11

### New Features
- **`typed.ReadCSVParallel` memory-maps its input** (`internal/mmap`:
  real mmap on linux/darwin with MADV_DONTDUMP, `os.ReadFile` fallback
  elsewhere; GC-managed unmap). The file-sized heap allocation — and its
  GC pressure — is gone: peak RSS drops by roughly the input size
  (measured: 3.0 GB → 2.07 GB on a 1.15 GB / 50M-row CSV). Wall clock is
  neutral on a modern-memory machine (the raw slurp is 1.16–1.25×
  faster, but the 24-thread parse dominates); the honest measured
  numbers, including the revision of the proposal's older-workstation
  1.7–1.9× claim, are appended to
  `doc/research/mmap-readers-proposal.md`. `ReadDelimParallel` is
  deliberately NOT converted: its zero-copy field strings alias the
  buffer, and the GC cannot trace references into a mapping — retained
  rows after unmap would dangle. Race-gated (`go test -race ./typed/...`)
  with byte-identical pipeline output verified pre/post.

### Bug Fixes
- **Catalog range-column extraction no longer LEAKS rows.** The
  `generate ssql` optimizer's catalog-predicate-extraction rule deleted
  the row-level `where` when lifting a condition on a RANGE metadata
  column (`date_from`/`date_to`) into pruning flags — but range pruning is
  only conservative, so shards straddling the boundary silently returned
  non-matching rows (reproduced end-to-end on the LXD SSH rig). Extraction
  now distinguishes column kinds: EXACT metadata columns (the value holds
  for every row in the shard) still extract fully; RANGE columns prune AND
  keep the row filter — which the pushdown rule then ships shard-side
  (`-if date ge X -- where -if date ge X`), the ideal form.

### New Features
- **Catalog pruning flags gained the `+if` negated form.**
  `from catalog` / `merge -catalog` `+if FIELD OP VALUE` keeps shards that
  may contain rows NOT matching: exact metadata columns invert exactly;
  range columns prune only when the ENTIRE range satisfies the positive
  condition (no row could survive the negation) — conservative, like all
  pruning. Round-trips through the optimizer and generated code; the
  extraction rule now lifts negated where-conditions too (previously
  refused). Gated by a negated `PruneCatalog` unit table,
  `TestCatalogPredicateExtraction` optimizer pins, and the rig-gated
  `TestCatalogSSHPruning` integration test (`SSQL_TEST_SSH_HOST=<node>`,
  skips without it).
- **Permutation gate widened**: `top` and a tie-free `update -set-expr`
  stage joined the 2-stage permutation suite (56 pipelines, all lanes).

## [v4.58.0] - 2026-08-10

### New Features
- **One lowering for flag conditions (convergence Phase B) — and `-if …
  regex` now works in typed mode.** `FIELD OP VALUE` conditions from
  `where`/`update` are lowered by a single shared emission
  (`condOpToExprGo`), reusing the expression transpiler's own comparison
  and string-op machinery; the three per-backend implementations became
  thin field-resolution wrappers. User-visible wins: `-if f regex P` is no
  longer a Tier-3 error in typed codegen (literal patterns hoist a
  compiled var, like the expression form's `matches`); invalid regex
  patterns fail at codegen instead of panicking at program startup;
  record update's literal patterns are compiled once instead of PER ROW;
  unknown operators are loud codegen errors instead of silently dropping
  every row; bool-field eq/ne conditions gained typed emissions. Record
  where keeps its runtime-adjustable filter flags (`-pop-gt`-style)
  through the shared lowering. Gated by TestCondOpToExprGo, the full
  flag≡expr metamorphic suite (regex pair now running ALL lanes), and a
  sabotage watched failing — one gate now guards every backend at once.

- **The optimizer canonicalizes trivial expressions (convergence Phase
  C).** `generate ssql` now rewrites `-if-expr` predicates that are
  conjunctions of `field OP literal` into structured `-if` conditions
  (first rule in the pipeline, reported as `expr-canonicalization` under
  `-explain`), so simple expressions inherit every structural rewrite:
  `where -if-expr 'pop > 9 && pop > 5'` optimizes through to
  `-if pop gt 9`. Conservative by design: float literals refuse (an int
  column compared against `15.5` behaves differently under exec's flag
  semantics — the residual divergence documented in Phase A), OR and
  `matches` refuse, and negated expressions canonicalize only as single
  terms. EXPRESSIONS.md gained a flags-vs-expressions
  division-of-labour section.

### Bug Fixes
- **Flag-vs-expression metamorphic gate + three bugs it caught on its
  first run.** New `TestFlagExprMetamorphic` (convergence Phase A,
  `doc/research/flag-expr-convergence.md`) asserts that `-if FIELD OP
  VALUE` and its `-if-expr` equivalent produce identical output in every
  lane, for all 10 operators plus negation, AND/OR composition, and
  update conditions. Found and fixed: (1) record `where` codegen emitted
  gt/ge/lt/le numerically UNCONDITIONALLY — `-if city gt Lima` silently
  returned ZERO rows (exec compares strings lexicographically); it now
  branches on the advisory field type like exec branches on the runtime
  type. (2) record `update` codegen had the same bug worse —
  `float64(0) > "Lima"` didn't compile. (3) typed codegen emitted
  `strings.Contains/HasPrefix/HasSuffix` for contains/startswith/endswith
  conditions without importing `strings` — generated programs failed to
  compile in both typed lanes. The sabotage check (ge→gt) was watched
  failing before the gate was trusted.

## [v4.57.0] - 2026-08-10

### New Features
- **Expr transpiler Phase 4: record-mode `-if-expr`/`-set-expr` go native
  too.** `from csv FILE` now samples column types in record mode (the same
  inference typed mode trusts) and carries them as ADVISORY types on its
  fragment; `where` propagates them and `update` propagates them with
  retype tracking (an assignment that changes a column's type drops it
  from the advisory — a following expression will not use a stale type).
  With advisory types, `where -if-expr` emits a native GetOr predicate
  (`ssql.GetOr(r, "salary", int64(0)) > 150`) instead of the compiled-VM
  filter var, and `update -set-expr` collapses the eval + runtime
  type-switch into ONE typed setter (`mut = mut.Int("salary", …)`) — the
  result type is known at codegen and native expressions cannot eval-error.
  Without advisory types (stdin sources, type overrides, an intervening
  stage that doesn't propagate) the VM path is emitted exactly as before —
  zero regression, reason under `-explain`. Well-typed-column contract
  matches typed mode's and the existing `-if` GetOr emission. Measured:
  record-native predicate 47ns/op, 0 allocs vs 1.5µs VM (~32x). Gated by
  `TestExprToGoRecord`, `TestRecordNativeExprGeneration` (native emission,
  VM-without-advisory, propagation, retype safety), the existing
  record-lane equivalence corpus (now exercising native paths end to end),
  and the zero-alloc bench.
- **Expr transpiler Phase 3: `group-by -expr` aggregations run as native
  MERGEABLE accumulators — and keep the parallel group-by.** The expression
  is compiled through exec's own patcher (`ssql.CompileAggExprPatched`, the
  same env dummies and AST rewrite the VM uses — bare `count()` only parses
  because a dummy env function shadows the arity-checked builtin), and the
  patched normal form (`sum(_records, #.e)`, `len(_records)`, avg → sum/len)
  lowers to accumulator fields: each distinct sum element gets a `+=` term
  keeping the element's OWN type (an int sum stays int64 — `sum(pop) % 5`
  must be integer modulo), `count()` a shared counter, the outer arithmetic
  the Result() expression, float64-coerced. Sums and counts add across
  shards, so a Merge is emitted and `typed.GroupByParallel` is KEPT (unlike
  Phase 2's stream folds). Fallback to record codegen for shapes with no
  typed lowering — notably a field referenced OUTSIDE an aggregation, which
  the VM binds to the group's value ARRAY (`sum(salary)/len(salary)` is
  legal exec and stays record-mode). VM-compile failures are loud at
  codegen. Gated by `TestLowerExprAgg`, `TestExprAggTypedGeneration`, and
  four equivalence goldens (avg desugar, outer division, int-modulo
  fidelity, grouped+mixed) — with the Merge watched failing under a
  sabotaged merge in the go-parallel lane.
- **Expr transpiler Phase 2: `group-by -stream-expr` folds run as native
  typed accumulators.** The init/every/final map-state fold lowers onto the
  same synthesized aggregator struct the built-in aggregations use: init
  keys become typed state fields (int64 widening to float64 when the every
  expression demands it), the every object becomes ONE simultaneous
  multi-assignment in Add() — the VM computes the whole new state from the
  OLD state, so `{a: b, b: a}` must swap; sequential assignment is caught by
  the `groupby_stream_swap` equivalence golden — and final becomes the
  Result() expression, coerced to float64 (`mustAggFloat64` parity).
  Identifier resolution matches exec exactly: record fields SHADOW state
  fields in every (verified against `evalStreamAggExpr`'s env build; the
  plan's assumption was backwards), and final sees state only. Stream folds
  are not generally mergeable, so any `-stream-expr` forces the serial
  group-by form (SerialOnly fragment; the planner serialises upstream).
  Shapes a typed struct can't hold — non-literal init, every keys ≠ init
  keys (the VM legitimately reshapes the state object), non-numeric
  state/final — fall back to record codegen with the reason under
  `-explain`. Gated by `TestLowerStreamAgg`, `TestStreamExprTypedGeneration`,
  and four equivalence cases with goldens (avg fold, widening + division,
  the swap simultaneity gate — watched failing against sequential
  assignment — and mixed builtin+fold grouping).
- **Expr transpiler Phase 1.5: Tier V keeps exotic expressions typed, and
  `generate go -explain` reports the tier per expression.** An expression
  outside the native subset (e.g. `sha256(city)`) no longer ejects the stage
  — and everything downstream — to record mode: the generated typed code
  evaluates it with the expr-lang VM against a static env built from the
  struct (`runtime.CompileExprEnv` + a generated per-schema env constructor),
  so downstream stages keep their parallel forms. `-set-expr` under Tier V
  types its result with loud runtime coercers (`runtime.MustCoerce*`) — a
  result that would RETYPE the column fails the pipeline with a clear message
  (record mode retypes; typed columns can't). Record fallback remains only
  for shapes typed structs can't hold: a NEW field from an untranspilable
  expression, retyping `-set-expr` results, cross-clause new-field type
  conflicts. `generate go -explain` now prints per-expression tier lines
  (`native` / `VM with static env (reason)` / `record fallback (reason)`)
  carried on fragments via `PlanNotes`. Import rendering learned aliased
  entries (`exprvm "…/lib/runtime"`) since parallel programs also import Go's
  stdlib `runtime`. Gated by `TestTierVKeepsTypedPipeline` (asserts the
  parallel group-by SURVIVES a Tier-V where, and the record markers are
  gone), Tier-V equivalence cases with sha256 goldens (duckdb lane skipped —
  no SQL translation, by design), and runtime env/coercion unit tests.
- **Expr→Go transpiler (Phase 1): `-if-expr` and `-set-expr` now run NATIVE
  in typed/parallel generated code.** Previously any `-if-expr` silently
  downgraded the whole downstream pipeline to record mode, and typed
  `update -set-expr`/`-if-expr` hard-errored ("Tier 3"). `exprToGo`
  (`cmd/ssql/commands/expr_go.go`, the Go sibling of the v4.56.0 SQL
  expression translator) transpiles the curated expr-lang subset to plain Go
  with expr-lang semantics reproduced exactly — int/int division is float64
  (`pop/2` of 7 is 3.5), `len()` counts runes, `**` is `math.Pow`, `round()`
  is half-away-from-zero, `matches` patterns hoist to compiled package vars.
  Expressions outside the subset fall back to record-mode codegen exactly as
  before (per-expression, decided at codegen). New `exprfn` runtime package
  provides the two helpers inlining would uglify (`Abs`, `RuneLen`).
  Measured on 1M rows: predicate 4ns/op native vs 1.5µs VM (~375x),
  assignment 3ns vs 1.3µs, both 0 allocs/op. Gated by: emitted-source unit
  tests, a transpiled-vs-VM differential harness (which caught a mixed-type
  `min()` semantics assumption on its first run — the VM returns the winning
  operand with its own type, so mixed min/max deliberately falls back),
  previously-skipped typed equivalence lanes now unskipped, new
  `update_set_expr_division`/`update_set_expr_ternary` equivalence cases,
  and a `where -if-expr` stage in the permutation gate.

### Bug Fixes
- **Record codegen no longer mis-references flags for duplicate field+op
  conditions.** `where -if pop gt 5 -if pop gt 8` declared
  `flagPopGt`/`flagPopGt2` but emitted BOTH references as `flagPopGt2` — the
  first value was silently replaced by the second. Invisible for ANDed
  same-direction bounds, wrong for `+if` mixes (`pop>8 && !(pop>8)` = empty
  result); with THREE duplicates the generated code referenced an undeclared
  `flagPopGt32` and didn't compile. Fixed in two layers: duplicate field+op
  conditions now get numbered flag names at emission time (`where.go`), and
  `collectParams`' cross-fragment rename claims all kept names before
  renaming collisions and rewrites references with a word-boundary match
  (`lib/codefragment.go`). Typed codegen inlines values and was immune;
  exec, `generate sql`, and `generate ssql` were unaffected. Locked by
  equivalence cases `where_dup_fieldop_negated` / `where_dup_fieldop_three` /
  `where_dup_fieldop_two_stages` (all watched failing against the exact
  defect each guards) and `TestCollectParamsRename`.
- **`generate ssql`'s optimiser no longer drops `+if` / `+if-expr`.** The
  v4.56.1 negation sweep fixed exec and `generate go`, but the optimiser's
  where round-trip (`parseWhereArgs`/`buildWhereArgs`) still didn't recognise
  the `+` forms: any rewrite rule that rebuilt a where clause (predicate
  simplification, predicate reorder, catalog predicate extraction, join
  predicate pushdown) silently dropped the negated conditions from the
  optimised pipeline — returning extra rows. Negated conditions now
  round-trip through the rewrite rules, stay opaque to eq/range
  simplification (their bounds are inverted), and are never lifted into
  catalog pruning filters (which have no negated form). Ported from the
  parallel web-session fix of the same negation class. Locked by equivalence
  cases `where_negated_survives_simplify` and
  `where_negated_expr_survives_reorder` (both watched failing in the
  ssql-opt lane first) plus `generate ssql` round-trip subtests in
  `TestNegatedConditionGeneration`.

## [v4.56.1] - 2026-07-25

### Bug Fixes
- **`+if` / `+if-expr` negation now works in ALL generated code** (found
  during the expr-transpiler investigation). Negation was honoured only by
  `where`'s interpreted execution and by `generate sql`; everywhere else it
  silently produced wrong results: record and typed codegen for both `where`
  and `update` applied `+if` conditions UN-negated, and `+if-expr` conditions
  (which arrive as `{"expression":…, "_negated":true}` maps) were dropped
  entirely by record codegen — and by `update`'s interpreted execution too.
  All consumers now parse via a shared `parseExprConds` helper and emit
  `!(…)`. Locked by four new equivalence cases (`where_negated_if`,
  `where_negated_expr`, `update_negated_if`, `update_if_expr_only`), all
  watched failing first.
- **`update -if-expr … -set …` without a `-if` flag no longer generates an
  UNCONDITIONAL update.** Record codegen only parsed `-if-expr` when a `-if`
  flag was also present — the shipped help-example shape applied its `-set`
  to every row. (Fixing it also exposed a never-closed `if` block in the
  emitted code for expr-only clauses; both fixed.)
- **`update -set-expr` eval errors now fail the generated pipeline loudly.**
  Interpreted execution fails the pipeline on an expression eval error; the
  generated record code silently set the field to `""`. Generated code now
  reports the error and exits non-zero, matching exec.
- **Non-numeric `group-by -expr`/`-stream-expr` results now panic with a
  clear message** instead of silently aggregating as `0` (`toFloat64`'s
  default case). A string-valued aggregation is a bug in the expression;
  silent zeros looked like corrupted data.

## [v4.56.0] - 2026-07-03

### New Features
- **Real expression translation in `generate sql`.** `-if-expr` / `-set-expr`
  are no longer passed through verbatim (expr-lang and SQL disagree on more
  than function names: `&&` is a SQL parse error, `||` means string *concat*,
  and `"double quotes"` quote identifiers, not strings). A new expr-lang→SQL
  translator (`exprToSQL`) parses the expression and renders the SQL-safe
  subset — `and`/`&&`→`AND`, `or`/`||`→`OR`, `==`→`=`, string literals
  re-quoted, `??`→`COALESCE`, `?:`→`CASE WHEN`, `in [...]`→`IN`,
  `contains`/`startsWith`/`endsWith`/`matches` operators, and the
  upper/lower/trim/abs/round/floor/ceil/len/hasPrefix/hasSuffix/min/max/
  int/float/string functions (`has(f)`→`f IS NOT NULL`,
  `getOr(f, d)`→`COALESCE(f, d)`). Anything without a faithful SQL equivalent
  **fails loudly**, naming the construct, instead of emitting broken SQL.

- **`union` translates to SQL.** `generate sql` now renders `union` as a set
  operation — the accumulated query `UNION [ALL]` each `<(…)>` source — where
  it previously errored as unsupported. Bare `UNION` deduplicates, exactly
  matching `union` without `-all`.
- **`generate sql` is schema-aware.** The assembler tracks the pipeline's
  columns (seeded from the source CSV/TSV header, advanced per stage by the
  same schema rules pipeline-aware completion uses). First use: `update -set`
  on a NEW field now emits `SELECT *, 3 AS x` (exec creates the field;
  `* REPLACE` on a missing column is a binder error), while conditional
  `-set` on a new field fails loudly (unmatched rows would need a value SQL
  can't give them).

### Bug Fixes
- **Typed `update` no longer serialises the whole pipeline (user-reported).**
  `update`'s typed codegen emitted a single SerialOnly `typed.Select`
  template, so the planner downgraded the source read AND every
  parallel-capable stage downstream — `from csv | update | group-by | join`
  ran fully serial. update is a pure per-row map, so it now emits dual
  templates like the other projections: `typed.StreamSelect` (parallel,
  per-shard) with `typed.Select` as the Seq alternative. The same pipeline
  now plans `ReadCSVParallel → StreamSelect → GroupByParallel`.
- **Repeated commands no longer break `generate go` (permutation-gate
  catch).** Any pipeline using the same command twice — two `sort`s, two
  `where`s, `limit` twice — could fail typed codegen with "no new variables
  on left side of :=": 22 codegen sites drew output variable names from a
  fixed set (`sorted`, `filtered`, `limited`, `joined`, …). This is the same
  collision class as v4.50.1, which spot-fixed only four commands; all sites
  now go through `uniqueVarName`.
- **`generate sql` respects pipeline stage order (user-reported).** The
  assembler folded every stage into ONE `SELECT`, whose fixed clause order
  (WHERE→GROUP BY→ORDER BY→LIMIT) silently computed a different pipeline —
  `update -set x 3 | limit 10 | group-by r | join …` became "group ALL rows,
  then keep 10 groups", with an invalid `CASE ELSE '3' END` on top. Stages
  arriving out of SQL clause order (limit-before-group-by, a second
  projection, join/where after group-by, sort-after-limit, …) now wrap the
  accumulated query as a `FROM (subquery)`; in-order pipelines still render
  flat. Unconditional `update -set` emits the plain value (a `CASE` with no
  `WHEN` is a SQL syntax error), `distinct` renders `SELECT DISTINCT` (was an
  invalid fake select column), and a later `sort` re-sorts stably (its keys
  become primary, the earlier order the tie-break).
- **`distinct` and `union` dedup was broken by pointer-based keys.** Both
  keyed records by `fmt.Sprintf("%v", r)`, which embeds the internal schema
  *pointer* — so equal-valued records from different schema instances never
  matched. `union` (SQL UNION semantics) returned everything un-deduped;
  `distinct` failed in record-mode generated code after projections. Both now
  use the existing value-based `ssql.RecordKey` (which union's *generated*
  code already used — the CLI paths had just never adopted it).
- **`generate sql` no longer silently drops filters and assignments.**
  `update -set-expr`/`-if-expr` were ignored entirely (the SQL returned
  unmodified rows), negated `+if`/`+if-expr` conditions were ignored (the SQL
  returned extra rows), and `group-by -expr`/`-stream-expr`/`-rollup`/`-cube`
  aggregations were dropped. Expressions and negation are now translated;
  the group-by forms without a SQL translation error loudly.
- **`generate sql` types its literals.** WHERE/SET values were always quoted
  as strings (`n > '15'`, fragile: true for `'9' > '15'` as strings, false as
  numbers — DuckDB's column-type coercion usually hid it). Numeric and boolean
  tokens are now bare (`n > 15`, `active = TRUE`); strings keep quotes.
- **`contains` documented correctly as an operator.** `ssql functions`, a
  `where` example, and `doc/EXPRESSIONS.md` all showed `contains(email, "@")`,
  which is an expr-lang **parse error** (it's an infix operator: `email
  contains "@"`). All fixed; `hasPrefix`/`hasSuffix` remain the call-form
  equivalents.

### Testing
- **Permutation gate: `TestPipelinePermutations`.** Enumerates every ordered
  pair of {where, sort, limit, group-by, distinct} (19 two-stage pipelines)
  and runs each through all equivalence lanes — orderings are cheap to
  enumerate mechanically, so the stage-order bug class is now tested
  exhaustively at pair level instead of case-by-case. It caught the
  repeated-command variable collision on its first run.
- **DuckDB is now the sixth equivalence lane.** `TestPipelineEquivalence` runs
  `generate sql` output through `duckdb -json` and asserts it matches every
  other lane — an independent second-engine oracle that shares no code with
  ssql, so unanimous-but-wrong Go lanes can't fool it. Gated on a `duckdb`
  binary (PATH or `~/.local/bin`); normalises DuckDB's HUGEINT-as-JSON-string
  rendering. New discriminating cases `where_expr` and `update_set_expr` —
  both watched failing against the pre-fix translator (parse error and silent
  multiset diff respectively).

## [v4.55.0] - 2026-07-01

### New Features
- **Decluttered flag completion** (autocli v4.12.0). A broad `ssql <cmd> -<TAB>`
  now foregrounds that command's own options instead of a wall of aliases,
  inherited root globals, and the full `-help`/`-man`/`-completion-script` set.
  Only a flag's primary name shows on a broad prefix; aliases (`-dt`), inherited
  globals (`-verbose`), and meta built-ins appear only when the typed prefix
  matches them, and help collapses to a single `--help`. Nothing that completed
  before stops completing. Example: `from csv -<TAB>` → `-default-type -generate
  -merge-schemas -source -type -unordered --help`.

### Bug Fixes
- **`top` on a string field now ranks correctly in ALL paths.** v4.54.0 fixed
  CLI execution and typed codegen; this fixes the two that were missed:
  - **record-mode `generate go`** emitted a numeric-only key
    (`ssql.BottomBy(…, float64 GetOr(f, 0.0))`) that coerced every string to 0,
    so it returned arbitrary rows — now `ssql.BottomByFunc` + `ssql.CompareAny`,
    matching execution and typed.
  - **`generate sql`** `translateTop` looked for the long-removed `-by` flag (so
    it never emitted `ORDER BY`) and treated the first arg as `N` (so `-asc`
    became `LIMIT -asc`). Now emits `ORDER BY FIELD DESC|ASC LIMIT N`.

### Testing
- **N-way differential equivalence harness** (`TestPipelineEquivalence`). Runs
  each pipeline through every result-producing lane — exec, `generate go`
  record/typed/parallel, and `generate ssql` — and asserts byte-identical
  normalised output (canonical JSONL; column-order and int/float normalised;
  ordered-list when the pipeline defines order, else multiset), with golden
  oracles on shuffled fixtures. Catches "correct in mode X, silently wrong in
  mode Y" bugs the substring corpus can miss.

## [v4.54.1] - 2026-06-30

### Bug Fixes
- **Typed `to table` now honours `-max-width`.** The typed/parallel `generate go`
  path emitted `typed.WriteTableToWriter` with no width cap, so it ignored
  `-max-width` and never truncated — diverging from record mode (default 50).
  Long cells now truncate identically (`value…`) in both modes.
  `typed.WriteTableToWriter` / `WriteTableSelectedToWriter` gained an optional
  variadic `maxWidth ...int` (back-compatible: no argument means no truncation,
  so previously-generated code is unaffected).

## [v4.54.0] - 2026-06-30

### Bug Fixes
- **`top` now ranks by the field's natural type.** Previously `top` keyed every
  value through a numeric coercion that returned 0 for any non-number, so
  `top -field <string>` silently returned arbitrary rows instead of the
  lexicographic top-N. It now ranks with `ssql.CompareAny` (numeric when both
  values are numbers, lexicographic otherwise) — the same comparator `sort`
  uses — so execution matches the typed `generate go` output. New comparator-
  based `ssql.TopByFunc` / `ssql.BottomByFunc` (bounded heap, O(N·log K)) back
  this.

### Changed
- **The internal `_row_number` field is gone.** `from csv` / `from xlsx` no
  longer attach a hidden `_row_number` column (added at read time since the
  first commit). It leaked into `to table` / `to csv` / `to json` output and
  diverged from typed mode (which never had it); record and typed output now
  match. If you relied on it to recover input order, use `window -row-number`
  instead.

### New Features
- **`generate go -time`** (and **Alt-r**) report compile and run wall-clock
  times. `… | ssql generate go -run -time` prints `[ssql: compiled in …, ran in
  …]` to stderr (never mixing into stdout data); the Alt-r key binding shows it
  inline on success. Compile and run are timed separately so the run figure is
  the compiled pipeline's real speed.

## [v4.53.0] - 2026-06-30

### New Features
- **Heap-based top-k in typed mode.** `typed.TopBy` / `typed.BottomBy` (bounded
  heap of size n: **O(N·log n)** time, **O(n)** memory) are the typed analogues
  of `ssql.TopBy` / `ssql.BottomBy`, plus parallel forms `typed.TopByParallel` /
  `typed.BottomByParallel` that keep a per-shard heap over a `Stream[T]` and
  merge the survivors. The `top` CLI command's typed/parallel codegen now emits
  these instead of desugaring to a full `SortByDesc` + `Limit` (O(N·log N),
  O(N) memory). The fragment is no longer `SerialOnly` — `from | top` stays
  fully parallel via the per-shard-heap reduction instead of collapsing to
  serial.

### Improvements
- **`generate go -mode` now Tab-completes** to `record` / `typed` (it had no
  completer at all, so Tab offered nothing). `parallel` is omitted as a
  deprecated alias for `typed`.

## [v4.52.2] - 2026-06-30

### Documentation
- **Docs: `typed` and `parallel` are the same mode.** The typed tutorial framed
  `SSQL_MODE=parallel` as a separate "switch the env var for more speed" mode;
  since v4.40 the `typed` planner auto-emits the parallel form when reachable
  and `parallel` is a deprecated alias. Updated the typed tutorial, the typed
  reference, and the README benchmark labels.

## [v4.52.1] - 2026-06-30

### Documentation
- **README + codelab now showcase the interactive shell experience** — the
  `Ctrl-O` / `Alt-h` / `Alt-g` / `Alt-r` / `Ctrl-T` / `Alt-H` key bindings,
  `eval "$(ssql -shell-init)"`, and the `ssql functions` / `ssql conventions`
  reference commands (previously undocumented in the README).

## [v4.52.0] - 2026-06-29

### New Features
- **`ssql conventions`** — an in-binary reference for cross-cutting system
  semantics that span commands and tend to surprise (and that no single
  command's `-help` covers). Categories + `-category <evaluation|data|pipeline|
  codegen>` for detail; sibling of `ssql functions`. Entry #1 documents the
  `update` assignment semantics: every `-set`/`-set-expr`/`-if` in one `update`
  sees the **original** row (SQL `SET` semantics) — pipe to sequence.

### Improvements
- **Dispatcher commands now list their subcommands in `-help` and `-man`.**
  `ssql to -help` (and `from`, `generate`, …) previously showed no hint that
  `to table`, `to csv`, … exist — now a `COMMANDS:` section lists them, USAGE
  shows `<COMMAND>`, and the misleading "does not support clauses" is gone.
  `ssql to table -help` also renders the full path ("ssql to table", not
  "ssql table"). Requires autocli ≥ v4.11.0.

## [v4.51.2] - 2026-06-27

### New Features (interactive help)
- **Alt-h shows the expression-function reference on an expression argument.**
  When the cursor is on an `-if-expr` / `-set-expr` / `-expr` / `-stream-expr`
  expression (not the field name, result-name, or flag itself), Alt-h appends
  the full function listing (the same content as `ssql functions`) below the
  flag help — so you can see every available function without leaving the line.
  Detection is precise per command (`exprArgAtCursor`, unit-tested); the
  listing is a single source of truth (`FunctionsReference`) shared with the
  `ssql functions` command. Also fixes the Alt-h argument marker (`→`) to point
  at the expression on a trailing space, instead of mis-marking the field.

## [v4.51.1] - 2026-06-27

### New Features / Improvements (shell integration)
- **`ssql -shell-init`** — one line enables everything (completion + all
  keybindings + `ssqlgen`): `eval "$(ssql -shell-init)"` in `~/.bashrc`. Driven
  by a single `ShellIntegrations` source-of-truth table, so future integrations
  are picked up automatically; a drift test fails if a new emitter isn't added.
  The bare-`ssql` hint now recommends `-shell-init` first, then lists the
  individual flags.
- **Keybindings surface errors in a subwindow.** When **Alt-g** (show generated
  Go) or **Alt-r** (compile-and-run) can't generate, compile, or run, the error
  now shows in the popup (or inline outside tmux) instead of doing nothing /
  scrolling past. Alt-r still streams successful output inline; only failures
  pop up. A shared `_ssql_clean_err` strips the redundant per-stage re-reports
  so a pipeline with two real errors shows both — not a wall of duplicates.
  **Alt-h** likewise no longer flashes empty on failure.

## [v4.51.0] - 2026-06-24

### New Features / Fixes (interactive completion)
- **Process-substitution-aware Ctrl-O field completion + Alt-h help.** The
  keybindings used to split the line on the last `|` (`${line%|*}` /
  `${line##*|}`), which isn't paren-aware — a `|` *inside* a `<(ssql … | ssql …)`
  process substitution was mistaken for a top-level pipe and produced a
  malformed upstream (silent no-op). The split now happens in Go
  (`cursor_context.go`, paren-aware, unit-tested) behind two protocol flags:
  - `ssql -complete-source "<line>"` — which command's `SSQL_MODE=schema` output
    drives field completion at the cursor; and
  - `ssql -cursor-stage "<line>"` — the current stage, for `-help-at`.
- **Join right-side field completion (new).** Ctrl-O on a join's right-side
  field — the 2nd arg of `-on` (`-on <left> <RIGHT>`) or the 1st arg of `-as`
  (`-as <RIGHT> <new>`) — now completes from the join's `<(ssql from …)>` source
  rather than the upstream pipeline. Clause separators (`+`/`-`) reset the slot
  tracking, so multi-lookup joins complete every field. Cursor *inside* a
  `<(…)>` completes from that procsub's own internal upstream.
  - Real-pty coverage `TestFieldProcsubPTY` (emacs + vi); parsing exhaustively
    unit-tested in `cursor_context_test.go`.

## [v4.50.1] - 2026-06-23

### Bug Fixes
- **Typed codegen: projection variable-name collision.** A pipeline where two
  stages project to a derived struct — e.g. `include … | group-by FIELD` (a
  no-aggregation group-by projects to its keys, like an include), or two
  `include`s — generated two `included :=` statements, so `go build` failed
  with "no new variables on left side of :=" and a type mismatch. This broke
  the **Alt-r** run-typed binding and `generate go`/`-run` in typed mode for
  such pipelines (record mode and interpreted execution were unaffected).
  Projection output names are now made unique against the upstream fragment
  stream (`uniqueVarName`), and group-by threads the chosen name into its
  `Distinct`. Regression: corpus case `include_then_groupby` (all three modes).

## [v4.50.0] - 2026-06-23

### Changed (completion behavior)
- **Honest field-name Tab completion.** The cross-pipe field-NAME cache (the
  `AUTOCLI_FIELDS` env mechanism) is removed — it snapshotted a source header
  and went stale on `rename`/`group-by`/`join`, confidently completing the
  WRONG names. Field names across a pipe now come from the **live** schema via
  **Ctrl-O** (`ssql -field-keybinding`, which runs `SSQL_MODE=schema | generate
  schema`). At a field position Tab can't resolve it inserts a self-documenting
  **`Use-Ctrl-O`** placeholder; pressing **Ctrl-O** deletes it and completes
  for real. Requires autocli ≥ v4.10.0.
  - **Field VALUE completion is unchanged** — `-if dept eq <TAB>` still samples
    real values from the source file (via `AUTOCLI_CACHE_FILE`, a separate
    cache that was never stale).
  - Removed the now-pointless SSH header round-trip and catalog metadata-column
    directive (both only fed the deleted name cache).

### New Features
- **`Alt-g` (`ssql -code-keybinding`)** — show the typed Go the pipeline on the
  line generates, in a popup/inline, without running it. The inspection
  sibling of Alt-r; reads no data, no compile. Listed in the Alt-H cheat-sheet
  and bare-`ssql`.

### Internal
- Single-source-of-truth `KeyBindings` table (`commands/keybindings.go`) now
  generates the Alt-H cheat-sheet; `TestKeyBindingsInSync` scans every emitter
  script and fails if a bound key drifts from the table. Shared popup-display
  fragment between the help and code bindings.

## [v4.49.1] - 2026-06-23

### New Features
- **Convert-to-typed-and-run key binding (Alt-r).** `ssql -run-keybinding`
  emits a `bind -x` binding that compiles the ssql pipeline on the line as
  typed Go and runs it (via `generate go -run`) — the compiled-native result
  without losing the line you're editing. Output streams inline. The win is
  speed on large inputs. Needs a Go toolchain on PATH; fails loudly otherwise.
- **Key-binding cheat-sheet (Alt-H).** `ssql -help-keybinding` now also binds
  Alt-H (Alt-Shift-h) to a popup/inline list of the whole ssql key-binding
  family (Ctrl-O, Ctrl-T, Alt-r, Alt-h, Alt-H), for rediscovery at the prompt.

### Improvements
- Help popup (`-help-keybinding`): the pager now shows a bare `:` prompt
  instead of the temp-file path, and the popup is clamped to the client size
  so it no longer errors "width/height too large" in small terminals.

### Bug Fixes
- **`generate ssql` parquet column pruning** no longer emits phantom source
  columns for fields *produced* by `group-by` (e.g. a `-count` result named
  `count`). The downstream-field scan now stops at the group-by schema barrier
  — the source only needs the fields read up to and including the group-by.
  Previously this produced a misleading `-columns count` and, in the `generate
  go` path, an invalid projection of a column the file does not contain.

## [v4.49.0] - 2026-06-22

### New Features
- **Help-at-cursor key binding.** `ssql -help-keybinding` emits a `bind -x`
  binding (default **Alt-h**) that shows contextual help for the flag or
  command under the cursor — what it does and what arguments it expects —
  without disturbing the line:

  ```bash
  eval "$(ssql -help-keybinding)"         # add to ~/.bashrc
  # cursor on a flag, press Alt-h:
  ssql from data.csv | ssql group-by dept -sum salary
  #   → -sum, -s  field result-name
  #         Sum field values (field name, result name)
  ```

  The third member of the READLINE_LINE action family (Ctrl-O field
  completion, Ctrl-T optimise, Alt-h help). Help text comes from the new
  autocli `Command.HelpAt(args, pos)` primitive via the `-help-at` protocol
  flag (parallel to `-complete`); it reads only the command tree, so it's
  instant. Inside tmux it renders in a `display-popup` overlay, otherwise
  inline. Generalised into autocli so any autocli CLI can offer it. See
  `doc/research/interactive-help-at-cursor.md`.

### Dependencies
- Bumped `github.com/rosscartlidge/autocli/v4` to **v4.9.0**, which adds the
  `Command.HelpAt(args, pos)` primitive and the `-help-at` protocol flag that
  the help-at-cursor binding is built on.

## [v4.48.0] - 2026-06-20

### New Features
- **In-situ pipeline optimisation key binding.** `ssql -optimise-keybinding`
  emits a `bind -x` binding (default **Ctrl-T**) that rewrites the ssql
  pipeline on the readline line to its optimised form — the same rewrites
  as `generate ssql` (merge adjacent `where`s, `sort … | limit` → `top`,
  push filters into `from ssh`, column projection, …):

  ```bash
  eval "$(ssql -optimise-keybinding)"     # add to ~/.bashrc
  # type a pipeline, press Ctrl-T:
  ssql from x.csv | ssql where -if a gt 1 | ssql where -if b eq y | ssql sort -desc s | ssql limit 5
  #   → ssql from x.csv | ssql where -if b eq y -if a gt 1 | ssql top 5 -field s
  ```

  Runs the line through `generate ssql` under `SSQL_MODE=record`, so it
  reads no data (operates on the codegen fragment stream) — instant even
  on huge files. Replaces the line in place; undo with Ctrl-_ (emacs) or
  `u` (vi). Single key bound in emacs/vi-insert/vi-command, real-pty
  tested. The bare `ssql` hint lists it alongside the other integrations.

## [v4.47.4] - 2026-06-18

### Changed
- The bare `ssql` (no subcommand) hint now lists all three shell
  integrations together — `-completion-script`, `-field-keybinding`, and
  `-shell-helpers` (the `ssqlgen` codegen wrapper, which was previously
  undocumented for users). Also documented `ssqlgen` in the CLI codelab's
  Code Generation section.

## [v4.47.3] - 2026-06-18

### Changed
- The bare `ssql` (no subcommand) hint now also advertises the field
  keybinding (`eval "$(ssql -field-keybinding)"` → Ctrl-O), alongside the
  existing `-completion-script` line.

## [v4.47.2] - 2026-06-18

### Changed
- **`-field-keybinding` now binds a single key, `Ctrl-O`, instead of the
  `Ctrl-X Ctrl-F` chord.** A two-key chord depends on readline's
  `keyseq-timeout`, which vi users routinely lower for a snappy `Esc` —
  so the chord intermittently self-inserted as `^X^F` unless typed very
  fast. A single key has no timeout dependency and behaves identically in
  emacs and vi. (fzf uses single keys for the same reason.) Rebind by
  editing the `bind` lines the command emits. pty-verified in emacs and vi
  with a low `keyseq-timeout`.

## [v4.47.1] - 2026-06-18

### Fixes
- **`-field-keybinding` now works in vi editing mode too.** A bare
  `bind -x` installs only into the keymap active when sourced, so the
  Ctrl-X Ctrl-F binding was invisible to `set -o vi` users (the keys
  self-inserted as `^X^F`). The emitted script now binds into the emacs,
  vi-insert, and vi-command keymaps. pty-verified in both modes.

## [v4.47.0] - 2026-06-18

### New Features
- **Pipeline-aware field completion in bash, via a key binding.** v4.46.2
  established that bash *Tab* completion can't see the upstream pipeline
  (bash scopes a completion function to the current command). A `bind -x`
  key binding *can* — it reads `READLINE_LINE`, which holds the whole
  line. Install it:

  ```bash
  eval "$(ssql -field-keybinding)"      # add to ~/.bashrc
  ```

  Then inside a pipeline, at a field position, press **Ctrl-X Ctrl-F**:

  ```bash
  ssql from data.csv | ssql rename -as name person | ssql group-by <C-x C-f>
  #   → completes from  person dept …   (the upstream schema, renames and all)
  ```

  It runs the upstream under `SSQL_MODE=schema` (sources read only the
  header — near-instant, even on huge files) and completes the field:
  unique prefixes complete in place with a trailing space, ambiguous ones
  extend to the common prefix and list the candidates. Tab is untouched;
  rebind the chord by editing the emitted `bind` line. pty-verified.

## [v4.46.2] - 2026-06-18

### Changed
- **Corrected the v4.46.0/.1 claim that pipeline-aware tab completion
  works in bash.** It does not, and cannot via a completion function:
  bash scopes `COMP_LINE`/`COMP_WORDS` to the command under the cursor —
  the stage *after* the last pipe — so the upstream pipeline is invisible
  to a `complete -F` function (verified with a pty; see
  doc/research/bash-pipeline-completion-options.md). The `ssql
  -completion-script` schema wrapper has been **removed** (it was a no-op
  for pipes); `-completion-script` is again autocli's, which still gives
  command, flag, and single-command field completion (`ssql from data.csv
  -if <TAB>`). **Pipeline-aware completion remains fully working in `ssql
  serve`**, and `SSQL_MODE=schema` + `ssql generate schema` remain as a
  scriptable way to get a pipeline's output schema. A `bind -x` approach
  that *can* do bash pipeline completion (it reads `READLINE_LINE`, which
  has the full line) is pty-validated and documented for a future release.
- Docs updated accordingly (CHANGELOG v4.46.0 entry, cli-codelab).

## [v4.46.1] - 2026-06-17

### Fixes
- **bash pipeline-aware completion now actually fires.** The
  `_ssql_schema_complete` wrapper (from `ssql -completion-script`) read
  the upstream pipeline from `COMP_WORDS`, but bash scopes `COMP_WORDS`
  to the command under the cursor — the stage after the last pipe — so
  the upstream was invisible and completion silently fell back to
  autocli's (stale) field cache. It now parses `COMP_LINE`/`COMP_POINT`.
  Also fixes `doc/cli-codelab.md`, which referenced a non-existent
  `-bash-completion` flag (the real one is `-completion-script`).

## [v4.46.0] - 2026-06-17

### New Features
- **Pipeline-aware tab completion in `ssql serve`.** At the prompt,
  completing a field position now offers the schema flowing in from the
  upstream pipeline, not stale columns:

  ```
  > from-loaded | group-by <TAB>                       name  dept  salary
  > from-loaded | rename name person | group-by <TAB>  person  dept  salary
  > from-loaded | exclude salary | group-by <TAB>      name  dept
  ```

  Each serve command declares a schema rule (`from-loaded` reads the
  loaded schema; `rename`/`include`/`exclude`/`update`/`group-by`/
  `window` transform field names; `pivot` is undeterminable; the rest
  are identity). The session walks the upstream stages through these
  rules and seeds the result into completion. Built on autocli v4.8.0
  (`FieldsFromFlag` chains an upstream-fields completer), shell v0.4.0
  (`SchemaWalk` hook), and ssh v0.1.13 (`SchemaWalk` passthrough).
  See doc/research/schema-aware-completion.md.

- **`SSQL_MODE=schema` — compute a pipeline's output schema without
  reading data.** Each command, run under `SSQL_MODE=schema`, transforms a
  schema header instead of data (near-zero cost — sources read only the
  header), and a terminal `ssql generate schema` prints the resulting
  field list:

  ```
  (export SSQL_MODE=schema; ssql from data.csv | ssql group-by dept -count n) | ssql generate schema
    → dept
      n
  ```

  Sources `from csv/tsv/json[l]` and transforms reuse the same per-command
  rules as serve's in-process completion. (**Correction, see v4.46.2:**
  v4.46.0 also shipped a `ssql -completion-script` wrapper claiming this
  drove *bash tab completion* across pipes. It does not — bash scopes a
  completion function to the current command, so the upstream is invisible.
  Pipeline-aware completion is serve-only; the wrapper was removed in
  v4.46.2.)

### Changed
- **Code-generation mode is now selected by `SSQL_MODE`** (`record` /
  `typed` / `parallel`), replacing `SSQLGO` as the canonical variable.
  `SSQLGO` continues to work as a **deprecated alias** — existing
  scripts and `(export SSQLGO=…; …) | ssql generate go` pipelines are
  unaffected. When both are set, `SSQL_MODE` wins. `SSQLGO=1` /
  `SSQLGO=true` remain record-mode aliases. All examples, generated-code
  provenance comments, and the `ssqlgen` shell helper now emit
  `SSQL_MODE`. First slice of the `SSQL_MODE=schema` pipeline-aware
  completion work (see doc/research/schema-aware-completion.md §0).

## [v4.45.0] - 2026-05-20

### New Features
- **Position 2 pipes in `ssql serve`.** Operators can now compose
  pipelines at the prompt just like at a bash shell:

  ```
  > from-loaded | where -if dept eq Engineering | to table
  > from-loaded | group-by dept -avg salary mean | sort -desc mean | limit 5
  ```

  All standard transforms (`count`, `limit`, `sort`, `group-by`,
  `pivot`, `window`, …) compose over the in-memory dataset. Stages
  are connected with `io.Pipe` and run one goroutine each, mirroring
  the bash pipeline model. Tab completion after `|` now offers the
  next stage's subcommands rather than the upstream command's flags.

### Fixes
- **`to table` now honours the command's stdout in serve pipes.**
  `DisplayTable` / `DisplayTableWithFields` hardcoded `os.Stdout`, so
  table output vanished inside a serve pipeline. Added writer-accepting
  `DisplayTableTo` / `DisplayTableWithFieldsTo` variants in `io.go`;
  `to table` passes `ctx.Stdout()`.
- **Early-exit pipelines no longer error.** `… | limit 3 | to table`
  finishes once `limit` stops reading; the upstream stages hit closed
  pipe write-ends. `io.ErrClosedPipe` is now suppressed in the shell
  pipeline runner, matching the Unix SIGPIPE convention.
- **Ctrl-C cancels the line instead of killing the SSH session.**
  `x/term` returns `io.EOF` on Ctrl-C without consuming the `0x03`,
  so the next `ReadLine` saw the stuck byte and exited. The reader now
  translates `0x03` → `0x0d` in-stream; the shell discards the partial
  line with a `^C` banner and continues.
- **Bare transforms no longer hang.** Typing a transform (e.g.
  `where -if …`) without a `from-loaded |` upstream used to wire the
  keyboard into the command's stdin and block. Single commands and
  pipeline stage 0 now read from an empty reader, degrading gracefully
  to zero-record processing — same as `where < /dev/null`.

### Stack upgrades
- `github.com/rosscartlidge/autocli/shell` → v0.3.1

## [v4.44.6] - 2026-05-19

### Fixes
- **SSH window size now propagates to the terminal.** `ssql serve`
  sessions used to wrap lines at a hardcoded 80 cols regardless of
  the operator's actual terminal width. Now `autocli/ssh` parses
  `pty-req` (initial size) and `window-change` (live updates) SSH
  payloads, pushes `(cols, rows)` through `shell.Options.ResizeChan`,
  and `shell.Serve` calls `Terminal.SetSize` for each update. Wide
  rows in `head -t` and `to table` render correctly on wide
  terminals; resizing the terminal mid-session takes effect on the
  next prompt redraw.

### Stack upgrades
- `github.com/rosscartlidge/autocli/shell` → v0.2.2
- `github.com/rosscartlidge/autocli/ssh` → v0.1.11

## [v4.44.5] - 2026-05-18

### New Features
- **`:set` at the `ssql serve` prompt is now a generic settings
  interface.** First setting wired: `head-default-rows`. Operators
  tune the default row count for `head` at runtime without
  reconnecting:

  ```
  > :set
    head-default-rows = 10
                        (default row count for `head` when -n isn't passed)
  > :set head-default-rows 3
  head-default-rows = 3
  > head        # now returns 3 rows by default
  > head -n 5   # explicit -n still overrides
  ```

  Underlying mechanism is `autocli/shell` v0.2.1's Settings
  registry — services supply `[]shell.Setting{Name, Description,
  Get, Set}` and the shell handles the UX (listing, read, write,
  invalid-value feedback).

### Stack upgrades
- `github.com/rosscartlidge/autocli/shell` → v0.2.1
- `github.com/rosscartlidge/autocli/ssh` → v0.1.10

## [v4.44.4] - 2026-05-15

### Stack upgrades
- **autocli/shell migrated from `chzyer/readline` to `golang.org/x/term`**
  (shell v0.2.0). Three bugs in two weeks all of the same shape —
  `chzyer/readline` assumes `os.Stdin` even when given a different
  `Config.Stdin` — drove the rewrite. `x/term` is designed for the
  embedded-driver case (it's what `crypto/ssh`'s own shell example
  uses), takes an explicit `io.ReadWriter`, and never touches
  `os.Stdin` behind your back.

### Behaviour changes inherited from shell v0.2.0
- **No vi mode.** `golang.org/x/term` is emacs-only. `:set vi` at the
  serve prompt is now accepted-but-inactive (deprecation notice on
  invocation). Operators who really need vi can run their editor of
  choice; the shell prompt itself is emacs-keybindings.
- **No Ctrl-R reverse-incremental-search.** Up/Down arrows browse
  history, but no incremental search.
- **`prefs.json` is no longer written.** The only thing it persisted
  was the vi/emacs choice; that's gone. `-session-dir` still
  controls per-user history file.

### Stack
- `github.com/rosscartlidge/autocli/shell` → v0.2.0
- `github.com/rosscartlidge/autocli/ssh` → v0.1.8

## [v4.44.3] - 2026-05-15

### Fixes
- **Ctrl-C now actually kills `ssql serve` when SSH sessions are open**
  (autocli/shell v0.1.5). Same shape of root cause as the earlier
  `SetVimMode` race: `chzyer/readline.MakeRaw` is hardcoded to call
  on `syscall.Stdin` (FD 0) regardless of what `Config.Stdin` was
  passed. When an SSH session connected, readline put the *server
  process's controlling terminal* into raw mode, which disables
  ISIG, which made Ctrl-C in that terminal stop generating SIGINT
  (it just became a literal byte). `kill -INT` worked because it
  bypasses the tty driver entirely.

  Fix: when `shell.Options.Stdin` is not `os.Stdin` (i.e. we're
  driving readline from an SSH channel or any other non-tty
  source), `shell.Serve` now installs no-op `FuncMakeRaw` /
  `FuncExitRaw` on the readline config. SSH client manages its
  own terminal; the server has no business touching termios on
  the host. Local autocli/shell usage (real `os.Stdin`) is
  unchanged.

### Stack upgrades
- `github.com/rosscartlidge/autocli/shell` → v0.1.5
- `github.com/rosscartlidge/autocli/ssh` → v0.1.7

## [v4.44.2] - 2026-05-14

### New Features
- **`-session-dir` flag on `ssql serve`** — persist per-user shell
  state across reconnects. Wires into autocli/ssh's `HistoryDir`,
  which now also stores per-user editor preferences alongside command
  history. Empty (default) = no persistence.

### Fixes
- **`:set vi` / `:set emacs` actually persists** (autocli/shell v0.1.4).
  Previously bookkeeping flipped but readline stayed in the original
  mode and the next session re-read the autocli/ssh-level default —
  `:set` was a functional no-op. Now `:set` writes
  `$session-dir/$user/prefs.json` and the next session reads it back.
  Operator workflow:
  ```
  $ ssh -p 2222 alice@host
  > :set vi
  editing-mode: vi
  (saved — takes effect on next session)
  > :exit
  $ ssh -p 2222 alice@host
  > # vi keybindings active — <Esc>h moves cursor left, etc.
  ```
  Runtime in-session switch still blocked on the upstream
  `chzyer/readline.SetVimMode` race; reconnect is required.

- **Completion fixes** (autocli v4.6.1 + shell v0.1.3):
  `-h<TAB>` at the prompt now completes to `-help` (was missing the
  built-in flags at the root level). `to <TAB>` correctly suggests
  child subcommand `table` instead of re-echoing the parent `to`.

### Stack upgrades
- `github.com/rosscartlidge/autocli/v4` → v4.6.1
- `github.com/rosscartlidge/autocli/shell` → v0.1.4
- `github.com/rosscartlidge/autocli/ssh` → v0.1.6

## [v4.44.1] - 2026-05-14

### New Features
- **`ssql serve`: `to table` subcommand** — sink-style command symmetric
  to the regular ssql CLI's `to table`. Renders the loaded dataset as a
  fixed-width text table. Default prints all rows; `-n N` caps. Sits
  alongside `head -t` which previews the first N as a table.

### Fixes
- **Ctrl-C now exits `ssql serve` immediately when sessions are open**
  (autocli/ssh v0.1.4). Previously a connected SSH session sitting in
  `readline.Readline()` held the server in its 5-second grace-timeout
  window after Ctrl-C. The server's force-close path now closes
  active SSH connections when its context cancels — sessions disconnect
  immediately, the operator sees their `ssh` exit, and the server
  returns. Behaviour change for callers, but matches what users expect
  from Ctrl-C on a server console.

### Stack upgrades
- `github.com/rosscartlidge/autocli/v4` → v4.6.0
  (`ErrUnknownCommand` + `GenerateHelpEmbedded`)
- `github.com/rosscartlidge/autocli/shell` → v0.1.2
  (intercept `-help`, friendly unknown-command message, scoped `:help`)
- `github.com/rosscartlidge/autocli/ssh` → v0.1.4
  (CRLF translation for SSH-PTY sessions; force-close active sessions
  on ctx-cancel)

## [v4.44.0] - 2026-05-13

### New Features
- **`ssql serve` subcommand**: SSH-accessible operator console for an
  in-memory dataset. Load a CSV/TSV/JSON/JSONL once at startup, then
  accept SSH connections that run commands against the loaded data
  with zero per-query startup cost.

  ```bash
  ssql serve data.csv -listen :2222 \
      -host-key ./host_key \
      -authorized-keys ./authorized_keys
  ```

  Operator workflow:
  ```
  $ ssh -p 2222 alice@host
  > sta<TAB>tus
  > status
  uptime:  3h17m
  path:    data.csv
  rows:    87123421
  > schema
    name    string
    age     int
    ...
  > head -t -n 5
  ... table ...
  > :exit
  ```

  Built on the Phase A-C autocli-shell stack:
  - `github.com/rosscartlidge/autocli/v4` v4.5.0 (engine split)
  - `github.com/rosscartlidge/autocli/shell` v0.1.1 (readline driver)
  - `github.com/rosscartlidge/autocli/ssh` v0.1.0 (SSH server)

  Commands in v0: `status`, `schema`, `count`, `head [-n N] [-t]`.
  Future versions add pipelines (`from-loaded | where … | to table`),
  `let $name = pipeline` for named intermediates, `reload`, GPU-aware
  per-shard dispatch.

  Behind the `!slim` build tag because it pulls in `crypto/ssh` and
  `chzyer/readline`. Slim builds (WASM, WebVM playground) error
  clearly if `serve` is invoked.

## [v4.43.1] - 2026-05-08

### New Features
- **Catalog hostname-aware local routing**: `from catalog` now treats a
  `host` column matching the local machine's `os.Hostname()` (in addition
  to the literal `local`/`localhost` sentinels) as local. Catalog CSVs are
  portable across hosts — a row with `host=derra` runs locally on `derra`
  and via ssh from anywhere else, no rewriting per machine. Public helper
  `ssql.IsLocalHost(host)` exposes the predicate; applies symmetrically to
  the v4.27 CLI baseline (`ProcessCatalogShards`) and the v4.43
  codegen-symmetric path (`ProcessCatalogShardsRemoteGo`).

## [v4.43.0] - 2026-05-07

### New Features
- **Catalog remote-Go execution**: extends the v4.42 codegen-symmetric ssh
  pushdown to `from catalog`. Each shard host runs the same mode the local
  pipeline runs in (record / typed-parallel). Per-shard `.ssql` script is
  built at runtime from the embedded template, shipped via ssh stdin, and
  run with stock `ssql generate go -script -mode $mode -run`. Shards run
  concurrently by default; results merge to local stdout.
  - `ssql.ProcessCatalogShardsRemoteGo(entries, requireVersion, pushdownGroups, mode, shardField, opts)` — public orchestrator (returns `iter.Seq[Record]`).
  - `-shard-order completion` (default, low memory) or `catalog` (deterministic, buffers per shard).
  - `-shard-concurrency N` opt-in cap (default 0 = uncapped).
  - `-keep-going` opt-out of fail-fast (default: first shard error cancels remaining).
  - End-to-end byte-identical results across CLI baseline, SSQLGO=record, SSQLGO=typed.

- **Auto-emitted `# require: vX.Y.Z` directive**: every generated `.ssql`
  script gets a `# require: v$localVersion` header so remote `ssql generate
  go -script` can pre-flight check version skew before any records flow.
  Single clear error on stale shards instead of a cascade of symptoms.

### Fixes
- **Typed JSONL fallback Stream→Serial**: `(SSQLGO=typed; ...) | ssql
  generate go -run` against pipelines without an explicit sink now emits
  `for v := range stream.Serial()` when the last fragment produces
  `Stream[T]`. Previously emitted `for v := range stream` which fails to
  compile (Stream is a struct, not a range func). Affects every typed
  pipeline shipping JSONL — including the new catalog remote-Go path.
- **Absolute remote paths**: `from ssh -- ...` and `from catalog --` now
  invoke `/usr/bin/ssql` on the remote rather than bare `ssql`. Avoids
  PATH manipulation and ensures the deployed binary is the one used.

## [v4.27.0] - 2026-03-13

### New Features
- **`from ssh` command**: Read remote files via SSH
  - `ssql from ssh HOST PATH` reads a remote file and streams records locally
  - `-gpu` flag uses `ssql_gpu` on the remote host for GPU-accelerated reading
  - Push-down filtering with `--` separator: `ssql from ssh HOST PATH -- where -if age gt 25`
  - Multi-step push-down with `+` separator: `-- where -if age gt 25 + group-by service -count cnt`
  - Supports code generation via `-generate` / `SSQLGO=1`

- **`from catalog` command**: Read all shards from a catalog CSV for distributed processing
  - `ssql from catalog shards.csv` reads shards listed in a catalog CSV (`host` and `path` columns required)
  - `-if field op value` for partition pruning (skips irrelevant shards before connecting)
  - Range pruning: catalog columns named `X_from`/`X_to` enable interval overlap pruning with `-if X ge val`
  - Exact-value pruning for non-range catalog columns
  - `-shard-field _shard` adds provenance field (`host:path`) to each record
  - Push-down to each shard with `--` separator: `-- where -if status eq error`
  - Multi-step push-down: `-- where -if status ge 400 + group-by service -count cnt`
  - Supports local shards (`host=local` or `host=localhost`)

## v1.1.0-era changes (historical; header was never version-stamped)

These notes sat under an "Unreleased" heading since the v1 days even
though everything in them shipped long ago (the JoinPredicate
interface change, hash-join optimization, mandatory schema headers).
Retitled 2026-08-18 so release tooling matching "Unreleased" can't
land new entries here by mistake.

### Breaking Changes
- **Mandatory Schema Headers**: `ssql from` now ALWAYS emits schema headers
  - Removed `-schema` flag - schema is now automatic
  - Enables strongly-typed pipelines and future GPU acceleration optimizations
  - No migration needed - downstream commands already handle schema headers
  - **Reason**: Schema information is essential for type-aware operations

- **JOIN API Change**: `JoinPredicate` changed from function type to interface
  - **Migration Required**: Custom join predicates must now use `OnCondition()` wrapper
  - **No Impact**: Code using `OnFields()` or `OnCondition()` remains unchanged
  - **Reason**: Enables hash join optimization for dramatic performance improvements

  **Before (v1.0.x):**
  ```go
  // This will NO LONGER compile:
  var pred ssql.JoinPredicate = func(left, right ssql.Record) bool {
      return left["id"] == right["id"]
  }
  ```

  **After (v1.1.0+):**
  ```go
  // Use OnCondition wrapper:
  pred := ssql.OnCondition(func(left, right ssql.Record) bool {
      return ssql.GetOr(left, "id", "") == ssql.GetOr(right, "id", "")
  })

  // OR use OnFields for automatic optimization:
  pred := ssql.OnFields("id")
  ```

### Performance Improvements
- **Hash Join Optimization**: 3-16x faster joins with `OnFields()`
  - `OnFields()` now uses O(n+m) hash join instead of O(n×m) nested loop
  - Custom predicates via `OnCondition()` still use nested loop (no change in behavior)
  - Applies to all join types: `InnerJoin`, `LeftJoin`, `RightJoin`, `FullJoin`
  - **Benchmark Results (1K×1K records)**:
    - InnerJoin: 3.6x faster (6.7ms vs 24ms)
    - LeftJoin: 3.7x faster (6.7ms vs 24.6ms)
    - Multi-field joins: 16x faster (1.4ms vs 22ms)
  - Automatic optimization - no code changes needed for existing `OnFields()` usage

### New Features
- **`-expr` Code Generation**: `group-by -expr` now supports code generation
  - `SSQLGO=1 ssql group-by dept -expr 'sum(salary * bonus)' total` generates compilable Go code
  - Uses `runtime.EvalBatchAgg()` for expression evaluation in generated code
  - Combined with built-in aggregations: `-count num -expr 'sum(salary)' total`

- Added `KeyExtractor` interface for custom optimized join predicates
  - Advanced users can implement both `JoinPredicate` and `KeyExtractor`
  - Enables custom hash-based join optimizations beyond field equality
  - See documentation for examples

### Fixed
- **Code Generation Error Handling**: Errors now prevent partial code output
  - Added error fragment type to code generation pipeline
  - `generate go` detects errors and fails cleanly instead of outputting broken code
  - Unsupported features now fail fast with clear error messages

### Added
- **Runtime Package**: `cmd/ssql/lib/runtime` for generated code helpers
  - `EvalBatchAgg()` for evaluating aggregation expressions on record groups
  - `ApplyValue()` for type-safe value assignment in generated code
  - Enables `-expr` code generation without duplicating complex logic

- Comprehensive benchmark suite (`join_benchmark_test.go`)
  - Compares hash vs nested loop performance
  - Tests various dataset sizes (100, 1K, 10K records)
  - Includes multi-field join benchmarks

### Internal Changes
- Split join implementations into `*JoinHash` and `*JoinNested` helper functions
- Automatic dispatch based on `KeyExtractor` interface support
- Maintains backward compatibility for all `OnFields()` and `OnCondition()` usage

## [v4.6.2] - 2025-01-15

### Performance Improvements
- **Comprehensive Schema Caching**: Extended schema sharing to all readers
  - `ReadCSVSafeFromReader`: Now shares schema across all records
  - `ReadJSONFastFromReader`: Added schema caching for consecutive records
  - `ReadJSONFastSafeFromReader`: Added schema caching for consecutive records
  - CLI `readJSONLines`: Fixed double schema creation (was calling Freeze twice)
  - Ensures consistent performance across all reading paths

## [v4.6.1] - 2025-01-15

### Performance Improvements
- **JSONL Schema Sharing**: 3x faster pipeline processing
  - Added `ParseJSONLineWithSchema()` for shared-schema JSON parsing
  - CLI's JSONL reader now shares schema from header across all records
  - Eliminates per-record schema creation in `from | group-by` pipelines
  - **Benchmark (14.6M records)**: `from | group-by` 47s → 15.8s

## [v4.6.0] - 2025-01-15

### Performance Improvements
- **CSV Schema Sharing**: 4.1x faster CSV reading
  - Schema created once and shared across all records (was created per-record)
  - Eliminated per-record schema creation, key sorting, and map allocation
  - Use `NewRecordFromSchema()` with pre-computed field index mapping
  - **Benchmark (14.6M records, 1.2GB)**: 43s → 10.4s

## [v4.5.1] - 2025-01-15

### Performance Improvements
- **Ordered JSON Output**: Eliminated reflection in field-ordered JSON output
  - Added `Record.AppendJSONOrdered()` for fast field-ordered JSON encoding
  - Replaced `json.Marshal()` with fast encoding in CLI output paths
  - Added buffer reuse to eliminate per-record allocations
  - **Benchmark**: 43s → 23.5s (1.8x faster)

## [v4.5.0] - 2025-01-15

### Performance Improvements
- **Record Refactor**: Internal representation changed from `map[string]any` to `*Schema + []any`
  - Shared schema across records reduces memory per record
  - O(1) field lookup via schema index map
  - Eliminates per-record map allocation overhead

- **Fast JSON Encoder**: 3x faster, 7x less memory, 2238x fewer allocations
  - Pre-computed JSON field prefixes (`"field":`) stored in schema
  - Direct `[]byte` buffer manipulation with `strconv.AppendInt/AppendFloat`
  - `sync.Pool` buffer reuse eliminates allocation per record
  - New `Record.AppendJSON(buf []byte) []byte` method for zero-copy encoding

- **Fast JSON Decoder**: 3.7x faster, 1.7x less memory, 2x fewer allocations
  - Manual JSON parsing via `ParseJSONLine()` avoids reflection
  - Direct type detection during parsing (int64 vs float64)
  - Streaming scanner with configurable buffer size

### Added
- `Record.AppendJSON()` - Append JSON representation to existing buffer
- `WriteJSONFastToWriter()` / `WriteJSONFast()` - Fast JSON writing functions
- `ReadJSONFastFromReader()` / `ReadJSONFast()` - Fast JSON reading functions
- `ParseJSONLine()` - Manual JSON line parser returning MutableRecord

### Internal Changes
- Schema now stores `jsonPrefixes [][]byte` for pre-computed field prefixes
- `jsonBufferPool` using `sync.Pool` for buffer reuse across records
- CLI `lib/jsonl.go` and `lib/json.go` updated to use fast JSON functions
- Type inference handles both `int64` (fast parser) and `float64` (json.Unmarshal)

## [v4.2.0] - 2025-01-05

### New Features
- **Schema Headers (`-schema` flag)**: Preserve field order and types through CLI pipelines
  - `ssql from data.csv -schema` emits a schema header as first line of JSONL output
  - Schema contains field names in order and their inferred types (string, int, float, bool)
  - Output commands (`to csv`, `to json`, `to table`) use schema for consistent field ordering
  - Solves non-deterministic JSON field order issue in pipelines

### Added
- Schema header format: `{"_schema":{"fields":["name","age"],"types":{"name":"string","age":"int"}}}`
- `ReadJSONLWithSchema()` in lib package for reading JSONL with schema headers
- `WriteJSONLWithSchemaOrdered()` for writing JSONL with schema and field ordering
- `WriteJSONWithFieldOrder()` for ordered JSON/JSONL output
- `InferFromRecordOrdered()` for schema inference with field ordering

### Documentation
- Updated README.md with `-schema` flag example
- Added "Schema Headers" section to CLI tutorial (doc/cli/codelab-cli.md)
- Added "JSONL Schema Headers" section to API reference (doc/api-reference.md)
- Documented all `from` command flags: `-schema`, `-type`, `-default-type`, `-format`

## [v4.1.0] - 2025-01-04

### New Features
- **Custom Aggregation Expressions**: `group-by` now supports `-expr` flag for custom aggregations
  - `ssql group-by region -expr 'sum(revenue) / count()' avg_revenue`
  - Uses expr-lang for powerful aggregation expressions
  - Access group records via `records` variable in expressions

## [v1.0.5] - 2024-11-02

### Changed
- Version management now tied to git tags
- Added embedded version.txt for reliable version tracking
- Improved bash completion with alias support

## [v1.0.0] - 2024-11-01

### Breaking Changes
- Record migrated to encapsulated struct with private fields
- Use `MakeMutableRecord()` builder pattern for record creation
- Access fields via `Get()`, `GetOr()`, `.All()` methods

### Added
- Complete Record encapsulation for better API design
- MutableRecord builder for efficient record construction
- Comprehensive test suite

[v4.27.0]: https://github.com/rosscartlidge/ssql/compare/v4.6.2...v4.27.0
[v4.6.2]: https://github.com/rosscartlidge/ssql/compare/v4.6.1...v4.6.2
[v4.6.1]: https://github.com/rosscartlidge/ssql/compare/v4.6.0...v4.6.1
[v4.6.0]: https://github.com/rosscartlidge/ssql/compare/v4.5.1...v4.6.0
[v4.5.1]: https://github.com/rosscartlidge/ssql/compare/v4.5.0...v4.5.1
[v4.5.0]: https://github.com/rosscartlidge/ssql/compare/v4.2.0...v4.5.0
[v4.2.0]: https://github.com/rosscartlidge/ssql/compare/v4.1.0...v4.2.0
[v4.1.0]: https://github.com/rosscartlidge/ssql/compare/v1.0.5...v4.1.0
[v1.0.5]: https://github.com/rosscartlidge/ssql/compare/v1.0.0...v1.0.5
[v1.0.0]: https://github.com/rosscartlidge/ssql/releases/tag/v1.0.0
