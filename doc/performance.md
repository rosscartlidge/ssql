# Performance, Measured

Every number here comes from a pipeline or benchmark you can run
yourself, and every table says which machine produced it and when. This
page is the single source for the numbers the other docs quote; when a
number here changes, the others follow it.

[Back to Documentation](README.md)

**Machines.**

| | Machine | Notes |
|---|---|---|
| **A** | Intel Core Ultra 9 275HX laptop, 24 threads, 62 GB, Linux | the development machine; §1 measured 2026-12-14, other rows marked A on 2026-09-29 |
| **B** | dual-socket Intel Xeon Gold 6154 workstation, 72 threads | a user's timings, April 2026 |
| **C** | a 32-core Linux machine | April 2026, not re-measured since |

Wall times are the best of three runs of the **built** program;
`generate go -run` adds about 1.4 s of compile on machine A before the
first row. Memory is peak RSS.

## 1. Against DuckDB and DataFusion (machine A, 2026-12-14)

The same pipelines run three ways over one 660 MB Parquet file of
14.6 M rows (and its 1.2 GB CSV twin): the typed Go program `ssql
generate go` writes, the SQL `ssql generate sql` writes run by DuckDB,
and the Rust program `ssql generate rust` writes on Apache DataFusion
([DFC157](research/dfc157_generate_rust.md)). One command produces the
table (`scripts/bench-engines.sh`, see Reproducing): best of three runs,
whole-process wall, output to `/dev/null`, ssql v4.148.10, DuckDB 1.5.0.
The join row ran on its 10 M-row corpus the same day (`-only join3`).

| Pipeline (14.6 M rows; the join 10 M) | DataFusion (generated Rust) | ssql `generate go` (typed) | DuckDB 1.5.0 |
|---|---:|---:|---:|
| `group-by a_kind relationship z_kind -count -cube` (the README cube) | **0.19 s** | 0.20 s | 0.33 s |
| `group-by relationship -count`, Parquet | **0.02 s** | 0.14 s | 0.03 s |
| `group-by relationship -count`, the same rows as CSV | **0.22 s** | 0.36 s | 0.79 s |
| `where -if relationship eq 7 \| include a_kind a_name z_name \| to csv` | **0.67 s** | 1.22 s | 2.95 s |
| 10 M rows, `where age gt 30`, three chained `join -using`, `count` | **0.26 s** | 0.61 s | 0.35 s |
| CSV, `join kind.csv -on a_kind kind -as kind_name a_kind_name - -on z_kind kind -as kind_name z_kind_name \| join relationship.csv -using relationship \| include … \| where …` | 2.42 s | **0.95 s** | 1.37 s |
| `cast -type relationship decimal:2 \| group-by a_kind -sum` | **0.04 s** | 0.25 s | 0.06 s |
| `window -partition a_kind -order a_name -sum relationship` then `group-by a_kind -max` | 5.72 s | **3.33 s** | 13.25 s |

Peak RSS, same order (DataFusion / typed Go / DuckDB): cube 174 MB /
496 MB / 426 MB; Parquet group-by 69 MB / 190 MB / 38 MB; CSV group-by
78 MB / 1.2 GB / 775 MB; filtered write 1.7 GB / 4.1 GB / 1.3 GB; joins
315 MB / 384 MB / 410 MB; lookup 3.8 GB / 1.2 GB / 1.0 GB; decimal
97 MB / 374 MB / 52 MB; window 1.7 GB / 4.3 GB / 2.8 GB.

Reading it honestly:

- **Typed Go is faster than DuckDB on five rows**: the cube, the CSV
  group-by, the streaming write, the lookup and the window. These are
  the shapes where a pruned, parallel read and a per-row map with no
  planning cost do well.
- **DuckDB is faster on three**: the Parquet count (0.03 against
  0.14 s), the chained joins and the decimal sum. A vectorised executor
  over a columnar file wins wherever a scan and an aggregate dominate.
