# ssql and Velox: What Each Is, and What ssql Could Take From It

Reference: DFC175
Created: 2026-12-10
Last modified: 2026-12-10

[Back to Index](./README.md)

Status: **assessment, no decisions.** Ross, 2026-12-10: "I just saw that
meta has donated velox — could you write a doc on how ssql compares to
velox". The feature pause (since v4.147.0) still holds, so §6 lists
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

They are at different layers, so they don't compete. **ssql is a front
end**: a pipeline language with a grammar, completion, a playground, an
FAQ, and six ways to run a pipeline. **Velox is a back end**: it runs a
plan someone else wrote, fast, at Meta's scale, and nothing else. In the
Velox world, ssql would sit where Presto's coordinator or Spark's planner
sits. The closest thing ssql already has to "a Velox lane" is
`generate rust` on DataFusion (DFC157). DataFusion, though, is a whole
engine with its own SQL, optimiser and semantics, while Velox is only the
executor.

## 4. Side by side

| | ssql | Velox |
|---|---|---|
| What you write | A pipeline of `ssql` commands in a shell | C++ against `PlanBuilder`, or a plan from Presto, Spark (Substrait) or another host |
| Who it's for | A person at a terminal, or a Go program using the library | Engine builders |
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

## 5. What the comparison teaches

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

## 6. Options (no decision)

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
4. **Borrow the two techniques in §5.3** for the typed program: run-time
   reordering of `where` terms, and dictionary-coded string keys for
   group-by and join over Parquet. These are performance work, measured
   with `scripts/bench-engines.sh` before and after, with no new
   surface for users.

If one is picked later, 4 is the cheapest and helps every user of
generated Go. 2 and 3 are only worth it if a user brings a Velox or
Substrait host.

## 7. Sources

- [Linux Foundation: intent to launch the Velox Foundation](https://www.linuxfoundation.org/press/linux-foundation-announces-intent-to-launch-velox-foundation)
- [The Next Web: Meta hands its Velox data engine to a new Linux Foundation group](https://thenextweb.com/news/meta-velox-linux-foundation-velox-foundation)
- [SDxCentral: Meta gifts Velox to the Linux Foundation](https://www.sdxcentral.com/news/meta-gifts-velox-data-vectorized-engine-project-to-linux-foundation/)
- [Pedreira et al., "Velox: Meta's Unified Execution Engine", PVLDB 15 (2022)](https://www.vldb.org/pvldb/vol15/p3372-pedreira.pdf)
- [Meta engineering: Velox, an open source execution engine (2023)](https://engineering.fb.com/2023/03/09/open-source/velox-open-source-execution-engine/)
- [Uber: Velox at Uber](https://www.uber.com/blog/velox-at-uber/)

The ssql side is from this checkout: `doc/performance.md` §1a, DFC157,
DFC160, DFC163. The Velox details in §2 come from the paper and
Meta's post; they are not checked against the current Velox source.
