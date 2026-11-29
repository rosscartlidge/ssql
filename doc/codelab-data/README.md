# Codelab data

The fixture files every example in `doc/cli-codelab.md` runs against
(`signal.csv` also serves `doc/cli-signal-processing.md`) —
small enough to read, consistent enough that the whole tutorial works
without ever leaving this directory. They are embedded in the `ssql`
binary (`embed.go`): `ssql codelab [DIR]` writes them out, so a reader
installs ssql and never clones the repository. `ssql codelab -force`
restores them after editing.

| file | what it is | used by |
|---|---|---|
| `employees.csv` / `employees.parquet` | 10 people: dept, salary, city, level, hire_date, status (the parquet is the same rows, for `-records`/`-columns`) | Part 1 throughout, Make it fast |
| `customers.csv` / `orders.csv` | a joinable pair (one order has a customer that does not exist — on purpose) | join, group-by |
| `shards.csv` + `orders_2026-01.csv` / `orders_2026-02.csv` | a shard catalog: `orders.csv` split by month, both shards `local` (on a cluster the host column names SSH hosts) | from catalog |
| `sales_wide.csv` | one row per product, one column per quarter (an empty cell on purpose) | unpivot, pivot |
| `sheet.csv` | a merged-cell spreadsheet export | fill |
| `app.log` | five log lines and one line of garbage | from lines, extract |
| `events.jsonl` | six JSON rows with a `tags` list, an `addr` object and a `scores` list (one empty list, one missing object) | nested values: explode, flatten, `addr.city` paths, `len(tags)` |
| `orders_nested.jsonl` | five orders whose `items` is a list of `{sku, qty, price}` objects (one empty) | explode then flatten to a revenue table ([Structured Data](../cli-nested-data.md)) |
| `sensor.csv` | irregular timestamps, temp + rpm | resample, bucket, window |
| `alarms.csv` | three alarm timestamps inside `sensor.csv`'s range | join -asof |
| `flights.csv` | ten flights between Australian cities (`src`, `dst`, `mins`), a cycle and three routes to Darwin | traverse (graph traversal) |
| `cities.csv` | the eight cities of `flights.csv` (`city`, `name`, `state`) | traverse `-start-file` |
| `cast.csv` | 35 rows of `movie,actor` from Wikidata (CC0): the shortest routes from Kevin Bacon to eight actors (Mel Gibson added 2026-11-30), and Seven Samurai, which no route reaches. A slice of the playground's 12,090-row `cast.csv`; every route in it is the full file's | traverse `-both` (six degrees of Kevin Bacon) |
| `shipments.csv` | day-first dates with a time of day (`05/01/2026 09:15`), a leap day | -format, date_trunc, strftime, -time-format |
| `signal.csv` | 5 Hz + 20 Hz at 100 samples/s | fft, spectrogram |

`codelab-run.sh` (here, and written out with the data) executes every
bash block of the tutorial in a directory that `ssql codelab` writes.
In the repository it builds ssql from the checkout; beside
your own copy of the data it uses the `ssql` on your PATH and fetches
the codelab for that version — a self-test of your install. If you
change a fixture, the runner tells you which example broke.
