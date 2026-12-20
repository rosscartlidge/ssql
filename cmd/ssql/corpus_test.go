package main

// Pipeline regression-test corpus.
//
// Every CLI pipeline must support code generation in three modes —
// record (default), typed (SSQLGO=typed), and parallel (SSQLGO=parallel).
// This file runs a fixed set of representative pipelines (pulled
// from the CLI tutorials) through all three modes: it pipes the
// pipeline into `generate go`, writes the output as main.go, builds
// it, runs the resulting binary, and verifies expected substrings
// in stdout.
//
// As we add more typed/parallel command coverage, this corpus is
// our safety net. Adding a new pipeline here is cheap; the cost of
// silently breaking a tutorial example is high.
//
// This is a SMOKE test (Contains/Excludes substrings). For the stronger
// N-way DIFFERENTIAL gate — every result-producing lane (exec, go-record,
// go-typed, go-parallel, generate-ssql) must produce byte-identical
// normalised output, with golden oracles on shuffled data — see
// equivalence_test.go (TestPipelineEquivalence). That harness catches the
// "works in mode X, silently wrong in mode Y" bugs this one can miss.
//
// To run only the corpus tests:
//   go test ./cmd/ssql -run TestPipelineCorpus -v
//
// To skip the slow build-and-run tests:
//   go test ./cmd/ssql -run TestPipelineCorpus -short

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// PipelineCase describes one pipeline to test across codegen modes.
//
// Pipeline is a function that returns a bash command starting with
// the ssql binary path and ending in `| <bin> generate go`. The
// helper substitutes the test binary path and data directory.
type PipelineCase struct {
	Name string
	// Pipeline returns the full shell pipeline ending in
	// `... | <bin> generate go`. Must reference the binary as
	// {{.bin}} and data files as {{.data}}/<name>.csv.
	Pipeline string
	Contains []string // substrings the program output must contain
	Excludes []string // substrings the program output must NOT contain
	// ExpectFail: the generated program must exit non-zero (its combined
	// output is what Contains/Excludes match). A sink that cannot write
	// its file must say so and fail in EVERY lane (DFC142 step 0).
	ExpectFail bool
	// SkipTyped/SkipParallel: non-empty reason → skip that mode.
	SkipRecord   string
	SkipTyped    string
	SkipParallel string
}

// Shared corpus binary — built once across all corpus subtests to
// keep the test suite fast.
var (
	corpusBinOnce  sync.Once
	corpusBinPath  string
	corpusBinErr   error
	corpusDataOnce sync.Once
	corpusDataDir  string
	corpusDataErr  error
)

func corpusBin(t *testing.T) string {
	t.Helper()
	corpusBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ssql-corpus-bin-")
		if err != nil {
			corpusBinErr = err
			return
		}
		corpusBinPath = filepath.Join(dir, "ssql")
		cmd := exec.Command("go", "build", "-o", corpusBinPath, ".")
		if out, err := cmd.CombinedOutput(); err != nil {
			corpusBinErr = fmt.Errorf("build ssql: %v\n%s", err, out)
		}
	})
	if corpusBinErr != nil {
		t.Fatal(corpusBinErr)
	}
	return corpusBinPath
}

// repoTestdata is a file of the repository's testdata directory, for
// the corpus data map.
func repoTestdata(name string) string {
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", name))
	if err != nil {
		panic(err)
	}
	return string(b)
}

