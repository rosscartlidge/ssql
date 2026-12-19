package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// assembleDialect runs a synthetic fragment stream through the assembler
// for one dialect (assembleFromCommands is the DuckDB form).
func assembleDialect(t *testing.T, d sqlDialect, cmds ...string) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, c := range cmds {
		if err := enc.Encode(lib.CodeFragment{Type: "stmt", Command: c}); err != nil {
			t.Fatal(err)
		}
	}
	return assembleSQLDialect(&buf, d)
}

func mustDialect(t *testing.T, d sqlDialect, cmds ...string) string {
	t.Helper()
	sql, err := assembleDialect(t, d, cmds...)
	if err != nil {
		t.Fatalf("%s: %v\n  %v", d, err, cmds)
	}
	return sql
}

func wantAll(t *testing.T, sql string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(sql, w) {
			t.Errorf("missing %q in:\n%s", w, sql)
		}
	}
}

func wantNone(t *testing.T, sql string, nots ...string) {
	t.Helper()
	for _, n := range nots {
		if strings.Contains(sql, n) {
			t.Errorf("unexpected %q in:\n%s", n, sql)
		}
	}
}

// dialectFixture writes a small CSV so the translator knows the source's
// columns (Postgres needs them for every `SELECT *` rewrite) and returns
// its path.
func dialectFixture(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "Emp-Data.csv")
	csv := "Name,age,score,flag,note,hire_date\nAlice,30,1.5,true,,2020-01-05\nBob,25,2,false,x,2021-03-02\nCarol,,3.25,true,y,2019-07-09\n"
	if err := os.WriteFile(p, []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseSQLDialect(t *testing.T) {
	for in, want := range map[string]sqlDialect{"": dialectDuckDB, "duckdb": dialectDuckDB, "Postgres": dialectPostgres,
		"postgresql": dialectPostgres, "pg": dialectPostgres, "datafusion": dialectDataFusion, "df": dialectDataFusion} {
		got, err := parseSQLDialect(in)
		if err != nil || got != want {
			t.Errorf("parseSQLDialect(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := parseSQLDialect("sqlite"); err == nil || !strings.Contains(err.Error(), "duckdb, postgres, datafusion") {
		t.Errorf("unknown dialect must name the choices, got %v", err)
	}
}

func TestPGTableName(t *testing.T) {
	for in, want := range map[string]string{
		"employees.csv": `"employees"`, "data/My-File.CSV": `"my_file"`, "2024.csv": `"t_2024"`,
		"/abs/path/a b.c.tsv": `"a_b_c"`, "___.csv": `"t_"`,
	} {
		if got := pgTableName(in); got != want {
			t.Errorf("pgTableName(%q) = %s, want %s", in, got, want)
		}
	}
}

// The Postgres prologue types columns from a sample the way ssql's reader
// does: ints, floats (int+float mix), booleans, text, and an all-empty
// column is TEXT; header names are quoted verbatim (case kept).
func TestPGInferColumns(t *testing.T) {
	cols, types := pgInferColumns(dialectFixture(t), ',')
	wantCols := []string{"Name", "age", "score", "flag", "note", "hire_date"}
	wantTypes := []string{"TEXT", "BIGINT", "DOUBLE PRECISION", "BOOLEAN", "TEXT", "DATE"}
	if strings.Join(cols, ",") != strings.Join(wantCols, ",") || strings.Join(types, ",") != strings.Join(wantTypes, ",") {
		t.Errorf("got %v %v\nwant %v %v", cols, types, wantCols, wantTypes)
	}
	if c, ty := pgInferColumns("/nonexistent/x.csv", ','); c != nil || ty != nil {
		t.Errorf("unreadable file must yield nil, got %v %v", c, ty)
	}
}

// The default dialect renders exactly what it did before -dialect existed.
func TestDialectDuckDBUnchanged(t *testing.T) {
	sql := assembleFromCommands(t,
		"ssql from csv data.csv -sample 5",
		"ssql where -if name regex ^A",
		"ssql sort salary",
		"ssql group-by dept -median salary med -first name f -collect level lv -arg-max name salary top -mode level m -string-agg name , names",
		"ssql exclude m",
	)
	wantAll(t, sql, "(dialect: duckdb)", "FROM read_csv('data.csv', header=true, quote='\"', escape='\"', delim=',', auto_type_candidates=['BIGINT', 'DOUBLE', 'BOOLEAN', 'VARCHAR']) USING SAMPLE 5 ROWS (reservoir)", "regexp_matches(name, '^A')",
		"median(salary)", "first(name ORDER BY salary ASC NULLS FIRST) FILTER (WHERE name IS NOT NULL)", "LIST(level ORDER BY salary ASC NULLS FIRST)", "arg_max(name, salary)", "mode(level)", "string_agg(name, ',' ORDER BY salary ASC NULLS FIRST)", "* EXCLUDE (m)")
	wantNone(t, sql, `"dept"`, "AS __q", "\\copy")
}

func TestDialectPostgres(t *testing.T) {
	file := dialectFixture(t)

	t.Run("source_prologue_and_spellings", func(t *testing.T) {
		sql := mustDialect(t, dialectPostgres,
			"ssql from csv "+file,
			"ssql where -if Name regex ^A",
			"ssql sort age",
			"ssql group-by flag -median score med -percentile score 0.9 p90 -first Name f -last Name l -any Name a -collect age ages -arg-max Name score top -arg-min Name score bottom -mode note m -string-agg age , agelist",
		)
		wantAll(t, sql,
			"(dialect: postgres)",
			`--   CREATE TABLE IF NOT EXISTS "emp_data" ("Name" TEXT, "age" BIGINT, "score" DOUBLE PRECISION, "flag" BOOLEAN, "note" TEXT, "hire_date" DATE);`,
			`--   \copy "emp_data" FROM '`+file+`' CSV HEADER`,
			`FROM "emp_data"`,
			`(COALESCE("Name", '') ~ '^A')`,
			`percentile_cont(0.5) WITHIN GROUP (ORDER BY "score") AS "med"`,
			`percentile_cont(0.9) WITHIN GROUP (ORDER BY "score") AS "p90"`,
			`(array_agg("Name" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "Name" IS NOT NULL))[1] AS "f"`,
			`(array_agg("Name" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "Name" IS NOT NULL))[cardinality(array_agg("Name" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "Name" IS NOT NULL))] AS "l"`,
			`any_value("Name") AS "a"`,
			`COALESCE(array_agg("age" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "age" IS NOT NULL), '{}') AS "ages"`,
			`(array_agg("Name" ORDER BY "score" DESC NULLS LAST) FILTER (WHERE "score" IS NOT NULL))[1] AS "top"`,
			`(array_agg("Name" ORDER BY "score" ASC NULLS LAST) FILTER (WHERE "score" IS NOT NULL))[1] AS "bottom"`,
			`mode() WITHIN GROUP (ORDER BY "note") AS "m"`,
			`string_agg(CAST("age" AS TEXT), ',' ORDER BY "age" ASC NULLS FIRST) AS "agelist"`,
			`GROUP BY "flag"`,
		)
		wantNone(t, sql, "regexp_matches", "LIST(", "quantile_cont", "arg_max", "median(")
	})

	t.Run("star_rewrites_become_column_lists", func(t *testing.T) {
		sql := mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql exclude note hire_date")
		wantAll(t, sql, `SELECT "Name", "age", "score", "flag"`)
		wantNone(t, sql, "EXCLUDE")

		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql rename -as Name who")
		wantAll(t, sql, `SELECT "Name" AS "who", "age", "score", "flag", "note", "hire_date"`)
		wantNone(t, sql, "RENAME")

		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql cast -type age float -type Name string")
		wantAll(t, sql, `SELECT CAST("Name" AS TEXT) AS "Name", CAST("age" AS DOUBLE PRECISION) AS "age", "score"`)
		wantNone(t, sql, "REPLACE", "VARCHAR", "AS DOUBLE)")

		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql update -if age gt 26 -set flag false")
		wantAll(t, sql, `CASE WHEN "age" > 26 THEN FALSE ELSE "flag" END AS "flag", "note"`)
		wantNone(t, sql, "REPLACE")

		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql fill -default note none")
		wantAll(t, sql, `COALESCE("note", 'none') AS "note", "hire_date"`)
	})

	t.Run("subqueries_are_aliased", func(t *testing.T) {
		sql := mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql sort age", "ssql limit 2", "ssql group-by flag -count n")
		wantAll(t, sql, ") AS __q")
		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql group-by flag age -count n -cube")
		wantAll(t, sql, ") AS __q", `(__d."flag" IS NOT DISTINCT FROM __s1."flag")`)
		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql unpivot -id Name -value age -value score")
		wantAll(t, sql, `SELECT "Name" AS "Name", 'age' AS "name", "age" AS "value" FROM "emp_data" WHERE "age" IS NOT NULL`, "UNION ALL", `'score' AS "name", "score" AS "value"`, ") AS __q")
		wantNone(t, sql, "UNPIVOT")
	})

	t.Run("sampling", func(t *testing.T) {
		sql := mustDialect(t, dialectPostgres, "ssql from csv "+file+" -sample 2")
		wantAll(t, sql, `(SELECT * FROM "emp_data" ORDER BY random() LIMIT 2) AS __q`)
		sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, "ssql sample -percent 10")
		wantAll(t, sql, `WHERE random() < 10 / 100.0) AS __q`)
		wantNone(t, sql, "USING SAMPLE")
	})

	t.Run("multi_file_union", func(t *testing.T) {
		other := filepath.Join(filepath.Dir(file), "more.csv")
		os.WriteFile(other, []byte("Name,age,score,flag,note,hire_date\nDan,41,0.5,false,,2018-01-01\n"), 0o644)
		sql := mustDialect(t, dialectPostgres, "ssql from csv "+file+" "+other)
		wantAll(t, sql, `(SELECT * FROM "emp_data" UNION ALL SELECT * FROM "more") AS __q`, `\copy "more" FROM`)
	})

	t.Run("expression_predicates", func(t *testing.T) {
		sql := mustDialect(t, dialectPostgres, "ssql from csv "+file, `ssql where -if-expr 'Name contains "li" && Name endsWith "e" && Name matches "^A"'`)
		wantAll(t, sql, `(strpos("Name", 'li') > 0)`, `(right("Name", length('e')) = 'e')`, `("Name" ~ '^A')`)
	})

	t.Run("refusals", func(t *testing.T) {
		for _, tc := range []struct {
			cmds []string
			want string
		}{
			{[]string{"ssql from parquet x.parquet"}, "has no postgres translation"},
			{[]string{"ssql from lines x.txt"}, "from lines has no postgres translation"},
			{[]string{"ssql from csv " + file + " -last 2"}, "from -last has no postgres translation"},
			{[]string{"ssql from csv " + file, "ssql window -order age -median score m"}, "window -median has no postgres translation"},
			{[]string{"ssql from csv " + file, "ssql window -order age -count-distinct note m"}, "window -count-distinct has no postgres translation"},
			{[]string{"ssql from csv " + file, "ssql sort age", "ssql fill -down note"}, "fill -down has no postgres translation"},
			{[]string{"ssql from csv " + file, "ssql describe"}, "describe has no postgres translation"},
			{[]string{"ssql from csv " + file, "ssql extract -field Name -re '(?P<x>.)' -skip"}, "extract has no postgres translation"},
			{[]string{"ssql from csv /nonexistent/gone.csv", "ssql exclude a"}, "exclude has no postgres translation"},
		} {
			_, err := assembleDialect(t, dialectPostgres, tc.cmds...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%v: want error containing %q, got %v", tc.cmds, tc.want, err)
			}
		}
	})
}

func TestDialectDataFusion(t *testing.T) {
	file := dialectFixture(t)
	sql := mustDialect(t, dialectDataFusion,
		"ssql from csv "+file,
		"ssql where -if Name regex ^A",
		"ssql sort age",
		"ssql group-by flag -median score med -percentile score 0.9 p90 -first Name f -last Name l -any Name a -collect age ages -arg-max Name score top -string-agg age , agelist",
		"ssql exclude f",
	)
	wantAll(t, sql,
		"(dialect: datafusion)",
		"FROM '"+file+"'",
		`regexp_like(COALESCE("Name", ''), '^A')`,
		`median("score") AS "med"`,
		`percentile_cont(0.9) WITHIN GROUP (ORDER BY "score") AS "p90"`,
		`first_value("Name" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "Name" IS NOT NULL) AS "f"`, `last_value("Name" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "Name" IS NOT NULL) AS "l"`, `first_value("Name") FILTER (WHERE "Name" IS NOT NULL) AS "a"`,
		`COALESCE(array_agg("age" ORDER BY "age" ASC NULLS FIRST) FILTER (WHERE "age" IS NOT NULL), make_array()) AS "ages"`,
		`first_value("Name" ORDER BY "score" DESC NULLS LAST) FILTER (WHERE "score" IS NOT NULL) AS "top"`,
		`string_agg("age", ',' ORDER BY "age" ASC NULLS FIRST) AS "agelist"`,
		`* EXCLUDE ("f")`,
	)
	wantNone(t, sql, "\\copy", "AS __q", "CAST(\"age\" AS TEXT)")

	// RENAME is the one `SELECT *` modifier DataFusion lacks; REPLACE it has.
	sql = mustDialect(t, dialectDataFusion, "ssql from csv "+file, "ssql rename -as Name who")
	wantAll(t, sql, `SELECT "Name" AS "who", "age"`)
	wantNone(t, sql, "RENAME")
	sql = mustDialect(t, dialectDataFusion, "ssql from csv "+file, "ssql cast -type age float")
	wantAll(t, sql, `* REPLACE (CAST("age" AS DOUBLE) AS "age")`)

	// Sampling and UNPIVOT take the portable forms; no alias needed.
	sql = mustDialect(t, dialectDataFusion, "ssql from csv "+file+" -sample 2", "ssql unpivot -id Name -value age -value score")
	wantAll(t, sql, "ORDER BY random() LIMIT 2)", "UNION ALL", `'age' AS "name", "age" AS "value"`)
	wantNone(t, sql, "USING SAMPLE", "UNPIVOT", "AS __q")

	// Integer division is float division in expr-lang and DuckDB, not in
	// DataFusion or Postgres.
	sql = mustDialect(t, dialectDataFusion, "ssql from csv "+file, `ssql update -set-expr half 'age / 2'`)
	wantAll(t, sql, `(CAST("age" AS DOUBLE) / 2) AS "half"`)
	sql = mustDialect(t, dialectPostgres, "ssql from csv "+file, `ssql update -set-expr half 'age / 2'`)
	wantAll(t, sql, `(CAST("age" AS DOUBLE PRECISION) / 2) AS "half"`)
	sql = assembleFromCommands(t, "ssql from csv "+file, `ssql update -set-expr half 'age / 2'`)
	wantAll(t, sql, `(age / 2) AS half`)

	// Windowed registry aggregates: bounded-frame string_agg cannot slide
	// in DataFusion, the unbounded form can; median over a frame is fine.
	sql = mustDialect(t, dialectDataFusion, "ssql from csv "+file, "ssql window -order age -string-agg Name , who -median score m")
	wantAll(t, sql, `string_agg("Name", ',') OVER`, `median("score") OVER`)

	// DataFusion reads .json as NDJSON: a JSON ARRAY file is refused, a
	// one-object-per-line .json is not.
	arrayJSON := filepath.Join(filepath.Dir(file), "arr.json")
	os.WriteFile(arrayJSON, []byte(`  [{"a":1}]`), 0o644)
	ndJSON := filepath.Join(filepath.Dir(file), "nd.json")
	os.WriteFile(ndJSON, []byte("{\"a\":1}\n"), 0o644)
	if _, err := assembleDialect(t, dialectDataFusion, "ssql from json "+ndJSON); err != nil {
		t.Errorf("an NDJSON .json must translate for datafusion: %v", err)
	}

	for _, tc := range []struct {
		cmds []string
		want string
	}{
		{[]string{"ssql from csv " + file, "ssql group-by flag -mode note m"}, "-mode has no datafusion translation"},
		{[]string{"ssql from lines x.txt"}, "from lines has no datafusion translation"},
		{[]string{"ssql from tsv x.tsv"}, "from x.tsv has no datafusion translation"},
		{[]string{"ssql from json " + arrayJSON}, "has no datafusion translation"},
		{[]string{"ssql from csv " + file, "ssql resample -every 1m -time hire_date"}, "resample has no datafusion translation"},
		{[]string{"ssql from csv " + file, "ssql window -order age -arg-max Name score top"}, "window -arg-max has no datafusion translation"},
		{[]string{"ssql from csv " + file, "ssql window -order age -percentile score 0.9 p"}, "window -percentile has no datafusion translation"},
		{[]string{"ssql from csv " + file, "ssql window -order age -preceding 1 -string-agg Name , who"}, "window -string-agg with a bounded frame has no datafusion translation"},
		{[]string{"ssql from csv " + file, "ssql window -order age -range-preceding 5 -string-agg Name , who"}, "window -string-agg with a bounded frame has no datafusion translation"},
	} {
		_, err := assembleDialect(t, dialectDataFusion, tc.cmds...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: want error containing %q, got %v", tc.cmds, tc.want, err)
		}
	}
	// The dialect is restored after each assembly.
	if sqlDialectCur != dialectDuckDB || pgLoads != nil {
		t.Errorf("dialect state leaked: %q %v", sqlDialectCur, pgLoads)
	}
}

// TestAggRegistryEntriesAreComplete: every built-in aggregate carries all
// of its parts. A trailing comment once swallowed the rest of the -sum
// line — wireType and typedKind silently nil — and nothing noticed until
// `group-by -sum` dereferenced it (DFC133 random differential).
func TestAggRegistryEntriesAreComplete(t *testing.T) {
	for _, d := range aggDefs {
		if d.flag == "" || d.fn == "" || d.sql == nil || d.wireType == nil || d.build == nil || d.code == nil {
			t.Errorf("aggregate %q (%s) is missing a part: sql=%v wireType=%v build=%v code=%v",
				d.flag, d.fn, d.sql != nil, d.wireType != nil, d.build != nil, d.code != nil)
		}
	}
}

// TestCalendarFunctionsSQL (DFC147 §8.3): the calendar functions name
// the pipeline's zone explicitly, read the wall clock with AT TIME ZONE
// on an instant column, and the session is pinned to UTC; a column the
// assembly does not know as a time is refused with the cast remedy;
// DataFusion serves a UTC pipeline only.
func TestCalendarFunctionsSQL(t *testing.T) {
	file := dialectFixture(t)
	from := "ssql from csv " + file + " -type hire_date time -tz Australia/Sydney"
	upd := `ssql update -set-expr h 'hour(hire_date)' -set-expr m 'date_trunc(hire_date, "month")' -set-expr a 'date_add(hire_date, 1, "month")' -set-expr d 'date_diff("day", hire_date, date("2026-03-01"))' -set-expr u 'hour(tz(hire_date, "UTC"))' -set-expr e 'epoch(hire_date)'`

	sql := mustDialect(t, dialectDuckDB, from, upd)
	wantAll(t, sql, "SET TimeZone = 'UTC';", "'hire_date': 'TIMESTAMPTZ'",
		`hour((hire_date AT TIME ZONE 'Australia/Sydney')) AS h`,
		`(date_trunc('month', (hire_date AT TIME ZONE 'Australia/Sydney')) AT TIME ZONE 'Australia/Sydney') AS m`,
		`(((hire_date AT TIME ZONE 'Australia/Sydney') + INTERVAL (1) MONTH) AT TIME ZONE 'Australia/Sydney') AS a`,
		`date_diff('day', (hire_date AT TIME ZONE 'Australia/Sydney'), (CAST('2026-03-01' AS TIMESTAMPTZ) AT TIME ZONE 'Australia/Sydney')) AS d`,
		`hour((hire_date AT TIME ZONE 'UTC')) AS u`,
		`CAST(epoch(hire_date) AS BIGINT) AS e`)

	sql = mustDialect(t, dialectPostgres, from, upd)
	wantAll(t, sql, "SET timezone TO 'UTC';", `"hire_date" TIMESTAMPTZ`,
		`CAST(EXTRACT(hour FROM ("hire_date" AT TIME ZONE 'Australia/Sydney')) AS BIGINT) AS "h"`,
		`make_interval(months => 1)`,
		`CAST(CAST((CAST('2026-03-01' AS TIMESTAMPTZ) AT TIME ZONE 'Australia/Sydney') AS DATE) - CAST(("hire_date" AT TIME ZONE 'Australia/Sydney') AS DATE) AS BIGINT) AS "d"`,
		`CAST(EXTRACT(EPOCH FROM "hire_date") AS BIGINT) AS "e"`)

	// A later stage sees the -set-expr column as a time.
	sql = mustDialect(t, dialectDuckDB, from, `ssql update -set-expr m 'date_trunc(hire_date, "month")'`, `ssql update -set-expr y 'year(m)'`)
	wantAll(t, sql, `year((m AT TIME ZONE 'Australia/Sydney')) AS y`)

	// No zone pin when nothing is a time.
	wantNone(t, mustDialect(t, dialectDuckDB, "ssql from csv "+file, "ssql where -if age gt 1"), "SET TimeZone")

	refused := []struct {
		dialect sqlDialect
		cmds    []string
		want    string
	}{
		{dialectDuckDB, []string{"ssql from csv " + file + " -tz UTC", `ssql update -set-expr h 'hour(hire_date)'`}, "cast -type hire_date time"},
		{dialectDuckDB, []string{from, `ssql update -set-expr h 'date_trunc(hire_date, "fortnight")'`}, "fortnight"},
		{dialectDuckDB, []string{from, `ssql update -set-expr h 'tz(hire_date, "Mars/Olympus")'`}, "Mars"},
		{dialectDataFusion, []string{"ssql from csv " + file + " -tz Australia/Sydney", `ssql cast -type hire_date time`, `ssql update -set-expr h 'hour(hire_date)'`}, "-tz UTC"},
		{dialectDataFusion, []string{"ssql from csv " + file + " -tz UTC", `ssql cast -type hire_date time`, `ssql update -set-expr d 'date_diff("day", hire_date, hire_date)'`}, "date_diff"},
	}
	for _, r := range refused {
		if _, err := assembleDialect(t, r.dialect, r.cmds...); err == nil || !strings.Contains(err.Error(), r.want) {
			t.Errorf("%s %v: err=%v, want %q", r.dialect, r.cmds, err, r.want)
		}
	}
	// DataFusion, UTC pipeline: parts and truncation translate.
	sql = mustDialect(t, dialectDataFusion, "ssql from csv "+file+" -tz UTC", "ssql cast -type hire_date time", `ssql update -set-expr h 'hour(hire_date)' -set-expr m 'date_trunc(hire_date, "month")'`)
	wantAll(t, sql, `CAST(date_part('hour', "hire_date") AS BIGINT) AS "h"`, `date_trunc('month', "hire_date") AS "m"`)
	wantNone(t, sql, "SET ")
}

// TestDataFusionCheckedIntArith: DataFusion's int64 + - * and unary minus
// wrap, so the datafusion dialect computes an integer operation it can
// see through DECIMAL(38,0) and casts back, which raises on overflow
// (DFC155 B; TestIntOverflowEveryLane runs it). Floats, columns of
// unknown kind and the other dialects keep the plain operator.
func TestDataFusionCheckedIntArith(t *testing.T) {
	cmds := []string{"ssql from range 3", "ssql update -set-expr a 'n + 1' -set-expr b '-n' -set-expr c 'n * 2.5' -set-expr d 'n % 2'"}
	sql := mustDialect(t, dialectDataFusion, cmds...)
	wantAll(t, sql,
		`CAST((CAST("n" AS DECIMAL(38,0)) + CAST(1 AS DECIMAL(38,0))) AS BIGINT) AS "a"`,
		`CAST((-CAST("n" AS DECIMAL(38,0))) AS BIGINT) AS "b"`,
		`("n" * CAST(2.5 AS DOUBLE)) AS "c"`,
		`("n" % 2) AS "d"`)
	for _, d := range []sqlDialect{dialectDuckDB, dialectPostgres} {
		wantNone(t, mustDialect(t, d, cmds...), "DECIMAL(38,0)")
	}
	// A CSV column the sample types as int is checked; a float one is not.
	csv := mustDialect(t, dialectDataFusion, "ssql from "+dialectFixture(t), "ssql update -set-expr x 'age + 1' -set-expr y 'score + 1'")
	wantAll(t, csv, `CAST((CAST("age" AS DECIMAL(38,0)) + CAST(1 AS DECIMAL(38,0))) AS BIGINT) AS "x"`, `("score" + 1) AS "y"`)
	// A column an earlier update computed keeps its kind (2026-10-31): an
	// int expression, an integer -set and -set-field of an int are
	// checked later; a float result and a column overwritten with a
	// string are not.
	derived := mustDialect(t, dialectDataFusion, "ssql from range 3",
		"ssql update -set-expr m 'n * 2' -set one 1 -set-field k n -set-expr f 'n / 2' -set-expr s 'string(n)'",
		"ssql update -set-expr a 'm + one + k' -set-expr b 'f + 1' -set-expr c 's + s'")
	wantAll(t, derived,
		`CAST((CAST(CAST((CAST("m" AS DECIMAL(38,0)) + CAST("one" AS DECIMAL(38,0))) AS BIGINT) AS DECIMAL(38,0)) + CAST("k" AS DECIMAL(38,0))) AS BIGINT) AS "a"`,
		`("f" + 1) AS "b"`)
	wantNone(t, derived, `CAST("s" AS DECIMAL(38,0))`)
	stale := mustDialect(t, dialectDataFusion, "ssql from range 3", "ssql update -set-expr n 'n / 2'", "ssql update -set-expr a 'n + 1'")
	wantAll(t, stale, `("n" + 1) AS "a"`)
}

// An update's assignments all see the row as it entered (ssql conventions
// -category evaluation): a field the update creates is unknown to its own
// conditions and expressions, and every dialect refuses it the way exec
// does. DuckDB resolved the earlier select-list alias and gave u = 101 for
// `update -set t 100 -set-expr u 't + 1'` (2026-10-31). Reading it after
// a pipe, reassigning an input column from itself, and a field named like
// a function the expression only calls are all still translated.
func TestUpdateCannotReadItsOwnNewField(t *testing.T) {
	src := "ssql from " + dialectFixture(t)
	refused := []string{
		"ssql update -set t 100 -set-expr u 't + 1'",
		"ssql update -set-expr c 'age * 2' -set-expr d 'age + c'",
		"ssql update -set t 100 + -if t eq 100 -set u 1 + -set u 2",
		"ssql update -set t 1 -if-expr 't == 1' -set u 1 + -set u 2",
		"ssql update -set t 1 -set-expr u 'has(\"t\") ? 1 : 0'",
		"ssql update -set t 1 -set-field u t",
		"ssql update -set t 1 -if-field age eq t -set u 1 + -set u 2",
	}
	for _, d := range []sqlDialect{dialectDuckDB, dialectPostgres, dialectDataFusion} {
		for _, u := range refused {
			if sql, err := assembleDialect(t, d, src, u); err == nil || !strings.Contains(err.Error(), "this update creates it") {
				t.Errorf("%s: %s: want the own-new-field refusal, got err=%v\n%s", d, u, err, sql)
			}
		}
		mustDialect(t, d, src, "ssql update -set t 100", "ssql update -set-expr u 't + 1'")
		mustDialect(t, d, src, "ssql update -set age 12 -set-expr age 'age * 2'")
		mustDialect(t, d, src, "ssql update -set-expr age 'age + len(\"s\")' -set-expr len 'age'")
	}
}

// TestSQLRefusesArithmeticOnNonNumbers: a sum, average, quantile or
// deviation of a column the assembler knows is not a number is refused at
// generation, as exec refuses it (noArithmetic); DuckDB
// summed bools and took medians of times (DFC163 §7). Decimal and int128
// quantiles are cast to a float, as exec interpolates them.
func TestSQLRefusesArithmeticOnNonNumbers(t *testing.T) {
	// DataFusion refuses a declared source type at all (its file table
	// infers the columns), so it never reaches these.
	for _, d := range []sqlDialect{dialectDuckDB, dialectPostgres} {
		for _, stage := range []string{
			"ssql group-by g -sum b r", "ssql group-by g -avg t r", "ssql group-by g -median t r",
			"ssql group-by g -percentile ip 0.5 r", "ssql group-by g -stddev s r",
			"ssql window -order k -sum b r", "ssql window -order k -variance t r",
		} {
			_, err := assembleDialect(t, d, "ssql from csv data.csv -type b bool -type t time -type ip inet -type s string", stage)
			if err == nil || !strings.Contains(err.Error(), "is not a number") {
				t.Errorf("%s %s: err = %v, want a refusal", d, stage, err)
			}
		}
	}
	sql := mustDialect(t, dialectDuckDB, "ssql from csv data.csv -type d decimal:2 -type w int128", "ssql group-by g -median d md -percentile w 0.9 p")
	wantAll(t, sql, "median(CAST(d AS DOUBLE PRECISION))", "quantile_cont(CAST(w AS DOUBLE PRECISION), 0.9)")
}

// TestBlankTextReadsOnlyText pins which columns a condition reads through
// COALESCE(col, ''): a CSV text column, not a date or a date-time (the
// engines' CSV inference types those, and DataFusion refuses
// coalesce(Date32, Utf8)), and not a text column a cast made a timestamp
// (found by the lanes gate at v4.149.2).
func TestBlankTextReadsOnlyText(t *testing.T) {
	p := filepath.Join(t.TempDir(), "blank.csv")
	csv := "id,note,day,at,ts\n1,,2026-01-05,2026-01-05 10:00:00,2026-01-05\n2,x,2026-02-01,2026-02-01T11:30:00,2026-02-01\n"
	if err := os.WriteFile(p, []byte(csv), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []sqlDialect{dialectDuckDB, dialectPostgres, dialectDataFusion} {
		sql := mustDialect(t, d,
			"ssql from csv "+p,
			"ssql where -if note eq '' -if day ge 2026-01-01 -if at ge 2026-01-01",
			"ssql cast -type ts time",
			"ssql where -if ts gt 2026-01-10",
		)
		bare := strings.ReplaceAll(sql, `"`, "") // DuckDB leaves plain names bare
		wantAll(t, bare, "COALESCE(note, '')")
		wantNone(t, bare, "COALESCE(day", "COALESCE(at", "COALESCE(ts")
	}
}
