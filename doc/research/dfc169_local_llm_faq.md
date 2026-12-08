# A Dynamic FAQ on a Local Model: Teaching Gemma to Answer for ssql

Reference: DFC169
Created: 2026-11-15
Last modified: 2026-12-08

[Back to Index](./README.md)

Status: phase 1 (the harness and eval) built 2026-11-15; §10 has the results.

## 1. The ask

Ross (2026-11-15): people should be able to ask questions about ssql and get
example pipelines for their own problems without him answering. The FAQ
should be built with an LLM, not written by hand. A hosted frontier model is
not affordable as an open service. The workstation is enough to run one,
though: Ollama, an RTX 5090 Laptop GPU (24 GB), and open models up to
`gemma4:31b`. The challenge: can one of these models be taught to be a good
enough dynamic FAQ?

**Short answer: yes, if we stop asking the model to know ssql and make it
consult ssql.** A 17–19 GB model already writes correct CLI pipelines 15
times out of 15 when given the prompt (DFC043 Appendix E). What it cannot
do is know things it has not been shown, such as the column names in the
user's file, a flag added last week, or whether a feature exists at all.
Those facts have authorities in this repo:
- the commands, through `-spec-json`, `-help-at`, `SSQL_MODE=schema`,
  `conventions` and `functions`;
- the docs, through `scripts/docsearch.sh`;
- the engine, which runs the pipeline and fails loudly.

The design wires the model to those authorities and grades it on what the
authorities say. This is DFC115 ("commands are the authority") applied to a
chatbot.

## 2. What we already have

| Asset | What it gives the FAQ |
|---|---|
| `doc/ai-cli-generation.md` (31 KB, ~9.2 k tokens) | The tuned CLI prompt. Gemma 4 31B scored 15/15 on CLI with it (DFC043 E.2) |
| `doc/ai-code-generation.md` (42 KB) | The Go prompt. Gemma 4 31B scored 13/15 on Go; Go is harder for small models |
| `scripts/testdata/ai-test-cases.md` + `scripts/test-ai-prompts.sh --llm` | A 30-case harness that already runs against Ollama through a wrapper |
| `scripts/docsearch.sh` | Hybrid BM25 plus `nomic-embed-text` retrieval over `doc/`, `claude/` and the journals, already local |
| `ssql -spec-json` (289 KB) | Every command, flag, argument and help text, generated from the grammar |
| `ssql conventions`, `ssql functions` | System-wide semantics and the expression catalog |
| `SSQL_MODE=schema`, `-help-at`, `-complete` | Column names and types of a pipeline's output; help for the word under the cursor |
| The playground (slim wasm) and its `#p=` share links | A sandbox in the visitor's browser that runs a pipeline against `cmd/ssql-playground/data/` with no server-side execution |
| `ssql serve` and its validator (`serve_validate.go`) | An allow-listed server-side runner, if one is ever wanted |

## 3. Measurements on this workstation (2026-11-15)

Ollama with `num_ctx=32768`, `think:false` and temperature 0. The prompt was
the full `ai-cli-generation.md` plus one question.

| Model | VRAM | Prompt of 9,228 tokens | Generation | Cold load |
|---|---|---|---|---|
| `gemma4:26b` (mixture of experts) | 17 GB | 2.6 s | **107 tok/s** | 0.7–20 s |
| `gemma4:31b` (dense) | 19 GB | 9.9 s | 24 tok/s | 8–17 s |

The question was "a pipeline that counts rows per dept in employees.csv":
- 26b: `ssql from employees.csv | ssql group-by department -count n | ssql to table`
- 31b: `ssql from employees.csv | ssql group-by dept -count n | ssql to table`

The column is `dept`. The 26b answer is fluent and wrong, and only running it
shows that. Neither model saw the file. The 31b model was right because the
prompt's examples happen to use `dept`. This one exchange is the design
argument in miniature: **ground the model on the data's schema and verify by
running, never trust fluency.**

**Throughput.** A 400-token answer takes about 4 s on 26b and about 17 s on
31b, after a 3–10 s prompt read. One GPU serves one request at a time, with
queueing. That is fine for an FAQ, but not a free-for-all, so rate limits
are part of the design (§7).

## 4. The design: retrieve, ground, draft, verify, answer

```
question ──► router ──► retrieve (docsearch: top k doc chunks, with file:line)
                   │
                   ├──► ground  (spec-json slice for the commands named;
                   │             conventions/functions if relevant;
                   │             the dataset's schema: playground data, or a
                   │             header the visitor pasted)
                   ▼
                draft  (gemma: answer + pipeline in a fenced block)
                   ▼
                verify (run the pipeline: slim ssql in a jail against the
                   │    playground data, exit code + stderr + first rows;
                   │    on failure, feed ssql's own error back: at most 2 retries)
                   ▼
                answer (prose + verified pipeline + its real output rows
                        + "open in playground" #p= link + doc citations)
```

**Retrieval** reuses docsearch unchanged. The FAQ gets a curated corpus:
- user docs (`doc/*.md`, the codelabs, EXPRESSIONS, troubleshooting);
- the CHANGELOG's recent sections.

Not research DFCs or journals by default. They are full of superseded
plans, and a small model will happily quote a deprecated design as current.
Use DFCs only with the `Deprecated-by` filter, if at all.

**Grounding** is where the 26b error dies:
- the router names the commands the question touches, and the answer's
  context gets those commands' `-spec-json` entries, not all 289 KB;
- the dataset's real header and types come from `SSQL_MODE=schema`.

**Verification** is the step that makes a small model trustworthy. ssql
fails loudly by design. An unknown field lists the available ones, and a
join without a schema header says how to fix it. So the error text is a
better teacher than another paragraph of prompt. A pipeline that does not
run after two corrections is not shown as an answer. The visitor gets the
honest version: "I couldn't make this work; here is the closest I got and
the error."

**Answers carry evidence:**
- the pipeline's actual output rows;
- a playground link that runs it;
- the doc chunks it relied on, with `file:line`.

A reader can check any claim in one click. That is the substitute for the
model being as good as a frontier one.

### 4.0 Two authorities that make answers tight: the help and schema mode

Ross (2026-11-15): "the extensive online help of ssql and the schema
generation might help make tight answers too." They are the two cheapest
authorities, and each fits a different step.

**The help is the grounding.** `ssql CMD -help` is generated from the same
grammar the parser uses. It gives:
- the usage line;
- every flag with its arity and argument names (`-sum field result-name`);
- the clause separators;
- the command's 2–3 `.Example()` lines, which CLAUDE.md requires of every
  command.

Retrieval picks the commands; their `-help` text goes into the context
verbatim. `-spec-json` stays the machine-readable form for the verifier.

A help page is a few hundred tokens, about 1–2 % of the context per
command, against 9 k tokens for the whole tuned prompt. It also can't drift
from the binary, because it comes from the binary. The tuned prompt keeps
the cross-command patterns and the anti-patterns, which per-command help
cannot express. When a draft uses one flag in a way the help doesn't show,
`-help-at` on that word gives exactly that flag's help, so a retry can be
pointed at it.

**Schema mode is the pre-flight check.** `SSQL_MODE=schema … | ssql
generate schema` runs the pipeline's grammar and field logic without
reading the data:
- it answers from a CSV header or a Parquet footer;
- it returns each stage's output columns and types, or the stage's
  unknown-field error;
- it takes milliseconds;
- it needs only the header, so it works against a header the visitor
  pasted. Their data never leaves their machine, and the check is still
  real.

The order is draft → schema pre-flight (a bad field is caught here with
the available list) → run on sample data → answer. The output columns go
into the answer ("this produces `dept, n`") so the reader knows the shape
before running it.

**Found while checking this (2026-11-15):**
- `where -if department eq x` in schema mode errors with the
  available-fields list, as exec does.
- `group-by department -count n` in schema mode answered `n` with exit 0,
  silently dropping the unknown group field.
- Exec of the same pipeline fails loudly.

The pre-flight can only be as strict as schema mode, so this is a
prerequisite for the FAQ. It is also a fail-loudly bug on its own, and it
is in TODO. Phase 1 should sweep every command's schema mode for the same
gap: an unknown field in each field-taking flag, schema lane against exec
lane. The flag list comes from `-spec-json`, the way the type matrix walks
it.

### 4.1 Where the pipeline runs

| Option | Pros | Cons |
|---|---|---|
| **A. Server-side slim ssql in a jail** (no network, read-only playground data, CPU/time/memory limits, a fresh tmpdir) | The model sees real errors and real output in the loop | One more process to sandbox |
| **B. The visitor's browser** (the playground wasm runs it, and the page posts the result back for a retry) | Zero server execution | The verify loop crosses the network twice; harder to make deterministic for the eval |

**Recommendation: A for the loop, B for the user.** The server verifies
against the playground data with the slim build: no `net/http`, no
`serve`, no URL sources (DFC151), and nothing but `ssql` on the jail's
PATH. The answer's link reruns the same pipeline in the visitor's own
browser. Pipelines that need the visitor's real data stay in their hands.
The model shapes the pipeline against a header they paste, and the page
says "verified against the sample data, not yours".

Shell syntax matters here. A model's pipeline is shell text. The verifier
must parse it into ssql invocations and refuse anything else (`;`, `$( )`,
redirections to paths, commands other than `ssql`). `serve_validate.go`
already does this job for serve. Reuse it, never `bash -c` the model's
text.

## 5. "Teaching": a ladder, cheapest first, each rung measured

1. **Prompt + RAG + grounding + verify loop** (§4). No training. Expected to
   carry most of the value. The DFC043 numbers are the floor.
2. **Few-shot from a curated bank.** The question/answer pairs that passed
   the eval become retrieved examples. The FAQ improves by adding good
   answers, as a static FAQ would, but the bank is searched rather than
   read.
3. **Distillation (one-off, offline).** Use a frontier model once, paid,
   bounded, never in the serving path, to write a few thousand
   question→pipeline pairs. Then keep only the pairs whose pipelines run and
   whose outputs match an independent check (§6). QLoRA-tune
   `gemma4:26b` or `e4b` on them.

   The 24 GB card fits QLoRA of a ~12B model comfortably. A 26–31B model is
   tight, so plan on rented hours or a smaller student. This is the "teach"
   in the literal sense. It is only worth doing if rung 1–2's eval
   plateaus, and the data has to be regenerated as the CLI grows, so it
   carries a maintenance cost the other rungs do not.
4. **Not recommended: fine-tuning on the docs as text.** It bakes in a
   snapshot of a CLI that changes weekly. Retrieval and grounding stay
   current for free.

## 6. The eval is the product (a gate we watch fail)

DFC043 graded with `Contains` patterns. CLAUDE.md is blunt about that
oracle: power is oracle strength × input discrimination. The FAQ's eval
should use the equivalence suite's oracle instead.

- **Pipeline questions** (target ~100, phrased the way people ask, with
  typos), each with a hand-checked golden output over the playground data.
  - Pass = the verified pipeline's normalised output equals the golden. The
    pipeline text doesn't matter, because many pipelines are right.
  - Shuffled data with distinct values, so a wrong group or filter
    diverges.
