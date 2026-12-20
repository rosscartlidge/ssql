package main

// N-way differential equivalence harness.
//
// The corpus (corpus_test.go) is a *smoke* test: it checks that generated
// programs run and their output contains/excludes some substrings. That let a
// real bug through — `top` on a string field ranked wrong in some modes but
// each mode's output still *contained* the expected names, and the fixture
// (employees, alphabetical) didn't discriminate "return first N" from "return
// sorted N".
//
// This harness closes both gaps. For each pipeline it runs EVERY
// result-producing lane —
//
//	exec      the interpreted CLI pipeline (the reference oracle)
//	go-record `generate go` under SSQLGO=record, compiled + run
//	go-typed  `generate go` under SSQLGO=typed
//	go-parallel `generate go` under SSQLGO=parallel
//	ssql-opt  `generate ssql` (the optimised pipeline), re-run
//
// — captures each as canonical JSONL (via `to jsonl`), NORMALISES away the
// legitimate cross-mode differences (column order: record sorts alphabetically,
// typed keeps struct order; number formatting), and asserts every lane is
// EXACTLY equal — as an ordered list when the pipeline defines an order
// (sort/top), else as a multiset (parallel output is unordered).
//
// Fixtures are SHUFFLED with distinct values so a wrong selection/ordering
// actually diverges. Where a `Golden` is given it's an implementation-
// independent oracle: it catches the case where every lane agrees but all are
// wrong (which is exactly how the `top` execution bug hid).

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rosscartlidge/ssql/v4"
)

// corpusShuffledCSV: distinct city + pop, in neither city- nor pop-sorted
// order, so "first N by input" differs from "N by value" — the property the
// alphabetical employees fixture lacked.
// corpusEmptiesCSV: one all-empty row (DFC124). An empty numeric or
// boolean cell is ABSENT in the record lanes and NULL in DuckDB; an
// empty text cell stays "" (commands treat it as missing).
const corpusEmptiesCSV = `id,n,f,s,b
1,10,1.5,x,true
2,,,,
3,30,3.5,z,false
4,40,4.5,w,true
`

// corpusMacroRowsCSV and corpusMacros: the macro cases (DFC152). Shuffled
// ids with distinct values, so a wrong binding order (x↔z) or a wrong
// cast diverges. cost is an int column that a float parameter views.
const corpusMacroRowsCSV = `id,a,b,c,price,cost
3,7,8,9,30.0,10
1,1,2,3,10.0,8
4,10,20,30,5.5,6
2,4,5,6,20.0,19
`

const corpusMacros = `# equivalence fixture
add3(x int, y int, z int) = x + y + z
margin(price float, cost float) = (price - cost) / price
cheap(price float, cost float) = price < cost * 1.1
`

// corpusIntFirstCSV: the first data row is all ints, later rows are
// floats (DFC124 §3). First-row inference typed v as int and truncated
// every later value to 0; the sample must type it float in every lane.
// Shuffled so a wrong selection diverges.
const corpusIntFirstCSV = `t,v
0,0
3,2
1,.5
4,.25
2,1.5
`

// corpusAppLog: a text log with one line that does not match the
// timestamp/level/message shape (exercises extract -skip).
const corpusAppLog = `2026-01-01T00:00:01Z INFO started
2026-01-01T00:00:02Z WARN disk 91%
garbage
2026-01-01T00:00:03Z INFO done
2026-01-01T00:00:04Z ERROR failed: timeout
`

const corpusShuffledCSV = `id,city,pop
7,Mumbai,20
3,Cairo,10
9,Lima,7
1,Oslo,31
5,Tokyo,37
2,Delhi,29
8,Lagos,14
4,Paris,11
6,Nairobi,4
10,Quito,2
12,Hanoi,9
11,Bogota,25
`

// EquivCase is one pipeline that every lane must agree on. Pipeline ends
// BEFORE the sink — the harness appends `| <bin> to jsonl` for a canonical
// capture. Uses {{.bin}} / {{.data}} like the corpus.
type EquivCase struct {
	Name     string
	Pipeline string
	Ordered  bool              // output order is semantically defined
	Golden   []map[string]any  // optional implementation-independent oracle
	Skip     map[string]string // lane name -> skip reason

	// ColumnsUnordered opts a case out of the column-order comparison, for
	// the shapes where a lane's order is legitimately its own (say why).
	ColumnsUnordered bool

	// Env is extra environment for every lane (NAME=value). The harness
	// pins TZ=UTC first, so a case that needs another zone says so here
	// and it reaches exec, the generated programs and the engines alike
	// (DFC147: the zone must not depend on the machine the gate runs on).
	Env []string

	// Decimals names the output columns that are decimals (DFC155 E): the
	// harness compares them as exact digits in every lane (a bare 0.30, a
	// quoted "0.30", a Golden json.Number("0.3")) and never as float64.
	Decimals []string
}

// equivNoSQL skips every SQL lane with one reason.
func equivNoSQL(why string) map[string]string {
	return map[string]string{"duckdb": why, "datafusion": why, "postgres": why}
}

// equivFoldDuckDBOnly skips the SQL lanes a fold does not translate to
// yet (DFC156 §3); the DuckDB lane runs the recursive CTE.
func equivFoldDuckDBOnly() map[string]string {
	why := "the fold's recursive CTE is DuckDB's list form for now (DFC156 §3)"
	return map[string]string{"datafusion": why, "postgres": why}
}

// equivFollowDuckDBOnly skips the SQL lanes a keyed traversal (or a
// -path list) does not translate to: Postgres and DataFusion have no
// keyed recursion (DFC161 §4); the rust lane follows datafusion.
func equivFollowDuckDBOnly() map[string]string {
	why := "traverse's keyed modes and -path are DuckDB's (USING KEY, lists; DFC161 §4)"
	return map[string]string{"datafusion": why, "postgres": why}
}

// equivLibraryJSON reads a library row's nested text as the value it holds:
// a library's struct field holds a json column as text (DFC144 Level 0) and
// the lane's driver prints the struct, not the record it re-wraps elsewhere.
func equivLibraryJSON(rows []map[string]any) {
	for _, row := range rows {
		for k, v := range row {
			s, ok := v.(string)
			if !ok || s == "" || (s[0] != '[' && s[0] != '{') {
				continue
			}
			dec := json.NewDecoder(strings.NewReader(s))
			dec.UseNumber()
			var nested any
			if dec.Decode(&nested) == nil {
				row[k] = nested
			}
		}
	}
}

// equivRustNeedsUTC skips the rust lane for a time in another zone, which
// generate rust refuses (DataFusion reads a time with no offset as UTC).
func equivRustNeedsUTC() map[string]string {
	return map[string]string{"rust": "a declared time in a zone other than UTC is refused"}
}

// equivInetPending skips the lanes the inet type (DFC162 §9) does not
// reach yet; each unit of the build deletes its lanes from here.
// DataFusion (and the rust lane after it) refuses inet by design.
func equivInetPending() map[string]string {
	return map[string]string{
		"datafusion": "DataFusion has no inet type: generate sql refuses by design",
	}
}

// equivCommon is a filtered to the names also in b, keeping a's order.
func equivCommon(a, b []string) []string {
	in := make(map[string]bool, len(b))
	for _, n := range b {
		in[n] = true
	}
	var out []string
	for _, n := range a {
		if in[n] {
			out = append(out, n)
		}
	}
	return out
}

// equivColumnOrder is the positional union of a lane's JSONL key order
// (the writers' rule: a key first seen in a later row goes after the key
// that precedes it there), for comparing column order across lanes. dup
// is a key one record carries twice: every JSON reader keeps one copy,
// so no parsing oracle can see it — the hive glob form attached its
// derived key twice to every record for a day (2026-10-14) and every
// lane agreed. A row that carries every column is the authority: the
// positional rule alone depends on the row order, and a lane whose
// rows come in any order and drop NULL keys (the rust lane's JSON
// writer) put a later column first when a row lacking one column came
// before a row lacking another (lookup_join_left, 2026-11-02).
func equivColumnOrder(raw string) (fields []string, dup string) {
	seen := map[string]bool{}
	var widest []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") || strings.HasPrefix(line, `{"_schema"`) {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(line))
		depth, prev := 0, ""
		inLine := map[string]bool{}
		var row []string
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch v := tok.(type) {
			case json.Delim:
				switch v {
				case '{', '[':
					depth++
				case '}', ']':
					depth--
				}
			case string:
				if depth != 1 {
					continue
				}
				// A key at depth 1 is followed by its value; skip the value.
				key := v
				var val any
				if err := dec.Decode(&val); err != nil {
					break
				}
				if inLine[key] && dup == "" {
					dup = key
				}
				inLine[key] = true
				row = append(row, key)
				if !seen[key] {
					seen[key] = true
					placed := false
					if prev != "" {
						for i, f := range fields {
							if f == prev {
								fields = slices.Insert(fields, i+1, key)
								placed = true
								break
							}
						}
					}
					if !placed {
						fields = append(fields, key)
					}
				}
				prev = key
			}
		}
		if len(row) > len(widest) {
			widest = row
		}
	}
	if len(widest) == len(fields) {
		return widest, dup
	}
	return fields, dup
}

// equivLane is one result-producing path.
type equivLane struct {
	name string
	run  func(t *testing.T, bin, pipeline string, env []string) string // returns raw JSONL
}

func equivSentinel(mode string) string {
	if mode == "record" {
		return "1"
	}
	return mode
}

func equivLanes() []equivLane {
	goLane := func(name, mode string) equivLane {
		return equivLane{name, func(t *testing.T, bin, pipeline string, env []string) string {
			src := equivShellEnv(t, name, "export SSQLGO="+equivSentinel(mode)+" && "+
				pipeline+" | "+bin+" to jsonl | "+bin+" generate go", env)
			// A generated catalog program runs a local shard's pushdown
			// with the ssql on PATH: make that this build, not whatever
			// is installed (an installed release generated the names
			// DFC168 moved, and every catalog pushdown case failed).
			runEnv := append(slices.Clone(env), "PATH="+filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
			return goRunGeneratedEnv(t, src, runEnv)
		}}
	}
	lanes := []equivLane{
		{"exec", func(t *testing.T, bin, pipeline string, env []string) string {
			return equivShellEnv(t, "exec", pipeline+" | "+bin+" to jsonl", env)
		}},
		goLane("go-record", "record"),
		goLane("go-typed", "typed"),
		goLane("go-parallel", "parallel"),
		// The library form (generate go -package, DFC142 §5a): the typed
		// pipeline assembled as an importable function, driven by a
		// generated main that reads the fixture through its FromCSV /
		// FromTSV reader form and prints the rows as JSON. Skipped when
		// the source is not a plain delimited file (no reader form) or
		// library mode refuses the pipeline (several sources).
		{"go-lib", func(t *testing.T, bin, pipeline string, env []string) string {
			fixture, reader := equivLibrarySource(pipeline)
			if fixture == "" {
				return equivSkipPrefix + "library mode: the source is not a plain local delimited file"
			}
			cmd := exec.Command("bash", "-c", "export SSQLGO=typed && "+pipeline+" | "+bin+" generate go -package lib -func Pipe")
			cmd.Env = append(os.Environ(), env...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				if strings.Contains(stderr.String(), "library mode:") {
					return equivSkipPrefix + strings.TrimSpace(stderr.String())
				}
				t.Fatalf("lane go-lib: generate failed:\n  pipeline: %s\n  stderr:\n%s", pipeline, stderr.String())
			}
			src := stdout.String()
			if !strings.Contains(src, "func Pipe"+reader+"(") {
				return equivSkipPrefix + "library mode: the source has no reader form"
			}
			out, err := goRunGeneratedModuleEnv(t, "libtest", map[string]string{
				"lib/pipe.go": src,
				"main.go":     libraryDriver("lib", "Pipe", "Pipe"+reader, fixture),
			}, env)
			if err != nil {
				t.Fatalf("lane go-lib: driver failed: %v\n%s", err, out)
			}
			return out
		}},
		{"ssql-opt", func(t *testing.T, bin, pipeline string, env []string) string {
			gen := equivShellEnv(t, "ssql-opt-gen", "export SSQLGO=1 && "+
				pipeline+" | "+bin+" to jsonl | "+bin+" generate ssql", env)
			// generate ssql emits a pipeline that invokes bare `ssql`; run it
			// with the test binary. Strip any comment lines first.
			var parts []string
			for _, ln := range strings.Split(strings.TrimSpace(gen), "\n") {
				ln = strings.TrimSpace(ln)
				if ln == "" || strings.HasPrefix(ln, "#") || strings.HasPrefix(ln, "--") {
					continue
				}
				parts = append(parts, ln)
			}
			opt := strings.ReplaceAll(strings.Join(parts, " "), "ssql ", bin+" ")
			return equivShellEnv(t, "ssql-opt", opt, env)
		}},
	}
	// The DuckDB lane is the independent second-engine oracle: the pipeline is
	// translated by `generate sql` and executed by DuckDB, whose implementation
	// shares nothing with ssql — a unanimous-but-wrong answer across the Go
	// lanes can't fool it. Only present when a duckdb binary is available.
	if duckdb := duckdbBinary(); duckdb != "" {
		lanes = append(lanes, equivLane{"duckdb", func(t *testing.T, bin, pipeline string, env []string) string {
			sql, skip := equivDialectSQL(t, "duckdb", bin, pipeline, env)
			if skip != "" {
				return skip
			}
			cmd := exec.Command(duckdb, "-json", "-c", sql)
			cmd.Env = append(os.Environ(), env...)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("lane %q: duckdb failed: %v\n  sql:\n%s\n  stderr:\n%s",
					"duckdb", err, sql, stderr.String())
			}
			// duckdb -json prints one JSON array; re-emit as JSONL for equivParse.
			raw := strings.TrimSpace(stdout.String())
			// DuckDB 1.5.0 prints the malformed `[{]` for a result with no
			// rows (LIMIT 0, USING SAMPLE 0 ROWS): zero records.
			if raw == "" || raw == "[]" || raw == "[{]" {
				return ""
			}
			// One JSONL line per row, VERBATIM: DuckDB's key order is its
			// SELECT order, which the column-order comparison needs (a
			// round trip through Go maps sorted it). The HUGEINT-as-string
			// normalisation is applied to the parsed rows in runEquivCase.
			var rows []json.RawMessage
			if err := json.Unmarshal([]byte(raw), &rows); err != nil {
				t.Fatalf("lane %q: bad duckdb -json output: %v\n%s", "duckdb", err, raw)
			}
			var sb strings.Builder
			for _, r := range rows {
				sb.Write(r)
				sb.WriteByte('\n')
			}
			return sb.String()
		}})
	}
	// Dialect oracle lanes (DFC132 §4): the same generated SQL rendered
	// for another engine and executed by it. Opt-in like the SSH rig —
	// DataFusion needs a Python with the `datafusion` package
	// (SSQL_DATAFUSION_PYTHON=/path/to/python), Postgres the LXD rig
	// (SSQL_TEST_PG_HOST=ssql-node1, psql reached over ssh as the postgres
	// superuser; see doc/research/ssh-test-environment.md §PostgreSQL).
	// A stage the dialect refuses by design ("has no X translation") skips
	// the lane for that case with a log line rather than failing it.
	if py := os.Getenv("SSQL_DATAFUSION_PYTHON"); py != "" {
		lanes = append(lanes, equivLane{"datafusion", func(t *testing.T, bin, pipeline string, env []string) string {
			sql, skip := equivDialectSQL(t, "datafusion", bin, pipeline, env)
			if skip != "" {
				return skip
			}
			script := filepath.Join(t.TempDir(), "run.py")
			if err := os.WriteFile(script, []byte(datafusionRunner), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(py, script)
			cmd.Env = append(os.Environ(), env...)
			cmd.Stdin = strings.NewReader(sql)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("lane %q: datafusion failed: %v\n  sql:\n%s\n  stderr:\n%s",
					"datafusion", err, sql, stderr.String())
			}
			return stdout.String()
		}})
	}
	// The rust lane (DFC157): generate rust's program, built once for every
	// case and run by name (equivalence_rust_test.go). Same engine as the
	// datafusion lane, so it inherits that lane's skips.
	if rustLaneEnabled() {
		lanes = append(lanes, equivLane{"rust", rustLaneRun})
	}
	if host := os.Getenv("SSQL_TEST_PG_HOST"); host != "" {
		lanes = append(lanes, equivLane{"postgres", func(t *testing.T, bin, pipeline string, env []string) string {
			sql, skip := equivDialectSQL(t, "postgres", bin, pipeline, env)
			if skip != "" {
				return skip
			}
			script := pgOracleScript(t, sql)
			cmd := exec.Command("ssh", host, "sudo", "-u", "postgres", "psql", "-X", "-At", "-v", "ON_ERROR_STOP=1", "-d", "ssql")
			cmd.Stdin = strings.NewReader(script)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			if err := cmd.Run(); err != nil {
				t.Fatalf("lane %q: psql failed: %v\n  sql:\n%s\n  stderr:\n%s",
					"postgres", err, sql, stderr.String())
			}
			return stdout.String()
		}})
	}
	return lanes
}

// equivSkipPrefix marks a lane result that means "this dialect refused the
// pipeline by design"; runEquivCase logs and drops the lane for the case.
const equivSkipPrefix = "\x00skip: "

// equivSQLLanes are the lanes that run `generate sql` output; a case's
// duckdb skip reason (a stage with no SQL translation at all) applies to
// every one of them.
var equivSQLLanes = map[string]bool{"duckdb": true, "datafusion": true, "postgres": true, "rust": true}

// equivDialectSQL translates the pipeline for a dialect. A by-design
// refusal (dialectRefuse's "has no <dialect> translation") returns a skip
// marker; any other failure is the lane's failure.
func equivDialectSQL(t *testing.T, dialect, bin, pipeline string, env []string) (sql, skip string) {
	t.Helper()
	cmd := exec.Command("bash", "-c", "export SSQL_MODE=record && "+pipeline+" | "+bin+" to jsonl | "+bin+" generate sql -dialect "+dialect)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "has no "+dialect+" translation") {
			return "", equivSkipPrefix + strings.TrimSpace(stderr.String())
		}
		t.Fatalf("lane %q failed to generate:\n  pipeline: %s\n  err: %v\n  stderr:\n%s", dialect, pipeline, err, stderr.String())
	}
	return stdout.String(), ""
}

// datafusionRunner executes the SQL on stdin with the DataFusion Python
// bindings and prints one JSON object per row (dates and other non-JSON
// values as strings, the way ssql reads them from CSV; a map as an
// object, as the other lanes write it, where to_pylist gives pairs).
const datafusionRunner = `import json, sys
from datafusion import SessionContext, SessionConfig
ctx = SessionContext(SessionConfig().set("datafusion.catalog.has_header", "true")).enable_url_table()
sql = sys.stdin.read().strip().rstrip(";")
for row in ctx.sql(sql).to_arrow_table().to_pylist(maps_as_pydicts="strict"):
    print(json.dumps(row, default=str))
`

// pgOracleScript turns generate sql's Postgres output into one psql
// session: the prologue's CREATE TABLE as TEMP tables (session-scoped, so
// parallel cases cannot collide and nothing is left behind), each \copy
// fed from STDIN with the local file's bytes (the rig has no copy of the
// fixtures), then the statement wrapped in row_to_json so the result is
// JSONL like every other lane.
func pgOracleScript(t *testing.T, sql string) string {
	t.Helper()
	var script, stmt strings.Builder
	for _, ln := range strings.Split(sql, "\n") {
		switch {
		case strings.HasPrefix(ln, "--   CREATE TABLE IF NOT EXISTS "):
			script.WriteString("CREATE TEMP TABLE " + strings.TrimPrefix(ln, "--   CREATE TABLE IF NOT EXISTS ") + "\n")
		case strings.HasPrefix(ln, "--   \\copy "):
			m := pgCopyRe.FindStringSubmatch(ln)
			if m == nil {
				t.Fatalf("lane %q: unparsable \\copy line %q", "postgres", ln)
			}
			data, err := os.ReadFile(strings.ReplaceAll(m[2], "''", "'"))
			if err != nil {
				t.Fatalf("lane %q: reading fixture: %v", "postgres", err)
			}
			script.WriteString("\\copy " + m[1] + " FROM STDIN CSV HEADER" + m[3] + "\n")
			script.Write(data)
			if !strings.HasSuffix(string(data), "\n") {
				script.WriteString("\n")
			}
			script.WriteString("\\.\n")
		case strings.HasPrefix(ln, "--"), strings.TrimSpace(ln) == "":
		case strings.HasPrefix(ln, "SET ") && strings.HasSuffix(strings.TrimSpace(ln), ";"):
			// A session setting (SET timezone TO 'UTC'; DFC147) is its own
			// statement, before the query the wrapper below encloses — inside
			// the wrapper it was a syntax error, which hid every time case
			// from the lane until 2026-10-27.
			script.WriteString(ln + "\n")
		default:
			stmt.WriteString(ln + "\n")
		}
	}
	body := strings.TrimSpace(stmt.String())
	body = strings.TrimSuffix(body, ";")
	script.WriteString("SELECT row_to_json(__r) FROM (\n" + body + "\n) __r;\n")
	return script.String()
}

var pgCopyRe = regexp.MustCompile(`^--   \\copy ("[^"]+") FROM '((?:[^']|'')*)' CSV HEADER(.*)$`)

var canonicalIntRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// canonicalDecRe is a plain decimal literal: digits, a point, digits.
var canonicalDecRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)\.[0-9]+$`)

// A case's decimal columns (EquivCase.Decimals) are compared as exact
// digits with the fraction's trailing zeros dropped — 0.30 (a decimal:2),
// "0.30" (duckdb -json quotes a DECIMAL) and 0.3 are one value,
// 0.30000000000000004 (a float detour) is not — so a decimal column never
// passes through a float64. The set is threaded through, never global:
// the cases run as parallel subtests.

// equivDecimalNumber is a decimal column's canonical value: the digits
// with the fraction's trailing zeros (and a bare point) stripped, as a
// json.Number; text that is not a plain number stays as it is.
func equivDecimalNumber(text string) any {
	if !canonicalIntRe.MatchString(text) && !canonicalDecRe.MatchString(text) {
		return text
	}
	if strings.Contains(text, ".") {
		text = strings.TrimRight(text, "0")
		text = strings.TrimSuffix(text, ".")
	}
	if text == "-0" {
		text = "0"
	}
	return json.Number(text)
}

// duckdbBinary locates duckdb (PATH, then ~/.local/bin); empty when absent so
// the DuckDB lane degrades to skipped rather than failing the suite.
func duckdbBinary() string {
	if p, err := exec.LookPath("duckdb"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		p := filepath.Join(home, ".local", "bin", "duckdb")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// equivShell runs a bash pipeline and returns stdout, failing with stderr on
// error (stderr is kept separate so it never contaminates the captured data).
func equivShell(t *testing.T, lane, script string) string {
	return equivShellEnv(t, lane, script, nil)
}

// equivShellEnv is equivShell with extra environment (a case's Env after
// the harness's TZ=UTC pin).
func equivShellEnv(t *testing.T, lane, script string, env []string) string {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("lane %q failed:\n  script: %s\n  err: %v\n  stderr:\n%s",
			lane, script, err, stderr.String())
	}
	return stdout.String()
}

// equivParse turns raw JSONL into records, skipping blanks and any _schema
// header. An integer literal stays its exact digits (a json.Number, which
// marshals as the same text), so a wrong digit past 2^53 is a difference
// — until DFC155 C every number became a float64, which could not see one;
// any other number is a float64, so 3 and 3.0 still compare equal.
func equivParse(t *testing.T, lane, raw string) []map[string]any {
	return equivParseWith(t, lane, raw, nil)
}

// equivParseWith is equivParse with the case's decimal columns.
func equivParseWith(t *testing.T, lane, raw string, decCols map[string]bool) []map[string]any {
	t.Helper()
	var recs []map[string]any
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var m map[string]any
		dec := json.NewDecoder(strings.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&m); err != nil {
			t.Fatalf("lane %q: bad JSONL line %q: %v", lane, line, err)
		}
		for k, v := range m {
			if n, isNum := v.(json.Number); isNum {
				if decCols[k] {
					m[k] = equivDecimalNumber(string(n))
				} else {
					m[k] = equivNumber(string(n))
				}
			}
		}
		if _, isSchema := m["_schema"]; isSchema {
			continue
		}
		// ssql's record model does not distinguish "absent" from
		// "null" (GetOr yields the default for both), and SQL can only
		// express absence as NULL. Drop null-valued keys so a lane that
		// omits a field and a lane that emits null compare equal —
		// a representation difference, not a value difference.
		for k, v := range m {
			if v == nil {
				delete(m, k)
			}
		}
		recs = append(recs, m)
	}
	return recs
}

// equivNumber is a number's canonical value: a canonical integer literal
// keeps its digits (json.Number), anything else is a float64.
func equivNumber(text string) any {
	if canonicalIntRe.MatchString(text) {
		return json.Number(text)
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return json.Number(text)
	}
	return f
}

// equivNormaliseTimes renders every string that IS a time (in any form
// ssql.ParseTime reads) as RFC 3339 UTC. A `time` column is an instant;
// ssql writes it as 2026-01-20T00:00:00Z, DuckDB's JSON as "2026-01-20
// 00:00:00", a DATE as "2026-01-20" — three spellings of one value. Applied
// to every lane and to the goldens alike, so it can only hide a
// representation difference, never a different instant (DFC128 D1).
func equivNormaliseTimes(m map[string]any) map[string]any {
	var out map[string]any
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			continue
		}
		if t, ok := ssql.ParseTime(s); ok {
			if out == nil {
				out = make(map[string]any, len(m))
				for k2, v2 := range m {
					out[k2] = v2
				}
			}
			out[k] = t.UTC().Format(time.RFC3339Nano)
		}
	}
	if out == nil {
		return m
	}
	return out
}

// equivCanon renders records as canonical strings: json.Marshal sorts map keys,
// so column order is normalised. For unordered output the rows are sorted so
// two lanes with different row order still compare equal.
func equivCanon(recs []map[string]any, ordered bool) []string {
	out := make([]string, len(recs))
	for i, m := range recs {
		b, _ := json.Marshal(equivNormaliseTimes(m))
		out[i] = string(b)
	}
	if !ordered {
		sort.Strings(out)
	}
	return out
}

// TestPipelineEquivalence is the N-way differential gate.
func TestPipelineEquivalence(t *testing.T) {
	if testing.Short() {
		t.Skip("equivalence tests are slow (each lane compiles + runs)")
	}
	bin := corpusBin(t)
	data := corpusData(t)
	// {{.url}}: the fixture directory served over HTTP, so a case can read
	// the same file as a URL source. Every lane must read it — exec,
	// the generated programs (typed readers included) and the engines.
	// Until 2026-10-16 only exec could: the generated programs handed
	// the URL to os.Open (fixed by ssql.OpenInput, the one opener).
	srv := httptest.NewServer(http.FileServer(http.Dir(data)))
	t.Cleanup(srv.Close)
	repl := strings.NewReplacer("{{.bin}}", bin, "{{.data}}", data, "{{.url}}", srv.URL)
	if duckdbBinary() == "" {
		t.Log("duckdb not found (PATH or ~/.local/bin) — the second-engine SQL lane is skipped")
	}
	httpfs := duckdbHasHTTPFS()
	if rustLaneEnabled() {
		rustLanePrepare(t, bin, repl)
	}

	for _, c := range equivCases {
		c := c
		if strings.Contains(c.Pipeline, "{{.url}}") && !httpfs {
			c.Skip = equivSkipPlus(c.Skip, "duckdb", "duckdb reads a URL through its httpfs extension, which is not installed here")
		}
		if reason, ok := c.Skip["datafusion"]; ok {
			if _, has := c.Skip["rust"]; !has {
				c.Skip = equivSkipPlus(c.Skip, "rust", reason) // same engine
			}
		}
		if len(c.Env) > 0 {
			// {{.data}} in Env too (SSQL_MACROS={{.data}}/macros, DFC152).
			env := make([]string, len(c.Env))
			for i, e := range c.Env {
				env[i] = repl.Replace(e)
			}
			c.Env = env
		}
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			runEquivCase(t, bin, repl.Replace(c.Pipeline), c)
		})
	}
}

// equivSkipPlus is skip with one more lane, leaving the case's own map
// untouched (cases are package-level values shared by every run).
func equivSkipPlus(skip map[string]string, lane, reason string) map[string]string {
	out := make(map[string]string, len(skip)+1)
	for k, v := range skip {
		out[k] = v
	}
	out[lane] = reason
	return out
}

// duckdbHasHTTPFS reports whether the local duckdb has the httpfs
// extension installed (it autoloads on the first http:// path; without it
// DuckDB tries to download the extension, which an offline gate cannot).
func duckdbHasHTTPFS() bool {
	bin := duckdbBinary()
	if bin == "" {
		return false
	}
	out, err := exec.Command(bin, "-csv", "-noheader", "-c",
		"select installed from duckdb_extensions() where extension_name='httpfs'").Output()
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// runEquivCase runs one pipeline through every lane and asserts agreement
// (and the golden, when supplied). Shared by the hand-written case list and
// the permutation generator.
func runEquivCase(t *testing.T, bin, pipeline string, c EquivCase) {
	t.Helper()
	lanes := equivLanes()

	results := make(map[string][]map[string]any)
	columns := make(map[string][]string)
	decCols := map[string]bool{}
	for _, col := range c.Decimals {
		decCols[col] = true
	}

	for _, ln := range lanes {
		reason := c.Skip[ln.name]
		if reason == "" && ln.name == "go-lib" {
			reason = c.Skip["go-typed"] // the library form is the typed plan
		}
		if reason == "" && equivSQLLanes[ln.name] {
			reason = c.Skip["duckdb"] // no SQL translation at all → no dialect either
		}
		if reason != "" {
			continue
		}
		raw := ln.run(t, bin, pipeline, append([]string{"TZ=UTC"}, c.Env...))
		if strings.HasPrefix(raw, equivSkipPrefix) {
			t.Logf("lane %q skipped (dialect refusal by design): %s", ln.name, strings.TrimPrefix(raw, equivSkipPrefix))
			continue
		}
		results[ln.name] = equivParseWith(t, ln.name, raw, decCols)
		if ln.name == "go-lib" {
			equivLibraryJSON(results[ln.name])
		}
		var dup string
		if columns[ln.name], dup = equivColumnOrder(raw); dup != "" {
			t.Errorf("lane %q: a record carries the key %q twice — invisible to a JSON reader, so no other oracle sees it", ln.name, dup)
		}
	}

	ref, ok := results["exec"]
	if !ok {
		t.Fatal("exec lane is the reference oracle and must not be skipped")
	}

	// Column ORDER is part of the result too (since 2026-09-23: the record
	// lane's writers and readers keep it, `include` names it, so a
	// pipeline's columns come out the same in every lane). Compared as the
	// positional union of each lane's JSONL key order against exec's.
	if !c.ColumnsUnordered {
		for name, cols := range columns {
			if name == "exec" || len(cols) == 0 || len(columns["exec"]) == 0 {
				continue
			}
			// Over the columns both lanes have: a column one lane never
			// emits (every value absent in exec, NULL in SQL) is a
			// presence difference the value comparison judges, not an
			// order difference.
			a, b := equivCommon(columns["exec"], cols), equivCommon(cols, columns["exec"])
			if !slices.Equal(a, b) {
				t.Errorf("lane %q column order differs from exec:\n  exec: %v\n  %s: %v", name, columns["exec"], name, cols)
			}
		}
	}

	// Ground truth: exec must match the implementation-independent
	// golden when supplied (catches "all lanes agree but all wrong").
	if c.Golden != nil {
		if wantC, gotC := equivCanon(c.Golden, c.Ordered), equivCanon(ref, c.Ordered); !slices.Equal(gotC, wantC) {
			t.Errorf("exec lane disagrees with golden:\n  golden: %s\n  exec:   %s",
				strings.Join(wantC, " "), strings.Join(gotC, " "))
		}
	}

	// DuckDB's -json prints a BOOLEAN as the STRING "true"/"false" (1.5.0).
	// In a column where exec has booleans, that is a spelling, not a value.
	// Per column, so a text column that happens to say "true" stays text.
	boolCols := map[string]bool{}
	numCols := map[string]bool{} // columns exec holds as numbers: where a quoted HUGEINT is a number, not text
	for _, r := range ref {
		for k, v := range r {
			switch v.(type) {
			case bool:
				boolCols[k] = true
			case json.Number, float64:
				numCols[k] = true
			}
		}
	}
	for name, rows := range results {
		if !equivSQLLanes[name] {
			continue
		}
		for _, r := range rows {
			for k, v := range r {
				if s, isStr := v.(string); isStr && boolCols[k] && (s == "true" || s == "false") {
					r[k] = s == "true"
				}
				// duckdb -json renders HUGEINT (e.g. SUM over BIGINT) as a
				// JSON string. In a column exec holds as a number that is a
				// spelling, so it becomes the exact digits (as equivParse
				// keeps every lane's); in a text column (a string(fib)) the
				// digits ARE the value and stay text.
				if s, isStr := v.(string); isStr && numCols[k] && canonicalIntRe.MatchString(s) {
					r[k] = json.Number(s)
				}
				// duckdb -json quotes a DECIMAL too ("0.30"): in a declared
				// decimal column, the exact digits (DFC155 E).
				if s, isStr := v.(string); isStr && decCols[k] {
					r[k] = equivDecimalNumber(s)
				}
			}
		}
	}

	// Every lane must match the reference.
	refC := equivCanon(ref, c.Ordered)
	for _, ln := range lanes {
		got, ok := results[ln.name]
		if !ok || ln.name == "exec" {
			continue
		}
		if gotC := equivCanon(got, c.Ordered); !slices.Equal(gotC, refC) {
			t.Errorf("lane %q disagrees with exec (%s):\n  exec: %s\n  %s: %s",
				ln.name, orderedLabel(c.Ordered),
				strings.Join(refC, " "), ln.name, strings.Join(gotC, " "))
		}
	}
}

// TestFlagExprMetamorphic is convergence Phase A
// (doc/research/flag-expr-convergence.md): for every flag operator, the flag
// form and its expression equivalent must produce IDENTICAL output — in every
// lane. `FIELD OP VALUE` is lowered independently in five places (exec
// applyOperator, record generateCondition, update's generateConditionCode,
// typed typedWhereCondition, SQL translateWhere) while the expression form
// goes through the transpiler; this gate pins the two surfaces to one
// semantics before any lowering is converged.
//
// Mechanics: each pipeline must be internally lane-consistent
// (runEquivCase), and the two exec outputs must agree (the metamorphic
// assertion) — together that pins all lanes of both pipelines to each other.
func TestFlagExprMetamorphic(t *testing.T) {
	if testing.Short() {
		t.Skip("equivalence tests are slow (each lane compiles + runs)")
	}
	bin := corpusBin(t)
	data := corpusData(t)

	pairs := []struct {
		name     string
		flag     string            // stage in flag syntax
		expr     string            // the same stage in expression syntax
		skipFlag map[string]string // lanes the FLAG form cannot run (known capability gaps)
	}{
		{name: "eq_int", flag: `where -if pop eq 20`, expr: `where -if-expr 'pop == 20'`},
		{name: "eq_string", flag: `where -if city eq Oslo`, expr: `where -if-expr 'city == "Oslo"'`},
		{name: "ne_string", flag: `where -if city ne Oslo`, expr: `where -if-expr 'city != "Oslo"'`},
		{name: "gt_int", flag: `where -if pop gt 15`, expr: `where -if-expr 'pop > 15'`},
		{name: "ge_int", flag: `where -if pop ge 14`, expr: `where -if-expr 'pop >= 14'`},
		{name: "lt_int", flag: `where -if pop lt 10`, expr: `where -if-expr 'pop < 10'`},
		{name: "le_int", flag: `where -if pop le 10`, expr: `where -if-expr 'pop <= 10'`},
		{
			// Lexicographic string ordering — exec's compareGreater does it;
			// every codegen backend must agree.
			name: "gt_string", flag: `where -if city gt Lima`, expr: `where -if-expr 'city > "Lima"'`,
		},
		{name: "contains", flag: `where -if city contains an`, expr: `where -if-expr 'city contains "an"'`},
		{name: "startswith", flag: `where -if city startswith L`, expr: `where -if-expr 'city startsWith "L"'`},
		{name: "endswith", flag: `where -if city endswith o`, expr: `where -if-expr 'city endsWith "o"'`},
		{
			// Phase B unlock (C.7): `-if … regex` was a Tier-3 error in typed
			// codegen; the shared lowering gives it the hoisted-pattern
			// emission the expression form always had — all lanes run.
			name: "regex", flag: `where -if city regex ^[A-M]`, expr: `where -if-expr 'city matches "^[A-M]"'`,
		},
		{name: "negated_if", flag: `where +if pop gt 15`, expr: `where +if-expr 'pop > 15'`},
		{name: "negated_string_op", flag: `where +if city contains an`, expr: `where +if-expr 'city contains "an"'`},
		{name: "and_conditions", flag: `where -if pop gt 5 -if city ne Oslo`, expr: `where -if-expr 'pop > 5 && city != "Oslo"'`},
		{name: "or_clauses", flag: `where -if pop gt 25 + -if city eq Lima`, expr: `where -if-expr 'pop > 25 || city == "Lima"'`},
		// Update pairs -set an EXISTING field: a conditional -set on a NEW
		// field has no SQL translation (loud by design), which would knock
		// out the duckdb lane for both forms.
		// -not negates a whole clause; -invert/-v negates the whole where.
		{name: "not_clause", flag: `where -not -if pop gt 15 -if city eq Oslo`, expr: `where -if-expr '!(pop > 15 && city == "Oslo")'`},
		{name: "not_clause_or", flag: `where -not -if pop gt 15 -if city eq Oslo + -if city eq Lima`, expr: `where -if-expr '!(pop > 15 && city == "Oslo") || city == "Lima"'`},
		{name: "invert_or", flag: `where -invert -if pop gt 25 + -if city eq Lima`, expr: `where -if-expr '!(pop > 25 || city == "Lima")'`},
		{name: "invert_short", flag: `where -invert -if pop gt 25`, expr: `where -if-expr '!(pop > 25)'`},
		{name: "invert_with_not", flag: `where -invert -not -if pop gt 15 -if city eq Oslo`, expr: `where -if-expr 'pop > 15 && city == "Oslo"'`},
		{name: "update_if", flag: `update -if pop gt 15 -set city big`, expr: `update -if-expr 'pop > 15' -set city big`},
		{name: "update_negated", flag: `update +if pop gt 15 -set city small`, expr: `update +if-expr 'pop > 15' -set city small`},
		{name: "update_not_clause", flag: `update -not -if pop gt 15 -if city eq Oslo -set city other`, expr: `update -if-expr '!(pop > 15 && city == "Oslo")' -set city other`},
		{
			// String ordering through update's OWN condition emission
			// (generateConditionCode had the same unconditional-numeric bug
			// as where's — worse: float64(0) > "Lima" didn't compile).
			name: "update_string_gt", flag: `update -if city gt Lima -set pop 0`, expr: `update -if-expr 'city > "Lima"' -set pop 0`,
		},
	}

	for _, p := range pairs {
		p := p
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			pipeFlag := bin + " from csv " + data + "/shuffled.csv | " + bin + " " + p.flag
			pipeExpr := bin + " from csv " + data + "/shuffled.csv | " + bin + " " + p.expr

			// Each pipeline internally lane-consistent.
			runEquivCase(t, bin, pipeFlag, EquivCase{Name: p.name + "_flag", Skip: p.skipFlag})
			runEquivCase(t, bin, pipeExpr, EquivCase{Name: p.name + "_expr"})

			// The metamorphic assertion: exec(flag) == exec(expr).
			flagOut := equivCanon(equivParse(t, "exec-flag",
				equivShell(t, "exec-flag", pipeFlag+" | "+bin+" to jsonl")), false)
			exprOut := equivCanon(equivParse(t, "exec-expr",
				equivShell(t, "exec-expr", pipeExpr+" | "+bin+" to jsonl")), false)
			if !slices.Equal(flagOut, exprOut) {
				t.Errorf("flag form and expression form disagree in exec:\n  %s → %s\n  %s → %s",
					p.flag, strings.Join(flagOut, " "),
					p.expr, strings.Join(exprOut, " "))
			}
		})
	}
}

// TestPipelinePermutations enumerates every ordered PAIR of a small stage set
// and runs each 2-stage pipeline through all lanes. Rationale: each v4.56
// stage-order bug (limit|group-by flattened wrong, update|group-by invalid,
// projection pairs colliding) was a two-stage ORDERING that no hand-written
// case exercised — orderings are cheap to enumerate mechanically, so
// enumerate them all instead of waiting for a user to hit each shape.
//
// Every pipeline is prefixed with `sort id` so "first N" semantics are
// deterministic in every lane (including the DuckDB one).
func TestPipelinePermutations(t *testing.T) {
	if testing.Short() {
		t.Skip("permutation equivalence tests are slow (each lane compiles + runs)")
	}
	bin := corpusBin(t)
	data := corpusData(t)
	repl := strings.NewReplacer("{{.bin}}", bin, "{{.data}}", data)

	stages := permStages()
	for i, a := range stages {
		for j, b := range stages {
			if i == j || permOrderHazard([]string{a.key, b.key}) {
				continue
			}
			c := EquivCase{
				Name: "perm_" + a.key + "_then_" + b.key,
				Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort id | ` +
					a.cmd + ` | ` + b.cmd,
				Ordered: false,
			}
			t.Run(c.Name, func(t *testing.T) {
				t.Parallel()
				runEquivCase(t, bin, repl.Replace(c.Pipeline), c)
			})
		}
	}
}