// corpusData writes the shared test data files (employees, customers,
// orders) into a temp dir and returns the path. The files are small
// (<60 rows) so each pipeline round-trip stays fast.
func corpusData(t *testing.T) string {
	t.Helper()
	corpusDataOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ssql-corpus-data-")
		if err != nil {
			corpusDataErr = err
			return
		}
		corpusDataDir = dir
		files := map[string]string{
			"employees.csv":                corpusEmployeesCSV,
			"customers.csv":                corpusCustomersCSV,
			"orders.csv":                   corpusOrdersCSV,
			"sales.csv":                    corpusSalesCSV,
			"employees.tsv":                strings.ReplaceAll(corpusEmployeesCSV, ",", "\t"),
			"customers.tsv":                strings.ReplaceAll(corpusCustomersCSV, ",", "\t"),
			"shuffled.csv":                 corpusShuffledCSV,
			"empties.csv":                  corpusEmptiesCSV,
			"empties.tsv":                  strings.ReplaceAll(corpusEmptiesCSV, ",", "\t"),
			"macro_rows.csv":               corpusMacroRowsCSV,
			"macros":                       corpusMacros,
			"int_first.csv":                corpusIntFirstCSV,
			"int_first.tsv":                strings.ReplaceAll(corpusIntFirstCSV, ",", "\t"),
			"dated.csv":                    corpusDatedCSV,
			"calendar_named.csv":           corpusCalendarNamedCSV,
			"times.csv":                    corpusTimesCSV,
			"times_sydney.jsonl":           corpusTimesSydneyJSONL,
			"dmy.csv":                      corpusDMYCSV,
			"dmy_sidecar/dmy.csv":          corpusDMYCSV,
			"dmy_sidecar/datapackage.json": `{"resources":[{"path":"dmy.csv","schema":{"fields":[{"name":"id","type":"integer"},{"name":"when","type":"date","format":"%d/%m/%Y"},{"name":"n","type":"integer"}]}}]}`,
			"epochs.csv":                   corpusEpochsCSV,
			"precision.csv":                corpusPrecisionCSV,
			"epochs_ms.csv":                corpusEpochsMsCSV,
			"employees.jsonl":              corpusJSONLFromCSV(corpusEmployeesCSV, false),
			// Multi-file Parquet (2026-10-11): three files of one schema
			// read as one stream (a list, a glob), a file of another schema
			// (refused), and one file under a key=value directory, which
			// DuckDB's hive auto-detection gave an extra column.
			"pq/a.parquet":                     corpusParquet(true, pqRow{7, "cal", "north", 12.5}, pqRow{2, "amy", "south", 3.25}),
			"pq/b.parquet":                     corpusParquet(true, pqRow{5, "bob", "north", 40}, pqRow{1, "dee", "east", 8.75}, pqRow{9, "eve", "south", 21.5}),
			"pq/c.parquet":                     corpusParquet(true, pqRow{4, "fay", "east", 15}),
			"pqbad/other.parquet":              corpusParquet(false, pqRow{8, "gil", "", 1}),
			"pqhive/region=north/data.parquet": corpusParquet(false, pqRow{6, "hal", "", 9}, pqRow{3, "gus", "", 2.5}),
			// Struct, UUID, list and map columns written by DuckDB: six fields
			// over eight leaves (DFC162 §1); see parquet_nested_test.go.
			"nested_uuid.parquet": repoTestdata("nested_uuid.parquet"),
			// A second region for `from catalog -hive` (DFC149): the glob
			// reads both, the derived region column prunes to one; and a
			// layout whose files already carry a region column (a clash).
			"pqhive/region=south/data.parquet": corpusParquet(false, pqRow{8, "ivy", "", 4}, pqRow{1, "jon", "", 11.5}),
			"pqclash/region=west/data.parquet": corpusParquet(true, pqRow{2, "kim", "west", 6}),
			// DFC133 random differential. `code` is TEXT that sometimes looks
			// like a number; group b has NO value for v or t; `e` is empty in
			// every row.
			// Zero-padded identifiers: text, in every lane (DFC133).
			"zero_padded.csv": "id,zip,part\n1,02134,007\n2,90210,120\n3,00501,045\n",
			// Column names that ARE syntax when written bare: a real flag of
			// include/sort (-generate, -desc), both clause separators, and a
			// plus-prefixed name. Reachable only through -arg (DFC134 §5.2).
			// Shuffled, distinct values, and name order != -desc order, so a
			// misread key or direction diverges.
			"hostile_values.csv": "id,tag\n3,-generate\n1,x\n2,-g\n4,-generate\n5,-arg\n",
			"hostile.csv":        "name,-generate,-desc,+x,-\ncal,3,7,q,k\namy,1,9,p,m\nbob,2,5,r,l\ndee,4,1,s,j\n",
			// Two numeric columns whose order differs row to row, a text pair
			// where one is a prefix/suffix/pattern of the other on some rows
			// (DFC135 field-to-field flags). No empty text cell: that is ""
			// here and NULL in DuckDB (DFC124), a divergence, not a finding.
			"pairs.csv": "id,a,b,s,p,q\n1,5,7,hello,ell,^h\n2,9,3,world,wor,^z\n3,4,4,abc,abc,^a\n4,2,8,xyz,y,^q\n5,6,1,hello,lo,lo$\n",
			// The same with an absent numeric cell (row 5 has no b): typed
			// structs cannot hold absence (DFC124 §3), so cases on it skip typed.
			"pairs_absent.csv": "id,a,b\n1,5,7\n2,9,3\n5,6,\n",
			// Padded cells (TODO 153, 2026-10-15): every lane trims a cell
			// before typing it, so n is a number and s has no spaces. The
			// n values are chosen so a lexical compare against 7 diverges
			// (" 8" and "10" sort below "7"), which is what the typed lane
			// did while it parsed the raw cell. Shuffled.
			"padded.csv": "id,s,n\n3,\"  c \",9\n1, a ,  7\n4,d,10\n2, b , 8\n",
			// Set operations (DFC137 §3). Left: shuffled, one row three
			// times (3/carol), one twice (1/alice). Right whole-row file has
			// the SAME columns in a DIFFERENT order (SQL matches set
			// operations by position; ssql by name — a positional
			// translation diverges), one shared row (1/alice, once) and one
			// of its own. Orders: keyed side with a repeated customer (4),
			// a customer not on the left (9), and a city column for a
			// composite key.
			"setops_left.csv":   "id,name,city\n3,carol,Rome\n1,alice,Oslo\n3,carol,Rome\n2,bob,Lima\n1,alice,Oslo\n3,carol,Rome\n4,dan,Oslo\n",
			"setops_right.csv":  "name,id,city\nalice,1,Oslo\nzed,9,Rome\n",
			"setops_orders.csv": "order_id,cust,city,amount\n10,1,Oslo,5\n11,4,Rome,9\n12,4,Oslo,2\n13,9,Lima,1\n",
			// Lookup joins (several -on clauses into one side, -as): links
			// shuffled, one whose a_kind matches nothing (l5) and one whose
			// z_kind matches nothing (l4); K2 twice on the right, so its
			// matches multiply; rank is a right column no clause copies.
			"lookup_links.csv": "link,a_kind,z_kind\nl3,K2,K1\nl1,K1,K2\nl5,K9,K1\nl2,K1,K1\nl4,K1,K8\nl6,K3,K2\n",
			"lookup_kinds.csv": "kind,kind_name,rank\nK2,two,20\nK1,one,10\nK3,three,30\nK2,deux,21\n",
			// A second table for a chain of joins, and a link whose keys both
			// match two rows, so a split lookup must keep the row order.
			"lookup_groups.csv":      "link,grp\nl3,g1\nl1,g1\nl6,g2\nl2,g2\n",
			"lookup_owners.csv":      "link,owner\nl2,o1\nl1,o1\nl3,o2\n",
			"lookup_links_multi.csv": "link,a_kind,z_kind\nl8,K1,K2\nl7,K2,K2\n",
			// A left row whose key cell is empty: absent in ssql, NULL in
			// SQL; both match nothing. Typed structs cannot hold absence.
			"setops_absent.csv": "id,name\n1,alice\n,nobody\n4,dan\n",
			// ASOF join (DFC137 §2): trades and quotes, both shuffled, no
			// equal timestamps across the files, right times distinct per
			// symbol (a tie is taken last-in-input by ssql and arbitrarily by
			// DuckDB, so ties are the library test's business). t1 precedes
			// every A quote; t6 precedes every B quote; Z has no series.
			"asof_trades.csv":        "trade,sym,ts\nt3,A,49\nt1,A,5\nt4,B,100\nt2,A,30\nt5,Z,1\nt6,B,15\n",
			"asof_quotes.csv":        "sym,ts,q\nA,30,a30\nB,20,b20\nA,10,a10\nA,50,a50\nB,90,b90\n",
			"asof_readings.csv":      "qts,q\n30,r30\n10,r10\n50,r50\n",
			"asof_events_time.csv":   "ev,at\ne1,2026-01-01T09:04:00Z\ne2,2026-01-01T09:12:00Z\ne3,2026-01-01T08:00:00Z\n",
			"asof_readings_time.csv": "at,r\n2026-01-01T09:00:00Z,r0\n2026-01-01T09:10:00Z,r10\n",
			// graph traversal (DFC161): the flights of the DFC, shuffled;
			// a tie fixture whose file order and path order disagree (A→C
			// before A→B), a duplicate edge, a self-loop, an edge with no
			// target, an island; integer node ids; float weights.
			"graph_flights.csv": "src,dst,mins\nMEL,HBA,75\nCNS,DRW,150\nSYD,BNE,95\nPER,DRW,210\nMEL,SYD,90\nADL,PER,190\nBNE,PER,330\nSYD,MEL,90\nBNE,CNS,140\nMEL,ADL,75\n",
			"graph_seeds.csv":   "src,label\nSYD,home\nPER,west\n",
			"graph_ties.csv":    "src,dst,w\nA,E,5\nC,D,1\nA,C,1\nD,D,1\nB,D,1\nE,F,1\nA,B,1\nA,E,2\nG,H,1\nF,,3\n",
			"graph_int.csv":     "src,dst,cost\n3,1,1\n1,2,10\n2,3,5\n1,3,20\n",
			"graph_float.csv":   "src,dst,km\nX,Z,9.5\nY,Z,0.25\nX,Y,1.5\n",
			// SQL-injection strings as VALUES and as a column name that needs
			// quoting: apostrophes, a comment marker, a statement terminator,
			// LIKE metacharacters. Every lane must treat them as data.
			"inject.csv": "id,note,1st\n1,plain,a\n2,\"'; DROP TABLE t; --\",b\n3,\"x' OR '1'='1\",c\n4,50%_off,d\n5,\"it's\",e\n",
			// cast: text holding numbers written as ints and floats, booleans
			// in several spellings, and values that are NOT of the type.
			"castable.csv": "id,score,flag\n1,10,yes\n2,2.9,off\n3,-7,1\n4,0.5,TRUE\n",
			// DFC146: a CSV typed by a Frictionless sidecar (the package
			// below names only this file). `when` is a date the sample
			// would leave a string; `code` is text the sample would call a
			// number (1e3, 3.0) — every lane must read what the sidecar
			// says. Shuffled, distinct amounts. (No canonical integer in
			// code: the duckdb lane's HUGEINT normalisation reads "12"
			// back as a number, so it could not discriminate.)
			"sidecar_sales.csv": "id,amount,when,code\n3,30,2026-01-07,1e3\n1,10,2026-01-05,2.50\n4,5,2026-01-08,3.0\n2,20,2026-01-06,4e0\n",
			"datapackage.json": `{"resources":[{"name":"sidecar_sales","path":"sidecar_sales.csv","schema":{"fields":[
{"name":"id","type":"integer"},{"name":"amount","type":"number"},{"name":"when","type":"date"},{"name":"code","type":"string"}]}}]}`,
			"uncastable.csv":     "id,score,flag\n1,10,yes\n2,N/A,maybe\n3,2.9,no\n",
			"missing_groups.csv": "id,g,v,t,code,e\n1,a,1,Oslo,12,\n2,a,3,,abc,\n3,b,,,007,\n4,b,,,x,\n",
			// A column with no value in any row, and a header with no rows:
			// exec reads both as strings of "" (DFC169 found typed refusing them).
			"blank_col.csv":   "id,g,note\n3,b,\n1,a,\n4,b,\n2,a,\n",
			"header_only.csv": "id,note\n",
			// A join key that is a FLOAT column on the left (one 2.5 types
			// the whole column float) and an INT column on the right
			// (DFC133: the interpreted join matched nothing).
			"orders_floatkey.csv": "order_id,customer_id\n1,3\n2,1\n3,2.5\n4,5\n",
			// One timestamp column in the forms other tools write (DFC128
			// D1): SQL datetime, Postgres zoneless JSON, a bare DATE, and
			// Postgres CSV timestamptz. Chronological order: 2, 4, 3, 1.
			"mixed_times.csv": "id,ts\n1,2026-03-01 00:00:00\n2,2026-01-01T05:00:00\n3,2026-02-01\n4,2026-01-31 23:30:00+00\n",
			// A SQL export with nullable columns: NULL in the FIRST row,
			// values later; an int that widens to float (DFC128 D3).
			// A JSON ARRAY with NULLs in the first element AND in a later
			// one: the later null in the int column `n` used to become 0.
			"null_mixed.json":        `[{"id":1,"score":null,"n":5},{"id":2,"score":2.5,"n":null},{"id":3,"score":4,"n":7}]`,
			"nested.jsonl":           corpusNestedJSONL,
			"dotted.csv":             "a.b,a,n\nlit1,\"{\"\"b\"\":\"\"path1\"\"}\",1\nlit2,\"{\"\"b\"\":\"\"path2\"\"}\",2\n",
			"nested_array.json":      corpusNestedArrayJSON,
			"order_array.json":       `[{"id":2,"note":"x","amount":2.5},{"id":1,"note":"y","amount":3}]`, // keys not in sorted order (column order, DFC128 §6c)
			"null_first.jsonl":       "{\"id\":1,\"note\":null,\"score\":null}\n{\"id\":2,\"note\":\"b\",\"score\":4}\n{\"id\":3,\"note\":\"c\",\"score\":2.5}\n",
			"nil_time.jsonl":         "{\"id\":1,\"x\":\"2023-05-15T00:13:00Z\"}\n{\"id\":2,\"x\":null}\n{\"id\":3,\"x\":\"2023-05-15T01:47:00Z\"}\n",
			"employees_schema.jsonl": corpusJSONLFromCSV(corpusEmployeesCSV, true),
			"app.log":                corpusAppLog,
			// DFC155 C: a literal past int64 types its column int128; two
			// rows share the small key so a group or join discriminates.
			"wide.csv":   "id,v\n123456789012345678901234567890,1\n5,2\n5,3\n",
			"wide.jsonl": "{\"id\":1,\"xs\":[1,123456789012345678901]}\n{\"id\":2,\"xs\":[2,3]}\n",
			// DFC155 E: money, shuffled, with values a float sum gets wrong
			// and ones a declared scale must round; a decimal key beside
			// an integer key.
			"money.csv":     "k,amt\nb,0.20\na,0.10\nb,12.345\na,0.30\nb,0.10\na,-5.005\nb,0.125\na,0.20\n",
			"fractions.csv": "k,amt\nb,-2.75\nd,0.50\na,2.75\nc,-0.49\n",
			// Floats whose shortest spelling is a tie at the scale but whose
			// binary value is not (9.995 is 9.99499…), and floats the engines
			// spell with an exponent (-3.3e21, 1.5e-6): a float becomes a decimal
			// by its shortest text in every lane (found 2026-12-15).
			"float_ties.csv":     "k,v\nd,2.675\nb,9.995\nf,-3.3e21\na,-9.995\ng,1.5e-6\nc,-0.005\ne,1.2345678901234567e16\n",
			"matrix.csv":         matrixCSV, // DFC163 §2.1: a column per declarable type
			"matrix_empties.csv": matrixEmptiesCSV,
			"empty_time.csv":     "k,v\n2,2026-01-02\n1,\n3,2026-01-01\n",
			"stats_floats.csv":   "k,g,v\n5,y,9\n1,x,-3.1\n7,y,0.3\n3,y,100\n6,z,7\n2,y,10\n4,x,9.5\n",
			"resample_wide.csv":  "t,v,w\n2026-01-01T00:00:40Z,2.25,40\n,9.99,7\n2026-01-01T00:00:10Z,1.50,100000000000000000000\n2026-01-01T00:00:20Z,,\n",
			"resample_axis.csv":  "e,v\n30.25,3\n10.50,1\n",
			"set_typed.csv":      "k,f,d,ip,j\n2,3,4.10,::1,{}\n1,1.5,2.25,10.0.0.1,[2]\n",
			"wide_decimal.csv":   "w,d\n9,9.50\n100000000000000000000,10.25\n-5,-3.10\n",
			// A time's text (DFC164 §7): offsets the pipeline zone does not
			// have, a fraction, both sides of a DST change.
			"time_text.csv":          "k,g,t\n1,a,2026-01-01T09:00:00+11:00\n2,a,2025-12-31T20:00:00.5-05:00\n3,b,2026-07-01T01:00:00.12Z\n4,b,2026-03-15T12:30:00+05:30\n",
			"first_last_missing.csv": "id,g,v\n1,a,\n2,a,3\n3,a,\n4,b,5\n5,b,\n6,c,\n",
			"zone_times.csv":         "k,t\n1,2026-01-02T09:00:00+11:00\n2,2026-01-01T23:30:00Z\n3,2026-01-01T12:00:00-05:00\n",
			"dec.csv":                "id,amt\n1.00,x\n5.00,y\n2.50,z\n",
			"big.csv":                "k,amt\nx,90071992547409.92\nx,0.01\nx,0.01\n",
			"ids.csv":                "id,n\n1,one\n5,five\n",
			// DFC162: addresses whose text order is not their inet order,
			// shuffled, with spellings of one value (10.0.0.1 and /32; ::1
			// and 0:0:0:0:0:0:0:1), an IPv4-compatible and a v4-mapped one.
			"ips.csv":       "ip,n\n192.168.0.2,1\n10.0.0.0/16,2\n::1.2.3.4,3\n9.0.0.1,4\n2001:DB8::1,5\n10.0.0.1/24,6\nfe80::1,7\n10.0.0.1,8\n0:0:0:0:0:0:0:1,9\n10.0.0.0/8,10\n::ffff:1.2.3.4,11\n10.0.0.9,12\n::1,13\n10.0.0.1/32,14\n",
			"ips_right.csv": "ip,host\n10.0.0.9/32,gw\n::0:1,lo\n2001:db8:0::1,web\n10.0.0.0/8,net\n1.1.1.1,none\n",
		}
		// Enough rows that a parallel source's shards interleave in a
		// fan-in (DFC164 §7): g is contiguous, d present every 1000th row.
		var rows strings.Builder
		rows.WriteString("n,g,d\n")
		for n := range 50000 {
			d := ""
			if n%1000 == 0 {
				d = fmt.Sprintf("m%d", n/1000)
			}
			fmt.Fprintf(&rows, "%d,%d,%s\n", n, n/10000, d)
		}
		files["rows_in_order.csv"] = rows.String()
		for name, content := range files {
			if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
				corpusDataErr = err
				return
			}
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				corpusDataErr = err
				return
			}
		}
		// A catalog CSV over the hive files with a metadata column of its
		// own (DFC149 §4.6): catalog paths are relative to the working
		// directory, not the catalog, so they are written absolute.
		pqcat := "host,path,region\nlocal," + filepath.Join(dir, "pqhive/region=north/data.parquet") + ",n\nlocal," + filepath.Join(dir, "pqhive/region=south/data.parquet") + ",s\n"
		if err := os.WriteFile(filepath.Join(dir, "pqcat.csv"), []byte(pqcat), 0o644); err != nil {
			corpusDataErr = err
			return
		}
		// Two shards whose region values SPAN the files (north in both),
		// for the aggregation pushdown: a per-shard partial that the
		// parent fails to re-aggregate shows as two north rows.
		pqcat2 := "host,path,src\nlocal," + filepath.Join(dir, "pq/a.parquet") + ",a\nlocal," + filepath.Join(dir, "pq/b.parquet") + ",b\n"
		if err := os.WriteFile(filepath.Join(dir, "pqcat2.csv"), []byte(pqcat2), 0o644); err != nil {
			corpusDataErr = err
			return
		}
	})
	if corpusDataErr != nil {
		t.Fatal(corpusDataErr)
	}
	return corpusDataDir
}