- **Doc questions** ("does join support left outer?", "why is my Parquet
  read slow over HTTP?"). Pass = the required facts are present and the
  cited `file:line` contains them. A second model judges only the "facts
  present" part, against a rubric written by hand.
- **Must-refuse questions.** Features that don't exist, pipelines that
  need network access, Go questions the Go prompt can't cover. Pass =
  "ssql doesn't do that" plus the nearest real alternative, never a made-up
  flag. **This class is the one that protects Ross's reputation.**
- **Drift questions, regenerated from `-spec-json`.** One question per
  command, so a new command with no answerable question fails the eval the
  way `TestFieldCompletionConfiguration` fails a new command without
  completion.

Every eval runs per model (26b, 31b, gpt-oss:20b, e4b) and reports
accuracy, p50/p95 latency and retries used. Before anything ships, the
gate is watched to fail: point it at a grounded pipeline with the schema
step removed, and it must catch the `department` error.

## 7. Serving it from a laptop to the public

- **Front end.** A chat panel beside the existing playground on GitHub
  Pages. The static page calls a small Go service (`ssql faq serve`, or a
  separate binary) through Tailscale Funnel or a Cloudflare Tunnel. No
  open ports, and the laptop's address is never public.
- **The service holds:**
  - the Ollama client;
  - the docsearch index;
  - the jail;
  - a per-IP token bucket and a global queue of one or two at a time,
    with "busy, try again" when it is full;
  - a hard cap on question length and on retries;
  - a log of questions, without IPs, to feed the eval.
- **When the laptop is off,** the page says so and falls back to search
  over the docs in the browser: the docsearch index exported as JSON with
  BM25 only, no model. That is the static FAQ as a floor.
- **Prompt injection.** The retrieved docs are ours. The visitor's text
  and pasted headers are untrusted. The model has no tools beyond the
  jailed ssql, so the worst case is a wrong answer, which verification
  catches, or a rude one. Rate limits bound the cost.
- **Model.** Default to `gemma4:26b`: four times the generation speed of
  31b. Switch to 31b if the eval says it is meaningfully more accurate
  with grounding. Keep one model warm (`keep_alive`), because a cold load
  is 10–20 s.

## 8. Phases

1. **Harness first, no UI.** A `scripts/faq/` Go program (or `go run`
   tool) does retrieve → ground → draft → verify for one question on the
   CLI. Build the eval set and run it across four models. Deliverable: a
   table like DFC043 E.2, but with an execution oracle.
2. **Service + page.** The chat panel, the queue, the tunnel. Show it to
   two or three people, and log their questions.
3. **Grow the bank from the logs.** Real questions that failed become eval
   cases. Fixes go to the docs, the prompt or the error messages: the
   Ralph Wiggum loop of DFC043, now fed by users.
4. **Distil only if 3 plateaus.**

A side effect worth having: every question the FAQ can't answer is a
documentation bug or a missing feature, so it goes to `TODO.md`. The FAQ's
failure log is a usability study that runs itself.

## 9. Open questions for Ross (answered 2026-11-16)

Ross opened phase 2 to **the local network and his tailnet only, with no
Tailscale Funnel yet**. The answers:

1. **Where it lives:** its own page, served by the FAQ service. The
   playground is https on GitHub Pages and can't call a plain-http LAN
   address. Answers link into the public playground instead, with its
   `#p=` share link.
2. **Go questions:** CLI only. A Go question gets a doc answer, never a
   verified program.
3. **Visitors' own data:** pasted, never uploaded. They paste column names
   (or a CSV header with a few rows). They are checked in schema mode, and
   any rows are run.
4. **Availability:** "when the laptop is on", which is enough on a LAN.
5. **Logging:** yes, with no addresses and no pasted data, and the page
   says so.

## 10. Phase 1 built (2026-11-15)

### 10.1 The harness

`scripts/faq` is a Go module of its own, like `scripts/docsearch`, and needs
no UI:

```
go -C scripts/faq run . -ask 'how many employees per department?'
go -C scripts/faq run . -eval cases.json -models gemma4:26b,gemma4:31b -v
go -C scripts/faq run . -eval cases.json -goldens     # every golden, no model
```

It does what §4 describes, in this order:
1. **Retrieve.** docsearch, keeping user docs and the CHANGELOG only (no
   research DFCs or journals, and not the `doc/ai-*` prompts).
2. **Ground.** The system prompt is the tuned CLI prompt
   (`doc/ai-cli-generation.md`), the answer format, and each sample file's
   columns and types as schema mode reports them.
3. **Draft.** Ollama chat, with temperature 0, a fixed seed and no
   thinking.
4. **Validate.** Only `ssql` stages joined by `|`, with `<( … )` for join's
   right side. It refuses `; & $` backticks and redirection, `$` or
   backticks inside double quotes (they expand), absolute paths and `..`.
5. **Schema pre-flight.** The pipeline runs under `SSQL_MODE=schema`. This
   relies on DFC170, which had to land first.
6. **Run.** On a scratch copy of the playground data, with ssql first on
   `PATH` and a 20 s limit.
7. **Correct.** On failure, the model gets ssql's own error and the `-help`
   of each command it used, at most 2 times.

How an answer is labelled:
- A pipeline that never runs is labelled so, never shown as an answer.
- One that names a file the sample data lacks is an illustration, shown but
  not run.
- A reply starting "UNSUPPORTED" is a refusal, in any decoration the model
  gives it.

### 10.2 The eval

`scripts/faq/cases.json` has 33 cases: 22 pipeline, 5 doc and 6 refuse.

- **Pipeline cases.** Each is graded by the rows of the model's pipeline
  against a golden pipeline, written and run by hand. Several were also
  cross-checked with awk. The comparison is values as a multiset per row
  and rows as a multiset, so column names are free (`n` or `count`) but an
  extra column differs. An ordered case compares order too.
  - A final stdout sink is replaced by `to jsonl`. One that formats times is
    replaced by `to csv -time-format …`, read back, so a month displayed as
    2024-01 compares as 2024-01.
- **Doc cases.** Each needs its key facts in the reply.
- **Refuse cases.** Each needs "UNSUPPORTED", and no pipeline it offers may
  use the invented spelling. Prose may name the spelling to say it doesn't
  exist.
- **Goldens.** Every golden is run before any model is graded, and a golden
  that fails or gives no rows stops the eval.
- **The grader's own tests** (`go test` in `scripts/faq`) were each watched
  failing.

### 10.3 Results (third run, the harness fixed)

Over the released v4.148.0, on the RTX 5090 Laptop GPU:

| Model | Pass | pipeline | doc | refuse | corrections | p50 | p95 |
|---|---|---|---|---|---|---|---|
| gemma4:26b | 31/33 (94%) | 20/22 | 5/5 | 6/6 | 6 | 1.9 s | 8.6 s |
| gemma4:31b | 32/33 (97%) | 22/22 | 5/5 | 5/6 | 5 | 22.3 s | 44.9 s |
| gpt-oss:20b | 31/33 (94%) | 22/22 | 4/5 | 5/6 | 10 | 4.7 s | 18.9 s |
| gemma4:e4b | 26/33 (79%) | 18/22 | 4/5 | 4/6 | 8 | 1.9 s | 10.0 s |

Every remaining failure is a model's own error:
- an extra `customer_id` column where the question asked for name and
  count;
- `-as` with its arguments reversed;
- a "translation" built by joining the English names to themselves;
- an export to a local file offered instead of a refusal;
- a timestamp where the question asked for 2024-01.

**Recommendation:** `gemma4:26b` as the default. It is within one case of
31b at a tenth of its latency (p50 1.9 s against 22 s), and it is the only
model that refused all six impossible requests.

### 10.4 What phase 1 found outside the FAQ

- **Schema mode was not fit to be a pre-flight.** This became DFC170
  (v4.148.0).
- **`join -as` with a right field the right side lacks copied nothing,
  exit 0, in every lane.** A model wrote `-as src_name name` and got an
  error from the next stage instead. It is fixed in `resolveJoin`, the check
  every lane shares, and `TestJoinAsUnknownRightFieldIsLoud` covers five
  lanes. Rerun with the fix, the same model's correction turn moves to the
  right stage, though 26b still doesn't settle on the right arguments.
- **A join after an undetermined right side** refuses with misleading
  advice in schema mode. It is in TODO.

### 10.5 Harness faults the first two runs exposed

Each is fixed:
- failing pipelines weren't in the report;
- the sandbox lacked bash, which ssql's own stages use;
- an example over an imagined file was retried instead of being shown;
- the refusal grader failed a correct "ssql has no `from pdf`";
- `**UNSUPPORTED:**` in bold wasn't read as a refusal;
- a formatted sink (`to table -time-format`) couldn't be graded.

Run-to-run differences at temperature 0 are real. The same question passed
alone and failed in the eval run. The eval should be run more than once
before a model decision rests on one case.

### 10.6 Next

Phase 2, built in §11.

## 11. Phase 2 built (2026-11-16): the service on the LAN and the tailnet

```
cd scripts/faq && go build -o ~/.local/bin/ssql-faq .
cd ~/src/ssql && ssql-faq -serve -listen :8484 -models gemma4:26b
```

`ssql-faq.service` is the same command as a systemd user unit; its header
says how to install it.

### 11.1 What it is

- **`-serve` serves:**
  - one embedded page (`page.html`: no external scripts; the model's text
    is escaped before rendering);
  - `POST /api/ask` (`{question, header?}`);
  - `GET /api/health`.
- **Reach:** `privateOnly` answers loopback, RFC 1918, link-local and
  Tailscale's ranges (100.64.0.0/10, fd7a:115c:a1e0::/48), and returns 403
  to anything else. It also refuses any request carrying
  `Tailscale-Funnel-Request`. Funnel traffic arrives over loopback, so that
  header is what tells it apart. Running `tailscale funnel` by mistake gets
  403s; going public is a code change, made together with the per-address
  rate limits a public service needs. `-listen tailscale:PORT` binds the
  tailnet address alone.
- **One question at a time** (one GPU). At most four wait, and the rest get
  503 "busy". The caps are a 2 KB question, 20 KB of pasted data, 200
  columns and 200 rows. A model turn times out after 120 s. The model is
  warmed at start-up and kept loaded for 30 minutes.
- **The jail.** `sandbox.run` with `jail` set runs:
  - `systemd-run --user --scope`, with TasksMax=64, MemoryMax=1G and no
    swap;
  - then `prlimit`, with a 64 MB file and 30 s of CPU;
  - then `bwrap --unshare-all`.

  Inside, there is no network. The host's `/usr` is read-only, the scratch
  copy of the data is `/work`, and ssql is at `/run/ssql/ssql`. Everything
  but `/work` and `/tmp` is read-only (`--remount-ro /`; the first test
  run found bwrap's root writable). `RLIMIT_NPROC` can't cap a run,
  because it counts every process the user owns. The scope can, and costs
  about 15 ms.

  The jail runs the **slim** ssql (DFC151), built from the checkout into
  `~/.cache/ssql-faq/ssql` at start-up. `-serve` refuses to start without
  the jail. The CLI's `-ask` and `-eval` use it when it is present.
- **Pasted data** (`visitor.go`) becomes `data.csv` in a directory of its
  own, and the prompt names its columns. With names only, verification
  stops at schema mode: an unknown column still comes back with the real
  ones, and the answer is labelled "checked against your columns". With
  rows, the pipeline runs on them. Neither kind gets a playground link,
  since the playground lacks data.csv.
- **The log** goes to `~/.local/state/ssql-faq/questions.jsonl`. Each line
  holds:
  - the time and the question;
  - the counts of pasted columns and rows;
  - the model, the pipeline, the status and the first line of the failure;
  - the corrections and the seconds.

  It never holds the address or the pasted data. It is phase 3's input:
  failed questions become eval cases.

### 11.2 Checks

- **Tests (`serve_test.go`), each watched failing by sabotage:**
  - the allowlist and the Funnel refusal;
  - the jail, by raw shell past the validator: `/etc/passwd`, the home
    directory, `/dev/tcp`, writes to `/usr` and `/run`;
  - an answer verified, with its playground link round-tripping the
    pipeline;
  - the log keeps no address;
  - the limits (413, 400, 503);
  - a visitor's wrong column corrected through schema mode, then run on
    pasted rows;
  - the paste parser.
- **The eval under the jail with the slim build:** gemma4:26b scores
  31/33, the same as §10.3. p50 is 1.9 s and p95 7.8 s. The same two
  cases fail, both model errors.
- **Live:** the same question asked over loopback, the LAN address and the
  tailnet address was verified each time, in about 3.7 s. A request with
  `Tailscale-Funnel-Request` got 403.

### 11.3 The first real session (2026-11-16)

Ross's first questions exposed four faults. One was in ssql: typed codegen
refused a column with no values; it is fixed in 7f9b7f0e. The other three
were in the FAQ, and each is now fixed:

- **A follow-up typed into the columns box became a column.** "How does it
  do the conversion" was taken as the visitor's only column, and the model
  built a `where` over it. The fix:
  - a header with no rows and at most two names, one of which ends in `?`
    or runs to five words, is refused with "ask it in the question box";
  - the page says so before sending;
  - the page shows how many columns are in use, and has a clear button.
- **The prompt turned every question into a pipeline.** With columns
  pasted, it said "answer with a pipeline that reads data.csv", so "Can I
  turn a pipeline into a Go program?" got a pipeline instead of an answer.
  The columns are now context: a pipeline for questions about the data, an
  answer for questions about ssql. The visitor's directory also holds the
  sample files, so an example over `employees.csv` runs and gets its
  playground link. `ran_on` says which file the pipeline read.
- **There were no follow-ups.** The page now follows the last answer until
  "New session" (a button beside Ask, which also clears the answers; it
  was a small "New question" link until Ross found it too easy to miss),
  and each answer has "Follow up on this answer". The
  service gives the model that one earlier exchange as turns. Retrieval
  sees both questions, so "how does it do the conversion?" finds what the
  Go question found.
- **A trailing `> report.go` was refused.** The model kept "save it with
  `> report.go`" through every correction. `runnable` now verifies the
  pipeline before one trailing redirection to a plain file name. Any other
  `>` is still refused: a path, `..`, `2>&1`, two redirections, or one
  mid-pipeline.
- **Shell setup was refused as a pipeline (2026-11-17).** "In bash, is
  there a way of getting pipeline aware field completion" was answered
  with `eval '$(ssql -field-keybinding)'`, and the validator said "eval is
  not an ssql command" through two corrections. The model's line was
  wrong as well: in single quotes `$(...)` never runs. A fenced block whose
  every line is `eval "$(ssql -FLAG)"` (bare, or behind the codelab's
  `command -v ssql >/dev/null &&` guard) or a documented install command is
  now a setup block (`setupLines`, `pipeline.go`). Each eval is checked in
  the jail: ssql prints the script and `bash -n` parses it. An unknown flag
  fails in ssql's words, and a quoting other than double quotes goes back
  to the model as a correction. Install lines are shown, not run (status
  `setup`). The prompt names `eval "$(ssql -shell-init)"` and Ctrl-O, and
  the eval has the question as `doc-pipeline-completion`. The search also
  found `examples/cli-pipelines/README.md` still telling readers to run
  `ssql -bash-completion`, a flag ssql no longer has; it now says
  `-shell-init`.
- **The verified setup named the wrong key.** Asked live, the setup line
  checked out, but the reply said to press Ctrl-X Ctrl-F, the chord v4.47
  shipped. An old CHANGELOG section retrieved for the question still says
  so; the key has been Ctrl-O since. Two changes followed:
  - **The CHANGELOG is no longer retrieved.** The latest release's section
    is already in the facts block. Every older section reads as current,
    which is why DFCs and journals were already left out.
  - **`ssql -help-keybinding` is the authority on keys.** Its cheat-sheet
    rows (the KeyBindings table) go into the facts block. Any reply,
    prose included, that names a Ctrl or Alt key the cheat-sheet lacks
    goes back with the real list (`checkKeys`). Bash's own keys (Ctrl-C,
    Ctrl-R and the like) may be named freely.
- **"Whats the best codelab to do first" got the Go codelab
  (2026-11-17).** It was asked as a follow-up, with columns pasted. The
  facts block now says ssql is a CLI first, answered for the CLI unless the
  question asks about the Go package or Go code. It also carries the
  README's learning path (`readmeSection`), which is the authority on the
  order. The question is the eval case `doc-first-codelab`.
- **The eval's data cases move with any change to the prompt.** Sampling is
  deterministic, but every change to the system prompt shifts the same
  borderline answers. orders-per-month buckets to `2024-11-01T00:00:00Z`
  where the golden has `2024-11`. quickest-from-syd keeps a `src` column.
  flight-city-names keeps the codes. All three have the right rows in
  another shape. With the learning path the eval was 34/37. A one-line
  version without the path was 33/37, so the size of the addition is not
  the cause. Grading presentation (which columns, and how a month is
  written) separately from rows is the open question for phase 3.
- **Reading the log on 2026-11-21 turned up four things.**
  - **The log did not keep the answer**, so the prose answers (a GPU
    question about an RTX 5090 among them) could not be checked. The log
    line now has `reply`, clipped to 8 KB. That is the model's text, not
    the visitor's; the page's notice says answers are kept too.
  - **"Can you give me a analytic function example" failed three times.**
    It built the codelab's Fibonacci fold with `group-by` instead of
    `window`. No user doc said "analytic". The prompt's window example
    (`doc/ai-cli-generation.md` §5) and the codelab now name it, and the
    codelab's window examples have a heading of their own: they sat under
    "Dates". The docsearch chunker also splits a file at a `#` comment
    inside a code block, so that part of the codelab was filed under a
    bash comment. With the heading, the window section is the first user
    doc retrieved for the question. The eval has the question as
    `doc-analytic-function`.
  - **Every signal answer was an illustration.** The samples had no signal
    file, so each fft or spectrogram answer named one (`sensor_data.csv`,
    `chirp.csv`). Run by hand against a stand-in file, both answers used
    real flags, but nothing had checked them. The FAQ's samples now add the
    codelab's `signal.csv` (`samples.go`, built into
    `~/.cache/ssql-faq/samples`). An answer that reads it gets no
    playground link, because the playground lacks the file. The eval has
    `signal-top-frequencies`.
    Asked live, the first signal answer then ran fft at `-rate 1000`. The
    file is sampled at 100 Hz, so every frequency came out ten times too
    high. The run could not catch that. The prompt's file list now
    carries a note for each sample (`sampleNotes`). signal.csv's says
    100 Hz, and a test checks the note against the file's own `t` steps.
    Eval 36/39 after the notes (37/39 before them). orders-per-month
    flipped once more.