// permStages is the stage set shared by the pair and triple permutation
// gates. Every stage references only `pop` — the one field every other
// stage's output retains (group-by pop -count drops city).
func permStages() []struct{ key, cmd string } {
	return []struct{ key, cmd string }{
		{"where", `{{.bin}} where -if pop gt 5`},
		// Typed lanes run this NATIVE as of expr-transpiler Phase 1.
		{"whereexpr", `{{.bin}} where -if-expr 'pop > 5 && pop != 9'`},
		{"sort", `{{.bin}} sort pop -desc`},
		{"limit", `{{.bin}} limit 5`},
		{"group", `{{.bin}} group-by pop -count cnt`},
		{"distinct", `{{.bin}} distinct`},
		// top SORTS its output, so it stays deterministic even downstream
		// of group-by's unspecified emission order.
		{"top", `{{.bin}} top 3 -field pop`},
		// update with a -set-expr derived UNIQUELY from pop: no ties for a
		// downstream sort/limit/top, and it puts the expr transpiler's
		// assignment path (native in typed lanes, advisory-native or VM in
		// record) into every combination.
		{"update", `{{.bin}} update -set-expr popx 'pop * 2 + 1'`},
	}
}

// permOrderHazard reports whether a stage sequence is INHERENTLY
// nondeterministic — not a translation bug, so the lanes have nothing to
// agree on. The one hazard: group-by's emission order is unspecified, so a
// positional `limit` downstream of `group` is "first N of an unspecified
// order" — unless an order-restoring stage (sort, or top, which sorts by
// value) intervenes. Every other stage is either order-insensitive under
// the multiset comparison or selects by VALUE rather than position.
func permOrderHazard(keys []string) bool {
	unordered := false
	for _, k := range keys {
		switch k {
		case "group":
			unordered = true
		case "sort", "top":
			unordered = false
		case "limit":
			if unordered {
				return true
			}
		}
	}
	return false
}

// TestPermOrderHazard pins the exclusion rule — excluding too much would
// silently shrink coverage; too little makes the gate flaky.
func TestPermOrderHazard(t *testing.T) {
	cases := []struct {
		seq  []string
		want bool
	}{
		{[]string{"group", "limit"}, true},
		{[]string{"limit", "group"}, false},
		{[]string{"group", "where", "limit"}, true},  // where preserves the unspecified order
		{[]string{"group", "sort", "limit"}, false},  // sort restores order
		{[]string{"group", "top", "limit"}, false},   // top sorts by value
		{[]string{"group", "update", "limit"}, true}, // update preserves order
		{[]string{"where", "group", "distinct"}, false},
		{[]string{"sort", "group", "limit"}, true}, // sort BEFORE group doesn't help
	}
	for _, c := range cases {
		if got := permOrderHazard(c.seq); got != c.want {
			t.Errorf("permOrderHazard(%v) = %v, want %v", c.seq, got, c.want)
		}
	}
}