- **DataFusion, through `generate rust`, is fastest on six of eight.**
  It loses the lookup (its planner cannot see that the kind table is
  small, because a CSV has no row count, so it builds each hash join on
  the 14.6 M-row side) and the window.
- **Typed Go usually uses the most memory**: 1.2 GB for the CSV group-by
  where DataFusion holds 78 MB.
- The typed join row was 0.51 s on 2026-11-02 and is 0.61 s here, on a
  regenerated corpus; not investigated.

### 1a. What makes the compiled pipeline fast, and a correction

```bash
ssql generate go -run -pipeline 'ssql from parquet shuffled.parquet
    | ssql group-by a_kind relationship z_kind -count count -cube | ssql to csv'
```

Two things, both automatic. The pipeline optimiser (`-O`, on by default)
reads the stages downstream of `from parquet`, sees that only three of
the seven columns are used, and prunes the read to them, the same
projection DuckDB works out from the query. Then the typed planner runs
the read and the group-by in parallel across every core, and the cube's
parent levels are merged from the detail groups' state rather than by
re-reading rows. The generated program's header records both the
pipeline you typed and the one it implements. On 2026-09-29 the
optimiser was worth this much on the cube, with Postgres for scale:

| Engine (2026-09-15 to 2026-09-29) | Wall | Peak memory |
|---|---:|---:|
| PostgreSQL 16, `generate sql` output, after an 11 s `COPY` load | 13.0 s | 1.7 GB table |
| PostgreSQL 16, native `GROUP BY CUBE`, after the same load | 5.1 s | 1.7 GB table |
| ssql `generate go`, optimiser off (`+O`: all seven columns read) | 1.7 s | 8.0 GB |
| ssql `generate go` (typed, default) | 0.28 s | 0.76 GB |

**Correction.** Until 2026-12-14 this section was headed "Faster than
DuckDB" and said the typed program was 3.4× faster than DuckDB on the
cube, against a DuckDB time of 0.96 s from September. That DuckDB figure
does not reproduce on DuckDB 1.5, which runs the same SQL in 0.33 to
0.36 s ([DFC160](research/dfc160_duckdb_feature_comparison_2026_10.md)
§3). The table in §1 is the comparison to quote.