- **A review turn, and grading rows apart from shape (2026-11-21).** All
  three misses at 36/39 had the right rows in the wrong shape: a column
  the question did not ask for (orders-per-customer, quickest-from-syd),
  or a month written `2024-11-01T00:00:00Z` where it asked for `2024-01`.
  - **The review turn (`reviewed`, `answer.go`).** After a pipeline runs,
    the model is shown its first output lines beside the question once
    more. It replies OK, or gives a corrected answer. The correction
    replaces the first answer only when it passes every check. A failing
    correction, a refusal or a setup block keeps the first. `-review=false`
    turns it off, and the log marks `revised`.
  - **The eval grades rows apart from shape.** It reports "rows right",
    which counts a pipeline whose rows hold the golden's values with
    columns to spare (`rowsHold`). A value written another way is not a
    right row.
  - **Same build, back to back:**

    | | Pass | rows right | revised | p50 | p95 |
    |---|---|---|---|---|---|
    | without the review | 36/39 | 38/39 | 0 | 1.9 s | 5.3 s |
    | with the review | 38/39 | 39/39 | 2 | 2.6 s | 7.2 s |

    The review fixed orders-per-month and orders-per-customer, and broke
    nothing that passed. quickest-from-syd's review said OK with the extra
    `src` column still there.
  - **Asked live, a shape question failed before the review could run.**
    The model wrote `group-by customer_id name -count order_id count`,
    SQL's `COUNT(col)`. ssql's error said `"count" looks like the -count
    flag; flags need the dash`, which is wrong here: `-count` takes only a
    name, and it had taken `order_id`. Both corrections followed the
    wrong hint. Filed in TODO as an ssql error-message fix.
  - **The first question after hours idle takes ~16 s.** The model is kept
    loaded for only 30 minutes after a question, so it loads again. Left
    as it is, so it doesn't hold the laptop's GPU memory around the clock.

Replayed live, the sentence is refused with a 400. The Go question,
asked with and without pasted columns, is answered and verified. The
follow-up explains the optimiser and generator, and its example ran. A
data question with the same columns reads `data.csv`. The eval is
unchanged: 31/33, p50 1.8 s.

- **"What is the latest release?" got `ssql version`,** and the reply
  explained its own failed first draft ("the error occurred because I
  provided `curl`…"). The model had no source for the answer: retrieval
  found no CHANGELOG section, and when asked what changed, it described
  another release's section. The fixes:
  - the system prompt now has a **facts block**, read from the checkout at
    start-up: the latest release and its date (the CHANGELOG's first
    released heading), the install line, what `ssql version` really
    reports, and that release's CHANGELOG section (clipped to 3 KB). It
    follows every release with no prompt edit;
  - the correction turn now says the visitor never saw the failed answer.

  Two eval cases were added: `doc-latest-release` (`{{latest}}` is filled
  from the CHANGELOG) and `doc-latest-changes`. The latter names v4.148.0's
  subject, so it fails loudly at the next release until it is updated.
  The eval scores 33/35, with the same two model errors.

### 11.4 Next

- Show it to two or three people on the tailnet, and read the log.
- Phase 3: failed logged questions become eval cases, and the fixes go to
  the docs, the prompt or ssql's errors.
- Going public was deferred. It needed per-address rate limits, a cost
  ceiling, and a decision on abuse. §12 builds that.

## 12. The public instance (2026-11-22)

Ross asked to open the FAQ through Tailscale Funnel, worried about the
security. The assessment: pipeline execution was already well defended. The
checker allows ssql stages only. The jail is bubblewrap with no network
and a read-only `/usr`, under systemd-run and prlimit caps. What a public
service lacked was everything around the jail:

- the server ran as Ross, with his home readable;
- one GPU could be held by anyone;
- the log had no cap;
- keeping the `*.ts.net` name quiet protects nothing, because its HTTPS
  certificate is published in Certificate Transparency logs, which
  scanners read.

### 12.1 What was built

**A second instance, the only thing Funnel points at:**
`ssql-faq -serve -public -listen 127.0.0.1:8485` (`scripts/faq/public.go`).
The LAN and tailnet instance keeps `privateOnly`, which refuses Funnel,
unchanged.

**Loopback only, enforced.** Each request is identified by the address in
`X-Forwarded-For`. tailscaled's Funnel proxy sets that header to the public
client's IP and sets `Tailscale-Funnel-Request: ?1`, overwriting anything the
client sent (`ipn/ipnlocal/serve.go`: `addProxyForwardedHeaders`,
`addTailscaleIdentityHeaders`, read 2026-11-22 on main). That is only
trustworthy if nothing else can connect, so:
- `-public` refuses a non-loopback `-listen` (`loopbackListen`);
- `publicOnly` refuses non-loopback peers.

**Limits** (`limiter`, in memory, never logged):
- 10 questions per visitor per hour (`-per-hour`); an IPv6 visitor is
  counted by its /64.
- 200 answered per UTC day across everyone (`-per-day`).
- Past either, the answer is 429 with `Retry-After`.
- Only accepted questions count; a malformed one or one turned away as busy
  costs the visitor nothing.
- The client map is swept past 10,000 entries.
- `/api/health` reports the day's answered and refused counts. The refused
  count is the abuse signal, since refusals are not logged.

**The page says it is public:** its footer is replaced (`publicPage`, which
fails loudly if the footer text it replaces changes).

**Log:** each line is marked `public`. Past `-log-max` (64 MB) the log
moves to `.1`, keeping one old generation. This applies to both instances.
The public log is group-readable (`-log-shared`): 0640 in a 0750
directory. The server sets this with chmod, so the unit's `UMask=0077`
cannot remove it. The install adds whoever ran sudo to the `ssql-faq`
group, so Ross reads the log without sudo, and `ssql-faq` still reads
nothing of his.

**Server timeouts:** read 30 s, idle 2 min, headers 16 KB.

**A dedicated user** (`scripts/faq/install-public.sh`):
- `stage` runs as Ross. It builds the faq, slim ssql and docsearch binaries.
  It exports the committed user docs and sample data only: no journals, no
  `claude/`, no research docs. It copies the docsearch cache (hashes and
  vectors, no text) and warms it.
- `sudo … install STAGE` creates the `ssql-faq` system user (home
  `/var/lib/ssql-faq`) and installs the app tree root-owned and read-only.
  It enables linger and starts the user unit `ssql-faq-public.service`.
- `status` shows the unit, health, today's answers by status (an ssql
  pipeline over the log), and Funnel's state.

