# Big Numbers: Options for Integers Past 2^63 and Exact Decimals

Reference: DFC155
Created: 2026-10-22
Last modified: 2026-12-14

[Back to Index](./README.md)

Status: **survey, 2026-10-22.** Ross: "the fibonacci testing made me
realise that we dont support BigInts or BigFloats — I am not sure that
we should but its worth investigating. What is duckdb's support? Lets
write a DFC on our options."

## 0. The prompt

`from range 94 | window -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib`
is exact to row 91 (fib(92) = 7540113804746346429 < 2^63) and wraps at
row 92: `-6246583658587674878`, then `1293530146158671551`, then another
negative. Nothing says so. v4.121.2 made aggregation results keep their
int64 type precisely so this fold would be exact *to* 2^63; the question
is what happens past it, and whether ssql wants numbers wider than a
machine word at all.

"Big numbers" is four different things, and the answer differs for each:

| | What | Who has it |
|---|---|---|
| **(a) wider ints** | 128-bit integers, ±1.7 × 10^38 | DuckDB `HUGEINT` (native, fast) |
| **(b) arbitrary ints** | any number of digits | DuckDB `BIGNUM` (half-done, §3), Postgres `NUMERIC`, Go `math/big` |
| **(c) decimals** | fixed-point `DECIMAL(p, s)`: money | every engine, Arrow, Parquet; Go only via a library |
| **(d) big floats** | arbitrary-precision floating point | Go `big.Float` only; no SQL engine |

## 1. Where ssql stands (measured 2026-10-22, v4.122.0)

Canonical scalars are `int64` and `float64` ([CLAUDE.md](../../CLAUDE.md)
§Canonical Numeric Types): every reader parses an integer with
`strconv.ParseInt` and falls back to `float64` when that fails; the
typed lane's struct fields are `int64`, `float64`, `string`, `bool`,
`time.Time`; the JSONL header types are `int`, `float`, `string`,
`bool`, `time`, `list`, `map`.

| Input or operation | exec | go-record / go-typed | DuckDB lane |
|---|---|---|---|
| CSV `123456789012345678901234567890` | `float` 1.2345678901234568e+29 | same | `DOUBLE`, same value |
| JSON `{"h":123456789012345678901234567890}` | `float`, same | same | `DOUBLE` |
| `9223372036854775807 + n` (n = 1) | `-9223372036854775808`, silently | same | **error** `Overflow in addition of INT64` |
| `n * 9223372036854775807 * 2` | `-2`, silently | same | **error** |
| `2 ** 70` | `float` 1.18e21 (`**` is float in expr-lang) | same | `DOUBLE` |
| `9007199254740993 * n` (past 2^53) | exact int64 | exact | exact `BIGINT` |
| `group-by -sum x` with x = 2^63 − 1, three rows | `float` 2.7670116110564327e+19 | same | `HUGEINT` 27670116110564327421 exactly |
| fib fold, row 92 onward | wraps | wraps | (no SQL form of `-stream-expr`) |

Three things stand out:

1. **Integer overflow is silent in three lanes and an error in the
   fourth.** That is a divergence of the kind
   [multimode-equivalence-testing.md](./multimode-equivalence-testing.md)
   exists to catch; it is invisible to `TestPipelineEquivalence` only
   because no fixture overflows. Go wraps (the transpiler plan,
   [expr-transpiler-implementation-plan.md](./expr-transpiler-implementation-plan.md)
   §2a, chose "wraps on overflow like Go" to match the VM, which also
   wraps). DuckDB, Postgres and DataFusion all raise.
2. **`-sum` of integers is a float**, exact only to 2^53 ([sql.go](../../sql.go)
   `Sum` accumulates `float64`), where DuckDB widens `sum(BIGINT)` to
   `HUGEINT`. The equivalence normaliser compares as float64 and so
   does not see it. v4.121.2 fixed the same shape for `-min`/`-max`/
   `-first`/`-last`/the folds; `-sum` and `-avg` were left as floats.
3. **Reading** a wide integer loses precision identically everywhere
   (ssql and DuckDB both make it a double), so there is no divergence
   on input — only a loss nobody is told about. A 20-digit id column
   silently becomes a double in every lane.

## 2. What the engines support

### DuckDB 1.5.0 (measured here)

- **`BIGINT`** arithmetic is checked: `+`, `*` raise `Out of Range
  Error`. `sum(BIGINT)` returns `HUGEINT`.
- **`HUGEINT` / `UHUGEINT`** are native 128-bit (`INT128`); `+ - * // %`
  exact, checked (`Overflow in addition of INT128`), cast to and from
  `DOUBLE`. Fibonacci in `HUGEINT` is exact to fib(184) (this said 186
  until 2026-10-25; fib(185) is 2.06 × 10^38, past 2^127). Written to
  JSON as a bare number (`{"h":123456789012345678901234567890}`), which
  `read_json` then reads back as `DOUBLE` — DuckDB's own JSON round
  trip loses it.
- **`BIGNUM`** (the type `VARINT` introduced in 1.1 was renamed; both
  spellings cast to `BIGNUM`) is arbitrary precision — but only
  partly: `+`, `-`, comparison, `sum`, `max` are exact (fib(300), 63 digits, computed exactly by a
  recursive CTE); **`*`, `//`, `%`, `**` return `DOUBLE`**. So it holds a
  big number and adds it, and loses it on the first multiplication.
- **`DECIMAL(p, s)`**, p ≤ 38, native (`INT128` underneath): `+ - *`
  exact and checked ("Overflow in multiplication of DECIMAL(38)"),
  **`/` returns `DOUBLE`**.
- **CSV and JSON readers** infer `DOUBLE` for an integer literal past
  `BIGINT`, exactly as ssql does. There is no big float: `DOUBLE`
  overflows to `inf`.

### Postgres (documented; the rig lane was not up this session)

`BIGINT` raises `bigint out of range`; no 128-bit type; **`NUMERIC`**
is arbitrary precision (131072 digits before the point, 16383 after)
with exact `+ - * /` at a declared or unbounded scale; `sum(bigint)`
returns `numeric`. The one engine where (b) and (c) are both complete.

### DataFusion (documented)

`Int64` arithmetic is checked (an Arrow compute overflow error);
`Decimal128(38, s)` and `Decimal256(76, s)`; no arbitrary-precision
integer; `sum(Int64)` stays `Int64` and overflows loudly.

### Go and ssql's dependencies

- No native `int128`. `math/big` gives `Int`, `Float`, `Rat`
  (arbitrary; pointer types, an allocation per operation, roughly a
  hundred times a machine add; not comparable, so not a map key — a
  group-by key would be its decimal string).
