# ssql CLI Codelab

A guided path through `ssql`, the Unix-pipeline data tool. Every command
below runs against a handful of small files that `ssql codelab` writes
out for you (checked in as [`doc/codelab-data/`](codelab-data/)) — and every
block in this document *is* run, by `codelab-run.sh`, so what you read
is what happens ([DFC125](research/dfc125_codelab_guided_path.md)). `ssql codelab` writes that runner beside the
data: `./codelab-run.sh` executes every block here against your own
install.

**How to use it:** Part 1 gets you doing useful things in about ten
minutes; each block answers a question about the data, and you should
see the answer. Part 2 adds the sophisticated features one at a time,
each introduced by the problem it solves. Type the commands yourself —
the completion and help at the prompt are half the experience.

## Table of Contents

**Part 1 — Ten minutes to useful**
1. [Setup](#1-setup)
2. [Look at a file](#2-look-at-a-file)
3. [Answer questions](#3-answer-questions)
4. [Save and share](#4-save-and-share)

**Part 2 — Going further**
5. [Time series and signals](#5-time-series-and-signals)
6. [Make it fast](#6-make-it-fast)
7. [Generate code](#7-generate-code)
8. [Distributed data](#8-distributed-data)
9. [Pipelines from programs](#9-pipelines-from-programs)
10. [Reference](#10-reference)

---

# Part 1 — Ten minutes to useful

## 1. Setup

**Install Go.** Any Go 1.21 or newer is enough to run `go install`: it
reads the version ssql is built with from the module and downloads that
toolchain by itself. On Ubuntu 24.04 or Debian 13 the distribution
package is fine (Go 1.22 / 1.24; the first `go install` then fetches
Go 1.26 and takes about a minute):

```bash
# codelab: skip — installation (run once by hand)
sudo apt-get install -y golang-go
go install github.com/rosscartlidge/ssql/v4/cmd/ssql@latest
```

On **Ubuntu 22.04** `golang-go` is Go 1.18, which is too old to fetch a
newer toolchain: `go install` fails with eight lines like
`package cmp is not in GOROOT (/usr/lib/go-1.18/src/cmp)`. Install the
newer package Ubuntu ships alongside it and use that `go`:

```bash
# codelab: skip — Ubuntu 22.04 only (run once by hand)
sudo apt-get install -y golang-1.22-go
export PATH="/usr/lib/go-1.22/bin:$PATH"   # add to ~/.bashrc too
go install github.com/rosscartlidge/ssql/v4/cmd/ssql@latest
```

Debian 12's `golang-go` is Go 1.19, also too old: download Go from
<https://go.dev/dl/>. On macOS use `brew install go`; elsewhere download
Go from <https://go.dev/dl/>. Prefer not to install Go at all? On
Debian or Ubuntu there is a `.deb` (see
[Installing ssql](install.md#option-6-debian-packages)), and the
[releases page](https://github.com/rosscartlidge/ssql/releases/latest)
has a prebuilt `ssql` for Linux, macOS and Windows — unpack it and put
the binary somewhere on your PATH. Everything in this tutorial works
with it except section 7, *Generate code*, which compiles Go and needs
the `go` command.

**Put `ssql` on your PATH.** `go install` writes the binary to
`$HOME/go/bin` (`$(go env GOPATH)/bin` if you have changed GOPATH),
which is not on the PATH by default. Add it once for future shells and
once for this one, then check it answers:

```bash
# codelab: skip — PATH setup (run once by hand)
echo 'export PATH="$PATH:$HOME/go/bin"' >> ~/.bashrc
export PATH="$PATH:$HOME/go/bin"
ssql version
```

**Write out the codelab data.** The sample files ship inside the
binary — `ssql codelab` writes them to a directory (default
`ssql-codelab`), so there is nothing to clone:

```bash
# codelab: skip — data directory (run once by hand)
ssql codelab
cd ssql-codelab
```

If you edit a file while experimenting and want the original back,
`ssql codelab -force` rewrites the set.

**Turn on completion in your shell.** ssql is designed to be
*discovered from the prompt*: Tab completes commands, flags and file
names; Ctrl-X f completes field names and field values from your data,
at any point in a pipeline; Ctrl-X h explains whatever is under your
cursor.
A plain terminal is all you need: a long answer opens in your pager
(`q` brings the line back) and a short one prints below the prompt.
(Already a tmux user? The answers pop up over your line there —
[tmux for the ssql Codelab](tmux-for-ssql.md) has the two settings that
matter. If not, don't bother now; nothing here needs it.)

This is the most important line in the tutorial. It works in bash (the default shell on Debian, Ubuntu
and most Linux; in zsh, the default on a Mac, type `eval "$(ssql -shell-init zsh)"`
instead and put that line in `~/.zshrc`; the keys below are the same):

```bash
# codelab: skip — shell setup for your interactive session
eval "$(ssql -shell-init)"
```

What that line does: `ssql -shell-init` prints a few hundred lines of plain
bash — the completion function, the key bindings, nothing else; no
network, nothing written — and `eval` runs them in this shell. You can
read it first with `ssql -shell-init | less`. If `ssql` is not found or
fails, its error goes to the terminal and nothing is evaluated (the
output is empty), so the shell is unchanged. Prefer a file you can keep
and read? `ssql -shell-init > ~/.ssql.bash`, then `source ~/.ssql.bash`.

It applies to the shell you typed it in. To have it in every new shell,
add it to your `~/.bashrc` once — guarded, so a machine without ssql
stays quiet:

```bash
# codelab: skip — make the completion permanent (run once by hand)
echo 'command -v ssql >/dev/null && eval "$(ssql -shell-init)"' >> ~/.bashrc
```

**Try it.** Type each line up to the marked key and press that key
(`<TAB>` is the Tab key; `<Ctrl-X f>` is holding Ctrl while pressing x,
then pressing f on its own, and `<Ctrl-X h>` the same with h; none of
these lines is finished with Enter):

```
ssql <TAB><TAB>                            # every command
ssql from emp<TAB>                         # the FILE name
ssql from employees.csv | ssql where -if <Ctrl-X f>        # the file's FIELD NAMES
ssql from employees.csv | ssql where -if dept eq <Ctrl-X f>   # its VALUES
ssql from employees.csv | ssql group-by dept -sum salary<Ctrl-X h>   # what is this flag?
```

Why two Tabs on the first line? When more than one completion fits and
they share no common start, bash rings the bell on the first Tab and
lists the candidates on the second — that is bash, for every program.
`ssql from emp<TAB>` completes on the first press because only one file
fits. To see the list on the first Tab everywhere, add this to
`~/.bashrc`:

```bash
# codelab: skip — optional readline setting (run once by hand)
echo "bind 'set show-all-if-ambiguous on'" >> ~/.bashrc
```

Why two keys? bash's Tab completion can only see the command you are
typing, not the stages before the `|`, so it cannot know which file the
fields come from. Ctrl-X f reads the whole line. If you press Tab in a
field or value slot anyway, bash inserts a `Use-Ctrl-X-f` reminder; press
Ctrl-X f and it is replaced with the real completions. (In the `ssql
serve` workspace, which you meet in section 4, Tab does everything,
because that console owns the whole line.)

Every ssql key is Ctrl-X and then a letter, the same in emacs and vi
mode (`set -o vi`), with no hurry over the second key. Ctrl-X ? lists
them all.

A pipeline grows long. Bash's editor key, Ctrl-X Ctrl-E (`v` in vi
command mode), opens the line in your editor, and with ssql's bindings
the pipeline arrives laid out one stage to a line; save and quit, and
bash runs it. Neovim users can have completion and help in there too:
see [Editing a pipeline in your editor](cli-shell.md#editing-a-pipeline-in-your-editor).

From here on, whenever a flag or field name is mentioned, remember you
never have to type it from memory.

**Two checks before starting.** Make sure this shell finds `ssql`
(that is your `~/.bashrc` PATH line at work — if this says "command not
found", run the `export PATH=…` line from above in this shell) and that
you are in the data directory (`ls` should show `employees.csv` and
friends):

```bash
ssql version
ls
```

## 2. Look at a file

`from` reads a file (format from the extension), `to table` prints it:

```bash
ssql from employees.csv | ssql to table
```

Ten people, eight fields.

**What flows between the stages.** Leave off `to table` and you see the
form every command reads and writes — JSON Lines, one record per line,
with a first line that names the fields and their types:

```bash
ssql from employees.csv | ssql limit 2
```

```
{"_schema":{"fields":["name","age","dept",…],"types":{"age":"int","name":"string",…}}}
{"name":"Alice","age":35,"dept":"Engineering","salary":95000,"city":"SF",…}
{"name":"Bob","age":28,"dept":"Sales","salary":65000,"city":"NYC",…}
```

That is the default output of every pipeline: `from` turns the file into
it, each stage transforms it, and a `to` stage at the end turns it into
something for people or other programs. Because it is plain JSON Lines,
you can also stop anywhere — `> saved.jsonl` keeps a result you can read
back later with `ssql from saved.jsonl`, and `| jq` inspects it. For
*other* tools, end with `to jsonl` (or `to json` for one array) so the
`_schema` line is left out: `to jsonl` is exactly the newline-delimited
JSON that DuckDB's `COPY … TO 'f.json'` writes and its `read_json_auto`
reads, and that PostgreSQL's `row_to_json` produces one row per line;
`to json` is DuckDB's `ARRAY true` form and Postgres's `json_agg`. With
the header still in, DuckDB reads one phantom row.

**Coming back the other way** needs nothing special: a file or a pipe
from another tool simply has no `_schema` line, and `from` works the
fields out from the first thousand records — so a column that is NULL in
the first row is still a column (a field that only turns up later than
that stops the pipeline with a message saying how to widen the sample,
rather than quietly vanishing). Both shapes read the same way, by
extension or by name:

```bash
# codelab: skip — needs duckdb on PATH
duckdb -c "COPY (SELECT * FROM 'employees.csv') TO 'emp.json'"                      # one object per line
duckdb -c "COPY (SELECT * FROM 'employees.csv') TO 'emp_array.json' (ARRAY true)"   # one array
ssql from emp.json | ssql where -if salary gt 90000 | ssql to table
ssql from emp_array.json | ssql where -if salary gt 90000 | ssql to table
duckdb -json -c "SELECT dept, avg(salary) AS avg FROM 'employees.csv' GROUP BY dept" | ssql from json - | ssql to table
```

```bash
# codelab: skip — needs psql and a database
psql -At -c "SELECT row_to_json(t) FROM employees t" | ssql from jsonl - | ssql to table
psql -c "\copy (SELECT * FROM employees) TO STDOUT CSV HEADER" | ssql from csv - | ssql to table
ssql from employees.csv | ssql to csv | psql -c "\copy employees FROM STDIN CSV HEADER"
```

Both engines were checked in both directions, NULLs included: an empty
CSV cell loads as NULL, and a JSON `null` is a field without a value in
ssql — the column keeps its name even if every row is NULL, a condition
on it is simply false for that row, and it is never mistaken for `0`. Dates and timestamps arrive as strings, which sort and compare
correctly while they share one ISO form. To compute with one, or when the
forms are mixed, make the column a time: `ssql cast -type ts time` (section
3) reads what DuckDB and Postgres write — `2026-01-02 10:30:00`,
`2026-01-02T10:30:00`, `2026-01-01 23:30:00+00`, a bare date — and
`date(ts)` does the same inside an expression
([DFC128](research/dfc128_json_interchange_and_time_type.md)). Columns
read from JSON come out in name order, since a JSON object has no column
order to keep; CSV keeps the header's.

**Formats.** `from FILE` picks the reader from the extension: `.csv`,
`.tsv`, `.json`, `.jsonl`, `.parquet`, `.arrow`, `.xlsx`, `.wav`, and
`.log` or `.txt` as one record per line. Name it instead when the
extension lies or the input is a pipe: `ssql from csv FILE`, `ssql from
jsonl -` and so on. On the way out, `to` writes `table`, `csv`, `tsv`,
`json`, `jsonl`, `parquet`, `arrow`, `xlsx`, `markdown` and `wav`, plus
the visual sinks `chart`, `explore` and `animate` (section 4). Tab after
`ssql from ` or `ssql to ` lists them.

Before anything else, ask the file to describe
itself — one row per field with type, count, missing values, distinct
values, and the numeric spread:

```bash
ssql from employees.csv | ssql describe | ssql to table
```

To see just the columns and their types, ask the pipeline for its schema;
`-data` makes the answer a table like any other, and the pipeline can be
as long as you like (the types follow the fields through it):

```bash
ssql generate schema -pipeline 'ssql from csv employees.csv | ssql group-by dept -count n -avg salary avg' -data | ssql to table
```

`describe` is the first thing to run on *any* unfamiliar file. Then the
everyday moves — take a few rows, filter, sort, pick columns:

```bash
# Who works in Engineering?
ssql from employees.csv | ssql where -if dept eq Engineering | ssql to table
```

```bash
# Highest paid first
ssql from employees.csv | ssql sort -desc salary | ssql include name dept salary | ssql to table
```

```bash
# The three most recent hires (sort by date, keep the last 3)
ssql from employees.csv | ssql sort hire_date | ssql limit -last 3 | ssql to table
```

`limit N` is the first N rows; `limit -last N` is the tail.

**AND, OR and NOT without an expression language.** A `where` is made
of *clauses*. Every `-if` inside one clause must hold — that is AND:

```bash
# Engineers who are over 30 (both conditions): 3 rows
ssql from employees.csv | ssql where -if dept eq Engineering -if age gt 30 | ssql include name dept age city | ssql to table
```

A `+` on its own starts a new clause, and a row passes if *any* clause
passes — that is OR. Read the `+` as "or, alternatively":

```bash
# Engineers over 30, OR anyone in Chicago: the 3 rows above plus 3 from Chicago
ssql from employees.csv | ssql where -if dept eq Engineering -if age gt 30 + -if city eq Chicago | ssql include name dept age city | ssql to table
```

Writing `+if` instead of `-if` negates that one condition — NOT:

```bash
# Engineers who are not in SF: 1 row
ssql from employees.csv | ssql where -if dept eq Engineering +if city eq SF | ssql include name dept city | ssql to table
```

Two conveniences on top. `-not` inside a clause negates the *whole
clause* — "not (engineer and over 30)" without rewriting it as two
clauses — and `-invert` negates the whole `where`, keeping the rows the
filter would have dropped (grep's `-v`):

```bash
# Everyone EXCEPT engineers over 30: 7 rows
ssql from employees.csv | ssql where -not -if dept eq Engineering -if age gt 30 | ssql count
# The complement of the OR example above: 10 - 6 = 4 rows
ssql from employees.csv | ssql where -invert -if dept eq Engineering -if age gt 30 + -if city eq Chicago | ssql count
```

So: `-if … -if …` within a clause is AND, `+` between clauses is OR,
`+if` negates one condition, `-not` negates a clause, `-invert` negates
the lot. The same clause grammar (including `-not`) drives `update -if …
-set …`, where each clause is one "if these hold, set that" rule. When a
condition needs arithmetic or functions the flag form cannot say,
`-if-expr` takes a full expression. While you type one, Ctrl-X h inside
the quotes shows the function reference; on a function name, or inside
its parentheses, it shows just that function (`ssql functions bucket`
prints the same entry at the prompt):

```bash
# Expressions: string functions, arithmetic, comparisons
ssql from employees.csv | ssql where -if-expr 'salary / age > 2500 && status == "active"' | ssql include name age salary | ssql to table
```

When a value comes from outside (a script variable, a form field), do
not splice it into the expression text: bind it with `-param NAME TYPE
VALUE`, and the expression names it like a field. The value is then data
whatever it contains, and a generated program exposes it as a flag:

```bash
CITY=SF
ssql from employees.csv | ssql where -if-expr 'salary > floor && city == where' -param floor int 100000 -param where string "$CITY" | ssql to table
```

Two fields compare with `-if-field` (Tab completes both names), and
`-set-field` copies one column to another. In an expression,
`-param-field NAME TYPE FIELD` binds a column per row under a name of
your choosing, viewed as TYPE: the expression text stays fixed whether
`rate` is a literal or a column, and a column whose name is not an
identifier (`1st`, `a.b`) becomes usable:

```bash
ssql from employees.csv | ssql where -if-field age gt level | ssql include name age level | ssql to table
ssql from employees.csv | ssql update -set-field grade level | ssql include name grade | ssql limit 3 | ssql to table
ssql from employees.csv | ssql where -if-expr 'salary / n > 12000' -param-field n float level | ssql include name salary level | ssql to table
```

An expression you keep retyping can be a **macro**: a named body with
typed parameters in `~/.config/ssql/macros` (here a file in the data
directory, named by `SSQL_MACROS`). A call gives the macro and one field
per parameter; the name completes on Tab and each argument on Ctrl-X f,
and the pipeline runs as the expanded expression in every mode:

```bash
printf 'per_level(salary float, level float) = salary / level\nsenior(level int) = level >= 3\n' > macros
export SSQL_MACROS=$PWD/macros
ssql macro list
ssql from employees.csv | ssql update -set-macro ratio per_level salary level | ssql where -if-macro senior level | ssql include name ratio level | ssql to table
```

Operators for `-if`: `eq ne gt ge lt le contains startswith endswith regex`
(`regex` takes Go's RE2 syntax: no lookahead or backreferences; a pattern
that does not compile is an error).
Everything in the pipe is JSONL, so any stage can follow any other, and
`to csv`/`to json` swap the output shape at the end:

```bash
ssql from employees.csv | ssql where -if city eq SF | ssql include name salary | ssql to csv
```

## 3. Answer questions

Aggregation is `group-by FIELDS` plus one flag per aggregate, each naming
its result column:

```bash
# Headcount, average and top salary per department
ssql from employees.csv | ssql group-by dept -count n -avg salary avg_salary -max salary top_salary | ssql sort -desc avg_salary | ssql to table
```

The aggregate flags are the SQL set: `-count`, `-sum`, `-avg`, `-min`,
`-max` (strings and dates too), `-first`, `-last`, `-any`,
`-count-distinct`, `-string-agg FIELD SEP NAME`, `-median`,
`-percentile FIELD P NAME`, `-stddev`, `-variance` (sample, like SQL),
`-mode`, `-arg-max FIELD BY NAME` (the FIELD from the row where BY is
largest: `-arg-max name salary top_earner` is "who earns the most"),
`-arg-min`, and `-collect` for a list. `-first` and `-last` are arrival
order, so on a file they are the first and last row of each group:

With no FIELDS the whole input is one group. `-arg-max` gives the name
only, so the top salary itself is its own `-max`:

```bash
# Who earns the most, and how far above the average
ssql from employees.csv | ssql group-by -arg-max name salary top_earner -max salary top_salary -avg salary avg_salary | ssql update -set-expr above_avg 'top_salary - avg_salary' | ssql to table
```

```bash
# Who was hired first and last per department, how many cities, and everyone's name
ssql from employees.csv | ssql group-by dept -first name first_hired -last name last_hired -count-distinct city cities -string-agg name ", " members | ssql to table
```

An aggregate no flag names is a **fold**: `-stream-expr INIT EVERY
FINAL NAME` keeps a state object, steps it with every row, and reads
the result at the end ([EXPRESSIONS.md](EXPRESSIONS.md#folds--stream-expr-init-every-final-name)
has the rules):

```bash
# A level-weighted average salary per department: the state is (weighted sum, total weight)
ssql from employees.csv | ssql group-by dept -stream-expr '{s:0, w:0}' '{s: s + salary * level, w: w + level}' 's / w' weighted | ssql to table
```

```bash
# Top 3 earners without sorting everything (a heap, O(3) memory)
ssql from employees.csv | ssql top 3 -field salary | ssql include name salary | ssql to table
```

```bash
# Distinct cities, and how many rows survive a filter
ssql from employees.csv | ssql include city | ssql distinct | ssql to table
ssql from employees.csv | ssql where -if status eq active | ssql count
```

Two files that share a key join with `join FILE -using KEY`. `orders.csv`
has one order for a customer who does not exist — an inner join drops it,
`-type left` keeps it with the customer fields empty:

```bash
ssql from orders.csv | ssql join customers.csv -using customer_id | ssql include order_id name country amount | ssql to table
```

```bash
# Revenue per country, shipped orders only
ssql from orders.csv | ssql where -if status eq shipped | ssql join customers.csv -using customer_id | ssql group-by country -sum amount revenue -count orders | ssql sort -desc revenue | ssql to table
```

The other way round, "which customers have NOT done something", is not
a join at all: `except` keeps the rows on stdin whose key is absent from
a second source, and `intersect` the ones whose key is present. The
customer row comes out unchanged, nothing from the orders is added. Both
sides can be files or pipelines:

```bash
# Customers with no shipped order (an anti-join): Umbrella's orders are cancelled or pending
ssql from customers.csv | ssql except -file <(ssql from csv orders.csv | ssql where -if status eq shipped) -using customer_id | ssql to table
```

```bash
# Customers with at least one pending order (a semi-join)
ssql from customers.csv | ssql intersect -file <(ssql from csv orders.csv | ssql where -if status eq pending) -using customer_id | ssql to table
```

Without a key the whole row is compared, which is SQL's `EXCEPT` and
`INTERSECT`: rows of one file not in another. Both are distinct by
default; `-all` keeps duplicates.

```bash
# Shipped orders that are not also small orders
ssql from orders.csv | ssql where -if status eq shipped | ssql except -file <(ssql from csv orders.csv | ssql where -if amount lt 1000) | ssql include order_id amount | ssql to table
```

Reshape when the shape is the problem. `pivot` turns a value column into
columns; `unpivot` is its inverse (the SQL name for "melt"):

```bash
# Amount by product and status, as a grid
ssql from orders.csv | ssql pivot -row product -col status -val amount -func sum | ssql to table
```

```bash
# Quarter columns want to be rows before you can group or chart them
ssql from sales_wide.csv | ssql unpivot -id product -col quarter -val revenue | ssql group-by quarter -sum revenue total | ssql sort quarter | ssql to table
```

Real files are ragged. A spreadsheet export writes the region only on
the first row of its block; `fill` carries values down and defaults the
missing (an empty cell *is* missing — never a phantom zero):

```bash
ssql from sheet.csv | ssql fill -down region -default sales 0 | ssql group-by region -sum sales total -count stores | ssql to table
```

When a blank numeric cell *means* zero — nothing sold, nothing to add —
say so at the source with `-empty zero`, and every lane reads it that
way, the compiled typed program included (which otherwise refuses a
blank in a numeric column, since a struct cannot hold a missing value):

```bash
ssql from csv sheet.csv -empty zero | ssql group-by store -sum sales total | ssql sort -desc total | ssql to table
```

And text becomes data with `from lines` + `extract`: named regex groups
become fields, lines that don't match fail loudly unless you `-skip`:

```bash
ssql from lines app.log | ssql extract -field line -re '^(?P<ts>\S+) (?P<lvl>\w+) (?P<msg>.*)$' -skip | ssql to table
```

```bash
# Captures are strings on purpose — cast when you need numbers
ssql from lines app.log | ssql extract -field line -re '^(?P<ts>\S+) (?P<lvl>\w+)' -skip | ssql group-by lvl -count n | ssql sort -desc n | ssql to table
```

And when there is no data yet, make some: `from range N` is N rows of
an int `n` (from 1; `-start`, `-step`, `-field` change what the rows
hold) and every other column is an expression on it — a fixture, a
demo or a benchmark source that needs no file, in every lane:

```bash
ssql from range 5 | ssql update -set-expr sq 'n * n' -set-expr kind 'n % 2' | ssql to table
```

Columns derived from `n` alone are monotonic or periodic; `hash(n)`
(and `hash(n, seed)` for a second, independent column) gives them
spread — a reproducible 32-bit mix that is the same in every lane and
on every machine, so a fixture with realistic keys and amounts is one
line and no file:

```bash
ssql from range 1000 | ssql update -set-expr key 'hash(n) % 10' -set-expr amount 'hash(n, 1) % 500' | ssql group-by key -count rows -sum amount total | ssql sort key | ssql to table
```

Derive new columns with `update`; `rename` and `cast` tidy names and
types:

```bash
ssql from employees.csv | ssql update -set-expr band 'salary > 90000 ? "high" : "standard"' | ssql group-by band -count n -avg age avg_age | ssql to table
```

```bash
ssql from employees.csv | ssql rename -as dept department | ssql cast -type level float | ssql include name department level | ssql limit 3 | ssql to table
```

Expressions have the numeric functions DuckDB has — `sqrt`, `ln`,
`log10`, `log(b, x)`, `pow`, the trig set, `round(x, places)`, `gcd`,
`factorial` and more (`ssql functions -category math`). A result that is
not a number (`sqrt` of a negative, `ln(0)`, a division by zero) is
absent on that row rather than an error:

```bash
ssql from employees.csv | ssql update -set-expr root 'round(sqrt(salary), 2)' -set-expr lg 'round(ln(salary), 3)' -set-expr per_level 'round(salary / level, 1)' | ssql include name root lg per_level | ssql limit 3 | ssql to table
```

`time` is a type too. A date in a CSV is just text until you say
otherwise; cast it and `where` compares instants, `sort` is
chronological whatever form each row was written in, and expressions get
the time's methods (`.Year()`, `.Weekday()`, `.Sub(…)`). It travels
between stages as RFC 3339. A cast never invents a value: one that is not
of the type — `N/A` in a column you cast to int, `soon` in one you cast to
time — stops the pipeline and names the field and the value, rather than
becoming `0`. Add `-invalid missing` when the data really is like that:
those values are left empty, and `cast` says how many there were. Cells
are trimmed before they are typed, in every lane: `  7` reads as the
number 7 and ` a ` as `a`. DuckDB trims only what it parses as a number,
so `generate sql` keeps a text cell's padding — the one place the SQL
lane reads a CSV differently.

```bash
ssql from employees.csv | ssql cast -type hire_date time | ssql where -if hire_date ge 2021-01-01 | ssql update -set-expr year 'hire_date.Year()' | ssql include name hire_date year | ssql sort hire_date | ssql to table
```

### Nested JSON: lists and objects in a field

JSON data often arrives with structure inside a field: a list of tags, an
address object. `events.jsonl` has both. ssql carries such a value
through the pipeline as one `json` field, and three things let you work
with it. A **dotted path** names something inside the value wherever a
field name goes — `addr.city`, `tags.0` (the first element) — so `where`,
`sort`, `group-by`, `include` and `to table` reach in without any new
syntax:

```bash
ssql from events.jsonl | ssql where -if addr.city eq NYC | ssql to table user addr.city tags.0 -only
```

**Expressions see the value as the list or object it is** — `len(tags)`
counts elements, `"go" in tags` tests membership, and every list and map
function in [EXPRESSIONS](EXPRESSIONS.md) applies:

```bash
ssql from events.jsonl | ssql where -if-expr '"go" in tags and len(scores) > 0' | ssql update -set-expr n 'len(tags)' -set-expr best 'sort(scores)[-1]' | ssql include user n best | ssql to table
```

And two commands change the shape. `explode` makes one row per list
element — the move that turns nested data into the flat rows everything
else is good at — and `flatten` turns an object's keys into columns named
`addr.city`, `addr.zip`:

```bash
ssql from events.jsonl | ssql explode tags | ssql group-by tags -count n | ssql sort -desc n | ssql to table
```

```bash
ssql from events.jsonl | ssql flatten addr | ssql group-by addr.city -count n | ssql sort addr.city | ssql to table
```

A row whose list is empty gives no row (add `-keep-empty` for one row
with no value, as a left join would); `group-by -collect` is the inverse
of `explode`. A nested value that just passes through is written back
exactly as it came, as JSON. The [Structured Data](cli-nested-data.md)
codelab takes this further — a list of item objects to a revenue table,
the rules `flatten` enforces, and how the same pipelines come out as Go
and as SQL.

### Graphs: traverse, a join until it stops

Some questions are a join repeated an unknown number of times: every
city you can reach from Sydney, however many flights it takes; everyone
under a manager, at any depth; every part inside an assembly.
`flights.csv` is an edge list — `src`, `dst`, `mins` — and it is the
stream. `traverse` starts at each `-start` node, joins it to the edges,
and joins the cities it found again, round after round, until a round
finds nothing new. `-from src` and `-to dst` name the edge's two ends:

```bash
ssql from flights.csv | ssql traverse -from src -to dst -start SYD -depth hops -path route | ssql to table
```

Each row is a route: `src` the start, `dst` the city reached. The start
itself is the row at depth 0. Each city appears once, reached by the
fewest hops (the default mode, `-fewest-hops`). Perth is two hops away
through Brisbane — but three hops through Melbourne and Adelaide is
quicker. `-lowest-sum FIELD NAME` keeps each city's cheapest route
instead, and `-start` can be given more than once:

```bash
ssql from flights.csv | ssql traverse -from src -to dst -start SYD -start PER -lowest-sum mins total -path route | ssql to table
```

`-all-paths` keeps every route that never visits a city twice, which on
a dense graph is a very large number of rows, so the cheap modes are the
default. `-sum FIELD NAME` totals any edge field along the route,
`-max-depth N` stops after N hops, and `-both` treats every edge as
usable either way. Because the edges are the stream, a `where` before
`traverse` changes the graph: with no leg over five hours, the 330-minute
Brisbane–Perth flight is gone, and Darwin has two routes instead of
three:

```bash
ssql from flights.csv | ssql where -if mins lt 300 | ssql traverse -from src -to dst -start SYD -all-paths -sum mins total -depth hops | ssql where -if dst eq DRW | ssql to table
```

When the starts are a list, `-start-file` reads them from a file or a
pipeline. Its start column must have the `-from` field's name, so
`rename` it first; its other columns come through on every route.
Every city reachable in one flight from Queensland:

```bash
ssql from flights.csv | ssql traverse -from src -to dst -start-file <(ssql from cities.csv | ssql where -if state eq QLD | ssql rename -as city src) -max-depth 1 | ssql to table
```

A tie is broken by value — fewer hops, then the route compared city by
city — never by the order of the file, so every way of running the
pipeline keeps the same row. `generate sql` writes it as a recursive
CTE: all three modes on DuckDB, `-all-paths` on Postgres and DataFusion,
which have no way to visit each node only once.

### Six degrees of Kevin Bacon: an undirected graph

Some graphs have no direction. `cast.csv` says which actor was in which
film: real casts from Wikidata, a 35-row slice of the 12,090 the
playground has. An actor links to each of their films, and a film to
each of its actors, so the edges go both ways: `-both`. Six degrees of
Kevin Bacon is a traverse from him:

```bash
ssql from cast.csv | ssql traverse -from actor -to movie -both -start "Kevin Bacon" -depth hops -path route | ssql where -if movie eq "Marilyn Monroe" | ssql update -set-expr bacon_number 'hops / 2' | ssql include bacon_number route | ssql to table -max-width 0
```

Read the columns carefully. `actor`, the `-from` field, holds the
start, Kevin Bacon, on every row. `movie`, the `-to` field, holds the
node reached, which is a film or a person, so a person is found with
`where -if movie eq NAME`. The route alternates actor and film, so the
Bacon number is half the hops: Marilyn Monroe is 4 hops away, a Bacon
number of 2, through JFK, Jack Lemmon and Some Like It Hot.

Anyone's Bacon number is this same pipeline with their name in the
`where`: the traverse always starts from Kevin Bacon. Starting from the
person instead and keeping their own name finds them where they start,
0 hops away, which is no answer. The `hops` column exists only because
`-depth hops` names it, so keep `-depth` whenever the hops are used.
Mel Gibson is 3:

```bash
ssql from cast.csv | ssql traverse -from actor -to movie -both -start "Kevin Bacon" -depth hops | ssql where -if movie eq "Mel Gibson" | ssql update -set-expr bacon_number 'hops / 2' | ssql include bacon_number | ssql to table
```

For everyone at once, keep the even hops (the people) instead of one
name:

```bash
ssql from cast.csv | ssql traverse -from actor -to movie -both -start "Kevin Bacon" -depth hops | ssql where -if-expr 'hops % 2 == 0' | ssql update -set-expr bacon_number 'hops / 2' | ssql include movie bacon_number | ssql sort -desc bacon_number | ssql to table
```

Toshirō Mifune is not in the output at all: no film here links Seven
Samurai to Kevin Bacon, and `traverse` writes only what it reaches.

The slice is small enough to read, but every route in it comes from the
full file: 12,090 rows, popular films and all of Kevin Bacon's, which
the playground serves. `from` reads a URL as it reads a file, so the
same pipeline runs on all of it with nothing to download first.
Charlie Chaplin is three films away:

```bash
# codelab: skip — reads the full file over the network
ssql from https://rosscartlidge.github.io/ssql/data/cast.csv | ssql traverse -from actor -to movie -both -start "Kevin Bacon" -path route | ssql where -if movie eq "Charlie Chaplin" | ssql include route | ssql to table -max-width 0
```

Kevin Bacon reaches about 8,600 people and films in that file. To explore
it, save a copy once rather than fetching it for every pipeline. Only
`from` reads a URL: a file another command takes, such as `join`'s side
file or `traverse -start-file`, is local, or `<(ssql from URL)`. The URL
serves whatever is on the main branch, not the version you installed;
`scripts/fetch-cast-data.sh` in the repository rebuilds it from Wikidata.

```bash
# codelab: skip — reads the full file over the network
ssql from https://rosscartlidge.github.io/ssql/data/cast.csv | ssql to csv cast_full.csv
ssql from cast_full.csv | ssql traverse -from actor -to movie -both -start "Kevin Bacon" -depth hops | ssql where -if-expr 'hops % 2 == 0' | ssql update -set-expr bacon_number 'hops / 2' | ssql group-by bacon_number -count people | ssql sort bacon_number | ssql to table
```

That file is a demo, not all of cinema. It holds every film in 60 or more
Wikipedia languages, plus all of Kevin Bacon's, which keeps it small
enough for the playground to load. So most actors appear only in their
biggest films: Mel Gibson only in Braveheart, which is why he is 3 here
and not 2. For a fuller graph, run the script that builds the file with a
lower cutoff. It asks Wikidata a decade at a time, so expect minutes, not
seconds, and it needs `ssql` on your PATH:

```bash
# codelab: skip — fetches from Wikidata
curl -fsSLO https://raw.githubusercontent.com/rosscartlidge/ssql/main/scripts/fetch-cast-data.sh
less fetch-cast-data.sh   # read a script before you run it
bash fetch-cast-data.sh 40 cast_40.csv
```

For every film, IMDb publishes its own data as tab-separated files: see
[IMDb Non-Commercial Datasets](https://data.imdb.com/non-commercial-datasets/).
`title.principals` lists who was in what, `name.basics` names the people
and `title.basics` names the films. They are free for personal,
non-commercial use but may not be redistributed, which is why ssql ships
Wikidata's instead. `title.principals` alone is about 800 MB compressed: a job for `join`
and `traverse` on your own machine, not the playground.

That is the everyday toolkit. Everything in Part 2 makes these same
pipelines faster, bigger, or shareable — the vocabulary does not change.

## 4. Save and share

Any pipeline ends in a format — or in the JSON Lines of section 2 when
you redirect it to a file. `tee` saves that checkpoint *and* passes the
rows on, so you can keep going:

```bash
ssql from employees.csv | ssql where -if dept eq Engineering | ssql tee /tmp/engineers.jsonl | ssql group-by city -count n | ssql to table
head -2 /tmp/engineers.jsonl
```

```bash
ssql from employees.csv | ssql group-by dept -avg salary avg_salary | ssql to json
```

Charts are just another sink — the same pipeline, plus what to plot:

```bash
ssql from employees.csv | ssql group-by dept -avg salary avg_salary | ssql to chart -type bar -x dept -y avg_salary -output salary_by_dept.html
```

Open `salary_by_dept.html` in a browser — `xdg-open salary_by_dept.html`
on Linux, `open salary_by_dept.html` on macOS, or File → Open. It is
written here, next to the data, on purpose: a browser installed as a
snap (Chrome and Firefox on Ubuntu) has its own private `/tmp` and
cannot see files other programs put there. For an interactive view of
a whole dataset — a grid with a pipeline bar, completion, charts, and the
same engine running in the page — serve the directory and open the
workspace:

```bash
# codelab: skip — long-running server; run it in a second terminal
ssql serve -listen-http 127.0.0.1:8080 -dir .
# then open http://127.0.0.1:8080
```

The workspace's pipeline bar speaks exactly this codelab's language;
clicking a column header inserts a `sort` stage, choosing chart axes
writes a `to chart` stage, and **Copy CLI** hands back the pipeline as
text. Nothing you do there is a separate feature — it is these commands.

### Keep the types with the CSV

A CSV carries names and text; every reader has to guess the types from
a sample, and a sample cannot see a float on row ten thousand, a date
in a local format, or a code like `1e3` that is text. `to csv -sidecar`
writes the pipeline's types beside the file as a Frictionless
`datapackage.json` — the schema format data portals and the Python
`frictionless` library read — and `from csv` reads it back, so the
types survive the round trip without a sample and without `-type`:

```bash
mkdir -p typed
ssql from employees.csv | ssql update -set-expr bonus 'salary * 0.1' | ssql to csv typed/employees.csv -sidecar
cat typed/datapackage.json
ssql from typed/employees.csv | ssql where -if bonus gt 8000 | ssql to table
```

The same discovery honours a W3C CSV on the Web file
(`employees.csv-metadata.json`) beside the data, and a package someone
else published: a column it types `string` stays text whatever the
cells look like, a `date` column arrives as a time. Your own `-type`
wins over the sidecar, `-no-sidecar` ignores it, and `-sidecar FILE`
names one that lives elsewhere. [CSV Schema Sidecars](csv-sidecars.md)
is the reference: the smallest file that works, the type map and the
`ssqlType` key ssql adds for decimals, int128 and inet. To see the
schema a pipeline would write without writing data:

```bash
ssql generate schema -datapackage -pipeline 'ssql from employees.csv | ssql group-by dept -avg salary avg_salary'
```

---

# Part 2 — Going further

## 5. Time series and signals

*Why:* sensor and log data arrive at irregular moments; charts and
joins want a regular grid.

`sensor.csv` has readings every 7–23 seconds. `resample` reads the
series at regular, epoch-aligned ticks: each tick carries the value in
effect there — the closest reading before it by default, or `-fill
linear` to interpolate between neighbours. Readings that fall between
ticks are not used; where the readings are sparser than the grid, the
gaps are filled the same way. The timestamp may be an epoch number, a
date-time string, or a time column (`cast -type ts time`, section 3);
the ticks come out in the same form it went in:

```bash
ssql from sensor.csv | ssql resample -time ts -every 30s -value temp -value rpm | ssql limit 6 | ssql to table
```

To keep every reading's contribution — an average or a maximum per
minute — downsample instead. That is a composition, not a second
vocabulary: bucket the timestamp, then group. `update -set-bucket NEW
SOURCE WIDTH` adds a field holding the timestamp snapped down to the
width (it is the flag form of `-set-expr minute 'bucket(ts, "1m")'`,
for when you need the bucket inside a larger expression):

```bash
ssql from sensor.csv | ssql update -set-bucket minute ts 1m | ssql group-by minute -avg temp avg_temp -max rpm max_rpm | ssql sort minute | ssql to table
```

### Dates

*Why:* most dates arrive as text in somebody's local convention, and
most questions about them are calendar questions — which month, which
weekday, how many days ago.

`shipments.csv` has `05/01/2026 09:15` dates. A column like that is a
time once you say its pattern; `-format` takes the strftime language
DuckDB and Python use (`%d/%m/%Y %H:%M`), and `-type shipped time` is
implied. The text has no zone of its own, so it is read as a wall clock
in the pipeline's zone — yours, from `TZ` or the system, unless the
source says `-tz`:

```bash
ssql from shipments.csv -format shipped '%d/%m/%Y %H:%M' -tz Australia/Sydney | ssql update -set-expr month 'date_trunc(shipped, "month")' -set-expr weekday 'dow(shipped)' -set-expr hour 'hour(shipped)' | ssql include id shipped month weekday hour | ssql to table
```

The calendar functions are DuckDB's: `year`, `month`, `day`, `hour`,
`minute`, `second`, `dow` (Sunday is 0), `doy`, `week` (ISO), `quarter`,
`epoch`; `date_trunc(ts, "month")`, `date_add(ts, 1, "month")` (month
ends clamp: Jan 31 + 1 month is Feb 28), `date_diff("day", a, b)`
(boundaries crossed), `tz(ts, "America/New_York")` to read one value in
another zone, `strftime(ts, "%b %-d")` to format. `update -set-bucket NEW
SOURCE month` is the flag form of `date_trunc`, and a sink's
`-time-format` renders every time column the way you want to see it
without turning it into text:

```bash
ssql from shipments.csv -format shipped '%d/%m/%Y %H:%M' -tz Australia/Sydney | ssql update -set-bucket month shipped month | ssql group-by month -count n -sum parcels parcels | ssql sort month | ssql to table -time-format '%b %Y'
```

```bash
# Tenure from an ISO date column (read as UTC, as database exports are): whole years crossed
ssql from csv employees.csv -type hire_date time | ssql update -set-expr years 'date_diff("year", hire_date, date("2026-01-01"))' -set-expr hired 'strftime(hire_date, "%b %-d, %Y")' | ssql include name hired years | ssql sort name | ssql limit 3 | ssql to table
```

The zone is chosen once, where the stream starts (`-tz`, else `TZ`,
else `/etc/localtime`), travels in the stream's header so every later
command reads the same calendar, and is frozen by name into anything
`generate` writes — a generated program or SQL answers the same wherever
it runs. `ssql conventions -category data` has the rule; `ssql functions
-category date` the list.

Two series sampled at different moments never share a timestamp, so an
equi-join between them finds nothing. `join -asof FIELD` gives each row
the other side's row that was *in force* at its time: the nearest at or
before (`-after` for at or after), within a key when there is one, and
no farther than `-tolerance`. `alarms.csv` has three alarm times; the
reading current at each one:

```bash
# The sensor reading in force when each alarm fired (the alarm's own ts is kept)
ssql from alarms.csv | ssql join sensor.csv -asof ts | ssql to table
```

### Window (analytic) functions

Window functions (SQL also calls them analytic functions) rank, lag, and
run totals *without collapsing rows*:

```bash
# Salary rank within each department
ssql from employees.csv | ssql window -partition dept -order salary -desc -rank rank | ssql include dept name salary rank | ssql sort dept rank | ssql to table
```

```bash
# Change since the previous reading — the first row has no previous, so guard it
ssql from sensor.csv | ssql window -order ts -lag temp 1 prev_temp | ssql where -if-expr 'prev_temp != nil' | ssql update -set-expr delta 'temp - prev_temp' | ssql include ts temp delta | ssql limit 5 | ssql to table
```

(Without the guard, `update` stops loudly at row one: `float64 - <nil>`.
ssql never invents a value for a missing field.)

The fold from section 3 runs per row here, and over the default frame
(every row up to this one) its state carries from row to row — a
recurrence in one stage:

```bash
# Fibonacci: the state is (a, b), every row steps it, the row's value is b
ssql from range 10 | ssql window -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib | ssql to table
```

Integers are exact and an overflow is an error, so this fold stops at 92
rows (`integer overflow: … does not fit an int64`). An `int128` state —
`int128(x)` widens a value, and a column is int128 by `cast -type COL
int128` or a literal past int64 — runs to fib(184), the largest
Fibonacci number in 128 bits; the 184th step is the same error again:

```bash
# int128 state: exact to fib(184), 39 digits
ssql from range 183 | ssql window -stream-expr '{a:int128(0), b:int128(1)}' '{a:b, b:a+b}' 'b' fib | ssql sort -desc n | ssql limit 1 | ssql to table
```

Money is a `decimal:S` column — fixed-point, exact to the cent, where a
float column sums `0.10 + 0.20` to `0.30000000000000004`. A column is
decimal by declaration (`-type price decimal:2` on `from`, or `cast -type
price decimal:2`), `decimal("0.10")` writes an exact literal, and `*`
keeps every digit (`round(x, 2)` brings cents back):

```bash
# three cents of 0.10, summed exactly; a price times a rate keeps its digits
ssql from range 3 | ssql update -set-expr amt 'decimal("0.10")' -set-expr taxed 'round(decimal("12.34") * decimal("1.0725"), 2)' | ssql group-by -sum amt total -max taxed taxed | ssql to table
```

Signal processing is built in. `signal.csv` is a 5 Hz + 20 Hz mix sampled
at 100 Hz; the FFT finds both:

```bash
ssql from signal.csv | ssql fft -field amplitude -rate 100 | ssql top 2 -field magnitude | ssql include frequency magnitude | ssql to table
```

`spectrogram`, `convolve`, `correlate`, and `from wav` continue from
here — see [doc/cli-signal-processing.md](cli-signal-processing.md).

## 6. Make it fast

*Why:* the pipelines above are correct on a gigabyte too — but you
shouldn't have to read a gigabyte to look at it.

Ask the source, not the pipeline. These read only what they must:

```bash
# Row count from the parquet footer / a newline scan — no parsing
ssql from employees.parquet -records
ssql from csv employees.csv -records
```

```bash
# The last N rows by seeking to the end of the file (0.01s on 14M rows)
ssql from csv employees.csv -last 3 | ssql include name hire_date | ssql to table
```

```bash
# A fast approximate sample via byte-offset seeks, and only the columns you need
ssql from csv employees.csv -sample 3 -sample-seed 7 | ssql include name | ssql to table
ssql from parquet employees.parquet -columns name -columns salary | ssql limit 3 | ssql to table
ssql from csv employees.csv -columns name -columns salary | ssql limit 3 | ssql to table
```

The rule behind these flags: a flag lives on `from` only when the
*source* can do something the pipe stage cannot (seek, read a footer,
prune a column). `limit` is already lazy, so there is no `-limit`.
`-columns` is the one you rarely type: `generate go` adds it for you,
for Parquet and CSV alike, from the columns the rest of the pipeline
uses, and the compiled program then decodes only those (a 14.6 M-row
CSV group-by: 1.05 s with every column, 0.39 s with the one it needs).

Everything streams except the barriers, `sort` and `group-by`, which
hold their input. For an input larger than memory, `-spill DIR` bounds
them: `sort` writes sorted runs of `-memory` size (default 1G) under
`DIR` and merges them; `group-by -spill` sorts by the group fields that
way and then aggregates one group at a time. The result is exactly the
in-memory one; the cost is one write and one read of the data. A tiny
budget here shows the mechanism on the small file:

```bash
# Sort a file that would not fit: runs on disk, merged in order, same answer
ssql from employees.csv | ssql sort dept -desc salary -spill . -memory 1K | ssql include name dept salary | ssql limit 3 | ssql to table
```

For the heavy path, ssql compiles your pipeline to a typed Go program
that runs in parallel — the workspace's ⚡ button does this for the
server-side head, and the next section shows it from the command line.

## 7. Generate code

*Why:* the interpreted pipeline is convenient; a compiled one is fast and
standalone. This section uses your Go toolchain: the first run fetches
the ssql library into Go's module cache (and, on an older Go, the
toolchain the library needs) and takes half a minute; after that a
pipeline compiles in a second or two. If you installed the prebuilt
binary instead of Go, install Go as in Setup first. Same pipeline, one
command:

```bash
ssql generate go -run -pipeline 'ssql from employees.csv | ssql where -if dept eq Engineering | ssql group-by city -count n | ssql to table'
```

`generate go` optimises the pipeline before compiling it — the same
rewrites `generate ssql` shows you (column pruning on parquet, predicate
pushdown, dead-sort elimination). The program's header comment records
both the pipeline you typed and the one it implements; `+O` turns the
optimiser off.

That generated a Go program, compiled it, and ran it. `-mode typed` (the
default) uses per-column Go structs and parallel readers where the
pipeline allows; `-mode record` keeps the dynamic record model. Look at
the program instead of running it:

```bash
ssql generate go -pipeline 'ssql from employees.csv | ssql where -if salary gt 90000 | ssql to csv' | head -40
```

A program is one shape; a **library** is the other. `-package NAME`
emits an importable Go function instead of a `main`: the source stage
becomes the function's input sequence (plus a `FromCSV` reader form for
a CSV source), every `-param` becomes a field of a params struct, the
sink is dropped because the caller consumes the rows, and a failure in
any stage ends the returned sequence with an error instead of exiting
the process — the shape a long-running service needs:

```bash
ssql generate go -package reports -func Headcount -pipeline 'ssql from employees.csv | ssql where -param min int 30 -if-expr "age > min" | ssql group-by dept -count n -avg salary avg | ssql to csv' reports/headcount.go
grep -n '^func \|^type ' reports/headcount.go
```

The caller is ordinary Go: rows in, rows out, parameters per call, and
`errors.As` on the terminal error:

```bash
mkdir -p headcount && cd headcount && cp -r ../reports . && cat > main.go <<'EOF'
package main

import (
	"fmt"
	"os"

	"headcount/reports"
)

func main() {
	f, _ := os.Open("../employees.csv")
	p := reports.HeadcountDefaults() // Min: 30, the pipeline's own value
	p.Min = 40
	for g, err := range reports.HeadcountFromCSV(f, p) {
		if err != nil {
			fmt.Println("failed:", err) // the process is still running
			return
		}
		fmt.Printf("%s: %d people, mean salary %.0f\n", g.Dept, g.N, g.Avg)
	}
}
EOF
go mod init headcount >/dev/null 2>&1 && go get github.com/rosscartlidge/ssql/v4@latest >/dev/null 2>&1
[ -n "$SSQL_MODULE_DIR" ] && go mod edit -replace github.com/rosscartlidge/ssql/v4="$SSQL_MODULE_DIR"  # only inside the ssql repo
go mod tidy >/dev/null 2>&1 && go run .
```

The function's row and result types are plain structs with `json` tags
naming the pipeline's columns, so a handler can `json.NewEncoder(w)`
them straight out. [Library Tour § Embedding in a
service](library-tour.md#embedding-in-a-service) has the service shape.

The same fragments translate to SQL — by default in
[DuckDB](https://duckdb.org)'s dialect. Most of what comes out is
ordinary SQL, and the DuckDB-specific parts are the ones that read files
directly (`FROM 'employees.csv'`), sampling (`USING SAMPLE`), `UNPIVOT`
and `EXCLUDE`. The pipeline goes through the same optimiser as
`generate go` first (`-explain` names the rules, `+O` translates it as
typed), so a `where` on a catalog column prunes the files the SQL
names. If you have DuckDB installed, `-run` hands the SQL to it;
results are byte-identical to the interpreted pipeline — a gate in the
test suite checks every lane agrees:

```bash
ssql generate sql -pipeline 'ssql from employees.csv | ssql where -if status eq active | ssql group-by dept -avg salary avg_salary | ssql to table'
```

```bash
# codelab: skip — needs duckdb on PATH
ssql generate sql -run -pipeline 'ssql from employees.csv | ssql group-by dept -avg salary avg_salary | ssql to table'
```

A sink that names a file makes the statement write it. On DuckDB, `to csv`,
`to tsv`, `to json`, `to jsonl` and `to parquet` become a `COPY … TO`, and
anything `generate sql` cannot write is refused rather than dropped:

```bash
# codelab: skip — needs duckdb on PATH
ssql generate sql -run -pipeline 'ssql from employees.csv | ssql where -if status eq active | ssql to csv active.csv'
```

`-dialect postgres` or `-dialect datafusion` renders the same pipeline
for [PostgreSQL](https://www.postgresql.org) or Apache
[DataFusion](https://datafusion.apache.org): the aggregate spellings
change (`median` becomes `percentile_cont(0.5) WITHIN GROUP`, `-first`
becomes `(array_agg(x))[1]`), Postgres gets a `CREATE TABLE` + `\copy`
prologue because it cannot read a file inside a query, and a stage the
engine has no form for is refused with a message naming it rather than
translated approximately. That includes row order: `-first`, `-last`,
`-collect`, `-string-agg`, `limit` and `offset` read their input's order, which
ssql and generated Go keep but an engine promises only in part. A `sort`
says which order and translates everywhere, with one difference: ssql's sort
is stable, so rows with the same key keep their file order, and an engine's
is not, so `sort dept | limit 1` or `sort dept | group-by -first` may pick
a different one of the tied rows. Sort on enough fields to make the key
unique (end with an id) when the choice matters. DuckDB also documents the order
through a single source, and anything else is refused with the reason. The same equivalence gate runs the generated
SQL on all three engines when they are available
([DFC132 §4](research/dfc132_rust_target_datafusion.md)):

```bash
ssql generate sql -dialect postgres -pipeline 'ssql from employees.csv | ssql sort hire_date | ssql group-by dept -median salary median_salary -first name first_hired | ssql to table'
```

### The pipeline as a Rust program

`generate rust` writes the pipeline as a Rust program on Apache
DataFusion's DataFrame API — one call per stage, so it reads as the
pipeline does and can be extended in Rust
([DFC157](research/dfc157_generate_rust.md)):

```bash
ssql generate rust -pipeline 'ssql from employees.csv | ssql where -if status eq active | ssql update -set-expr bonus "salary * 0.1" | ssql group-by dept -avg salary avg_salary -sum bonus bonus | ssql sort -desc avg_salary | ssql limit 10 | ssql to table' pipeline.rs
```

```rust
pub async fn pipeline(ctx: &SessionContext) -> Result<DataFrame> {
    let df = ctx.read_csv("employees.csv", CsvReadOptions::new().has_header(true)).await?;
    let df = df.filter(col("status").eq(lit("active")))?;
    let e1 = df.parse_sql_expr(r#"("salary" * CAST(0.1 AS DOUBLE))"#)?;
    let df = df.with_column("bonus", e1)?;
    let df = df.aggregate(vec![col("dept")], vec![cast(agg::avg(col("salary")), DataType::Float64).alias("avg_salary"), coalesce(vec![agg::sum(col("bonus")), lit(0i64)]).alias("bonus")])?;
    let df = df.sort(vec![col("avg_salary").sort(false, true)])?;
    let df = df.limit(0, Some(10))?;
    Ok(df)
}
```

Everything that came from a flag is a DataFusion builder: the filter,
the aggregates, the sort. The one expression-language stage, `-set-expr`,
hands DataFusion the SQL expression the datafusion dialect renders —
`parse_sql_expr` is DataFusion's own parser, so the expression has one
translation, the one the oracle lane checks, not a second one in Rust.
Every stage is DataFrame calls — a `-cube` is an aggregate per grouping
set joined on its keys, a keyed `except` an anti join, `unpivot` a union
of one branch per column — except `from range`, whose source is one
`ctx.sql("SELECT … FROM generate_series(…)")` line; a stage the renderer
cannot express as calls would run as SQL over the DataFrame so far,
named in the program's header. What `-dialect datafusion`
refuses, `generate rust` refuses the same way, except the sources the
DataFrame API's readers can take and DataFusion's SQL file table cannot:
a `.tsv` (its delimiter), a `.jsonl` (its extension), and `-type` or a
schema sidecar (a declared schema). The program's `main`
builds the session, runs the function and writes by the pipeline's sink
(`to table` shows it, `to csv`, `to tsv`, `to json` and `to jsonl` write
it to stdout or to a FILE, and `to parquet FILE` writes the file; a time
is an RFC 3339 instant, as DuckDB writes it).

`-run` compiles it with cargo and runs it; `-build PATH` keeps the
binary (about 170 MB, DataFusion statically linked). The crate lives
under `~/.cache/ssql/rust`: the first build compiles DataFusion itself —
several minutes and about 1.3 GB, announced on stderr — and later builds
compile only the program, a few seconds: `-run` compiles it without
optimisation (DataFusion keeps its own), which costs run time only when it
writes a large CSV or TSV, and `-build` optimises it fully. The dependency
versions are pinned in ssql, so DataFusion is compiled again only when an
ssql release changes them. The program's crate and binary are removed
after the run, also when it is interrupted. On the 14.6 M-row file from [Performance,
Measured](performance.md) the program runs the three-key cube in 0.19 s
against the typed Go program's 0.32 s; the table there has the rest.

```bash
# codelab: skip — needs cargo (rustup.rs); the first build takes minutes
ssql generate rust -run -time -pipeline 'ssql from employees.csv | ssql where -if status eq active | ssql group-by dept -avg salary avg_salary | ssql to table'
```

And ssql can rewrite your pipeline into a better one — merging filters,
turning sort+limit into `top`, removing a sort that a later sort makes
pointless:

```bash
ssql generate ssql -explain -pipeline 'ssql from employees.csv | ssql where -if age gt 30 | ssql where -if status eq active | ssql sort -desc salary | ssql limit 3 | ssql to table'
```

(The rewrite carries the pipeline's zone as `-tz NAME` on the `from`
stage, like every generated form; `-as-written` leaves off a zone you
did not type, which is what a preview that compares with your text
wants.) In the workspace this is the **optimise** button; at the prompt, Ctrl-X g
shows the typed Go for the line you're editing and Ctrl-X r compiles and
runs it. Both act on the `ssql` stages only: a `| less` or `> out.txt`
after them, or a `cat file |` before, stays part of your shell line and
receives the compiled program's output exactly as it would the
interpreted one:

```
ssql from employees.csv | ssql where -if age gt 30 | ssql to table  <Ctrl-X g>
ssql from employees.csv | ssql where -if age gt 30 | ssql to table  <Ctrl-X r>
#   [ssql: compiled in 1.4s, ran in 8ms]
```

*Under the hood:* each command, run with `SSQL_MODE=record|typed`, emits
a code fragment instead of data, and `generate` assembles the stream.
`-pipeline` does that plumbing for you; you only need the raw form
(`export SSQL_MODE=typed; … | ssql generate go`) when scripting it.

## 8. Distributed data

*Why:* the data is often on another machine, or in many files. The
pipeline does not change; where it runs does.

Several files at once — each read in parallel, `-source` tags the origin:

```bash
ssql from csv employees.csv employees.csv -source file | ssql group-by file -count n | ssql to table
```

Push work *into* the reader with `--`: the stages after it run per
file, before the streams merge. Locally that is parallelism; over SSH it
is the difference between shipping a filter and shipping a file:

```bash
ssql from csv employees.csv -- where -if dept eq Sales | ssql to table
```

Over SSH, `from ssh HOST PATH` runs ssql *on the host*: it reads the
file there and streams records back, and the stages after `--` run
there too, so a filter that keeps 1% of a large file moves 1% of it.
That means ssql must be installed on every host you fetch from — any of
the usual places (`/usr/bin`, `/usr/local/bin`, `~/go/bin`,
`~/.local/bin`) is found; `-remote-bin PATH` names it elsewhere — and
the host must be reachable as `ssh HOST` from your `~/.ssh/config`:

```bash
# codelab: skip — needs an SSH host with ssql installed
ssql from ssh node1 /data/events.csv -- where -if status ge 500 | ssql group-by service -count n | ssql to table
```

A *catalog* is a CSV of shards: a host, a path, and whatever metadata
describes each shard. `shards.csv` here lists `orders.csv` split by
month — two files, host `local`, a `month` column:

```bash
cat shards.csv
ssql from catalog shards.csv | ssql group-by status -sum amount total -count n | ssql sort status | ssql to table
```

`from catalog` prunes shards by their metadata before opening any of
them (`-if` on catalog columns), tags each record with its origin if you
ask, and pushes the stages after `--` into every shard:

```bash
ssql from catalog shards.csv -if month ge 2026-02 -shard-field shard | ssql group-by shard -count n -sum amount total | ssql to table
ssql from catalog shards.csv -- where -if status eq shipped | ssql count
```

On a cluster the host column names SSH hosts from `~/.ssh/config`, the
shards run where the data lives (so, as with `from ssh`, ssql is
installed on each host; a `bin` column in the catalog names it per host
when it is somewhere unusual), and the optimiser from section 7 pushes
your `where` and `group-by` into them for you (`generate ssql` shows
the rewrite). The same pipeline runs unchanged against any hosts you
have SSH access to.

A directory tree of `key=value` folders (`orders/month=2026-02/…`, the
hive layout most lake tools write) is a catalog too: `from catalog
-hive 'orders/month=*/*.parquet'` makes `month` a column and prunes by
it. The walk through catalogs, hive layouts and the views of section 9
is [Catalogs and Views](cli-codelab-catalog.md).

The SSH operator console is the other direction — leave the data where
it is and log into it: `ssql serve DATA.csv` loads a dataset and answers
over SSH with this same vocabulary (`from-loaded | where … | to table`).
Runbook: [The SSH Operator Console](cli-codelab-serve.md).

## 9. Pipelines from programs

*Why:* a program that builds a pipeline from a user's choices (a report
screen, an API with `?sort=`) must not let those choices change the
pipeline's shape. In SQL that takes a query builder; here the pipeline is
already a list of argument lists, so a program writes that list and
`ssql run` executes it **with no shell**:

```bash
cat > /tmp/report.json <<'EOF'
[
  ["from", "csv", "-arg", "employees.csv"],
  ["where", "-if", "dept", "eq", "Engineering"],
  ["where", "-if-expr", "salary > floor", "-param", "floor", "int", "100000"],
  ["sort", "-arg", "salary", "-desc"],
  ["include", "-arg", "name", "-arg", "salary"],
  ["to", "table"]
]
EOF
ssql run /tmp/report.json
```

Each untrusted value occupies one element, so there is no sequence of
characters that can end it. Three habits make that a guarantee rather
than a likelihood:

- **Positionals as `-arg VALUE`.** A bare element beginning with `-` is
  a flag; `-arg` binds it by count like any flag argument. The command
  path (`from`, `csv`) is not data: take it from a fixed vocabulary.
- **Values in flag slots, never in expression text.** `-if FIELD OP
  VALUE` and `-param NAME TYPE VALUE` are slots; `-if-expr` is source.
- **Check before running.** Every stage is validated against the real
  command grammar, and then its field references are checked by running
  each stage on its input's schema alone (no rows, no output file), so a
  document that names a field no earlier stage produces fails whole, with
  the stage named and the fields available there, before anything runs:

```bash
ssql run -check /tmp/report.json && echo valid
ssql run -print /tmp/report.json
```

`-print` renders the shell form, for a human to read or to paste. `run`
applies the optimiser's rules (section 7) to a document before running
it; `-explain` names them, `+O` runs the document as written. A
nested list in an argument's place is a nested pipeline whose output the
stage reads as a file, the shell's `<(…)` without the shell:

```bash
cat > /tmp/joined.json <<'EOF'
[
  ["from", "csv", "-arg", "orders.csv"],
  ["join", ["from", "csv", "-arg", "customers.csv"], "-using", "customer_id"],
  ["limit", "-arg", "2"],
  ["include", "-arg", "order_id", "-arg", "name", "-arg", "amount"],
  ["to", "table"]
]
EOF
ssql run /tmp/joined.json
```

The other direction is `generate json`: a pipeline you typed, captured
as a document from the stages' own arguments, ready for `run`:

```bash
(export SSQL_MODE=record; ssql from orders.csv | ssql where -if status eq shipped | ssql join customers.csv -using customer_id | ssql to table) | ssql generate json
```

A pipeline too long to read on one line has a text form too: `generate
pretty` writes it as you typed it, one stage to a line and within 80
columns (`-width N`), breaking a long stage between its clauses. The
output is a bash pipeline, so a one-liner becomes a script that runs the
same, and it reads back through `-script`:

```bash
ssql generate pretty -pipeline 'ssql from orders.csv | ssql where -if status eq shipped | ssql join customers.csv -using customer_id | ssql include order_id name amount | ssql to table'
```

A document is also a source for `generate`: `-json FILE` runs it the way
`run` does, with no shell, and generates from its fragments. So a
program that holds a document gets SQL, Go or the optimised text in one
step:

```bash
ssql generate sql -json /tmp/report.json
ssql generate ssql -json /tmp/report.json
```

**Named views.** Several documents can live in one table — a CSV with a
name column and a pipeline column, kept anywhere `from` reads (a file, a
URL, a database) — and `where` is the lookup. `to lines FIELD` writes the
selected row's pipeline as text, and `run -stdin` runs it:

```bash
cat > /tmp/views.csv <<'EOF'
name,pipeline
engineering,"[[""from"",""csv"",""-arg"",""employees.csv""],[""where"",""-if"",""dept"",""eq"",""Engineering""]]"
seniors,"[[""from"",""csv"",""-arg"",""employees.csv""],[""where"",""-if"",""age"",""gt"",""40""]]"
EOF
ssql from csv /tmp/views.csv | ssql where -if name eq seniors | ssql to lines pipeline \
  | ssql run -stdin | ssql include name age | ssql to table
```

A views table is data: `describe` lists the views, `update` rewrites
them, and a view can select another view the same way. `run` refuses two
documents on stdin, so a `where` that matches two rows is an error, not
a surprise.

The reasoning, and the SQL comparison, is in
[DFC134](research/dfc134_pipelines_as_data.md); a table of views over
a partitioned dataset is worked through in
[Catalogs and Views](cli-codelab-catalog.md).

## 10. Reference

Sources: `from FILE` (csv/tsv/json/jsonl/parquet/arrow/xlsx/wav by
extension; `.log`/`.txt` as lines) · `from csv|tsv|jsonl|parquet|lines FILE…`
· `from ssh HOST PATH` · `from catalog FILE` (`-if` prunes on catalog
columns, `-shard-field` tags origin) · `from range N` (N rows of an int
`n`; `-start`, `-step`, `-field`) — flags `-records`, `-sample N`,
`-last N`, `-columns` (csv/tsv/parquet), `-source`, `--` pushdown.

Filter / shape: `where` (`-if`, `+if`, `+` between clauses, `-not`, `-invert`) · `include` · `exclude` · `rename` · `cast` ·
`update` (`-set`, `-set-expr`, `-set-bucket FIELD TS WIDTH`) · `distinct` ·
`limit [-last]` · `offset` · `sample` · `top`.

Aggregate / reshape: `group-by` · `count` · `describe` · `pivot` ·
`unpivot` · `fill` · `extract` · `window` · `resample` · `join` · `union`
· `except` · `intersect` · `merge`.

Signals: `fft` · `ifft` · `convolve` · `correlate` · `spectrogram`.

Sinks: `to table|csv|tsv|json|jsonl|parquet|arrow|xlsx|markdown|wav|chart|explore|animate` · `tee FILE`; no `to` = JSON Lines with a `_schema` header (section 2).

Codegen & serving: `generate go|sql|ssql|json|schema [-pipeline '…']` · `run` · `serve` · `codelab`.

Every command answers `ssql CMD -help` and `ssql CMD -man`; expression
functions are listed by `ssql functions`; `ssql conventions` explains
the shared rules (types, missing values, field order). The workspace,
the SSH console, and the CLI are one vocabulary.

```bash
ssql where -help | head -20
ssql functions | head -12
```

Next on the [learning path](README.md#learning-path): the
[Signal Processing](cli-signal-processing.md) branch if your data is a
time series; otherwise the [Getting Started Guide](codelab-intro.md) — the
Go library the CLI is built on, and what `generate go` produced in §7.
[ai-code-generation.md](ai-code-generation.md) has an LLM write pipelines
for you; [`doc/research/`](research/README.md) is the design record.