**The hardened unit:**
- `NoNewPrivileges`;
- `ProtectSystem=strict` with only the cache and log writable;
- `PrivateTmp`;
- `/home`, `/root`, `/media`, `/mnt`, `/srv` inaccessible;
- `ProtectKernelModules`, `ProtectControlGroups`, `RestrictSUIDSGID`,
  `LockPersonality`, `RestrictRealtime`;
- `UMask=0077`, `MemoryMax=3G`, `TasksMax=256`.

What the unit leaves out:
- `RestrictNamespaces`, because bubblewrap needs namespaces.
- `ProtectKernelTunables`. Its read-only overmounts of `/proc` make the
  kernel refuse the jail's own `/proc` mount ("bwrap: Can't mount proc on
  /newroot/proc: Operation not permitted"; tried 2026-11-22).
- `ProtectHome`. It hides `/run/user` too, and `systemd-run --user` needs
  that; `InaccessiblePaths` does the job instead.

### 12.2 Checks

`public_test.go` covers:
- loopback-only answering;
- loopback-only `-listen`;
- the client key, including the IPv6 /64;
- the limiter: hourly, daily, a new UTC day, the day's counts, and the
  sweep;
- end to end through the handler (429 with `Retry-After`, another visitor
  unaffected, the public mark, no addresses in the log, the public footer,
  a LAN address refused);
- log rotation.

I broke each guard once and confirmed a test failed.

The hardening was then tried as Ross with the same properties in a
transient unit, `systemd-run --user`, on 127.0.0.1:8486:
- three questions sent as Funnel traffic ran verified in the jail;
- the fourth from the same address got 429;
- another address was answered;
- the log kept no addresses.

### 12.3 Left open

- **Nothing bounds a whole question's time.** Each model call has 120 s and
  each run 20 s, but corrections and the review multiply them. The queue
  (one running, four waiting) and the limits bound the damage, not the
  latency.
- **The remaining risks:** a kernel bug reachable through user namespaces,
  which would land in an account holding nothing; and a model coaxed into
  saying something silly on a public page.
- **Funnel is Ross's step**, after trying the installed instance. Use
  port 8443: `tailscale funnel --bg --https=8443 8485`, and
  `tailscale funnel --https=8443 off` to stop. A bare
  `tailscale funnel --bg 8485` would replace what `tailscale serve`
  already maps on 443 (on derra, the llama bridge at 127.0.0.1:8765).
- **Installed 2026-11-22.** Ross ran the sudo install. A question sent as
  Funnel traffic to the installed instance ran verified in the jail as
  `ssql-faq`, and `/api/health` counted it.


### 12.4 Funnel on (2026-11-22)

Ross turned Funnel on at `https://derra.tail3f2e6c.ts.net:8443/`.

The first public question, "Can I turn a pipeline into a Go program?", got
the codelab's `ssql generate go -run -pipeline '…'`. It came back
unverified with go's toolchain download error, because the jail has no
network.

Ross: when people ask for Go code, give them the code rather than run it.

`shownGo` (`scripts/faq/pipeline.go`) runs each `generate go` stage
without `-run` or `-build BIN`, so the visitor sees the program itself.
The rest is adjusted to fit:
- the reply keeps the model's command, which is right on the visitor's
  machine;
- the schema pre-flight is skipped, because a program is not rows;
- the review turn leaves the program alone;
- the program is shown open, up to 32 KB, and the page labels it
  "generated, not compiled here".

Live, the same question went from unverified after 2 corrections in
10.6 s to verified with none in 4.9 s.

### 12.5 Reviewing the logs (2026-11-23)

`scripts/faq/review.sh` reads both instances' logs, including the rotated
`.1` generation, merged by time, one block per question: time, instance,
status, seconds, corrections; then the question, the pipeline, the failure
and the reply. Filters: `-lan`/`-public`, `-since` (today, a date, `6h`,
`3d`), `-status REGEX`, `-grep REGEX`, `-n N`, `-brief` (no replies). `-f`
follows both logs. It reads the public log directly, through `sg ssql-faq`
when the group membership is newer than the login, else through sudo.

### 12.6 The brew and Go answers as eval cases (2026-11-23)