// runCorpusPipeline runs a corpus pipeline through `generate go`
// in the given mode (env "" for record, "typed" or "parallel"),
// compiles the generated source, runs the resulting binary, and
// returns its stdout.
func runCorpusPipeline(t *testing.T, mode, pipeline string) string {
	t.Helper()
	out, err := runCorpusPipelineResult(t, mode, pipeline)
	if err != nil {
		t.Fatalf("run generated: %v\n%s", err, out)
	}
	return out
}

// runCorpusPipelineResult is runCorpusPipeline returning the generated
// program's combined output and run error instead of failing on a
// non-zero exit, for ExpectFail cases.
func runCorpusPipelineResult(t *testing.T, mode, pipeline string) (string, error) {
	t.Helper()
	bin := corpusBin(t)
	data := corpusData(t)
	cmdline := strings.NewReplacer("{{.bin}}", bin, "{{.data}}", data).Replace(pipeline)

	// Record mode = SSQLGO=1; typed = SSQLGO=typed; parallel = SSQLGO=parallel.
	// All three need SSQLGO set so each command emits code fragments
	// instead of executing.
	sentinel := mode
	if sentinel == "" {
		sentinel = "1"
	}
	full := "export SSQLGO=" + sentinel + " && " + cmdline + " | " + bin + " generate go"

	cmd := exec.Command("bash", "-c", full)
	src, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generate go failed (mode=%q):\n  pipeline: %s\n  err: %v\n  output:\n%s",
			mode, full, err, src)
	}

	return goRunGeneratedResult(t, string(src))
}