Postgres in context: the cube is a scan-and-aggregate query, where a
pruned parallel read wins. On the join-heavy benchmark in §3 DuckDB is still
ahead. Postgres is in the table for scale, not as a target: it has to
load the file first, its grouping sets do not parallelise, and the
cube's `IS NOT DISTINCT FROM` joins cannot hash-join there — on a plain
three-key `GROUP BY` of the loaded table it runs 0.30 s, level with
ssql. The Postgres rows are from the 2026-09-15 run on the same machine
and file; the full run (tuned settings, `file_fdw`, plans) is in
[DuckDB vs ssql](research/duckdb-vs-ssql.md#measured-the-readme-cube-benchmark-on-duckdb-postgresql-and-ssql-2026-09-15).
Reproduce it with any parquet file you have — the pipeline is the only
input.


### 1b. History: the engine tables from October and November (machine A)

The tables §1 replaces, kept for what changed between them and why.

**2026-10-27**, the first run of `generate rust` against the others:

`generate rust` writes the pipeline as a Rust program on Apache
DataFusion's DataFrame API ([DFC157](research/dfc157_generate_rust.md)).
The same plan, three engines, best of three runs, whole-process wall,
output to `/dev/null`:

| Pipeline (14.6 M rows unless noted) | DataFusion (generated Rust) | ssql `generate go` (typed) | DuckDB 1.5 |
|---|---:|---:|---:|
| the three-key cube above | **0.19 s** | 0.32 s | 0.36 s |
| `group-by relationship -count`, Parquet | **0.03 s** | 0.15 s | 0.03 s |
| the same rows as 1.2 GB CSV | **0.24 s** | 0.39 s (1.63 before the scanner; 1.05 with every column in the struct, before the optimiser pruned CSV reads) | 0.71 s |
| `where -if relationship eq 7 \| include a_kind a_name z_name \| to csv` (2.7 M rows out) | **0.70 s** | 1.51 s | 2.9 s |
| 10 M rows, `where age gt 30`, three chained `join -using`, `count` | **0.26 s** | 0.89 s | 0.29 s |
| `cast -type relationship decimal:2 \| group-by a_kind -sum` | **0.04 s** | 0.23 s (1.29 s while `cast` serialised the pipeline, see below) | 0.06 s |
| `window -partition a_kind -order a_name -sum relationship` then `group-by a_kind -max` | **5.7 s** | 9.2 s (was > 1800 s, then 35 s; see below) | 14.0 s |

DataFusion is faster than the typed Go program on every workload here,
by 1.7× on the cube and 2–7× elsewhere, and matches DuckDB on the
scan-and-aggregate shapes: a vectorised, morsel-parallel executor over
Arrow batches beats a row-at-a-time streaming program with struct
types, CSV reading included. (The streaming write was first reported as
DuckDB's: 0.41 s was its `duckbox` display of 40 rows, not the CSV
write, which is 2.9 s — corrected 2026-10-28.) The typed window row was
measured twice: the first run
was still going at a 30-minute cap, because both the exec and the typed
window scanned each row's frame from the partition's first row (n²/2 per
partition — fixed the same day, `window_running.go`: the running frame is
carried in one pass); the 35 s that remained were mostly the sort —
`sort.SliceStable`'s symmerge over a string key, one partition at a
time, after a serial read of the source — and are 9.2 s since the same
week: pdqsort with the row index as the tiebreak, partitions sorted
concurrently and a large one chunked across cores, and the window
reading the source's parallel shards in order
([DFC158](research/dfc158_performance_measured_fixed_next.md) §3.5).
What remains is memory-bound string comparison; a typed sort key is the
next shave (TODO). The decimal
row was a planner gap, not arithmetic: the typed `cast` template
declared itself serial-only, so the planner read the file and grouped
on one core; a cast is a per-row map and now keeps the parallel forms
on both sides ([DFC158](research/dfc158_performance_measured_fixed_next.md)
§2.3). The CSV row is the optimiser's column pruning reaching CSV
sources (2026-10-28): the typed struct holds only the columns the
pipeline uses, so the scanner decodes and clones only those, the way
the Parquet read has been pruned since the rule was written. The Rust
program is the same `generate go` pipeline with `rust` in place of
`go`; the first `cargo` build compiles DataFusion (minutes, once).

**After v4.129.0** (main, 2026-10-29), the same table from
`scripts/bench-engines.sh` (one command, see Reproducing; the window's
Rust cell is from the lowering that leaves out a sort the engine's SQL
optimiser drops, 14.4 s with it; the typed column reads Parquet in
batches, which is where the filtered write's 7.9 GB went; the window's
serial phases run on every core, its output is a Stream and its
results are typed columns in output order, DFC158 §3.10–§3.12):

| Pipeline (14.6 M rows; the join 10 M) | DataFusion (generated Rust) | ssql `generate go` (typed) | DuckDB 1.5.0 |
|---|---:|---:|---:|
| `group-by a_kind relationship z_kind -count -cube` (the README cube) | **0.18 s** | 0.26 s | 0.35 s |
| `group-by relationship -count`, Parquet | **0.02 s** | 0.14 s | 0.03 s |
| `group-by relationship -count`, the same rows as CSV | **0.24 s** | 0.32 s | 0.75 s |
| `where -if relationship eq 7 \| include a_kind a_name z_name \| to csv` | **0.68 s** | 1.46 s | 2.97 s |
| 10 M rows, `where age gt 30`, three chained `join -using`, `count` | **0.25 s** | 0.51 s | 0.35 s |
| `cast -type relationship decimal:2 \| group-by a_kind -sum` | **0.05 s** | 0.26 s | 0.06 s |
| `window -partition a_kind -order a_name -sum relationship` then `group-by a_kind -max` | 5.8 s | **3.2 s** (9.6 before the serial phases went parallel, 5.0 before the output was a Stream, 4.1 before the results were columns) | 13.2 s |

Peak RSS, same order: cube 184 MB / 506 MB / 427 MB; Parquet group-by
68 MB / 199 MB / 37 MB; CSV group-by 77 MB / 1.2 GB / 666 MB; filtered
write 1.7 GB / 4.0 GB / 1.3 GB; join 310 MB / 405 MB / 353 MB; decimal
98 MB / 320 MB / 52 MB; window 1.7 GB / 4.3 GB / 2.9 GB.

**After the lookup join** (main, 2026-11-02, `scripts/bench-engines.sh`):
the table gets an eighth row, Ross's lookup pipeline. It is a two-clause
`join -as` into one kind table, a second join, `include` and `where`,
over the CSV rows. Typed mode refused that join until that day
([DFC158](research/dfc158_performance_measured_fixed_next.md) §3.15).
The other rows moved within noise:

| Pipeline (14.6 M rows; the join 10 M) | DataFusion (generated Rust) | ssql `generate go` (typed) | DuckDB 1.5.0 |
|---|---:|---:|---:|
| `group-by a_kind relationship z_kind -count -cube` (the README cube) | **0.19 s** | 0.22 s | 0.35 s |
| `group-by relationship -count`, Parquet | **0.02 s** | 0.10 s | 0.03 s |
| `group-by relationship -count`, the same rows as CSV | **0.24 s** | 0.33 s | 0.85 s |
| `where -if relationship eq 7 \| include a_kind a_name z_name \| to csv` | **0.77 s** | 1.39 s | 2.97 s |
| 10 M rows, `where age gt 30`, three chained `join -using`, `count` | **0.24 s** | 0.51 s | 0.34 s |
| CSV, `join kind.csv -on a_kind kind -as kind_name a_kind_name - -on z_kind kind -as kind_name z_kind_name \| join relationship.csv -using relationship \| include … \| where …` | 2.45 s | **1.03 s** | 1.04 s |
| `cast -type relationship decimal:2 \| group-by a_kind -sum` | **0.05 s** | 0.25 s | 0.06 s |
| `window -partition a_kind -order a_name -sum relationship` then `group-by a_kind -max` | 5.7 s | **3.3 s** | 13.4 s |

Peak RSS for the lookup: 3.8 GB / 1.2 GB / 971 MB. DataFusion is the
slow one here, although it reads the same CSV in 0.24 s. Its plan builds
each hash join on the 14.6 M-row side and hash-partitions those rows
three times, once per join: a CSV has no row count, so the planner
cannot see that the kind table is small. The same row with the two Go
lanes that are not in the table (`-engines rust,typed,duckdb,record,exec`):

| | DataFusion | typed | DuckDB | `generate go` (record) | the pipeline itself (exec) |
|---|---:|---:|---:|---:|---:|
| lookup | 2.26 s | **1.05 s** | 1.36 s | 125.5 s | 86.4 s |

**At v4.142.0** (2026-11-08, `scripts/bench-engines.sh`): the typed
lookup is 0.90 s (1.03 before), because a `where` on a joined column now
moves into the side table
([DFC165](research/dfc165_lookup_pipeline_cpu_typed_vs_duckdb.md) §9). The typed
filtered write is 1.23 s (1.39 before). Every other row is within noise
of the table above, on every engine. No row reads its input's order, so
the stricter SQL order rules of that release refuse nothing here and
cost nothing.

Record is slower than exec on this pipeline. Pinning each to one core
shows why. Exec does about 40% more work (348 s CPU against record's
247 s), because every stage re-encodes JSONL for the next. But its seven
processes keep about four cores busy, so it wins on wall time. Pinned to
one core, exec takes 267 s and record 170 s.

## 2. The same file, a plain group-by, six ways (machines B and A)

`from … | group-by relationship -count number | to table` over the
14.6 M-row file (1.23 GB as CSV), run six different ways on machine B:

| Form | Wall | vs CLI baseline |
|---|---:|---:|
| Interactive CLI pipeline (3 processes via JSONL pipes) | 68.7 s | 1.0× |
| `SSQL_MODE=record` codegen (Record, 1 process) | 15.5 s | 4.4× faster |
| `SSQL_MODE=typed`, serial form (1 thread, struct types) | 22.0 s | 3.1× faster |
| `SSQL_MODE=typed`, planner-parallel (CSV, multi-shard) | 1.23 s | **56× faster** |
| `SSQL_MODE=typed`, planner-parallel (Parquet, single row group) | 0.76 s | **90× faster** |
| **`SSQL_MODE=typed`, planner-parallel (Parquet, 15 row groups, column projection)** | **0.32 s** | **215× faster** |

Three of those rows on machine A:

| Form | Wall (A) |
|---|---:|
| Interactive CLI pipeline | 24.2 s |
| `SSQL_MODE=typed`, planner-parallel (CSV) | 1.76 s |
| **`SSQL_MODE=typed`, planner-parallel (Parquet, column projection)** | **0.15 s** |

All the typed rows come from the *same* `SSQL_MODE=typed` — the planner
selects the parallel form when it is reachable; the serial row is what
it emits when forced serial, shown to isolate where the speed comes
from. The 215× from interactive CLI to typed-parallel-Parquet decomposes
into independent wins multiplied together: ~4× from collapsing 3
processes to 1 (no JSONL transit), ~13× from struct types over
`map[string]any` (no allocation per row, no GC), ~1.6× from parallelism
on the CSV path, ~1.6× from column projection on Parquet, and ~2.4× from
multi-row-group parallelism. The column projection is automatic: the
optimiser reads the downstream stages and prunes the Parquet read to the
columns they use (the unprojected read of this file takes 1.51 s on
machine A, 10× longer). `ssql to parquet` writes 1 M-row row groups by
default (`-row-group-size`), which is what the parallel reader shards
across.

## 3. The library: `ssql.Record` vs `ssql/typed` (machine A, single-threaded)

When the schema is known at compile time and the pipeline is hot, the
`ssql/typed` subpackage is a struct-based fast path with the same
composition shape as the `Record` API (the [Typed Codelab](typed-codelab.md)
is the tutorial). On a 10 M-row × 3 chained-join workload with CSV I/O
on both sides, run by the benchmarks in `typed/`:

| Implementation | Time | Memory allocated | Allocations |
|---|---:|---:|---:|
| `ssql.Record` | 74.8 s | 37.7 GB | 544 M |
| **`ssql/typed`** | **4.94 s** | **1.10 GB** | **20 M** |
| DuckDB v1.5 CLI, same files | 0.42 s | — | — |

**15× faster, 34× less memory** than the Record API; within an order of
magnitude of DuckDB, in pure Go with no CGO. All three produce the same
7.25 M output rows. DuckDB's remaining lead is columnar storage with
vectorised execution, which a row-at-a-time runtime does not get without
rewriting around Arrow; §1 shows where a pruned parallel scan turns that
round.

The smaller 1 M-row × 1-join workload separates the CSV cost from the
compute cost:

| Implementation | Time | Memory | Allocs |
|---|---:|---:|---:|
| `ssql.Record`, end-to-end | 2,006 ms | 909 MB | 19.6 M |
| `ssql/typed`, end-to-end | **386 ms** | **96 MB** | **2.0 M** |
| `ssql.Record`, compute-only | 1,009 ms | 644 MB | 11.6 M |
| `ssql/typed`, compute-only | **69 ms** | **0.3 MB** | **20** |

End-to-end 5.2× faster and 9.4× less memory; compute-only (CSV stripped)
14.5× faster. The typed CSV decoder, built by reflection once per file,
costs about 20% over a hand-written positional reader — the price of
keeping the API generic.

## 4. One pipeline, three execution models (machine A)

The same shell pipeline — 1 M employees joined to 1 k departments,
filtered, written as CSV — run interactively, as a Record-mode generated
program, and as the default typed generated program
(`cmd/ssql/codegen_bench_test.go`):

| Mode | Wall time | Peak RSS |
|---|---:|---:|
| CLI pipeline (interactive, one process per stage) | 2.07 s | 36 MB |
| `generate go -mode record` (Record, 1 process) | 2.44 s | 958 MB |
| **`generate go` (typed, planner-parallel, default)** | **0.14 s** | **183 MB** |
| Typed vs CLI | **14.6× faster** | — |
| Typed vs Record codegen | **17.2× faster** | **5.2× less memory** |

The interactive pipeline is cheap on memory because each stage streams;
Record codegen is one process but keeps `map[string]any` rows; the typed
program is one process with struct rows, parallel read, join and write.
`generate go -pipeline '…'` is how you get the last row from the first
one:

```bash
ssql generate go -run -pipeline 'ssql from employees.csv
    | ssql where -if years ge 5
    | ssql join departments.csv -using dept_id
    | ssql to csv seniors.csv'
```

## 5. Parallel vs serial typed programs, 10 M rows (machine C)

Typed mode runs the pipeline across all cores when there is parallelism
to exploit: a planner inspects every stage and picks the parallel form
(parallel CSV read, `Stream.Where`, `HashJoinParallel`,
`GroupByParallel`, per-shard output buffers) when it is reachable, and
the serial `iter.Seq[T]` form when a `sort`, `distinct` or `to table`
later in the pipeline forces it. On a 10 M-row corpus:

| Workload | typed, serial form | **typed, planner-parallel** | DuckDB |
|---|---:|---:|---:|
| Filter + write 7.25 M-row CSV | 5.7 s | **1.3 s (4.4× faster)** | 0.7 s |
| Group-by 1 000 dept_ids, count + sum + avg + min + max | 3.80 s | **0.95 s (4.0× faster)** | 0.39 s |

The planner backs off to serial when a stage needs it: `from | sort | to
csv` reads with the serial `typed.ReadCSV`, because a global sort would
only pay for the parallel fan-in. A stage that has no typed form yet runs
on Records behind an adapter, so the parallel parse still happens; the
[Typed Reference](typed-reference.md) lists those stages, and `generate
go -explain` says which form each stage of your pipeline got.

## Reproducing

```bash
# §1a: the engine table — the typed Go program, DuckDB and the generated Rust
# program over one Parquet file, best of three, printed in the table's format
# (column names are options; see the script's header; measure on an idle machine)
scripts/bench-engines.sh FILE.parquet
# one row, every lane: the record program and the interpreted pipeline too
scripts/bench-engines.sh FILE.parquet -only lookup -engines rust,typed,duckdb,record,exec

# §1, §2: any parquet/CSV file you have; -build then time the binary
ssql generate go -pipeline 'ssql from parquet FILE | ssql group-by a b c -count n -cube | ssql to csv' -build ./cube
time ./cube > /dev/null
(export SSQL_MODE=record; ssql from parquet FILE | ssql group-by a b c -count n -cube | ssql to csv) | ssql generate sql > cube.sql
time duckdb < cube.sql > /dev/null

# §3: the typed/ benchmarks (the 10 M-row corpus is generated once, 600 MB under os.TempDir)
go test -bench=. -benchtime=3x -run=^$ ./typed/...                                   # 1 M-row workload, ~1 min
go test -bench='Scale(Record|Typed)3Join' -benchtime=1x -run=^$ -timeout=30m ./typed/... # 10 M × 3 joins
go test -bench=DuckDB -benchtime=1x -run=^$ -timeout=10m ./typed/...                  # needs duckdb on PATH

# §4: the three-model comparison
go test ./cmd/ssql/ -run TestCodegenBench -timeout 10m -v
```

[**Typed Codelab →**](typed-codelab.md) | [**Typed Reference →**](typed-reference.md) | Design notes: [typed codegen](research/typed-codegen-proposal.md), [parallel group-by](research/typed-groupby-parallel-proposal.md)