- No standard decimal; `shopspring/decimal`, `cockroachdb/apd`,
  `ericlagergren/decimal` are the usual choices — a new dependency in
  the core module and in every generated program.
- expr-lang v1.17.6 has `expr.Operator("+", "fn")` (operator
  overloading by operand type), so a new value type can take `+ - * / %`
  in expressions without forking the VM. Whether it can also
  *replace* `int64 + int64` with a checked function is to be verified
  (the patcher matches by the overload's parameter types; `func(int64,
  int64) int64` should match).
- Arrow and Parquet have `Decimal128`/`Decimal256`; ssql writes
  neither today (`io.go` maps to int64/float64/string/bool/timestamp).
- The playground, `to explore` and `to table`'s browser view parse
  JSON with `JSON.parse`, which rounds past 2^53. A number wider than
  that must travel as a string to a browser, or be lost there.

## 3. The options

Each option ends with two lines added 2026-10-22 at Ross's request:
**Performance** (what existing pipelines pay) and **Code** (what has to
be written). The numbers come from a micro-benchmark and a 2M-row
pipeline, both run on this machine that day:

| measured (3-op expression `a + b * 2 - c`) | ns/op | allocs |
|---|---|---|
| Go, plain int64 | 0.85 | 0 |
| Go, int64 with overflow checks (sign test, `p/b != a`) | 2.3 | 0 |
| Go, int128 struct (`math/bits` add, mul) | 1.0 | 0 |
| Go, `math/big` with reused scratch values | 45 | 0 |
| Go, `math/big` with a fresh `*big.Int` per result (the `Record` shape) | 205 | 5 |
| expr VM, ssql's compile (`map[string]any` env), VM only | 290 | 5 |
| expr VM, `+ - *` patched to checked calls, VM only | 350 | 8 |
| expr VM, plain, with the per-row env map ssql builds | 540 | 9 |
| expr VM, patched, with the per-row env map | 645 | 12 |

| 2M rows: `from range 2000000`, then `update -set-expr s 'n + n * 2 - 1'`, then `to jsonl` | wall | per row |
|---|---|---|
| exec, or record codegen (both run the VM) | 5.3 s (0.6 s without the update) | 2.4 µs for the update step |
| typed codegen (parallel, `out.S = ((r.N + (r.N * 2)) - 1)`) | 1.7 s | 0.85 µs whole row, of which the arithmetic is 1 ns |

Two facts the probe settled. `expr.Operator` overloading does **not**
fire on ssql's env: the compiler sees `map[string]any` with
`AllowUndefinedVariables` (`cmd/ssql/lib/runtime/runtime.go:115`), so
operand types are unknown and `MaxInt64 + 1` still wraps with the
overload installed; it fires only on a typed struct env, which ssql
does not have. An `expr.Patch` visitor that rewrites every `+ - *`
BinaryNode into a call of a checked function (the `expr_agg.go:376`
precedent) does fire, errors on overflow, and is the mechanism B, C and
E all route through, so B's code is the foundation, not a throwaway.

A census of what a new numeric type touches, from grep: 78 `case int64`
switch arms in 36 non-test files (`core.go` 8, `commands/helpers.go` 6,
`resample.go`, `cast_value.go`, `sql.go`, `io.go`, `coerce_types.go`,
`update.go` 4–5 each, the rest 1–3); 26 `strconv.ParseInt` sites in 17
files, of which the reader fallbacks (`csv_infer.go`, `io.go`,
`core.go`, `cast_value.go`, `typed/io.go`) are the ones a wider literal
changes; 31 int-formatting sites in writers; the schema type enum
(`lib/schema.go:18`, 14 uses in 8 files); the SQL type map
(`generate_sql_dialect.go:745`); the typed sum emission
(`typed_groupby.go:462–499`, which casts every summand to `float64`).

### A. Status quo, documented

int64 exact to 2^63, float beyond, wrap past it. Cost: a paragraph in
`doc/EXPRESSIONS.md`. Leaves finding 1 — a silent wrong answer in
three lanes where the fourth stops — which is the thing the Fibonacci
run actually demonstrated.

- **Performance**: none.
- **Code**: a paragraph in `doc/EXPRESSIONS.md`; nothing else.

### B. Integer overflow is an error, in every lane

The int rule that matches the float rule ("a non-finite number is
absent", DFC133/DFC153 §4.2) and matches all three engines: an int64
`+`, `-`, `*` that overflows stops the pipeline with the expression in
the message, as DuckDB does. Also: `-sum` and `-avg` over integers
accumulate in int64 (exact to 2^63, error past it — or widen, see C)
rather than float64.

- **VM**: not `expr.Operator` — it needs operand types at compile time
  and ssql's env is `map[string]any` (probed 2026-10-22: the overflow
  wrapped with the overload installed). An `expr.Patch` visitor
  rewrites each `+ - *` BinaryNode into a call of a checked function
  that handles the int64 pair and hands every other pair to expr's own
  `vm/runtime` operator; proven on the untyped env, cost in §3's table.
- **Transpiler**: emit `exprfn.Add(a, b)` for int operands (readable;
  the float path unchanged); `BenchmarkExprGo` says what it costs.
- **SQL**: nothing — every engine already raises.
- **Tests**: an equivalence case whose exec lane errors is the
  existing "every lane refuses" shape; the `expr_div_zero_absent`
  precedent.

Half a day to a day. This is the correctness fix; everything below is
capacity.

- **Performance**: VM lanes (exec and record codegen) pay **+60 ns per
  three operators** — the patched calls cost 350 ns against 290 ns for
  the VM alone, and one boxing allocation per operator (the checked
  function returns `any`); that is +20% of the VM's own time and
  **+2.5% of the 2.4 µs per-row update step**, invisible against the
  reader and writer. Typed codegen pays +1.5 ns per three operators on
  a 0.85 µs row, under 0.2%. Float arithmetic, comparisons, strings,
  readers, writers, sort, join and group-by are untouched. `-sum` of
  integers in int64 is slightly *faster* than today (no int→float
  conversion per row). SQL: nothing.
- **Code**: ~400 lines plus tests. Root package: three checked functions
  in `exprfn` (add, sub, mul; 40 lines) and an `expr.Patch` visitor that
  routes an int64 pair through them and every other operand pair
  through expr's own `vm/runtime` Add/Subtract/Multiply so no other
  semantics moves (80 lines, added to `ExprStandardOptions`).
  Transpiler: `binary()` in `expr_go.go:453–495` emits
  `exprfn.AddInt(a, b)` when both operand types are int (30 lines; the
  generated line becomes a call instead of `+`). `-sum`/`-avg` in int64:
  `sql.go:1676,1699` and the typed emission at
  `typed_groupby.go:462–499,795–820` (60 lines). Tests: an equivalence
  case in the `expr_div_zero_absent` shape, transpiler table rows,
  differential corpus entries, a `TestExprGoDifferential` run.

### C. 128-bit integers (`int128`), DuckDB's `HUGEINT` twin

A value type `ssql.Int128` (two `uint64`s, `math/bits` arithmetic; or
`big.Int` behind a fixed-width check). Header type `int128`; written to
JSON as a bare number (JSON allows it; DuckDB writes the same; browsers
lose it past 2^53 — the explore page would show it as a string).

**The widening rule (settled with Ross, 2026-10-22): a column is int128
because it was declared so, never because a value overflowed.** The
first draft of this section said "an int64 result that overflows
becomes int128"; that rule cannot be kept by two lanes. The SQL lane
cannot match it — DuckDB, Postgres and DataFusion all raise on BIGINT
overflow, so agreeing would mean computing every integer expression in
HUGEINT to serve a rare case — and typed codegen cannot either, a
struct field has one Go type fixed at generation time, so no value can
change type at row 92. The consistent rule is the one int and float
already follow: a column's type is decided once, mixing widens, nothing
changes type mid-stream. A column becomes int128 in three ways, each
the same in every lane:

1. **A cast**: `cast -type int128 n` before the arithmetic — the
   explicit lever, and what the Fibonacci fold would use.
2. **A wide literal in the source**: a value past 2^63 in a CSV or JSON
   column types the column int128 (today: float). The SQL lane follows
   because ssql's generated SQL declares CSV column types itself
   (`generate_sql_dialect.go:267`) rather than trusting DuckDB's
   sniffer, which made a 30-digit column DOUBLE in §2.
3. **A sum**: `-sum` over an int64 column accumulates and emits int128,
   which is exactly DuckDB's `SUM(BIGINT) → HUGEINT`. The one widening
   that makes the lanes agree rather than diverge.

Once one operand is int128 the whole expression is (int64 beside int128
widens, as int beside float does), so a cast on one input column is
enough for `n * n + m` to run wide. A literal inside an expression stays
int, so `n * 1000000000000` on an int64 column still errors under B's
rule — DuckDB's answer too. An int128 result that overflows is an error.
A pipeline with no cast, no wide literal and no sum never touches an
int128 value, which is why existing pipelines pay only B's check.

- Covers Fibonacci to fib(184), any sum of an int64 column, money in
  cents to 10^38, 128-bit ids (UUIDs as numbers, IPv6).
- A struct of two words is **comparable**: a group-by key, a sort key,
  a typed struct field with no allocation. This is the property
  `big.Int` lacks.
- SQL: `HUGEINT` on DuckDB (exact twin, native speed); `NUMERIC` on
  Postgres; `Decimal128(38, 0)` on DataFusion holds 38 digits where
  int128 holds 39 — refuse past 10^38 or use `Decimal256`.
- Arrow/Parquet: `Decimal128(38, 0)` or a string.
- Touches: the `Record` value switch (compare, sort, `GetOr`
  promotions), every reader's parse fallback (a 20-digit literal
  becomes int128 instead of float — a visible behaviour change, and
  the right one), the JSON writer, `cast -type int128`, the VM (two
  `expr.Operator` sets), the transpiler (method calls, `Cmp` for
  comparison), typed struct fields and their reader/writer, `-sum`,
  the SQL type map, the catalog. A week.

- **Performance**: existing int64 pipelines pay B's check plus one
  promotion branch per operator; int128 arithmetic itself is 1.0 ns per
  three operators against 0.85 plain (no allocation; a 16-byte struct
  boxed into `any` allocates once, as an int64 does). A type switch
  gaining an arm costs nothing on the arms it does not reach, so
  readers, writers, sort and join stay at today's speed for int64 data;
  only rows that actually hold an int128 pay the wider compare and
  format. The reader fallback runs only when `ParseInt` has already
  failed (today's path to float), so parsing is unchanged. DuckDB's
  `HUGEINT` is native, so the SQL lane pays nothing.
- **Code**: 1,500–2,500 lines plus tests, a week. Every site in the
  census: a sibling arm beside the 78 `case int64` switches (or a
  deliberate skip, each one a decision), the five reader fallbacks, the
  31 formatting sites gaining a case, the schema enum and its 14 uses,
  `cast -type int128`, the typed struct field type with its reader and
  writer, Arrow/Parquet `Decimal128(38, 0)`, the SQL type map, the
  catalog and `doc/EXPRESSIONS.md`. VM and transpiler: the patched call
  from B grows an int128 arm and the promotion rule (100 lines). The
  explore page and the playground need a string form past 2^53.

### D. Arbitrary-precision integers (`math/big`)

Everything in C, with `*big.Int` as the value. Differences: no upper
bound (fib(300), 100-digit ids); an allocation per operation and no
comparability (group-by keys by string); DuckDB's `BIGNUM` is exact
only for `+ - sum max` — a pipeline that multiplies falls to DOUBLE
there, so the DuckDB lane would have to refuse `*` on a big column, and
DataFusion has no form at all. The capability is wider than any
engine's but one; the use beyond Fibonacci is unclear. A week plus a
performance tax on every value switch.

- **Performance**: the arithmetic is **205 ns and 5 allocations per
  three operators** in the `Record` shape (every result a fresh
  `*big.Int` held as `any`), 250× plain int64; 4% of a VM row but 25%
  of a typed row. The reuse form (45 ns, no allocation) is available
  only inside a typed fold, never for an immutable record value. No
  comparability: a big group-by or join key goes through `String()`
  (100 ns and an allocation per row), a sort compare through `Cmp` on
  interfaces. int64 rows pay what C pays; only big rows pay the rest,
  but a pipeline that promotes on overflow promotes every subsequent
  row of that column.
- **Code**: everything in C at the same sites, plus the paths that
  assume a comparable value (group-by, join, `distinct`, typed struct
  keys, `top`'s heap), plus the DuckDB lane refusing `*`, `/`, `%`, `**`
  on a big column and DataFusion refusing the type outright. About C
  plus a fifth, and the harder review.

### E. Fixed-point decimals (money)

`DECIMAL(p, s)` is the type every engine, Arrow and Parquet share, and
the one real users ask for (sums of prices that must be exact to the
cent). Two shapes:

- **A library decimal** (`shopspring/decimal`): full generality, a new
  dependency in the module and in generated programs, a pointer-ish
  value, slow.
- **Scaled int64 with the scale in the schema** — `decimal(18, 2)` is
  an int64 of hundredths, the header says `decimal:2`: `+ - compare sum`
  are int64 ops (exact, fast, comparable, no dependency); `*` rescales
  (18 digits total, overflow by B's rule — in cents that is
  ±9.2 × 10^16 dollars, 92 quadrillion, about a thousand times world GDP;
  $100 trillion is 10^16 cents, well inside); `/` rounds half-even to the
  scale, or is a float as DuckDB's is. SQL maps to `DECIMAL(18, s)` on
  every engine; Arrow/Parquet to `Decimal128(18, s)`. This is what
  people already do by hand ("store cents"); the type makes `to table`
  print `12.34` and `cast -type decimal 2` do the conversion once.
  Three or four days, and it composes with C (an int128 mantissa gives
  `DECIMAL(38, s)`, DuckDB's exact range).

- **Performance**: the scaled-int64 shape costs **nothing on existing
  pipelines** (a new type reached only when a column declares it) and,
  on decimal columns, int64 speed: `+ - compare sum` are one int64
  operation after a scale alignment that is a table lookup; `*`
  rescales by one division by a power of ten; parsing `12.34` as
  hundredths is a `ParseInt` on the digits, cheaper than `ParseFloat`;
  formatting inserts a point into a `FormatInt`, cheaper than
  `FormatFloat`. The library shape (`shopspring/decimal`) has D's
  profile: a `*big.Int` inside, ~200 ns and allocations per operator,
  and a dependency in every generated program's `go.mod`.
- **Code**: 1,000–1,500 lines plus tests, three or four days. A
  comparable value type `ssql.Decimal{Units int64; Scale uint8}`; the
  switch census of C but a narrower surface (most arms reduce to the
  int64 arm after alignment); the schema type string `decimal:2`
  through `lib/schema.go` and every writer's `_schema` header;
  `cast -type decimal 2`; the typed struct tag (`ssql:"price,decimal=2"`)
  with its reader and writer; SQL `DECIMAL(18, s)` on every engine;
  Arrow `Decimal128(18, s)`; the patched call from B grows a decimal
  arm; the catalog and `doc/EXPRESSIONS.md`.

### F. Big floats

`big.Float` has no SQL form (DuckDB, Postgres and DataFusion stop at
`DOUBLE`), no Arrow form, and no use that a decimal or a big integer
does not serve better. Not an option; say so in the docs.

- **Performance** and **Code**: not costed; a `*big.Float` would have
  D's allocation profile with nowhere to send the result.

## 4. Recommendation

1. **Do B now.** *Shipped 2026-10-22, see §6.* It is the bug the Fibonacci run showed: three lanes
   answer wrong where the fourth stops. Loud overflow is the rule in
   every engine ssql translates to, it is the int twin of the
   non-finite rule, and it costs a day. Include `-sum`/`-avg` of
   integers in int64 (today's float accumulation is a quieter form of
   the same thing).
2. **Park C, D and E until a use asks**, and record which to build when
   one does: **C for width** (one promotion rule, native in DuckDB,
   comparable, no dependency) and **E as scaled int64 for money**; D
   only for a request past 38 digits, which so far is only Fibonacci
   past 186. F never.
3. **Document the envelope** either way: integers exact to 2^63,
   floats exact to 2^53, an integer literal past int64 is read as a
   float in every lane (an id that wide belongs in a string column —
   `cast -type` it, or quote it in the CSV).

## 5. Questions for Ross

1. **The overflow rule**: error (every engine's answer, recommended) or
   promote to float (keeps magnitude, loses exactness, matches what
   `-sum` does today)?
2. **Is there a use beyond Fibonacci** — money sums that must be exact
   (→ E), wide ids (→ string, or C), 128-bit arithmetic (→ C)? If
   none, A + B and this DFC is the record of why.
3. **`-sum` of integers**: int64 (exact, error on overflow) or widen to
   int128 (DuckDB's behaviour, needs C)? *Answered in C's widening rule
   (2026-10-22): widen, once C exists — a sum is one of the three places
   the engines themselves widen, so it is the one widening that keeps
   the lanes in agreement. Until C exists, B's int64 accumulation with a
   loud overflow is the interim; the DuckDB lane disagrees only past
   2^63, where ssql stops and DuckDB answers.*

## 6. Built: option B (2026-10-22)

Ross: "ok lets do B" (after "is it better to do B then C or just
straight to C": B first, because under §C's widening rule B is the
first part of C — an int64 operator overflow must be loud there too, and
B's checked call is where C would route arithmetic).

- **`exprfn`**: `CheckedAdd/Sub/Mul` return `(int64, error)`; `Add/Sub/Mul`
  panic with the `*OverflowError` (DFC142's channel: `ssql.Recover` turns
  it into the program's error). Multiplication checks the signed 128-bit
  product's high word against the low word's sign extension (a corrected
  `bits.Mul64`, no division); tested against `math/big` on 200k random
  pairs and every edge.
- **VM** (`expr_checked.go`): `ExprCheckedIntArithmetic` in
  `ExprStandardOptions`, so every compile site has it (exec, record
  codegen, window folds, aggregation expressions). The patcher rewrites
  each `+ - *` BinaryNode into `_ssql_add(a, b)` etc.; the function
  checks an int64 pair and hands any other pair to expr's own
  `vm/runtime` operator, so strings, floats, int beside float, durations
  and expr's own type errors are byte-for-byte what they were. The
  result kind for an integer pair is **int**, because that is what expr's
  runtime returns for every integer pair (`int(x) + int(y)`), and the
  identifier walker in `cmd/ssql/lib/runtime` learned the three call
  names. The transpiler accepts the patched call too, because the
  `-expr` aggregation lowering walks a compiled program's AST. One
  thing expr's operator does that a call does not: dereference a
  pointer operand (`OpDeref`; a nullable window value is a `*int64`),
  so the checked function dereferences its operands first.
- **Typed**: `arith()` emits `exprfn.Add(a, b)` for an int pair
  (`out.S = exprfn.Add(exprfn.Mul(r.N, 2), 1)`); the group-by running
  sum, its shard merge and the `-expr` term accumulators go through
  `exprfn.Add`.
- **Sums**: `ssql.Sum`/`Avg` accumulate through `numericSum` — int64
  while every value is an integer, a compensated float64 from the first
  float on (and for the numeric strings `Get[float64]` accepted). The
  `-sum` wire type is `int` for an int column (`wireSum`), so the exact
  value survives the pipe; DuckDB's `SUM(BIGINT)` is HUGEINT and typed
  codegen already summed in the field's type, so the lanes now agree
  past 2^53 where exec used to round.
- **Gate**: `TestIntOverflowEveryLane` (`cmd/ssql/overflow_test.go`):
  `+`, `-`, `*`, `-sum` and the Fibonacci fold each fail with "integer
  overflow" in exec, record, typed and parallel, and DuckDB fails with
  its own "Overflow" for the operators (its sum answers, the documented
  divergence); the sum of 2^53+1 and 2^53+2 prints `18014398509481987`
  verbatim in every lane. The equivalence harness could hold neither
  (its lanes must succeed, and it parses numbers as float64). Root and
  `exprfn` unit tests cover the VM semantics table and the oracle.
- **Not covered** (TODO): expr's `sum()` builtin inside a `-expr`
  aggregation (a builtin, not patchable), unary minus of MinInt64,
  and the float accumulation of `window -sum`/`resample`.


## 7. Built: option C (2026-10-25)

Ross: "lets do option C and then E. we dont need it now - but I'm sure
we will in the future", then "make sure we commit and push the current
code so that we can easily revert" (built on branch `dfc155-c` from
cfa1c37, v4.124.0; every stage a commit, every stage green) and "write
up the implementation for future reference" — this section. Three
decisions taken in plan mode: integer sums widen to int128 (the
performance worry answered by measurement, below); a source literal past
int64 types its column int128 (it was a float); Parquet/Arrow hold an
int128 as DECIMAL(38,0) both ways. E is its own plan after this ships,
with `Int128` as the mantissa it can grow into.

### 7.1 The type (`int128.go`)

`ssql.Int128{hi int64; lo uint64}`, two's complement, comparable (a
group-by key, a join key, a typed struct field, 16 bytes, no
allocation). `Add/Sub/Mul/Quo/Rem/Neg/Abs` panic with an
`*Int128OverflowError` (`integer overflow: A op B does not fit an
int128`; the sibling of `exprfn.OverflowError`) and the `Checked*` forms
return it; the panic lives in a `//go:noinline` helper so the hot
methods inline. `Cmp`, `Int64() (int64, bool)`, `Float64()` (correctly
rounded, ties to even, no allocation — the same value `big.Float`
gives, pinned against it), `String()` (two `bits.Div64` passes by 10^19
per 19-digit chunk), `ParseInt128` (a `*strconv.NumError`),
`MarshalJSON` as a bare number (DuckDB writes a HUGEINT bare),
`UnmarshalJSON` of a bare number or the quoted form `duckdb -json`
prints. Oracle: `math/big` on every edge and 200k random pairs
(`int128_test.go`). Measured: Add+Sub+Cmp 1.2 ns each, String 125 ns.

