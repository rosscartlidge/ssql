# ssql and Velox: What Each Is, and What ssql Could Take From It

Reference: DFC175
Created: 2026-12-10
Last modified: 2026-12-10

[Back to Index](./README.md)

Status: **assessment, no decisions.** Ross, 2026-12-10: "I just saw that
meta has donated velox — could you write a doc on how ssql compares to
velox". The feature pause (since v4.147.0) still holds, so §7 lists
options without picking one.

## 1. The news

On 7 December 2026, at Open Source Summit Japan, the Linux Foundation
announced that Meta had contributed Velox to it, and that it intends to
launch a **Velox Foundation** to govern it
([LF press release](https://www.linuxfoundation.org/press/linux-foundation-announces-intent-to-launch-velox-foundation)).
The named supporters include Ant Group, DataPelago, Google, IBM, Meta,
Microsoft, NVIDIA and Uber. No launch date for the foundation has been
given. Meta started Velox in late 2020 and open-sourced it in 2022. IBM
runs it under watsonx.data, and Google Cloud uses it in its Lightning
Engine for Spark
([The Next Web](https://thenextweb.com/news/meta-velox-linux-foundation-velox-foundation),
[SDxCentral](https://www.sdxcentral.com/news/meta-gifts-velox-data-vectorized-engine-project-to-linux-foundation/)).

What changes is governance, not the code: a neutral home makes it safer
for competitors to build on it, which most of them already do.

## 2. What Velox is

Velox is a **C++ library of execution components**, not a database and
not a query language
([VLDB 2022 paper](https://www.vldb.org/pvldb/vol15/p3372-pedreira.pdf),
[Meta engineering, 2023](https://engineering.fb.com/2023/03/09/open-source/velox-open-source-execution-engine/)).
It has no SQL parser and no optimiser. A host engine parses the query,
plans it, and hands Velox a physical plan; Velox runs it.

| Part | What it does |
|---|---|
| **Vectors** | Columnar batches, Arrow-compatible in layout, with encodings kept as they are: flat, constant, dictionary, sequence, lazy (loaded only if a filter keeps the row), plus arrays, maps and rows |
| **Expression evaluation** | Vectorised over a batch; folds constants, shares common subexpressions, reorders the terms of an AND by measured selectivity, and works through a dictionary encoding without expanding it ("peeling") |
| **Operators** | Table scan, filter and project, hash join, merge join, aggregation, window, order by, top-N, exchange; driven by a task/driver/pipeline model on a thread pool |
| **Function packages** | Scalar, aggregate and window functions with **Presto** semantics and, separately, with **Spark** semantics: one engine, two dialects |
| **I/O** | Connectors (Hive-style tables, TPC-H) and readers for DWRF/ORC, Parquet and Meta's newer Nimble format |
| **Memory** | Per-query memory pools with arbitration between queries, and spilling to disk for joins, aggregations and sorts |

Its hosts:

- **Presto:** Prestissimo replaces Presto's Java workers with a C++
  process; the Java coordinator still plans. Uber reports Velox runs
  about 90% of its eligible Presto traffic
  ([Uber blog](https://www.uber.com/blog/velox-at-uber/)).
- **Spark:** Apache Gluten (started at Intel) passes Spark's physical
  plan to Velox as Substrait, with data in Arrow format over JNI.
- **Others:** Meta's internal engines; IBM watsonx.data; Google's
  Lightning Engine; NVIDIA's work on running Velox operators on the GPU
  through cuDF.

## 3. The one-paragraph answer

ssql has three layers, and only the top one is the CLI:

1. **The CLI**: a pipeline language with a grammar, completion, a
   playground and an FAQ.
2. **The compiler**: the optimiser and planner behind `generate go`,
   `generate sql` and `generate rust`, which turn a pipeline into a
   program or a query.
3. **The Go packages**: `ssql` (records, `iter.Seq`, `Where`, `Select`,
   `GroupByFields`, the readers and writers) and `ssql/typed` (generic
   `Stream[T]`, `ReadCSVParallel`, `HashJoinParallel`, `GroupByParallel`,
   `WindowParallel`). They need neither the CLI nor the compiler; a Go
   program imports them like any library.

**Velox is only a layer-3 thing**: a library of execution components
that its host (Presto's coordinator, Spark through Gluten) feeds a plan.
So the comparison has two halves. At layers 1 and 2, ssql sits where
Presto or Spark sits, and the closest thing it has to "a Velox lane" is
`generate rust` on DataFusion (DFC157). At layer 3, ssql's packages and
Velox **are** the same kind of thing, an execution library to build on,
and §4 compares them directly. The difference that matters there is how
a host hands them work: Velox takes a plan at run time, ssql's packages
take Go code written or generated ahead of time (§4).

## 4. The library layer: `ssql` and `ssql/typed` beside Velox

Leave the CLI out and the two are both libraries that an engine or a
service embeds. Here they differ in four ways:

| | ssql's Go packages | Velox |
|---|---|---|
| How a host describes the work | **Go code.** A pipeline is a chain of calls (`typed.ReadCSVParallel` → `Stream.Where` → `typed.GroupByParallel` → `typed.WriteCSV`), type-checked by the Go compiler. There is no plan object to build or send at run time | **A plan tree at run time.** The host builds plan nodes (`PlanBuilder`, or Substrait through Gluten) and Velox instantiates operators from them |
| Types | `ssql/typed`: each row is a Go struct, known at compile time; `ssql`: a `Record` typed at run time, row at a time | Run time: a schema per vector, values in columnar batches |
| What a host gets for free | Errors as values (`ssql.Run`, `Safely`; DFC142), parallelism across cores in one process, the readers and writers | Memory pools and arbitration between queries, spilling, run-time statistics, a task model for a distributed worker |
| Who writes the calls | A person, or `ssql generate go`, whose library mode (`-package NAME -func F`, DFC143, shipped v4.112.0) writes an importable function with parameters, readers and row slices | The host's planner |

So **a Go service can use ssql without the CLI today**: import the
packages and write the chain, or keep the pipeline as ssql text and let
`generate go -package` write the Go for it (DFC143 §4 is a worked
example). Velox has no Go binding; a Go host would reach it through cgo
and a C++ shim.

The one thing ssql's packages can't do that Velox can is **take a
query they have never seen at run time**. In ssql that job belongs to the
interpreted exec lane (the CLI's own path) or to compiling a new program.
An engine wanting to build on `ssql/typed` the way Presto builds on Velox
would need ssql's compiler in the loop, as the CLI does. That is a
deliberate trade: compile-time types are why the typed program is fast
without a vectorised executor.

## 5. Side by side, whole systems

| | ssql | Velox |
|---|---|---|
| What you write | A pipeline of `ssql` commands in a shell, or Go calls to `ssql` / `ssql/typed` | C++ against `PlanBuilder`, or a plan from Presto, Spark (Substrait) or another host |
| Who it's for | A person at a terminal (CLI), or a Go program (the packages, with or without generated code; §4) | Engine builders |
| Language | Go; pure Go, no CGO in the default build | C++20, with folly and many other dependencies |
| Planning | Its own: the pipeline optimiser (`-O`), and the typed planner choosing parallel or serial forms | None; the host plans |
| Execution | Six lanes: interpreted exec; generated Go (record, typed, parallel); SQL for DuckDB, Postgres and DataFusion; generated Rust on DataFusion | One: vectorised interpretation of the plan |
| Unit of work | A row (exec, record) or a typed struct (typed); typed is compiled for each pipeline | A columnar batch of a few thousand rows, encodings kept |
| Specialisation | At compile time: the typed program knows every column's Go type | At run time: adaptive term ordering, dictionary peeling, lazy loading |
| Semantics | One, ssql's own, and every lane is tested against it (`TestPipelineEquivalence`, DFC163's type matrix) | Two, Presto and Spark, as separate function packages |
| Memory | Streams; `sort` and `group-by` spill when given `-spill DIR -memory SIZE`; `top`, `distinct` and `window` stay in memory (DFC160 §2.5) | Pools, arbitration between queries, automatic spill |
| Scale | One machine (plus `from ssh` and the catalog for fan-out) | One worker of a distributed engine; distribution is the host's job |
| Formats | CSV, TSV, JSON(L), Parquet, Arrow, XLSX and more | ORC/DWRF, Parquet, Nimble |
| GPU | `ssql_gpu` for FFT and convolution | Operators on cuDF (NVIDIA) |

## 6. What the comparison teaches

**1. The fast path is a vectorised executor over columnar batches.**
`doc/performance.md` §1a already says this: DataFusion beats the typed Go
program on every pipeline measured, by 1.7–7×, because it runs Arrow
batches through vectorised kernels on every core. Velox is the same idea,
built by the people with the largest workloads. ssql's typed program is
row-at-a-time with specialised types. That beats DuckDB on some shapes,
but on the scan-and-aggregate shapes it is the wrong design to win
outright. Nothing in Velox changes that conclusion; it confirms it.

**2. Velox's answer to "one semantics, many engines" is the reverse of
ssql's.** ssql keeps one semantics and translates it onto engines that
each have their own: Postgres's `AVG` as an exact NUMERIC, DataFusion's
integer `+` that wraps, row order that no engine promises. Each of these
was found by a lane and patched in the translator. Velox goes the other
way: the engine takes on the host's semantics through a function package
written to match Presto's or Spark's. Gluten's and Prestissimo's
experience is the same lesson from the other side: their bugs are where
the package and the host disagree, and they find them with differential
fuzzing against the Java engine. Both projects arrived at "compare the
two implementations", as `TestPipelineEquivalence` does.

**3. Run-time adaptation versus compile-time specialisation.** Velox
can't compile per query, so it adapts at run time. ssql's typed codegen
compiles per pipeline, and the Go compiler sees every type. Two of
Velox's adaptations would carry over to the typed program:

- **Reordering the terms of a `where`** by how many rows each removes,
  measured on the first batches. ssql's `where` evaluates its `-if`
  terms in the order written.
- **Dictionary-encoded string keys.** A group-by or join on a string key
  hashes each string again in every row. Velox keeps Parquet's
  dictionary and works on the small integer codes.

**4. Spilling is a default, not an option, at Velox's scale.** ssql spills
only when asked (`sort` and `group-by -spill`, DFC160), which is right for a laptop tool whose user can
see the memory. Velox spills because a worker serving many queries can't
let one of them run the machine out of memory.

## 7. Options (no decision)

1. **Nothing.** Velox doesn't run where ssql runs (a Go binary, the
   browser, WebVM), and ssql users wouldn't notice. This is the default
   while the feature pause holds.
2. **A `generate velox` lane.** Write the pipeline as C++ against Velox's
   `PlanBuilder`, as `generate rust` does for DataFusion. It would bring
   a fourth engine for the oracle lanes and a fast path for big files.
   The cost is large: Velox is heavy to build (folly, boost and others;
   the first build takes much longer than DataFusion's several minutes),
   and its semantics are Presto's or Spark's, not ssql's. Each difference
   would need a translator case, as the SQL dialects did. DataFusion
   already covers "a vectorised engine as a lane", so the gain over
   DFC157 is small.
3. **Substrait output.** `generate substrait` would hand any Substrait
   consumer a plan: Velox through Gluten's path, DataFusion, DuckDB's
   extension. This is the most general of the three. But Substrait's
   function semantics are only as exact as each consumer makes them, so
   the lane tests would still have to compare results engine by engine.
4. **Borrow the two techniques in §6.3** for the typed program: run-time
   reordering of `where` terms, and dictionary-coded string keys for
   group-by and join over Parquet. These are performance work, measured
   with `scripts/bench-engines.sh` before and after, with no new
   surface for users.

If one is picked later, 4 is the cheapest and helps every user of
generated Go. 2 and 3 are only worth it if a user brings a Velox or
Substrait host.

## 8. Sources

- [Linux Foundation: intent to launch the Velox Foundation](https://www.linuxfoundation.org/press/linux-foundation-announces-intent-to-launch-velox-foundation)
- [The Next Web: Meta hands its Velox data engine to a new Linux Foundation group](https://thenextweb.com/news/meta-velox-linux-foundation-velox-foundation)
- [SDxCentral: Meta gifts Velox to the Linux Foundation](https://www.sdxcentral.com/news/meta-gifts-velox-data-vectorized-engine-project-to-linux-foundation/)
- [Pedreira et al., "Velox: Meta's Unified Execution Engine", PVLDB 15 (2022)](https://www.vldb.org/pvldb/vol15/p3372-pedreira.pdf)
- [Meta engineering: Velox, an open source execution engine (2023)](https://engineering.fb.com/2023/03/09/open-source/velox-open-source-execution-engine/)
- [Uber: Velox at Uber](https://www.uber.com/blog/velox-at-uber/)

The ssql side is from this checkout: `doc/performance.md` §1a, DFC157,
DFC160, DFC163. The Velox details in §2 come from the paper and
Meta's post; they are not checked against the current Velox source.