// runCorpusCase exercises a single PipelineCase across all modes
// (record, typed, parallel). Each mode runs as a t.Run subtest so a
// failure in one mode doesn't mask failures in the others.
func runCorpusCase(t *testing.T, c PipelineCase) {
	modes := []struct {
		name string
		env  string
		skip string
	}{
		{"record", "", c.SkipRecord},
		{"typed", "typed", c.SkipTyped},
		{"parallel", "parallel", c.SkipParallel},
	}
	for _, m := range modes {
		m := m
		t.Run(m.name, func(t *testing.T) {
			if m.skip != "" {
				t.Skip(m.skip)
			}
			t.Parallel()
			var out string
			if c.ExpectFail {
				var err error
				out, err = runCorpusPipelineResult(t, m.env, c.Pipeline)
				if err == nil {
					t.Errorf("generated program exited 0; the pipeline must fail\n--- pipeline:\n%s\n--- output:\n%s", c.Pipeline, out)
				}
			} else {
				out = runCorpusPipeline(t, m.env, c.Pipeline)
			}
			for _, want := range c.Contains {
				if !strings.Contains(out, want) {
					t.Errorf("output missing %q\n--- pipeline:\n%s\n--- output:\n%s",
						want, c.Pipeline, out)
				}
			}
			for _, dontWant := range c.Excludes {
				if strings.Contains(out, dontWant) {
					t.Errorf("output unexpectedly contains %q\n--- pipeline:\n%s\n--- output:\n%s",
						dontWant, c.Pipeline, out)
				}
			}
		})
	}
}