### 7.2 The rule as shipped

A column is int128 because it was declared so, never because a value
overflowed. Three doors, each the same in every lane: `cast -type COL
int128`; a CSV/TSV/JSON/JSONL integer literal past int64 that fits
int128 (`inferColumnType`: int → int128 → float → bool → string;
`parseJSONNumber`, `normaliseJSONNumbers`, `jsonRawToValue`); every
integer sum (`numericSum`, `slidingSum`, the pivot cell, the VM's
`checkedSum`, the typed accumulators, `wireSum` → `int128`). Int64
beside int128 is int128; int128 beside float64 is float64 (`Float64()`);
`/` and `**` are floats as for every integer, `%` is `Rem`. Int64
operator overflow is still B's error. The accumulate step of an int64
sum needs no overflow branch (2^64 rows cannot overflow an int128), so
it is cheaper than the checked int64 add it replaced.

### 7.3 Lane by lane

- **Wire**: `FieldTypeInt128` / `lib.TypeInt128 = "int128"`;
  `ParseFieldType` takes `int128` and `hugeint`; `widenWireType` int +
  int128 → int128, int128 + float → float; a `_schema` header saying
  int128 widens the row's small int64 literals
  (`ParseJSONLineWithSchemaTypes`), so an int128 column stays one type
  across a pipe hop. `convertTo` has `convertToInt128` and the
  int64/float64/bool arms know the type, so `GetOr(r, f, ssql.Int128{})`
  works and `GetOr(r, f, int64(0))` of a wide value gives the default
  (never a wrap).