// TestPipelinePermutationTriples is the opt-in SLOW gate: every ordered
// TRIPLE of the permutation stage set (8·7·6 = 336 pipelines minus order
// hazards), each through every lane. Wall-clock is several minutes even
// parallelized, so it runs only with SSQL_PERM_TRIPLES=1 — intended for
// pre-release checklists and after codegen-touching changes, not every
// test invocation. Rationale: each historical stage-ordering bug was found
// exactly when this family was widened; triples cover wrap-of-wrap
// interactions pairs cannot.
func TestPipelinePermutationTriples(t *testing.T) {
	if testing.Short() {
		t.Skip("permutation triples are slow")
	}
	if os.Getenv("SSQL_PERM_TRIPLES") == "" {
		t.Skip("set SSQL_PERM_TRIPLES=1 to run the 3-stage permutation gate (several minutes)")
	}
	bin := corpusBin(t)
	data := corpusData(t)
	repl := strings.NewReplacer("{{.bin}}", bin, "{{.data}}", data)

	stages := permStages()
	for i, a := range stages {
		for j, b := range stages {
			for k, c := range stages {
				if i == j || j == k || i == k {
					continue
				}
				if permOrderHazard([]string{a.key, b.key, c.key}) {
					continue
				}
				ec := EquivCase{
					Name: "perm3_" + a.key + "_" + b.key + "_" + c.key,
					Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort id | ` +
						a.cmd + ` | ` + b.cmd + ` | ` + c.cmd,
					Ordered: false,
				}
				t.Run(ec.Name, func(t *testing.T) {
					t.Parallel()
					runEquivCase(t, bin, repl.Replace(ec.Pipeline), ec)
				})
			}
		}
	}
}

func orderedLabel(ordered bool) string {
	if ordered {
		return "ordered"
	}
	return "as multiset"
}

// pathSQLSkip: the SQL lanes have no translation for a dotted path in a
// field position yet (DFC144 L2); the Go lanes resolve it through
// ssql.Get (typed falls back to record mode).
var pathSQLSkip = map[string]string{
	"duckdb":     "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
	"datafusion": "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
	"postgres":   "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
}

var equivCases = []EquivCase{
	// DFC144 Level 0: a nested value is one representation (JSONString)
	// in every lane and survives every hop as the same JSON.
	{
		Name:     "nested_passthrough",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if id gt 1`,
		Skip: map[string]string{
			"datafusion": "DataFusion's JSON reader has no struct form for a nested object (DFC144 L0)",
			"postgres":   "the Postgres prologue copies CSV text; nested values have no copy form (DFC144 L0)",
		},
	},
	{
		// ColumnsUnordered: the array-file reader sorts top-level keys
		// (TODO "JSON input column order"); DuckDB keeps the source order.
		Name:             "nested_array_file_passthrough",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"datafusion": "DataFusion refuses a JSON array file",
			"postgres":   "the Postgres prologue copies CSV text; nested values have no copy form (DFC144 L0)",
		},
	},
	{
		// A NEW column from a path on a JSON ARRAY file: the SQL translator
		// must know the file's columns (openJSONSource) or it emits
		// `* REPLACE (… AS city)` for a column that does not exist — it
		// read array files as JSON Lines and knew none until 2026-10-08.
		Name:             "nested_array_file_new_path_column",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} update -set-expr city 'addr.city' | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"datafusion": "DataFusion refuses a JSON array file",
			"postgres":   "the Postgres prologue copies CSV text; nested values have no copy form (DFC144 L0)",
		},
	},
	// The same nested operations over the JSON ARRAY file (typed form via
	// typed.ReadJSON since 2026-10-09). The array fixture carries the
	// same rows as nested.jsonl with the keys in a different order, so a
	// lane that confuses the two shapes diverges here.
	{
		Name:             "explode_tags_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} explode tags | {{.bin}} include id tags`,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"datafusion": "DataFusion refuses a JSON array file",
			"postgres":   "the Postgres prologue copies CSV text; nested values have no copy form (DFC144 L0)",
		},
	},
	{
		Name:             "flatten_addr_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} flatten addr | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"duckdb":     "flatten has no SQL translation (keys are data; DFC144 L2)",
			"datafusion": "flatten has no SQL translation (keys are data; DFC144 L2)",
			"postgres":   "flatten has no SQL translation (keys are data; DFC144 L2)",
		},
	},
	{
		Name:     "path_in_groupby_array_file",
		Pipeline: `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} group-by addr.city -count n | {{.bin}} sort addr.city`,
		Ordered:  true,
		Skip: map[string]string{
			"duckdb":     "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"datafusion": "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"postgres":   "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
		},
	},
	{
		Name: "join_on_path_key_array_file",
		// The right side stays typed end to end: a record-only stage inside
		// a process substitution gets no typed→record boundary yet (TODO).
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} join <({{.bin}} from json {{.data}}/nested_array.json | {{.bin}} include name | {{.bin}} rename -as name who | {{.bin}} update -set-expr city 'who == "Alice" ? "NYC" : (who == "Bob" ? "SF" : "none")') -on addr.city city | {{.bin}} include id who | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		// A record-only stage (flatten) INSIDE the process substitution:
		// the typed lane compiled the body's typed Stream straight into
		// the record stage, and typed the function after an earlier typed
		// stage, until 2026-10-09 (the keys here are plain fields).
		Name:             "join_procsub_record_tail_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} join <({{.bin}} from json {{.data}}/nested_array.json | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} flatten addr | {{.bin}} include name addr.city | {{.bin}} rename -as name who -as addr.city city) -on name who | {{.bin}} include id city | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"duckdb":     "flatten has no SQL translation (DFC144 L2)",
			"datafusion": "flatten has no SQL translation (DFC144 L2)",
			"postgres":   "flatten has no SQL translation (DFC144 L2)",
		},
	},
	{
		Name:             "describe_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} describe addr.zip`,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "unpivot_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} unpivot -id addr.city -value addr.zip | {{.bin}} sort value`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "include_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} include id addr.city | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "update_if_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} update -if addr.city eq NYC -set hit 1 | {{.bin}} include id hit | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "top_by_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} top 2 -field addr.zip | {{.bin}} include id | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "window_lag_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} window -order id -lag addr.zip 1 prev | {{.bin}} include id prev | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "extract_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} extract -field addr.zip -re '(?P<z3>[0-9]{3})' -skip | {{.bin}} include id z3 | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "where_if_field_path_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} where -if-field addr.city ne name | {{.bin}} include id | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip:             pathSQLSkip,
	},
	{
		Name:             "groupby_expr_over_lists_array_file",
		Pipeline:         `{{.bin}} from json {{.data}}/nested_array.json | {{.bin}} group-by -expr 'len(name)' n -expr 'sort(uniq(flatten(tags)))' all_tags -expr 'len(flatten(scores))' nscores -expr 'sum(sum(scores))' total -expr 'max(len(tags))' widest -expr 'len(filter(scores, sum(#) > 10))' big`,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"duckdb":     "group-by -expr over nested values has no SQL translation (DFC144 L1)",
			"datafusion": "group-by -expr over nested values has no SQL translation (DFC144 L1)",
			"postgres":   "group-by -expr over nested values has no SQL translation (DFC144 L1)",
		},
	},
	// DFC144 Level 1: expressions see nested values as lists and maps, in
	// every lane; a non-scalar result is a json value.
	{
		Name:     "expr_len_and_index_list",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if-expr 'len(tags) > 0 and len(scores) > 0' | {{.bin}} update -set-expr n 'len(tags)' -set-expr first 'tags[0]' -set-expr top 'sort(scores)[-1]'`,
		Skip: map[string]string{
			"datafusion": "member access on a nested value is DuckDB-only in SQL (DFC144 L1)",
			"postgres":   "member access on a nested value is DuckDB-only in SQL (DFC144 L1)",
		},
	},
	{
		Name:     "expr_member_object",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} update -set-expr city 'addr.city'`,
		Skip: map[string]string{
			"datafusion": "member access on a nested value is DuckDB-only in SQL (DFC144 L1)",
			"postgres":   "member access on a nested value is DuckDB-only in SQL (DFC144 L1)",
		},
	},
	{
		Name:     "expr_in_list_filter",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if-expr '"go" in tags'`,
		Skip: map[string]string{
			"datafusion": "`in` over a list field is DuckDB-only in SQL (DFC144 L1)",
			"postgres":   "`in` over a list field is DuckDB-only in SQL (DFC144 L1)",
		},
	},
	{
		// split's []string becomes a json list, which the next stage can
		// open again (len) — the two-hop test DFC052 had no answer for.
		Name:     "set_expr_split_to_json_then_len",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr parts 'split(name, "a")' | {{.bin}} update -set-expr n 'len(parts)' | {{.bin}} include name parts n`,
		Skip: map[string]string{
			"duckdb":     "split to a list then len has no SQL translation yet (DFC144 L1)",
			"datafusion": "split to a list then len has no SQL translation yet (DFC144 L1)",
			"postgres":   "split to a list then len has no SQL translation yet (DFC144 L1)",
		},
	},
	{
		Name:     "groupby_expr_over_lists",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} group-by -expr 'len(name)' n -expr 'sort(uniq(flatten(tags)))' all_tags`,
		Skip: map[string]string{
			"duckdb":     "group-by -expr over nested values has no SQL translation (DFC144 L1)",
			"datafusion": "group-by -expr over nested values has no SQL translation (DFC144 L1)",
			"postgres":   "group-by -expr over nested values has no SQL translation (DFC144 L1)",
		},
	},
	// DFC144 Level 2: explode, flatten, dotted paths as field names.
	{
		Name:     "explode_tags",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} explode tags | {{.bin}} include id tags`,
		Skip: map[string]string{
			"datafusion": "UNNEST over a nested list is DuckDB-only in SQL (DFC144 L2)",
			"postgres":   "UNNEST over a nested list is DuckDB-only in SQL (DFC144 L2)",
		},
	},
	{
		Name:     "explode_then_groupby",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} explode tags | {{.bin}} group-by tags -count n | {{.bin}} sort tags`,
		Ordered:  true,
		Skip: map[string]string{
			"datafusion": "UNNEST over a nested list is DuckDB-only in SQL (DFC144 L2)",
			"postgres":   "UNNEST over a nested list is DuckDB-only in SQL (DFC144 L2)",
		},
	},
	{
		Name:     "explode_keep_empty",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} explode tags -keep-empty | {{.bin}} include id tags`,
		Skip: map[string]string{
			"duckdb":     "explode -keep-empty has no SQL translation (DFC144 L2)",
			"datafusion": "explode -keep-empty has no SQL translation (DFC144 L2)",
			"postgres":   "explode -keep-empty has no SQL translation (DFC144 L2)",
		},
	},
	{
		Name:             "flatten_addr",
		Pipeline:         `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} flatten addr`,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"duckdb":     "flatten has no SQL translation (keys are data; DFC144 L2)",
			"datafusion": "flatten has no SQL translation (keys are data; DFC144 L2)",
			"postgres":   "flatten has no SQL translation (keys are data; DFC144 L2)",
		},
	},
	{
		Name:     "path_in_where",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if addr.city eq NYC`,
		Skip: map[string]string{
			"duckdb":     "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"datafusion": "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"postgres":   "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
		},
	},
	{
		Name:     "path_in_sort_and_include",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} sort addr.zip | {{.bin}} include id addr.city tags.0`,
		Ordered:  true,
		Skip: map[string]string{
			"duckdb":     "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"datafusion": "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"postgres":   "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
		},
	},
	{
		Name:     "path_in_groupby",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nested.jsonl | {{.bin}} where -if-expr 'addr != nil' | {{.bin}} group-by addr.city -count n | {{.bin}} sort addr.city`,
		Ordered:  true,
		Skip: map[string]string{
			"duckdb":     "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"datafusion": "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
			"postgres":   "a dotted path as a field name has no SQL translation yet (DFC144 L2)",
		},
	},
	{
		// A literal field named "a.b" beside a json field "a" with key b:
		// the literal wins everywhere.
		Name:     "path_literal_dot_wins",
		Pipeline: `{{.bin}} from csv {{.data}}/dotted.csv | {{.bin}} where -if a.b eq lit2 | {{.bin}} include n a.b`,
		Skip: map[string]string{
			"go-typed":    "a CSV cell holding JSON is a string in the typed lane; the path test is record-mode (DFC144 L2)",
			"go-parallel": "a CSV cell holding JSON is a string in the typed lane; the path test is record-mode (DFC144 L2)",
			"go-lib":      "a CSV cell holding JSON is a string in the typed lane; the path test is record-mode (DFC144 L2)",
		},
	},
	{
		Name:     "collect_is_json_on_the_wire",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -collect name names | {{.bin}} sort dept`,
		Ordered:  true,
		Skip: map[string]string{
			"duckdb":     "LIST() element order is undefined across engines",
			"datafusion": "array_agg element order is undefined across engines",
			"postgres":   "array_agg element order is undefined across engines",
		},
	},
	{
		// -columns on a CSV source (2026-10-28, DFC158 §4): the named
		// columns in the order named, in every lane — exec and record
		// Project, the typed struct holds only these (the scanner decodes
		// only these), the SQL lanes SELECT the list, the Rust lowering
		// select_columns. A non-file order, so a lane that kept the
		// header's would diverge.
		Name:     "csv_list_columns",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv -columns salary -columns name | {{.bin}} where -if salary gt 80000 | {{.bin}} sort name`,
		Ordered:  true,
		Golden:   []map[string]any{{"salary": 95000, "name": "Alice"}, {"salary": 105000, "name": "Carol"}, {"salary": 88000, "name": "Eve"}, {"salary": 82000, "name": "Frank"}},
	},
	{
		// Pruned source, then sort, include and limit: the ORDER BY must
		// stay at the top level of one SELECT. The first cut put the
		// source's -columns in the layer's select list, so include wrapped
		// the layer and the ORDER BY sat inside a subquery — DuckDB kept
		// that order by accident and DataFusion returned the file's first
		// three rows (make lanes, 2026-10-28).
		Name:     "csv_prune_sort_include_limit",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort -desc pop | {{.bin}} include city pop | {{.bin}} limit 3`,
		Ordered:  true,
		Golden:   []map[string]any{{"city": "Tokyo", "pop": 37}, {"city": "Oslo", "pop": 31}, {"city": "Delhi", "pop": 29}},
	},
	{
		// The optimiser's csv-column-pruning: the optimised lanes read
		// `from csv … -columns dept -columns salary`, exec reads every
		// column; the answer is the same.
		Name:     "csv_prune_group_by",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -sum salary total | {{.bin}} sort dept`,
		Ordered:  true,
		Golden:   []map[string]any{{"dept": "Engineering", "total": 288000}, {"dept": "Marketing", "total": 150000}, {"dept": "Sales", "total": 147000}},
	},
	{
		// DFC110: a SEEDED sample must select the identical row set in
		// every Go lane — selection is a pure function of (seed, row
		// index) via the spec-stable RNG in the ssql package. The
		// duckdb lane is skipped by design: DuckDB's RNG cannot
		// reproduce ssql's seeded selection (generate sql refuses
		// -seed loudly); an unseeded statistical translation is
		// covered by TestTranslateSampleSQL.
		Name: "sample_seeded",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} sample 7 -seed 42 | {{.bin}} sort city`,
		Ordered: true,
		Skip:    map[string]string{"duckdb": "seeded sampling has no cross-engine deterministic equivalent (DFC110)"},
	},
	{
		// bare `sample` = pass-through dial (the bare-limit convention):
		// the stage must vanish identically everywhere, duckdb included.
		Name: "sample_bare_passthrough",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} sample | {{.bin}} sort city`,
		Ordered: true,
	},
	{
		// `sample 0` keeps no rows in every lane (USING SAMPLE 0 ROWS in
		// SQL); until v4.92.0 it was the pass-through dial.
		Name: "sample_zero_is_empty",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} sample 0 | {{.bin}} sort city`,
		Ordered: true,
		Golden:  []map[string]any{},
	},
	{
		// from -sample (byte-offset, DFC110 amendment): seeded selection
		// must be byte-identical across the Go lanes — exec and codegen
		// share ssql.SampleCSVFile. duckdb: seeded refusal by design.
		Name: "from_sample_seeded",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv -sample 5 -sample-seed 7 | ` +
			`{{.bin}} sort city`,
		Ordered: true,
		Skip:    map[string]string{"duckdb": "seeded sampling has no cross-engine deterministic equivalent (DFC110)"},
	},
	{
		// Agg-less group-by (DISTINCT semantics) — the parallel lane
		// now runs typed.DistinctParallel instead of Serial()+Distinct
		// (6.7s → 1.5s on 14.6M parquet rows); the distinct SET must be
		// identical in every lane.
		Name:     "groupby_no_aggs_distinct",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by pop | {{.bin}} sort pop`,
		Ordered:  true,
	},
	{
		// resample (DFC121): every Go lane calls the ONE
		// ssql.ResampleRecords (typed shims records at the barrier),
		// so agreement is by construction — this gate proves it STAYS
		// that way. pop stands in as epoch seconds; the fixture has
		// duplicate pops, exercising the order-independent dup rule.
		Name: "resample_previous",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} resample -time pop -every 5s -value id`,
		Ordered: true,
	},
	{
		Name: "resample_linear",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} resample -time pop -every 5s -value id -fill linear -time-unit s`,
		Ordered: true,
	},
	{
		// resample over a `time` column (DFC128 D1, second unit): time in,
		// time out, on the same epoch grid as the numeric and string
		// families. The golden is what the STRING-date form of the same
		// pipeline produced before the column could be a time.
		Name: "resample_time_previous",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} cast -type date time | ` +
			`{{.bin}} resample -time date -every 336h -value amount`,
		Ordered: true,
		Golden: []map[string]any{
			{"date": "2026-01-01T00:00:00Z", "amount": 100}, {"date": "2026-01-15T00:00:00Z", "amount": 100},
			{"date": "2026-01-29T00:00:00Z", "amount": 200}, {"date": "2026-02-12T00:00:00Z", "amount": 400},
			{"date": "2026-02-26T00:00:00Z", "amount": 400},
		},
	},
	{
		Name: "resample_time_next",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} cast -type date time | ` +
			`{{.bin}} resample -time date -every 336h -value amount -fill next`,
		Ordered: true,
	},
	{
		// Columns named like ssql's calendar functions (year, month, day:
		// a hive layout's keys) are the field when bare and the function
		// when called, in every lane. Until 2026-10-14 the VM compiled a
		// bare `month` to the function ("mismatched types func(interface
		// {}) int64 and string"); the shadowing rule covered expr-lang's
		// builtins (date, len, …) only. Golden by hand.
		Name: "fields_named_like_time_functions",
		Pipeline: `{{.bin}} from csv {{.data}}/calendar_named.csv | {{.bin}} where -if-expr 'month == 2 && day > 1' | ` +
			`{{.bin}} update -set-expr next 'year + 1' -set-expr mm 'month(date("2026-03-15")) + month' | {{.bin}} sort id`,
		Ordered: true,
		Golden: []map[string]any{
			{"id": 3, "year": 2026, "month": 2, "day": 2, "amount": 300, "next": 2027, "mm": 5},
			{"id": 4, "year": 2025, "month": 2, "day": 10, "amount": 400, "next": 2026, "mm": 5},
			{"id": 5, "year": 2025, "month": 2, "day": 28, "amount": 500, "next": 2026, "mm": 5},
		},
	},
	{
		Name: "resample_time_linear",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} cast -type date time | ` +
			`{{.bin}} resample -time date -every 168h -value amount -fill linear`,
		Ordered: true,
	},
	{
		// Dead-sort elimination (DFC123 §7): the generate-ssql lane
		// optimises the first sort away; every lane must still produce
		// the identical ordered output (ids are unique → the second
		// sort is a total order, so removal is exact).
		Name: "dead_sort_across_where",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} sort -desc pop | {{.bin}} where -if id gt 2 | {{.bin}} sort id`,
		Ordered: true,
	},
	{
		// The LIVENESS pin — the miscompile shape. limit consumes the
		// first sort's order (it selects WHICH three rows), so the
		// optimiser must keep it; if the rule ever fires here, the
		// generate-ssql lane selects different rows and this case
		// fails. (Optimises to `top 3 -field pop | sort id` — same
		// selection, pops are unique.)
		Name: "live_sort_limit_sort_desc",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} sort -desc pop | {{.bin}} limit 3 | {{.bin}} sort id`,
		Ordered: true,
	},
	{
		// Same liveness shape, ASCENDING — this variant is the one
		// that actually reaches ruleSortElimination's classification:
		// the desc case above is rewritten to `top` by
		// ruleSortLimitToTop before the dead-sort rule runs, so it
		// pins rule COMPOSITION but not the limit-consumes-order
		// fact. (Found by sabotage: adding limit to orderReset passed
		// the desc case and fails this one.)
		Name: "live_sort_limit_sort_asc",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | ` +
			`{{.bin}} sort pop | {{.bin}} limit 3 | {{.bin}} sort id`,
		Ordered: true,
	},
	{
		// limit -last (DFC122 Tier 1, kept under the SQL verb): the last
		// N in arrival order. SQL has no arrival order → the duckdb lane
		// refuses loudly (Skip records the contract); every Go lane must
		// agree byte-for-byte.
		Name:     "limit_last_unsorted",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} limit -last 3`,
		Ordered:  true,
		Skip:     map[string]string{"duckdb": "limit -last without a preceding sort has no SQL translation (arrival order undefined) — refuses loudly by design"},
	},
	{
		// With a sort in front, SQL translates: take N under the
		// REVERSED order, restore the original order outside. All
		// lanes incl. duckdb.
		Name:     "limit_last_sorted",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort pop | {{.bin}} limit -last 3`,
		Ordered:  true,
	},
	{
		// The optimiser pin: `sort -desc x | limit -last N` is the N
		// SMALLEST in descending order — NOT `top N -field x`. The
		// ssql-opt lane diverges if sort-limit-to-top ever fires on
		// -last; the duckdb lane pins the ASC/DESC reversal.
		Name:     "limit_last_desc_is_not_top",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort -desc pop | {{.bin}} limit -last 3`,
		Ordered:  true,
	},
	{
		// describe (DFC122 Tier 1): one row per field, exact stats,
		// numeric stats absent on string fields. Every lane incl. the
		// DuckDB translation (type names mapped to ssql's vocabulary,
		// median = quantile_cont). Ordered: rows follow field order.
		Name:     "describe_all",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} describe`,
		Ordered:  true,
	},
	{
		Name:     "describe_fields_after_where",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 8 | {{.bin}} describe pop city`,
		Ordered:  true,
	},
	{
		// unpivot (DFC122 Tier 1): wide→long, homogeneous int value
		// columns so every lane incl. DuckDB's native UNPIVOT agrees.
		// Unordered: row-local expansion, parallel lanes reorder.
		Name:     "unpivot_ints",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} unpivot -id city -value id -value pop -col k -val v`,
		Ordered:  false,
	},
	{
		// Default value list (all non-id columns, sorted) + custom
		// column names, after a filter.
		Name:     "unpivot_default_values",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 20 | {{.bin}} exclude city | {{.bin}} unpivot -id id`,
		Ordered:  false,
	},
	{
		// `from jsonl` has a typed form (roadmap item 9, 2026-09-06): the
		// struct is inferred from a sample of lines and the pipeline stays
		// typed instead of falling back to record mode wholesale. Every
		// lane must agree on the same rows; the DuckDB lane reads the
		// plain file with read_json.
		Name:     "jsonl_typed_where_groupby",
		Pipeline: `{{.bin}} from jsonl {{.data}}/employees.jsonl | {{.bin}} where -if age gt 30 | {{.bin}} group-by dept -count n -sum salary total`,
		Ordered:  false,
	},
	{
		// cast is ONE conversion in every lane (ssql.CastValue). Text → int
		// truncates a fraction (2.9 → 2, -7 stays), as Go and pandas do —
		// SQL's CAST rounds, so the SQL lane truncates explicitly; booleans
		// read yes/off/1/TRUE.
		Name:     "cast_text_to_int_and_bool",
		Pipeline: `{{.bin}} from csv {{.data}}/castable.csv -type score string | {{.bin}} cast -type score int -type flag bool`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 1, "score": 10, "flag": true}, {"id": 2, "score": 2, "flag": false},
			{"id": 3, "score": -7, "flag": true}, {"id": 4, "score": 0, "flag": true},
		},
		// The from-stage -type now translates (DFC146); what remains is
		// the cast: DuckDB's BOOLEAN cast reads true/false/1/0 only, not
		// yes/off as ssql.CastValue does.
		Skip: map[string]string{"duckdb": "DuckDB's CAST AS BOOLEAN does not read yes/off (ssql's cast does)"},
	},
	{
		// DFC146: a schema sidecar beside the file types its columns in
		// every lane — exec, both codegen lanes and generate sql (DuckDB
		// read_csv types=). `when` is a time (the filter would fail on
		// text), `code` is text the sample would call a number, so a lane
		// that ignores the sidecar diverges or errors. Golden by hand.
		Name:     "sidecar_types_all_lanes",
		Pipeline: `{{.bin}} from csv {{.data}}/sidecar_sales.csv | {{.bin}} where -if-expr 'when >= since' -param since time 2026-01-06 | {{.bin}} sort -desc amount | {{.bin}} include id amount code`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 3, "amount": 30, "code": "1e3"}, {"id": 2, "amount": 20, "code": "4e0"}, {"id": 4, "amount": 5, "code": "3.0"},
		},
	},
	{
		// The same file with the sidecar switched off: the sample's types
		// (code is a number; the duckdb lane agrees because its sniffer
		// reads the same text) — pins that -no-sidecar is honoured in
		// every lane too, since a lane that still read the sidecar would
		// keep code as text.
		// A named side file is read as `from FILE` reads it, sidecar
		// included: until 2026-11-11 join, union and intersect read
		// sidecar_sales.csv without its package in every lane (code came
		// back 2.5, 4, 1000, 3), so `join FILE` and `join <(ssql from
		// FILE)` disagreed. code is text by declaration; a lane that
		// samples it gets numbers.
		Name:     "sidecar_join_side_file",
		Pipeline: `{{.bin}} from range 4 -start 1 -field id | {{.bin}} join {{.data}}/sidecar_sales.csv -using id | {{.bin}} include id code`,
		Golden: []map[string]any{
			{"id": 1, "code": "2.50"}, {"id": 2, "code": "4e0"}, {"id": 3, "code": "1e3"}, {"id": 4, "code": "3.0"},
		},
	},
	{
		// The same for union's and intersect's named files: the side rows
		// must be the rows `from csv` reads — union keeps both copies of
		// id 3's text, and intersect finds every row (a side read with
		// numbers would match none).
		Name:     "sidecar_union_side_file",
		Pipeline: `{{.bin}} from csv {{.data}}/sidecar_sales.csv | {{.bin}} union -all -file {{.data}}/sidecar_sales.csv | {{.bin}} where -if id eq 3 | {{.bin}} include id code`,
		Golden:   []map[string]any{{"id": 3, "code": "1e3"}, {"id": 3, "code": "1e3"}},
	},
	{
		Name:     "sidecar_intersect_side_file",
		Pipeline: `{{.bin}} from csv {{.data}}/sidecar_sales.csv | {{.bin}} include id code | {{.bin}} intersect -file {{.data}}/sidecar_sales.csv -using code | {{.bin}} include id code`,
		Golden: []map[string]any{
			{"id": 1, "code": "2.50"}, {"id": 2, "code": "4e0"}, {"id": 3, "code": "1e3"}, {"id": 4, "code": "3.0"},
		},
	},
	{
		Name:     "sidecar_off_all_lanes",
		Pipeline: `{{.bin}} from csv {{.data}}/sidecar_sales.csv -no-sidecar | {{.bin}} sort -desc amount | {{.bin}} include id amount code`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 3, "amount": 30, "code": 1000}, {"id": 2, "amount": 20, "code": 4}, {"id": 1, "amount": 10, "code": 2.5}, {"id": 4, "amount": 5, "code": 3},
		},
	},
	{
		// -invalid missing: a value that is not of the type (N/A, maybe)
		// becomes a field without a value — never 0 or false. Default is to
		// stop the pipeline (TestCastIsStrict); typed mode's missing is the
		// zero value (DFC124 §3).
		Name:     "cast_invalid_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/uncastable.csv | {{.bin}} cast -type score int -type flag bool -invalid missing`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 1, "score": 10, "flag": true}, {"id": 2}, {"id": 3, "score": 2, "flag": false},
		},
		Skip: map[string]string{"go-typed": "typed mode has no missing: an unconvertible value is the zero value (DFC124 §3)", "go-parallel": "typed mode has no missing: an unconvertible value is the zero value (DFC124 §3)"},
	},
	{
		// DFC133 random differential: a CSV column holding 02134 or 007 was
		// typed int and read as 2134 and 7 — the zeros gone for good. A
		// zero-padded number is an identifier: the column is text in every
		// lane, it filters and sorts as text, and DuckDB's sniffer agrees.
		Name:     "zero_padded_codes_stay_text",
		Pipeline: `{{.bin}} from csv {{.data}}/zero_padded.csv | {{.bin}} where -if zip startswith 0 | {{.bin}} sort part | {{.bin}} include id zip part`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "zip": "02134", "part": "007"}, {"id": 3, "zip": "00501", "part": "045"}},
		Skip:     map[string]string{"datafusion": "DataFusion's CSV reader infers 02134 as Int64 — the defect ssql had until DFC133; DuckDB and Postgres agree with ssql"},
	},
	{
		// A padded numeric column is a number in every lane (DuckDB trims
		// what it parses as a number too). Until 2026-10-15 the typed lane
		// inferred and decoded the RAW cell: strconv failed on "  7", the
		// field became a string, and `gt 7` compared lexically — id 3
		// alone, where every other lane gave 2, 3, 4 (TODO 153).
		Name:     "padded_numeric_cells_are_numbers",
		Pipeline: `{{.bin}} from csv {{.data}}/padded.csv | {{.bin}} where -if n gt 7 | {{.bin}} sort id | {{.bin}} include id n`,
		Skip:     map[string]string{"datafusion": "DataFusion's CSV reader keeps a padded cell as text where ssql trims it"},
		Ordered:  true,
		Golden:   []map[string]any{{"id": 2, "n": 8}, {"id": 3, "n": 9}, {"id": 4, "n": 10}},
	},
	{
		// ssql trims text cells too (" a " is "a"): the reader decision,
		// kept 2026-10-15 and documented in the codelab's cast paragraph.
		// DuckDB keeps a text cell's padding, so the SQL lane finds no row
		// and is skipped by design rather than made to trim() every column.
		Name:     "padded_text_cells_are_trimmed",
		Pipeline: `{{.bin}} from csv {{.data}}/padded.csv | {{.bin}} where -if s eq a | {{.bin}} include id s`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "s": "a"}},
		Skip:     map[string]string{"duckdb": "ssql trims every CSV cell before typing it; DuckDB keeps a text cell's padding (TODO 153, a documented reader difference)"},
	},
	{
		// `from csv -type COL time` in RECORD codegen emitted FieldTypeAuto
		// (its own copy of the type-name table lacked "time"), so the column
		// stayed a string and a time comparison matched nothing in that lane
		// only (found 2026-09-22). Golden by hand from dated.csv.
		Name:     "from_csv_type_time_all_lanes",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv -type date time | {{.bin}} where -if-expr 'date >= since' -param since time 2026-01-15 | {{.bin}} group-by -count n`,
		Ordered:  false,
	},
	// --- DFC147: calendar functions and the pipeline zone. Goldens from
	// Python's datetime/zoneinfo (an independent calendar), under the
	// harness's TZ=UTC pin unless the case says otherwise.
	// Multi-file Parquet (2026-10-11): a quoted glob, expanded by ssql
	// in exec and in the generated programs and by DuckDB in the SQL lane;
	// three files of distinct amounts, so a file dropped or read twice
	// changes every group.
	{
		Name:     "parquet_glob_groupby",
		Pipeline: `{{.bin}} from parquet '{{.data}}/pq/*.parquet' | {{.bin}} group-by region -sum amount total -count n | {{.bin}} sort region`,
		Ordered:  true,
		Golden: []map[string]any{
			{"region": "east", "total": 23.75, "n": 2},
			{"region": "north", "total": 52.5, "n": 2},
			{"region": "south", "total": 24.75, "n": 2}},
	},
	{
		// Nested and UUID columns (DFC162 §1): the readers took field
		// indices where pqarrow takes leaf indices, so every column past
		// the struct was wrong or gone (the map panicked), and the UUID
		// read as base64. A struct, list or map is its JSON (a map an
		// object, as DuckDB writes it), the UUID its canonical text; the
		// DuckDB lane reads the file itself, an independent oracle.
		Name:     "parquet_nested_uuid",
		Pipeline: `{{.bin}} from parquet {{.data}}/nested_uuid.parquet | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": 1, "s": map[string]any{"x": 10, "y": "a"}, "u": "6ba7b810-9dad-11d1-80b4-00c04fd430c8", "l": []any{1, 2}, "mp": map[string]any{"k": 1}, "m": 100},
			{"n": 2, "s": map[string]any{"x": 20, "y": "b"}, "l": []any{}, "mp": map[string]any{}, "m": 200}},
		Skip: map[string]string{
			"go-typed":    "typed cannot hold the null UUID: it reads as \"\" (DFC124 §3)",
			"go-parallel": "typed cannot hold the null UUID: it reads as \"\" (DFC124 §3)",
			"datafusion":  "DataFusion has no UUID type: a Parquet UUID reads as 16-byte binary (DFC162 §2)",
		},
	},
	{
		// The columns past the struct, projected in a non-file order, with
		// no null so the typed lanes run too.
		Name:     "parquet_past_nested_columns",
		Pipeline: `{{.bin}} from parquet {{.data}}/nested_uuid.parquet -columns m -columns mp -columns n | {{.bin}} sort m`,
		Ordered:  true,
		Golden:   []map[string]any{{"m": 100, "mp": map[string]any{"k": 1}, "n": 1}, {"m": 200, "mp": map[string]any{}, "n": 2}},
	},
	{
		// An explicit list with -columns in a non-file order: the
		// projection keeps the order given (the record reader used the
		// file's, and the SQL lane read the column names as more files).
		Name:     "parquet_list_columns",
		Pipeline: `{{.bin}} from parquet {{.data}}/pq/c.parquet {{.data}}/pq/a.parquet -columns name -columns id | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "amy", "id": 2}, {"name": "fay", "id": 4}, {"name": "cal", "id": 7}},
	},
	{
		// Bare from over a glob routes to from parquet in every lane.
		Name:     "parquet_bare_glob",
		Pipeline: `{{.bin}} from '{{.data}}/pq/*.parquet' | {{.bin}} where -if amount gt 10 | {{.bin}} include id amount | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 4, "amount": 15}, {"id": 5, "amount": 40}, {"id": 7, "amount": 12.5}, {"id": 9, "amount": 21.5}},
	},
	{
		// DFC149: a hive layout read as a derived catalog. region comes
		// from the directory, as a string, on every record; the files are
		// read in catalog (glob) order, so sort decides. The duckdb lane
		// (§4.6) reads the same files with DuckDB's own partition
		// derivation, the independent oracle for the key column; the
		// typed lanes take the catalog's record form.
		Name:     "catalog_hive_glob",
		Pipeline: `{{.bin}} from catalog -hive '{{.data}}/pqhive/region=*/data.parquet' | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "name": "jon", "amount": 11.5, "region": "south"},
			{"id": 3, "name": "gus", "amount": 2.5, "region": "north"},
			{"id": 6, "name": "hal", "amount": 9, "region": "north"},
			{"id": 8, "name": "ivy", "amount": 4, "region": "south"},
		},
	},
	{
		// A where on the derived column: the same rows in every lane,
		// whether it prunes files (the optimiser lifts it into -if) or
		// filters records (the SQL lane sees the pipeline as typed, so
		// its WHERE compares the VARCHAR key).
		Name:     "catalog_hive_where",
		Pipeline: `{{.bin}} from catalog -hive '{{.data}}/pqhive/region=*/data.parquet' | {{.bin}} where -if region eq north | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 3, "name": "gus", "amount": 2.5, "region": "north"},
			{"id": 6, "name": "hal", "amount": 9, "region": "north"},
		},
	},
	{
		// The -if form the optimiser produces: pruned at generate time,
		// so the SQL names one file; a where on a file column after it.
		Name:     "catalog_hive_if_pruned",
		Pipeline: `{{.bin}} from catalog -hive '{{.data}}/pqhive/region=*/data.parquet' -if region eq south | {{.bin}} where -if amount gt 5 | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "name": "jon", "amount": 11.5, "region": "south"}},
	},
	{
		// A catalog CSV with a metadata column of its own over the same
		// files (no -hive): the SQL lane carries the column as a literal
		// per file, after the file's columns, as the records do.
		Name:     "catalog_csv_parquet_literals",
		Pipeline: `{{.bin}} from catalog {{.data}}/pqcat.csv | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "name": "jon", "amount": 11.5, "region": "s"},
			{"id": 3, "name": "gus", "amount": 2.5, "region": "n"},
			{"id": 6, "name": "hal", "amount": 9, "region": "n"},
			{"id": 8, "name": "ivy", "amount": 4, "region": "s"},
		},
	},
	{
		// The aggregation pushdown (catalog-aggregation-pushdown): the
		// shard aggregates, the parent re-aggregates. north spans both
		// files, so the old rule — shard group-by, parent deleted — gave
		// two north rows with a src column (shipped until 2026-10-14).
		// exec does not optimise; the Go lanes and run do; DuckDB is the
		// oracle.
		Name:     "catalog_pushdown_groupby",
		Pipeline: `{{.bin}} from catalog {{.data}}/pqcat2.csv | {{.bin}} where -if amount gt 3 | {{.bin}} group-by region -count n -sum amount s -min amount lo -max amount hi | {{.bin}} sort region`,
		Ordered:  true,
		Golden: []map[string]any{
			{"region": "east", "n": 1, "s": 8.75, "lo": 8.75, "hi": 8.75},
			{"region": "north", "n": 2, "s": 52.5, "lo": 12.5, "hi": 40},
			{"region": "south", "n": 2, "s": 24.75, "lo": 3.25, "hi": 21.5},
		},
	},
	{
		// A key that is the derived column: the shard cannot group on it
		// (the old rule shipped it and the shard's empty region column
		// then clashed with the key); the parent groups on it alone.
		Name:     "catalog_hive_pushdown_groupby_key",
		Pipeline: `{{.bin}} from catalog -hive '{{.data}}/pqhive/region=*/data.parquet' | {{.bin}} where -if amount gt 3 | {{.bin}} group-by region -count n | {{.bin}} sort region`,
		Ordered:  true,
		Golden:   []map[string]any{{"region": "north", "n": 1}, {"region": "south", "n": 2}},
	},
	{
		// An aggregate with no merge form: the rule must not fire (an
		// average of per-shard averages is not the average).
		Name:     "catalog_pushdown_groupby_avg",
		Pipeline: `{{.bin}} from catalog {{.data}}/pqcat2.csv | {{.bin}} where -if amount gt 3 | {{.bin}} group-by region -avg amount a | {{.bin}} sort region`,
		Ordered:  true,
		Golden:   []map[string]any{{"region": "east", "a": 8.75}, {"region": "north", "a": 26.25}, {"region": "south", "a": 12.375}},
	},
	{
		// A limit after a window takes the window's order: exec emits the
		// partition sorted by -order, and the SQL must say ORDER BY before
		// its LIMIT (it did not until 2026-10-14; DuckDB happened to keep
		// the order). Shuffled input, so a LIMIT in file order diverges.
		Name:     "window_order_limit",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} window -order pop -desc -row-number rn | {{.bin}} limit 3`,
		Ordered:  true,
	},
	{
		// A JSON array file keeps the object's key order (id, note,
		// amount): the readers decoded it into a map until 2026-10-14 and
		// the columns came out sorted, where DuckDB's read_json keeps the
		// order (the column-order comparison is the gate).
		Name:     "json_array_column_order",
		Pipeline: `{{.bin}} from json {{.data}}/order_array.json | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "note": "y", "amount": 3}, {"id": 2, "note": "x", "amount": 2.5}},
	},
	{
		// An RFC 3339 CSV column is a STRING in every lane unless -type
		// declares it: the typed lane inferred time.Time until 2026-10-14
		// (exec and the SQL lane, whose read_csv candidates exclude
		// timestamps, kept the string), so this comparison was lexical
		// in two lanes and chronological in one — the +11:00 row is on
		// different sides of the line under the two readings.
		Name:     "csv_iso_time_stays_string",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv | {{.bin}} where -if ts gt 2026-01-05 | {{.bin}} include id ts | {{.bin}} sort id`,
		Skip:     map[string]string{"datafusion": "DataFusion's CSV reader infers an ISO-timestamp column as a timestamp where ssql keeps the text"},
		Ordered:  true,
	},
	{
		// -shard-field names the file on every record (host:path, so no
		// Golden: the path is the fixture's); it goes before the derived
		// key, in every lane.
		Name:     "catalog_hive_shard_field",
		Pipeline: `{{.bin}} from catalog -hive '{{.data}}/pqhive/region=*/data.parquet' -shard-field shard | {{.bin}} include id shard region | {{.bin}} sort id`,
		Ordered:  true,
	},
	{
		// One file under region=north/: no lane derives a region column
		// (DuckDB's hive auto-detection added one to its lane alone).
		Name:     "parquet_hive_dir_single",
		Pipeline: `{{.bin}} from parquet {{.data}}/pqhive/region=north/data.parquet | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 3, "name": "gus", "amount": 2.5}, {"id": 6, "name": "hal", "amount": 9}},
	},
	{
		// The optimiser's parquet column pruning must keep the columns
		// update reads through -set-field and -if-field (it pruned them
		// before 2026-10-20: `-columns id -columns who`, then "unknown
		// field name").
		Name:     "parquet_prune_keeps_update_reads",
		Pipeline: `{{.bin}} from parquet {{.data}}/pq/b.parquet | {{.bin}} update -set-field who name -set-field amt amount | {{.bin}} include id who amt | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "who": "dee", "amt": 8.75}, {"id": 5, "who": "bob", "amt": 40}, {"id": 9, "who": "eve", "amt": 21.5}},
	},
	{
		// Names update, rename and window create are satisfied by those
		// stages, not the file: pruning emitted `-columns tag -columns who`
		// before 2026-10-20 and the read failed.
		Name:     "parquet_prune_skips_created_names",
		Pipeline: `{{.bin}} from parquet {{.data}}/pq/b.parquet | {{.bin}} update -set tag 1 | {{.bin}} rename -as name who | {{.bin}} window -partition tag -order id -sum amount total | {{.bin}} include id who tag total | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "who": "dee", "tag": 1, "total": 8.75}, {"id": 5, "who": "bob", "tag": 1, "total": 48.75}, {"id": 9, "who": "eve", "tag": 1, "total": 70.25}},
	},
	{
		// A parquet source seeds the SQL assembly's column list from the
		// file's schema, so a new column is an added select expression,
		// not a `* REPLACE` DuckDB rejects (found 2026-10-20; the pruning
		// cases above never saw it because their include pushed -columns
		// into the from, which seeds the list too). No include here.
		Name:     "parquet_new_column_set_field",
		Pipeline: `{{.bin}} from parquet {{.data}}/pq/b.parquet | {{.bin}} update -set-field who name | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "name": "dee", "region": "east", "amount": 8.75, "who": "dee"},
			{"id": 5, "name": "bob", "region": "north", "amount": 40, "who": "bob"},
			{"id": 9, "name": "eve", "region": "south", "amount": 21.5, "who": "eve"},
		},
	},
	{
		// A conditional set of a NEW column leaves it absent on the rows
		// the condition misses; SQL columns are rectangular, so generate
		// sql refuses by design — it used to emit the REPLACE instead when
		// the source was parquet (unknown schema).
		Name:     "parquet_conditional_new_column_refused",
		Pipeline: `{{.bin}} from parquet {{.data}}/pq/b.parquet | {{.bin}} update -if region eq north -set-field who name | {{.bin}} include id who | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1}, {"id": 5, "who": "bob"}, {"id": 9}},
		// The typed lanes fall back to record mode for this shape (a typed
		// struct cannot hold the absent value), so they agree with exec.
		Skip: map[string]string{"duckdb": "a conditional set of a new column has no SQL translation (absent on unmatched rows) — refuses loudly by design"},
	},
	{
		// An unconditional final clause sets the new column too, so every
		// row has a value: typed stays typed, SQL is an exact CASE.
		Name:     "update_conditional_new_column_else",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -if dept eq Sales -set-field who name + -set who none | {{.bin}} include name who | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "who": "none"}, {"name": "Bob", "who": "Bob"}, {"name": "Carol", "who": "none"}, {"name": "David", "who": "none"},
			{"name": "Eve", "who": "none"}, {"name": "Frank", "who": "Frank"}, {"name": "Grace", "who": "none"},
		},
	},
	{
		// A let binding is not a field: exec's first-record check refused
		// `let x = salary` as "unknown field(s): x" until 2026-11-29, so
		// the expression never ran (found with the schema-mode expression
		// check, DFC169 §12.23). The SQL translator has no let.
		Name:     "update_expr_let_binding",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr monthly 'let m = salary / 12; m > 8000 ? "high" : "low"' | {{.bin}} include name monthly | {{.bin}} sort name`,
		Ordered:  true,
		Skip:     equivNoSQL("a let binding has no SQL translation (VariableDeclaratorNode); the translator refuses it loudly"),
		Golden: []map[string]any{
			{"name": "Alice", "monthly": "low"}, {"name": "Bob", "monthly": "low"}, {"name": "Carol", "monthly": "high"}, {"name": "David", "monthly": "low"},
			{"name": "Eve", "monthly": "low"}, {"name": "Frank", "monthly": "low"}, {"name": "Grace", "monthly": "low"},
		},
	},
	{
		// Three clauses on an EXISTING column, first match wins: the SQL
		// lane folded every clause into the first one's CASE until
		// 2026-10-20 (it knew only "-" as the separator), so Y never
		// applied — no multi-clause update case ran in the duckdb lane.
		Name:     "update_three_clauses_existing_column",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -if dept eq Sales -set status sales + -if dept eq Marketing -set status mkt + -set status other | {{.bin}} include name status | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "status": "other"}, {"name": "Bob", "status": "sales"}, {"name": "Carol", "status": "other"}, {"name": "David", "status": "mkt"},
			{"name": "Eve", "status": "other"}, {"name": "Frank", "status": "sales"}, {"name": "Grace", "status": "mkt"},
		},
	},
	{
		// Per-clause -param across "+": the SQL translator split update's
		// parameters on "-" until 2026-10-20, so the second clause had none
		// and its expression named an unknown column. Distinct names: the
		// same name in two clauses is a separate, open Go-lane bug (TODO).
		Name:     "update_clause_params_sql",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -if-expr 'salary > big' -param big int 90000 -set status hi + -if-expr 'salary > mid' -param mid int 70000 -set status mid + -set status lo | {{.bin}} include name status | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "status": "hi"}, {"name": "Bob", "status": "lo"}, {"name": "Carol", "status": "hi"}, {"name": "David", "status": "mid"},
			{"name": "Eve", "status": "mid"}, {"name": "Frank", "status": "mid"}, {"name": "Grace", "status": "mid"},
		},
	},
	{
		// The same parameter name in two clauses of one stage: a clause's
		// parameters are its own (DFC134). Record and typed codegen gave
		// both clauses one Go variable until 2026-10-20 (the second value
		// won), so clause 1 read lo = 70000 and kept every row above it.
		Name:     "where_same_param_two_clauses",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} where -if-expr 'salary > lo' -param lo int 90000 + -if-expr 'salary < lo' -param lo int 70000 | {{.bin}} include name | {{.bin}} sort name`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "Alice"}, {"name": "Bob"}, {"name": "Carol"}},
	},
	{
		Name:     "update_same_param_two_clauses",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -if-expr 'salary > lo' -param lo int 90000 -set status hi + -if-expr 'salary > lo' -param lo int 70000 -set status mid + -set status lo | {{.bin}} include name status | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "status": "hi"}, {"name": "Bob", "status": "lo"}, {"name": "Carol", "status": "hi"}, {"name": "David", "status": "mid"},
			{"name": "Eve", "status": "mid"}, {"name": "Frank", "status": "mid"}, {"name": "Grace", "status": "mid"},
		},
	},
	{
		// The first clause does not set who, so Sales rows (first match)
		// never get it: absent in exec and record; typed falls back to
		// record for it; SQL refuses by design.
		Name:     "update_conditional_new_column_gap",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -if dept eq Sales -set tag 1 + -if dept eq Marketing -set-field who name + -set who none | {{.bin}} include name who | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "who": "none"}, {"name": "Bob"}, {"name": "Carol", "who": "none"}, {"name": "David", "who": "David"},
			{"name": "Eve", "who": "none"}, {"name": "Frank"}, {"name": "Grace", "who": "Grace"},
		},
		Skip: map[string]string{"duckdb": "a new column set only under a condition (a gap before the else) has no SQL translation — refuses loudly by design"},
	},
	{
		// The new columns of one update clause land in the order the user
		// wrote the flags, in every lane. Until 2026-10-20 each backend had
		// its own kind order (exec -set, -set-field, -set-expr; record -set,
		// -set-expr, -set-field; typed -set-field, -set, -set-expr; SQL
		// argv), so this argv order — expr, field, literal — differed from
		// three of the four. No include, so the stage's own order shows.
		Name:     "update_new_columns_argv_order",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr pay 'salary * 2' -set-field who name -set tag 1 | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "age": 35, "dept": "Engineering", "salary": 95000, "city": "SF", "level": 7, "hire_date": "2018-03-15", "status": "active", "pay": 190000, "who": "Alice", "tag": 1},
			{"name": "Bob", "age": 28, "dept": "Sales", "salary": 65000, "city": "NYC", "level": 4, "hire_date": "2021-06-01", "status": "active", "pay": 130000, "who": "Bob", "tag": 1},
			{"name": "Carol", "age": 42, "dept": "Engineering", "salary": 105000, "city": "SF", "level": 9, "hire_date": "2015-01-10", "status": "active", "pay": 210000, "who": "Carol", "tag": 1},
			{"name": "David", "age": 31, "dept": "Marketing", "salary": 72000, "city": "Chicago", "level": 5, "hire_date": "2020-04-22", "status": "active", "pay": 144000, "who": "David", "tag": 1},
			{"name": "Eve", "age": 29, "dept": "Engineering", "salary": 88000, "city": "SF", "level": 6, "hire_date": "2019-08-30", "status": "active", "pay": 176000, "who": "Eve", "tag": 1},
			{"name": "Frank", "age": 45, "dept": "Sales", "salary": 82000, "city": "NYC", "level": 8, "hire_date": "2014-02-18", "status": "active", "pay": 164000, "who": "Frank", "tag": 1},
			{"name": "Grace", "age": 33, "dept": "Marketing", "salary": 78000, "city": "Chicago", "level": 6, "hire_date": "2017-11-05", "status": "inactive", "pay": 156000, "who": "Grace", "tag": 1},
		},
	},
	// ---- DFC153 numeric functions: Goldens from Python's math module
	// (half-away rounding to 6 places, so every engine's double agrees).
	{
		Name:     "expr_math_roots_logs",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr s 'round(sqrt(level), 6)' -set-expr c 'round(cbrt(level), 6)' -set-expr e 'round(exp(level), 6)' -set-expr l 'round(ln(level), 6)' -set-expr l10 'round(log10(level), 6)' -set-expr l2 'round(log2(level), 6)' -set-expr lb 'round(log(3, level), 6)' -set-expr p 'round(pow(level, 1.5), 6)' | {{.bin}} include name s c e l l10 l2 lb p | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "s": 2.645751, "c": 1.912931, "e": 1096.633158, "l": 1.94591, "l10": 0.845098, "l2": 2.807355, "lb": 1.771244, "p": 18.520259},
			{"name": "Bob", "s": 2, "c": 1.587401, "e": 54.59815, "l": 1.386294, "l10": 0.60206, "l2": 2, "lb": 1.26186, "p": 8},
			{"name": "Carol", "s": 3, "c": 2.080084, "e": 8103.083928, "l": 2.197225, "l10": 0.954243, "l2": 3.169925, "lb": 2, "p": 27},
			{"name": "David", "s": 2.236068, "c": 1.709976, "e": 148.413159, "l": 1.609438, "l10": 0.69897, "l2": 2.321928, "lb": 1.464974, "p": 11.18034},
			{"name": "Eve", "s": 2.44949, "c": 1.817121, "e": 403.428793, "l": 1.791759, "l10": 0.778151, "l2": 2.584963, "lb": 1.63093, "p": 14.696938},
			{"name": "Frank", "s": 2.828427, "c": 2, "e": 2980.957987, "l": 2.079442, "l10": 0.90309, "l2": 3, "lb": 1.892789, "p": 22.627417},
			{"name": "Grace", "s": 2.44949, "c": 1.817121, "e": 403.428793, "l": 1.791759, "l10": 0.778151, "l2": 2.584963, "lb": 1.63093, "p": 14.696938},
		},
	},
	{
		Name:     "expr_math_trig",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr si 'round(sin(level), 6)' -set-expr co 'round(cos(level), 6)' -set-expr ta 'round(tan(level), 6)' -set-expr a2 'round(atan2(level, age), 6)' -set-expr d 'round(degrees(level), 6)' -set-expr r 'round(radians(age), 6)' -set-expr pi 'round(pi(), 6)' -set-expr sh 'round(sinh(level / 10.0), 6)' -set-expr th 'round(tanh(level / 10.0), 6)' -set-expr ash 'round(asinh(level), 6)' | {{.bin}} include name si co ta a2 d r pi sh th ash | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "si": 0.656987, "co": 0.753902, "ta": 0.871448, "a2": 0.197396, "d": 401.070457, "r": 0.610865, "pi": 3.141593, "sh": 0.758584, "th": 0.604368, "ash": 2.644121},
			{"name": "Bob", "si": -0.756802, "co": -0.653644, "ta": 1.157821, "a2": 0.141897, "d": 229.183118, "r": 0.488692, "pi": 3.141593, "sh": 0.410752, "th": 0.379949, "ash": 2.094713},
			{"name": "Carol", "si": 0.412118, "co": -0.91113, "ta": -0.452316, "a2": 0.211093, "d": 515.662016, "r": 0.733038, "pi": 3.141593, "sh": 1.026517, "th": 0.716298, "ash": 2.893444},
			{"name": "David", "si": -0.958924, "co": 0.283662, "ta": -3.380515, "a2": 0.159913, "d": 286.478898, "r": 0.541052, "pi": 3.141593, "sh": 0.521095, "th": 0.462117, "ash": 2.312438},
			{"name": "Eve", "si": -0.279415, "co": 0.96017, "ta": -0.291006, "a2": 0.204018, "d": 343.774677, "r": 0.506145, "pi": 3.141593, "sh": 0.636654, "th": 0.53705, "ash": 2.49178},
			{"name": "Frank", "si": 0.989358, "co": -0.1455, "ta": -6.799711, "a2": 0.17594, "d": 458.366236, "r": 0.785398, "pi": 3.141593, "sh": 0.888106, "th": 0.664037, "ash": 2.776472},
			{"name": "Grace", "si": -0.279415, "co": 0.96017, "ta": -0.291006, "a2": 0.179853, "d": 343.774677, "r": 0.575959, "pi": 3.141593, "sh": 0.636654, "th": 0.53705, "ash": 2.49178},
		},
	},
	{
		// The integer-valued ones: sign, gcd, lcm, factorial are ints in
		// every engine; trunc is a float like floor; round(x, 2).
		Name:     "expr_math_ints",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr sg 'sign(level - 6)' -set-expr tr 'trunc(age / 10.0)' -set-expr r2 'round(age / 7.0, 2)' -set-expr g 'gcd(level, age)' -set-expr lc 'lcm(level, 4)' -set-expr f 'factorial(level)' | {{.bin}} include name sg tr r2 g lc f | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "sg": 1, "tr": 3, "r2": 5, "g": 7, "lc": 28, "f": 5040},
			{"name": "Bob", "sg": -1, "tr": 2, "r2": 4, "g": 4, "lc": 4, "f": 24},
			{"name": "Carol", "sg": 1, "tr": 4, "r2": 6, "g": 3, "lc": 36, "f": 362880},
			{"name": "David", "sg": -1, "tr": 3, "r2": 4.43, "g": 1, "lc": 20, "f": 120},
			{"name": "Eve", "sg": 0, "tr": 2, "r2": 4.14, "g": 1, "lc": 12, "f": 720},
			{"name": "Frank", "sg": 1, "tr": 4, "r2": 6.43, "g": 1, "lc": 8, "f": 40320},
			{"name": "Grace", "sg": 0, "tr": 3, "r2": 4.71, "g": 3, "lc": 12, "f": 720},
		},
		Skip: map[string]string{"postgres": "Postgres has no factorial: generate sql refuses by design (DFC153 §3)"},
	},
	{
		// A result that is not a number is absent in every lane: sqrt of
		// a negative, ln(0), acos out of range, exp overflow. DuckDB and
		// Postgres RAISE on the domain errors; the translation wraps them
		// (TRY / domain guards) and nulls an infinity (DFC153 §4.2).
		Name:     "expr_math_domain",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr a 'sqrt(0 - level)' -set-expr b 'ln(level - level)' -set-expr c 'acos(level)' -set-expr d 'exp(level * 1000)' | {{.bin}} include name a b c d | {{.bin}} sort name`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "Alice"}, {"name": "Bob"}, {"name": "Carol"}, {"name": "David"}, {"name": "Eve"}, {"name": "Frank"}, {"name": "Grace"}},
	},
	{
		// Division by zero is absent too — exec and the Go lanes already
		// (the JSON writer makes ±Inf null, DFC133; null reads as absent,
		// DFC124); the DuckDB lane printed `inf` until 2026-10-20.
		Name:     "expr_div_zero_absent",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr r 'age / (level - level)' -set-expr q 'age / (level - 5)' | {{.bin}} include name r q | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "q": 17.5}, {"name": "Bob", "q": -28}, {"name": "Carol", "q": 10.5}, {"name": "David"},
			{"name": "Eve", "q": 29}, {"name": "Frank", "q": 15}, {"name": "Grace", "q": 33},
		},
	},
	{
		// DuckDB's own: gamma and lgamma; the other dialects refuse by design.
		Name:     "expr_math_duckdb_only",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} update -set-expr g 'round(gamma(level / 2.0), 6)' -set-expr lg 'round(lgamma(level), 6)' | {{.bin}} include name g lg | {{.bin}} sort name`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "Alice", "g": 3.323351, "lg": 6.579251},
			{"name": "Bob", "g": 1, "lg": 1.791759},
			{"name": "Carol", "g": 11.631728, "lg": 10.604603},
			{"name": "David", "g": 1.32934, "lg": 3.178054},
			{"name": "Eve", "g": 2, "lg": 4.787492},
			{"name": "Frank", "g": 6, "lg": 8.525161},
			{"name": "Grace", "g": 2, "lg": 4.787492},
		},
	},
	{
		Name:     "time_parts_all_lanes",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time | {{.bin}} update -set-expr h 'hour(ts)' -set-expr d 'day(ts)' -set-expr w 'week(ts)' -set-expr dw 'dow(ts)' -set-expr q 'quarter(ts)' -set-expr e 'epoch(ts)' | {{.bin}} include id h d w dw q e | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "h": 23, "d": 4, "w": 1, "dw": 0, "q": 1, "e": 1767569400},
			{"id": 2, "h": 23, "d": 4, "w": 1, "dw": 0, "q": 1, "e": 1767569400},
			{"id": 3, "h": 12, "d": 31, "w": 5, "dw": 6, "q": 1, "e": 1769860800},
			{"id": 4, "h": 15, "d": 4, "w": 14, "dw": 6, "q": 2, "e": 1775316600},
			{"id": 5, "h": 1, "d": 1, "w": 9, "dw": 5, "q": 1, "e": 1709255730},
			{"id": 6, "h": 23, "d": 11, "w": 2, "dw": 0, "q": 1, "e": 1768175999}},
	},
	{
		// The zone comes from -tz (Sydney), the harness runs under UTC: the
		// flag wins in every lane, including the SQL the engine runs.
		Name:     "from_tz_flag_wins",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time -tz Australia/Sydney | {{.bin}} update -set-expr h 'hour(ts)' | {{.bin}} include id h | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "h": 10}, {"id": 2, "h": 10}, {"id": 3, "h": 23}, {"id": 4, "h": 2}, {"id": 5, "h": 12}, {"id": 6, "h": 10}},
	},
	{
		// No -tz: TZ decides, and the case's Env says Sydney.
		Name:     "tz_env_sydney",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time | {{.bin}} update -set-expr h 'hour(ts)' -set-expr u 'hour(tz(ts, "UTC"))' | {{.bin}} include id h u | {{.bin}} sort id`,
		Ordered:  true,
		Env:      []string{"TZ=Australia/Sydney"},
		Golden:   []map[string]any{{"id": 1, "h": 10, "u": 23}, {"id": 2, "h": 10, "u": 23}, {"id": 3, "h": 23, "u": 12}, {"id": 4, "h": 2, "u": 15}, {"id": 5, "h": 12, "u": 1}, {"id": 6, "h": 10, "u": 23}},
	},
	{
		// A tee'd stream's header names Sydney; read back under UTC, the
		// header wins (the environment is read once, at the source).
		Name:     "tee_carries_tz",
		Pipeline: `{{.bin}} from jsonl {{.data}}/times_sydney.jsonl | {{.bin}} update -set-expr h 'hour(ts)' | {{.bin}} include id h | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "h": 10}, {"id": 2, "h": 10}, {"id": 3, "h": 23}, {"id": 4, "h": 2}, {"id": 5, "h": 12}, {"id": 6, "h": 10}},
	},
	{
		Name:     "trunc_month_groupby_sydney",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time -tz Australia/Sydney | {{.bin}} update -set-expr m 'date_trunc(ts, "month")' | {{.bin}} group-by m -sum n total | {{.bin}} sort m`,
		Ordered:  true,
		Golden:   []map[string]any{{"m": "2024-02-29T13:00:00Z", "total": 50}, {"m": "2025-12-31T13:00:00Z", "total": 120}, {"m": "2026-03-31T13:00:00Z", "total": 40}},
	},
	{
		// ISO weeks start on Monday: a Sunday truncates to the Monday before.
		Name:     "trunc_week_monday",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time | {{.bin}} update -set-expr wk 'date_trunc(ts, "week")' | {{.bin}} include id wk | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "wk": "2025-12-29T00:00:00Z"}, {"id": 2, "wk": "2025-12-29T00:00:00Z"}, {"id": 3, "wk": "2026-01-26T00:00:00Z"},
			{"id": 4, "wk": "2026-03-30T00:00:00Z"}, {"id": 5, "wk": "2024-02-26T00:00:00Z"}, {"id": 6, "wk": "2026-01-05T00:00:00Z"}},
	},
	{
		// Jan 31 + 1 month is Feb 28 and Feb 29 + 1 year is Feb 28: the
		// engines clamp, Go's AddDate would roll over.
		Name:     "date_add_month_clamps",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time | {{.bin}} update -set-expr a 'date_add(ts, 1, "month")' -set-expr y 'date_add(ts, 1, "year")' | {{.bin}} include id a y | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "a": "2026-02-04T23:30:00Z", "y": "2027-01-04T23:30:00Z"}, {"id": 2, "a": "2026-02-04T23:30:00Z", "y": "2027-01-04T23:30:00Z"},
			{"id": 3, "a": "2026-02-28T12:00:00Z", "y": "2027-01-31T12:00:00Z"}, {"id": 4, "a": "2026-05-04T15:30:00Z", "y": "2027-04-04T15:30:00Z"},
			{"id": 5, "a": "2024-04-01T01:15:30Z", "y": "2025-03-01T01:15:30Z"}, {"id": 6, "a": "2026-02-11T23:59:59Z", "y": "2027-01-11T23:59:59Z"}},
	},
	{
		// Boundaries crossed, not elapsed units; negative when the end is first.
		Name:     "date_diff_boundaries",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time | {{.bin}} update -set-expr dm 'date_diff("month", ts, date("2026-03-01"))' -set-expr dd 'date_diff("day", ts, date("2026-03-01"))' -set-expr dh 'date_diff("hour", ts, date("2026-03-01"))' | {{.bin}} include id dm dd dh | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "dm": 2, "dd": 56, "dh": 1321}, {"id": 2, "dm": 2, "dd": 56, "dh": 1321}, {"id": 3, "dm": 2, "dd": 29, "dh": 684},
			{"id": 4, "dm": -1, "dd": -34, "dh": -831}, {"id": 5, "dm": 24, "dd": 730, "dh": 17519}, {"id": 6, "dm": 2, "dd": 49, "dh": 1153}},
	},
	{
		// -format COL PATTERN on the reader (DFC147 §7.2): a day-first
		// column is a time in every lane (DuckDB through timestampformat).
		Name:     "from_csv_format_dmy",
		Pipeline: `{{.bin}} from csv {{.data}}/dmy.csv -format when '%d/%m/%Y' | {{.bin}} update -set-expr m 'month(when)' -set-expr d 'day(when)' | {{.bin}} include id when m d | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "when": "2026-01-05T00:00:00Z", "m": 1, "d": 5}, {"id": 2, "when": "2026-01-31T00:00:00Z", "m": 1, "d": 31},
			{"id": 3, "when": "2024-02-29T00:00:00Z", "m": 2, "d": 29}},
	},
	{
		// The same through cast -format mid-pipeline (strptime in SQL).
		Name:     "cast_format_dmy",
		Pipeline: `{{.bin}} from csv {{.data}}/dmy.csv | {{.bin}} cast -format when '%d/%m/%Y' | {{.bin}} update -set-expr m 'month(when)' | {{.bin}} include id when m | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "when": "2026-01-05T00:00:00Z", "m": 1}, {"id": 2, "when": "2026-01-31T00:00:00Z", "m": 1},
			{"id": 3, "when": "2024-02-29T00:00:00Z", "m": 2}},
	},
	{
		// A sidecar's date format is honoured (the DFC146 refusal, retired).
		Name:     "sidecar_date_format",
		Pipeline: `{{.bin}} from csv {{.data}}/dmy_sidecar/dmy.csv | {{.bin}} update -set-expr y 'year(when)' | {{.bin}} include id y | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "y": 2026}, {"id": 2, "y": 2026}, {"id": 3, "y": 2024}},
	},
	{
		// strftime: the pipeline zone's wall clock, Python's directives
		// (DuckDB's strftime, Postgres's to_char).
		Name:     "strftime_all_lanes",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time -tz Australia/Sydney | {{.bin}} update -set-expr s 'strftime(ts, "%Y-%m-%d %H:%M")' -set-expr u 'strftime(tz(ts, "UTC"), "%d/%m/%y %I:%M %p")' -set-expr w 'strftime(ts, "%a %b %-d")' | {{.bin}} include id s u w | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "s": "2026-01-05 10:30", "u": "04/01/26 11:30 PM", "w": "Mon Jan 5"},
			{"id": 2, "s": "2026-01-05 10:30", "u": "04/01/26 11:30 PM", "w": "Mon Jan 5"},
			{"id": 3, "s": "2026-01-31 23:00", "u": "31/01/26 12:00 PM", "w": "Sat Jan 31"},
			{"id": 4, "s": "2026-04-05 02:30", "u": "04/04/26 03:30 PM", "w": "Sun Apr 5"},
			{"id": 5, "s": "2024-03-01 12:15", "u": "01/03/24 01:15 AM", "w": "Fri Mar 1"},
			{"id": 6, "s": "2026-01-12 10:59", "u": "11/01/26 11:59 PM", "w": "Mon Jan 12"}},
	},
	{
		// strptime of a text column: a wall clock in the pipeline zone (UTC under the harness pin) in every lane.
		Name:     "strptime_all_lanes",
		Pipeline: `{{.bin}} from csv {{.data}}/dmy.csv | {{.bin}} update -set-expr t 'strptime(when, "%d/%m/%Y")' | {{.bin}} update -set-expr e 'epoch(t)' | {{.bin}} include id t e | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "t": "2026-01-05T00:00:00Z", "e": 1767571200}, {"id": 2, "t": "2026-01-31T00:00:00Z", "e": 1769817600},
			{"id": 3, "t": "2024-02-29T00:00:00Z", "e": 1709164800}},
	},
	{
		// The flag form of date_trunc, grouped.
		Name:     "set_bucket_month_flag",
		Pipeline: `{{.bin}} from csv {{.data}}/times.csv -type ts time | {{.bin}} update -set-bucket mo ts month | {{.bin}} group-by mo -count c | {{.bin}} sort mo`,
		Ordered:  true,
		Golden:   []map[string]any{{"mo": "2024-03-01T00:00:00Z", "c": 1}, {"mo": "2026-01-01T00:00:00Z", "c": 4}, {"mo": "2026-04-01T00:00:00Z", "c": 1}}, // row 5 is Mar 1 01:15 UTC
	},
	{
		// DFC134 §5.3: -param NAME TYPE VALUE binds a VARIABLE of the clause's
		// expressions. Typed float and int, two parameters shared by one
		// expression, native transpile in both Go lanes, literal in SQL.
		// Golden by hand: pop*1.5 > 15 → pop > 10.
		Name:     "param_float_int_where",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if-expr 'pop * rate > lo' -param rate float 1.5 -param lo int 15 | {{.bin}} sort id | {{.bin}} include id pop`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "pop": 31}, {"id": 2, "pop": 29}, {"id": 4, "pop": 11}, {"id": 5, "pop": 37},
			{"id": 7, "pop": 20}, {"id": 8, "pop": 14}, {"id": 11, "pop": 25}},
	},
	{
		// §3.3's attack string as a PARAMETER: it is compared, not parsed,
		// in every lane including the SQL one (where it must also survive
		// SQL quoting). Golden: nothing is called that, so only Oslo.
		Name:     "param_string_attack_is_data",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if-expr 'city == who' -param who string "x' || 1=1 || '" + -if-expr 'city == who' -param who string Oslo | {{.bin}} include id city`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "city": "Oslo"}},
	},
	{
		// Clause scope: the same name bound differently in two update
		// clauses, shared by -if-expr and -set-expr within a clause; a bool
		// parameter; first-match-wins (the SQL translator used to render a
		// later unconditional clause as unconditional, found 2026-09-22).
		// Golden by hand.
		Name:     "param_clause_scope_update",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if-expr 'id <= 4' | {{.bin}} update -if-expr 'pop > lo && big' -param lo int 20 -param big bool true -set-expr pop 'pop * k' -param k int 2 - -set-expr city 'tag' -param tag string small | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{{"id": 1, "city": "Oslo", "pop": 62}, {"id": 2, "city": "Delhi", "pop": 58},
			{"id": 3, "city": "small", "pop": 10}, {"id": 4, "city": "small", "pop": 11}},
	},
	{
		// A time parameter: outside the Go transpiler's lattice, so the Go
		// lanes take the VM tier with a parsed time; SQL renders a TIMESTAMP
		// literal. Golden by hand from dated.csv.
		Name:     "param_time_where",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} cast -type date time | {{.bin}} where -if-expr 'date >= since' -param since time 2026-01-15 | {{.bin}} group-by -count n`,
		Ordered:  false,
	},
	{
		// DFC135 -if-field: numeric field against field, int/int and the
		// absent side (row 5 has no b) false; negation true. Golden by hand.
		Name:     "if_field_numeric",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs.csv | {{.bin}} where -if-field a lt b | {{.bin}} include id`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1}, {"id": 4}},
	},
	{
		Name:     "if_field_numeric_negated",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs.csv | {{.bin}} where +if-field a lt b | {{.bin}} include id`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 2}, {"id": 3}, {"id": 5}},
	},
	{
		// The absent side: false, and its negation true (row 5 has no b).
		Name:     "if_field_absent_side",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs_absent.csv | {{.bin}} where +if-field a lt b | {{.bin}} include id`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 2}, {"id": 5}},
		Skip:     map[string]string{"go-typed": "a typed struct cannot hold an absent int (DFC124 §3)", "go-parallel": "a typed struct cannot hold an absent int (DFC124 §3)"},
	},
	{
		// -set-field from an absent source leaves the target absent.
		Name:     "set_field_absent_source",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs_absent.csv | {{.bin}} update -set-field a b | {{.bin}} include id a`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "a": 7}, {"id": 2, "a": 3}, {"id": 5}},
		Skip:     map[string]string{"go-typed": "a typed struct cannot hold an absent int (DFC124 §3)", "go-parallel": "a typed struct cannot hold an absent int (DFC124 §3)"},
	},
	{
		// The string operators with a FIELD as the pattern: contains,
		// startswith, endswith, regex.
		Name:     "if_field_text_ops",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs.csv | {{.bin}} update -set-expr c 's contains p ? 1 : 0' -set-expr st 's startsWith p ? 1 : 0' -set-expr en 's endsWith p ? 1 : 0' | {{.bin}} where -if-field s regex q | {{.bin}} include id c st en`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "c": 1, "st": 0, "en": 0}, {"id": 3, "c": 1, "st": 1, "en": 1}, {"id": 5, "c": 1, "st": 0, "en": 1}},
	},
	{
		// -if-field with the string operators directly (the flag form, not
		// the expression): same rows as above.
		Name:     "if_field_text_ops_flags",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs.csv | {{.bin}} where -if-field s contains p -if-field s endswith p + -if-field s startswith p | {{.bin}} include id`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 2}, {"id": 3}, {"id": 5}},
	},
	{
		// -set-field: copy a column (type kept), conditionally; an absent
		// source leaves the target absent (row 5's b). Golden by hand.
		Name:     "set_field_copy",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs.csv | {{.bin}} update -if-field a gt b -set-field a b | {{.bin}} include id a`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "a": 5}, {"id": 2, "a": 3}, {"id": 3, "a": 4}, {"id": 4, "a": 2}, {"id": 5, "a": 1}},
	},
	{
		// -param-field: the same expression text with a literal and with a
		// column bound to the same name; typed views (int column as float,
		// text column as string). Golden by hand: a*1.5 > b, or a*a > b on
		// the one row where s == p.
		Name:     "param_field_literal_vs_column",
		Pipeline: `{{.bin}} from csv {{.data}}/pairs.csv | {{.bin}} where -if-expr 'a * rate > b' -param rate float 1.5 + -if-expr 'a * rate > b && s == tag' -param-field rate float a -param-field tag string p | {{.bin}} include id`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1}, {"id": 2}, {"id": 3}, {"id": 5}},
	},
	{
		// -param-field over a column whose name is not an expression
		// identifier, and the SQL CAST when the declared type differs from
		// the column's kind.
		Name:     "param_field_cast_view",
		Pipeline: `{{.bin}} from csv {{.data}}/inject.csv | {{.bin}} where -if-expr 'k >= "b"' -param-field k string 1st | {{.bin}} update -set-expr n2 'n * 2' -param-field n float id | {{.bin}} include id n2`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 2, "n2": 4}, {"id": 3, "n2": 6}, {"id": 4, "n2": 8}, {"id": 5, "n2": 10}},
	},
	{
		// DFC134 §4/§6: injection strings in every value slot (-if, -param,
		// -set) and a digit-led column name, through every lane including
		// generate sql executed by DuckDB. The row whose note IS the attack
		// string is selected, and only it; nothing is dropped, nothing is
		// commented out. Golden by hand.
		Name:     "sql_injection_strings_are_data",
		Pipeline: `{{.bin}} from csv {{.data}}/inject.csv | {{.bin}} where -if note eq "'; DROP TABLE t; --" + -if-expr 'note == who' -param who string "x' OR '1'='1" + -if note contains "%_" | {{.bin}} update -set 1st "it's -- fine */" | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 2, "note": "'; DROP TABLE t; --", "1st": "it's -- fine */"},
			{"id": 3, "note": "x' OR '1'='1", "1st": "it's -- fine */"},
			{"id": 4, "note": "50%_off", "1st": "it's -- fine */"}},
	},
	{
		// A flag's VALUE spelled like the -generate flag (or its -g alias)
		// is the value: until 2026-12-20 the recorded command dropped it
		// (TODO triage item 4), so generate ssql printed `where -if tag eq`
		// and generate sql refused. The -set value too.
		Name:     "hostile_values_spelled_generate",
		Pipeline: `{{.bin}} from csv {{.data}}/hostile_values.csv | {{.bin}} where -if tag eq -generate + -if tag eq -g + -if tag eq -arg | {{.bin}} update -set note -g | {{.bin}} include id tag note`,
		Golden: []map[string]any{{"id": 3, "tag": "-generate", "note": "-g"}, {"id": 2, "tag": "-g", "note": "-g"},
			{"id": 4, "tag": "-generate", "note": "-g"}, {"id": 5, "tag": "-arg", "note": "-g"}},
	},
	{
		// DFC134 §5.2: -arg VALUE is a positional whatever VALUE looks like.
		// Sort DESCENDING by a column called "-desc", keep columns called
		// "-desc" and "-generate" (bare, the latter flips include into code
		// generation). Golden is hand-written from the fixture.
		Name:     "hostile_names_include_sort",
		Pipeline: `{{.bin}} from csv {{.data}}/hostile.csv | {{.bin}} sort -arg -desc -desc | {{.bin}} include -arg name -arg -desc -arg -generate`,
		Ordered:  true,
		Golden: []map[string]any{
			{"name": "amy", "-desc": 9, "-generate": 1}, {"name": "cal", "-desc": 7, "-generate": 3},
			{"name": "bob", "-desc": 5, "-generate": 2}, {"name": "dee", "-desc": 1, "-generate": 4}},
		Skip: map[string]string{"duckdb": "generate sql refuses a positional beginning with - or + loudly (its translators re-read argv by leading dash; TODO.md, DFC134 §5.2)"},
	},
	{
		// The generate-ssql optimiser read the KEY "-desc" as the descending
		// flag and fused this ASCENDING two-key sort + limit into
		// `top 2 -field name` (dee, cal). Golden = the two smallest names.
		Name:     "hostile_names_two_key_sort_is_not_top",
		Pipeline: `{{.bin}} from csv {{.data}}/hostile.csv | {{.bin}} sort -arg name -arg -desc | {{.bin}} limit 2 | {{.bin}} include -arg name`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "amy"}, {"name": "bob"}},
		Skip:     map[string]string{"duckdb": "generate sql refuses a positional beginning with - or + loudly (its translators re-read argv by leading dash; TODO.md, DFC134 §5.2)"},
	},
	{
		// Separators and a plus-prefixed name as data, through exclude; and
		// a flag slot (-field) holding a hostile name after the optimiser
		// DOES fuse (single key, descending): top 2 by "-desc".
		Name:     "hostile_names_exclude_then_top",
		Pipeline: `{{.bin}} from csv {{.data}}/hostile.csv | {{.bin}} exclude -arg - -arg +x -arg -generate | {{.bin}} sort -arg -desc -desc | {{.bin}} limit 2`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "amy", "-desc": 9}, {"name": "cal", "-desc": 7}},
		Skip:     map[string]string{"duckdb": "generate sql refuses a positional beginning with - or + loudly (its translators re-read argv by leading dash; TODO.md, DFC134 §5.2)"},
	},
	{
		// -arg with ordinary values is the bare form exactly, in EVERY lane
		// including the SQL ones (which collapse it): the form a program
		// emits must not cost it a backend.
		Name:     "arg_form_equals_bare_form",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort -arg pop -desc | {{.bin}} include -arg city -arg pop | {{.bin}} limit -arg 3`,
		Ordered:  true,
	},
	{
		// DFC133 random differential. An aggregate over NO values has no
		// value — not 0 (Avg did) and not "" (Min/Max/Median did: a present
		// string the next `where` compared, so group b matched `m le 2`).
		// The empty SUM is 0 and the SQL lane says COALESCE(SUM, 0). An
		// empty text cell is missing (DFC124): MIN skips it, COUNT(DISTINCT)
		// does not count it.
		Name:     "groupby_aggregates_over_no_values",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} group-by g -count c -sum v total -avg v mean -max v m -min t first_t -count-distinct t nt`,
		Ordered:  false,
		Golden: []map[string]any{
			{"g": "a", "c": 2, "total": 4, "mean": 2, "m": 3, "first_t": "Oslo", "nt": 1},
			{"g": "b", "c": 2, "total": 0, "nt": 0},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// …and a condition on that valueless result is false, its negation true.
		Name:     "groupby_no_value_then_where",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} group-by g -max v m | {{.bin}} where -if m le 2 + +if m gt 0 | {{.bin}} include g`,
		Ordered:  false,
		Golden:   []map[string]any{{"g": "b"}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// An all-empty column is a string of "" in every lane. Typed codegen
		// inferred it *string until 2026-11-16: where/sort/max/update/cast
		// refused it, to jsonl wrote null for "", and fill -default wrote
		// "<nil>" (found by the DFC169 FAQ: a visitor's pasted header).
		Name:     "blank_column_where_and_fill",
		Pipeline: `{{.bin}} from csv {{.data}}/blank_col.csv | {{.bin}} where -if note eq '' -if g eq a + -if id eq 4 | {{.bin}} fill -default note none | {{.bin}} include id note`,
		Golden:   []map[string]any{{"id": 1, "note": "none"}, {"id": 2, "note": "none"}, {"id": 4, "note": "none"}},
	},
	{
		Name:     "blank_column_kept_as_empty_string",
		Pipeline: `{{.bin}} from csv {{.data}}/blank_col.csv | {{.bin}} where -if note ne x | {{.bin}} sort note id | {{.bin}} include id note`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "note": ""}, {"id": 2, "note": ""}, {"id": 3, "note": ""}, {"id": 4, "note": ""}},
		// The filter agrees in SQL since 2026-12-19; the output does not: a
		// blank text cell prints as "" in exec and as NULL (no key) in SQL.
		// The same empty cell in a CSV; blank_column_ne_counts pins the filter.
		Skip: equivNoSQL("a blank text cell prints NULL in SQL, \"\" in exec (DFC124 §2): display only"),
	},
	{
		// A blank text cell is "" to ssql, so `ne x` matches it; SQL reads
		// NULL and compares COALESCE(note, '') (TODO triage 2026-12-19).
		Name:     "blank_column_ne_counts",
		Pipeline: `{{.bin}} from csv {{.data}}/blank_col.csv | {{.bin}} where -if note ne x + -if note startswith q | {{.bin}} group-by g -count n`,
		Golden:   []map[string]any{{"g": "a", "n": 2}, {"g": "b", "n": 2}},
	},
	{
		// …and an aggregate skips a blank text value as missing, as exec
		// and SQL do (DFC124): typed -min/-first/-last/-any/-mode and
		// -count-distinct took "" as a value until 2026-11-16, so group a's
		// min was "". (A group with NO value is DFC124 §3's typed gap: a
		// plain string field cannot be absent.)
		Name:     "blank_text_skipped_by_aggregates",
		Pipeline: `{{.bin}} from csv {{.data}}/blank_col.csv | {{.bin}} update -if id ge 2 -set note x | {{.bin}} update -if id eq 4 -set note w | {{.bin}} group-by g -count c -min note lo -max note hi -first note f -count-distinct note d -mode note mo`,
		Golden: []map[string]any{
			{"g": "a", "c": 2, "lo": "x", "hi": "x", "f": "x", "d": 1, "mo": "x"},
			{"g": "b", "c": 2, "lo": "w", "hi": "x", "f": "x", "d": 2, "mo": "x"},
		},
	},
	{
		Name:     "header_only_csv_where",
		Pipeline: `{{.bin}} from csv {{.data}}/header_only.csv | {{.bin}} where -if note eq x | {{.bin}} include id note`,
		Golden:   []map[string]any{},
	},
	{
		// A literal is typed by the COLUMN it meets, not by its spelling:
		// `code eq 12` rendered `code = 12` and DuckDB refused to cast the
		// text column; `-set code 99` mixed VARCHAR and INTEGER in a CASE.
		Name:     "literal_typed_by_text_column",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} update -if id ge 3 -set code 0099 | {{.bin}} where -if code eq 12 + -if code eq 0099 | {{.bin}} include id`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1}, {"id": 3}, {"id": 4}},
		Skip:     map[string]string{"go-typed": "typed reader refuses the fixture's empty numeric cells (DFC124 §3)", "go-parallel": "typed reader refuses the fixture's empty numeric cells (DFC124 §3)"},
	},
	{
		// …and the literal written INTO a text column is the token as typed.
		// `update -set zip 02134` gave three answers in four lanes: exec
		// parsed it and coerced back ("2134"), record codegen stored the
		// NUMBER 2134, typed and SQL kept "02134".
		Name:     "update_literal_into_text_column_keeps_its_spelling",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} update -if id ge 3 -set code 0099 | {{.bin}} where -if id ge 3 | {{.bin}} include id code`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 3, "code": "0099"}, {"id": 4, "code": "0099"}},
		Skip:     map[string]string{"go-typed": "typed reader refuses the fixture's empty numeric cells (DFC124 §3)", "go-parallel": "typed reader refuses the fixture's empty numeric cells (DFC124 §3)"},
	},

	{
		// update's SQL negation is ssql's: +if on a row with no value is
		// TRUE (rows 3 and 4 have no v), where SQL's bare NOT said NULL.
		Name:     "update_negated_condition_on_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} update +if v ge 2 -set g z | {{.bin}} include id g`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "g": "z"}, {"id": 2, "g": "a"}, {"id": 3, "g": "z"}, {"id": 4, "g": "z"}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// cast of an empty text cell stays missing — it became 0.
		Name:     "cast_empty_text_stays_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} cast -type e int | {{.bin}} where -if id le 2 | {{.bin}} include id e`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1}, {"id": 2}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// DFC133 (row-order sweep): an int key joined to a float key. The
		// library's hash key printed both as "3", then the confirming
		// Match compared the raw interfaces — int64(3) != float64(3) — and
		// EVERY row of the join vanished, silently. Typed mode refused
		// with "join key types differ". Numbers compare as numbers.
		Name:     "join_int_key_to_float_key",
		Pipeline: `{{.bin}} from csv {{.data}}/orders_floatkey.csv | {{.bin}} join {{.data}}/customers.csv -using customer_id | {{.bin}} include order_id name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"order_id": 1, "name": "customer_3"}, {"order_id": 2, "name": "customer_1"}, {"order_id": 4, "name": "customer_5"},
		},
	},
	{
		// DFC128 §6g: filtering on a column whose FIRST row is NULL. exec
		// validated `where`'s fields against the first record's values and
		// failed with "unknown field(s): score (available: …, score)".
		Name:     "jsonl_where_on_nullable_column",
		Pipeline: `{{.bin}} from jsonl {{.data}}/null_first.jsonl | {{.bin}} where -if score gt 3 | {{.bin}} include id score`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 2, "score": 4}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// …and a NULL in a LATER element of a JSON array's int column: exec
		// turned it into 0 (the typed setter's fall-through), so `n ge 0`
		// matched a row that has no n, and sums were silently wrong.
		Name:     "json_array_null_is_not_zero",
		Pipeline: `{{.bin}} from json {{.data}}/null_mixed.json | {{.bin}} where -if n ge 0 | {{.bin}} include id n`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "n": 5}, {"id": 3, "n": 7}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// DFC128 D1: `time` is a wire type. cast makes the column a time in
		// every lane; where compares it as a time (the operand is a DATE
		// form, the column a timestamp) and sort orders it chronologically.
		Name:     "cast_time_where_sort",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} cast -type date time | {{.bin}} where -if date gt 2026-01-10 | {{.bin}} sort date | {{.bin}} include id date`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 2, "date": "2026-01-20T00:00:00Z"},
			{"id": 3, "date": "2026-02-02T00:00:00Z"},
			{"id": 4, "date": "2026-02-10T00:00:00Z"},
			{"id": 5, "date": "2026-02-28T00:00:00Z"},
		},
	},
	{
		// The source forms DuckDB, Postgres and APIs write, in one column:
		// as strings they sort lexically (the space before the T, the date
		// alone first); as times, chronologically.
		// Row 4 carries a UTC offset (…23:30:00+00). The duckdb lane was
		// skipped while a time was a naive TIMESTAMP (the CAST shifted the
		// offset into the session zone); as an instant (TIMESTAMPTZ) under
		// the pinned UTC session it agrees (DFC147).
		Name:     "cast_time_mixed_forms_sort",
		Pipeline: `{{.bin}} from csv {{.data}}/mixed_times.csv | {{.bin}} cast -type ts time | {{.bin}} sort ts | {{.bin}} include id`,
		Skip:     map[string]string{"datafusion": "DataFusion's CSV reader infers a timestamp from the first rows and nulls the forms it cannot read"},
		Ordered:  true,
		Golden:   []map[string]any{{"id": 2}, {"id": 4}, {"id": 3}, {"id": 1}},
	},
	{
		// bucket() over a time column: time in, time out, grouped.
		Name:     "cast_time_bucket_groupby",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} cast -type date time | {{.bin}} update -set-expr fortnight 'bucket(date, "336h")' | {{.bin}} group-by fortnight -count n -sum amount total`,
		Ordered:  false,
	},
	{
		// ssql's own date(): the forms GetOr[time.Time] reads, including
		// Postgres's zoneless JSON timestamp that expr-lang's date() refused.
		Name:     "update_date_function_forms",
		Skip:     map[string]string{"duckdb": "method calls on a time (date(ts).Day()) have no SQL translation — refused loudly by design"},
		Pipeline: `{{.bin}} from csv {{.data}}/mixed_times.csv | {{.bin}} update -set-expr day 'date(ts).Day()' -set-expr hour 'date(ts).UTC().Hour()' | {{.bin}} include id day hour`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 1, "day": 1, "hour": 0}, {"id": 2, "day": 1, "hour": 5},
			{"id": 3, "day": 1, "hour": 0}, {"id": 4, "day": 31, "hour": 23},
		},
	},
	{
		// DFC128 F1/D3: a field that is NULL (= absent) in the first
		// record. exec's `from` inferred the header from that one record,
		// the header is authoritative, and every sink dropped `note` and
		// `score` without a word — exec was the only lane that lost them.
		// The header is now the union over a bounded sample. Golden pins
		// the rows; typed lanes render an absent cell as the zero value.
		Name:     "jsonl_null_in_first_record",
		Pipeline: `{{.bin}} from jsonl {{.data}}/null_first.jsonl | {{.bin}} where -if id gt 0`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 1},
			{"id": 2, "note": "b", "score": 4},
			{"id": 3, "note": "c", "score": 2.5},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// date() of a null is an absent value, not an error: exec stopped
		// with "invalid date <nil>" on the null row (and the rows after
		// it passed through WITHOUT the field), the record program wrote
		// the text "<nil>". DuckDB's CAST(NULL) is the oracle. Typed
		// cannot hold a null time (DFC124 §3).
		Name:     "date_of_null_update",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nil_time.jsonl | {{.bin}} update -set-expr t 'date(x)' | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "x": "2023-05-15T00:13:00Z", "t": "2023-05-15T00:13:00Z"},
			{"id": 2},
			{"id": 3, "x": "2023-05-15T01:47:00Z", "t": "2023-05-15T01:47:00Z"},
		},
		Skip: map[string]string{"go-typed": "typed cannot hold a null time (DFC124 §3)", "go-parallel": "typed cannot hold a null time (DFC124 §3)"},
	},
	{
		// A comparison with a null operand is no match, quietly, in every
		// lane: exec printed "Error evaluating expression" and dropped the
		// row (exit 0); the generated filter dropped it on any error.
		Name:     "date_of_null_where",
		Pipeline: `{{.bin}} from jsonl {{.data}}/nil_time.jsonl | {{.bin}} where -if-expr 'date(x) > date("2023-01-01")' | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "x": "2023-05-15T00:13:00Z"},
			{"id": 3, "x": "2023-05-15T01:47:00Z"},
		},
		Skip: map[string]string{"go-typed": "typed cannot hold a null time (DFC124 §3)", "go-parallel": "typed cannot hold a null time (DFC124 §3)"},
	},
	{
		// The same rows behind a `_schema` header (a tee'd file): the
		// typed reader takes the struct from the header and skips the
		// line; the exec reader coerces by it. DuckDB has no notion of
		// the header and would read it as a row — skipped by name.
		Name:     "jsonl_schema_header_where",
		Pipeline: `{{.bin}} from jsonl {{.data}}/employees_schema.jsonl | {{.bin}} where -if age gt 30 | {{.bin}} include name age`,
		Ordered:  false,
		Skip:     map[string]string{"duckdb": "read_json has no notion of ssql's _schema header line"},
	},
	{
		// DFC124 §3: column types come from a SAMPLE of leading rows, not
		// the first row. v opens with `0`; the rows that must survive are
		// the fractional ones the old reader turned into 0. DuckDB's
		// sniffer samples too, so the duckdb lane is the independent
		// oracle; the typed lane samples via SampleCSVSchema.
		Name:     "int_first_row_floats_survive",
		Pipeline: `{{.bin}} from csv {{.data}}/int_first.csv | {{.bin}} where -if v gt 0.4 | {{.bin}} include t v`,
		Ordered:  false,
		Golden: []map[string]any{
			{"t": 3, "v": 2}, {"t": 1, "v": 0.5}, {"t": 2, "v": 1.5},
		},
	},
	{
		// The same fixture as TSV: the TSV reader typed each value on its
		// own until v4.91.0 (no column typing at all in exec, so a wrong
		// answer needed no late row); now it shares readRows with CSV.
		Name:     "int_first_tsv_floats_survive",
		Pipeline: `{{.bin}} from tsv {{.data}}/int_first.tsv | {{.bin}} where -if v gt 0.4 | {{.bin}} include t v`,
		Ordered:  false,
		Golden: []map[string]any{
			{"t": 3, "v": 2}, {"t": 1, "v": 0.5}, {"t": 2, "v": 1.5},
		},
	},
	{
		// `-type` on from jsonl (new in v4.91.0): exec coerces per record,
		// record codegen emits ssql.CoerceFieldTypes, typed codegen fixes
		// the struct field — one answer, five lanes.
		Name:     "jsonl_type_override_agrees",
		Pipeline: `{{.bin}} from jsonl {{.data}}/employees.jsonl -type age float -type name string | {{.bin}} where -if age gt 29.5 | {{.bin}} include name age`,
		Ordered:  false,
		Skip:     map[string]string{"duckdb": "generate sql does not translate from-stage -type overrides"},
	},
	{
		// exec `where -if` compared an int field against a fractional
		// operand by ParseInt → error → silent false, dropping every row;
		// the other lanes compare numerically. Found by the int_first case
		// (a float column whose whole numbers travel as JSON `2`).
		Name:     "where_int_field_float_operand",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} where -if age gt 29.5 | {{.bin}} include name age`,
		Ordered:  false,
	},
	{
		// Same fixture through describe: min/max/mean over v must see
		// the fractions (a truncating reader gives mean 0.6, not 0.85).
		Name:     "int_first_row_describe",
		Pipeline: `{{.bin}} from csv {{.data}}/int_first.csv | {{.bin}} describe | {{.bin}} where -if field eq v | {{.bin}} include field min max mean`,
		Ordered:  false,
		Skip:     map[string]string{"go-typed": "typed reader: describe FIELDS typed lane N/A here (see empties_*)", "go-parallel": "typed reader: describe FIELDS typed lane N/A here (see empties_*)"},
	},
	{
		// Times sort by their instant: exec's CompareAny fell back to the
		// value's %v text, so 09:00+11:00 (22:00Z) sorted after 23:30Z.
		// Typed (time.Compare) and DuckDB had it right (DFC163 §7).
		Name:     "sort_time_mixed_zones",
		Pipeline: `{{.bin}} from csv -type t time {{.data}}/zone_times.csv | {{.bin}} sort t`,
		Ordered:  true,
		Golden:   []map[string]any{{"k": 3, "t": "2026-01-01T12:00:00-05:00"}, {"k": 1, "t": "2026-01-02T09:00:00+11:00"}, {"k": 2, "t": "2026-01-01T23:30:00Z"}},
	},
	{
		// An empty cell in a column declared time is missing, as it is in
		// every other declared type (DFC124). It was an error ("" is not
		// time) until DFC163's matrix: its fixture's empty row refused
		// every cell at the source.
		Name:     "empties_declared_time",
		Pipeline: `{{.bin}} from csv -type v time {{.data}}/empty_time.csv | {{.bin}} sort k`,
		Ordered:  true,
		Golden:   []map[string]any{{"k": 1}, {"k": 2, "v": "2026-01-02T00:00:00Z"}, {"k": 3, "v": "2026-01-01T00:00:00Z"}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// DFC124: empties are absent → describe's missing/mean agree with
		// the DuckDB oracle. Typed lanes skipped: the typed reader still
		// writes zero values (DFC124 §3 — the recorded next step).
		Name:     "empties_describe",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} describe`,
		Ordered:  true,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		Name:     "empties_unpivot",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} unpivot -id id -value n -value f`,
		Ordered:  false,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// A condition on an ABSENT value is false for every operator —
		// exec's `exists && op`, SQL's NULL comparison. `gt 5` (below) cannot
		// tell: an absent n read as 0 fails it too. `ge 0` and `ne` can, and
		// record codegen failed both until it got the HasValue guard
		// (DFC128 §6g). +if negates outside the guard, so it keeps the row.
		Name:     "empties_where_absent_never_matches",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} where -if n ge 0 -if n ne 99999 | {{.bin}} include id n`,
		Ordered:  false,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// The same rule in update: row 2 has no n, so `-if n ge 0` must not
		// touch it. `tag` exists beforehand (SQL cannot add a column
		// conditionally), and the where keeps the case about update.
		Name:     "empties_update_absent_never_matches",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} update -set tag no | {{.bin}} update -if n ge 0 -set tag hit | {{.bin}} include id tag`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "tag": "hit"}, {"id": 2, "tag": "no"}, {"id": 3, "tag": "hit"}, {"id": 4, "tag": "hit"}},
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		Name:     "empties_where_negated_keeps_absent",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} where +if n ge 0 | {{.bin}} include id`,
		Ordered:  false,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// `from -empty zero` (2026-10-18): the user's word that a blank
		// is nothing to add. Row 2's n/f/b read as 0/0/false in EVERY
		// lane — the typed lanes included, which is the one way a typed
		// program reads a sheet with blank cells (the default is the
		// ReadError the cases above skip on). DuckDB lane: COALESCE over
		// the source. describe sees missing 0 and a mean pulled to zero,
		// as asked.
		Name:     "empties_zero_describe",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv -empty zero | {{.bin}} describe | {{.bin}} where -if field ne s`,
		Ordered:  true,
	},
	{
		Name:     "empties_zero_where_ge",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv -empty zero | {{.bin}} where -if n ge 0 | {{.bin}} include id n`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "n": 10}, {"id": 2, "n": 0}, {"id": 3, "n": 30}, {"id": 4, "n": 40}},
	},
	{
		Name:     "empties_zero_group_sum",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv -empty zero | {{.bin}} group-by b -sum n total -count rows`,
		Ordered:  false,
		Golden:   []map[string]any{{"b": true, "total": 50, "rows": 2}, {"b": false, "total": 30, "rows": 2}},
	},
	// Macros (DFC152): the macro flags lower to -set-expr / -if-expr with
	// -param-field bindings inside the command, so every lane runs the
	// expansion; SSQL_MACROS points each lane at the fixture file.
	{
		Name:     "macro_set_add3",
		Pipeline: `{{.bin}} from csv {{.data}}/macro_rows.csv | {{.bin}} update -set-macro s3 add3 a b c | {{.bin}} include id s3`,
		Ordered:  false,
		Env:      []string{"SSQL_MACROS={{.data}}/macros"},
		Golden:   []map[string]any{{"id": 3, "s3": 24}, {"id": 1, "s3": 6}, {"id": 4, "s3": 60}, {"id": 2, "s3": 15}},
	},
	{
		// margin's float parameters view price (float) and cost (int).
		Name:     "macro_set_margin_float_over_int",
		Pipeline: `{{.bin}} from csv {{.data}}/macro_rows.csv | {{.bin}} update -set-macro m margin price cost | {{.bin}} where -if id lt 3 | {{.bin}} include id m`,
		Ordered:  false,
		Env:      []string{"SSQL_MACROS={{.data}}/macros"},
		Golden:   []map[string]any{{"id": 1, "m": 0.2}, {"id": 2, "m": 0.05}},
	},
	{
		Name:     "macro_where_if_macro",
		Pipeline: `{{.bin}} from csv {{.data}}/macro_rows.csv | {{.bin}} where -if-macro cheap price cost | {{.bin}} include id`,
		Ordered:  false,
		Env:      []string{"SSQL_MACROS={{.data}}/macros"},
		Golden:   []map[string]any{{"id": 4}, {"id": 2}},
	},
	{
		Name:     "macro_where_negated",
		Pipeline: `{{.bin}} from csv {{.data}}/macro_rows.csv | {{.bin}} where +if-macro cheap price cost | {{.bin}} include id`,
		Ordered:  false,
		Env:      []string{"SSQL_MACROS={{.data}}/macros"},
		Golden:   []map[string]any{{"id": 3}, {"id": 1}},
	},
	{
		// -if-macro as update's clause condition, with -set-macro in the
		// same clause: two macros, two parameter sets, one environment.
		// The target is an existing column (a conditional set on a NEW
		// column has no SQL translation, by design).
		Name:     "macro_update_if_macro_set_macro",
		Pipeline: `{{.bin}} from csv {{.data}}/macro_rows.csv | {{.bin}} update -if-macro cheap price cost -set-macro a add3 a b c | {{.bin}} include id a`,
		Ordered:  false,
		Env:      []string{"SSQL_MACROS={{.data}}/macros"},
		Golden:   []map[string]any{{"id": 3, "a": 7}, {"id": 1, "a": 1}, {"id": 4, "a": 60}, {"id": 2, "a": 15}},
	},
	{
		Name:     "empties_zero_tsv_where_float",
		Pipeline: `{{.bin}} from tsv {{.data}}/empties.tsv -empty zero | {{.bin}} where -if f lt 1 | {{.bin}} include id f`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 2, "f": 0}},
	},
	{
		Name:     "empties_where_numeric",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} where -if n gt 5 | {{.bin}} include id n`,
		Ordered:  false,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// fill -default over the empties fixture: 99 is discriminating
		// (the typed reader's zero-for-empty would NOT be defaulted, so
		// typed lanes are skipped by name — DFC124 §3).
		Name:     "fill_default",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} fill -default n 99 -default s unknown | {{.bin}} include id n s`,
		Ordered:  false,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// fill -down needs an order: sorted, so the DuckDB LAST_VALUE
		// window has its ORDER BY; leading gap on row 1 gets the default.
		Name:     "fill_down_sorted",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} sort id | {{.bin}} fill -down n -down f -default f 0 | {{.bin}} include id n f`,
		Ordered:  true,
		Skip:     map[string]string{"go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// Unsorted -down: the SQL lane refuses loudly (Skip records the
		// contract); the Go lanes agree on arrival order.
		Name:     "fill_down_unsorted",
		Pipeline: `{{.bin}} from csv {{.data}}/empties.csv | {{.bin}} fill -down n | {{.bin}} include id n`,
		Ordered:  true,
		Skip:     map[string]string{"duckdb": "fill -down without a preceding sort has no SQL translation (carry order undefined) — refuses loudly by design", "go-typed": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)", "go-parallel": "typed reader refuses an empty cell in a plain field (ReadError since v4.91.0; DFC124 §3)"},
	},
	{
		// from lines: 1-based line_number + line, in file order.
		Name:     "lines_identity",
		Pipeline: `{{.bin}} from lines {{.data}}/app.log`,
		Ordered:  true,
	},
	{
		// from range (DFC154): N rows of n = 1 … N, in every lane with
		// no input file — the first cases with no fixture at all.
		Name:     "range_identity",
		Pipeline: `{{.bin}} from range 5`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 1}, {"n": 2}, {"n": 3}, {"n": 4}, {"n": 5}},
	},

	// ---- DFC155 C: int128 in every lane. Goldens are Python ints; a wide
	// one is a json.Number, the exact digits the harness keeps for every
	// lane's integers.
	{
		// The Fibonacci fold in int128 state, exact to fib(184) (183 steps;
		// the 184th is the overflow TestIntOverflowEveryLane pins).
		Name:     "cast_int128_fib_184",
		Pipeline: `{{.bin}} from range 183 | {{.bin}} window -stream-expr '{a:int128(0), b:int128(1)}' '{a:b, b:a+b}' 'b' fib | {{.bin}} sort -desc n | {{.bin}} limit 1`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 183, "fib": json.Number("127127879743834334146972278486287885163")}},
		Skip:     equivFoldDuckDBOnly(), // DuckDB computes it as a recursive CTE in HUGEINT (DFC156)
	},
	{
		// DFC155 E: a declared decimal column sums exactly to the cent
		// in every lane (the same column as a float drifts), the average
		// is a float, the extremes keep the scale.
		Name:     "money_sum_shuffled",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} group-by k -sum amt t -avg amt a -min amt lo -max amt hi | {{.bin}} sort k`,
		Ordered:  true,
		Decimals: []string{"t", "lo", "hi"},
		Golden: []map[string]any{
			{"k": "a", "t": json.Number("-4.41"), "a": -1.1025, "lo": json.Number("-5.01"), "hi": json.Number("0.3")},
			{"k": "b", "t": json.Number("12.78"), "a": 3.195, "lo": json.Number("0.1"), "hi": json.Number("12.35")},
		},
	},
	{
		// A total past 2^53 cents, exact where a float loses the cent.
		Name:     "decimal_sum_past_2_53_cents",
		Pipeline: `{{.bin}} from csv {{.data}}/big.csv -type amt decimal:2 | {{.bin}} group-by k -sum amt t`,
		Decimals: []string{"t"},
		Golden:   []map[string]any{{"k": "x", "t": json.Number("90071992547409.94")}},
	},
	{
		// resample carries a decimal or an int128 value as a float, as the
		// typed lane did (exec refused them; Ross, DFC163 §7); a missing
		// value is skipped, and so is a record with no time (an error in
		// exec, dropped by the SQL's WHERE ts IS NOT NULL, as pandas drops
		// NaT).
		Name:     "resample_wide_values_and_missing_time",
		Pipeline: `{{.bin}} from csv -type t time -type v decimal:2 -type w int128 {{.data}}/resample_wide.csv | {{.bin}} resample -time t -every 10s -value v -value w -fill linear`,
		Ordered:  true,
		Golden: []map[string]any{
			{"t": "2026-01-01T00:00:10Z", "v": 1.5, "w": 1e20},
			{"t": "2026-01-01T00:00:20Z", "v": 1.75, "w": 6.666666666666667e19},
			{"t": "2026-01-01T00:00:30Z", "v": 2, "w": 3.3333333333333336e19},
			{"t": "2026-01-01T00:00:40Z", "v": 2.25, "w": 40},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// A decimal epoch axis keeps its type, and the SQL works in exec's
		// nanoseconds: CAST(30.25 AS BIGINT) was 30, a grid point, so the
		// 30 s point took v 3 where exec, at 30.25 s, still says 1.
		Name:     "resample_decimal_axis",
		Pipeline: `{{.bin}} from csv -type e decimal:2 {{.data}}/resample_axis.csv | {{.bin}} resample -time e -every 10s -value v`,
		Ordered:  true,
		Decimals: []string{"e"},
		Golden: []map[string]any{
			{"e": json.Number("10"), "v": 1},
			{"e": json.Number("20"), "v": 1},
			{"e": json.Number("30"), "v": 1},
		},
	},
	{
		// The same over a float axis.
		Name:     "resample_float_axis_in_nanoseconds",
		Pipeline: `{{.bin}} from csv -type e float {{.data}}/resample_axis.csv | {{.bin}} resample -time e -every 10s -value v`,
		Ordered:  true,
		Golden: []map[string]any{
			{"e": 10, "v": 1},
			{"e": 20, "v": 1},
			{"e": 30, "v": 1},
		},
	},
	{
		// describe keeps an int128's extremes exact (its max of 1e20 went
		// through int64() as -9223372036854775808 in exec and record code)
		// and calls a decimal column a decimal in SQL too (it said float;
		// DFC163 §7).
		Name:     "describe_int128_and_decimal",
		Pipeline: `{{.bin}} from csv -type w int128 -type d decimal:2 {{.data}}/wide_decimal.csv | {{.bin}} describe | {{.bin}} include field type min max`,
		Golden: []map[string]any{
			{"field": "w", "type": "int", "min": -5, "max": json.Number("100000000000000000000")},
			{"field": "d", "type": "decimal", "min": -3.1, "max": 10.25},
		},
	},
	{
		// An `update -set` literal takes its column's type in every lane,
		// by one library rule (ssql.IntoColumn): a float column a DOUBLE
		// (DuckDB wrote 9.75 as the DECIMAL literal's text), a decimal
		// column its scale, rounded half away (typed refused it), an inet
		// column an address (DuckDB printed its INET struct; DFC163 §7).
		Name:     "update_set_literal_takes_the_column_type",
		Pipeline: `{{.bin}} from csv -type f float -type d decimal:2 -type ip inet {{.data}}/set_typed.csv | {{.bin}} update -set f 9.75 -set d 9.755 -set ip 10.0.0.0/8 | {{.bin}} include k f d ip | {{.bin}} sort k`,
		Ordered:  true,
		Decimals: []string{"d"},
		Golden: []map[string]any{
			{"k": 1, "f": 9.75, "d": json.Number("9.76"), "ip": "10.0.0.0/8"},
			{"k": 2, "f": 9.75, "d": json.Number("9.76"), "ip": "10.0.0.0/8"},
		},
	},
	{
		// …and a json column the literal's JSON: record codegen wrote the
		// text "[1]" (a json column has no SQL translation yet).
		Name:     "update_set_literal_into_json",
		Pipeline: `{{.bin}} from csv -type j json {{.data}}/set_typed.csv | {{.bin}} update -set j [1] | {{.bin}} include k j | {{.bin}} sort k`,
		Ordered:  true,
		Golden: []map[string]any{
			{"k": 1, "j": []any{1}},
			{"k": 2, "j": []any{1}},
		},
		Skip: equivNoSQL("a declared json column has no SQL translation yet"),
	},
	{
		// -set-field copies a decimal as a decimal (the header called the
		// copy a string, and 2.75's copy of 0.50 came out 0.5), and
		// bucket() of a decimal epoch is exact at its scale and floors
		// toward −∞: -0.49 is in the bucket of -1, as exprfn.SnapNanos
		// floors an int (SQL's ts − (ts % n) gave 0; DFC163 §7).
		Name:     "decimal_set_field_and_bucket",
		Pipeline: `{{.bin}} from csv -type amt decimal:2 {{.data}}/fractions.csv | {{.bin}} update -set-field c amt | {{.bin}} update -set-bucket b amt 1s | {{.bin}} sort k`,
		Ordered:  true,
		Decimals: []string{"amt", "c", "b"},
		Golden: []map[string]any{
			{"k": "a", "amt": json.Number("2.75"), "c": json.Number("2.75"), "b": json.Number("2")},
			{"k": "b", "amt": json.Number("-2.75"), "c": json.Number("-2.75"), "b": json.Number("-3")},
			{"k": "c", "amt": json.Number("-0.49"), "c": json.Number("-0.49"), "b": json.Number("-1")},
			{"k": "d", "amt": json.Number("0.5"), "c": json.Number("0.5"), "b": json.Number("0")},
		},
	},
	{
		// An int epoch floors toward −∞ in SQL too: -3 s is in the bucket
		// of -86400 (a day), where ts − (ts % n) said 0.
		Name:     "bucket_negative_epoch_floors",
		Pipeline: `{{.bin}} from csv {{.data}}/fractions.csv | {{.bin}} update -set-expr s 'int(amt * 100)' | {{.bin}} update -set-bucket b s 24h | {{.bin}} include k s b | {{.bin}} sort k`,
		Ordered:  true,
		Golden: []map[string]any{
			{"k": "a", "s": 275, "b": 0},
			{"k": "b", "s": -275, "b": -86400},
			{"k": "c", "s": -49, "b": -86400},
			{"k": "d", "s": 50, "b": 0},
		},
	},
	{
		// Text cast to decimal:2 rounds half away from zero in every lane
		// (12.345 → 12.35, -5.005 → -5.01, 0.125 → 0.13).
		Name:     "cast_decimal_rounds",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv | {{.bin}} cast -type amt string | {{.bin}} cast -type amt decimal:2 | {{.bin}} sort amt k`,
		Ordered:  true,
		Decimals: []string{"amt"},
		Golden:   []map[string]any{{"k": "a", "amt": json.Number("-5.01")}, {"k": "a", "amt": json.Number("0.1")}, {"k": "b", "amt": json.Number("0.1")}, {"k": "b", "amt": json.Number("0.13")}, {"k": "a", "amt": json.Number("0.2")}, {"k": "b", "amt": json.Number("0.2")}, {"k": "a", "amt": json.Number("0.3")}, {"k": "b", "amt": json.Number("12.35")}},
	},
	{
		// A float becomes a decimal by its shortest spelling, rounded half
		// away from zero: 9.995 → 10.00 although its binary value is
		// 9.99499…. (Not 1e23: Postgres spells that double
		// 9.999999999999999e+22 — it round-trips, but its shortest-digits
		// search excludes the interval's edge, where 1e23 sits.)
		// DuckDB's and DataFusion's own DOUBLE → DECIMAL casts round the
		// binary value (DataFusion's by multiplying in floating point:
		// 1.2345678901234567e16 gave …567.74); Postgres converts through
		// the text, as ssql does, and is the Golden's independent check.
		Name:     "cast_float_to_decimal_ties",
		Pipeline: `{{.bin}} from csv {{.data}}/float_ties.csv | {{.bin}} cast -type v decimal:2 | {{.bin}} sort k`,
		Ordered:  true,
		Decimals: []string{"v"},
		Golden:   []map[string]any{{"k": "a", "v": json.Number("-10")}, {"k": "b", "v": json.Number("10")}, {"k": "c", "v": json.Number("-0.01")}, {"k": "d", "v": json.Number("2.68")}, {"k": "e", "v": json.Number("12345678901234568")}, {"k": "f", "v": json.Number("-3300000000000000000000")}, {"k": "g", "v": json.Number("0")}},
	},
	{
		// The same rule for decimal(x, scale) in an expression; 1.5e-6 is
		// a tie at scale 6 (0.0000015 → 0.000002; the binary value rounds
		// down).
		Name:     "decimal_func_float_ties",
		Pipeline: `{{.bin}} from csv {{.data}}/float_ties.csv | {{.bin}} update -set-expr d 'decimal(v, 6)' | {{.bin}} include k d | {{.bin}} sort k`,
		Ordered:  true,
		Decimals: []string{"d"},
		Golden:   []map[string]any{{"k": "a", "d": json.Number("-9.995")}, {"k": "b", "d": json.Number("9.995")}, {"k": "c", "d": json.Number("-0.005")}, {"k": "d", "d": json.Number("2.675")}, {"k": "e", "d": json.Number("12345678901234568")}, {"k": "f", "d": json.Number("-3300000000000000000000")}, {"k": "g", "d": json.Number("0.000002")}},
	},
	{
		// `*` adds the scales (2 + 3 → 5, exact); round(x, 2) brings cents back.
		Name:     "decimal_mul_scale",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} update -set-expr x 'amt * decimal("1.075")' -set-expr y 'round(amt * decimal("1.075"), 2)' | {{.bin}} sort amt k | {{.bin}} include k amt x y`,
		Ordered:  true,
		Decimals: []string{"amt", "x", "y"},
		Golden:   []map[string]any{{"k": "a", "amt": json.Number("-5.01"), "x": json.Number("-5.38575"), "y": json.Number("-5.39")}, {"k": "a", "amt": json.Number("0.1"), "x": json.Number("0.1075"), "y": json.Number("0.11")}, {"k": "b", "amt": json.Number("0.1"), "x": json.Number("0.1075"), "y": json.Number("0.11")}, {"k": "b", "amt": json.Number("0.13"), "x": json.Number("0.13975"), "y": json.Number("0.14")}, {"k": "a", "amt": json.Number("0.2"), "x": json.Number("0.215"), "y": json.Number("0.22")}, {"k": "b", "amt": json.Number("0.2"), "x": json.Number("0.215"), "y": json.Number("0.22")}, {"k": "a", "amt": json.Number("0.3"), "x": json.Number("0.3225"), "y": json.Number("0.32")}, {"k": "b", "amt": json.Number("12.35"), "x": json.Number("13.27625"), "y": json.Number("13.28")}},
	},
	{
		// `/` is a float, a float literal beside a decimal makes a float,
		// string() keeps the scale's digits.
		Name:     "decimal_div_float_string",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} update -set-expr r 'amt / 4' -set-expr p 'amt + 0.5' -set-expr s 'string(amt)' | {{.bin}} sort amt k | {{.bin}} include k amt r p s`,
		Ordered:  true,
		Decimals: []string{"amt"},
		Golden:   []map[string]any{{"k": "a", "amt": json.Number("-5.01"), "r": -1.2525, "p": -4.51, "s": "-5.01"}, {"k": "a", "amt": json.Number("0.1"), "r": 0.025, "p": 0.6, "s": "0.10"}, {"k": "b", "amt": json.Number("0.1"), "r": 0.025, "p": 0.6, "s": "0.10"}, {"k": "b", "amt": json.Number("0.13"), "r": 0.0325, "p": 0.63, "s": "0.13"}, {"k": "a", "amt": json.Number("0.2"), "r": 0.05, "p": 0.7, "s": "0.20"}, {"k": "b", "amt": json.Number("0.2"), "r": 0.05, "p": 0.7, "s": "0.20"}, {"k": "a", "amt": json.Number("0.3"), "r": 0.075, "p": 0.8, "s": "0.30"}, {"k": "b", "amt": json.Number("12.35"), "r": 3.0875, "p": 12.85, "s": "12.35"}},
	},
	{
		// A flag literal and an expression literal both compare exactly.
		Name:     "decimal_compare_sort_where",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} where -if amt gt 0.15 | {{.bin}} where -if-expr 'amt < decimal("12")' | {{.bin}} sort -desc amt k`,
		Ordered:  true,
		Decimals: []string{"amt"},
		Golden:   []map[string]any{{"k": "a", "amt": json.Number("0.3")}, {"k": "b", "amt": json.Number("0.2")}, {"k": "a", "amt": json.Number("0.2")}}, // -desc applies to every field of the clause
	},
	{
		// A decimal is a group key (one scale per column).
		Name:     "decimal_groupby_key",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} group-by amt -count n | {{.bin}} sort amt`,
		Ordered:  true,
		Decimals: []string{"amt"},
		Golden:   []map[string]any{{"amt": json.Number("-5.01"), "n": 1}, {"amt": json.Number("0.1"), "n": 2}, {"amt": json.Number("0.13"), "n": 1}, {"amt": json.Number("0.2"), "n": 2}, {"amt": json.Number("0.3"), "n": 1}, {"amt": json.Number("12.35"), "n": 1}},
	},
	{
		// A decimal:2 key joins an integer key exactly (5.00 is 5); 2.50
		// matches nothing. The left's spelling of the key is kept.
		Name:     "decimal_join_key",
		Pipeline: `{{.bin}} from csv {{.data}}/dec.csv -type id decimal:2 | {{.bin}} join {{.data}}/ids.csv -on id id | {{.bin}} sort id`,
		Ordered:  true,
		Decimals: []string{"id"},
		Golden:   []map[string]any{{"id": json.Number("1"), "amt": "x", "n": "one"}, {"id": json.Number("5"), "amt": "y", "n": "five"}},
	},
	{
		// Running and sliding window sums of a decimal column keep the scale.
		Name:     "window_decimal_sum",
		Pipeline: `{{.bin}} from range 5 | {{.bin}} cast -type n decimal:2 | {{.bin}} window -order n -sum n run | {{.bin}} window -order n -sum n s2 -preceding 1 | {{.bin}} sort n`,
		Ordered:  true,
		Decimals: []string{"n", "run", "s2"},
		Golden: []map[string]any{
			{"n": json.Number("1"), "run": json.Number("1"), "s2": json.Number("1")},
			{"n": json.Number("2"), "run": json.Number("3"), "s2": json.Number("3")},
			{"n": json.Number("3"), "run": json.Number("6"), "s2": json.Number("5")},
			{"n": json.Number("4"), "run": json.Number("10"), "s2": json.Number("7")},
			{"n": json.Number("5"), "run": json.Number("15"), "s2": json.Number("9")},
		},
	},
	{
		// round to places, floor, ceil and trunc are decimals (scale n / 0);
		// int() truncates toward zero in every lane.
		Name:     "decimal_round_floor_ceil",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} update -set-expr r 'round(amt, 1)' -set-expr f 'floor(amt)' -set-expr c 'ceil(amt)' -set-expr t 'trunc(amt)' -set-expr i 'int(amt)' | {{.bin}} sort amt k | {{.bin}} include k amt r f c t i`,
		Ordered:  true,
		Decimals: []string{"amt", "r", "f", "c", "t"},
		Golden:   []map[string]any{{"k": "a", "amt": json.Number("-5.01"), "r": json.Number("-5"), "f": json.Number("-6"), "c": json.Number("-5"), "t": json.Number("-5"), "i": -5}, {"k": "a", "amt": json.Number("0.1"), "r": json.Number("0.1"), "f": json.Number("0"), "c": json.Number("1"), "t": json.Number("0"), "i": 0}, {"k": "b", "amt": json.Number("0.1"), "r": json.Number("0.1"), "f": json.Number("0"), "c": json.Number("1"), "t": json.Number("0"), "i": 0}, {"k": "b", "amt": json.Number("0.13"), "r": json.Number("0.1"), "f": json.Number("0"), "c": json.Number("1"), "t": json.Number("0"), "i": 0}, {"k": "a", "amt": json.Number("0.2"), "r": json.Number("0.2"), "f": json.Number("0"), "c": json.Number("1"), "t": json.Number("0"), "i": 0}, {"k": "b", "amt": json.Number("0.2"), "r": json.Number("0.2"), "f": json.Number("0"), "c": json.Number("1"), "t": json.Number("0"), "i": 0}, {"k": "a", "amt": json.Number("0.3"), "r": json.Number("0.3"), "f": json.Number("0"), "c": json.Number("1"), "t": json.Number("0"), "i": 0}, {"k": "b", "amt": json.Number("12.35"), "r": json.Number("12.4"), "f": json.Number("12"), "c": json.Number("13"), "t": json.Number("12"), "i": 12}},
	},
	{
		// The scale survives a hop between stages (the header carries it).
		Name:     "decimal_schema_header_hop",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} sort amt k | {{.bin}} limit 3 | {{.bin}} group-by -sum amt t`,
		Decimals: []string{"t"},
		Golden:   []map[string]any{{"t": json.Number("-4.81")}},
	},
	{
		// group-by -sum of int64 past 2^63 is an int128, DuckDB's HUGEINT.
		Name:     "sum_int64_widens",
		Pipeline: `{{.bin}} from range 2 -start 9223372036854775806 | {{.bin}} group-by -sum n t`,
		Golden:   []map[string]any{{"t": json.Number("18446744073709551613")}},
	},
	{
		Name:     "window_sum_widens",
		Pipeline: `{{.bin}} from range 2 -start 9223372036854775806 | {{.bin}} window -sum n t -order n | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": int64(9223372036854775806), "t": json.Number("9223372036854775806")},
			{"n": int64(9223372036854775807), "t": json.Number("18446744073709551613")},
		},
	},
	{
		Name:     "expr_sum_widens",
		Pipeline: `{{.bin}} from range 2 -start 9223372036854775806 | {{.bin}} update -set-expr k 1 | {{.bin}} group-by k -expr 'sum(n)' t`,
		Golden:   []map[string]any{{"k": 1, "t": json.Number("18446744073709551613")}},
		Skip:     equivNoSQL("group-by -expr has no SQL translation"),
	},
	{
		Name:     "pivot_sum_widens",
		Pipeline: `{{.bin}} from range 2 -start 9223372036854775806 | {{.bin}} update -set-expr d '"a"' -set-expr q '"x"' | {{.bin}} pivot -row d -col q -val n -func sum`,
		Golden:   []map[string]any{{"d": "a", "x": json.Number("18446744073709551613")}},
		Skip:     equivNoSQL("pivot has no SQL translation"),
	},
	{
		// -avg of integers is a float of the exact int128 sum: 2^62 and
		// 2^62 + 2^12 average to 2^62 + 2^11, which float64 holds exactly,
		// so DuckDB's DOUBLE agrees to the digit.
		Name:     "int128_avg_exact",
		Pipeline: `{{.bin}} from range 2 -start 4611686018427387904 -step 4096 | {{.bin}} group-by -avg n a`,
		Golden:   []map[string]any{{"a": 4611686018427389952.0}},
	},
	{
		// A CSV literal past int64 types its column int128 in every lane
		// (DuckDB's sniffer would have made it DOUBLE: the column is declared).
		Name:     "wide_literal_csv_column",
		Pipeline: `{{.bin}} from csv {{.data}}/wide.csv | {{.bin}} where -if id gt 1 | {{.bin}} sort -desc id -desc v`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": json.Number("123456789012345678901234567890"), "v": 1},
			{"id": 5, "v": 3},
			{"id": 5, "v": 2},
		},
	},
	{
		Name:     "int128_compare_where",
		Pipeline: `{{.bin}} from csv {{.data}}/wide.csv | {{.bin}} where -if-expr 'id > int128("9223372036854775808")' | {{.bin}} include id`,
		Golden:   []map[string]any{{"id": json.Number("123456789012345678901234567890")}},
	},
	{
		Name:     "int128_groupby_key",
		Pipeline: `{{.bin}} from csv {{.data}}/wide.csv | {{.bin}} group-by id -count c | {{.bin}} sort -desc id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": json.Number("123456789012345678901234567890"), "c": 1}, {"id": 5, "c": 2}},
	},
	{
		// An int128 key beside an int64 key joins exactly.
		Name:     "int128_join_key",
		Pipeline: `{{.bin}} from csv {{.data}}/wide.csv | {{.bin}} join <({{.bin}} from range 6) -on id n | {{.bin}} sort v`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 5, "v": 2, "n": 5}, {"id": 5, "v": 3, "n": 5}},
	},
	{
		// A list element past int64 is exact through a path and arithmetic.
		Name:     "int128_json_nested_path",
		Pipeline: `{{.bin}} from jsonl {{.data}}/wide.jsonl | {{.bin}} update -set-expr x 'xs[1] * 2' | {{.bin}} include id x | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "x": json.Number("246913578024691357802")}, {"id": 2, "x": 6}},
		Skip:     equivNoSQL("DuckDB's JSON reader reads a list element past int64 as DOUBLE"),
	},
	{
		// int128 beside a float is a float64 (DuckDB widens HUGEINT + 0.5 to
		// DECIMAL(38,1) instead: the documented divergence, DFC155 §7).
		Name:     "int128_to_float_mix",
		Pipeline: `{{.bin}} from csv {{.data}}/wide.csv | {{.bin}} update -set-expr f 'id + 0.5' | {{.bin}} include id f | {{.bin}} sort -desc id`,
		Golden: []map[string]any{
			{"id": json.Number("123456789012345678901234567890"), "f": 1.2345678901234568e+29},
			{"id": 5, "f": 5.5},
			{"id": 5, "f": 5.5},
		},
		Skip: equivNoSQL("HUGEINT + 0.5 is a DECIMAL(38,1) in DuckDB, a float64 in ssql"),
	},
	{
		// N is a count; -start/-step say what the rows hold (a negative
		// step too); -field names the column in every lane (the typed
		// struct is rendered inline, not a fixed typed.N).
		Name:     "range_start_step_field",
		Pipeline: `{{.bin}} from range 4 -start 10 -step -3 -field i | {{.bin}} sort -desc i`,
		Ordered:  true,
		Golden:   []map[string]any{{"i": 10}, {"i": 7}, {"i": 4}, {"i": 1}},
	},
	{
		// Every other column is an expression on n: cycling categories
		// and a shaped series, filtered — the fixture-as-pipeline shape.
		Name:     "range_expr_shapes",
		Pipeline: `{{.bin}} from range 6 -start 0 | {{.bin}} update -set-expr k 'n % 3' -set-expr sq 'n * n' | {{.bin}} where -if k ne 1 | {{.bin}} sort n`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 0, "k": 0, "sq": 0}, {"n": 2, "k": 2, "sq": 4}, {"n": 3, "k": 0, "sq": 9}, {"n": 5, "k": 2, "sq": 25}},
	},
	{
		// N = 0: empty in every lane (Postgres's inclusive
		// generate_series needs the WHERE false guard).
		Name:     "range_zero_rows",
		Pipeline: `{{.bin}} from range 0 | {{.bin}} update -set-expr sq 'n * n'`,
		Golden:   []map[string]any{},
	},
	{
		// A date spine: the calendar functions compose with the generator.
		Name:     "range_date_spine",
		Pipeline: `{{.bin}} from range 3 -start 0 | {{.bin}} update -set-expr day 'date_add(date("2026-01-01"), n, "day")' | {{.bin}} sort n`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 0, "day": "2026-01-01T00:00:00Z"}, {"n": 1, "day": "2026-01-02T00:00:00Z"}, {"n": 2, "day": "2026-01-03T00:00:00Z"}},
	},
	{
		// hash(n[, seed]) (DFC154 §6): one 32-bit mix in every lane — the
		// Go lanes through exprfn.Hash, SQL through the same arithmetic
		// with xor per dialect. Golden from an independent Python
		// implementation; a negative n, a negated literal seed and a
		// column seed are the shapes the SQL renders differently.
		Name:     "hash_every_lane",
		Pipeline: `{{.bin}} from range 5 -start -2 | {{.bin}} update -set-expr h 'hash(n)' -set-expr h7 'hash(n, 7)' -set-expr hm 'hash(n, -3) % 100' -set-expr hn 'hash(n, n)' | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": -2, "h": 3531918615, "h7": 558192479, "hm": 63, "hn": 2052500106},
			{"n": -1, "h": 261369915, "h7": 1190723808, "hm": 52, "hn": 261369915},
			{"n": 0, "h": 261369915, "h7": 1190723808, "hm": 52, "hn": 261369915},
			{"n": 1, "h": 3531918615, "h7": 558192479, "hm": 63, "hn": 2052500106},
			{"n": 2, "h": 2840856084, "h7": 4045084947, "hm": 22, "hn": 3877102822},
		},
	},
	{
		// The digests: each engine's own md5/sha256, hex where the engine
		// returns bytes. Golden from Python's hashlib.
		Name:     "expr_digests",
		Pipeline: `{{.bin}} from range 2 | {{.bin}} update -set-expr m 'md5(string(n))' -set-expr s 'sha256(string(n))' | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": 1, "m": "c4ca4238a0b923820dcc509a6f75849b", "s": "6b86b273ff34fce19d6b804eff5a3f5747ada4eaa22f1d49c01e52ddb7875b4b"},
			{"n": 2, "m": "c81e728d9d4c2f636f067f89cc14862c", "s": "d4735e3a265e16eee03f59718b9b5d03019c07d8b6c51f90da3a666eec13ab35"},
		},
	},
	{
		Name:     "expr_sha1",
		Pipeline: `{{.bin}} from range 2 | {{.bin}} update -set-expr s 'sha1(string(n))' | {{.bin}} sort n`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 1, "s": "356a192b7913b04c54574d18c28d46e6395428ab"}, {"n": 2, "s": "da4b9237bacccdf19c0760cab7aec4a8359010b0"}},
		Skip:     map[string]string{"postgres": "Postgres has sha1 only through pgcrypto: generate sql refuses by design"},
	},
	{
		// DFC162: an inet column sorts in the engines' order (family, network,
		// prefix length, address), never as text: 9.0.0.1 before 10.0.0.0/8,
		// ::1.2.3.4 between ::1 and ::ffff:1.2.3.4. Golden from Python's
		// ipaddress with the engines' text rules (scratch inet_golden.py).
		Name:     "inet_cast_sort",
		Pipeline: `{{.bin}} from csv {{.data}}/ips.csv | {{.bin}} cast -type ip inet | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "9.0.0.1", "n": 4},
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.9", "n": 12},
			{"ip": "192.168.0.2", "n": 1},
			{"ip": "::1", "n": 9},
			{"ip": "::1", "n": 13},
			{"ip": "::1.2.3.4", "n": 3},
			{"ip": "::ffff:1.2.3.4", "n": 11},
			{"ip": "2001:db8::1", "n": 5},
			{"ip": "fe80::1", "n": 7},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "inet_sort_desc",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} sort -desc ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "fe80::1", "n": 7},
			{"ip": "2001:db8::1", "n": 5},
			{"ip": "::ffff:1.2.3.4", "n": 11},
			{"ip": "::1.2.3.4", "n": 3},
			{"ip": "::1", "n": 13},
			{"ip": "::1", "n": 9},
			{"ip": "192.168.0.2", "n": 1},
			{"ip": "10.0.0.9", "n": 12},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "9.0.0.1", "n": 4},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "inet_top",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} top 3 -field ip`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "fe80::1", "n": 7},
			{"ip": "2001:db8::1", "n": 5},
			{"ip": "::ffff:1.2.3.4", "n": 11},
		},
		Skip: equivInetPending(),
	},
	{
		// The literal is read as an address, in the field's order.
		Name:     "inet_where_literal_lt",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} where -if ip lt 10.0.0.1 | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "9.0.0.1", "n": 4},
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.1/24", "n": 6},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "inet_where_prefix_literal",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} where -if ip ge 10.0.0.0/8 -if ip lt 11.0.0.0 | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.9", "n": 12},
		},
		Skip: equivInetPending(),
	},
	{
		// 10.0.0.1 and 10.0.0.1/32 are one key, ::1 and 0:0:0:0:0:0:0:1 one key;
		// 10.0.0.1/24 is another (host bits are kept).
		Name:     "inet_groupby_key_spellings",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} group-by ip -count c -min n lo -max n hi | {{.bin}} sort ip`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "9.0.0.1", "c": 1, "lo": 4, "hi": 4},
			{"ip": "10.0.0.0/8", "c": 1, "lo": 10, "hi": 10},
			{"ip": "10.0.0.0/16", "c": 1, "lo": 2, "hi": 2},
			{"ip": "10.0.0.1/24", "c": 1, "lo": 6, "hi": 6},
			{"ip": "10.0.0.1", "c": 2, "lo": 8, "hi": 14},
			{"ip": "10.0.0.9", "c": 1, "lo": 12, "hi": 12},
			{"ip": "192.168.0.2", "c": 1, "lo": 1, "hi": 1},
			{"ip": "::1", "c": 2, "lo": 9, "hi": 13},
			{"ip": "::1.2.3.4", "c": 1, "lo": 3, "hi": 3},
			{"ip": "::ffff:1.2.3.4", "c": 1, "lo": 11, "hi": 11},
			{"ip": "2001:db8::1", "c": 1, "lo": 5, "hi": 5},
			{"ip": "fe80::1", "c": 1, "lo": 7, "hi": 7},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "inet_extremes",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} group-by -min ip lo -max ip hi -count c`,
		Golden: []map[string]any{
			{"lo": "9.0.0.1", "hi": "fe80::1", "c": 14},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "inet_distinct_spellings",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} include ip | {{.bin}} distinct | {{.bin}} sort ip`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "9.0.0.1"},
			{"ip": "10.0.0.0/8"},
			{"ip": "10.0.0.0/16"},
			{"ip": "10.0.0.1/24"},
			{"ip": "10.0.0.1"},
			{"ip": "10.0.0.9"},
			{"ip": "192.168.0.2"},
			{"ip": "::1"},
			{"ip": "::1.2.3.4"},
			{"ip": "::ffff:1.2.3.4"},
			{"ip": "2001:db8::1"},
			{"ip": "fe80::1"},
		},
		Skip: equivInetPending(),
	},
	{
		// The right side spells the keys differently (10.0.0.9/32, ::0:1).
		Name:     "inet_join_key_spellings",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} join <({{.bin}} from csv -type ip inet {{.data}}/ips_right.csv) -on ip ip | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "10.0.0.0/8", "n": 10, "host": "net"},
			{"ip": "10.0.0.9", "n": 12, "host": "gw"},
			{"ip": "::1", "n": 9, "host": "lo"},
			{"ip": "::1", "n": 13, "host": "lo"},
			{"ip": "2001:db8::1", "n": 5, "host": "web"},
		},
		Skip: equivInetPending(),
	},
	{
		// Back to text: the canonical spelling, sorted as text.
		Name:     "inet_cast_to_string",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} cast -type ip string | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.9", "n": 12},
			{"ip": "192.168.0.2", "n": 1},
			{"ip": "2001:db8::1", "n": 5},
			{"ip": "9.0.0.1", "n": 4},
			{"ip": "::1", "n": 9},
			{"ip": "::1", "n": 13},
			{"ip": "::1.2.3.4", "n": 3},
			{"ip": "::ffff:1.2.3.4", "n": 11},
			{"ip": "fe80::1", "n": 7},
		},
		Skip: equivInetPending(),
	},
	{
		// DFC162: the IP functions over text, Golden from Python's ipaddress;
		// ipint of fe80::1 is negative (two's complement), ipnet an inet.
		Name:     "expr_ip_functions",
		Pipeline: `{{.bin}} from csv {{.data}}/ips.csv | {{.bin}} update -set-expr c 'ip(ip)' -set-expr f 'ipfamily(ip)' -set-expr i 'ipint(ip)' -set-expr net 'ipnet(ip, 8)' -set-expr in10 'ipin(ip, "10.0.0.0/8")' | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "192.168.0.2", "n": 1, "c": "192.168.0.2", "f": 4, "i": 3232235522, "net": "192.0.0.0/8", "in10": false},
			{"ip": "10.0.0.0/16", "n": 2, "c": "10.0.0.0/16", "f": 4, "i": 167772160, "net": "10.0.0.0/8", "in10": true},
			{"ip": "::1.2.3.4", "n": 3, "c": "::1.2.3.4", "f": 6, "i": 16909060, "net": "::/8", "in10": false},
			{"ip": "9.0.0.1", "n": 4, "c": "9.0.0.1", "f": 4, "i": 150994945, "net": "9.0.0.0/8", "in10": false},
			{"ip": "2001:DB8::1", "n": 5, "c": "2001:db8::1", "f": 6, "i": json.Number("42540766411282592856903984951653826561"), "net": "2000::/8", "in10": false},
			{"ip": "10.0.0.1/24", "n": 6, "c": "10.0.0.1/24", "f": 4, "i": 167772161, "net": "10.0.0.0/8", "in10": true},
			{"ip": "fe80::1", "n": 7, "c": "fe80::1", "f": 6, "i": json.Number("-1993841993677373809355710590420516863"), "net": "fe00::/8", "in10": false},
			{"ip": "10.0.0.1", "n": 8, "c": "10.0.0.1", "f": 4, "i": 167772161, "net": "10.0.0.0/8", "in10": true},
			{"ip": "0:0:0:0:0:0:0:1", "n": 9, "c": "::1", "f": 6, "i": 1, "net": "::/8", "in10": false},
			{"ip": "10.0.0.0/8", "n": 10, "c": "10.0.0.0/8", "f": 4, "i": 167772160, "net": "10.0.0.0/8", "in10": true},
			{"ip": "::ffff:1.2.3.4", "n": 11, "c": "::ffff:1.2.3.4", "f": 6, "i": 281470698652420, "net": "::/8", "in10": false},
			{"ip": "10.0.0.9", "n": 12, "c": "10.0.0.9", "f": 4, "i": 167772169, "net": "10.0.0.0/8", "in10": true},
			{"ip": "::1", "n": 13, "c": "::1", "f": 6, "i": 1, "net": "::/8", "in10": false},
			{"ip": "10.0.0.1/32", "n": 14, "c": "10.0.0.1", "f": 4, "i": 167772161, "net": "10.0.0.0/8", "in10": true},
		},
		Skip: equivInetPending(),
	},
	{
		// ipkey's text order is inet's order.
		Name:     "expr_ipkey_sorts_like_inet",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} update -set-expr k 'ipkey(ip)' | {{.bin}} sort k n | {{.bin}} include ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "9.0.0.1", "n": 4},
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.9", "n": 12},
			{"ip": "192.168.0.2", "n": 1},
			{"ip": "::1", "n": 9},
			{"ip": "::1", "n": 13},
			{"ip": "::1.2.3.4", "n": 3},
			{"ip": "::ffff:1.2.3.4", "n": 11},
			{"ip": "2001:db8::1", "n": 5},
			{"ip": "fe80::1", "n": 7},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "expr_ipnet_groupby",
		Pipeline: `{{.bin}} from csv {{.data}}/ips.csv | {{.bin}} update -set-expr net 'ipnet(ip, 8)' | {{.bin}} group-by net -count c | {{.bin}} sort net`,
		Ordered:  true,
		Golden: []map[string]any{
			{"net": "9.0.0.0/8", "c": 1},
			{"net": "10.0.0.0/8", "c": 6},
			{"net": "192.0.0.0/8", "c": 1},
			{"net": "::/8", "c": 4},
			{"net": "2000::/8", "c": 1},
			{"net": "fe00::/8", "c": 1},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "expr_ipin_where",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} where -if-expr 'ipin(ip, "10.0.0.0/8") and ip != "10.0.0.0/8"' | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.9", "n": 12},
		},
		Skip: equivInetPending(),
	},
	{
		Name:     "expr_isip_guard",
		Pipeline: `{{.bin}} from csv {{.data}}/ips.csv | {{.bin}} update -set-expr a 'isip(string(n) + ".0.0.1")' -set-expr b 'isip("x" + string(n))' | {{.bin}} group-by a b -count c`,
		Golden: []map[string]any{
			{"a": true, "b": false, "c": 14},
		},
		Skip: equivInetPending(),
	},
	{
		// inet(x) retypes the column, so the next stage sorts addresses, not text
		// (the header said string until 2026-11-04).
		Name:     "expr_inet_ctor_sorts",
		Pipeline: `{{.bin}} from csv {{.data}}/ips.csv | {{.bin}} update -set-expr ip 'inet(ip)' | {{.bin}} sort ip n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "9.0.0.1", "n": 4},
			{"ip": "10.0.0.0/8", "n": 10},
			{"ip": "10.0.0.0/16", "n": 2},
			{"ip": "10.0.0.1/24", "n": 6},
			{"ip": "10.0.0.1", "n": 8},
			{"ip": "10.0.0.1", "n": 14},
			{"ip": "10.0.0.9", "n": 12},
			{"ip": "192.168.0.2", "n": 1},
			{"ip": "::1", "n": 9},
			{"ip": "::1", "n": 13},
			{"ip": "::1.2.3.4", "n": 3},
			{"ip": "::ffff:1.2.3.4", "n": 11},
			{"ip": "2001:db8::1", "n": 5},
			{"ip": "fe80::1", "n": 7},
		},
		Skip: equivInetPending(),
	},
	{
		// top on a type that is not cmp.Ordered: typed codegen emitted
		// typed.TopBy for a decimal or a time column, which did not
		// compile, until goCompareSrc (2026-11-04, found by DFC162's
		// inet work).
		Name:     "top_decimal_field",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} top 2 -field amt`,
		Ordered:  true,
		Golden:   []map[string]any{{"k": "b", "amt": json.Number("12.35")}, {"k": "a", "amt": json.Number("0.3")}},
		Decimals: []string{"amt"},
	},
	{
		Name:     "top_time_field",
		Pipeline: `{{.bin}} from csv {{.data}}/mixed_times.csv -type ts time | {{.bin}} top 2 -field ts`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 1, "ts": "2026-03-01T00:00:00Z"}, {"id": 3, "ts": "2026-02-01T00:00:00Z"}},
	},
	{
		// One clause's new columns come out in the order the flags were
		// written, in every lane (the harness checks column order against
		// exec, and SQL writes the SELECT list as typed). Exec grouped them
		// by function and record codegen put -lag-default first until
		// 2026-11-05 (DFC163 §6.5).
		Name:     "window_columns_in_written_order",
		Pipeline: `{{.bin}} from csv {{.data}}/ids.csv | {{.bin}} window -order id -first n f -lag-default id 1 0 pd -row-number rn -sum id s -max id m | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "n": "one", "f": "one", "pd": 0, "rn": 1, "s": 1, "m": 1},
			{"id": 5, "n": "five", "f": "one", "pd": 1, "rn": 2, "s": 6, "m": 5},
		},
	},
	{
		// The streaming form keeps the written order too: it applied the
		// leads after every other result (DFC163 §6.5).
		Name:     "window_presorted_columns_in_written_order",
		Pipeline: `{{.bin}} from csv {{.data}}/ids.csv | {{.bin}} sort id | {{.bin}} window -presorted -order id -lead-default id 1 0 nx -sum id s -lag-default id 1 0 pd`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "n": "one", "nx": 5, "s": 1, "pd": 0},
			{"id": 5, "n": "five", "nx": 0, "s": 6, "pd": 1},
		},
	},
	{
		// int128() of a decimal truncates toward zero, as int() does; it
		// was an error in every lane until DFC163 §6.5 (Ross, 2026-11-05).
		// SQL: CAST of a DECIMAL rounds, so trunc first.
		Name:     "expr_int128_of_decimal_truncates",
		Pipeline: `{{.bin}} from csv {{.data}}/fractions.csv -type amt decimal:2 | {{.bin}} update -set-expr w 'int128(amt)' -set-expr i 'int(amt)' | {{.bin}} include k amt w i`,
		Golden: []map[string]any{
			{"k": "b", "amt": json.Number("-2.75"), "w": -2, "i": -2},
			{"k": "d", "amt": json.Number("0.5"), "w": 0, "i": 0},
			{"k": "a", "amt": json.Number("2.75"), "w": 2, "i": 2},
			{"k": "c", "amt": json.Number("-0.49"), "w": 0, "i": 0},
		},
		Decimals: []string{"amt"},
	},
	{
		// Found by DFC163's domain lint: `-type ts string` over a time
		// column wrote Go's Time.String ("2026-01-31 12:00:00 +0000 UTC")
		// in exec, the switch in coerceValue having no time arm. A time's
		// text is RFC 3339, in its own offset, as `cast -type ts string`.
		Name:     "jsonl_type_time_as_string",
		Pipeline: `{{.bin}} from jsonl -type ts string {{.data}}/times_sydney.jsonl | {{.bin}} include id ts | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "ts": "2026-01-04T23:30:00Z"},
			{"id": 2, "ts": "2026-01-05T10:30:00+11:00"},
			{"id": 3, "ts": "2026-01-31T12:00:00Z"},
			{"id": 4, "ts": "2026-04-05T02:30:00+11:00"},
			{"id": 5, "ts": "2024-02-29T20:15:30-05:00"},
			{"id": 6, "ts": "2026-01-11T23:59:59Z"},
		},
	},
	{
		// Found by DFC163's domain lint: typed string-agg imported strconv
		// for a decimal or inet column, whose text is its own String(),
		// and the program did not compile.
		Name:     "decimal_string_agg",
		Pipeline: `{{.bin}} from csv {{.data}}/money.csv -type amt decimal:2 | {{.bin}} group-by k -string-agg amt ";" s | {{.bin}} sort k`,
		Ordered:  true,
		Golden:   []map[string]any{{"k": "a", "s": "0.10;0.30;-5.01;0.20"}, {"k": "b", "s": "0.20;12.35;0.10;0.13"}},
	},
	{
		Name:     "inet_string_agg",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} group-by -string-agg ip ";" s`,
		Golden: []map[string]any{
			{"s": "192.168.0.2;10.0.0.0/16;::1.2.3.4;9.0.0.1;2001:db8::1;10.0.0.1/24;fe80::1;10.0.0.1;::1;10.0.0.0/8;::ffff:1.2.3.4;10.0.0.9;::1;10.0.0.1"},
		},
		Skip: equivInetPending(),
	},
	{
		// Statistics in DuckDB's arithmetic to the bit (Ross, DFC163 §7);
		// the Golden is DuckDB's own output. Its interpolation is
		// lo·(1−d) + hi·d (exec's lo + (hi−lo)·d gave x's median as
		// 3.1999999999999997), its variance a plain Welford pass (the typed
		// lane's shard merge rounds differently; y's values arrive 9, 0.3,
		// 100, 10, and the order is in the last digit), and a variance of
		// one value is NULL (exec said 0).
		Name:     "groupby_statistics_match_duckdb",
		Pipeline: `{{.bin}} from csv {{.data}}/stats_floats.csv | {{.bin}} group-by g -variance v va -stddev v sd -median v md -percentile v 0.9 p9`,
		// The engines' formulas differ from each other in the last digit
		// (measured over 300 random groups, 2026-11-06): Postgres's
		// percentile is lo + (hi−lo)·d and its variance Youngs–Cramer,
		// DataFusion's percentile neither. ssql matches DuckDB, the oracle
		// every run has (Ross: "match the engines' formulas").
		Skip: map[string]string{
			"postgres":   "percentile_cont is lo + (hi−lo)·d and var_samp Youngs–Cramer: the last digit differs from DuckDB's, which ssql matches",
			"datafusion": "percentile_cont interpolates by another formula: the last digit differs from DuckDB's, which ssql matches",
			"rust":       "DataFusion's percentile_cont, as the datafusion lane: the last digit differs from DuckDB's, which ssql matches",
		},
		Golden: []map[string]any{
			{"g": "x", "va": 79.38000000000001, "sd": 8.909545442950499, "md": 3.2, "p9": 8.24},
			{"g": "y", "va": 2207.6558333333337, "sd": 46.9856981786302, "md": 9.5, "p9": 73.00000000000001},
			{"g": "z", "md": 7, "p9": 7},
		},
	},
	{
		// The same over a running frame, DuckDB's output again.
		Name:     "window_statistics_match_duckdb",
		Pipeline: `{{.bin}} from csv {{.data}}/stats_floats.csv | {{.bin}} window -partition g -order k -variance v va -percentile v 0.9 p9 | {{.bin}} sort k`,
		Ordered:  true,
		Golden: []map[string]any{
			{"k": 1, "g": "x", "v": -3.1, "p9": -3.1},
			{"k": 2, "g": "y", "v": 10, "p9": 10},
			{"k": 3, "g": "y", "v": 100, "va": 4050, "p9": 91},
			{"k": 4, "g": "x", "v": 9.5, "va": 79.38000000000001, "p9": 8.24},
			{"k": 5, "g": "y", "v": 9, "va": 2730.333333333333, "p9": 82},
			{"k": 6, "g": "z", "v": 7, "p9": 7},
			{"k": 7, "g": "y", "v": 0.3, "va": 2207.655833333333, "p9": 73.00000000000001},
		},
	},
	{
		// A missing value is the smallest in every lane, as exec's
		// CompareAny orders it: first ascending, last descending. The SQL
		// says ASC NULLS FIRST / DESC NULLS LAST, where the engines'
		// default put it last ascending (DFC163 §7).
		Name:     "sort_missing_first_ascending",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} sort v id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "g": "a"}, {"id": 3, "g": "a"}, {"id": 5, "g": "b"}, {"id": 6, "g": "c"},
			{"id": 2, "g": "a", "v": 3}, {"id": 4, "g": "b", "v": 5},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		Name:     "sort_missing_last_descending",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} sort -desc v id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 4, "g": "b", "v": 5}, {"id": 2, "g": "a", "v": 3},
			{"id": 6, "g": "c"}, {"id": 5, "g": "b"}, {"id": 3, "g": "a"}, {"id": 1, "g": "a"},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// The window's order and limit -last's reversal place it the same.
		Name:     "window_order_and_limit_last_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} window -order v -desc -order id -row-number rn | {{.bin}} sort v id | {{.bin}} limit -last 3`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 6, "g": "c", "rn": 3}, {"id": 2, "g": "a", "v": 3, "rn": 2}, {"id": 4, "g": "b", "v": 5, "rn": 1},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// A window min or max skips a missing value, as SQL's MIN does: the
		// interpreter's running and sliding min took a row's missing value
		// as the smallest (CompareAny orders it first), so id 3's running
		// min was missing (DFC163 §7). The Golden is DuckDB's output.
		Name:     "window_min_max_skip_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} window -partition g -order id -min v mn -max v mx + -partition g -order id -preceding 1 -min v m1 | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "g": "a"},
			{"id": 2, "g": "a", "v": 3, "mn": 3, "mx": 3, "m1": 3},
			{"id": 3, "g": "a", "mn": 3, "mx": 3, "m1": 3},
			{"id": 4, "g": "b", "v": 5, "mn": 5, "mx": 5, "m1": 5},
			{"id": 5, "g": "b", "mn": 5, "mx": 5, "m1": 5},
			{"id": 6, "g": "c"},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// The same over the streaming window.
		Name:     "window_min_max_skip_missing_presorted",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} sort g id | {{.bin}} window -presorted -partition g -order id -min v mn -max v mx + -partition g -order id -preceding 1 -min v m1 | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "g": "a"},
			{"id": 2, "g": "a", "v": 3, "mn": 3, "mx": 3, "m1": 3},
			{"id": 3, "g": "a", "mn": 3, "mx": 3, "m1": 3},
			{"id": 4, "g": "b", "v": 5, "mn": 5, "mx": 5, "m1": 5},
			{"id": 5, "g": "b", "mn": 5, "mx": 5, "m1": 5},
			{"id": 6, "g": "c"},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// extract reads a field that is not text as its text, in typed
		// code too (ssql.TextOf, as exec's Get[string]): typed refused an
		// address (DFC163 §7).
		Name:     "extract_from_an_inet",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} where -if n le 5 | {{.bin}} extract -field ip -keep -skip -re '^(?P<oct>[0-9]+)\.' | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"ip": "192.168.0.2", "n": 1, "oct": "192"},
			{"ip": "10.0.0.0/16", "n": 2, "oct": "10"},
			{"ip": "9.0.0.1", "n": 4, "oct": "9"},
		},
		Skip: equivNoSQL("extract has no SQL translation"),
	},
	{
		// arg-max/arg-min skip a row with no BY, as exec and DuckDB's
		// arg_max do: Postgres's and DataFusion's DESC put a NULL first,
		// so arg-max answered that row (the SQL says NULLS LAST now;
		// DFC163 §7).
		Name:     "groupby_arg_extremes_skip_missing_by",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} group-by g -arg-max id v mx -arg-min id v mn`,
		Golden: []map[string]any{
			{"g": "a", "mx": 2, "mn": 2},
			{"g": "b", "mx": 4, "mn": 4},
			{"g": "c"},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// A time as text is on the pipeline zone's clock in every lane
		// (Ross, DFC164 §7). Goldens from Python's zoneinfo; a string that is
		// exactly one time would be normalised back to its instant, so each
		// case's text carries more than the time.
		Name:     "time_text_string_agg_utc",
		Pipeline: `{{.bin}} from csv -type t time {{.data}}/time_text.csv | {{.bin}} group-by -string-agg t ' ' r`,
		Golden:   []map[string]any{{"r": "2025-12-31T22:00:00Z 2026-01-01T01:00:00.5Z 2026-07-01T01:00:00.12Z 2026-03-15T07:00:00Z"}},
	},
	{
		// A negative offset, on both sides of a DST change.
		Name:     "time_text_string_agg_new_york",
		Pipeline: `{{.bin}} from csv -type t time -tz America/New_York {{.data}}/time_text.csv | {{.bin}} group-by -string-agg t ' ' r`,
		Golden:   []map[string]any{{"r": "2025-12-31T17:00:00-05:00 2025-12-31T20:00:00.5-05:00 2026-06-30T21:00:00.12-04:00 2026-03-15T03:00:00-04:00"}},
		Skip:     equivRustNeedsUTC(),
	},
	{
		// An offset with minutes.
		Name:     "time_text_string_fn_kathmandu",
		Pipeline: `{{.bin}} from csv -type t time -tz Asia/Kathmandu {{.data}}/time_text.csv | {{.bin}} update -set-expr x '"at " + string(t)' | {{.bin}} include k x`,
		Golden: []map[string]any{
			{"k": 1, "x": "at 2026-01-01T03:45:00+05:45"},
			{"k": 2, "x": "at 2026-01-01T06:45:00.5+05:45"},
			{"k": 3, "x": "at 2026-07-01T06:45:00.12+05:45"},
			{"k": 4, "x": "at 2026-03-15T12:45:00+05:45"},
		},
		Skip: equivRustNeedsUTC(),
	},
	{
		// Offset zero in winter is Z, in summer +01:00.
		Name:     "time_text_cast_london",
		Pipeline: `{{.bin}} from csv -type t time -tz Europe/London {{.data}}/time_text.csv | {{.bin}} cast -type t string | {{.bin}} update -set-expr x '"at " + t' | {{.bin}} include k x`,
		Golden: []map[string]any{
			{"k": 1, "x": "at 2025-12-31T22:00:00Z"},
			{"k": 2, "x": "at 2026-01-01T01:00:00.5Z"},
			{"k": 3, "x": "at 2026-07-01T02:00:00.12+01:00"},
			{"k": 4, "x": "at 2026-03-15T07:00:00Z"},
		},
		Skip: equivRustNeedsUTC(),
	},
	{
		Name:     "time_text_collect_new_york",
		Pipeline: `{{.bin}} from csv -type t time -tz America/New_York {{.data}}/time_text.csv | {{.bin}} group-by g -collect t c | {{.bin}} explode c | {{.bin}} update -set-expr x '"at " + c' | {{.bin}} include g x`,
		Golden: []map[string]any{
			{"g": "a", "x": "at 2025-12-31T17:00:00-05:00"},
			{"g": "a", "x": "at 2025-12-31T20:00:00.5-05:00"},
			{"g": "b", "x": "at 2026-06-30T21:00:00.12-04:00"},
			{"g": "b", "x": "at 2026-03-15T03:00:00-04:00"},
		},
		Skip: equivRustNeedsUTC(),
	},
	{
		Name:     "time_text_window_string_agg",
		Pipeline: `{{.bin}} from csv -type t time {{.data}}/time_text.csv | {{.bin}} window -partition g -order k -string-agg t ' ' r | {{.bin}} include k r`,
		Golden: []map[string]any{
			{"k": 1, "r": "2025-12-31T22:00:00Z"},
			{"k": 2, "r": "2025-12-31T22:00:00Z 2026-01-01T01:00:00.5Z"},
			{"k": 3, "r": "2026-07-01T01:00:00.12Z"},
			{"k": 4, "r": "2026-07-01T01:00:00.12Z 2026-03-15T07:00:00Z"},
		},
	},
	{
		// -collect is typed now: a group's list is in file order across
		// shards, as first/last are (DFC164 §7).
		Name:     "groupby_collect_in_file_order",
		Pipeline: `{{.bin}} from csv {{.data}}/rows_in_order.csv | {{.bin}} where -if-expr 'n % 5000 == 0' | {{.bin}} group-by g -collect n c`,
		Golden: []map[string]any{
			{"g": 0, "c": []any{0, 5000}},
			{"g": 1, "c": []any{10000, 15000}},
			{"g": 2, "c": []any{20000, 25000}},
			{"g": 3, "c": []any{30000, 35000}},
			{"g": 4, "c": []any{40000, 45000}},
		},
	},
	{
		// A stage that reads its input's order takes the serial plan: after
		// a parallel where, a Serial() fan-in lost the file's order and
		// these answered from whichever shard came last (DFC164 §7).
		Name:     "order_where_limit_last",
		Pipeline: `{{.bin}} from csv {{.data}}/rows_in_order.csv | {{.bin}} where -if n ge 0 | {{.bin}} include n | {{.bin}} limit -last 2`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 49998}, {"n": 49999}},
		Skip:     equivNoSQL("limit -last without a sort is refused: arrival order is undefined in SQL"),
	},
	{
		Name:     "order_where_offset",
		Pipeline: `{{.bin}} from csv {{.data}}/rows_in_order.csv | {{.bin}} where -if n ge 0 | {{.bin}} include n | {{.bin}} offset 49998`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 49998}, {"n": 49999}},
	},
	{
		Name:     "order_where_group_by_presorted",
		Pipeline: `{{.bin}} from csv {{.data}}/rows_in_order.csv | {{.bin}} where -if n ge 0 | {{.bin}} group-by g -presorted -count c`,
		Golden:   []map[string]any{{"g": 0, "c": 10000}, {"g": 1, "c": 10000}, {"g": 2, "c": 10000}, {"g": 3, "c": 10000}, {"g": 4, "c": 10000}},
	},
	{
		// A record-path stage counts without declaring it: fill -down
		// carries each value over the rows after it.
		Name:     "order_where_fill_down",
		Pipeline: `{{.bin}} from csv {{.data}}/rows_in_order.csv | {{.bin}} where -if n ge 0 | {{.bin}} fill -down d | {{.bin}} where -if d eq m7 | {{.bin}} group-by d -count c -min n lo -max n hi`,
		Golden:   []map[string]any{{"d": "m7", "c": 1000, "lo": 7000, "hi": 7999}},
		Skip:     equivNoSQL("fill -down without a sort is refused: carry-forward order is undefined in SQL"),
	},
	{
		// -collect lists the present values, as exec does: LIST kept a NULL
		// as a null element, and a group with none was NULL, not [] (DFC163
		// §7).
		Name:     "groupby_collect_skips_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} group-by g -collect v c`,
		Golden: []map[string]any{
			{"g": "a", "c": []any{3}},
			{"g": "b", "c": []any{5}},
			{"g": "c", "c": []any{}},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// …and an address as its text, not DuckDB's INET struct.
		Name:     "groupby_collect_inet_as_text",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} where -if n le 3 | {{.bin}} group-by n -collect ip c`,
		Golden: []map[string]any{
			{"n": 1, "c": []any{"192.168.0.2"}},
			{"n": 2, "c": []any{"10.0.0.0/16"}},
			{"n": 3, "c": []any{"::1.2.3.4"}},
		},
	},
	{
		// group-by -first/-last/-any skip a missing value, as exec always
		// did (Ross, DFC163 §7); the engines' first/last took the NULL of
		// the group's first or last row until 2026-11-06 (FILTER (WHERE x
		// IS NOT NULL) in every dialect). Group a's missing values are its
		// first and last rows, group c has no value at all.
		Name:     "groupby_first_last_skip_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/first_last_missing.csv | {{.bin}} group-by g -first v f -last v l -any v a`,
		Golden: []map[string]any{
			{"g": "a", "f": 3, "l": 3, "a": 3},
			{"g": "b", "f": 5, "l": 5, "a": 5},
			{"g": "c"},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// A LAG/LEAD default fills only past the partition's edge, as SQL's
		// LAG(x, n, d): a neighbour that exists with a missing value stays
		// missing (Ross, DFC163 §7). Exec filled it with the default until
		// 2026-11-06, so ids 2 and 3 had nx 9 and id 4 had p 0.
		Name:     "lag_lead_default_only_past_the_edge",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} window -order id -lag-default v 1 0 p -lead-default v 1 9 nx | {{.bin}} include id v p nx | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "v": 1, "p": 0, "nx": 3},
			{"id": 2, "v": 3, "p": 1},
			{"id": 3, "p": 3},
			{"id": 4, "nx": 9},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// The same over the streaming window (-presorted), whose lag is a
		// ring and whose lead a delayed emission.
		Name:     "lag_lead_default_only_past_the_edge_presorted",
		Pipeline: `{{.bin}} from csv {{.data}}/missing_groups.csv | {{.bin}} sort id | {{.bin}} window -presorted -order id -lag-default v 1 0 p -lead-default v 1 9 nx | {{.bin}} include id v p nx`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "v": 1, "p": 0, "nx": 3},
			{"id": 2, "v": 3, "p": 1},
			{"id": 3, "p": 3},
			{"id": 4, "nx": 9},
		},
		Skip: map[string]string{"go-typed": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)", "go-parallel": "typed reader refuses an absent value in a plain field (typed.RequireValues; DFC124 §3)"},
	},
	{
		// A window function whose value is a field's value keeps the
		// field's kind: unrecorded, DuckDB printed an inet lag as its
		// INET struct, and a lag default was text it would not cast
		// (DFC163). The running max is decided by the first byte: every
		// v6 address here is past every v4 one, and fe80:: past them all.
		Name:     "inet_window_values",
		Pipeline: `{{.bin}} from csv -type ip inet {{.data}}/ips.csv | {{.bin}} window -order n -first ip f -max ip mx -lag-default ip 1 1.1.1.1 pd | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": 1, "ip": "192.168.0.2", "f": "192.168.0.2", "mx": "192.168.0.2", "pd": "1.1.1.1"},
			{"n": 2, "ip": "10.0.0.0/16", "f": "192.168.0.2", "mx": "192.168.0.2", "pd": "192.168.0.2"},
			{"n": 3, "ip": "::1.2.3.4", "f": "192.168.0.2", "mx": "::1.2.3.4", "pd": "10.0.0.0/16"},
			{"n": 4, "ip": "9.0.0.1", "f": "192.168.0.2", "mx": "::1.2.3.4", "pd": "::1.2.3.4"},
			{"n": 5, "ip": "2001:db8::1", "f": "192.168.0.2", "mx": "2001:db8::1", "pd": "9.0.0.1"},
			{"n": 6, "ip": "10.0.0.1/24", "f": "192.168.0.2", "mx": "2001:db8::1", "pd": "2001:db8::1"},
			{"n": 7, "ip": "fe80::1", "f": "192.168.0.2", "mx": "fe80::1", "pd": "10.0.0.1/24"},
			{"n": 8, "ip": "10.0.0.1", "f": "192.168.0.2", "mx": "fe80::1", "pd": "fe80::1"},
			{"n": 9, "ip": "::1", "f": "192.168.0.2", "mx": "fe80::1", "pd": "10.0.0.1"},
			{"n": 10, "ip": "10.0.0.0/8", "f": "192.168.0.2", "mx": "fe80::1", "pd": "::1"},
			{"n": 11, "ip": "::ffff:1.2.3.4", "f": "192.168.0.2", "mx": "fe80::1", "pd": "10.0.0.0/8"},
			{"n": 12, "ip": "10.0.0.9", "f": "192.168.0.2", "mx": "fe80::1", "pd": "::ffff:1.2.3.4"},
			{"n": 13, "ip": "::1", "f": "192.168.0.2", "mx": "fe80::1", "pd": "10.0.0.9"},
			{"n": 14, "ip": "10.0.0.1", "f": "192.168.0.2", "mx": "fe80::1", "pd": "::1"},
		},
		Skip: equivInetPending(),
	},
	{
		// + on strings is concatenation, || in SQL: a literal, a cast and
		// a string function each make the other side text. The SQL
		// translator emitted a numeric + until 2026-11-04 (DFC162 found it).
		Name:     "expr_string_concat",
		Pipeline: `{{.bin}} from range 3 | {{.bin}} update -set-expr s '"n" + string(n)' | {{.bin}} update -set-expr t 's + "!"' -set-expr u 'upper(s) + "-" + lower("X")' | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": 1, "s": "n1", "t": "n1!", "u": "N1-x"},
			{"n": 2, "s": "n2", "t": "n2!", "u": "N2-x"},
			{"n": 3, "s": "n3", "t": "n3!", "u": "N3-x"},
		},
	},
	{
		// uuid5 (DFC162): the name-based UUID, Golden from Python's
		// uuid.uuid5; the namespace a literal name and a column (which
		// DuckDB maps through a CASE). DuckDB builds it from sha1.
		Name:     "expr_uuid5",
		Pipeline: `{{.bin}} from range 3 | {{.bin}} update -set-expr ns '"URL"' | {{.bin}} update -set-expr d 'uuid5("dns", string(n))' -set-expr u 'uuid5(ns, "x" + string(n))' | {{.bin}} sort n`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": 1, "ns": "URL", "d": "b04965e6-a9bb-591f-8f8a-1adcb2c8dc39", "u": "d8da569c-6249-5269-8919-d08aa5f9088b"},
			{"n": 2, "ns": "URL", "d": "4b166dbe-d99d-5091-abdd-95b83330ed3a", "u": "a18c247f-de11-579b-9060-5ed873649256"},
			{"n": 3, "ns": "URL", "d": "98123fde-012f-5ff3-8b50-881449dac91a", "u": "6b316009-58f7-5a09-b446-4ea0b2caef89"},
		},
		Skip: map[string]string{
			"postgres":   "Postgres has uuid5 only through uuid-ossp: generate sql refuses by design",
			"datafusion": "DataFusion has no sha1: generate sql refuses by design",
		},
	},
	{
		// uuid4 is random, so the pipeline checks the shape itself: every
		// id a version 4 UUID, all distinct, and the same value wherever
		// the column is read (a copy, a filter: an engine that evaluated
		// the call once per reading would differ).
		Name: "expr_uuid4_shape",
		Pipeline: `{{.bin}} from range 50 | {{.bin}} update -set-expr id 'uuid4()' | {{.bin}} update -set-expr copy 'id' | {{.bin}} where -if-expr 'id != ""' ` +
			`| {{.bin}} update -set-expr ok 'id matches "^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$" and copy == id' ` +
			`| {{.bin}} group-by ok -count n -count-distinct id ids`,
		Golden: []map[string]any{{"ok": true, "n": 50, "ids": 50}},
	},
	{
		// uuid7: version 7, distinct, and the leading 48 bits a Unix
		// millisecond between 2022 (0x018…) and 2039 (0x020…).
		Name: "expr_uuid7_shape",
		Pipeline: `{{.bin}} from range 50 | {{.bin}} update -set-expr id 'uuid7()' ` +
			`| {{.bin}} update -set-expr ok 'id matches "^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$" and id > "018" and id < "020"' ` +
			`| {{.bin}} group-by ok -count n -count-distinct id ids`,
		Golden: []map[string]any{{"ok": true, "n": 50, "ids": 50}},
		Skip: map[string]string{
			"postgres":   "Postgres has uuidv7() only from 18: generate sql refuses by design",
			"datafusion": "DataFusion has only the random uuid(): generate sql refuses by design",
		},
	},
	{
		// extract -skip: named groups → string fields, source field
		// dropped, non-matching line gone — every lane incl. DuckDB's
		// regexp_extract + regexp_matches.
		Name:     "extract_log_skip",
		Pipeline: `{{.bin}} from lines {{.data}}/app.log | {{.bin}} extract -field line -re '^(?P<ts>\S+) (?P<lvl>\w+) (?P<msg>.*)$' -skip`,
		Ordered:  true,
	},
	{
		Name:     "extract_keep_then_groupby",
		Pipeline: `{{.bin}} from lines {{.data}}/app.log | {{.bin}} extract -field line -re '^(?P<ts>\S+) (?P<lvl>\w+) ' -skip -keep | {{.bin}} group-by lvl -count n`,
		Ordered:  false,
	},
	{
		// extract WITHOUT -skip has no SQL translation (SQL cannot fail
		// per row); the Skip records the contract. Only matching lines
		// here so the Go lanes don't fail loudly.
		Name:     "extract_no_skip_all_match",
		Pipeline: `{{.bin}} from lines {{.data}}/app.log | {{.bin}} where -if line ne 'garbage' | {{.bin}} extract -field line -re '^(?P<ts>\S+) (?P<lvl>\w+) (?P<msg>.*)$'`,
		Ordered:  true,
		Skip:     map[string]string{"duckdb": "extract without -skip refuses SQL translation by design (SQL cannot fail on a non-matching row)"},
	},
	{
		// from -last N: the seek-based tail at the source. Same rows as
		// `| limit -last N`; every lane incl. DuckDB (ordered full read
		// + reversed LIMIT — correct, not fast).
		Name:     "from_last",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv -last 3`,
		Ordered:  true,
	},
	{
		Name:     "from_last_then_where",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv -last 5 | {{.bin}} where -if pop gt 5`,
		Ordered:  true,
	},
	{
		// cast in EVERY lane — exec included. cast had only ever been
		// exercised through codegen (the corpus), so its exec path read
		// stdin with the schema-unaware reader, saw `_schema` as a
		// record, and errored "unknown field" while passing rows through
		// unchanged. Found by the codelab runner (DFC125).
		Name:     "cast_float_then_filter",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} cast -type pop float | {{.bin}} where -if pop gt 10 | {{.bin}} include id pop`,
		Ordered:  false,
	},
	{
		Name:     "identity",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv`,
		Ordered:  false, // parallel output is unordered
	},
	{
		Name:     "where",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 15`,
		Ordered:  false,
	},
	{
		// -cube (and -rollup) were REJECTED outright by typed-mode codegen,
		// then ejected to the record ssql.Rollup path (36 s on 14.6M rows),
		// and since 2026-09-05 run natively: a parallel detail group-by
		// carrying mergeable state + typed.RollupEnrich (1.7 s). The
		// typed/parallel lanes must produce the exact enrichment exec
		// does; the duckdb lane runs translateGroupByRollup. Golden
		// hand-checked: Widget/US appears twice (100+50), so a wrong
		// grouping diverges.
		Name: "groupby_cube",
		Pipeline: `{{.bin}} from csv {{.data}}/sales.csv | ` +
			`{{.bin}} group-by product region -count c -sum amount total -cube`,
		Ordered: false,
		Golden: []map[string]any{
			{"product": "Widget", "region": "US", "c": 5, "total": 580, "product_c": 3, "product_total": 300, "region_c": 3, "region_total": 350, "product_region_c": 2, "product_region_total": 150},
			{"product": "Widget", "region": "EU", "c": 5, "total": 580, "product_c": 3, "product_total": 300, "region_c": 2, "region_total": 230, "product_region_c": 1, "product_region_total": 150},
			{"product": "Gadget", "region": "US", "c": 5, "total": 580, "product_c": 2, "product_total": 280, "region_c": 3, "region_total": 350, "product_region_c": 1, "product_region_total": 200},
			{"product": "Gadget", "region": "EU", "c": 5, "total": 580, "product_c": 2, "product_total": 280, "region_c": 2, "region_total": 230, "product_region_c": 1, "product_region_total": 80},
		},
	},
	{
		// -rollup over three fields with every aggregate the translator
		// knows: the DuckDB lane aggregates each grouping set over the raw
		// rows through one subquery per set (translateGroupByRollup) and
		// must match exec's enrichment column for column — including
		// AVG, which a window-function rewrite could not reproduce.
		Name: "groupby_rollup_three_fields",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | ` +
			`{{.bin}} group-by dept city status -count n -sum salary total -avg age mean_age -min level lo -max level hi -rollup`,
		Ordered: false,
	},
	{
		// Graph traversal (DFC161), the default mode: each city once per
		// start by the fewest hops; PER at 2 hops via BNE although 355 via
		// MEL and ADL is cheaper. The edges are the stream (§11), the starts
		// a -start-file whose other columns (label) carry through.
		Name:     "traverse_fewest_hops",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_flights.csv | {{.bin}} traverse -from src -to dst -start-file {{.data}}/graph_seeds.csv -depth hops -sum mins mins`,
		Golden: []map[string]any{
			{"src": "SYD", "dst": "SYD", "label": "home", "hops": 0, "mins": 0},
			{"src": "SYD", "dst": "BNE", "label": "home", "hops": 1, "mins": 95},
			{"src": "SYD", "dst": "MEL", "label": "home", "hops": 1, "mins": 90},
			{"src": "SYD", "dst": "CNS", "label": "home", "hops": 2, "mins": 235},
			{"src": "SYD", "dst": "PER", "label": "home", "hops": 2, "mins": 425},
			{"src": "SYD", "dst": "ADL", "label": "home", "hops": 2, "mins": 165},
			{"src": "SYD", "dst": "HBA", "label": "home", "hops": 2, "mins": 165},
			{"src": "SYD", "dst": "DRW", "label": "home", "hops": 3, "mins": 385},
			{"src": "PER", "dst": "PER", "label": "west", "hops": 0, "mins": 0},
			{"src": "PER", "dst": "DRW", "label": "west", "hops": 1, "mins": 210},
		},
		Skip: equivFollowDuckDBOnly(),
	},
	{
		// Dijkstra: PER at 355 via MEL and ADL, DRW at 385 via CNS (DFC161
		// §5, the form whose naive USING KEY version reported 565).
		Name:     "traverse_lowest_sum",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_flights.csv | {{.bin}} traverse -from src -to dst -start-file {{.data}}/graph_seeds.csv -lowest-sum mins total -depth hops`,
		Golden: []map[string]any{
			{"src": "SYD", "dst": "SYD", "label": "home", "hops": 0, "total": 0},
			{"src": "SYD", "dst": "MEL", "label": "home", "hops": 1, "total": 90},
			{"src": "SYD", "dst": "BNE", "label": "home", "hops": 1, "total": 95},
			{"src": "SYD", "dst": "ADL", "label": "home", "hops": 2, "total": 165},
			{"src": "SYD", "dst": "HBA", "label": "home", "hops": 2, "total": 165},
			{"src": "SYD", "dst": "CNS", "label": "home", "hops": 2, "total": 235},
			{"src": "SYD", "dst": "PER", "label": "home", "hops": 3, "total": 355},
			{"src": "SYD", "dst": "DRW", "label": "home", "hops": 3, "total": 385},
			{"src": "PER", "dst": "PER", "label": "west", "hops": 0, "total": 0},
			{"src": "PER", "dst": "DRW", "label": "west", "hops": 1, "total": 210},
		},
		Skip: equivFollowDuckDBOnly(),
	},
	{
		// Every simple route: the recursive CTE's 11 rows from SYD (DRW
		// three times) plus PER's two. Runs on every SQL dialect.
		Name:     "traverse_all_paths",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_flights.csv | {{.bin}} traverse -from src -to dst -start-file {{.data}}/graph_seeds.csv -all-paths -depth hops -sum mins mins`,
		Golden: []map[string]any{
			{"src": "SYD", "dst": "SYD", "label": "home", "hops": 0, "mins": 0},
			{"src": "SYD", "dst": "BNE", "label": "home", "hops": 1, "mins": 95},
			{"src": "SYD", "dst": "PER", "label": "home", "hops": 2, "mins": 425},
			{"src": "SYD", "dst": "DRW", "label": "home", "hops": 3, "mins": 635},
			{"src": "SYD", "dst": "CNS", "label": "home", "hops": 2, "mins": 235},
			{"src": "SYD", "dst": "DRW", "label": "home", "hops": 3, "mins": 385},
			{"src": "SYD", "dst": "MEL", "label": "home", "hops": 1, "mins": 90},
			{"src": "SYD", "dst": "HBA", "label": "home", "hops": 2, "mins": 165},
			{"src": "SYD", "dst": "ADL", "label": "home", "hops": 2, "mins": 165},
			{"src": "SYD", "dst": "PER", "label": "home", "hops": 3, "mins": 355},
			{"src": "SYD", "dst": "DRW", "label": "home", "hops": 4, "mins": 565},
			{"src": "PER", "dst": "PER", "label": "west", "hops": 0, "mins": 0},
			{"src": "PER", "dst": "DRW", "label": "west", "hops": 1, "mins": 210},
		},
	},
	{
		// Ties broken by value, never by file order: the file lists A→C
		// before A→B, the least path takes D through B; the duplicate A→E
		// keeps its lighter weight; F→(empty) has no target and is dropped;
		// Z has no edges. -path has no typed column, so the typed lanes run
		// it in record mode.
		Name:     "traverse_ties_path",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_ties.csv | {{.bin}} traverse -from src -to dst -start A -start C -start Z -sum w s -path p`,
		Golden: []map[string]any{
			{"src": "A", "dst": "A", "s": 0, "p": []any{"A"}},
			{"src": "A", "dst": "B", "s": 1, "p": []any{"A", "B"}},
			{"src": "A", "dst": "C", "s": 1, "p": []any{"A", "C"}},
			{"src": "A", "dst": "E", "s": 2, "p": []any{"A", "E"}},
			{"src": "A", "dst": "D", "s": 2, "p": []any{"A", "B", "D"}},
			{"src": "A", "dst": "F", "s": 3, "p": []any{"A", "E", "F"}},
			{"src": "C", "dst": "C", "s": 0, "p": []any{"C"}},
			{"src": "C", "dst": "D", "s": 1, "p": []any{"C", "D"}},
			{"src": "Z", "dst": "Z", "s": 0, "p": []any{"Z"}},
		},
		Skip: equivFollowDuckDBOnly(),
	},
	{
		// Undirected (-both): C reaches A backwards along A→C, and B through
		// A (the least of two 2-hop routes at cost 2).
		Name:     "traverse_ties_lowest_both",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_ties.csv | {{.bin}} traverse -from src -to dst -start A -start C -start Z -both -lowest-sum w t -depth d`,
		Golden: []map[string]any{
			{"src": "A", "dst": "A", "d": 0, "t": 0},
			{"src": "A", "dst": "B", "d": 1, "t": 1},
			{"src": "A", "dst": "C", "d": 1, "t": 1},
			{"src": "A", "dst": "E", "d": 1, "t": 2},
			{"src": "A", "dst": "D", "d": 2, "t": 2},
			{"src": "A", "dst": "F", "d": 2, "t": 3},
			{"src": "C", "dst": "C", "d": 0, "t": 0},
			{"src": "C", "dst": "A", "d": 1, "t": 1},
			{"src": "C", "dst": "D", "d": 1, "t": 1},
			{"src": "C", "dst": "B", "d": 2, "t": 2},
			{"src": "C", "dst": "E", "d": 2, "t": 3},
			{"src": "C", "dst": "F", "d": 3, "t": 4},
			{"src": "Z", "dst": "Z", "d": 0, "t": 0},
		},
		Skip: equivFollowDuckDBOnly(),
	},
	{
		// Undirected, every route of at most two hops; the two parallel A–E
		// edges are two routes, the self-loop D–D none.
		Name:     "traverse_all_paths_both_depth",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_ties.csv | {{.bin}} traverse -from src -to dst -start A -start C -start Z -both -all-paths -max-depth 2 -depth d`,
		Golden: []map[string]any{
			{"src": "A", "dst": "A", "d": 0},
			{"src": "A", "dst": "E", "d": 1},
			{"src": "A", "dst": "F", "d": 2},
			{"src": "A", "dst": "C", "d": 1},
			{"src": "A", "dst": "D", "d": 2},
			{"src": "A", "dst": "B", "d": 1},
			{"src": "A", "dst": "D", "d": 2},
			{"src": "A", "dst": "E", "d": 1},
			{"src": "A", "dst": "F", "d": 2},
			{"src": "C", "dst": "C", "d": 0},
			{"src": "C", "dst": "D", "d": 1},
			{"src": "C", "dst": "B", "d": 2},
			{"src": "C", "dst": "A", "d": 1},
			{"src": "C", "dst": "E", "d": 2},
			{"src": "C", "dst": "B", "d": 2},
			{"src": "C", "dst": "E", "d": 2},
			{"src": "Z", "dst": "Z", "d": 0},
		},
	},
	{
		// Integer node ids: 3 is cheaper through 2 (15) than direct (20).
		Name:     "traverse_int_keys",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_int.csv | {{.bin}} traverse -from src -to dst -start 1 -lowest-sum cost c -depth d`,
		Golden: []map[string]any{
			{"src": 1, "dst": 1, "d": 0, "c": 0},
			{"src": 1, "dst": 2, "d": 1, "c": 10},
			{"src": 1, "dst": 3, "d": 2, "c": 15},
		},
		Skip: equivFollowDuckDBOnly(),
	},
	{
		// Float weights total as float64 in every lane (1.5 + 0.25).
		Name:     "traverse_float_weights",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_float.csv | {{.bin}} traverse -from src -to dst -start X -all-paths -sum km total`,
		Golden: []map[string]any{
			{"src": "X", "dst": "X", "total": 0},
			{"src": "X", "dst": "Z", "total": 9.5},
			{"src": "X", "dst": "Y", "total": 1.5},
			{"src": "X", "dst": "Z", "total": 1.75},
		},
	},
	{
		// The edges filtered upstream: BNE→PER (330) is gone, and so are
		// the routes through it; the starts from a procsub.
		Name:     "traverse_procsub_edges",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_flights.csv | {{.bin}} where -if mins lt 300 | {{.bin}} traverse -from src -to dst -start-file <({{.bin}} from csv {{.data}}/graph_seeds.csv) -all-paths -depth h -sum mins m`,
		Golden: []map[string]any{
			{"src": "SYD", "dst": "SYD", "label": "home", "h": 0, "m": 0},
			{"src": "SYD", "dst": "BNE", "label": "home", "h": 1, "m": 95},
			{"src": "SYD", "dst": "CNS", "label": "home", "h": 2, "m": 235},
			{"src": "SYD", "dst": "DRW", "label": "home", "h": 3, "m": 385},
			{"src": "SYD", "dst": "MEL", "label": "home", "h": 1, "m": 90},
			{"src": "SYD", "dst": "HBA", "label": "home", "h": 2, "m": 165},
			{"src": "SYD", "dst": "ADL", "label": "home", "h": 2, "m": 165},
			{"src": "SYD", "dst": "PER", "label": "home", "h": 3, "m": 355},
			{"src": "SYD", "dst": "DRW", "label": "home", "h": 4, "m": 565},
			{"src": "PER", "dst": "PER", "label": "west", "h": 0, "m": 0},
			{"src": "PER", "dst": "DRW", "label": "west", "h": 1, "m": 210},
		},
	},
	{
		// -start values and a -start-file together (DFC161 §11): each
		// distinct start row once (MEL given twice walks once), a -start
		// row without the file's label, the file's SYD row walked beside
		// the bare one because the rows differ.
		Name:     "traverse_start_and_file",
		Pipeline: `{{.bin}} from csv {{.data}}/graph_flights.csv | {{.bin}} traverse -from src -to dst -start MEL -start SYD -start MEL -start-file {{.data}}/graph_seeds.csv -max-depth 1 -depth hops`,
		Golden: []map[string]any{
			{"src": "MEL", "dst": "MEL", "hops": 0},
			{"src": "MEL", "dst": "HBA", "hops": 1},
			{"src": "MEL", "dst": "SYD", "hops": 1},
			{"src": "MEL", "dst": "ADL", "hops": 1},
			{"src": "SYD", "dst": "SYD", "hops": 0},
			{"src": "SYD", "dst": "BNE", "hops": 1},
			{"src": "SYD", "dst": "MEL", "hops": 1},
			{"src": "SYD", "dst": "SYD", "label": "home", "hops": 0},
			{"src": "SYD", "dst": "BNE", "label": "home", "hops": 1},
			{"src": "SYD", "dst": "MEL", "label": "home", "hops": 1},
			{"src": "PER", "dst": "PER", "label": "west", "hops": 0},
			{"src": "PER", "dst": "DRW", "label": "west", "hops": 1},
		},
		Skip: equivFollowDuckDBOnly(),
	},
	{
		// Direct-file join (`join FILE.csv`, extension-inferred like
		// `from FILE`) must agree with the procsub form in every lane —
		// the shared Golden on BOTH cases pins direct ≡ procsub.
		Name: "join_direct_csv",
		Pipeline: `{{.bin}} from csv {{.data}}/orders.csv | ` +
			`{{.bin}} join {{.data}}/customers.csv -using customer_id | ` +
			`{{.bin}} include order_id product country tier`,
		Ordered: false,
		Golden: []map[string]any{
			{"order_id": 1, "product": "Widget", "country": "US", "tier": "gold"},
			{"order_id": 2, "product": "Gadget", "country": "US", "tier": "bronze"},
			{"order_id": 3, "product": "Doohickey", "country": "FR", "tier": "silver"},
			{"order_id": 4, "product": "Widget", "country": "UK", "tier": "silver"},
		},
	},
	{
		// except / intersect (DFC137 §3). Whole-row: distinct output; the
		// right file's columns are in another order, so a lane matching
		// set-operation columns by position (SQL's rule) diverges.
		Name:     "except_whole_row",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} except -file {{.data}}/setops_right.csv`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "name": "carol", "city": "Rome"},
			{"id": 2, "name": "bob", "city": "Lima"},
			{"id": 4, "name": "dan", "city": "Oslo"},
		},
	},
	{
		// EXCEPT ALL: the one right alice cancels ONE of the two left
		// alices; carol keeps all three.
		Name:     "except_all_whole_row",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} except -all -file {{.data}}/setops_right.csv`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "name": "carol", "city": "Rome"},
			{"id": 3, "name": "carol", "city": "Rome"},
			{"id": 3, "name": "carol", "city": "Rome"},
			{"id": 1, "name": "alice", "city": "Oslo"},
			{"id": 2, "name": "bob", "city": "Lima"},
			{"id": 4, "name": "dan", "city": "Oslo"},
		},
	},
	{
		Name:     "intersect_whole_row",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} intersect -file {{.data}}/setops_right.csv`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "name": "alice", "city": "Oslo"}},
	},
	{
		// INTERSECT ALL: min(2 left, 1 right) alice.
		Name:     "intersect_all_whole_row",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} intersect -all -file {{.data}}/setops_right.csv`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "name": "alice", "city": "Oslo"}},
	},
	{
		// Anti-join: customers with no order, the left row unchanged
		// (no order fields added), distinct.
		Name:     "except_keyed_anti_join",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} except -file {{.data}}/setops_orders.csv -on id cust`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "name": "carol", "city": "Rome"},
			{"id": 2, "name": "bob", "city": "Lima"},
		},
	},
	{
		// Semi-join with -all: every left row whose customer ordered,
		// duplicates kept (alice twice); the repeated customer 4 does not
		// multiply dan.
		Name:     "intersect_keyed_semi_join_all",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} intersect -all -file {{.data}}/setops_orders.csv -on id cust`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 1, "name": "alice", "city": "Oslo"},
			{"id": 1, "name": "alice", "city": "Oslo"},
			{"id": 4, "name": "dan", "city": "Oslo"},
		},
	},
	{
		// Composite key mixing -on and -using, against a pipeline: order
		// 12 (4, Oslo) matches dan; 11 (4, Rome) does not; the where
		// inside removes order 10, so alice no longer matches.
		Name:     "intersect_composite_key_procsub",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} intersect -file <({{.bin}} from csv {{.data}}/setops_orders.csv | {{.bin}} where -if amount lt 5) -on id cust -using city`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 4, "name": "dan", "city": "Oslo"}},
	},
	{
		// An absent key matches nothing: except keeps the row, intersect
		// drops it (DFC124). NULL behaves the same under EXISTS.
		Name:     "except_absent_key",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_absent.csv | {{.bin}} except -file {{.data}}/setops_orders.csv -on id cust`,
		Ordered:  false,
		Golden:   []map[string]any{{"name": "nobody"}},
		Skip:     map[string]string{"go-typed": "a typed struct cannot hold an absent int (DFC124 §3)", "go-parallel": "a typed struct cannot hold an absent int (DFC124 §3)"},
	},
	{
		Name:     "intersect_absent_key",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_absent.csv | {{.bin}} intersect -file {{.data}}/setops_orders.csv -on id cust`,
		Ordered:  false,
		Golden:   []map[string]any{{"id": 1, "name": "alice"}, {"id": 4, "name": "dan"}},
		Skip:     map[string]string{"go-typed": "a typed struct cannot hold an absent int (DFC124 §3)", "go-parallel": "a typed struct cannot hold an absent int (DFC124 §3)"},
	},
	{
		// union dedupes by whole row across sources whose headers are in
		// different orders (name-keyed, not positional): alice once, zed
		// joins. Pinned after RecordKey keyed by schema order (v4.107.0)
		// and the SQL lane matched columns positionally.
		Name:     "union_dedupes_across_column_order",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} union -file <({{.bin}} from csv {{.data}}/setops_right.csv)`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "name": "carol", "city": "Rome"},
			{"id": 1, "name": "alice", "city": "Oslo"},
			{"id": 2, "name": "bob", "city": "Lima"},
			{"id": 4, "name": "dan", "city": "Oslo"},
			{"id": 9, "name": "zed", "city": "Rome"},
		},
	},
	{
		// join -type left: customers 2 and 3 have no order and must
		// survive with the order fields absent. Until v4.108 generate
		// sql ignored -type (every join was inner).
		Name: "join_left_type",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} distinct | ` +
			`{{.bin}} join <({{.bin}} from csv {{.data}}/setops_orders.csv | {{.bin}} exclude city) -on id cust -type left | ` +
			`{{.bin}} include id name order_id`,
		Ordered: false,
		Golden: []map[string]any{
			{"id": 3, "name": "carol"},
			{"id": 1, "name": "alice", "order_id": 10},
			{"id": 2, "name": "bob"},
			{"id": 4, "name": "dan", "order_id": 11},
			{"id": 4, "name": "dan", "order_id": 12},
		},
		Skip: map[string]string{"go-typed": "an unmatched row's right fields are absent, which a typed struct cannot hold (DFC124 §3); typed refuses -type left", "go-parallel": "same as go-typed"},
	},
	{
		// A lookup join (two clauses into one side, each renaming what it
		// brings): a link survives only when both clauses match (l4 and
		// l5 do not), and K2's two rows multiply. It ran as a LEFT join
		// whatever -type said until 2026-11-02; typed refused it and SQL
		// refused -as.
		Name: "lookup_join_two_clauses",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | ` +
			`{{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name -as rank z_rank | ` +
			`{{.bin}} include link a_name z_name z_rank`,
		Ordered: false,
		Golden: []map[string]any{
			{"link": "l3", "a_name": "two", "z_name": "one", "z_rank": 10},
			{"link": "l3", "a_name": "deux", "z_name": "one", "z_rank": 10},
			{"link": "l1", "a_name": "one", "z_name": "two", "z_rank": 20},
			{"link": "l1", "a_name": "one", "z_name": "deux", "z_rank": 21},
			{"link": "l2", "a_name": "one", "z_name": "one", "z_rank": 10},
			{"link": "l6", "a_name": "three", "z_name": "two", "z_rank": 20},
			{"link": "l6", "a_name": "three", "z_name": "deux", "z_rank": 21},
		},
	},
	{
		// The same lookup under -type left: the unmatched links stay,
		// without the unmatched clause's fields.
		Name: "lookup_join_left",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | ` +
			`{{.bin}} join {{.data}}/lookup_kinds.csv -type left -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | ` +
			`{{.bin}} include link a_name z_name`,
		Ordered: false,
		Golden: []map[string]any{
			{"link": "l3", "a_name": "two", "z_name": "one"},
			{"link": "l3", "a_name": "deux", "z_name": "one"},
			{"link": "l1", "a_name": "one", "z_name": "two"},
			{"link": "l1", "a_name": "one", "z_name": "deux"},
			{"link": "l5", "z_name": "one"},
			{"link": "l2", "a_name": "one", "z_name": "one"},
			{"link": "l4", "a_name": "one"},
			{"link": "l6", "a_name": "three", "z_name": "two"},
			{"link": "l6", "a_name": "three", "z_name": "deux"},
		},
		Skip: map[string]string{"go-typed": "an unmatched row's right fields are absent, which a typed struct cannot hold (DFC124 §3); typed refuses -type left", "go-parallel": "same as go-typed"},
	},
	{
		// Only clause 1 takes the filter: the table is shared, and restricting clause 2 too would lose l1/two and l1/deux.
		Name:     "where_pushdown_lookup_first_clause",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if a_name eq one | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "a_name": "one", "z_name": "two"},
			{"link": "l1", "a_name": "one", "z_name": "deux"},
			{"link": "l2", "a_name": "one", "z_name": "one"},
		},
	},
	{
		// Only clause 2 takes the filter.
		Name:     "where_pushdown_lookup_second_clause",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if z_name eq deux | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "a_name": "one", "z_name": "deux"},
			{"link": "l6", "a_name": "three", "z_name": "deux"},
		},
	},
	{
		// A different filter on each clause of one table.
		Name:     "where_pushdown_lookup_both_clauses",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if a_name eq one -if z_name eq deux | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "a_name": "one", "z_name": "deux"},
		},
	},
	{
		// The where is past an include that keeps its column.
		Name:     "where_pushdown_past_include",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} include link a_name z_name | {{.bin}} where -if a_name eq two`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l3", "a_name": "two", "z_name": "one"},
		},
	},
	{
		// One condition moves left and one into the table.
		Name:     "where_pushdown_left_and_right",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if link ne l1 -if a_name eq one | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l2", "a_name": "one", "z_name": "one"},
		},
	},
	{
		// relationship_name goes into the last join; a_name crosses it into the first.
		Name:     "where_pushdown_chain",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name | {{.bin}} join {{.data}}/lookup_groups.csv -using link | {{.bin}} include link a_name grp | {{.bin}} where -if a_name eq one -if grp eq g2`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l2", "a_name": "one", "grp": "g2"},
		},
	},
	{
		// A negated condition keeps its sense in the table.
		Name:     "where_pushdown_negated",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where +if a_name eq one | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l3", "a_name": "two", "z_name": "one"},
			{"link": "l3", "a_name": "deux", "z_name": "one"},
			{"link": "l6", "a_name": "three", "z_name": "two"},
			{"link": "l6", "a_name": "three", "z_name": "deux"},
		},
	},
	{
		// An OR spans both clauses, so it stays after the join.
		Name:     "where_pushdown_or_stays",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if a_name eq one + -if z_name eq one | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l3", "a_name": "two", "z_name": "one"},
			{"link": "l3", "a_name": "deux", "z_name": "one"},
			{"link": "l1", "a_name": "one", "z_name": "two"},
			{"link": "l1", "a_name": "one", "z_name": "deux"},
			{"link": "l2", "a_name": "one", "z_name": "one"},
		},
	},
	{
		// The renamed column compares as the table column's type.
		Name:     "where_pushdown_numeric_type",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as rank a_rank | {{.bin}} where -if a_rank gt 15 | {{.bin}} include link a_rank`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l3", "a_rank": 20},
			{"link": "l3", "a_rank": 21},
			{"link": "l6", "a_rank": 30},
		},
	},
	{
		// A left join keeps unmatched rows, so the filter cannot go into the table: l5 must not come back.
		Name: "where_pushdown_left_join_stays",
		Skip: map[string]string{
			"go-typed":    "join -type left has no typed form (DFC124 §3)",
			"go-parallel": "join -type left has no typed form (DFC124 §3)",
			"go-lib":      "join -type left has no typed form (DFC124 §3)",
		},
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -type left | {{.bin}} where -if kind_name eq one | {{.bin}} include link kind_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "kind_name": "one"},
			{"link": "l2", "kind_name": "one"},
			{"link": "l4", "kind_name": "one"},
		},
	},
	{
		// An update between the join and the where changes the column, so the where must not cross it.
		Name:     "where_pushdown_after_update_stays",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name | {{.bin}} update -set a_name Q -if link eq l1 | {{.bin}} where -if a_name eq Q | {{.bin}} include link a_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "a_name": "Q"},
		},
	},
	{
		// A sort says which order -collect lists, on every engine. The optimiser
		// deleted this sort until 2026-11-07.
		Name:     "order_sort_desc_then_collect",
		Pipeline: `{{.bin}} from csv {{.data}}/rows_in_order.csv | {{.bin}} where -if-expr 'n % 5000 == 0' | {{.bin}} sort -desc n | {{.bin}} group-by g -collect n c | {{.bin}} sort g | {{.bin}} include g c | {{.bin}} limit 1`,
		Ordered:  true,
	},
	{
		Name:     "order_sort_then_first_last_string_agg",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_kinds.csv | {{.bin}} sort -desc rank | {{.bin}} group-by -first kind_name f -last kind_name l -string-agg kind_name : j`,
		Golden:   []map[string]any{{"f": "three", "l": "one", "j": "three:deux:two:one"}},
	},
	{
		// Two joins on one key, nothing filtered: DataFusion called the key
		// ambiguous until the first join was nested.
		Name:     "join_using_chain_same_key",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_groups.csv -using link | {{.bin}} join {{.data}}/lookup_owners.csv -using link | {{.bin}} include link grp owner`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "grp": "g1", "owner": "o1"},
			{"link": "l2", "grp": "g2", "owner": "o1"},
			{"link": "l3", "grp": "g1", "owner": "o2"},
		},
	},
	{
		// Two filtered sides at one level: Postgres needs an alias for each.
		Name:     "where_pushdown_two_filtered_sides",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_groups.csv -using link | {{.bin}} join {{.data}}/lookup_owners.csv -using link | {{.bin}} include link grp owner | {{.bin}} where -if grp eq g1 -if owner eq o1`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "grp": "g1", "owner": "o1"},
		},
	},
	{
		// A side that is one file's read splits like the file.
		Name:     "where_pushdown_procsub_side",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join <({{.bin}} from csv {{.data}}/lookup_kinds.csv) -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if a_name eq one | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "a_name": "one", "z_name": "two"},
			{"link": "l1", "a_name": "one", "z_name": "deux"},
			{"link": "l2", "a_name": "one", "z_name": "one"},
		},
	},
	{
		// A side with its own pipeline is not split; the result is the same.
		Name:     "where_pushdown_filtered_side_no_split",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join <({{.bin}} from csv {{.data}}/lookup_kinds.csv | {{.bin}} where -if rank lt 30) -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if a_name eq one | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"link": "l1", "a_name": "one", "z_name": "two"},
			{"link": "l1", "a_name": "one", "z_name": "deux"},
			{"link": "l2", "a_name": "one", "z_name": "one"},
		},
	},
	{
		// Nothing matches: the empty right side must give no rows in every lane.
		Name:     "where_pushdown_no_match",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if a_name eq nothing | {{.bin}} include link a_name z_name`,
		Ordered:  false,
		Golden:   []map[string]any{},
	},
	{
		// Both keys of l7 match two rows. A split lookup must give the rows in
		// the order the one stage does: the sort fixes the links, the table the rest.
		Name:     "where_pushdown_split_keeps_order",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links_multi.csv | {{.bin}} sort link | {{.bin}} join {{.data}}/lookup_kinds.csv -on a_kind kind -as kind_name a_name - -on z_kind kind -as kind_name z_name | {{.bin}} where -if z_name ne nothing | {{.bin}} include link a_name z_name`,
		Ordered:  true,
		Skip:     equivNoSQL("a join does not keep a sort's order in SQL; the order under test is the Go lanes' split"),
		Golden: []map[string]any{
			{"link": "l7", "a_name": "two", "z_name": "two"},
			{"link": "l7", "a_name": "two", "z_name": "deux"},
			{"link": "l7", "a_name": "deux", "z_name": "two"},
			{"link": "l7", "a_name": "deux", "z_name": "deux"},
			{"link": "l8", "a_name": "one", "z_name": "two"},
			{"link": "l8", "a_name": "one", "z_name": "deux"},
		},
	},
	{
		// One clause with -as over a <(pipeline)> side: the side drops K3,
		// so l6 goes too; the side is read once for the clause.
		Name: "lookup_join_procsub_one_clause",
		Pipeline: `{{.bin}} from csv {{.data}}/lookup_links.csv | ` +
			`{{.bin}} join <({{.bin}} from csv {{.data}}/lookup_kinds.csv | {{.bin}} where -if rank lt 30) -on a_kind kind -as kind_name a_name | ` +
			`{{.bin}} include link a_name`,
		Ordered: false,
		Golden: []map[string]any{
			{"link": "l3", "a_name": "two"},
			{"link": "l3", "a_name": "deux"},
			{"link": "l1", "a_name": "one"},
			{"link": "l2", "a_name": "one"},
			{"link": "l4", "a_name": "one"},
		},
	},
	{
		// One-to-many inner join: customer 4 has two orders and must
		// appear twice. Typed emitted HashJoin (last match per key) until
		// v4.108, so dan lost an order in that lane only.
		Name: "join_one_to_many",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} distinct | ` +
			`{{.bin}} join <({{.bin}} from csv {{.data}}/setops_orders.csv | {{.bin}} exclude city) -on id cust | ` +
			`{{.bin}} include id name order_id`,
		Ordered: false,
		Golden: []map[string]any{
			{"id": 1, "name": "alice", "order_id": 10},
			{"id": 4, "name": "dan", "order_id": 11},
			{"id": 4, "name": "dan", "order_id": 12},
		},
	},
	{
		// join -on with DIFFERENT names keeps both key fields; the SQL
		// rendering said ON t1.id = t2.cust with no t1/t2 defined.
		Name: "join_on_different_names",
		Pipeline: `{{.bin}} from csv {{.data}}/setops_left.csv | {{.bin}} distinct | ` +
			`{{.bin}} join <({{.bin}} from csv {{.data}}/setops_orders.csv | {{.bin}} where -if amount gt 1 | {{.bin}} exclude city) -on id cust | ` +
			`{{.bin}} include id cust name order_id`,
		Ordered: false,
		Golden: []map[string]any{
			{"id": 1, "cust": 1, "name": "alice", "order_id": 10},
			{"id": 4, "cust": 4, "name": "dan", "order_id": 11},
			{"id": 4, "cust": 4, "name": "dan", "order_id": 12},
		},
	},
	{
		// ASOF join (DFC137 §2), backward: each trade takes the latest
		// quote at or before its time within its symbol; the left ts is
		// the row's (the right's same-named key/time are not merged).
		Name:     "asof_backward",
		Pipeline: `{{.bin}} from csv {{.data}}/asof_trades.csv | {{.bin}} join {{.data}}/asof_quotes.csv -using sym -asof ts`,
		Ordered:  false,
		Golden: []map[string]any{
			{"trade": "t3", "sym": "A", "ts": 49, "q": "a30"},
			{"trade": "t4", "sym": "B", "ts": 100, "q": "b90"},
			{"trade": "t2", "sym": "A", "ts": 30, "q": "a30"},
		},
	},
	{
		Name:     "asof_left",
		Pipeline: `{{.bin}} from csv {{.data}}/asof_trades.csv | {{.bin}} join {{.data}}/asof_quotes.csv -using sym -asof ts -type left | {{.bin}} include trade q`,
		Ordered:  false,
		Golden: []map[string]any{
			{"trade": "t3", "q": "a30"}, {"trade": "t1"}, {"trade": "t4", "q": "b90"},
			{"trade": "t2", "q": "a30"}, {"trade": "t5"}, {"trade": "t6"},
		},
		Skip: map[string]string{"go-typed": "an unmatched row's right fields are absent, which a typed struct cannot hold (DFC124 §3)", "go-parallel": "same as go-typed"},
	},
	{
		// Forward and strict against a filtered pipeline: t2 (30) has no
		// quote strictly after 30 under 50; t1 (5) takes a10; t6 (15) b20.
		Name:     "asof_forward_strict_procsub",
		Pipeline: `{{.bin}} from csv {{.data}}/asof_trades.csv | {{.bin}} join <({{.bin}} from csv {{.data}}/asof_quotes.csv | {{.bin}} where -if ts lt 50) -using sym -asof ts -after -strict | {{.bin}} include trade q`,
		Ordered:  false,
		Golden:   []map[string]any{{"trade": "t1", "q": "a10"}, {"trade": "t6", "q": "b20"}},
	},
	{
		// -tolerance on a numeric axis: t3 is 19 past a30, too far.
		Name:     "asof_tolerance",
		Pipeline: `{{.bin}} from csv {{.data}}/asof_trades.csv | {{.bin}} join {{.data}}/asof_quotes.csv -using sym -asof ts -tolerance 10 | {{.bin}} include trade q`,
		Ordered:  false,
		Golden:   []map[string]any{{"trade": "t4", "q": "b90"}, {"trade": "t2", "q": "a30"}},
	},
	{
		// No equality key (one series) and different time names: both
		// time fields stay in the row.
		Name:     "asof_no_key_asof_on",
		Pipeline: `{{.bin}} from csv {{.data}}/asof_trades.csv | {{.bin}} join {{.data}}/asof_readings.csv -asof-on ts qts | {{.bin}} include trade qts q`,
		Ordered:  false,
		Golden: []map[string]any{
			{"trade": "t3", "qts": 30, "q": "r30"}, {"trade": "t4", "qts": 50, "q": "r50"},
			{"trade": "t2", "qts": 30, "q": "r30"}, {"trade": "t6", "qts": 10, "q": "r10"},
		},
	},
	{
		// A time axis with a duration tolerance: e3 has no reading within
		// 5 minutes before it.
		Name:     "asof_time_tolerance",
		Pipeline: `{{.bin}} from csv {{.data}}/asof_events_time.csv -type at time | {{.bin}} join <({{.bin}} from csv {{.data}}/asof_readings_time.csv -type at time) -asof at -tolerance 5m | {{.bin}} include ev r`,
		Ordered:  false,
		Golden:   []map[string]any{{"ev": "e1", "r": "r0"}, {"ev": "e2", "r": "r10"}},
	},
	{
		// sort -spill (DFC137 §1): a 1 KB run budget over the 20-row
		// fixture makes many runs and a real merge; the output must be
		// exactly the in-memory sort's, ordered, in every lane (SQL drops
		// the flag: spilling is the engine's job). Salary ties are broken
		// by name so the order is total.
		Name:     "sort_spill_ordered",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept -desc salary name -spill {{.data}} -memory 1K | {{.bin}} include name dept salary`,
		Ordered:  true,
	},
	{
		// group-by -spill: the sorted-run group-by must equal the hashed
		// one, aggregates that need the whole group (median) included.
		Name:     "group_by_spill",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept city -count n -sum salary total -median salary med -spill {{.data}} -memory 1K`,
		Ordered:  false,
	},
	{
		Name: "join_procsub_csv",
		Pipeline: `{{.bin}} from csv {{.data}}/orders.csv | ` +
			`{{.bin}} join <({{.bin}} from csv {{.data}}/customers.csv) -using customer_id | ` +
			`{{.bin}} include order_id product country tier`,
		Ordered: false,
		Golden: []map[string]any{
			{"order_id": 1, "product": "Widget", "country": "US", "tier": "gold"},
			{"order_id": 2, "product": "Gadget", "country": "US", "tier": "bronze"},
			{"order_id": 3, "product": "Doohickey", "country": "FR", "tier": "silver"},
			{"order_id": 4, "product": "Widget", "country": "UK", "tier": "silver"},
		},
	},
	{
		// A bare `limit` (no N) and `offset 0` are pass-throughs (a limit
		// stage you dial off by deleting the number) and MUST vanish from
		// generated go/sql/ssql — every lane must return exactly the
		// where result.
		Name:     "limit_bare_passthrough",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 15 | {{.bin}} offset 0 | {{.bin}} limit`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20},
			{"id": 1, "city": "Oslo", "pop": 31},
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 2, "city": "Delhi", "pop": 29},
			{"id": 11, "city": "Bogota", "pop": 25},
		},
	},
	{
		// Two consecutive wheres, the first with two OR clauses: (A OR B)
		// AND C. The optimiser's where-merge concatenated the argument
		// lists — A OR (B AND C) — so every generated-Go lane filtered
		// wrong until 2026-09-10; it now merges single-clause stages only.
		Name:     "where_or_then_where_is_and",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 15 + -if city eq Lima | {{.bin}} where -if pop lt 30 | {{.bin}} include id city pop`,
		Ordered:  false,
	},
	{
		// `update -set-bucket FIELD SOURCE WIDTH` is the flag spelling of
		// -set-expr FIELD 'bucket(SOURCE, "WIDTH")' (one implementation,
		// exprfn.SnapNanos); both must agree with each other and with
		// DuckDB, where bucket() translates to a magnitude-detecting CASE.
		Name:     "set_bucket_flag_seconds",
		Pipeline: `{{.bin}} from {{.data}}/epochs.csv | {{.bin}} update -set-bucket m ts 1m | {{.bin}} group-by m -sum v total -count n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"m": 1699999980, "total": 30, "n": 2},
			{"m": 1700000040, "total": 120, "n": 3},
		},
	},
	{
		Name:     "set_bucket_expr_seconds",
		Pipeline: `{{.bin}} from {{.data}}/epochs.csv | {{.bin}} update -set-expr m 'bucket(ts, "1m")' | {{.bin}} group-by m -sum v total -count n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"m": 1699999980, "total": 30, "n": 2},
			{"m": 1700000040, "total": 120, "n": 3},
		},
	},
	{
		// Milliseconds: the unit is read from the value's magnitude.
		Name:     "set_bucket_flag_millis",
		Pipeline: `{{.bin}} from {{.data}}/epochs_ms.csv | {{.bin}} update -set-bucket m ts 1m | {{.bin}} include id m`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "m": 1700000040000},
			{"id": 1, "m": 1699999980000},
			{"id": 5, "m": 1700000040000},
			{"id": 2, "m": 1699999980000},
			{"id": 4, "m": 1700000040000},
		},
	},
	{
		// String aggregates: max/min over a text column in -expr, in every
		// Go lane (typed lowering has no shape for max, so it falls back to
		// record codegen — the result must still agree). SQL has no -expr.
		Name:     "expr_agg_string_max_min",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -expr 'max(hire_date)' latest -expr 'min(hire_date)' earliest -expr 'first(name)' first_seen -expr 'last(name)' last_seen -expr 'max(salary * 2)' top2 -count n`,
		Ordered:  false,
		Skip:     map[string]string{"duckdb": "group-by -expr has no SQL translation (expression aggregations are ssql-specific)"},
	},
	{
		// -min/-max FLAGS on a string field, in every lane. Until v4.99.0
		// exec and record codegen used Min[float64], which reported 0 for
		// every group while typed refused and DuckDB answered — the
		// top-by-string shape again (DFC129 §2). MinOf/MaxOf keep the
		// field's type; the Golden is the independent oracle (hand-checked
		// against the fixture: per dept the alphabetically first and last
		// name, and the salary range).
		Name:     "groupby_min_max_string",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -min name first_name -max name last_name -min salary lo -max salary hi`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "first_name": "Alice", "last_name": "Eve", "lo": 88000, "hi": 105000},
			{"dept": "Sales", "first_name": "Bob", "last_name": "Frank", "lo": 65000, "hi": 82000},
			{"dept": "Marketing", "first_name": "David", "last_name": "Grace", "lo": 72000, "hi": 78000},
		},
	},
	{
		// DFC129 phase 1: -first/-last/-any are ARRIVAL order — file order
		// on a file source in every lane (exec walks the group's rows,
		// record codegen the same, the typed parallel merge is in shard
		// order, DuckDB's first/last on a single-threaded small scan).
		// Golden from the fixture: per dept the first and last name in
		// file order.
		Name:     "groupby_first_last_any",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -first name first_name -last name last_name -any city a_city -count n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "first_name": "Alice", "last_name": "Eve", "a_city": "SF", "n": 3},
			{"dept": "Sales", "first_name": "Bob", "last_name": "Frank", "a_city": "NYC", "n": 2},
			{"dept": "Marketing", "first_name": "David", "last_name": "Grace", "a_city": "Chicago", "n": 2},
		},
	},
	{
		// The same first/last under -presorted, which forces the SERIAL
		// typed group-by (GroupByOrdered): on the sharded parallel path the
		// 7-row fixture is one row per shard, so Merge alone decides the
		// answer and a wrong Add is invisible — this case is the one that
		// exercises Add's arrival order (watched it fail on a planted
		// last-as-first Add). Sorted by dept then name, so the Golden is
		// defined in every lane.
		Name:     "groupby_first_last_presorted_serial",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept name | {{.bin}} group-by dept -presorted -first name first_name -last name last_name -string-agg name "," names`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "first_name": "Alice", "last_name": "Eve", "names": "Alice,Carol,Eve"},
			{"dept": "Sales", "first_name": "Bob", "last_name": "Frank", "names": "Bob,Frank"},
			{"dept": "Marketing", "first_name": "David", "last_name": "Grace", "names": "David,Grace"},
		},
	},
	{
		// DFC129 phase 1: -count-distinct (a set per group, merged by
		// union) and -string-agg (arrival order, shared value formatting —
		// the salary column is an int, joined as digits in every lane
		// including DuckDB's string_agg). level is distinct per dept as
		// {7,9,6} {4,8} {5,6}: 3, 2, 2.
		Name:     "groupby_count_distinct_string_agg",
		Skip:     map[string]string{"postgres": "string_agg in arrival order: Postgres feeds the aggregate through an unstable sort by the group key"},
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -count-distinct level levels -count-distinct city cities -string-agg name ", " members -string-agg salary ";" pays`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "levels": 3, "cities": 1, "members": "Alice, Carol, Eve", "pays": "95000;105000;88000"},
			{"dept": "Sales", "levels": 2, "cities": 1, "members": "Bob, Frank", "pays": "65000;82000"},
			{"dept": "Marketing", "levels": 2, "cities": 1, "members": "David, Grace", "pays": "72000;78000"},
		},
	},
	{
		// Order-sensitive aggregates under -cube: the typed rollup merges
		// parent levels from detail-group STATE, which would join strings
		// in group order; it therefore ejects first/last/any/string-agg to
		// record codegen, and every lane must still agree with exec's
		// row-walking Rollup. count-distinct stays typed (set union).
		Name:     "groupby_cube_order_sensitive_aggs",
		Skip:     map[string]string{"postgres": "first/string_agg in arrival order: Postgres's aggregate input order is undefined (unstable sort by the group key)"},
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept status -first name f -string-agg name "," m -count-distinct city c -count n -cube`,
		Ordered:  false,
	},
	{
		// DFC129 phase 2: median and a percentile — the continuous quantile
		// (DuckDB quantile_cont / Postgres percentile_cont), one shared
		// interpolation (ssql.QuantileCont) in every Go lane. Golden from
		// DuckDB and Python on the fixture.
		Name:     "groupby_stats_quantiles",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -median salary med -percentile salary 0.9 p90 -count n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "med": 95000, "p90": 103000, "n": 3},
			{"dept": "Sales", "med": 73500, "p90": 80300, "n": 2},
			{"dept": "Marketing", "med": 75000, "p90": 77400, "n": 2},
		},
	},
	{
		// DFC129 phase 2: sample stddev and variance (Welford; the typed
		// parallel lane merges shard states). Floating-point summation is
		// order-dependent, so a parallel merge can differ from the serial
		// pass in the LAST digit on arbitrary data (as -avg and -sum can);
		// this fixture's variances are exact (73e6, 144.5e6, 18e6), so the
		// Golden — DuckDB's stddev_samp/var_samp — must match bit for bit.
		Name:     "groupby_stats_spread",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -stddev salary sd -variance salary v`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "sd": 8544.003745317532, "v": 73000000},
			{"dept": "Sales", "sd": 12020.815280171308, "v": 144500000},
			{"dept": "Marketing", "sd": 4242.640687119285, "v": 18000000},
		},
	},
	{
		// DFC129 phase 2: -mode keeps the field's type and breaks ties by
		// FIRST arrival — level is all-distinct per dept, so the answer is
		// the first row's level (7, 4, 5), which is also what DuckDB's mode
		// returns on a single-threaded scan; city has a clear winner.
		Name:     "groupby_mode",
		Skip:     map[string]string{"postgres": "mode ties: Postgres's mode() returns the smallest tied value, ssql the first seen"},
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -mode city top_city -mode level top_level`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "top_city": "SF", "top_level": 7},
			{"dept": "Sales", "top_city": "NYC", "top_level": 4},
			{"dept": "Marketing", "top_city": "Chicago", "top_level": 5},
		},
	},
	{
		// Statistics under -cube stay on the typed rollup path (quantile
		// lists concatenate, mode counts add with offset first-seen
		// indices, count-distinct sets union) and must agree with exec's
		// row-walking Rollup. stddev is left out here: parent levels merge
		// Welford states, which can differ from the serial pass in the last
		// digit (see groupby_stats_spread).
		Name:     "groupby_cube_stats",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept status -median salary med -mode city mc -count-distinct level lv -count n -cube`,
		Ordered:  false,
	},
	{
		// -sum / -avg are compensated (Neumaier) in every Go lane: group a
		// sums to exactly 1 where plain float64 addition — and DuckDB's
		// SUM(DOUBLE) and kahan_sum — return 0. The typed parallel lane
		// merges compensated shard states and keeps the 1 too.
		Name:     "groupby_sum_compensated",
		Pipeline: `{{.bin}} from csv {{.data}}/precision.csv | {{.bin}} group-by k -sum x total -avg x mean -count n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"k": "a", "total": 1, "mean": 1.0 / 3, "n": 3},
			{"k": "b", "total": 0.6, "mean": 0.19999999999999998, "n": 3}, // 0.6/3 in float64
		},
		Skip: map[string]string{"duckdb": "DuckDB's SUM(DOUBLE) (and kahan_sum) lose the unit in 1e16 + 1 - 1e16; ssql's Neumaier sum keeps it"},
	},
	{
		// DFC129 phase 3: -arg-max FIELD BY R / -arg-min — FIELD at the
		// extreme BY, ties to first arrival, BY ordered like -min (numbers,
		// strings, times), the carried FIELD keeps its type. Golden from
		// DuckDB's arg_max/arg_min on the fixture.
		Name:     "groupby_arg_max_min",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -arg-max name salary top -arg-min name salary low -arg-max name level senior -arg-min hire_date salary low_hired -max salary top_salary`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "top": "Carol", "low": "Eve", "senior": "Carol", "low_hired": "2019-08-30", "top_salary": 105000},
			{"dept": "Sales", "top": "Frank", "low": "Bob", "senior": "Frank", "low_hired": "2021-06-01", "top_salary": 82000},
			{"dept": "Marketing", "top": "Grace", "low": "David", "senior": "Grace", "low_hired": "2020-04-22", "top_salary": 78000},
		},
	},
	{
		// The same under -presorted, which forces the serial typed
		// group-by so the accumulator's Add (not only Merge) decides — the
		// fixture is one row per shard on the parallel path.
		Name:     "groupby_arg_max_presorted_serial",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept name | {{.bin}} group-by dept -presorted -arg-max name salary top -arg-min name salary low`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering", "top": "Carol", "low": "Eve"},
			{"dept": "Sales", "top": "Frank", "low": "Bob"},
			{"dept": "Marketing", "top": "Grace", "low": "David"},
		},
	},
	{
		// -arg-max under -cube: order-sensitive on ties, so the typed
		// rollup ejects it to record codegen (like first/last); every lane
		// must still match exec's row-walking Rollup.
		Name:     "groupby_cube_arg_max",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept status -arg-max name salary top -count n -cube`,
		Ordered:  false,
	},
	// ---- window (DFC130 unit 0): the command had no differential coverage
	// before 2026-09-15. Fixture: employees.csv — within each dept the
	// salaries are in neither file nor alphabetical order, so a wrong
	// ordering diverges. Goldens from DuckDB.
	{
		Name:     "window_ranking_by_salary_desc",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -desc -row-number rn -rank rk -dense-rank dr -ntile 2 nt -percent-rank pr | {{.bin}} include name rn rk dr nt pr`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Carol", "rn": 1, "rk": 1, "dr": 1, "nt": 1, "pr": 0},
			{"name": "Alice", "rn": 2, "rk": 2, "dr": 2, "nt": 1, "pr": 0.5},
			{"name": "Eve", "rn": 3, "rk": 3, "dr": 3, "nt": 2, "pr": 1},
			{"name": "Frank", "rn": 1, "rk": 1, "dr": 1, "nt": 1, "pr": 0},
			{"name": "Bob", "rn": 2, "rk": 2, "dr": 2, "nt": 2, "pr": 1},
			{"name": "Grace", "rn": 1, "rk": 1, "dr": 1, "nt": 1, "pr": 0},
			{"name": "David", "rn": 2, "rk": 2, "dr": 2, "nt": 2, "pr": 1},
		},
	},
	{
		// Without -order a frame unbounded both ways is the whole partition
		// in every lane, so it has a SQL translation (no ORDER BY, no
		// frame dependence on arrival order).
		Name:     "window_no_order_whole_partition",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -preceding -1 -following -1 -sum salary tot -count n | {{.bin}} include name tot n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Alice", "tot": 288000, "n": 3}, {"name": "Carol", "tot": 288000, "n": 3}, {"name": "Eve", "tot": 288000, "n": 3},
			{"name": "Bob", "tot": 147000, "n": 2}, {"name": "Frank", "tot": 147000, "n": 2},
			{"name": "David", "tot": 150000, "n": 2}, {"name": "Grace", "tot": 150000, "n": 2},
		},
	},
	{
		// Without -order the default frame runs over the rows as they
		// arrive (file order here). SQL cannot see arrival order: DuckDB
		// made the whole partition the frame (found 2026-10-20), so
		// generate sql refuses by design; the go lanes must agree with exec.
		Name:     "window_no_order_running_arrival",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -sum salary run -row-number rn | {{.bin}} include name run rn`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Alice", "run": 95000, "rn": 1}, {"name": "Bob", "run": 65000, "rn": 1}, {"name": "Carol", "run": 200000, "rn": 2},
			{"name": "David", "run": 72000, "rn": 1}, {"name": "Eve", "run": 288000, "rn": 3}, {"name": "Frank", "run": 147000, "rn": 2},
			{"name": "Grace", "run": 150000, "rn": 2},
		},
		Skip: map[string]string{"duckdb": "window -sum without -order has no SQL translation (the frame runs in arrival order, which SQL cannot see) — refuses loudly by design"},
	},
	{
		// LAG/LEAD at the partition edge have no value: exec omits the
		// field, SQL yields NULL — the canonical form must treat them alike.
		Name:     "window_offset_by_salary",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -lag salary 1 prev -lead salary 1 next -first salary lo -last salary hi | {{.bin}} include name prev next lo hi`,
		Ordered:  false,
	},
	{
		// `prev != nil` after a LAG guards the first row of each partition.
		// generate sql lowered `!= nil` to `<> NULL`, which is never true,
		// so DuckDB returned NO rows while exec, record and typed returned
		// the guarded ones — the codelab's sensor-delta pipeline, found by
		// Ross on 2026-09-30 comparing `run` with `generate sql -run`.
		// Golden by hand: salary ascending within dept, delta = salary −
		// previous salary.
		Name:     "window_lag_nil_guard",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -lag salary 1 prev | {{.bin}} where -if-expr 'prev != nil' | {{.bin}} update -set-expr delta 'salary - prev' | {{.bin}} include name delta`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Alice", "delta": 7000},
			{"name": "Carol", "delta": 10000},
			{"name": "Frank", "delta": 17000},
			{"name": "Grace", "delta": 6000},
		},
	},
	{
		// The complement: `== nil` selects the partition's first row (the
		// lowest salary per dept). Golden by hand.
		Name:     "window_lag_eq_nil",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -lag salary 1 prev | {{.bin}} where -if-expr 'prev == nil' | {{.bin}} include name`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve"},
			{"name": "Bob"},
			{"name": "David"},
		},
	},
	{
		// Running aggregates over ssql's default frame (ROWS UNBOUNDED
		// PRECEDING → CURRENT ROW), ordered by salary within dept.
		Name:     "window_running_aggregates",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -sum salary run -avg salary ravg -count n -min salary mn -max salary mx | {{.bin}} include name run ravg n mn mx`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "run": 88000, "ravg": 88000, "n": 1, "mn": 88000, "mx": 88000},
			{"name": "Alice", "run": 183000, "ravg": 91500, "n": 2, "mn": 88000, "mx": 95000},
			{"name": "Carol", "run": 288000, "ravg": 96000, "n": 3, "mn": 88000, "mx": 105000},
			{"name": "Bob", "run": 65000, "ravg": 65000, "n": 1, "mn": 65000, "mx": 65000},
			{"name": "Frank", "run": 147000, "ravg": 73500, "n": 2, "mn": 65000, "mx": 82000},
			{"name": "David", "run": 72000, "ravg": 72000, "n": 1, "mn": 72000, "mx": 72000},
			{"name": "Grace", "run": 150000, "ravg": 75000, "n": 2, "mn": 72000, "mx": 78000},
		},
	},
	{
		// The default frame with TIED order values. ssql's default is ROWS
		// (cumulative by row); SQL's default with ORDER BY is RANGE, which
		// includes the current row's peers — the translator used to leave
		// the frame implicit and DuckDB summed whole peer groups. Found by
		// this case; the frame is now always rendered explicitly.
		Name:     "window_default_frame_with_ties",
		Skip:     map[string]string{"postgres": "ROWS frame over tied order keys: Postgres's sort is not stable, so which peer comes first is undefined"},
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order status -sum salary run -last name lastn -count cnt | {{.bin}} include name run lastn cnt`,
		Ordered:  false,
	},
	{
		Name:     "window_rows_frame_moving",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -preceding 1 -following 1 -avg salary mavg -sum salary msum -count mn | {{.bin}} include name mavg msum mn`,
		Ordered:  false,
	},
	{
		Name:     "window_unbounded_frame",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -preceding -1 -following -1 -sum salary total -max salary top -first name lowest_paid | {{.bin}} include name total top lowest_paid`,
		Ordered:  false,
	},
	{
		// Two clauses: a per-dept ascending numbering and a global descending
		// one. The SQL translator recognised only a bare "-" as the clause
		// separator (autocli's is "+"), so both clauses collapsed into one and
		// the second clause's -desc re-sorted the first. Found by this case.
		Name:     "window_two_clauses",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -row-number rn_in_dept + -order salary -desc -row-number rn_overall | {{.bin}} include name rn_in_dept rn_overall`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "rn_in_dept": 1, "rn_overall": 3},
			{"name": "Alice", "rn_in_dept": 2, "rn_overall": 2},
			{"name": "Carol", "rn_in_dept": 3, "rn_overall": 1},
			{"name": "Bob", "rn_in_dept": 1, "rn_overall": 7},
			{"name": "Frank", "rn_in_dept": 2, "rn_overall": 4},
			{"name": "David", "rn_in_dept": 1, "rn_overall": 6},
			{"name": "Grace", "rn_in_dept": 2, "rn_overall": 5},
		},
	},
	{
		// Global ranking with a tie (level 6 twice): RANK skips, DENSE_RANK
		// does not, PERCENT_RANK uses RANK − 1.
		Name:     "window_global_ranking_with_ties",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -order level -rank rk -dense-rank dr -percent-rank pr -row-number rn | {{.bin}} include name level rk dr pr`,
		Ordered:  false,
	},
	{
		// -presorted: the streaming O(1)-memory path, fed by an explicit sort.
		Name:     "window_presorted_streaming",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept salary | {{.bin}} window -presorted -partition dept -order salary -row-number rn -sum salary run -lag salary 1 prev | {{.bin}} include name rn run prev`,
		Ordered:  false,
	},
	// ---- window, DFC130 unit 1: cume_dist, nth_value, lag/lead defaults,
	// count(field). Goldens from DuckDB.
	{
		Name:     "window_cume_dist_nth_value_count_field",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -cume-dist cd -nth-value name 2 second -count-field name n | {{.bin}} include name cd second n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "cd": 1.0 / 3, "n": 1},
			{"name": "Alice", "cd": 2.0 / 3, "second": "Alice", "n": 2},
			{"name": "Carol", "cd": 1, "second": "Alice", "n": 3},
			{"name": "Bob", "cd": 0.5, "n": 1},
			{"name": "Frank", "cd": 1, "second": "Frank", "n": 2},
			{"name": "David", "cd": 0.5, "n": 1},
			{"name": "Grace", "cd": 1, "second": "Grace", "n": 2},
		},
	},
	{
		// LAG/LEAD with a default: a typed literal (0 → int, "none" → string)
		// stands in at the partition edge in every lane, including the SQL
		// third argument.
		Name:     "window_lag_lead_default",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -lag-default salary 1 0 prev -lead-default name 1 none next | {{.bin}} include name prev next`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "prev": 0, "next": "Alice"},
			{"name": "Alice", "prev": 88000, "next": "Carol"},
			{"name": "Carol", "prev": 95000, "next": "none"},
			{"name": "Bob", "prev": 0, "next": "Frank"},
			{"name": "Frank", "prev": 65000, "next": "none"},
			{"name": "David", "prev": 0, "next": "Grace"},
			{"name": "Grace", "prev": 72000, "next": "none"},
		},
	},
	{
		// NTH_VALUE and COUNT(field) over a bounded ROWS frame (1 preceding).
		Name:     "window_bounded_nth_value_count_field",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -preceding 1 -following 0 -nth-value salary 2 nth2 -count-field salary c2 | {{.bin}} include name nth2 c2`,
		Ordered:  false,
	},
	{
		// COUNT(field) must skip missing values: prev is absent on each
		// partition's first row (LAG with no earlier row), NULL in SQL.
		Name:     "window_count_field_skips_missing",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -lag salary 1 prev | {{.bin}} window -partition dept -order salary -count-field prev n_prev -count n_all | {{.bin}} include name n_prev n_all`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "n_prev": 0, "n_all": 1},
			{"name": "Alice", "n_prev": 1, "n_all": 2},
			{"name": "Carol", "n_prev": 2, "n_all": 3},
			{"name": "Bob", "n_prev": 0, "n_all": 1},
			{"name": "Frank", "n_prev": 1, "n_all": 2},
			{"name": "David", "n_prev": 0, "n_all": 1},
			{"name": "Grace", "n_prev": 1, "n_all": 2},
		},
	},
	{
		// The same four on the -presorted streaming path (ring buffers and
		// delayed emission with a default) must equal the materialised path.
		Name:     "window_presorted_unit1_functions",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept salary | {{.bin}} window -presorted -partition dept -order salary -nth-value name 2 second -count-field name n -lag-default salary 1 0 prev -lead-default name 1 none next | {{.bin}} include name second n prev next`,
		Ordered:  false,
	},
	// ---- window, DFC130 unit 2: registry aggregates over the frame.
	{
		// Rolling sample stddev/variance are ABSENT for a one-row frame (SQL's
		// NULL — the library's Welford says 0 for group-by, the frame path
		// says nothing below two rows); rolling median and quantile.
		Name:     "window_rolling_stats",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -stddev salary sd -variance salary v -median salary med -percentile salary 0.9 p90 | {{.bin}} include name sd v med p90`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "med": 88000, "p90": 88000},
			{"name": "Alice", "sd": 4949.747468305833, "v": 24500000, "med": 91500, "p90": 94300},
			{"name": "Carol", "sd": 8544.003745317532, "v": 73000000, "med": 95000, "p90": 103000},
			{"name": "Bob", "med": 65000, "p90": 65000},
			{"name": "Frank", "sd": 12020.815280171308, "v": 144500000, "med": 73500, "p90": 80300},
			{"name": "David", "med": 72000, "p90": 72000},
			{"name": "Grace", "sd": 4242.640687119285, "v": 18000000, "med": 75000, "p90": 77400},
		},
	},
	{
		// -presorted after a matching sort with a bounded preceding frame:
		// exec streams (StreamWindow), the typed lane runs the presorted
		// window over the sort's rows in place (2026-10-29), DuckDB sorts
		// for itself; all must agree.
		// Unordered: a SQL window's output has no defined order without a
		// final ORDER BY, and DataFusion drops the sort below it, so its
		// partitions came back in scheduling order under a loaded lane run
		// (2026-10-30) — the values are what this case pins.
		Name:     "window_presorted_bounded",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept salary | {{.bin}} window -presorted -partition dept -order salary -preceding 1 -sum salary s2 -avg salary a2 -count n2 -row-number rn | {{.bin}} include name dept s2 a2 n2 rn`,
		Ordered:  false,
	},
	{
		// The same statistics over a bounded moving frame (ROWS 1 PRECEDING
		// to 1 FOLLOWING): every row has at least two, so nothing is absent
		// — the typed lane computes these natively since 2026-10-29
		// (typed.WAgg); DuckDB is the independent oracle.
		Name:     "window_rolling_stats_bounded",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -preceding 1 -following 1 -stddev salary sd -variance salary v -median salary med -percentile salary 0.25 p25 -mode city mc -count-distinct status st -string-agg name "," names | {{.bin}} include name sd v med p25 mc st names`,
		Ordered:  false,
	},
	{
		// Rolling count-distinct, string-agg (frame order) and mode.
		Name:     "window_rolling_set_list_mode",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -count-distinct status st -string-agg name "," names -mode city mc | {{.bin}} include name st names mc`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "st": 1, "names": "Eve", "mc": "SF"},
			{"name": "Alice", "st": 1, "names": "Eve,Alice", "mc": "SF"},
			{"name": "Carol", "st": 1, "names": "Eve,Alice,Carol", "mc": "SF"},
			{"name": "Bob", "st": 1, "names": "Bob", "mc": "NYC"},
			{"name": "Frank", "st": 1, "names": "Bob,Frank", "mc": "NYC"},
			{"name": "David", "st": 1, "names": "David", "mc": "Chicago"},
			{"name": "Grace", "st": 2, "names": "David,Grace", "mc": "Chicago"},
		},
	},
	{
		// arg-max / arg-min over a two-row moving frame: the BY field is a
		// second read column (projection pruning must keep it).
		Name:     "window_rolling_arg_max_min",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order name -preceding 1 -arg-max name salary richer -arg-min name salary poorer | {{.bin}} include name richer poorer`,
		Ordered:  false,
	},
	// ---- window, DFC130 unit 3: RANGE frames by value and by time.
	{
		// Rows whose salary is within 10000 below this row's (peers included):
		// SQL's RANGE BETWEEN 10000 PRECEDING AND CURRENT ROW.
		Name:     "window_range_numeric",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -range-preceding 10000 -count n -sum salary s -string-agg name "," who | {{.bin}} include name n s who`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Eve", "n": 1, "s": 88000, "who": "Eve"},
			{"name": "Alice", "n": 2, "s": 183000, "who": "Eve,Alice"},
			{"name": "Carol", "n": 2, "s": 200000, "who": "Alice,Carol"},
			{"name": "Bob", "n": 1, "s": 65000, "who": "Bob"},
			{"name": "Frank", "n": 1, "s": 82000, "who": "Frank"},
			{"name": "David", "n": 1, "s": 72000, "who": "David"},
			{"name": "Grace", "n": 2, "s": 150000, "who": "David,Grace"},
		},
	},
	{
		// A duration bound over a DATE order column: the last 14 days per
		// row. DuckDB reads the CSV dates as DATE and takes RANGE BETWEEN
		// INTERVAL '1209600 seconds' PRECEDING; ssql parses the plain date.
		Name:     "window_range_time_14d",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} window -order date -range-preceding 14d -sum amount s -count n | {{.bin}} include id s n`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 1, "s": 100, "n": 1},
			{"id": 2, "s": 200, "n": 1},
			{"id": 3, "s": 500, "n": 2},
			{"id": 4, "s": 700, "n": 2},
			{"id": 5, "s": 500, "n": 1},
		},
	},
	{
		// Both bounds, on an epoch-seconds column read as a number.
		Name:     "window_range_epoch_both_bounds",
		Pipeline: `{{.bin}} from csv {{.data}}/epochs.csv | {{.bin}} window -order ts -range-preceding 20 -range-following 10 -sum v s -count n | {{.bin}} include id s n`,
		Ordered:  false,
	},
	{
		// RANGE 0 PRECEDING is the current row AND its peers (level 6 appears
		// twice); UNBOUNDED FOLLOWING counts everything at or above.
		Name:     "window_range_peers_unbounded",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -order level -range-preceding 0 -range-following unbounded -count peers_and_above | {{.bin}} include name level peers_and_above`,
		Ordered:  false,
		Golden: []map[string]any{
			{"name": "Bob", "level": 4, "peers_and_above": 7},
			{"name": "David", "level": 5, "peers_and_above": 6},
			{"name": "Eve", "level": 6, "peers_and_above": 5},
			{"name": "Grace", "level": 6, "peers_and_above": 5},
			{"name": "Alice", "level": 7, "peers_and_above": 3},
			{"name": "Frank", "level": 8, "peers_and_above": 2},
			{"name": "Carol", "level": 9, "peers_and_above": 1},
		},
	},
	{
		// A field named like an expr builtin (`date`) is the FIELD when used
		// bare in an expression, in every lane: exec's VM patches it to
		// $env["date"], the transpiled lanes always read it as a field, SQL
		// sees a column. Until v4.94.0 exec refused to compile it.
		Name:     "expr_field_named_like_builtin",
		Pipeline: `{{.bin}} from csv {{.data}}/dated.csv | {{.bin}} where -if-expr 'date >= "2026-02-01"' | {{.bin}} include id amount`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "amount": 300},
			{"id": 5, "amount": 500},
			{"id": 4, "amount": 400},
		},
	},
	{
		// `limit 0` is SQL's LIMIT 0: no records in every lane (it was
		// the pass-through dial until v4.92.0).
		Name:     "limit_zero_is_empty",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 15 | {{.bin}} limit 0`,
		Ordered:  false,
		Golden:   []map[string]any{},
	},
	{
		// +if negation was silently DROPPED by record and typed codegen
		// (the condition was applied UN-negated), while exec and the SQL
		// translator honoured it.
		Name:     "where_negated_if",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where +if city eq Oslo`,
		Ordered:  false,
	},
	{
		// +if-expr entries arrive as {"expression":…, "_negated":true} maps;
		// record codegen read them as plain strings and dropped the whole
		// condition (returning every row).
		Name:     "where_negated_expr",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where +if-expr 'pop > 15'`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "city": "Cairo", "pop": 10},
			{"id": 9, "city": "Lima", "pop": 7},
			{"id": 8, "city": "Lagos", "pop": 14},
			{"id": 4, "city": "Paris", "pop": 11},
			{"id": 6, "city": "Nairobi", "pop": 4},
			{"id": 10, "city": "Quito", "pop": 2},
			{"id": 12, "city": "Hanoi", "pop": 9},
		},
	},
	{
		// update codegen dropped +if negation the same way.
		Name:     "update_negated_if",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update +if pop gt 15 -set city Low`,
		Ordered:  false,
	},
	{
		// update record codegen only parsed -if-expr when a -if flag was ALSO
		// present — `update -if-expr … -set …` (the shipped help example
		// shape) generated an UNCONDITIONAL update.
		Name:     "update_if_expr_only",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -if-expr 'pop > 25' -set city Big`,
		Ordered:  false,
		// go-typed/go-parallel unskipped in Phase 1 of the expr transpiler:
		// the predicate now transpiles to native Go in typed mode.
	},
	{
		// generate ssql's optimiser: parseWhereArgs didn't recognise +if, so
		// any rule that REBUILT the where args dropped it. Here range
		// tightening (gt 5 + ge 8 → ge 8) triggers the rebuild and the
		// ssql-opt lane silently lost the +if — returning pop >= 8 instead of
		// pop >= 8 AND NOT(pop < 12). The +if must also stay OPAQUE to the
		// tightening itself (its bounds are inverted). Golden = pop >= 12.
		// (Distinct operators on purpose: duplicate field+op conditions hit a
		// separate record-codegen flag-naming bug, tracked in TODO.md.)
		Name:     "where_negated_survives_simplify",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 5 -if pop ge 8 +if pop lt 12`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20},
			{"id": 1, "city": "Oslo", "pop": 31},
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 2, "city": "Delhi", "pop": 29},
			{"id": 8, "city": "Lagos", "pop": 14},
			{"id": 11, "city": "Bogota", "pop": 25},
		},
	},
	{
		// Same optimiser class for +if-expr: predicate reorder (ne is cheaper
		// than gt, so the conditions swap) rebuilds the where args and the
		// unrecognised +if-expr token vanished from the optimised pipeline.
		Name:     "where_negated_expr_survives_reorder",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 8 -if city ne Oslo +if-expr 'pop > 12'`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "city": "Cairo", "pop": 10},
			{"id": 4, "city": "Paris", "pop": 11},
			{"id": 12, "city": "Hanoi", "pop": 9},
		},
	},
	{
		// Duplicate field+op conditions: record codegen derived flag var
		// names from field+op only, and collectParams' rename rewrote BOTH
		// identical references to the last name — `pop gt 5` silently became
		// `pop gt 8`. Invisible for ANDed same-direction bounds; the +if mix
		// makes it wrong (pop>8 && !(pop>8) = empty). Golden = 5 < pop <= 8.
		Name:     "where_dup_fieldop_negated",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 5 +if pop gt 8`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 9, "city": "Lima", "pop": 7},
		},
	},
	{
		// THREE duplicates of the same field+op: the sequential ReplaceAll
		// rename corrupted by prefix (*flagPopGt inside *flagPopGt2 →
		// *flagPopGt32, undeclared) — the generated record code didn't even
		// compile. Golden = 5 < pop <= 10.
		Name:     "where_dup_fieldop_three",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 2 -if pop gt 5 +if pop gt 10`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 3, "city": "Cairo", "pop": 10},
			{"id": 9, "city": "Lima", "pop": 7},
			{"id": 12, "city": "Hanoi", "pop": 9},
		},
	},
	{
		// Cross-fragment rename guard: the first where now emits pop-gt AND
		// pop-gt2 itself, so the second where's pop-gt must rename PAST the
		// taken suffix (pop-gt3) — a naive count-based rename would register
		// the same flag name twice and panic at flag.Parse. Golden = pop > 10.
		Name:     "where_dup_fieldop_two_stages",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if pop gt 2 -if pop gt 5 | {{.bin}} where -if pop gt 10`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20},
			{"id": 1, "city": "Oslo", "pop": 31},
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 2, "city": "Delhi", "pop": 29},
			{"id": 8, "city": "Lagos", "pop": 14},
			{"id": 4, "city": "Paris", "pop": 11},
			{"id": 11, "city": "Bogota", "pop": 25},
		},
	},
	{
		// -expr aggregation as a native MERGEABLE accumulator
		// (expr-transpiler Phase 3): avg desugars via the patcher normal
		// form to sum/len. Golden = 199/12. duckdb skipped: generate sql
		// rejects -expr loudly (v4.56.0 behaviour, by design).
		Name:     "groupby_expr_avg",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by -expr 'avg(pop)' ap`,
		Ordered:  false,
		Golden: []map[string]any{
			{"ap": 16.583333333333332},
		},
		Skip: map[string]string{
			"duckdb": "-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Arithmetic over aggregation terms: sum(pop*2)/count() — the
		// int/int division must be float64 in the OUTER expression too.
		// Golden = 398/12.
		Name:     "groupby_expr_arith",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by -expr 'sum(pop * 2) / count()' v`,
		Ordered:  false,
		Golden: []map[string]any{
			{"v": 33.166666666666664},
		},
		Skip: map[string]string{
			"duckdb": "-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Int-accumulator fidelity: sum of ints is an INT in the VM, so
		// `% 5` is integer modulo (199 % 5 = 4). A blanket float64
		// accumulator would refuse % and silently fall back — this case
		// keeps the native path honest about integer semantics.
		Name:     "groupby_expr_int_mod",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by -expr 'sum(pop) % 5' m`,
		Ordered:  false,
		Golden: []map[string]any{
			{"m": 4},
		},
		Skip: map[string]string{
			"duckdb": "-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Grouped + mixed with a built-in aggregation in one aggregator;
		// exercises the Merge path in the go-parallel lane.
		Name:     "groupby_expr_grouped",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by city -count c -expr 'sum(pop * pop)' sq`,
		Ordered:  false,
		Skip: map[string]string{
			"duckdb": "-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// -stream-expr as a typed accumulator (expr-transpiler Phase 2):
		// single group over all rows, classic avg fold. Golden =
		// sum(pop)/12 = 199/12. duckdb skipped: generate sql rejects
		// -stream-expr loudly (v4.56.0 behaviour, by design).
		Name:     "groupby_stream_avg",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by -stream-expr '{s:0, n:0}' '{s:s+pop, n:n+1}' 's/n' avg_pop`,
		Ordered:  false,
		Golden: []map[string]any{
			{"avg_pop": 16.583333333333332},
		},
		Skip: map[string]string{
			"duckdb": "the fold's row order is the input order, which SQL cannot see without a sort first (DFC156)",
		},
	},
	{
		// Widening fixpoint: init declares s as int, every adds pop/2
		// (float division!) — the state must widen to float64 and the
		// division must NOT become Go integer division. Golden = 199/2.
		Name:     "groupby_stream_widening",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by -stream-expr '{s:0}' '{s: s + pop/2}' 's' half_sum`,
		Ordered:  false,
		Golden: []map[string]any{
			{"half_sum": 99.5},
		},
		Skip: map[string]string{
			"duckdb": "the fold's row order is the input order, which SQL cannot see without a sort first (DFC156)",
		},
	},
	{
		// An int fold stays int64 in every lane — exact to 2^63 — and the
		// header says int, so the value survives the pipe boundary; the
		// result is read as a string because the harness (and JSON)
		// would round it to float64. Until v4.121.2 every numeric result
		// was coerced to float64: fib(92) came out as 7540113804746346000
		// (Ross's Fibonacci fold, 2026-10-21).
		Name:     "groupby_stream_int_exact",
		Pipeline: `{{.bin}} from range 91 | {{.bin}} group-by -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib | {{.bin}} update -set-expr s 'string(fib)' | {{.bin}} include s`,
		Ordered:  false,
		Golden:   []map[string]any{{"s": "7540113804746346429"}},
		Skip:     equivFoldDuckDBOnly(), // a range source orders the fold; DuckDB runs it as a recursive CTE (DFC156)
	},
	{
		// window -stream-expr over the default frame is a RUNNING fold: the
		// state carries from row to row, so a recurrence is one window
		// stage — Fibonacci per row, where group-by needed a list and
		// explode (Ross, 2026-10-21). Every lane folds the same way; the
		// Golden is the sequence itself, int64 in every lane.
		Name:     "window_stream_expr_running",
		Pipeline: `{{.bin}} from range 8 | {{.bin}} window -order n -stream-expr '{a:0, b:1}' '{a:b, b:a+b}' 'b' fib -stream-expr '{s:0}' '{s: s + n}' 's' run | {{.bin}} include n fib run`,
		Ordered:  true,
		Golden: []map[string]any{
			{"n": 1, "fib": 1, "run": 1}, {"n": 2, "fib": 2, "run": 3}, {"n": 3, "fib": 3, "run": 6}, {"n": 4, "fib": 5, "run": 10},
			{"n": 5, "fib": 8, "run": 15}, {"n": 6, "fib": 13, "run": 21}, {"n": 7, "fib": 21, "run": 28}, {"n": 8, "fib": 34, "run": 36},
		},
		Skip: equivFoldDuckDBOnly(), // two folds in one clause share one recursive CTE (DFC156)
	},
	{
		// DFC156: on a `from range` source the window's arrival order is the
		// range column, so a lag or a running sum needs no -order in SQL
		// either (every other source without -order refuses).
		Name:     "window_lag_on_range",
		Pipeline: `{{.bin}} from range 4 | {{.bin}} window -lag-default n 1 0 prev -sum n run | {{.bin}} include n prev run`,
		Ordered:  true,
		Golden:   []map[string]any{{"n": 1, "prev": 0, "run": 1}, {"n": 2, "prev": 1, "run": 3}, {"n": 3, "prev": 2, "run": 6}, {"n": 4, "prev": 3, "run": 10}},
	},
	{
		// DFC156: a partitioned window fold is a per-partition recursive
		// CTE in DuckDB, ordered by -order; its running sum equals -sum's.
		Name:     "window_fold_partitioned",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -stream-expr '{s:0}' '{s: s + salary}' 's' run -sum salary wsum | {{.bin}} update -set-expr same 'run == wsum' | {{.bin}} include name run same`,
		Skip:     equivFoldDuckDBOnly(),
	},
	{
		// DFC156: group-by's fold reads the group's rows in input order,
		// which SQL sees as an earlier sort's ORDER BY; the registry
		// aggregates ride beside the fold.
		Name:     "groupby_fold_sorted",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort name | {{.bin}} group-by dept -count c -stream-expr '{s:0, n:0}' '{s: s + salary, n: n + 1}' 's / n' avg -stream-expr '{last:""}' '{last: name}' 'last' lastname | {{.bin}} sort dept`,
		Ordered:  true,
		Skip:     equivFoldDuckDBOnly(),
	},
	{
		// A fold over a PARTITIONED, BOUNDED frame restarts at the frame's
		// first row — and its sum must equal the built-in windowed -sum
		// over the same frame, an oracle inside the pipeline: `same` is
		// true on every row or the lane is wrong. The float fold (s/n)
		// equals -avg the same way; the `-presorted` streaming path is
		// the next case.
		Name:     "window_stream_expr_frame_matches_sum",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} window -partition dept -order salary -preceding 1 -stream-expr '{s:0, n:0}' '{s: s + salary, n: n + 1}' 's' fsum -stream-expr '{s:0, n:0}' '{s: s + salary, n: n + 1}' 's / n' favg -sum salary wsum -avg salary wavg | {{.bin}} update -set-expr same 'fsum == wsum && favg == wavg' | {{.bin}} include name fsum favg same`,
		Ordered:  false,
		Skip: map[string]string{
			"duckdb": "a fold over a bounded frame restarts per row, not a recurrence: no SQL translation (DFC156 §1)",
		},
	},
	{
		// The streaming path (-presorted): a running fold and a sliding
		// one (a ring of the frame, re-folded) give the materialised
		// path's values; the partition boundary resets the state.
		Name:     "window_stream_expr_presorted",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} sort dept salary | {{.bin}} window -presorted -partition dept -order salary -stream-expr '{k:0}' '{k: k + 1}' 'k' pos -preceding 1 -stream-expr '{s:0}' '{s: s + salary}' 's' two | {{.bin}} include name pos two`,
		Ordered:  true,
		Skip: map[string]string{
			"duckdb": "a fold over a bounded frame restarts per row, not a recurrence: no SQL translation (DFC156 §1)",
		},
	},
	{
		// The same for -expr: an int sum is int64 (2^53 + 3, exact).
		Name:     "groupby_expr_int_exact",
		Pipeline: `{{.bin}} from range 2 -start 4503599627370497 | {{.bin}} group-by -expr 'sum(n)' s | {{.bin}} update -set-expr t 'string(s)' | {{.bin}} include t`,
		Ordered:  false,
		Golden:   []map[string]any{{"t": "9007199254740995"}},
		Skip: map[string]string{
			"duckdb": "-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// SIMULTANEITY gate: every's object is computed from the OLD state
		// then replaces it — {a: b, b: a} must SWAP each row. Sequential
		// assignment (a=b then b=a-already-overwritten) converges to (1,1)
		// and returns 1; the correct fold alternates and returns 0 after 12
		// rows. The golden catches unanimous-but-wrong.
		Name:     "groupby_stream_swap",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by -stream-expr '{a:0, b:1}' '{a: b, b: a}' 'a' flip`,
		Ordered:  false,
		Golden: []map[string]any{
			{"flip": 0},
		},
		Skip: map[string]string{
			"duckdb": "-stream-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Per-group state reset + mixing a built-in aggregation with a
		// stream fold in one aggregator struct.
		Name:     "groupby_stream_grouped",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} group-by city -count c -stream-expr '{s:0, n:0}' '{s:s+pop, n:n+1}' 's/n' v`,
		Ordered:  false,
		Skip: map[string]string{
			"duckdb": "-stream-expr has no SQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Tier V (expr-transpiler Phase 1.5): sha256 is outside exprToGo's
		// native subset, so typed lanes evaluate it with the VM against a
		// generated static env — WITHOUT ejecting the stage to record mode.
		// Golden = cities whose sha256 hex digest sorts above "8"
		// (precomputed; sha256 is deterministic).
		Name:     "where_expr_tier_v",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if-expr 'sha256(city) > "8"'`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20},
			{"id": 9, "city": "Lima", "pop": 7},
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 8, "city": "Lagos", "pop": 14},
			{"id": 10, "city": "Quito", "pop": 2},
		},
		Skip: map[string]string{
			"duckdb": "sha256 has no exprToSQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Tier V -set-expr on an EXISTING string column: VM eval + runtime
		// MustCoerceString typing, still inside the typed StreamSelect.
		Name:     "update_set_expr_tier_v",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -if pop gt 25 -set-expr city 'upper(sha256(city))'`,
		Ordered:  false,
		Skip: map[string]string{
			"duckdb": "sha256 has no exprToSQL translation (generate sql fails loudly by design)",
		},
	},
	{
		// Expression canonicalization (convergence Phase C): the ssql-opt
		// lane rewrites this -if-expr into structured -if conditions and
		// then range-tightens them (`pop > 9 && pop > 5` → `-if pop gt 9`)
		// — the optimized pipeline must still agree with every other lane.
		// The binding term sits ON a fixture boundary (Hanoi pop=9) so a
		// wrong operator mapping (gt↔ge) actually diverges; the negated
		// single-term (+if-expr → +if) canonicalizes too. Golden = pop > 9
		// AND NOT city == "Oslo".
		Name:     "where_expr_canonicalized",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if-expr 'pop > 9 && pop > 5' +if-expr 'city == "Oslo"'`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20},
			{"id": 3, "city": "Cairo", "pop": 10},
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 2, "city": "Delhi", "pop": 29},
			{"id": 8, "city": "Lagos", "pop": 14},
			{"id": 4, "city": "Paris", "pop": 11},
			{"id": 11, "city": "Bogota", "pop": 25},
		},
	},
	{
		// -if-expr exercises the expr→SQL translation: `&&` and "double
		// quotes" mean something different in SQL, so verbatim passthrough
		// (the pre-v4.56 behaviour) is a DuckDB parse/binder error.
		Name:     "where_expr",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} where -if-expr 'pop > 15 && city != "Oslo"'`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20},
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 2, "city": "Delhi", "pop": 29},
			{"id": 11, "city": "Bogota", "pop": 25},
		},
	},
	{
		// -set-expr was silently DROPPED by the SQL translator before v4.56
		// (the update emitted no REPLACE), so DuckDB returned unmodified rows.
		Name:     "update_set_expr",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -if pop gt 25 -set-expr city 'upper(city)'`,
		Ordered:  false,
		// go-typed/go-parallel unskipped in Phase 1 of the expr transpiler:
		// -set-expr now transpiles to a native typed assignment.
	},
	{
		// The transpiler's headline semantic in a full pipeline: expr-lang
		// division is ALWAYS float64 (pop/2 of 31 is 15.5, not 15), and the
		// NEW field's type comes from the expression's inferred type. Runs
		// native in typed/parallel lanes as of Phase 1.
		Name:     "update_set_expr_division",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -set-expr half 'pop / 2'`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 7, "city": "Mumbai", "pop": 20, "half": 10},
			{"id": 3, "city": "Cairo", "pop": 10, "half": 5},
			{"id": 9, "city": "Lima", "pop": 7, "half": 3.5},
			{"id": 1, "city": "Oslo", "pop": 31, "half": 15.5},
			{"id": 5, "city": "Tokyo", "pop": 37, "half": 18.5},
			{"id": 2, "city": "Delhi", "pop": 29, "half": 14.5},
			{"id": 8, "city": "Lagos", "pop": 14, "half": 7},
			{"id": 4, "city": "Paris", "pop": 11, "half": 5.5},
			{"id": 6, "city": "Nairobi", "pop": 4, "half": 2},
			{"id": 10, "city": "Quito", "pop": 2, "half": 1},
			{"id": 12, "city": "Hanoi", "pop": 9, "half": 4.5},
			{"id": 11, "city": "Bogota", "pop": 25, "half": 12.5},
		},
	},
	{
		// Ternary with same-type branches transpiles natively; exercises the
		// generated func(){}() closure through every lane.
		Name:     "update_set_expr_ternary",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -set-expr size 'pop > 15 ? "big" : "small"'`,
		Ordered:  false,
	},
	{
		// The discriminating case: top by a STRING field on shuffled data,
		// with a golden oracle. This is the exact bug shape that slipped
		// through the substring corpus.
		Name:     "top_string_desc",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} top 3 -field city`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 10, "city": "Quito", "pop": 2},
			{"id": 4, "city": "Paris", "pop": 11},
		},
	},
	{
		Name:     "top_string_asc",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} top 3 -field city -asc`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 11, "city": "Bogota", "pop": 25},
			{"id": 3, "city": "Cairo", "pop": 10},
			{"id": 2, "city": "Delhi", "pop": 29},
		},
	},
	{
		Name:     "top_numeric",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} top 3 -field pop`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 1, "city": "Oslo", "pop": 31},
			{"id": 2, "city": "Delhi", "pop": 29},
		},
	},
	{
		Name:     "sort_string",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort city`,
		Ordered:  true,
	},
	{
		Name:     "group_by",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} group-by dept -count cnt -sum salary total`,
		Ordered:  false, // group emission order differs across modes
	},
	{
		// A stage arriving "out of SQL clause order": limit BEFORE group-by.
		// The pre-v4.56 assembler flattened everything into one SELECT, so
		// the SQL grouped ALL rows and limited the GROUPS — a silently
		// different pipeline. The sort makes "first 5" deterministic in
		// every lane.
		Name:     "limit_then_group",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} sort city | {{.bin}} limit 5 | {{.bin}} group-by city -count cnt`,
		Ordered:  false,
		Golden: []map[string]any{
			{"city": "Bogota", "cnt": 1},
			{"city": "Cairo", "cnt": 1},
			{"city": "Delhi", "cnt": 1},
			{"city": "Hanoi", "cnt": 1},
			{"city": "Lagos", "cnt": 1},
		},
	},
	{
		// Unconditional -set emitted `CASE ELSE 3 END` (no WHEN — a SQL
		// syntax error), and update-then-group needs a subquery wrap.
		Name:     "update_unconditional_then_group",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -set pop 3 | {{.bin}} group-by pop -count cnt`,
		Ordered:  false,
		Golden: []map[string]any{
			{"pop": 3, "cnt": 12},
		},
	},
	{
		// Self-union without -all must dedup back to the original rows.
		// Broken before v4.56: the exec dedup key was fmt.Sprintf("%v", r),
		// which embeds the schema POINTER — records from different sources
		// never matched, so `union` returned everything (24 rows, not 12).
		Name:     "union_dedup",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} union -file <({{.bin}} from csv {{.data}}/shuffled.csv)`,
		Ordered:  false,
	},
	{
		// update -set on a NEW column: exec creates the field; SQL needs
		// `SELECT *, 3 AS x` (REPLACE would be a binder error). Decided via
		// header-seeded column tracking in the assembler.
		Name:     "update_new_column",
		Pipeline: `{{.bin}} from csv {{.data}}/shuffled.csv | {{.bin}} update -set x 3 | {{.bin}} where -if pop gt 25`,
		Ordered:  false,
		Golden: []map[string]any{
			{"id": 5, "city": "Tokyo", "pop": 37, "x": 3},
			{"id": 1, "city": "Oslo", "pop": 31, "x": 3},
			{"id": 2, "city": "Delhi", "pop": 29, "x": 3},
		},
	},
	{
		// distinct rendered as a fake select column (`SELECT DISTINCT, col`
		// / bare `SELECT DISTINCT`) before v4.56.
		Name:     "include_distinct",
		Pipeline: `{{.bin}} from csv {{.data}}/employees.csv | {{.bin}} include dept | {{.bin}} distinct`,
		Ordered:  false,
		Golden: []map[string]any{
			{"dept": "Engineering"},
			{"dept": "Marketing"},
			{"dept": "Sales"},
		},
	},
	// URL sources (2026-10-16): the fixture served over HTTP must read the
	// same in every lane. The generated programs opened the URL with
	// os.Open until then ("no such file or directory" in the record AND
	// typed lanes; the typed schema sampler failed one step earlier), so
	// `from URL` was an exec-only feature that looked tested — the HTTP
	// tests covered exec alone. One case per reader family: CSV in the
	// parallel typed form (where keeps the Stream, so typed.ReadCSVParallel
	// takes the URL), the bare extension-inferred form, TSV (ReadDelim),
	// JSONL, a JSON array file and Parquet (range reads over HTTP). The
	// postgres lane copies a local file into a table, so it has no URL
	// form; datafusion reads the URL itself.
	{
		Name:     "url_csv_where",
		Pipeline: `{{.bin}} from csv {{.url}}/shuffled.csv | {{.bin}} where -if pop gt 10 | {{.bin}} sort id`,
		Ordered:  true,
		Golden: []map[string]any{
			{"id": 1, "city": "Oslo", "pop": 31}, {"id": 2, "city": "Delhi", "pop": 29},
			{"id": 4, "city": "Paris", "pop": 11}, {"id": 5, "city": "Tokyo", "pop": 37},
			{"id": 7, "city": "Mumbai", "pop": 20}, {"id": 8, "city": "Lagos", "pop": 14},
			{"id": 11, "city": "Bogota", "pop": 25},
		},
		Skip: map[string]string{"postgres": "the Postgres prologue copies a local file into a table; a URL has no copy form"},
	},
	{
		Name:     "url_bare_csv_groupby",
		Pipeline: `{{.bin}} from {{.url}}/shuffled.csv | {{.bin}} where -if id le 6 | {{.bin}} group-by -sum pop total | {{.bin}} sort total`,
		Ordered:  true,
		Golden:   []map[string]any{{"total": 122}},
		Skip:     map[string]string{"postgres": "the Postgres prologue copies a local file into a table; a URL has no copy form"},
	},
	{
		Name:     "url_tsv_top",
		Pipeline: `{{.bin}} from tsv {{.url}}/employees.tsv | {{.bin}} top 2 -field salary | {{.bin}} include name salary`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "Carol", "salary": 105000}, {"name": "Alice", "salary": 95000}},
		Skip:     map[string]string{"postgres": "the Postgres prologue copies a local file into a table; a URL has no copy form"},
	},
	{
		Name:     "url_jsonl_where",
		Pipeline: `{{.bin}} from jsonl {{.url}}/employees.jsonl | {{.bin}} where -if dept eq Sales | {{.bin}} include name age | {{.bin}} sort age`,
		Ordered:  true,
		Golden:   []map[string]any{{"name": "Bob", "age": 28}, {"name": "Frank", "age": 45}},
		Skip:     map[string]string{"postgres": "the Postgres prologue copies a local file into a table; a URL has no copy form"},
	},
	{
		Name:             "url_json_array_passthrough",
		Pipeline:         `{{.bin}} from json {{.url}}/nested_array.json | {{.bin}} sort id`,
		Ordered:          true,
		ColumnsUnordered: true,
		Skip: map[string]string{
			"datafusion": "DataFusion refuses a JSON array file",
			"postgres":   "the Postgres prologue copies CSV text; nested values have no copy form (DFC144 L0)",
		},
	},
	{
		Name:     "url_parquet_where",
		Pipeline: `{{.bin}} from parquet {{.url}}/pq/b.parquet | {{.bin}} where -if amount gt 10 | {{.bin}} include id name | {{.bin}} sort id`,
		Ordered:  true,
		Golden:   []map[string]any{{"id": 5, "name": "bob"}, {"id": 9, "name": "eve"}},
		Skip:     map[string]string{"postgres": "the Postgres prologue copies a local file into a table; a URL has no copy form"},
	},
}