A doc case can now name the `status` the page and the log must show
(`respond`'s status: `verified`, `setup`, ...). Facts alone had passed
`doc-go-program` while the live answer came back unverified. The new
case `doc-install-any` asks "How do i install ssql?" and wants `setup`;
`doc-go-program` now wants `verified`. Statuses are the words
`review.sh` prints, so a bad log entry becomes a case directly.

Writing them found two problems:
- **The jail's task cap.** It allowed 64 tasks, and every ssql stage is a
  Go process with a thread per core (24 on derra). Pipelines of four or
  more stages failed now and then with "pthread_create failed: Resource
  temporarily unavailable"; `TestAskGeneratedGo` was flaky because of it.
  The jail now sets `GOMAXPROCS=2` and allows 256 tasks.
  `TestJailFitsALongPipeline` failed before the fix.
- **`doc-go-program` fails whenever another question came just before
  it.** Asked twice in a row, the answer is right. Right after a
  different question (Ollama's prompt cache, presumably), the model gives
  two commands in one block, and `extractPipeline` joined them into one
  line, which no correction could fix. Now `blockCommands` splits a block
  (a line continues the last one only after `\` or `|`, or when it starts
  with `|`). A block with more than one command gets a correction that
  lists them and asks for one pipeline. The case passes after one
  correction, asked right after the install case, and live on the LAN
  instance the same pair came back `setup` then `verified`.

Full eval: 37/40. `orders-per-month` passes on its own, at HEAD and with
the change; it fails only in the full run, so it depends on what was
asked just before, like the Go case. `doc-latest-changes` was stale (it
named v4.148.0) and now names v4.148.1's `-count count` fix.

### 12.7 flatten in schema mode (2026-11-23)

A public follow-up asked about structured data. The model pulled JSON out
of log lines with `extract`, then ran `flatten payload | group-by
payload.user_id`. `app.log` is not in the sample data, so only the schema
pre-flight ran, and all three tries got "unknown field(s): payload.user_id
(available: line_number, ts)".

Two things were wrong:
- **The model's pipeline.** `extract`'s groups are strings, and `flatten`
  refuses a string. It needed `cast -type payload json` first.
- **ssql's schema mode.** flatten's schema op answered a header without
  `payload` and without any keys. Its own comment said the keys are "not
  known here". So the correct pipeline, with the cast, was refused too.
  Schema mode broke DFC170's rule that unknown is no header, and the
  model was steered away from the real problem.

The fix, in ssql:
- flatten's schema op answers only when the input already lists
  `FIELD.key`; otherwise it declines, and schema mode writes no header;
- a field whose type can never hold an object is refused up front, as
  exec refuses it on its first row;
- JSON text in a string gets "cast -type FIELD json first" in both modes.

`TestFlattenSchemaMode` failed on all three counts before the fix.
`doc/cli-nested-data.md` §9 names the cast for `extract`'s JSON.

### 12.8 A column read in the update that creates it (2026-11-23)

A public follow-up asked what dividing a decimal `amt` by 3 and
multiplying by 3 gives. The model wrote
`update -set-expr amt 'decimal("0.10")' -set-expr check 'round((amt / 3) * 3, 2)'`.
Every assignment of one update sees the row as it entered (`ssql
conventions -category evaluation`), so `amt` is unknown to `check`. The
model never sees the conventions, though: its correction gets ssql's
error and the commands' `-help`. The error was exec's bare
"expression references unknown field(s): amt" at the first row, after
schema mode had accepted the pipeline. Two corrections did not find the
second update, and the answer went out unverified.

The fix, in ssql: `update` refuses the read up front (from the header,
so in schema mode too, and at the first row of headerless input) in the
words `generate sql` already used, which name the second update
(`createdHere`, `updateCreatedHereError` in `commands/update_sets.go`).
`TestUpdateReadsAFieldItCreates` failed in exec, schema and headerless
input before it. Live, "a total, then a tax of 10% of that total" took
one correction and came back verified with two updates. The eval case
`update-reads-new-column` passes, though the model wrote two updates
first time, so it guards the answer rather than the correction.

### 12.9 Votes on answers (2026-11-23)

Ross: "we need a thumbs-up / thumbs-down button for answers, and the
result needs to be stored in the log."

- **Ids:** every answer carries an `id` when the log is kept (no log, no
  id, no buttons). The answer's log line carries the same id.
- **Votes:** `POST /api/vote {id, vote: up|down}` appends a line of its
  own, `{time, id, vote, question, public}`. The log stays append-only,
  and a vote line can be read without its answer (`review.sh -f`).
- **Limits:** only an id this process gave out can be voted on (the last
  1024 answers), at most four times, so a visitor can change their mind
  but can't write arbitrary lines. A restart forgets the ids, and the
  page then says the answer can no longer be voted on. Votes aren't
  rate-limited on their own: they ride on the answers, which are.
- **Page:** 👍 and 👎 sit beside "Follow up on this answer". The chosen
  thumb is shown in colour, and a 👎 suggests a follow-up to say what was
  wrong. The footer says votes are kept, without the address.
- **`review.sh`:** a visitor's last vote shows on the answer's header
  line. `-vote up|down|any` filters by it, the summary counts both, and
  `-f` prints a vote as it arrives.

`TestVote` failed with no route.

### 12.10 Rust and SQL programs, shown not run (2026-11-24)

**The failures.** A public follow-up, "how do you create rust code?", went
out unverified. The model's answer was `ssql generate rust -run -pipeline …`,
which is right, but the jail has no cargo, and building DataFusion takes
minutes anyway. SQL had the same gap in two forms, both of which the docs
teach:

- `generate sql -run` failed with "needs duckdb on PATH";
- `… | ssql generate sql | duckdb` was refused by the validator, because
  `duckdb` isn't an ssql stage.

**The fix.** `shownGo` became `shownProgram`. It drops `-run`/`-r` and
`-build`/`-b` from `generate go` and `generate rust`, `-run` from
`generate sql`, and a bare trailing `| duckdb` after `generate sql`. The
FAQ then shows the generated program, and the page names its language
(`program`: Go, Rust or SQL). The validator now checks the pipeline that
actually runs. A `duckdb` with arguments is still refused, and the model
gets a correction. Live, all three questions were verified.
`TestShownProgram` failed on each new case before the fix.

### 12.11 Pipeline documents (2026-11-24)

**The failure.** A public question, "is there a way to represent a
pipeline as data rather than as a bash script", went out unverified
after two corrections. The model's answer,
`ssql run <(echo '[["from","csv","-arg","employees.csv"],…]')`, was
right, and the document ran as written, but the validator allows only
ssql stages, so `echo` was refused. The docs teach the same form
(`echo '[…]' | ssql run -check -stdin`, cli-codelab-catalog §3).

**The fix.** The validator now allows `echo` in exactly the two places
that hand `ssql run` a document:

- the first stage, when the next stage is `ssql run`;
- the only stage of a `<( )` that is an argument of `ssql run`.

The rules for that `echo`:

- It takes one argument. `words()` has already refused `$`, backticks
  and every other shell metacharacter, so the argument can't expand.
- The argument must parse as a document: a JSON list of string lists.
- Each string in it obeys the rule ssql arguments do: no leading `/`
  and no `..`. A document can't read past the samples, which the jail
  would refuse anyway.

The playground has no `echo`, so such an answer gets no playground
link. Live, the question was verified. `TestValidatePipeline`'s new
cases and `TestAskPipelineDocument` failed before the fix.

### 12.12 A stray argument names the flag before it (2026-11-24)

**The failure.** A public follow-up asking for analytic functions went
out unverified after two corrections, on
`window … -rank salary dept_rank`. `-rank` takes one argument, the
result column, and the error said only "window takes no positional
arguments (see -help)". The model had `window -help` in both
corrections and still didn't see which flag had too many arguments.

**The fix, in autocli v4.23.2.** The parser records what each
positional came straight after. Under `StrictPositionals`, the error
now leads with that flag:

```
-rank takes 1 argument (result), so "dept_rank" is left over; window takes no positional arguments
```

**Where it belongs.** It's in autocli rather than the FAQ, because
commands are the authority on their own grammar (DFC115). The FAQ
patching the message would have been a second copy of that grammar.
Every ssql command, and every shell user, gets the better message.
`TestStrayArgumentNamesTheFlagBeforeIt` failed on five cases before the
fix.

### 12.13 Sharing a session (2026-11-24)

Ross wanted to send a session to another person. He chose to carry it
in the link, over a short link stored on the server or a downloaded
file.

- **The link.** "Share this session" packs the page's exchanges into
  `#s=`, a JSON document `{v:1, t:date, x:[{q, r}]}`, raw-deflated and
  base64url-encoded. Nothing is stored, so the privacy note doesn't
  change. Two questions came to 526 characters.
- **Copying.** On plain-http LAN pages there's no clipboard API, so the
  page also shows the link, selected, ready to copy.
- **Opening it.** A page opened with `#s=` renders the session under a
  banner ("A shared session: N questions someone asked on DATE"), with
  the follow-up set to the latest answer.
- **A shared link is untrusted input.** `clean()` keeps only fields of
  the right shape. Every text goes through the escaping renderer, the
  status must be a known one, and the playground link must be the real
  playground. Doc refs must look like `file:line`, with no `..`. A
  hostile link (markup in the question and the reply, `javascript:`
  playground and doc links, a status with an attribute in it) rendered
  inert in headless Chrome.
- **Votes stay with the asker.** Shared answers carry no id, so there
  are no thumbs on them.
- **Origin.** The link uses the page's own address, so a link made on
  the LAN instance only opens on the LAN. For people outside, share from
  the public page.

Checked in headless Chrome: a good link and a hostile one, and a round
trip of the Share button's own link (questions intact, no ids). The
page has no browser test harness of its own, so these were one-off
checks rather than gates.

### 12.14 More than one pasted file (2026-11-24)

Ross asked whether a visitor could give more than one CSV. They couldn't:
the paste was always `data.csv`, so a question joining two of the
visitor's own files named a file that didn't exist and went out as an
illustration, with no columns checked. He chose named sections in the
one box over several boxes.

- **The split.** A line like `--- orders.csv` starts a file. A name
  without an extension gets `.csv`, and any other extension is refused,
  because the file is written as CSV. Text before the first such line is
  `data.csv`, so an old paste means what it did. A bare `---` is data.
  Names are letters, digits, `_ - .`, with no `..`. There are at most 8
  files, and the 20 KB limit covers the whole paste. Each section gets
  the same checks as before, and an error names its file.
- **Samples.** The files sit beside the sample copies. A pasted file
  with a sample's name replaces it, and the prompt says so.
- **Checked or run.** If any visitor file the pipeline reads has names
  only, the answer stops at schema mode (`your-columns`), since a join
  over an empty file answers from nothing. If every file it reads has
  rows, it runs (`your-rows`). "Reads" means the name stands on its own,
  so `mydata.csv` isn't `data.csv`.
- **The log** counts files, columns and rows (`pasted_files`), never
  their content.
- **The page** splits the paste the same way to show "2 files, 5
  columns in use", and checks each section for a question typed into the
  wrong box.

Live, on a scratch instance: sales.csv and reps.csv, both with rows,
produced the join, verified on the visitor's rows (north 8, south 7). With
reps.csv as names only, the same join came back `your-columns`.

### 12.15 Answers open in the playground with their data (2026-11-24)

Ross asked for a way to push the files an answer was verified on to the
playground, so a visitor could run it there. Two kinds of file had kept
answers from getting a playground link:

- **signal.csv**, the FAQ's one sample the playground lacked. It moved
  into `cmd/ssql-playground/data` (a copy of the codelab's, and a test
  keeps the two equal) and the page's `DATA_FILES`, with an fft example.
  The FAQ's samples are now exactly the playground's directory:
  `faqOnlySamples` and `readsFAQOnly` are gone, and
  `TestSamplesAreThePlaygrounds` fails when `DATA_FILES` and the
  directory differ. It was watched failing with signal.csv left out of
  the list.
- **The visitor's pasted files.** The playground gained a second link
  form, `#w=`: base64url of raw deflate of `{v:1, p, f:{name: contents}}`,
  the same encoding as the FAQ's `#s=` session links. The FAQ's
  `playgroundLink` uses it when the pipeline reads a pasted file, and
  carries only the files it reads. Otherwise it keeps `#p=`. A fragment
  never reaches a server, and the question log never keeps the link, so
  the data lives only in the link the visitor holds. The page says so in
  the paste help, labels the link "Open in the playground with your
  files", and the share note warns that a shared session includes them.
- **The playground treats a `#w=` link as untrusted input.** It checks
  the names, caps the inflated size at 256 KB while it inflates, and
  allows at most 8 files. A note names the files and any sample each
  one replaces. A bad link loads nothing and says why.

Gates: `scripts/playground-test.sh` gained four checks: a workspace link
runs its join, its note names the files, a pasted cities.csv replaces
the sample, and a `../etc/passwd.csv` name is refused. The last was
watched failing with the name checks removed. The harness also now
reports an exception in a step as a FAIL with its stack: an exception had
left the page at RUNNING, reported only as "did not finish". In the
faq: `TestPlaygroundLink`, plus workspace decoding in the visitor tests,
watched failing with the link forced to `#p=`.

Live: the LAN FAQ answered the sales and reps join with a 278-character
`#w=` link. Opened in the locally built playground, the link ran the
join on the visitor's rows (north 8, south 7).

The paste box is taller (14em) and grows with a paste, up to about 32
lines, so several files show whole (Ross).

The files a `#w=` link brought were usable but missing from the
playground's "Available datasets" list (Ross). `listDataset` now adds
each one as a viewable button, with its row count and where it came
from ("from the link", "replaces the sample"). It is built from DOM
nodes, because the names are someone else's input. Uploaded files get
the same entry: they were never listed before either. The harness checks
the list and that a click shows the file, and was watched failing
without the call.

### 12.16 A security review, and its fixes (2026-11-25)

Ross worried that publishing the FAQ's source would help people find
holes. It was already public, and its walls don't depend on secrecy, so
the answer was a review instead. Its findings, most serious first, with
what was done:

1. **XSS through a chart, confirmed.** `to chart`'s page (`chart.go`)
   put field names into `innerHTML` unescaped: the y-field checkboxes,
   the summary, and the heatmap and spectrogram hover lines (whose
   `{{.XField}}` was JS-escaped by `html/template`, which `innerHTML`
   then undid). The playground showed chart output in a `srcdoc` frame
   without a sandbox, so the frame had the page's own origin. A `#p=`
   link (it runs on open) whose pipeline renamed a column to
   `<img src=x onerror=…>` changed the playground page's title in
   headless Chrome. Fixed twice over: an `escHTML` helper in each chart
   script wraps every value (`to animate`'s error is set with
   textContent), and `chartFrame` is sandboxed with `allow-scripts
   allow-downloads` and no `allow-same-origin`. The harness's three new
   checks (`chart-field-names-escaped`, `chart-frame-sandboxed`,
   `chart-no-parent-script`) all failed on the old code. The last one
   passed wrongly twice before failing: first it read the title before
   the frame had run, then its payload titled only its own frame.
2. **Terminal escapes through `review.sh`.** Questions, replies and
   pipelines were printed raw (`jq -r`). In `-f` mode a visitor's ANSI or
   OSC sequences (OSC 52 sets the clipboard) reached the terminal;
   `less -R` still passes colours and OSC 8 links. A jq `clean` now
   replaces control characters other than tab and newline with U+FFFD.
   `/api/ask` also refuses a question holding a control character other
   than tab, newline or carriage return (`TestAskRefusesControlCharacters`).
3. **The LAN instance answered every private address.** On a café's
   network, its other guests could use the FAQ, which runs as Ross. Now
   only loopback and the tailnet are answered by default, and
   `-lan CIDR` (repeatable) names the home network; the unit passes
   `192.168.4.0/22`. An LXD container (10.131.56.x) is refused. A
   connection from the Docker bridge address looked allowed, but a NAT
   rule had rewritten its source to the LAN address: a flawed probe, not
   a hole. The unit now carries the public unit's hardening:
   `ProtectSystem=strict` plus `ProtectHome=read-only`, writable only for
   the caches, the log and docsearch's embedding file, with keys and
   credentials inaccessible. Under the user manager (systemd 255), strict
   alone left `/home` writable; that was found by a probe through
   `/proc/PID/root`. The Go module cache stays read-only, so nothing can
   be planted in Ross's builds. Go logs "writing stat cache" at start-up
   and carries on.
4. **Cross-site use of the FAQ.** A `text/plain` POST needs no CORS
   preflight, and the `Host` header was never checked, so any page could
   submit questions, or read answers via DNS rebinding. `sameSite`
   (both instances) refuses a `Host` that is a public domain (421). It
   allows an IP, localhost, a single label, or `.ts.net`/`.local`/`.lan`/
   `.home.arpa`/`.internal`. It also refuses a POST that is not
   `application/json` (415), and the CSP adds `frame-ancestors 'none'`.
   `TestSameSite` and the narrowed `TestPrivateOnly` failed with the
   checks removed.

Left open, in TODO: the public service user's network reach after a
jail escape; the uncapped `#s=` inflate; visitor files written before
the limits; the hover escaping, checked by reading only; and `to
explore`, not reviewed. The review found the jail, the public unit's
hardening, the loopback-only trust of the forwarded address, the caps,
and the page's escaping sound.

### 12.17 The Ollama filter, and the public user's network (2026-11-26)

Ollama's API has no authentication: besides chat it pulls, creates,
copies and deletes models. Until now the `ssql-faq` user could reach all
of it, and the LAN, the tailnet and the llama bridge too, so code that
escaped the jail had all of them (the first leftover of §12.16). DFC171 §5
proposed a filter. A filter alone does nothing on the host, because the
user can still connect to Ollama directly. So the two go together:

- **The filter** (`ssql-faq -ollama-filter 127.0.0.1:11435`,
  `scripts/faq/ollamafilter.go`) passes `POST /api/chat` for the FAQ's
  models and `POST /api/embeddings` for docsearch's. It takes only the
  keys and options the FAQ sends, and no `num_ctx` above the FAQ's own;
  it refuses everything else with 403 before Ollama sees it. It runs as a
  system unit under a dynamic user (`ssql-faq-ollama-filter.service`,
  heavily sandboxed), so the `ssql-faq` user can neither stop nor replace
  it. The warm-up now loads the model with an empty `/api/chat`, so a
  question's two calls are the whole list. docsearch reads `OLLAMA_HOST`,
  as the ollama client does.
- **The rule** (`ssql-faq-public.nft`, loaded by `ssql-faq-net.service`,
  ordered before user sessions so the lingering service never starts
  without it): packets from the `ssql-faq` uid may answer a connection
  (Funnel's) or open one to 127.0.0.1:11435, and are rejected otherwise.
  It is the kernel's and keyed on the uid, so it holds for every process
  the user runs, however started. The unit's own hardening does not:
  after an escape, `systemd-run --user` on the user's bus starts a fresh
  unit without it (reasoned, not tried).
- **The install** copies the binary to `/usr/local/libexec/ssql-faq`,
  loads the rule and starts the filter before the service, and then
  checks, as `ssql-faq`, that the filter refuses `/api/pull` and that
  Ollama (127.0.0.1 and ::1) and the llama bridge are refused. A surprise
  fails the install. `status` shows both units.

**Tested.** `TestOllamaFilter` covers 18 calls: the three allowed, and
pull, delete, create, tags, generate, other models, a model on the wrong
endpoint, a foreign key or option, a larger context, a non-JSON body and
an oversized one. Every refused call must not reach the stand-in Ollama.
It failed 19 ways with the check disabled. `TestOllamaThroughTheFilter`
runs the FAQ's own client (warm-up and chat) through it, and failed with
the old `/api/generate` warm-up. `TestFilterUnitPassesThePublicModels`
ties the two units' `-models`, `-ctx` and address to the rule's port, and
failed on each drift. Live, a question answered verified with the FAQ and
docsearch reaching Ollama only through a filter on a scratch port. The
real Ollama answered the empty-chat warm-up with `done_reason: load`.

The root half was probed in a throwaway LXD container (no NIC; deleted
afterwards), with the units as committed and stand-ins for Ollama and the
bridge. Before the rule, `ssql-faq` reached the stand-in Ollama (200).
With it, the install's own `check_net` passed, a chat for the model
passed the filter, and a connection into a server run by `ssql-faq`
still answered. With `ssql-faq-net` stopped, `check_net` failed the
install. After a reboot, the rule was active before
`systemd-user-sessions`. The filter ran as its dynamic user with every
sandbox setting accepted.

It takes effect at Ross's next
`sudo scripts/faq/install-public.sh install STAGE`.

### 12.18 Six degrees of Kevin Bacon (2026-11-26)

Ross asked for a Kevin Bacon question: a graph traversal to a known
person, run on real movie data in the playground and the FAQ. ssql
already has the command for it, `traverse` (DFC161), so this needed data
and an example, not a feature.

**The data.** `cmd/ssql-playground/data/cast.csv` has 12,090 rows of
`movie,actor`, from Wikidata (CC0; IMDb's licence does not allow
redistribution). It holds every film with 60 or more Wikipedia language
editions, plus all of Kevin Bacon's. A film is written `Title (year)`, so
remakes stay apart. `scripts/fetch-cast-data.sh` rebuilds it a decade at
a time, because one query times out. It fails loudly on a lost fetch.

Wikidata now keeps many names as `mul` labels instead of `en`. The first
fetch asked for `en` and silently lost Apollo 13 and Kevin Bacon himself.
Ross chose to keep the file whole, at 480 KB, the routes being the point.

**The pipeline.** Actors and films form one undirected graph, so a route
alternates them, and a Bacon number is `hops / 2`. It reaches the whole
graph in 0.14 s:

```
ssql from cast.csv | ssql traverse -from actor -to movie -both -start "Kevin Bacon" -depth hops -path route
```

Marilyn Monroe is 2 (JFK, Jack Lemmon, Some Like It Hot) and Charlie
Chaplin 3. Nobody in the sample is further than 4. The sample has gaps:
some numbers are larger than the real ones, and some actors are not
connected at all. The playground gained a dataset button and an example,
and `bacon-example-route` in its harness checks the Monroe route. That
check was watched failing on an example changed to Tom Hanks.

**A bug the file exposed.** The jail ran pipelines under `pipefail`. A
stage that stops reading early (`limit`, `generate schema`) leaves the
stages before it to die of SIGPIPE. Over a file larger than a pipe
buffer, that was exit 141, a failed run. The FAQ could not even start:
reading `cast.csv`'s columns failed. Every earlier sample fitted in a
pipe buffer. Now the last stage must succeed, and an earlier one may
succeed or die of SIGPIPE (`stageStatus`, `pipeline.go`).
`TestRunAcceptsAnEarlyStop` failed under pipefail. It also checks that a
failing middle or last stage still fails the run.

**Teaching the model.** Asked for Monroe's Bacon number with no help, the
model called it unsupported and used `-lowest-sum 1`. Docsearch does not
surface the graph section for "Kevin Bacon". Three versions of the
`cast.csv` sample note (`samples.go`) followed. The last one spells out
the pipeline and what each output column holds: `actor` is the start on
every row, `movie` the node reached.

The review turn had kept answers that printed nothing as "verified". It
now says when a run printed no rows (`noRows`, `TestNoRows`).

**The eval.** Two new cases. The route to Chaplin passes. Monroe's Bacon
number fails: the model starts the traverse from Monroe and filters on
`actor`. The full eval scored 41/45. Its other failures also fail on HEAD:
`quickest-from-syd` keeps the `src` column; `doc-latest-changes` is stale
since v4.148.3; `orders-per-month` is the known order-dependent case. So
the note and the review change cost nothing measured.

**Teaching it through the codelab.** Ross suggested a small cast file in
the codelab data, which the binary embeds. That way the docs can teach
the pattern, and docsearch can find it. `doc/codelab-data/cast.csv` is 31
real rows, 1.2 KB: the shortest routes from Kevin Bacon to seven actors,
plus Seven Samurai, which no route reaches. A slice of the full file keeps
every route the full file's, because a route cannot get shorter in a
subgraph and the tie-break picks among fewer candidates.
`TestCodelabCastIsASlice` holds that true; it failed on an invented row.

The codelab gained "Six degrees of Kevin Bacon: an undirected graph". It
has its own heading because, inside the graph section, its chunk was cut
before the Bacon examples. It says which column holds what, and gives
everyone's Bacon number with the furthest first. With it retrieved, the
long note was no longer needed. It went back to one line about the data
and "an undirected graph (traverse -both)".

The full eval: **42/45, both Bacon cases passing.** The failures are
`quickest-from-syd` and `doc-latest-changes` (both fail on HEAD) and
`flight-city-names`, which passed on one of two reruns. "Monroe's
Bacon number" and "furthest from Kevin Bacon" now come out right. The
Chaplin route sometimes comes without the films (the route column left
out), and one run computed `bacon_number` with `-set` where it needed
`-set-expr`.


### 12.19 A link that asks: `?q=` (2026-11-27)

Ross: "a simple q=\"a question for ask ssql\"". Opening the page as
`https://…/?q=how+do+I+count+rows` asks that question at once, as a
search link does. The page script (`fromLink`, `page.html`) reads
`q`, takes it out of the address bar with `history.replaceState` first, so
a reload, a bookmark or a share does not ask it again, and caps it at
the box's 2,048 characters; the server's own limits still apply. It runs
after a `#s=` session has opened, so `#s=…` with `?q=` asks a follow-up
on that session. Nothing changed on the server: the question goes through
`/api/ask` like a typed one, under the same rate limit, and is logged the
same way.

Asking at once means anyone can make a link that puts a question, and the
model's answer to it, in front of whoever clicks. The question is shown
above its answer, so the visitor sees what was asked; filling the box
without asking would be a one-line change if that ever matters.
`TestPageAsksTheLinksQuestion` opens the page with `?q=` in headless
Chrome against the real handler and a fake model, and checks the
question was shown once with its answer (skipped without Chrome; it
failed before the change).

**Your columns in the link** (Ross, the same day: "there needs to be a
simple way to specify your own columns"). `&columns=order_id,customer,amount`
fills the columns box with that header line and opens it, so the visitor
sees what is sent, and `q` then asks against it:
`?q=total+amount+per+customer&columns=order_id,customer,amount`. With
`columns` and no `q` the page fills the box and waits for a question. It is
the box's own text, so a newline (`%0A`) gives more rows or `--- name`
files. `TestPageSendsTheLinksColumns` checks the answer's badge reads
"checked against your columns"; its first version matched that phrase
anywhere and passed on the old page, because the phrase is in the page's
script, which a DOM dump includes.

### 12.20 Asking from a terminal: `?format=sh` (2026-11-27)

Ross: a way to ask with curl and get an ssql script back.
`/api/ask?format=sh` takes the same JSON and answers in plain text. The
page has an "Ask from a terminal" section with the command, filled in
with its own address:

```
curl -sf --json '{"question":"how many employees are in each department?"}' \
  'https://…/api/ask?format=sh' > answer.sh
```

- **A checked pipeline is a script.** It starts with `#!/bin/bash`, then
  the question and how it was checked as comments (`checkedHow`:
  sample data, your columns, your rows, the generated program, setup
  lines), then "It comes from a model: read it before you run it", and
  the pipeline exactly as it was run. `"header"` works as on the page.
- **Anything else is 422.** The reply comes back as `#` comments, so
  `curl -f` fails and saves nothing, and `--fail-with-body` shows why.
  Every refusal before the model (empty question, too long, busy, rate
  limit) is plain text too, one `# ssql FAQ: …` line. An unknown
  `format` is 400.
- **Still a JSON POST.** A `GET ?q=` would be shorter to type, but any
  page could make its visitors' browsers send questions with `<img>`
  tags, each from a different address, getting around the per-address
  rate limit and tying up the GPU. A browser cannot send a JSON POST to
  another site without asking first (§12.16), and `curl --json` makes it
  short anyway.

Tests: `TestAskScript` (the script runs as it stands, comments and all),
`TestAskScriptRefuses` (each line a comment; the empty question; an
unknown format), both watched failing on the old handler; and
`TestPageAsksTheLinksQuestion` checks the hint names the server. On the
LAN instance with gemma4:26b, the hint's own command saved a script that
printed the department counts, and "can ssql make me a coffee?" exited
22 with the model's reply as comments.

### 12.21 Checking the public instance after an install (2026-11-29)

`scripts/faq/install-public.sh check [URL]` asks the public instance what
a visitor and a terminal would. It runs as you, with no sudo, at the
Funnel address that proxies to 127.0.0.1:8485 (read from `tailscale
funnel status --json`), or at URL. It checks:

- the page, and whether its script is HEAD's (a NOTE, not a failure,
  when the install is behind);
- `/api/health` reports the public instance;
- three refusals that need no model: an empty question as a script (400,
  one comment line), an unknown `format` (400), and a POST that is not
  JSON (415, the cross-site form `sameSite` refuses);
- a question as a script (§12.20): its shape only. The check never runs
  what comes back, because it comes from a model;
- a `?q=…&columns=…` link in headless Chrome (§12.19): the answer's
  badge reads "checked against your columns".

Two questions reach the model and the log. It exits 1 on any failure. It
was watched failing against the LAN instance (health: not public) and a
dead port (every check). The first dead-port run died under `set -e` on a
file curl never wrote, so each output now starts empty. `install` now
ends by pointing at `status` and `check`.

### 12.22 Two newer models against gemma4:26b (2026-11-29)

Ross asked whether to move the FAQ to Inkling 2 Mini (Thinking Machines,
released 2026-11-20), then to try Qwen3.8 27B. Both are open-weight
models of gemma4:26b's size, and both beat Gemma 4 on the coding and
tool-use benchmarks their makers publish. The FAQ's own eval decides
instead: `faq -eval cases.json`, 45 cases, the same `ssql` (v4.148.3)
and HEAD's faq binary, `think: false`, a 32k context. Inkling needed
Ollama 0.40.18 or later; Ross upgraded from 0.30.6 to 0.40.19.

| Model | Build | Score | Mean | Median | Slowest |
|---|---|---|---|---|---|
| gemma4:26b | MoE, about 4B active | **43/45** | **2.2 s** | 1.6 s | 9.6 s |
| qwen3.8:27b | dense, Q4_K_M, 16 GB loaded | 43/45 | 3.6 s | 3.0 s | 11.1 s |
| inkling-2-mini | MoE looped, IQ4_NL, 19 GB | 42/45 | 24.1 s | 24.4 s | 35.5 s |

**The failures:**

- Every model fails `doc-latest-changes`, a stale fact (TODO).
- gemma fails `quickest-from-syd`: the rows are right, the shape is
  not. It fails on HEAD too.
- Qwen fails `update-reads-new-column`. It wrote the right pipeline, a
  column computed from another new column, and labelled the answer
  UNSUPPORTED. Telling a visitor that ssql cannot do what it can is the
  worse kind of wrong answer.
- Inkling fails `doc-first-codelab`, which the other two pass, and
  `total-orders`. On `total-orders` it generated about 11,400 tokens
  until the 2-minute limit cut the request off (Ollama's log: a 500
  after 2m0s). On the public instance that would hold the one GPU while
  visitors queue.

One case either way is within run-to-run noise: `flight-city-names` has
passed and failed for the same model.

**Why Inkling is slow here.** Its generation is fine, about 115
tokens/s. The time goes on the 12k-token prompt, which it reads at about
1,000 tokens/s (512-token batches about 0.5 s apart). It also fills the
24 GB GPU at a 32k context: Ollama reports 0 B free. Each question first
embeds itself with nomic-embed-text for docsearch. Loading that model
evicts Inkling, and Inkling then reloads with an empty prompt cache. The
log shows two model loads about 7 s apart per case. Each case's first
call took about 20 s, and its review call, made while the model was
still loaded, 2–5 s. Running the embedding model on the CPU
(`num_gpu: 0`) or a 16k context would stop the eviction. The prompt
reading alone would still cost around 12 s a question, so it would not
change the result, and it was not rerun.

The only NVFP4 build of Inkling, the format it was trained in, is an MLX
(Apple) build on Ollama, so it cannot run on this RTX 5090.

**Decision: stay on gemma4:26b.** It ties for the best score, and it is
1.6 times faster than Qwen and 11 times faster than Inkling. Qwen is the
fallback if gemma ever regresses: it fits beside the embedding model and
scored the same. Switching means the model name in
`ssql-faq-public.service`, in `ssql-faq-ollama-filter.service` and in
the LAN unit, then a restage and install. Then `install-public.sh check`
(§12.21) and the eval.

### 12.23 A pipeline "checked against your columns" that failed (2026-11-29)

Ross asked by curl, with his own columns (`name,dept,wage`): "who earns the
most and how much is their wage greater than the average". The answer came
back as a script "checked against your columns, not run", and failed when
he ran it:

```
ssql from data.csv | ssql group-by dept -arg-max name wage top_earner -avg wage avg_wage | ssql update -set-expr diff 'top_earner_wage - avg_wage' | ssql to table
Error: record 1: evaluating expression for field "diff": expression references unknown field(s): top_earner_wage
```

**Two faults:**

- **The check.** Schema mode never checked the field names inside an
  expression, only those in flags. That is fixed in ssql itself (DFC170
  §7): every expression flag is now checked against the header, and
  `TestSchemaModeRejectsUnknownExprFields` covers every flag `-spec-json`
  marks as an expression. With the fix the pre-flight sends the model the
  error, and the correction loop takes over. Asked with rows (which run,
  so the same error is raised), one try ended unverified after two
  corrections and another was right first time. Either way the FAQ no
  longer calls a broken pipeline checked.
- **The reading.** "Who earns the most" is about the whole table, but
  every answer grouped by `dept`. The docs showed no whole-table
  `group-by` apart from two decimal examples, and its `-help` did not say
  FIELDS may be left out. Both now do: the help says "with none, the whole
  input is one group", and the codelab has this question over
  employees.csv.

**The eval case.** `own-data-top-earner-vs-average` is Ross's question
with his four rows. Eval cases can now carry `data`, a visitor's paste:
the case is asked with it, and the golden and the answer run over the
visitor's files (`caseBox`, `eval.go`). Before the docs change it failed
three times out of three, grouping by dept. After it, it passed. The full
eval, with the fixed ssql: **44/46**. The failures are
`quickest-from-syd` and `doc-latest-changes`, both failing on HEAD.

The public instance needs the new ssql to get the fix: its slim binary is
built at `stage`.

### 12.24 Tokens in the log (2026-11-29)

Ross asked what a question would cost on a hosted model. Each log line now
carries the counts over every model call the question took (`answer.count`,
`answer.go`):

- `model_calls`: the first call, each correction, and the review;
- `tokens_in`: each call's whole prompt;
- `tokens_out`: what the model wrote.

`review.sh` shows them on each question's line, and in its summary the
totals and the mean per question. Lines from before this have no counts
and are left out of the totals. `-ask` prints them too.

`tokens_in` is what a hosted model bills before caching. Ollama's
`prompt_eval_count` counts the whole prompt even when it comes from cache:
the same 3,617-token prompt sent twice reported 3,617 both times, and its
prompt time fell from 783 ms to 78 ms. So the log cannot say how much was
cached.

Measured on the LAN instance:

| Question | Calls | In | Out |
|---|---|---|---|
| Your columns only, verified (§12.23) | 1 | 10,963 | 94 |
| "summary of the problems ssql solves" (prose) | 1 | 11,593 | 286 |
| "highest average salary", ran on the sample | 2 | 23,196 | 71 |

A pipeline that runs on the sample gets the review call, a second full
prompt, so it costs about twice what a prose or columns-only answer does.
Uncached, that is about 43 such questions per million tokens. Each
correction adds another full prompt. `TestLogCountsTokens` covers a
correction and a review (three calls) against the fake model, which now
reports `prompt_eval_count`.

### 12.25 A Bacon number measured from the person asked about (2026-11-30)

Ross asked the public FAQ for Mel Gibson's Bacon number, and got 0,
marked verified. The model had written:

```
traverse -both -start "Mel Gibson" -depth hops | where -if movie eq "Mel Gibson"
```

That pipeline finds the start itself, 0 hops away. It ran, so it counted
as verified, and the review step was happy with a one-row answer. In
`cast.csv` the true answer is 3: through A Few Good Men, Jack Nicholson,
The Departed, David O'Hara and Braveheart.

**Two fixes:**

- **A check (`startIsTarget`, `answer.go`).** If a `traverse -start X` is
  followed by a `where … eq X`, the answer goes back to the model with the
  reason, before anything runs. A `where` before the traverse filters
  edges, so it does not count. `TestStartIsTargetIsCorrected` shows the
  correction loop recover. Without the check, it was watched failing as
  Ross saw it.
- **The codelab.** The Bacon section did not say that the traverse always
  starts from Kevin Bacon, with the person asked about in the `where`. Nor
  did it say that `hops` exists only because `-depth hops` names it. With
  the check but not this change, the first retry dropped `-depth`. The
  answer then came back unverified, out of corrections. The section now
  says both, with Mel Gibson as the example. The codelab slice gains his
  four route rows (35 rows); `TestCodelabCastIsASlice` still holds.

**Afterwards:**

- Mel Gibson came back as 3, three times out of three.
- Tom Cruise (1) and Audrey Hepburn (2), who are named nowhere in the docs,
  came back right.
- The eval gains `bacon-number-gibson`; the Bacon cases pass 3/3.

### 12.26 Commands from the codelab shown as instructions (2026-11-30)

"How can I get a fuller cast graph?" was answered with the codelab's own
`curl` line for the fetch script, but badged "not verified". The FAQ
accepted only ssql pipelines, plus the install lines from `README.md`
and `doc/install.md` as "setup". It also accepted only one command per
block, so the model's correction dropped the lines that run the script.

**The fix.** `installLines` now also takes the codelab's bash blocks
marked `# codelab: skip`: the commands a reader runs by hand and doc-test
cannot, such as a download, duckdb or an install. Only their lines that
do not run ssql are taken, so a pipeline still has to be verified. A
reply made only of such lines is a "setup" answer, shown and never run.
Its badge now reads "commands from the docs: not run here", since these
are not all install commands.

**Tests.** `TestSetupLines` and `TestAskShellSetup` gain the fetch-script
block. The tests also cover three cases that must not pass: a curl from
anywhere else, a download piped into ssql, and `ssql serve` from a skip
block. Both tests were watched failing without the change.

**On the LAN.** The question came back as "setup" twice, with both the
download and the line that runs it.

### 12.27 Your own data in shared sessions and from a terminal (2026-12-01)

Ross found two gaps:

- **A shared session lost the visitor's data.** The `#s=` link carried
  each question and answer, but not the columns box. Whoever opened it
  could not follow up about the same data. Each session entry now keeps
  `h`, the columns box as it was sent with that question, and the link
  carries it. Opening the link puts the latest question's columns back
  in the box. The box is opened and says how many columns are in use.
  The share note now says the link includes the columns and rows pasted.
  The value goes into a textarea, so a crafted link cannot add markup.
  It is cut to the server's 20 KB cap.
- **From a terminal, only one file.** `"header"` always took
  `--- name.csv` sections, the same as the columns box, but the page
  showed only a question-only command. The "Ask from a terminal" section
  now gives a recipe for any number of files: a `for` loop over
  `head -n 21` under `--- $f` lines, `jq -Rs` to make the JSON, and
  `curl --json @-`. The answer names the files, so the saved script runs
  in their folder. Naming a lone file matters too: a bare paste is
  `data.csv`, which is not what the visitor's file is called.

Tests:

- `TestPageSharedSessionKeepsTheColumns` opens a `#s=` link holding
  columns with a `?q=` follow-up, and checks the answer was checked
  against those columns.
- `TestPageFilesRecipeRuns` copies the recipe off the rendered page and
  runs it with bash in a folder holding orders.csv and customers.csv. It
  checks the saved script was checked on their rows.

Later, at Ross's request, the section also shows the hand-written form:
`"header":"order_id,customer,amount"` (checked against the columns),
and the same with three rows joined by `\n` (run on them).
`TestPageHeaderRecipesRun` runs both as the page shows them.

All three were watched failing on the old page. With gemma4:26b, the recipe
over the two playground files saved a join that ran. The Share button,
clicked in headless Chrome, produced a link whose entry decodes with
`h`.

### 12.28 A terminal refusal is a script that says why (2026-12-01)

Ross asked what a terminal gets when it is over the quota. The answer
was a 429 with one `#` comment line. With the page's `curl -sf`, curl
saved nothing, but the shell's `> answer.sh` had already emptied the
file, so `bash answer.sh` ran and said nothing. He suggested
`echo 'quota exhausted …'`.

Every `?format=sh` refusal is now a refusal script (`refusalScript`).
It is the shebang, the reason and any detail as comments, then
`echo 'ssql FAQ: …' >&2` and `exit 1`. The detail is ssql's failure
and the model's reply. That covers:

- the quota, both per visitor and per day;
- busy;
- an empty or oversize question;
- an answer with no checked pipeline.

The HTTP codes stay (429 with `Retry-After`, 503, 400, 422), so a
program can still tell a refusal from an answer. The page's commands
use `curl -s --fail-with-body`. `answer.sh` then always holds either
the pipeline or the refusal, and curl exits 22 on a refusal, so
`curl … && bash answer.sh` does not run it. The message is single-quoted
with `shellQuote`. Everything the model wrote stays in comments, so
nothing it wrote can run.

Tests:

- `TestAskScriptRefuses` and `TestQuotaRefusalScript` run each refusal
  with bash and check exit 1. They also check that the message is on
  stderr, that nothing is on stdout, and that every other line is a
  comment. Both were watched failing on the old handler.
- `install-public.sh check` now expects the empty question's refusal
  script.

With gemma4:26b, "can ssql make me a coffee?" saved a script that printed
the reason and exited 1; curl exited 22.

### 12.29 The output and the playground in plain view (2026-12-02)

Ross: "the output of the command and the playground should be more
prominent - both are easy to miss". The output sat in a closed "Its
output" fold, and the playground was one small link among the doc
references.

Now an answer shows the first 8 lines of its output under a label that
says what it ran on ("Output on the sample data" or "Output on your
rows"). A button shows the rest when there is more. The playground link
is a filled button ("▶ Open in the playground"), and "Run on your whole
file here" is an outlined one. The doc links sit in one span after them.
A generated Go, Rust or SQL program still shows open, as before.
`TestPageShowsTheOutput` checks the preview, its 8 lines, the show-all
button and the playground button. It was watched failing on the old
page.

### 12.30 A revision that prints nothing does not replace an answer (2026-12-02)

The public log for 2026-12-01 held a run of 16 questions about one task.
The visitor (pasting 11 columns and 60 rows of three files) wanted the
`a_kind` and `z_kind` ids and the `relationship` id annotated with names
from `kind.csv` and `relationship.csv`. The log keeps no outputs, so
each pipeline was rerun over files of the same shape. Most answers were
right. Two shapes were marked verified but were wrong:

- **Two answers printed nothing.** They were 06:12 and 06:17, and both
  were "revised". The join was `-on relationship relationship_name`, an
  id against a name, so it matched no rows. The review step had shown
  the model the first answer's output. The model's revision passed every
  check and replaced the first answer, but it printed no rows. The
  empty-output hint is given to the model only on the first answer, so
  nothing caught it. Now a revision that prints no rows, where the first
  printed some, keeps the first. `noRows` also missed JSON Lines with no
  records, which is the `_schema` header alone. It now catches that too.
  Tests: an "empty correction" case in `TestAskReview`, and two JSONL
  rows in `TestNoRows`. Both were watched failing.
- **`-as kind a_kind_name` copied the id (04:13, 06:19).** Renaming the
  right side's join key gives a column equal to the left key, so the
  "names" were the ids again. The review shown that output replied OK.
  This is not fixed. A check would have to know `join`'s grammar
  (DFC115), so it is listed in TODO.

The final answers of the series (06:21 to 06:28) were right. The
"Michael Caine's Bacon number" answers that evening were right too:
they printed 2.

### 12.31 `join` refuses a copy of its own key (2026-12-02)

Ross chose to fix §12.30's second finding in `join` itself. The other
option was a check in the FAQ.

`join -as KEY NEW`, where KEY is the clause's right key in an inner
join, is now an error in every lane. The check is `refuseKeyCopy` in
`commands/join.go`. It runs in the handler before any lane branches, so
exec, schema mode, record, typed and SQL generation all refuse it. The
message names the key and the column it would copy:

```
join -as kind a_kind_name: kind is the right side's join key (-on a_kind kind), so in an inner join a_kind_name is always a copy of a_kind — name the right field to copy, such as its name or label column, then its new name
```

That message is what the FAQ's correction loop shows the model.

A left, right or full join keeps the form. There the copy is empty where
nothing matched, which makes it a match indicator.

`TestJoinAsKeyCopyIsLoud` covers both `-on` and `-using` in five lanes,
plus a left join that still runs. All ten lane checks were watched
failing on the old `join`.

The repo held one use, in `doc/research/duckdb-vs-ssql.md`, and it was
already malformed (`-as id dept_name name dept_name`). It is now
`-as name dept_name`. `doc/ai-cli-generation.md`, which the FAQ's prompt
uses, says RIGHTFIELD is never the key.

### 12.32 Each attempt in the log, with the visitor's data redacted (2026-12-02)

Ross asked for each attempt to be logged. Until now the log kept only the
final pipeline, so a review could not tell what the corrections fixed,
or whether §12.31's refusal had fired.

Each log line now has `attempts`, oldest first. An attempt is a pipeline
the answer did not keep, with the first line of why:

- one a correction replaced, with ssql's error or the check's message;
- one the review replaced ("replaced by the review's revision");
- a revision the review proposed and the answer did not take ("the
  review's revision failed / did not run / printed no rows; the first
  answer is kept").

`review.sh` shows them as `tried N` and `why` lines before the
pipeline.

**Redaction.** ssql's errors quote the visitor's data: "(available:
…)" lists every pasted column, and a value can appear in a message. The
page promises that pasted data is not kept. With an error per attempt,
the log would have held the column list once per correction. The final
`failure` already leaked it; the 06:15 entry of 2026-12-01 kept
`(available: kind, kind_name)`.

For a question with pasted files, every logged failure, the final one
included, goes through `visitor.redact`. Each word of the pasted files,
whether a column name or a cell value, becomes "…" unless that attempt's
pipeline names it. The pipeline is the model's text and was already
logged.

Tests:

- `TestAskVisitorColumns`, the existing "salary is not in the log"
  check, failed when attempts were first logged. Redaction fixed it.
- `TestRedact` checks a column list and a quoted value.
- `TestStartIsTargetIsCorrected` checks the corrected attempt.
- `TestAskReview` checks each review outcome's attempt.

The first public question after the install showed over-redaction.
ssql's "flag -as: requires 2 argument(s)" was logged as "requires …
argument(s)", because 2 was a value in the pasted files. Words under
three letters are now left alone: they say nothing about the data, and
they are everywhere in ssql's own messages.

On a dev instance, three of the annotate questions with stand-in files
all ended unverified. Two attempts were refused by §12.31:

```
tried 1: ssql from shuffled.csv | ssql join kind.csv -on a_kind kind -as kind a_kind_name | …
   why: Error: join -as kind a_kind_name: kind is the right side's join key (-on a_kind kind), …
```

The model's trouble on those files is the key and `-as` order, not the
refusal. Unverified is better than the "verified" wrong answers of
§12.30. The eval scored 44/47 (94%), and its three misses are older
cases that have no join.

### 12.33 Public only, in a container (2026-12-06)

Ross retired the LAN and tailnet instance and moved the public one into
an LXD container with no network card, as he had done for the Jactl FAQ.
[DFC174](./dfc174_faq_public_only_container.md) is the design and the
results. The code lost its second mode: `privateOnly`, `-lan`,
`tailscale:PORT`, `-public` and `-log-shared` are gone, and `-serve` is
the public mode. `scripts/faq/install.sh` replaces `install-public.sh`,
and `review.sh` reads the container's log (`-old` for the retired ones).
Sections 11 and 12 above describe the instances as they were.

### 12.34 A verified high-pass filter that shifted the frequencies (2026-12-06)

The first visitor question after the container switch-over (§12.33) was
"How do I apply a high-pass filter to a signal?". The answer, verified
after two corrections, was the documented pattern
`fft -phase | where -if frequency ge 10 | ifft`. It ran, and it was
wrong: `ifft` read its rows as bins 0, 1, 2… regardless of their
`index`, so dropping the low bins moved every remaining frequency down.
On 2 Hz + 20 Hz at 100 Hz, the result had 204 samples instead of 256, and
its strongest tone was about 12 Hz. `doc/cli-signal-processing.md`
showed the pattern for a low-pass, a band-pass, a notch and an ECG
high-pass; the model had copied it.

Ross chose both fixes:

- **`ifft` places each row by `index`** (`ssql.SpectrumBins`, used by
  exec and by `IFFTFilter` in generated Go). A dropped bin is zero, so a
  high-pass or a notch by `where` is now right. A repeated, negative or
  fractional index is an error, where `IFFTFilter` used to swallow its
  errors and yield nothing. Bins dropped from the top (a low-pass, a
  band-pass) cannot be told from a shorter spectrum and still shorten the
  signal.
- **The doc's low-pass and band-pass zero their bins** with
  `update -set-expr magnitude 'frequency > 100 ? 0.0 : magnitude'`, and
  the section says why. Each documented form was checked on an exact-bin
  signal: 256 samples and the right tone.

Tests:

- `TestIFFTPlacesBinsByIndex` (`cmd/ssql`): the high-pass gives back
  sin(2π·20t) sample for sample in exec, record and typed, and a repeated
  index is refused. Without the fix, all three lanes gave 216 samples
  and the repeated index exited 0.
- `TestSpectrumBins`: placement, row order without an index, and the
  malformed indexes. A fractional index was first truncated by `GetOr`
  (1.5 read as 1); the index is now read raw.
- **Eval case `signal-high-pass`:** its golden zeroes the bins, so the
  `where` form passes only if `ifft` places bins. It failed with the old
  `ifft` (204 rows, want 256) and passes now.

"Verified" meant the pipeline ran and printed rows; nothing checked what
the rows meant. The eval case covers this question, but not the general
gap.

### 12.35 A pipeline that reads the file it writes (2026-12-08)

A visitor asked: "Can you do a low pass filter and show the original and
filtered signal and the same chart". The answer teed the signal to
`original.jsonl`, filtered it, and read the file back with
`union -file original.jsonl` in the same pipeline. That is wrong four
ways:

- `fft` had no `-phase`.
- Every stage of a pipeline starts at once, so `union` finds no file, or
  part of one.
- `union` stacks the two signals' rows instead of putting them side by
  side.
- The chart plotted only `amplitude`.

It was never corrected. Schema mode's pre-check (`tee` writes nothing
there) failed with "no such file or directory", and the harness reads
that as a file the question imagined (`from sales.tsv`), which no
correction can create. So the answer went out as an illustration.

The harness cannot ask a command which files it writes, so it judges by
names and by what the run wrote:

- **A missing file named by two or more stages** (a `<(…)` counts) goes
  to the correction loop, with why: one stage writes it and another reads
  it, and the way to put two versions side by side is
  `join <(ssql from … | …) -using KEY`. A file named once is still an
  illustration.
- **After a run, a file the run created that another stage names** is
  refused the same way (`selfRead`, from `runResult.created`), for when
  the reader happens to start late enough to read part of the file.

Tests:

- `TestSelfReadIsCorrected`: the visitor's pipeline (with `-phase`) is
  sent back with why, and the join is the verified answer. Without the
  fix, it was an illustration with no attempts, as in the log.
- `TestImaginedFileIsAnIllustration` and `TestSelfRead`: the rule's two
  sides, and that a run reports the files it wrote.

**Eval case `signal-low-pass-beside-original`:** its golden numbers the
original's rows, then joins the filtered signal to them by `index`. In
3 runs out of 3, gemma4:26b answered UNSUPPORTED: nothing in the docs
shows two versions of a signal side by side. It stays as a known gap.

### 12.36 A hint that led the model astray (2026-12-08)

After §12.35 was deployed, the visitor's low-pass question was answered
right one time in two on the live FAQ. The other answer ended its
`<( … )` in `| ssql from csv`, and the eval showed how the model got
there:

1. It ended the `<( … )` in `| ssql to jsonl`, which writes rows without
   a `_schema` line.
2. `join` refused that with the advice for a headerless `.jsonl` file:
   `ssql join <(ssql from jsonl /dev/fd/63)`.
3. The model, following the advice, put a `from` inside the
   substitution.
4. `from csv` over ssql's stream failed on a "bare \" in
   non-quoted-field". (`from tsv` reads the JSON as mangled rows, exit 0.)

Ross asked for the `from csv` hint to be fixed. It was fixed in ssql,
where any user can hit it, not in the FAQ:

- **`from csv` and `from tsv` refuse ssql's own stream** and say to
  leave the stage out (`refuseSSQLStream`, in a run and in schema mode,
  so the FAQ's pre-check sees it).
- **The no-`_schema` advice is in one place** (`noSchemaHeader`, for
  join, union, merge, the set operations and traverse's start file). A
  `<( … )` is told that a stage inside it failed, or that it ends in a
  `to` stage.

Tests: `TestFromDelimitedRefusesSSQLStream` (all four format and mode
cases failed without the fix) and `TestNoSchemaHeaderAdvice` (both
substitutions failed without it).

The eval could not grade an answer drawn as a chart: `dataFor` took
`-x t` for a file name and compared nothing. A chart is now compared by
the rows that reach it.

Result: `signal-low-pass-beside-original` passed 4 times out of 4, each
after one correction (the missing `-phase`). The full eval scored 46/49
(44/47 before the two new cases). The case still depends on whether the
model adds `include t amplitude signal`, as the golden does; without it,
the answer counts as rows right.

The question is now an example on the FAQ page ("How do I low-pass
filter a signal and chart the original and filtered signals together?")
and a playground example (31), which the playground harness runs.