- **Compare and keys** (the DFC's table, as built): `exactIntCmp` is the
  one helper — int64 and Int128 pairs compare exactly in `CompareAny`,
  `compareTyped`, `numericLess`, `aggCompare`, `joinValuesEqual`,
  `LiteralOp` (a `where -if` literal past int64 parses as int128);
  `distinctKey` keeps a wide value as itself; `asofOrdOf` goes through
  `Float64()` as an int64 axis does. `isSimpleValue` has the arm (a
  group key that fails it is silently skipped). Writers: JSONL bare,
  CSV/TSV digits, table right-aligned, xlsx as text (sheet numbers are
  doubles), sidecars `"type":"integer"` plus `"ssqlType":"int128"`
  (Frictionless integers are unbounded; the reader prefers the key).
- **VM** (`expr_checked.go`): the B patch grew. `+ - *` have an Int128
  arm and an Int128-beside-float arm; `/`, `%`, `**` are patched because
  expr's `runtime.Divide/Modulo/Exponent` panic on a struct; the six
  comparisons are patched because `runtime.Less` panics on a struct and
  `runtime.Equal` falls back to `reflect.DeepEqual`, which calls an
  Int128 unequal to the int literal of the same value (the compiler
  emits `OpEqualInt` only for statically-int operands, and every ssql
  field is `any`); the builtins `int/float/abs/min/max` are patched and
  delegate every non-Int128 call to expr's own `builtin.Builtins` (some
  carry `Fast` instead of `Func` — `int`, `float`, `abs`). `int128(x)` is
  bound in `ExprMathFunctions` (so it is a call, not a field).
  **Measured**: a three-comparison `where` expression 248 → ~335 ns
  (~30 ns per comparison, three `[]any` allocations); arithmetic
  unchanged (355 → ~335). Not patched: `in` (an int128 beside a list of
  int literals is Go-unequal; follow-up).