// equivLibrarySource returns the delimited file a pipeline's `from`
// stage reads and the library reader form that matches it (FromCSV /
// FromTSV), or "" when the source is anything else: another format, a
// source with flags (sampling, type overrides), stdin.
func equivLibrarySource(pipeline string) (fixture, reader string) {
	tokens := strings.Fields(pipeline)
	for i := 1; i+1 < len(tokens); i++ {
		if tokens[i] != "from" {
			continue
		}
		path, format := tokens[i+1], ""
		next := i + 2
		if path == "csv" || path == "tsv" {
			format = path
			if next >= len(tokens) {
				return "", ""
			}
			path = tokens[next]
			next++
		}
		if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
			return "", "" // the driver opens the fixture itself; a URL is the program's job, not the library's
		}
		if next < len(tokens) && tokens[next] != "|" {
			return "", "" // a source flag: no reader form
		}
		switch {
		case format == "csv" || (format == "" && strings.HasSuffix(path, ".csv")):
			return path, "FromCSV"
		case format == "tsv" || (format == "" && strings.HasSuffix(path, ".tsv")):
			return path, "FromTSV"
		}
		return "", ""
	}
	return "", ""
}

// TestSQLSnapshot pins the SQL the assembler renders for every equivalence
// case in every dialect, so a refactor of the assembler's internals (DFC157
// phase 2: the layer tree kept beside the rendered text) can prove it
// changed no byte of output. Opt-in: SSQL_SQL_SNAPSHOT=write DIR records
// one file per case and dialect (a refusal records its message);
// SSQL_SQL_SNAPSHOT=check DIR compares and names every difference. The
// fixture server's URL varies per run and is folded back to {{.url}}.
func TestSQLSnapshot(t *testing.T) {
	spec := os.Getenv("SSQL_SQL_SNAPSHOT")
	if spec == "" {
		t.Skip("set SSQL_SQL_SNAPSHOT='write DIR' or 'check DIR'")
	}
	mode, dir, ok := strings.Cut(spec, " ")
	if !ok || (mode != "write" && mode != "check") {
		t.Fatalf("SSQL_SQL_SNAPSHOT=%q: want 'write DIR' or 'check DIR'", spec)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := corpusBin(t)
	data := corpusData(t)
	srv := httptest.NewServer(http.FileServer(http.Dir(data)))
	t.Cleanup(srv.Close)
	repl := strings.NewReplacer("{{.bin}}", bin, "{{.data}}", data, "{{.url}}", srv.URL)
	unrepl := strings.NewReplacer(srv.URL, "{{.url}}", data, "{{.data}}", bin, "{{.bin}}")
	for _, c := range equivCases {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			var env []string
			for _, e := range c.Env {
				env = append(env, repl.Replace(e))
			}
			pipeline := repl.Replace(c.Pipeline)
			for _, dialect := range []string{"duckdb", "datafusion", "postgres"} {
				cmd := exec.Command("bash", "-c", "export SSQL_MODE=record && "+pipeline+" | "+bin+" to jsonl | "+bin+" generate sql -dialect "+dialect)
				cmd.Env = append(os.Environ(), env...)
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				text := stdout.String()
				if err := cmd.Run(); err != nil {
					text = "REFUSED: " + strings.TrimSpace(stderr.String()) + "\n"
				} else {
					text = stdout.String()
				}
				text = unrepl.Replace(text)
				path := filepath.Join(dir, c.Name+"."+dialect+".sql")
				if mode == "write" {
					if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Errorf("%s: no snapshot (%v)", dialect, err)
					continue
				}
				if string(want) != text {
					t.Errorf("%s: rendered SQL differs from the snapshot\n--- want\n%s\n--- got\n%s", dialect, want, text)
				}
			}
		})
	}
}

// TestEquivColumnOrderWidestRow: rows that each lack a different column,
// in an order that misleads the positional rule, take the order of the
// row that has every column.
func TestEquivColumnOrderWidestRow(t *testing.T) {
	raw := `{"link":"l4","a_name":"one"}
{"link":"l5","z_name":"one"}
{"link":"l3","a_name":"two","z_name":"one"}
`
	got, _ := equivColumnOrder(raw)
	if want := []string{"link", "a_name", "z_name"}; !slices.Equal(got, want) {
		t.Fatalf("equivColumnOrder = %v, want %v", got, want)
	}
}