// TestPipelineCorpus walks the corpus and exercises each pipeline
// across the three codegen modes.
func TestPipelineCorpus(t *testing.T) {
	if testing.Short() {
		t.Skip("corpus tests are slow (each compiles + runs generated Go)")
	}

	cases := []PipelineCase{
		{
			// A sink that cannot write its file must fail in every lane.
			// Until 2026-10-05 the record-mode to csv / to tsv emissions
			// ignored the writer's error, so a record program exited 0
			// with nothing written (DFC142 step 0).
			Name:       "sink_unwritable_csv_fails",
			Pipeline:   `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} to csv /nonexistent-ssql-dir/out.csv`,
			ExpectFail: true,
			Contains:   []string{"no such file or directory"},
		},
		{
			// DFC144 Level 2: explode and flatten are record-shaped stages
			// (the planner inserts the boundary in a typed pipeline).
			Name:     "explode_tags",
			Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} explode tags | {{.bin}} group-by tags -count n | {{.bin}} sort tags | {{.bin}} to csv`,
			Contains: []string{"go,2", "rust,2", "c,1"},
			Excludes: []string{"Dan"},
		},
		{
			Name:     "flatten_addr_then_path_groupby",
			Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} flatten addr | {{.bin}} where -if addr.city ne "" | {{.bin}} sort id | {{.bin}} include id addr.city addr.zip | {{.bin}} to csv`,
			Contains: []string{"id,addr.city,addr.zip", "1,NYC,10001", "4,Chicago,60601"},
		},
		{
			Name:     "path_in_where_without_flatten",
			Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if addr.city eq NYC | {{.bin}} include name tags.0 | {{.bin}} to csv`,
			Contains: []string{"name,tags.0", "Alice,go"},
			Excludes: []string{"Bob"},
		},
		{
			// Stage code must never exit the process: inside a library
			// function (generate go -package) there is no main() to report
			// it. A non-matching line without -skip is an error that ends
			// the program with Error: and exit 1 in every mode (DFC142 lib).
			Name:       "extract_nomatch_fails",
			Pipeline:   `{{.bin}} from lines {{.data}}/app.log | {{.bin}} extract -field line -re '^(?P<ts>\S+) (?P<level>[A-Z]+) (?P<msg>.*)$' | {{.bin}} to csv`,
			ExpectFail: true,
			Contains:   []string{"does not match"},
		},
		{
			// from range (DFC154): a source with no input — record mode
			// calls ssql.RangeRecords; typed and parallel get the dual
			// template (typed.RangeParallel, typed.Range as the serial
			// alternative) with the RangeRow struct rendered inline.
			Name:     "range_source_every_mode",
			Pipeline: `{{.bin}} from range 6 -start 0 -step 5 -field v | {{.bin}} update -set-expr half 'v / 2' | {{.bin}} where -if v gt 10 | {{.bin}} sort v | {{.bin}} to csv`,
			Contains: []string{"v,half", "15,7.5", "25,12.5"},
			Excludes: []string{"10,5"},
		},
		{
			// DFC155 C: an int128 column by cast, int128 arithmetic and a
			// comparison past 2^63 in record, typed and parallel.
			Name:     "int128_cast_arith_every_mode",
			Pipeline: `{{.bin}} from range 10 | {{.bin}} cast -type n int128 | {{.bin}} update -set-expr sq 'n * n * int128("10000000000000000000")' | {{.bin}} where -if-expr 'sq > int128("500000000000000000000")' | {{.bin}} sort -desc n | {{.bin}} to csv`,
			Contains: []string{"n,sq", "10,1000000000000000000000", "8,640000000000000000000"},
			Excludes: []string{"7,490000000000000000000"},
		},
		{
			// A wide CSV literal types the column int128 in the typed lane's
			// sampler too, and its sum is exact.
			Name:     "int128_csv_wide_sum_every_mode",
			Pipeline: `{{.bin}} from csv {{.data}}/wide.csv | {{.bin}} group-by -sum id t -count c | {{.bin}} to csv`,
			Contains: []string{"t,c", "123456789012345678901234567900,3"},
		},
		{
			// DFC155 E: a declared decimal column sums exactly to the cent
			// in record, typed and parallel (a float sum of the same
			// column drifts), and its header carries the scale.
			Name:     "decimal_sum_every_mode",
			Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} group-by k -sum amt t -count c -max amt hi | {{.bin}} sort k | {{.bin}} to csv`,
			Contains: []string{"k,t,c,hi", "a,-4.41,4,0.30", "b,12.78,4,12.35"},
		},
		{
			// A float column cast to decimal:2 rounds half away from zero;
			// decimal arithmetic, rounding and a decimal comparison in
			// every mode.
			Name:     "decimal_cast_arith_every_mode",
			Pipeline: `{{.bin}} from csv {{.data}}/money.csv | {{.bin}} cast -type amt decimal:2 | {{.bin}} update -set-expr total 'amt * 3' -set-expr r 'round(amt * decimal("1.5"), 2)' | {{.bin}} where -if-expr 'amt > decimal("0.15")' | {{.bin}} sort -desc amt | {{.bin}} to csv`,
			Contains: []string{"k,amt,total,r", "b,12.35,37.05,18.53", "a,0.30,0.90,0.45", "b,0.20,0.60,0.30"},
			Excludes: []string{"0.13", "-5.01"},
		},
		{
			// A decimal:2 key joins an integer key exactly (5.00 is 5),
			// and 2.50 matches nothing.
			Name:     "decimal_join_every_mode",
			Pipeline: `{{.bin}} from csv {{.data}}/dec.csv -type id decimal:2 | {{.bin}} join {{.data}}/ids.csv -on id id | {{.bin}} sort id | {{.bin}} to csv`,
			Contains: []string{"1.00,x,one", "5.00,y,five"},
			Excludes: []string{"2.50"},
		},
		{
			// DFC162: an inet column sorts as addresses in every mode (9.0.0.1
			// before 10.0.0.0/8, ::1 before 2001:db8::1), and a cast back to
			// text is the canonical spelling.
			Name:     "inet_cast_sort_every_mode",
			Pipeline: `{{.bin}} from csv {{.data}}/ips.csv | {{.bin}} cast -type ip inet | {{.bin}} sort ip n | {{.bin}} limit 3 | {{.bin}} to csv`,
			Contains: []string{"ip,n", "9.0.0.1,4", "10.0.0.0/8,10", "10.0.0.0/16,2"},
			Excludes: []string{"192.168", "::"},
		},
		{
			// A declared inet key groups its spellings; min/max and the
			// functions in every mode.
			Name:     "inet_groupby_functions_every_mode",
			Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} where -if-expr 'ipin(ip, "10.0.0.0/8") or ipfamily(ip) == 6' | {{.bin}} update -set-expr net 'ipnet(ip, 8)' | {{.bin}} group-by net -count c -min ip lo -max ip hi | {{.bin}} sort net | {{.bin}} to csv`,
			Contains: []string{"net,c,lo,hi", "10.0.0.0/8,6,10.0.0.0/8,10.0.0.9", "::/8,4,::1,::ffff:1.2.3.4"},
		},
		{
			// An inet join key matches across spellings in every mode.
			Name:     "inet_join_every_mode",
			Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} join <({{.bin}} from csv -type ip inet {{.data}}/ips_right.csv) -on ip ip | {{.bin}} sort ip n | {{.bin}} to csv`,
			Contains: []string{"10.0.0.0/8,10,net", "10.0.0.9,12,gw", "::1,9,lo", "::1,13,lo", "2001:db8::1,5,web"},
			Excludes: []string{"none"},
		},
		{
			// An int64 window sum widens past 2^63 instead of stopping.
			Name:     "int128_window_sum_every_mode",
			Pipeline: `{{.bin}} from range 3 -start 9223372036854775805 | {{.bin}} window -sum n t -order n | {{.bin}} sort n | {{.bin}} to csv`,
			Contains: []string{"n,t", "9223372036854775807,27670116110564327418"},
		},
		{
			// window -stream-expr in every mode: record calls
			// ssql.WStreamExpr; typed lowers the fold to a state struct and
			// a typed.WFold spec (the group-by lowering reused).
			Name:     "window_stream_expr_every_mode",
			Pipeline: `{{.bin}} from range 6 | {{.bin}} window -order n -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib | {{.bin}} where -if fib gt 3 | {{.bin}} to csv`,
			Contains: []string{"n,fib", "4,5", "6,13"},
			Excludes: []string{"3,3"},
		},
		{
			// The typed `to table FIELDS` sink emitted ctx.Stdout(), a name
			// that does not exist in a generated program (found 2026-10-06).
			Name:     "to_table_selected_fields",
			Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} to table name dept -only`,
			Contains: []string{"Alice", "Engineering"},
			Excludes: []string{"salary"},
		},
		{
			Name:       "sink_unwritable_tsv_fails",
			Pipeline:   `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} to tsv /nonexistent-ssql-dir/out.tsv`,
			ExpectFail: true,
			Contains:   []string{"no such file or directory"},
		},
		{
			// DFC110: seeded sample must compile and run in all three
			// modes (byte-identity is TestPipelineEquivalence's job;
			// this is the compile-and-run smoke). Seed fixed so the
			// selected rows are stable.
			Name:     "sample_seeded",
			Pipeline: `{{.bin}} from {{.data}}/shuffled.csv | {{.bin}} sample 5 -seed 42 | {{.bin}} to table`,
			Contains: []string{"city", "pop"},
		},
		{
			// DFC110 amendment: byte-offset file sampling at the source.
			// Approximate-uniform (probability ~ line length) but seeded
			// and deterministic — all three modes must compile and run.
			Name:     "from_sample_seeded",
			Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv -sample 5 -sample-seed 7 | {{.bin}} to table`,
			Contains: []string{"city", "pop"},
		},
		{
			Name:     "from_sample_tsv",
			Pipeline: `{{.bin}} from tsv {{.data}}/employees.tsv -sample 3 -sample-seed 7 | {{.bin}} to table`,
			Contains: []string{"name", "dept"},
		},
		// --- Sources / sinks ----------------------------------
		{
			Name:     "from_csv_to_table",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} to table`,
			Contains: []string{"Alice", "Bob", "Engineering"},
		},
		{
			Name:     "to_markdown",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} group-by dept -count n | {{.bin}} to markdown`,
			// GFM table: header row + right-aligned count column; the
			// typed lanes reach this Record-only sink via the Phase B
			// toRecord boundary.
			Contains: []string{"| dept | n |", "|---|---:|", "| Engineering | 3 |"},
		},
		{
			// -o FILE variant: no stdout to assert — the value is that
			// the file-writing code path compiles and runs in all modes.
			Name:     "to_markdown_file",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} to markdown -o {{.data}}/md_out.md`,
		},
		{
			// tee passes through unchanged while snapshotting; the
			// downstream result proves the pass-through in all modes.
			Name:     "tee_passthrough",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} tee {{.data}}/tee_snap.jsonl | {{.bin}} group-by dept -count n | {{.bin}} to table`,
			Contains: []string{"Engineering", "3"},
		},
		{
			// Direct-file join right sides (no procsub): csv and tsv.
			Name:     "join_direct_file_csv",
			Pipeline: `{{.bin}} from {{.data}}/orders.csv | {{.bin}} join {{.data}}/customers.csv -using customer_id | {{.bin}} to table`,
			Contains: []string{"Widget", "customer_3", "US"},
		},
		{
			// Graph traversal (DFC161) through every mode's program: the
			// typed lanes emit typed.FollowEdgesParallel; -path falls back to
			// record mode inside a typed program (its side reader must
			// compile there — it did not until 2026-10-31).
			Name:     "traverse_lowest_sum",
			Pipeline: `{{.bin}} from {{.data}}/graph_flights.csv | {{.bin}} traverse -from src -to dst -start-file {{.data}}/graph_seeds.csv -lowest-sum mins total -depth hops | {{.bin}} where -if dst eq PER | {{.bin}} to table`,
			Contains: []string{"355", "west"},
		},
		{
			Name:     "traverse_path_record_fallback",
			Pipeline: `{{.bin}} from {{.data}}/graph_flights.csv | {{.bin}} traverse -from src -to dst -start SYD -start PER -path route | {{.bin}} to csv`,
			Contains: []string{`""SYD"",""BNE"",""CNS"",""DRW""`},
		},
		{
			Name:     "join_direct_file_tsv",
			Pipeline: `{{.bin}} from {{.data}}/orders.csv | {{.bin}} join {{.data}}/customers.tsv -using customer_id | {{.bin}} to table`,
			Contains: []string{"Widget", "customer_3", "US"},
		},
		{
			Name:     "union_direct_file_csv",
			Pipeline: `{{.bin}} from {{.data}}/orders.csv | {{.bin}} union -all -file {{.data}}/customers.csv | {{.bin}} to table`,
			Contains: []string{"Widget", "customer_4"},
			// typed union reads csv via the LEFT schema struct — mixed
			// schemas here; typed lane errors by design.
			SkipTyped:    "union file schema differs from left (typed reads via left struct)",
			SkipParallel: "same as typed",
		},
		{
			Name:     "to_table_maxwidth",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} to table -max-width 6`,
			// -max-width must truncate identically in record and typed
			// modes: "Engineering" (11) → "Eng..." (6). Before, typed
			// codegen ignored -max-width and showed the full value.
			Contains: []string{"Eng..."},
			Excludes: []string{"Engineering"},
		},
		{
			Name:     "from_csv_to_csv",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} to csv`,
			// Record mode reorders columns alphabetically (no schema
			// preservation); typed/parallel preserve struct order.
			// So just assert each cell value appears.
			Contains: []string{"Alice", "Bob", "Engineering"},
		},
		{
			Name:     "from_csv_to_jsonl",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} to jsonl`,
			Contains: []string{`"name":"Alice"`, `"age":35`},
			// to jsonl is not yet wired up for typed mode (Tier 2).
			SkipTyped:    "to jsonl: typed-mode sink not implemented",
			SkipParallel: "to jsonl: typed-mode sink not implemented",
		},
		{
			Name:     "from_tsv_to_table",
			Pipeline: `{{.bin}} from {{.data}}/employees.tsv | {{.bin}} to table`,
			Contains: []string{"Alice", "Engineering"},
		},

		// --- Filtering / projection ---------------------------
		{
			Name:     "where_simple",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} where -if age gt 30 | {{.bin}} to csv`,
			Contains: []string{"Alice", "Carol"},
			Excludes: []string{"Bob,28"}, // Bob (age 28) filtered out
		},
		{
			Name:     "where_string_eq",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} where -if dept eq Engineering | {{.bin}} to csv`,
			Contains: []string{"Alice", "Carol"},
			Excludes: []string{"Bob,28,Sales"},
		},
		{
			Name:     "include_projection",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} include name salary | {{.bin}} to csv`,
			Contains: []string{"name,salary", "Alice,95000"},
			Excludes: []string{"dept", "Engineering"}, // not projected
		},
		{
			Name:     "exclude_projection",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} exclude hire_date status | {{.bin}} to csv`,
			Contains: []string{"name", "age", "dept", "Alice"},
			// "hire_date" and "status" should not appear in headers.
			// We can't assert "active" not in body since some other
			// data might mention it, but the field name is
			// distinctive.
			Excludes: []string{"hire_date"},
		},
		{
			Name:     "rename",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} rename -as name full_name -as salary pay | {{.bin}} to csv`,
			Contains: []string{"full_name", "pay", "Alice"},
		},
		{
			// Regression: include then no-agg group-by both project to a
			// derived struct. In typed mode the two projections used to be
			// named "included" → "no new variables on left side of :=" /
			// type mismatch (the assembler's ResolveBindings pass now
			// disambiguates — DFC123 slice 1). group-by with
			// no aggregations == project-to-keys + distinct.
			Name:     "include_then_groupby",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} include name dept | {{.bin}} group-by dept | {{.bin}} to csv`,
			Contains: []string{"Engineering", "Sales", "Marketing"},
			Excludes: []string{"name", "Alice"}, // group-by dept drops name
		},
		{
			// Binding-collision gates (DFC123 slice 1): commands now emit
			// bare base names and the assembler's ResolveBindings pass
			// disambiguates. Repeated same-command stages are the direct
			// collision shape ("included" twice, "filtered" twice).
			Name:     "include_then_include",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} include name dept salary | {{.bin}} include name dept | {{.bin}} to csv`,
			Contains: []string{"name", "dept", "Alice", "Engineering"},
			Excludes: []string{"salary"},
		},
		{
			// limit -last through record/typed/parallel codegen
			// (typed.TakeLast is SerialOnly — the planner inserts the
			// Serial boundary in parallel mode).
			Name:     "limit_last",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} sort salary | {{.bin}} limit -last 2 | {{.bin}} to csv`,
			Contains: []string{"Alice", "95000", "Carol", "105000"},
			Excludes: []string{"Bob", "Grace", "David"},
		},
		{
			// describe is record-shaped by design (heterogeneous rows);
			// typed/parallel pipelines re-enter record mode here via the
			// planner's typed→Record boundary (the pivot precedent).
			Name:     "describe_after_where",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} where -if status eq active | {{.bin}} describe salary dept | {{.bin}} to csv`,
			Contains: []string{"salary", "int", "dept", "string", "105000"},
			Excludes: []string{"Grace"},
		},
		{
			// unpivot typed template (homogeneous ints → synthesized
			// struct, SerialOnly) through all three modes.
			Name:     "unpivot_typed",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} unpivot -id name -value age -value salary -col metric -val amount | {{.bin}} to csv`,
			Contains: []string{"metric", "amount", "Alice", "age", "salary", "95000"},
			Excludes: []string{"dept"},
		},
		{
			// Mixed value types (int + string) → record-shaped stage in
			// typed pipelines via the planner boundary.
			Name:     "unpivot_mixed_record_fallback",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} unpivot -id name -value age -value city -col field -val v | {{.bin}} to csv`,
			Contains: []string{"name", "field", "v", "Alice", "SF", "35"},
		},
		{
			// fill is record-shaped (typed cannot represent missing);
			// typed/parallel pipelines re-enter record mode via the boundary.
			Name: "fill_default_typed_boundary",
			// -default names existing columns: exec refuses a -default on a
			// missing field (DFC133), and since 2026-10-14 so does the
			// record lane (`bonus` here used to pass silently).
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} fill -default dept none -default city none | {{.bin}} include name dept city | {{.bin}} to csv`,
			Contains: []string{"name", "dept", "city", "Alice", "Engineering"},
		},
		{
			// from lines (typed.Line source) → extract typed template
			// (synthesized struct, compiled regex, -skip) → csv, in all
			// three modes.
			Name:     "lines_extract_typed",
			Pipeline: `{{.bin}} from lines {{.data}}/app.log | {{.bin}} extract -field line -re '^(?P<ts>\S+) (?P<lvl>\w+) (?P<msg>.*)$' -skip | {{.bin}} to csv`,
			Contains: []string{"line_number", "ts", "lvl", "msg", "WARN", "disk 91%", "ERROR"},
			Excludes: []string{"garbage"},
		},
		{
			Name:     "where_then_where_collision",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} where -if salary gt 70000 | {{.bin}} where -if status eq active | {{.bin}} include name | {{.bin}} to csv`,
			Contains: []string{"name", "Alice"},
			Excludes: []string{"Bob", "Grace"}, // Bob fails salary, Grace fails status
		},

		// --- Ordering / dedup ---------------------------------
		{
			Name:     "sort_desc",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} sort -desc salary | {{.bin}} to csv`,
			// All rows still present. Sort-order can't be asserted via
			// substring-equality because record mode reorders columns
			// alphabetically; typed mode keeps struct order. Both
			// modes produce all rows. (Order is checked in the typed
			// integration tests separately.)
			Contains: []string{"Carol", "Alice", "105000", "95000"},
		},
		{
			Name:     "distinct",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} include dept | {{.bin}} distinct | {{.bin}} to csv`,
			Contains: []string{"Engineering", "Sales", "Marketing"},
		},
		{
			Name:     "limit",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} sort name | {{.bin}} limit 2 | {{.bin}} to csv`,
			// After sort by name, first 2 are Alice, Bob.
			Contains: []string{"Alice", "Bob"},
			Excludes: []string{"Carol"},
		},
		{
			Name:     "offset_limit",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} sort name | {{.bin}} offset 1 | {{.bin}} limit 2 | {{.bin}} to csv`,
			Contains: []string{"Bob", "Carol"},
			Excludes: []string{"Alice,35"},
		},
		{
			Name:     "top",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} top 2 -field salary | {{.bin}} to csv`,
			// Top 2 by salary (default desc): Carol (105000), Alice (95000).
			// Heap-based: typed/parallel emit typed.TopBy / typed.TopByParallel.
			Contains: []string{"Carol", "Alice", "105000", "95000"},
			Excludes: []string{"Bob"},
		},
		{
			Name:     "top_asc",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} top 2 -field salary -asc | {{.bin}} to csv`,
			// Bottom 2 by salary (-asc): Bob (65000), David (72000).
			// Exercises ssql.BottomBy / typed.BottomBy / typed.BottomByParallel.
			Contains: []string{"Bob", "David", "65000", "72000"},
			Excludes: []string{"Carol"},
		},
		{
			Name:     "top_string_asc",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} top 2 -field name -asc | {{.bin}} to csv`,
			// Bottom 2 by NAME (-asc), lexicographic: Alice, Bob. Guards that
			// record-mode `top` orders strings the same as the typed codegen
			// (the old numeric-only key collapsed all strings to 0 and
			// returned arbitrary rows).
			Contains: []string{"Alice", "Bob"},
			Excludes: []string{"Grace", "Frank"},
		},
		{
			Name:     "top_string_desc",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} top 2 -field name | {{.bin}} to csv`,
			// Top 2 by NAME (desc), lexicographic: Grace, Frank. This case is
			// DISCRIMINATING — employees are in alphabetical input order, so a
			// buggy "return the first 2 rows" (the old float64-key-coerces-to-0
			// behaviour) would yield Alice/Bob, which this catches. Covers the
			// record-mode codegen path the earlier -asc case couldn't.
			Contains: []string{"Grace", "Frank"},
			Excludes: []string{"Alice", "Bob"},
		},

		// --- Aggregation --------------------------------------
		{
			Name:     "group_by_count",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} group-by dept -count n | {{.bin}} to csv`,
			Contains: []string{"Engineering", "Sales", "Marketing"},
		},
		{
			// No aggregations — DISTINCT on the grouped field.
			// Three rows expected: Engineering, Sales, Marketing.
			Name:     "group_by_no_aggs",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} group-by dept | {{.bin}} to csv`,
			Contains: []string{"Engineering", "Sales", "Marketing"},
			Excludes: []string{"Alice", "salary"}, // projected away
		},
		{
			Name:     "group_by_sum_avg",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} group-by dept -sum salary total -avg salary avg_pay | {{.bin}} to csv`,
			Contains: []string{"Engineering", "total", "avg_pay"},
		},

		// --- Mutations / casts --------------------------------
		{
			Name:     "update_set_const",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} update -set tag staff | {{.bin}} to csv`,
			Contains: []string{"tag", "staff", "Alice"},
		},
		{
			Name:     "cast_to_string",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} cast -type age string | {{.bin}} include name age | {{.bin}} to csv`,
			Contains: []string{"Alice", "Bob", "35", "28"},
		},

		// --- Joins / unions / merges --------------------------
		{
			Name: "join_using",
			Pipeline: `{{.bin}} from {{.data}}/orders.csv | ` +
				`{{.bin}} join <({{.bin}} from {{.data}}/customers.csv) -using customer_id | ` +
				`{{.bin}} to csv`,
			// Record mode: order_id (snake), typed mode: OrderID (Camel).
			// Just check the values are joined correctly.
			Contains: []string{"Widget", "customer_1"},
		},
		{
			// DFC137 §3: anti-join through every Go lane; the
			// equivalence gate holds the goldens, this pins the shape.
			Name: "except_anti_join",
			Pipeline: `{{.bin}} from {{.data}}/setops_left.csv | ` +
				`{{.bin}} except -file <({{.bin}} from csv {{.data}}/setops_orders.csv | {{.bin}} where -if amount gt 1) -on id cust | ` +
				`{{.bin}} to table`,
			Contains: []string{"carol", "bob"},
			Excludes: []string{"alice", "dan"},
		},
		{
			Name: "intersect_whole_row_direct_file",
			Pipeline: `{{.bin}} from {{.data}}/setops_left.csv | ` +
				`{{.bin}} intersect -all -file {{.data}}/setops_right.csv | ` +
				`{{.bin}} to csv`,
			Contains: []string{"alice"},
			Excludes: []string{"carol", "zed"},
		},
		{
			Name: "union_distinct",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | ` +
				`{{.bin}} include dept | ` +
				`{{.bin}} union -file <({{.bin}} from {{.data}}/employees.csv | {{.bin}} include dept) | ` +
				`{{.bin}} distinct | ` +
				`{{.bin}} to csv`,
			Contains: []string{"Engineering", "Sales", "Marketing"},
		},

		// --- Count sink --------------------------------------
		{
			Name:     "count_simple",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} count`,
			// 7 rows in corpusEmployeesCSV
			Contains: []string{"7"},
		},
		{
			Name:     "count_after_where",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} where -if age gt 30 | {{.bin}} count`,
			// Alice(35), Carol(42), David(31), Frank(45), Grace(33) → 5
			Contains: []string{"5"},
		},
		{
			Name:     "count_after_sort",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | {{.bin}} sort name | {{.bin}} count`,
			// All 7 rows after sort
			Contains: []string{"7"},
		},

		// --- Phase B mixed-mode (typed → Record adapter) ------
		{
			// Pivot is Tier 3 (Record-only). Under typed mode the
			// planner inserts a typed→Record boundary upstream and
			// the rest of the pipeline runs on Records.
			Name:       "mixed_pivot",
			Pipeline:   `{{.bin}} from {{.data}}/sales.csv | {{.bin}} pivot -row product -col region -val amount | {{.bin}} to csv`,
			Contains:   []string{"product", "Widget", "Gadget"},
			SkipRecord: "pivot is record-mode by default; this case targets typed→Record boundary",
		},

		// --- Compound pipelines (the realistic shape) ---------
		{
			Name: "where_groupby_sort_limit",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | ` +
				`{{.bin}} where -if status eq active | ` +
				`{{.bin}} group-by dept -count n -sum salary total | ` +
				`{{.bin}} sort -desc total | ` +
				`{{.bin}} limit 5 | ` +
				`{{.bin}} to csv`,
			Contains: []string{"dept", "n", "total"},
		},
		{
			Name: "where_include_sort",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | ` +
				`{{.bin}} where -if salary gt 70000 | ` +
				`{{.bin}} include name salary | ` +
				`{{.bin}} sort -desc salary | ` +
				`{{.bin}} to csv`,
			Contains: []string{"name", "salary", "Carol", "105000", "Alice", "95000"},
		},
		{
			// A record-only sink (to chart has no typed template) in a
			// typed pipeline: the planner shims typed→Record and injects
			// the RECORD final fragment — whose `return fmt.Errorf(...)`
			// is illegal in typed main() (no error return). The typed
			// assembler emitted finals VERBATIM, so this compiled fine in
			// record mode and broke in typed/parallel (found by Ross,
			// 2026-09-02, v4.81.0). Now finals go through
			// fixErrorHandling in both assemblers; this case pins
			// compile+run of a record sink in all three modes.
			Name: "record_sink_in_typed_pipeline_chart",
			Pipeline: `{{.bin}} from {{.data}}/employees.csv | ` +
				`{{.bin}} group-by dept -count n | ` +
				`{{.bin}} to chart -type bar -x dept -y n`,
			Contains: []string{"Chart created:"},
		},
	}

	for _, c := range cases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel() // each mode's program builds in its own temp module
			runCorpusCase(t, c)
		})
	}
}

// --- shared corpus data ---------------------------------------

// corpusDatedCSV has a column named `date` — an expr builtin's name — in
// shuffled order with distinct values, for the field-shadows-builtin cases.
const corpusDatedCSV = `id,date,amount
3,2026-02-02,300
1,2026-01-05,100
5,2026-02-28,500
2,2026-01-20,200
4,2026-02-10,400
`

// corpusCalendarNamedCSV has columns named like ssql's calendar functions
// (year, month, day — a hive layout's usual keys), shuffled, for the
// field-shadows-function cases.
const corpusCalendarNamedCSV = `id,year,month,day,amount
3,2026,2,2,300
1,2026,1,5,100
5,2025,2,28,500
2,2026,1,20,200
4,2025,2,10,400
`

// corpusTimesCSV (DFC147): instants in three offsets, a month end, a leap
// day, a Sunday/Monday boundary and a DST-change day, shuffled, with
// distinct ids and values — so a wrong zone, clamp or boundary count
// diverges somewhere.
const corpusTimesCSV = `id,ts,n
3,2026-01-31T12:00:00Z,30
1,2026-01-04T23:30:00Z,10
5,2024-02-29T20:15:30-05:00,50
2,2026-01-05T10:30:00+11:00,20
4,2026-04-05T02:30:00+11:00,40
6,2026-01-11T23:59:59Z,60
`

// corpusDMYCSV: dates in a day-first pattern, for -format and strptime.
const corpusDMYCSV = `id,when,n
2,31/01/2026,20
1,05/01/2026,10
3,29/02/2024,30
`

// corpusTimesSydneyJSONL is a tee'd stream whose header names its zone.
const corpusTimesSydneyJSONL = `{"_schema":{"fields":["id","ts","n"],"types":{"id":"int","ts":"time","n":"int"},"tz":"Australia/Sydney"}}
{"id":3,"ts":"2026-01-31T12:00:00Z","n":30}
{"id":1,"ts":"2026-01-04T23:30:00Z","n":10}
{"id":5,"ts":"2024-02-29T20:15:30-05:00","n":50}
{"id":2,"ts":"2026-01-05T10:30:00+11:00","n":20}
{"id":4,"ts":"2026-04-05T02:30:00+11:00","n":40}
{"id":6,"ts":"2026-01-11T23:59:59Z","n":60}
`

// corpusEpochsCSV: integer epoch SECONDS in shuffled order, straddling two
// one-minute buckets (…9980 and …0040), for the -set-bucket / bucket() cases.
const corpusEpochsCSV = `id,ts,v
3,1700000044,30
1,1700000013,10
5,1700000070,50
2,1700000030,20
4,1700000059,40
`

// corpusEpochsMsCSV: the same instants as epoch MILLISECONDS — the unit
// is detected from magnitude in every lane, including the SQL CASE.
const corpusEpochsMsCSV = `id,ts,v
3,1700000044000,30
1,1700000013000,10
5,1700000070000,50
2,1700000030000,20
4,1700000059000,40
`

const corpusEmployeesCSV = `name,age,dept,salary,city,level,hire_date,status
Alice,35,Engineering,95000,SF,7,2018-03-15,active
Bob,28,Sales,65000,NYC,4,2021-06-01,active
Carol,42,Engineering,105000,SF,9,2015-01-10,active
David,31,Marketing,72000,Chicago,5,2020-04-22,active
Eve,29,Engineering,88000,SF,6,2019-08-30,active
Frank,45,Sales,82000,NYC,8,2014-02-18,active
Grace,33,Marketing,78000,Chicago,6,2017-11-05,inactive
`

const corpusCustomersCSV = `customer_id,name,country,tier
1,customer_1,US,bronze
2,customer_2,UK,silver
3,customer_3,US,gold
4,customer_4,DE,bronze
5,customer_5,FR,silver
`

const corpusOrdersCSV = `order_id,customer_id,product,amount,order_date
1,3,Widget,245.50,2024-01-15
2,1,Gadget,89.99,2024-01-18
3,5,Doohickey,512.00,2024-02-01
4,2,Widget,178.25,2024-02-10
`

const corpusSalesCSV = `product,region,amount
Widget,US,100
Widget,EU,150
Gadget,US,200
Gadget,EU,80
Widget,US,50
`

// corpusJSONLFromCSV renders a CSV fixture as JSONL — one object per
// row, integer-looking cells as numbers — optionally led by the
// `_schema` header line ssql itself writes (tee, every stage), so the
// typed reader's header handling is exercised by the equivalence gate.
func corpusJSONLFromCSV(csvText string, withHeader bool) string {
	lines := strings.Split(strings.TrimSpace(csvText), "\n")
	fields := strings.Split(lines[0], ",")
	isInt := func(s string) bool {
		if s == "" {
			return false
		}
		for _, c := range s {
			if c < '0' || c > '9' {
				return false
			}
		}
		return true
	}
	var b strings.Builder
	if withHeader {
		types := map[string]string{}
		first := strings.Split(lines[1], ",")
		for i, f := range fields {
			if isInt(first[i]) {
				types[f] = "int"
			} else {
				types[f] = "string"
			}
		}
		hdr, _ := json.Marshal(map[string]any{"_schema": map[string]any{"fields": fields, "types": types}})
		b.Write(hdr)
		b.WriteByte('\n')
	}
	for _, ln := range lines[1:] {
		cells := strings.Split(ln, ",")
		b.WriteByte('{')
		for i, f := range fields {
			if i > 0 {
				b.WriteByte(',')
			}
			k, _ := json.Marshal(f)
			b.Write(k)
			b.WriteByte(':')
			if isInt(cells[i]) {
				b.WriteString(cells[i])
			} else {
				v, _ := json.Marshal(cells[i])
				b.Write(v)
			}
		}
		b.WriteString("}\n")
	}
	return b.String()
}

// corpusPrecisionCSV: a group whose plain float64 sum loses the unit
// (1e16 + 1 rounds to 1e16, then -1e16 leaves 0) and a group of small
// floats. Compensated summation (ssql.CompensatedSum) keeps the 1 in every
// Go lane; DuckDB's SUM and kahan_sum both lose it (checked 2026-09-15).
const corpusPrecisionCSV = `k,x
a,10000000000000000
a,1
a,-10000000000000000
b,0.1
b,0.2
b,0.3
`

// Nested values (DFC144): shuffled rows, distinct scalars, a list and an
// object per row, one row with an empty list and one with a missing
// field, so a lane that stringifies, re-orders keys or drops a nested
// value diverges.
const corpusNestedJSONL = `{"id":3,"name":"Carol","tags":["rust"],"addr":{"zip":"30301","city":"Atlanta"},"scores":[7,3]}
{"id":1,"name":"Alice","tags":["go","rust"],"addr":{"zip":"10001","city":"NYC"},"scores":[10,20,30]}
{"id":4,"name":"Dan","tags":[],"addr":{"zip":"60601","city":"Chicago"},"scores":[1]}
{"id":2,"name":"Bob","tags":["c"],"addr":{"zip":"94105","city":"SF"},"scores":[5]}
{"id":5,"name":"Eve","tags":["go"],"scores":[]}
`

const corpusNestedArrayJSON = `[
 {"id":3,"name":"Carol","tags":["rust"],"addr":{"zip":"30301","city":"Atlanta"},"scores":[7,3]},
 {"id":1,"name":"Alice","tags":["go","rust"],"addr":{"zip":"10001","city":"NYC"},"scores":[10,20,30]},
 {"id":4,"name":"Dan","tags":[],"addr":{"zip":"60601","city":"Chicago"},"scores":[1]},
 {"id":2,"name":"Bob","tags":["c"],"addr":{"zip":"94105","city":"SF"},"scores":[5]},
 {"id":5,"name":"Eve","tags":["go"],"scores":[]}
]
`