- **Transpiler** (`expr_go.go`): `exprGoInt128 = "ssql.Int128"` in the
  lattice; `asWide` (Int128From for an int64 side), arithmetic through
  the checked methods, `%` through `Rem`, comparisons through `.Cmp(…)
  op 0`, `int128("…")` hoisted as `var exprI128… = ssql.MustParseInt128`,
  `int()` → `ssql.MustInt64` (never a wrap), `float()`, `string()`,
  `abs`, `min/max` → `ssql.Int128Min/Max`; the patched call names route
  back to the operators they replaced (a compiled program's AST holds
  the call; `binaryOperator` is the shared emitter). `exprCoerceFunc` →
  `exprvm.MustCoerceInt128` for Tier V.
- **Record codegen**: `recordCondLHS` reads an int128 column with
  `GetOr(…, ssql.Int128{})` (int64 and float64 columns still go through
  float64, as before); `condRHS` hoists a literal past int64; the
  generated `-set-expr` write-back switch has an Int128 arm (without it
  the digits became text — found by the first equivalence run).
- **Typed**: `goTypeFor`/`TypedSchemaFromHeader` map int128 →
  `ssql.Int128`; the CSV and JSONL samplers track "all integer literals
  fit int128"; `typed/io.go` decodes and encodes the type like
  `time.Time` (a struct kind before the Kind switch); group-by sum/avg
  states are `ssql.Int128` for every integer column (`wideOf` renders
  the add), `-expr` terms accumulate in Int128 (the lowering types the
  accumulator Int128 so `sum(n) / count()` floats and `sum(n) % 5` is a
  `Rem`), `aggResultGoType` of an integer sum is `ssql.Int128`; windows
  read an int128 column through `WindowSpec.Wide` and return an Int128
  sum; `cast` has the from/to matrix; `where`, `-if-field`, `sort` (a
  `SortByFunc` comparator — Int128 is not `cmp.Ordered`), `join` (int64
  beside int128 is an Int128 key, exactly), `update` (`assignExprTo`
  widens int → Int128 and floats Int128 → float64; Int128 → int64 is a
  retype, record mode), `resample`, `unpivot`, `from ssh`, `to table`.
  The typed assembler always imports the root package, so a struct
  field of `ssql.Int128` needs no import plumbing.
- **SQL**: `sqlInt128Type()` is HUGEINT / NUMERIC(39,0) / DECIMAL(38,0)
  by dialect; `cast -type COL int128` and `int128(x)` render a CAST; the
  CSV sampler (`pgInferColumns`) has a wide kind and the DuckDB
  `read_csv` declares the column HUGEINT (its sniffer makes a wide
  column DOUBLE); `from range` renders `generate_series` with an
  inclusive end in every dialect — the half-open `range()` stop,
  start + N·step, does not fit a BIGINT when the last row is MaxInt64,
  which is exactly the widening cases. SUM needs nothing: DuckDB's
  SUM(BIGINT) and window SUM are HUGEINT (probed), Postgres's
  `sum(bigint)` is numeric; DataFusion's stays Int64 and its forms are
  documented, not gated.
- **Parquet/Arrow**: `arrowKindInt128` → `Decimal128(38,0)`; the readers
  take `DECIMAL(p,0)` back as int128 (it was text) and a UINT64 past
  2^63 as int128 (it wrapped); a 39-digit value refuses on write naming
  itself (Decimal256 declined). DuckDB reads the file as DECIMAL(38,0)
  with the same digits. Found while probing: DuckDB writes its own
  HUGEINT to Parquet as DOUBLE, lossy.

### 7.4 Gates

`TestIntOverflowEveryLane` moved the integer sums from the overflow
table to the exact table (they widen now) and added the int128 bound
(`n * int128("170141183460469231731687303715884105727")`: "integer
overflow" in exec/record/typed/parallel, DuckDB's "Overflow in
multiplication of INT128") and the int128 fold past fib(184).
`TestPipelineEquivalence` gained thirteen cases with Python goldens
(`cast_int128_fib_184`, `sum_int64_widens`, `window_sum_widens`,
`expr_sum_widens`, `pivot_sum_widens`, `int128_avg_exact`,
`wide_literal_csv_column`, `int128_compare_where`, `int128_groupby_key`,
`int128_join_key`, `int128_json_nested_path`, `int128_to_float_mix`) and
the harness now compares integers as exact digits (`equivParse` with
`UseNumber`; DuckDB's quoted HUGEINT mapped to the same) — watched to
fail on a one-digit golden change, which the float64 parse could not
see. `TestInt128Exec` runs the interpreter end to end through the
binary (the fold to fib(184), the sums, the CSV literal, cast, join,
Parquet with DuckDB reading the file); three corpus pipelines run the
generated lanes; `TestExprInt128Semantics` is the VM table.

### 7.5 Numbers (this machine, HEAD vs branch)

| | before | after |
|---|---|---|
| `BenchmarkGroupBySum`, 1M rows × 1000 groups | 182–199 ms | 181–191 ms |
| `BenchmarkNumericSum`, 1M int64 adds | 2.6–2.8 ms | 3.4–3.6 ms |
| `BenchmarkExprCompare`, three comparisons in the VM | 241–258 ns | 330–361 ns |
| `BenchmarkExprArith`, `n + n * 2 - 1` in the VM | 344–358 ns | 313–352 ns |
| `BenchmarkInt128Add` (Add+Add+Cmp+Sub) | — | 4.5 ns |
| `BenchmarkInt128String`, 39 digits | — | 123 ns |

The group-by pays nothing measurable; the bare accumulator pays ~0.8 ns
per add for the type switch and the two-word add; the comparison patch
is the one real cost, ~30 ns per comparison in every expression.

### 7.6 Gotchas, for E and for the next type

- The largest Fibonacci number in 128 bits is fib(184), not fib(186)
  as §2 said: 183 fold steps, the 184th overflows (the int64 fold
  reached fib(92) in 91 steps the same way).
- A default arm that stringifies an unknown type is where a new type
  disappears: `applyValueToRecord`, `convertRecordValue(ForJSON)`, the
  generated `-set-expr` switch, `inferJSONType`, `setScalar`,
  `aggValue`. Each needed an arm; a test that prints digits does not
  catch it, one that checks the wire type does.
- A `default: convertTo[float64]` arm turns a new numeric type into a
  float silently once `convertToFloat64` knows it (`numericSum.add`,
  `slidingNumeric`): the explicit arm must come first.
- `isSimpleValue` decides whether a group key is used at all; a type it
  does not list is skipped without a word.
- expr-lang's `builtin.Builtins` carry either `Func` or `Fast`.
- A struct field type that is not `cmp.Ordered` or `Number` cannot use
  `typed.SortBy`/`Sum`; codegen emits inline `.Cmp`/`.Add` instead.
- `generate_series` is inclusive in DuckDB, Postgres and DataFusion;
  `range` is half-open and its stop overflows at the type's edge.
- `duckdb -json` quotes a HUGEINT and a DECIMAL; the harness maps a
  canonical integer string back to digits, a decimal stays text (so
  `HUGEINT + 0.5`, DuckDB's DECIMAL(38,1), is a documented divergence
  from ssql's float64).
- The browser (`to explore`, the playground, `JSON.parse`) rounds past
  2^53 for int64 today and int128 alike; a string form is a follow-up.
  Done 2026-12-14: the explore page parses rows with `ssqlParseJSON`,
  which keeps a number a double cannot hold as its text (an
  `SsqlBigNum` that displays as the text, sorts exactly and is written
  back to the engine as the same bare number through `JSON.rawJSON`);
  the page's own data travels as a JSON string, not a JS literal.
- An exec test's own fixture is not the corpus's: the Parquet subtest
  expected the three-row sum of `wide.csv` from a two-row file.

### 7.7 What E reuses

The type shape (`Int128` as the mantissa of `DECIMAL(38,s)`), the
`FieldType`/wire/typed-schema plumbing as the pattern for a `decimal:s`
type, the VM patch (a decimal arm beside the int128 one), `exactIntCmp`
as the model for a scale-aligned compare, the Parquet `Decimal128(p,s)`
writer with a scale, the harness's exact digits, and the census above
of every `case int64` a new scalar type touches.

## 8. Built: option E (2026-10-27)

Ross: "lets pick up E now - cant wait to have decimals :-)". Branch
`dfc155-e` from v4.126.0, one commit per stage. Three choices settled
in plan mode: the spelling `decimal:S` everywhere (cast, `-type` on a
source, the `_schema` header, the typed tag); `/` and an average as
float64 (DuckDB's DOUBLE, ssql's int rule); `*` adding the scales
(DuckDB's rule, exact). The rest was measured on DuckDB 1.5.0 and
followed.

### 8.1 The type (`decimal.go`)

`ssql.Decimal{units Int128; scale uint8}` — units × 10^-scale,
comparable, no allocation, zero is 0 at scale 0. The precision is 38
digits as `|units| < 10^38` (every constructor checks), the scale 0..38
(`pow10Int128`, a table to 10^38; int128.go's uint64 table stops at
10^19). `+ - %` align to the larger scale (`align`), `*` sums the
scales; the Checked forms return a `*DecimalOverflowError` naming the
operands and the scale (`decimal overflow: A op B does not fit
DECIMAL(38,s)`; a product whose scale would pass 38 says `needs scale
40, past DECIMAL(38)`), the plain forms panic through a `//go:noinline`
helper so `Add` inlines; `Neg` and `Abs` cannot overflow. `Rescale` up
is exact, down rounds half away from zero (`0.125 → 0.13`, `-2.5 →
-3`); the half-way test compares `|r|` with `p/2`, since `2|r|` passes
2^127 near 10^38. `Cmp` is exact across scales: a mantissa that
overflows 128 bits when scaled up is already past 10^38 in the other's
units, so its sign decides and `Cmp` never errors. `Trunc` (toward
zero), `Int64` (whole and fits), `Round(n)`, `Floor`/`Ceil` (scale 0,
infallible), `Float64` (`ParseFloat(String())`, correctly rounded),
`String` (the scale's digits: `0.10`, `-0.05`), `Normalized` (trailing
zeros dropped, the hash-key form), `ParseDecimal` (sign, digits, point,
digits, an exponent; the scale from the text), `ParseDecimalScale`
(then rescaled), `DecimalFromFloat` (the float's shortest decimal form,
"what you see": `1.005 → 1.01`), JSON bare or quoted. Oracle:
`math/big.Rat` on 200k random pairs and the DuckDB-measured rounding
rows; an operand that does not fit at the common scale (`1 − 1e-38`)
is an overflow, as DuckDB cannot bind that pair either. Measured:
`Add` 6.9 ns, `String` 88 ns.

### 8.2 The scale carrier

`FieldType` encodes the scale: `FieldTypeDecimal = 1 << 8` with the
scale in the low bits (`DecimalType(s)`, `IsDecimal`, `Scale`;
`ParseFieldType("decimal:2")`, `String()` → `decimal:2`). A scale is
part of the type's identity (`decimal:2` ≠ `decimal:3` on the wire, in
SQL, in Parquet), unlike a time pattern, which only parametrises
parsing — so every `map[string]FieldType` and `[]FieldType` in flight
(`CSVConfig.TypeOverrides`, cast's conversions, `SchemaWireTypes`)
carries it unchanged, where a side map would lose it. The cost: a
scale-encoded value is no `case` label, so every switch that must
handle a decimal tests `IsDecimal` first; `ParseWireType(s)` splits a
wire name for the switches that compared it whole (`lib.ParseWireType`,
`lib.WireDecimal`). Generated code spells the type `ssql.DecimalType(2)`
(`fieldTypeConst`, `fieldTypeGoExpr`). The transpiler's lattice member
`exprGoDecimal` is the string `ssql.Decimal` with the scale in
`exprGo.Scale` (`+ -` the larger, `*` the sum, `round(d, n)` n,
`floor/ceil` 0); the typed schema field carries `Scale`, rendered into
the tag (`ssql:"price,decimal:2"`, `lib.FieldTag`); the Arrow column
kind encodes it the same way (`arrowKindDecimal`); the SQL kind is the
string `decimal:S`.

### 8.3 The rules as shipped

A column is decimal only by declaration — `cast -type F decimal:S`,
`-type F decimal:S` on `from csv/tsv/json/jsonl`, a `_schema` header
(read from the number's own digits, never through a float64), a sidecar
`ssqlType`, a Parquet/Arrow DECIMAL(p, s>0) column, `decimal(x)` /
`decimal(x, s)` in an expression — never inferred from `12.34`, which
stays a float (inference would retype every float column). Reading text
into a scale rounds half away from zero, as `read_csv` with a DECIMAL
type does. Decimal beside an integer of either width is a decimal,
beside a float a float; `/` and `**` are floats, `%` a decimal at the
larger scale; comparisons are exact across scales; `-sum`, `window
-sum`, `pivot -func sum`, `sum()` and a `-expr` term over decimals
accumulate in a Decimal at the column's scale (DuckDB's SUM(DECIMAL(38,s))
is DECIMAL(38,s)), `-avg` is a float; `min/max/first/last/arg-*` keep
the scale; `round(d, n)` is decimal:n, `floor`, `ceil` and `trunc`
decimal:0, `int(d)` and `cast -type int` truncate toward zero (ssql's
float rule; SQL emits `trunc`), `string(d)` keeps the scale's digits. A
column holds one scale by construction; exec retypes per value as
int→float does (`price * rate` into a new column is `decimal:6`), the
typed lane refuses to retype an existing column (record fallback) and
takes an integer into a decimal column exactly. Hash keys use the
normalized form, so `5`, `5.00` and `5.000` key together and the exact
compare confirms; a decimal:2 key joins an int key.

### 8.4 Lane by lane

- **Exec**: `numericSum` gains a decimal accumulator whose arm comes
  BEFORE the `default: convertTo[float64]` (§7.6), `slidingSum` a
  three-way kind, the pivot cell its scale; `exactNumCmp` generalises
  `exactIntCmp` for `CompareAny`, `compareTyped`, `numericLess`,
  `aggCompare`, `joinValuesEqual` and the VM; `LiteralOp` parses the
  literal as a decimal beside a decimal field; `CastValue` has a
  decimal target arm first and decimal source arms in every other;
  `applyValueToRecordWithTypeCheck` brings a literal to the column's
  scale and lets a decimal of another scale retype; `describe` names
  the type. The join merge keeps the left's value on an equal collision
  — the right's won before, invisible with integer keys, visible when a
  decimal key meets an int key.
- **VM** (`expr_checked.go`): `exprDecimalPair` after `exprWidePair`,
  before the float step; `checkedArith` takes a third, decimal
  function; `checkedSum` a decimal accumulator; `exactNumCmp` in the
  comparisons; `wideInt/Float/Abs/Extreme` decimal arms; `floor` and
  `ceil` join the patched builtins; `decimal()`, `round`, `trunc` bound
  in `expr_math.go` with `any` signatures (a decimal result cannot be a
  float64 signature). `MustCoerceDecimalAt(scale)` types a Tier-V
  result. ExprCompare/ExprArith benchmarks unchanged (the arm sits
  after the int and Int128 fast paths).
- **Transpiler**: `asDec` renders an exact operand as a Decimal (an
  integer at scale 0; the methods align at run time); `decimal("…")`
  hoists `var exprDec<hash> = ssql.MustParseDecimal(…)`; a float or a
  non-literal string needs the scale (static). The differential corpus
  gained an `Amt ssql.Decimal` row and 40 expressions; `TestExprToGo`
  15 rows.
- **Typed**: `columnName` splits the tag at the first comma (the
  `csv:"x,omitempty"` fallback was wrong before too); `fieldScale` /
  `decimalFieldScale` read `decimal:S`, which an `ssql.Decimal` field
  must have; the delimited, fast-JSONL and Parquet readers decode at
  the tag's scale, `EmptyAsZero` gives `0.00`; the writers print the
  scale's digits; `WindowSpec.Dec`. Templates: group-by sum/avg states
  and `-expr` terms (`Add`, also in `Merge`), the result fields' scale
  (`aggResultScale`, `ResultScale`, `FinalScale`), window sums and the
  order comparator (`Cmp` — a latent int128 gap), `castExpressionTo`
  with the scale, `assignExprTo` by field, sort, join keys (normalized),
  unpivot (one scale or a float), resample/asof as floats or refusals.
- **SQL**: `sqlDecimalType(s)` — `DECIMAL(38,S)` DuckDB/DataFusion,
  `NUMERIC(38,S)` Postgres; `read_csv types=` with it (rounds on read);
  a cast to an integer through `trunc` with no DOUBLE detour; `decimal()`
  as a CAST (a string literal's scale from its text); `int()` of a
  decimal column through `trunc`; the fold's states and result with
  their scale; `COALESCE(x, 0)` for an empty decimal (and int128) cell.
  A float literal renders `CAST(1.5 AS DOUBLE)`: DuckDB types a bare
  `1.5` as DECIMAL(2,1) and `price * 1.5` as a DECIMAL where ssql says
  float — the same cast ends the silent `n * 1.5 → DECIMAL(21,1)` on
  integers.
- **Parquet/Arrow**: `Decimal128(38,S)` both ways; the record builder
  brings every value to the column's scale (`decimal128At`), the reader
  makes a DECIMAL(p,s>0) a decimal (it was text); DECIMAL(p,0) stays
  int128. DuckDB writes DECIMAL natively, so the SQL lane needs no cast
  (unlike HUGEINT, which it writes as DOUBLE).
- **Harness**: a case names its decimal columns (`Decimals`), compared
  as exact digits with trailing zeros stripped in every lane — a bare
  `0.30`, DuckDB's quoted `"0.30"`, a golden `json.Number("0.3")` — and
  never as float64; threaded per case, since the cases run as parallel
  subtests (a package-level map was cleared by a sibling's cleanup, the
  first form tried). Watched fail: a `String()` that drops a digit fails
  `money_sum_shuffled` against its golden.

### 8.5 Gates

`decimal_test.go` (oracle), `TestExprDecimalSemantics`, `TestExprToGo`
and the differential corpus, `TestDecimalExec` (ten subtests through
the binary incl. Parquet and DuckDB), three corpus pipelines in record,
typed and parallel, eleven equivalence cases with goldens from Python's
`decimal` (`money_sum_shuffled`, `decimal_sum_past_2_53_cents`,
`cast_decimal_rounds`, `decimal_mul_scale`, `decimal_div_float_string`,
`decimal_compare_sort_where`, `decimal_groupby_key`, `decimal_join_key`,
`window_decimal_sum`, `decimal_round_floor_ceil`,
`decimal_schema_header_hop`), the overflow gate's `dec_mul` and three
exact sums past 2^53 cents, the typed Parquet round trip. Benchmarks
HEAD vs branch: GroupBySum 187–201 → 183–205 ms, NumericSum 3.4–3.7 →
3.4–3.6 ms, ExprCompare 324–356 → 317–352 ns, ExprArith 334–363 →
334–338 ns.

### 8.6 Gotchas, for the next type

- A test that compares rows across parallel subtests cannot share a
  package-level setting; thread it.
- `0.1 + 0.2` as Go constants folds to exactly 0.3: a rounding test
  needs variables.
- `sort -desc a b` descends on every field of the clause.
- DuckDB's DOUBLE→DECIMAL cast rounds the binary value its own way
  (`1.005 → 1.00`, `2.675 → 2.68`); ssql rounds the shortest decimal
  form. Fixtures that test rounding cast from text.
- An untyped `-set-expr` column is `string` in schema mode for every
  type (pre-existing; normal mode peeks the first row).
- The join merge's "right wins on a collision" was invisible until two
  spellings of one key met.
- `sum([...])` has no transpiler emission for any type; the VM and the
  typed aggregation lowering carry it.

### 8.7 Not done, recorded in TODO

The browser past 2^53 units (fixed 2026-12-14, §8.6); a float-typed `-param` beside a decimal in
SQL; the DataFusion and Postgres forms unverified; `in` as for int128;
Decimal256 for a precision past 38.
