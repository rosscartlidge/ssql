package commands

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	cf "github.com/rosscartlidge/autocli/v4"
	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
	"github.com/rosscartlidge/ssql/v4/exprfn"
)

// registerGenerateSQL registers the "generate sql" subcommand
func registerGenerateSQL(cmd *cf.SubcommandBuilder) {
	sub := cmd.Subcommand("sql").
		Description("Generate SQL (DuckDB, PostgreSQL or DataFusion dialect) from an ssql CLI pipeline").
		Example("(export SSQL_MODE=record; ssql from data.csv | ssql where -if age gt 25 | ssql to table) | ssql generate sql", "Generate SQL from pipeline").
		Example("(export SSQL_MODE=record; ssql from data.parquet | ssql group-by dept -sum salary total | ssql to table) | ssql generate sql", "Parquet aggregation query").
		Example("(export SSQL_MODE=record; ssql from data.csv | ssql where -if age gt 25 | ssql to table) | ssql generate sql -run", "Generate and execute with DuckDB").
		Example("ssql generate sql -run -pipeline 'ssql from data.csv | ssql group-by dept -sum salary total | ssql to table'", "One-shot: translate the quoted pipeline and execute with DuckDB").
		Example("ssql generate sql -run -pipeline 'ssql from data.csv | ssql where -if age gt 25 | ssql to csv adults.csv'", "A sink with a file becomes COPY ... TO on DuckDB; a file the dialect cannot write is refused").
		Example("ssql generate sql -dialect postgres -pipeline 'ssql from data.csv | ssql group-by dept -median salary med | ssql to table'", "Postgres spellings (percentile_cont WITHIN GROUP) plus a CREATE TABLE + \\copy prologue for the source").
		Flag("-run", "-r").
		Bool().
		Global().
		Default(false).
		Help("Execute the generated SQL with the dialect's CLI: duckdb, psql (honours PGHOST/PGDATABASE/…, loads the sources into TEMP tables first) or datafusion-cli").
		Done().
		Flag("-dialect", "-d").
		String().
		Global().
		Default("duckdb").
		Completer(&cf.StaticCompleter{Options: sqlDialects}).
		Help("Target engine: duckdb (default), postgres or datafusion. Same pipeline semantics; engine-specific spellings, and stages with no translation in that engine are refused loudly").
		Done().
		Flag("-optimise", "-O").
		Bool().
		Global().
		Default(true).
		Help("Apply the pipeline optimiser (the same rewrites as 'generate ssql' and 'generate go': a where on a catalog or hive column into -if on the from stage so the SQL names only the surviving files, parquet column pruning, dead sorts dropped, …) before translating. ON by default; +O / +optimise translates the pipeline as typed. The SQL's header comment records both").
		Done().
		Flag("-explain", "-e").
		Bool().
		Global().
		Default(false).
		Help("Print the optimiser's applied rules to stderr").
		Done()
	pipelineSourceFlags(sub, "translate", "record").
		Flag("OUTPUT").
		String().
		Completer(&cf.FileCompleter{Pattern: "*.sql"}).
		Global().
		Default("").
		Help("Output SQL file (or stdout if not specified)").
		Done().
		Handler(func(ctx *cf.Context) error {
			var outputFile string
			var run bool
			if outVal, ok := ctx.GlobalFlags["OUTPUT"]; ok {
				outputFile = outVal.(string)
			}
			if runVal, ok := ctx.GlobalFlags["-run"]; ok {
				run = runVal.(bool)
			}
			dialect := dialectDuckDB
			if v, ok := ctx.GlobalFlags["-dialect"]; ok {
				var err error
				if dialect, err = parseSQLDialect(v.(string)); err != nil {
					return err
				}
			}

			// SQL translation reads record-mode fragments, so the mode
			// is fixed; -pipeline (shell) or -json (no shell) name the
			// pipeline, else the fragments arrive on stdin.
			fragSrc, err := generateFragmentSource(ctx, "record", "sql")
			if err != nil {
				return err
			}
			buf, err := io.ReadAll(fragSrc)
			if err != nil {
				return fmt.Errorf("reading fragments: %w", err)
			}
			// The optimiser is on by default (+O turns it off), and
			// skipped in the browser build as generate go's is: the
			// rewritten pipeline is re-executed through bash.
			if ctx.GetBool("-optimise", true) && runtime.GOOS != "js" {
				if done, err := optimiseThenSQL(buf, ctx.GetBool("-explain", false), dialect, run, outputFile, ctx.Stdout(), ctx.Stderr()); done || err != nil {
					return err
				}
			}
			// The dialect stays set through -run so the engine command
			// and the Postgres load script see it.
			prevDialect, prevLoads := sqlDialectCur, pgLoads
			sqlDialectCur, pgLoads = dialect, nil
			defer func() { sqlDialectCur, pgLoads = prevDialect, prevLoads }()
			sql, err := assembleSQL(bytes.NewReader(buf))
			if err != nil {
				return fmt.Errorf("assembling SQL: %w", err)
			}

			if run {
				name, args, stdin := sqlRunCommand(sql)
				if _, err := exec.LookPath(name); err != nil {
					return fmt.Errorf("generate sql -run -dialect %s needs %s on PATH: %w", dialect, name, err)
				}
				cmd := exec.Command(name, args...)
				if stdin != "" {
					cmd.Stdin = strings.NewReader(stdin)
				}
				cmd.Stdout = ctx.Stdout()
				cmd.Stderr = ctx.Stderr()
				return cmd.Run()
			}

			if outputFile != "" {
				if err := os.WriteFile(outputFile, []byte(sql), 0644); err != nil {
					return fmt.Errorf("writing output file: %w", err)
				}
				fmt.Fprintf(ctx.Stderr(), "Generated SQL written to %s\n", outputFile)
			} else {
				fmt.Print(sql)
			}

			return nil
		}).
		Done()
}

// optimiseThenSQL is `generate sql -optimise` (the default): the
// fragment stream is fed to optimizePipeline, the rewriter `generate
// ssql` prints and `generate go` applies, and when a rule fired the
// rewritten pipeline is re-executed under SSQL_MODE=record with THIS
// binary into an inner `generate sql +O` carrying the same output
// flags. The shard pushdown rules are left out (optimiseOptions): the
// translator reads whole files, never `--`. Until 2026-10-15 the SQL lane alone translated the pipeline as
// typed, so `from catalog -hive GLOB | where -if day eq D` named every
// file where the Go lanes and `run` named one (TODO; DFC149 §4.6).
// Returns done=false when nothing was rewritten (or the optimiser could
// not read the stream — the plain translation then reports the error
// the way it always has), so the caller translates the fragments in
// hand: no second execution on a pipeline the optimiser cannot improve.
func optimiseThenSQL(buf []byte, explain bool, dialect sqlDialect, run bool, outputFile string, stdout, stderr io.Writer) (done bool, err error) {
	return optimiseThenRegen(buf, explain, "sql", "generate sql +O -dialect "+string(dialect), run, outputFile, stdout, stderr)
}

// optimiseThenRegen is optimiseThenSQL's body for any text target that
// re-executes the optimised pipeline into an inner generate (sql, rust):
// target labels the header note, innerCmd is the inner command text.
func optimiseThenRegen(buf []byte, explain bool, target, innerCmd string, run bool, outputFile string, stdout, stderr io.Writer) (done bool, err error) {
	pipeline, rules, err := optimizePipelineWith(bytes.NewReader(buf), optimiseOptions{NoShardPushdown: true})
	if err != nil || len(rules) == 0 {
		// errEmptyResult (contradictory predicates) included: the SQL
		// as typed returns no rows, which is the answer.
		if explain && err == nil {
			fmt.Fprintln(stderr, "(no optimisation rules applied)")
		}
		return false, nil
	}
	if explain {
		for _, r := range rules {
			fmt.Fprintf(stderr, "[%s] %s → %s\n", r.Rule, r.Before, r.After)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return true, fmt.Errorf("locating ssql binary: %w", err)
	}
	prog := shellQuote(exe)
	inner := ssqlStageRe.ReplaceAllString(pipeline, "${1}"+prog+" ")
	inner += " | " + prog + " " + innerCmd
	switch {
	case run:
		inner += " -run"
	case outputFile != "":
		inner += " " + shellQuote(outputFile)
	}
	cmd := exec.Command("bash", "-c", inner)
	env := setEnvVar(os.Environ(), "SSQL_MODE", "record")
	env = setEnvVar(env, optimiseNoteEnv, optimiseHeaderNote(buf, rules, target))
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	return true, cmd.Run()
}

// sqlQuery accumulates SQL clauses from pipeline fragments.
type sqlQuery struct {
	fromClause   string
	joins        []string
	whereClauses []string // AND groups; multiple groups joined with OR
	selectExprs  []string
	distinct     bool
	groupBy      []string
	orderBy      []string
	limit        string
	offset       string
	sampled      bool     // FROM already carries a USING SAMPLE clause
	comments     []string // original ssql commands
	csvSource    string   // DuckDB: the single CSV/TSV file FROM reads, for from -last's ordered re-read
	csvDelim     byte
	csvTypes     string   // DuckDB: the read_csv types={…} option from -type and a sidecar ("" = infer)

	// columns tracks the current output field names, seeded from the source
	// CSV/TSV header and advanced by each stage's schemaOp (the same rules
	// pipeline-aware completion uses). nil = unknown; translation then falls
	// back to assuming referenced columns exist.
	columns []string

	// rangeColumn is a `from range` source's column: the one order SQL can
	// give a fold without -order (DFC156), where every other source's
	// arrival order is invisible to it.
	rangeColumn string

	// wrappedOrder is the ORDER BY the last wrapAsSubquery folded into its
	// subquery: the rows reach the next stage in that order, which a
	// group-by fold needs to name (DFC156) after the assembler has
	// materialised a sort behind a projection or a limit.
	wrappedOrder []string

	// The layer tree (DFC157). Every field below is kept BESIDE the
	// rendered strings above, which the SQL renderer alone reads; the
	// Rust renderer (generate rust) walks the tree and reads the
	// structured twins. Nothing on the SQL path reads them, so the SQL
	// text is byte-for-byte what it was before they existed
	// (TestSQLSnapshot).
	inner        *sqlQuery   // the layer whose rendering is this layer's fromClause (nil: a leaf)
	source       *sqlSource  // a leaf's file source
	sqlOnly      string      // non-empty: the layer runs as SQL text over its inner layer (the reason names the stage)
	fromTemplate string      // sqlOnly: fromClause with the inner layer's rendering replaced by sqlFromPlaceholder
	hatch        *sqlHatch   // sqlOnly: what the layer does, for a renderer that builds it from calls
	star         *sqlStar    // the `* …` modifier selectExprs begins with
	includeCols  []string    // an explicit column list projection (include)
	groupFields  []string    // group-by keys, in order
	aggs         []sqlAgg    // group-by aggregates (count: a sink count), in flag order
	conds        []sqlCond   // one per whereClauses entry
	wins         []sqlWin    // window functions this layer adds, in order
	assigns      []sqlAssign // `expr AS name` additions after the star (update's new columns)
	joinNodes    []sqlJoin   // one per joins entry
	setOp        *sqlSetOp   // a union / except / intersect layer
	sink         []string    // the `to` stage's arguments (table, csv, parquet FILE, …); nil: none seen
	sinkOp       *lib.Op     // the `to` stage's Op, which says what file it writes (stampSinkFile)
	copyTo       string      // `TO 'file' (options)` when the statement writes a file (sqlCopySink)
	copyGuard    string      // a WHERE over the result's columns that raises an error (to tsv: tsvCopyGuard)
}

// sqlHatch is a sqlOnly layer's structure: what it does to the rows of
// its inner layer (or, for from range, what it generates), for a renderer
// that builds the layer from calls (generate rust's DataFrame forms)
// rather than running its SQL text. One field is set; a sqlOnly layer
// without a hatch runs as SQL text.
type sqlHatch struct {
	zero    []sqlPair  // from -empty zero: column → the SQL literal its absent cells become
	sample  string     // sample N, from -sample N: the row count
	percent string     // sample -percent P
	series  bool       // from range: a leaf whose fromClause is the row generator
	rollup  *sqlRollup // group-by -rollup/-cube
	unpivot *sqlUnpivot
	exists  *sqlExists // keyed except/intersect
}

// sqlRollup is the rollup/cube enrichment: one aggregate per grouping set
// (ssql.RollupGroupingSets, the full set last), joined on the set's keys.
type sqlRollup struct {
	fields []string
	aggs   []sqlAgg
	sets   [][]string
}

// sqlUnpivot folds values into (col, val) rows beside ids.
type sqlUnpivot struct {
	ids, values []string
	col, val    string
}

// sqlExists is a keyed except/intersect: per side, a correlated
// (NOT) EXISTS on leftKey = rightKey — a semi join, an anti join for
// except. The tests are the layer's first len(sides) whereClauses.
type sqlExists struct {
	anti              bool
	leftKey, rightKey []string
	sides             []*sqlQuery
}

// sqlFromPlaceholder stands, in a sqlOnly layer's fromTemplate, for the
// inner layer's rendered SELECT; the Rust renderer substitutes a SELECT
// over the view it registered for that layer.
const sqlFromPlaceholder = "__SSQL_FROM__"

// sqlSource is a leaf layer's file source.
type sqlSource struct {
	format  string    // csv, tsv, json, jsonl, parquet, "" (bare: by extension)
	files   []string  // one or several (several: UNION ALL of the files)
	columns []string  // a parquet -columns projection
	schema  []sqlPair // generate rust: every column and its ssql kind, when a type is declared (nil = the reader infers)
	headed  bool      // a JSONL whose first line is ssql's `_schema` header, which a JSON reader reads as a row
}

// sqlStar is a `* EXCLUDE / REPLACE / RENAME` projection, structured.
type sqlStar struct {
	exclude []string
	replace []sqlPair // column, SQL expression
	rename  []sqlPair // old, new
}

// sqlCond is one where stage: OR groups of AND-ed atoms, each atom a
// flag condition (field op value) or an expression's SQL text.
type sqlCond struct {
	text   string      // the whereClauses entry
	groups [][]sqlAtom // OR of AND groups
	notGrp []bool      // per group: -not
	invert bool        // -invert
}

// sqlAtom is one condition: a -if (field, op, value), a -if-field (field,
// op, other field: isField), or an -if-expr (text only).
type sqlAtom struct {
	field, op, value string
	lit              string // the value as the SQL literal the text uses (quoted: a string)
	isField          bool   // value names a column (-if-field)
	neg              bool // the +if form
	blank, blankVal  bool   // the column (the value's column) reads through COALESCE(…, ''): sqlBlankCol at the condition
	text             string
}

// sqlWin is one window function the layer adds.
type sqlWin struct {
	flag      string   // -rank, -sum, -lag, a registry flag …
	args      []string // the flag's arguments as typed (field, n, default), the result name last
	alias     string   // the result column
	partition []string
	order     []string
	desc      bool
	frame      string   // the frame clause text ("" = default)
	preceding  int      // the ROWS frame's bounds as typed (-1 unbounded, 0 current row)
	following  int
	rangeP     string   // the RANGE frame's bounds as typed ("" = a ROWS frame)
	rangeF     string
	orderTerms []string // the OVER clause's ORDER BY terms as rendered (a cast for a time column), DESC included
	fn         string   // the function text before OVER
	text      string // the whole `fn OVER (…) AS alias` select expression
}

// sqlAssign is an added column: `text AS name`.
type sqlAssign struct {
	name string
	text string
}

// sqlJoin is one joins entry.
type sqlJoin struct {
	kind       string // JOIN, LEFT JOIN, RIGHT JOIN, FULL JOIN
	leftKey    string
	rightKey   string
	using      bool      // USING (one key column in the result)
	aliased    bool      // the __l / __r form
	rightFile  string    // a file right side
	rightQuery *sqlQuery // a <(…) right side
}

// sqlSetOp is a union / except / intersect layer over its sides.
type sqlSetOp struct {
	op          string // UNION, EXCEPT, INTERSECT
	all         bool
	sides       []*sqlQuery // the accumulated query first
	projectCols []string    // the columns the sides are projected to (nil: as is)
}

// hasClauses reports whether anything beyond the bare FROM has accumulated
// — i.e. whether a stage that rebuilds the query around its source must
// materialise the current query as that source first.
func (q *sqlQuery) hasClauses() bool {
	return len(q.whereClauses) > 0 || len(q.joins) > 0 || len(q.selectExprs) > 0 ||
		len(q.groupBy) > 0 || len(q.orderBy) > 0 || q.limit != "" || q.offset != "" || q.distinct || q.sampled
}

// needsWrap reports whether translating cmd into q would violate the
// pipeline's stage order. A single SELECT evaluates its clauses in a FIXED
// order (FROM→JOIN→WHERE→GROUP BY→SELECT→ORDER BY→LIMIT/OFFSET) regardless of
// the order clauses were added — so a stage arriving after a clause that SQL
// would run LATER (e.g. group-by after limit, a second projection, join after
// group-by) must instead apply to the RESULT of everything so far. Flattening
// anyway silently computes a different pipeline (e.g. `limit 10 | group-by`
// became "group everything, then keep 10 groups").
func needsWrap(q *sqlQuery, cmd string) bool {
	projected := len(q.selectExprs) > 0
	limited := q.limit != "" || q.offset != ""
	switch cmd {
	case "where":
		// WHERE runs before GROUP BY and before the SELECT list.
		return projected || len(q.groupBy) > 0 || limited
	case "group-by":
		// group-by owns the SELECT list and grouping; anything already
		// projected/grouped/ordered/limited must be materialised first.
		return projected || len(q.groupBy) > 0 || len(q.orderBy) > 0 || limited || q.distinct
	case "update", "rename", "cast", "include", "exclude", "explode":
		// One SELECT holds one projection spec.
		return projected || limited
	case "window":
		return projected || len(q.groupBy) > 0 || limited
	case "sort":
		return limited // ORDER BY runs before LIMIT; `limit | sort` is not `sort | limit`
	case "top":
		return len(q.orderBy) > 0 || limited // top imposes its own order + limit
	case "limit":
		return q.limit != ""
	case "sample":
		// USING SAMPLE binds to the FROM clause, i.e. BEFORE every other
		// clause of the same SELECT — so anything already accumulated
		// must be materialised first for pipeline order to hold.
		return q.sampled || len(q.whereClauses) > 0 || len(q.selectExprs) > 0 ||
			len(q.groupBy) > 0 || len(q.orderBy) > 0 || limited || q.distinct || len(q.joins) > 0
	case "offset":
		return limited // `limit 10 | offset 5` ≠ LIMIT 10 OFFSET 5 (which skips first)
	case "join", "traverse":
		// JOIN runs first; joining the grouped/projected/limited result
		// needs that result as a subquery.
		return projected || len(q.groupBy) > 0 || len(q.orderBy) > 0 || limited
	case "distinct":
		return limited
	case "resample":
		// resample rebuilds the query around a grid + ASOF joins; any
		// accumulated state must be materialised as its source.
		return projected || len(q.whereClauses) > 0 || len(q.groupBy) > 0 ||
			len(q.orderBy) > 0 || limited || q.distinct || len(q.joins) > 0 || q.sampled
	}
	return false
}

// wrapAsSubquery folds everything accumulated so far into a FROM (subquery),
// so subsequent stages apply to its result — preserving pipeline order.
// translateCount is the sink `count`: the query so far becomes a
// subquery and the result is its row count in one column, `count` (exec
// prints the bare number; a SQL result has a column). Had no translation
// until 2026-10-14, though it is the first stage a reader types.
func translateCount(q *sqlQuery) {
	wrapAsSubquery(q)
	q.selectExprs = []string{"COUNT(*) AS " + quoteIdent("count")}
	q.aggs = []sqlAgg{{expr: "COUNT(*)", name: "count", fn: "count"}}
	q.columns = []string{"count"}
}

func wrapAsSubquery(q *sqlQuery) {
	sub := renderSelect(q)
	wrapped := q.wrappedOrder
	if len(q.orderBy) > 0 {
		wrapped = q.orderBy
	}
	prev := *q
	*q = sqlQuery{
		fromClause:   sqlSubquery("(\n" + indentLines(sub, "  ") + "\n)"),
		comments:     q.comments,
		columns:      q.columns, // wrapping doesn't change the output schema
		rangeColumn:  q.rangeColumn,
		wrappedOrder: wrapped,
		inner:        &prev,
	}
}

// wrapAsSQLOnly rebuilds q's fromClause around the layer accumulated so
// far and marks q a layer the Rust renderer runs as SQL text over that
// inner layer: fromClause is built by build over the real source text
// exactly as before, and once more over the placeholder for the
// template. Every other field of q is left as it was; a caller that
// used to reset the query does so after, keeping inner, sqlOnly and
// fromTemplate. stage names the reason.
func wrapAsSQLOnly(q *sqlQuery, stage string, build func(src string) string) {
	prev := *q
	q.fromClause = build(prev.fromClause)
	q.fromTemplate = build("(" + sqlFromPlaceholder + ")")
	q.inner = &prev
	q.sqlOnly = stage
}

// sqlOnlyReset is the `*q = sqlQuery{fromClause: …, comments: …}` reset
// a rebuilding translator does, keeping the tree fields wrapAsSQLOnly set.
func sqlOnlyReset(q *sqlQuery, columns []string) {
	*q = sqlQuery{
		fromClause:   q.fromClause,
		comments:     q.comments,
		columns:      columns,
		inner:        q.inner,
		sqlOnly:      q.sqlOnly,
		fromTemplate: q.fromTemplate,
		hatch:        q.hatch,
	}
}

func indentLines(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		if ln != "" {
			lines[i] = prefix + ln
		}
	}
	return strings.Join(lines, "\n")
}

func assembleSQL(input io.Reader) (string, error) {
	q, err := assembleQuery(input)
	if err != nil {
		return "", err
	}
	sqlInetOutput(q)
	if err := sqlCopySink(q); err != nil {
		return "", err
	}
	return renderSQL(q), nil
}

// assembleQuery translates the fragment stream into the query tree the
// SQL renderer prints and the Rust renderer walks (DFC157).
func assembleQuery(input io.Reader) (*sqlQuery, error) {
	var fragments []*lib.CodeFragment
	decoder := json.NewDecoder(input)

	for {
		var frag lib.CodeFragment
		if err := decoder.Decode(&frag); err != nil {
			if err == io.EOF {
				break
			}
			return nil, fmt.Errorf("decoding fragment: %w", err)
		}
		if frag.Type == "error" {
			return nil, &lib.UpstreamFailure{Frag: &frag}
		}
		fragments = append(fragments, &frag)
	}

	if len(fragments) == 0 {
		return nil, fmt.Errorf("no code fragments received")
	}

	q := &sqlQuery{}
	sqlTimeColumns = map[string]bool{} // per assembly
	sqlColumnKinds = map[string]string{}
	sqlZone, sqlNeedsZone = ssql.StreamZoneName(), false // the from stage's -tz replaces the fallback
	sqlOrder = sqlOrderState{}
	sqlTextTimeColumns = map[string]bool{}
	sqlBlankText = map[string]bool{}

	// Collect func fragments (subprocess sources for joins) and build subqueries
	var funcFrags []*lib.CodeFragment
	sourced := false
	for _, frag := range fragments {
		if frag.Type == "func" {
			funcFrags = append(funcFrags, frag)
			continue // don't add to comments — shown as part of the join comment
		}
		if !sourced && frag.Command != "" {
			// The chain must begin at a source. A stage that failed
			// without an error fragment (a crash) leaves the next one
			// heading the chain, and the query had no FROM.
			if a := stageArgs(frag); len(a) >= 2 {
				if a[1] != "from" {
					return nil, fmt.Errorf("the pipeline has no source: it begins at `%s`, not a `from` stage — "+
						"if an earlier stage failed its error is above; generate sql needs the whole pipeline", frag.Command)
				}
				sourced = true
			}
		}
		if frag.Command != "" {
			cmd := frag.Command
			// For join commands referencing /dev/fd/, reconstruct with <(func command)
			if strings.Contains(cmd, "/dev/fd/") && len(funcFrags) > 0 {
				lastFunc := funcFrags[len(funcFrags)-1]
				if lastFunc.Command != "" {
					for i := strings.Index(cmd, "/dev/fd/"); i >= 0; {
						// Find end of /dev/fd/NNN
						end := i + 8
						for end < len(cmd) && cmd[end] >= '0' && cmd[end] <= '9' {
							end++
						}
						cmd = cmd[:i] + "<(" + lastFunc.Command + ")" + cmd[end:]
						break
					}
				}
			}
			q.comments = append(q.comments, cmd)
		}
		if err := translateFragment(q, frag, funcFrags); err != nil {
			return nil, err
		}
		// A stage's side sources are the func fragments emitted since the
		// previous stage (each emits its own just before itself). Kept
		// across stages, a second union/except/intersect re-read the
		// first one's sources (random differential, DFC137). An init
		// fragment (a named side file) sits between a stage's func
		// fragments and the stage, so it does not end the group.
		if frag.Type != "init" {
			funcFrags = nil
		}
	}
	if err := sqlRefuseInet(); err != nil {
		return nil, err
	}
	return q, nil
}

// stageArgs returns the stage's ["ssql", kind, argv...] view,
// preferring the fragment's structured Op (DFC123 slice 3 — the
// process's own argv, lossless) over re-tokenizing the shell-quoted
// Command string (whose parser cannot represent an embedded single
// quote). Command parsing survives as the fallback for fragments from
// an older ssql across an SSH boundary.
func stageArgs(frag *lib.CodeFragment) []string {
	if frag.Op != nil && frag.Op.Kind != "" {
		return append([]string{"ssql", frag.Op.Kind}, frag.Op.Argv...)
	}
	return parseCommandArgs(frag.Command)
}

// collapseArgFlag rewrites the flag form of a positional (`-arg VALUE`,
// autocli's ArgFlag, DFC134 §5.2) to the bare form the translators below
// understand. They tell positionals from flags by a leading dash, which is
// exactly the reading -arg exists to prevent, so a VALUE that would be
// misread (leading - or +, or a clause separator) is REFUSED rather than
// silently dropped from the query. Expressing those needs the translators
// to take parsed positionals from the Op instead of re-reading argv (DFC115
// legacy exception; TODO.md).
func collapseArgFlag(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] != cf.ArgFlag || i+1 >= len(args) {
			out = append(out, args[i])
			continue
		}
		v := args[i+1]
		if strings.HasPrefix(v, "-") || strings.HasPrefix(v, "+") {
			return nil, fmt.Errorf("generate sql cannot yet express the argument %q given with %s (a name beginning with - or +); "+
				"generate go and direct execution handle it", v, cf.ArgFlag)
		}
		out = append(out, v)
		i++
	}
	return out, nil
}

func translateFragment(q *sqlQuery, frag *lib.CodeFragment, funcFrags []*lib.CodeFragment) error {
	if frag.Command == "" {
		return nil // skip empty commands (e.g., Aggregate fragment from group-by)
	}

	args, err := collapseArgFlag(stageArgs(frag))
	if err != nil {
		return err
	}
	if len(args) < 2 {
		return nil
	}

	// args[0] is "ssql", args[1] is the command
	name := args[1]
	if needsWrap(q, name) {
		wrapAsSubquery(q)
	}
	switch name {
	case "from":
		err = translateFrom(q, args[2:])
	case "where":
		err = translateWhere(q, args[2:])
	case "group-by":
		err = translateGroupBy(q, args[2:])
	case "sort":
		err = translateSort(q, args[2:])
	case "limit":
		err = translateLimit(q, args[2:])
	case "sample":
		err = translateSample(q, args[2:])
	case "offset":
		err = translateOffset(q, args[2:])
	case "top":
		err = translateTop(q, args[2:])
	case "distinct":
		q.distinct = true
	case "resample":
		err = translateResample(q, frag.Op, args[2:])
	case "describe":
		err = translateDescribe(q, frag.Op, args[2:])
	case "unpivot":
		err = translateUnpivot(q, frag.Op, args[2:])
	case "fill":
		err = translateFill(q, frag.Op, args[2:])
	case "explode":
		return translateExplode(q, frag.Op, args[2:])
	case "flatten":
		return fmt.Errorf("flatten has no SQL translation yet — an object's keys are data, unknown when the SQL is generated; use generate go, or name the keys with update -set-expr k 'field.k'")
	case "extract":
		err = translateExtract(q, frag.Op, args[2:])
	case "join":
		err = translateJoin(q, args[2:], funcFrags)
	case "traverse":
		err = translateTraverse(q, args[2:], funcFrags)
	case "union":
		err = translateUnion(q, args[2:], funcFrags)
	case "except", "intersect":
		err = translateSetOp(q, name, args[2:], funcFrags)
	case "window":
		err = translateWindow(q, args[2:])
	case "rename":
		err = translateRename(q, args[2:])
	case "cast":
		err = translateCast(q, args[2:])
	case "update":
		err = translateUpdate(q, args[2:])
	case "include":
		err = translateInclude(q, args[2:])
	case "exclude":
		err = translateExclude(q, args[2:])
	case "to":
		// Output commands don't affect SQL; the Rust renderer's main
		// writes by the sink.
		q.sink, q.sinkOp = args[2:], frag.Op
		return nil
	case "count":
		translateCount(q)
	default:
		return fmt.Errorf("unsupported command for SQL generation: %s", name)
	}
	if err != nil {
		return err
	}
	sqlOrder.afterStage(name, q)
	advanceColumns(q, name, args[2:])
	return nil
}

// advanceColumns tracks the pipeline's output columns through this stage via
// its schemaOp (the same rules pipeline-aware completion uses), so later
// stages can distinguish existing columns from new ones. Unknown → nil.
func advanceColumns(q *sqlQuery, name string, args []string) {
	switch name {
	case "from":
		// translateFrom seeds columns from the source header itself.
	case "join":
		// Adds/merges columns from another source the ops can't see.
		q.columns = nil
	case "union", "except", "intersect", "traverse":
		// The translation set columns: the left side's (sources are
		// projected to them by name); traverse's, the seed's plus the
		// results.
	default:
		if q.columns == nil {
			return
		}
		if out, ok := lookupSchemaOp(name)(nil, q.columns, args); ok {
			q.columns = out
		} else {
			q.columns = nil
		}
	}
}

func translateFrom(q *sqlQuery, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("from requires a file argument")
	}

	// -sample at the source (DFC110 amendment): unseeded translates to
	// DuckDB's approximate system sampling — an honest match, both are
	// probability-proportional-to-storage; a given seed is refused like
	// the sample stage's (no cross-engine deterministic equivalent).
	var sampleN, lastN string
	var columns []string // -columns: the projection (a CSV/TSV source; parquet's is its own)
	columnsApplied := false
	// applyColumns wraps the projection, in the order given, around the
	// SOURCE (as the Parquet one is) and not into the layer's select list
	// — a select list there made the next include wrap the layer as a
	// subquery with the sort's ORDER BY trapped inside it, which DuckDB
	// happens to honour and DataFusion does not (the lanes caught it on
	// 2026-10-28). It runs before a `-empty zero` wrapper, so that wrapper
	// names only the projected columns — the Rust lowering projects the
	// leaf first and runs the wrapper's SQL over it (the rust lane caught
	// that the same day) — and otherwise last. Checked against the header
	// when it is known here; the engine reports an unknown name otherwise.
	applyColumns := func() error {
		if len(columns) == 0 || columnsApplied {
			return nil
		}
		columnsApplied = true
		if q.columns != nil {
			for _, c := range columns {
				if !slices.Contains(q.columns, c) {
					return fmt.Errorf("from %s: -columns names %q, which is not in the header (available: %s)", args[0], c, strings.Join(q.columns, ", "))
				}
			}
		}
		idents := make([]string, len(columns))
		for i, c := range columns {
			idents[i] = quoteIdent(c)
		}
		q.fromClause = sqlSubquery("(SELECT " + strings.Join(idents, ", ") + " FROM " + q.fromClause + ")")
		q.columns = append([]string(nil), columns...)
		if q.source != nil {
			q.source.columns = append([]string(nil), columns...) // the Rust lowering's select_columns on the leaf
		}
		return nil
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-columns", "-c":
			if i+1 < len(args) {
				columns = append(columns, args[i+1])
			}
		case "-sample-seed":
			return fmt.Errorf("from -sample-seed has no SQL equivalent — DuckDB cannot reproduce ssql's seeded byte-offset selection; drop -sample-seed or use generate go")
		case "-sample":
			if i+1 < len(args) {
				sampleN = args[i+1]
			}
		case "-last":
			if i+1 < len(args) {
				lastN = args[i+1]
			}
		}
	}

	// Handle format subcommands: from csv FILE, from parquet FILE, etc.
	switch args[0] {
	case "lines":
		// One VARCHAR column per line, numbered in file order
		// (parallel=false keeps read_csv's row order deterministic).
		var file string
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") {
				file = a
				break
			}
		}
		if file == "" {
			return fmt.Errorf("from lines: SQL translation needs a file (stdin has no SQL equivalent)")
		}
		if sqlDialectCur != dialectDuckDB {
			return dialectRefuse("from lines", "needs DuckDB's read_csv to number lines in file order")
		}
		q.fromClause = fmt.Sprintf("(SELECT row_number() OVER () AS line_number, line FROM read_csv(%s, columns={'line': 'VARCHAR'}, header=false, delim='\\x01', quote='', escape='', parallel=false))", quoteFile(file))
		q.columns = []string{"line_number", "line"}
		return nil
	case "range":
		return translateRangeSource(q, args[1:])
	case "parquet":
		files, columns := parquetSourceArgs(args[1:])
		return translateParquetSource(q, files, columns)
	case "csv", "tsv", "json", "jsonl", "arrow", "xlsx":
		if len(args) < 2 {
			return fmt.Errorf("from %s requires a file argument", args[0])
		}
		// Collect file paths — skip flags AND the arguments of
		// argument-taking flags, by arity (a bare `-sample 5` used to read
		// '5' as a second file; `-type date time` read 'time' as one until
		// 2026-09-22, because this table said -type takes one argument).
		// This is a copy of from's grammar (DFC115 legacy exception).
		flagArity := fromFlagArity
		var files []string
		rest := args[1:]
		// The pipeline's zone, materialised by the source (DFC147 §5.7).
		for i := 0; i+1 < len(rest); i++ {
			if rest[i] == "-tz" {
				sqlZone = rest[i+1]
			}
		}
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			if a == "--" {
				break
			}
			if a == cf.ArgFlag && i+1 < len(rest) {
				files = append(files, rest[i+1])
				i++
				continue
			}
			if strings.HasPrefix(a, "-") {
				i += flagArity[a]
				continue
			}
			files = append(files, a)
		}
		// The source's column types: `-type` and a schema sidecar
		// (DFC146), resolved the way the command resolves them. They type
		// DuckDB's read_csv and the Postgres table; DataFusion's file
		// table infers and refuses them. (From-stage -type was ignored
		// here until 2026-10-10.)
		var typeFile string
		if len(files) == 0 {
			return fmt.Errorf("from %s: SQL translation needs a file (stdin has no SQL equivalent)", args[0])
		}
		if len(files) == 1 {
			typeFile = files[0]
		}
		typeOverrides, timeFormats, err := sidecarTypesFromArgs(rest, typeFile)
		if err != nil {
			return err
		}
		for col, t := range typeOverrides {
			if ft, err := ssql.ParseFieldType(t); err != nil {
				return fmt.Errorf("from %s -type %s: %w", args[0], col, err)
			} else if ft == ssql.FieldTypeJSON {
				return fmt.Errorf("from %s: column %s is json (a nested value read from delimited text), which has no SQL translation yet — use generate go", args[0], col)
			}
		}
		if len(files) == 1 {
			src, err := dialectSourceTyped(files[0], typeOverrides)
			if err != nil {
				return err
			}
			q.fromClause = src
			q.source = &sqlSource{format: args[0], files: files}
			defer func() { // after the header and the kinds are seeded below
				if q.csvSource != "" { // the whole header: a -columns projection still reads every column
					q.source.schema = rustSourceSchema(delimHeader(q.csvSource, rune(q.csvDelim)), typeOverrides)
				}
			}()
			// Seed column tracking from the header (generation runs where
			// the file lives). Non-delimited formats stay unknown.
			switch {
			case args[0] == "csv", args[0] != "tsv" && strings.HasSuffix(strings.ToLower(files[0]), ".csv"):
				q.columns = delimHeader(files[0], ',')
				seedColumnKinds(files[0], ',')
				q.csvSource, q.csvDelim = files[0], ','
			case args[0] == "tsv", strings.HasSuffix(strings.ToLower(files[0]), ".tsv"):
				q.columns = delimHeader(files[0], '\t')
				seedColumnKinds(files[0], '\t')
				q.csvSource, q.csvDelim = files[0], '\t'
			case args[0] == "json", args[0] == "jsonl", strings.HasSuffix(strings.ToLower(files[0]), ".json"), strings.HasSuffix(strings.ToLower(files[0]), ".jsonl"):
				// A JSON source's columns from its first object (keys in
				// document order), kinds from its values — so a later
				// `update -set-expr new …` is an added column, not a
				// `* REPLACE` of one that does not exist (DFC144 Level 1
				// found this: every JSON source left q.columns unknown).
				var headed bool
				q.columns, headed = jsonHeader(files[0])
				if sqlForRust && len(typeOverrides) > 0 {
					// DataFusion's JSON reader takes no declared schema here:
					// a -type would be silently ignored (DFC163 §6).
					return dialectRefuse("from "+args[0]+" -type", "generate rust reads JSON through DataFusion's inferring reader")
				}
				q.source.headed = headed
				if headed && sqlDialectCur == dialectDuckDB {
					// A `_schema` header line is a row of NULLs to the
					// engine's JSON reader (and a `_schema` STRUCT column):
					// drop both, so an unfiltered stream has no ghost row.
					q.fromClause = "(SELECT * EXCLUDE (_schema) FROM " + q.fromClause + " WHERE _schema IS NULL)"
				}
			}
			if q.csvSource != "" {
				applyTypeOverrideKinds(typeOverrides)
				if sqlDialectCur == dialectDataFusion && !sqlForRust && len(withSampledWideColumns(typeOverrides)) > len(typeOverrides) {
					// A sampled column holds an integer literal past int64
					// (DFC155 C): DuckDB reads it as HUGEINT through types=,
					// but DataFusion's file table infers Int64 and the cast
					// fails on the row — refuse, as -type is refused there.
					return dialectRefuse("from "+files[0], "a column with an integer literal past int64 needs a declared DECIMAL(38,0), which DataFusion's file table cannot take")
				}
				q.csvTypes = duckTypesOption(withSampledWideColumns(typeOverrides))
				if len(timeFormats) > 0 {
					// -format COL PATTERN (DFC147 §7.2): DuckDB's read_csv
					// takes ONE timestampformat, honoured for naive
					// TIMESTAMP columns only (probed 2026-10-10: a
					// TIMESTAMPTZ column reads NULL under it), so the
					// formatted columns load naive and are cast to the
					// instant type in the session's UTC — ssql reads a
					// zoneless cell as UTC too.
					if sqlDialectCur != dialectDuckDB {
						return dialectRefuse("from -format", "read the column as text and cast -format it")
					}
					var pattern string
					var casts []string
					for _, col := range slices.Sorted(maps.Keys(timeFormats)) {
						p := timeFormats[col]
						if !ssql.IsStrftime(p) {
							return fmt.Errorf("from -format %s: a Go layout has no SQL translation — write the pattern as strftime (%%d/%%m/%%Y)", col)
						}
						if pattern != "" && p != pattern {
							return fmt.Errorf("from -format: DuckDB's read_csv takes one timestamp format per read (%q and %q given) — cast -format the second column instead", pattern, p)
						}
						pattern = p
						q.csvTypes = strings.Replace(q.csvTypes, quoteSQLString(col)+": 'TIMESTAMPTZ'", quoteSQLString(col)+": 'TIMESTAMP'", 1)
						casts = append(casts, sqlInstantOfWall(quoteIdent(col), sqlZone)+" AS "+quoteIdent(col)) // the cells are a wall clock in the pipeline zone
					}
					q.csvTypes += ", timestampformat='" + escapeSQL(pattern) + "'"
					q.fromClause = "(SELECT * REPLACE (" + strings.Join(casts, ", ") + ") FROM " + duckReadCSV([]string{q.csvSource}, q.csvDelim, q.csvTypes) + ")"
				} else if sqlDialectCur == dialectDuckDB {
					q.fromClause = duckReadCSV([]string{q.csvSource}, q.csvDelim, q.csvTypes)
				}
				if emptyZeroFromArgs(rest) {
					if err := applyColumns(); err != nil {
						return err
					}
					cols := q.columns
					wrapAsSQLOnly(q, "from -empty zero", func(src string) string { return coalesceEmptyCells(src, cols) })
					q.hatch = &sqlHatch{zero: emptyZeroDefaults(cols)}
				}
			}
		} else if emptyZeroFromArgs(rest) {
			return fmt.Errorf("from %s -empty zero over several files has no SQL translation (the columns to default are not known at generation) — one file, or generate go", args[0])
		} else if sqlDialectCur == dialectDuckDB {
			delim := byte(',')
			if args[0] == "tsv" || strings.HasSuffix(strings.ToLower(files[0]), ".tsv") {
				delim = '\t'
			}
			applyTypeOverrideKinds(typeOverrides)
			q.fromClause = duckReadCSV(files, delim, duckTypesOption(withSampledWideColumns(typeOverrides)))
		} else {
			// Postgres/DataFusion: one source per file, UNION ALL (the
			// files must share a header, as ssql's own multi-file read
			// assumes).
			applyTypeOverrideKinds(typeOverrides)
			var parts []string
			for _, f := range files {
				src, err := dialectSourceTyped(f, typeOverrides)
				if err != nil {
					return err
				}
				parts = append(parts, "SELECT * FROM "+src)
			}
			q.fromClause = sqlSubquery("(" + strings.Join(parts, " UNION ALL ") + ")")
			q.source = &sqlSource{format: args[0], files: files}
			if sqlForRust && len(files) > 0 {
				delim := ','
				if args[0] == "tsv" || strings.HasSuffix(strings.ToLower(files[0]), ".tsv") {
					delim = '\t'
				}
				if cols := delimHeader(files[0], delim); len(cols) > 0 {
					seedColumnKinds(files[0], delim)
					applyTypeOverrideKinds(typeOverrides)
					q.source.schema = rustSourceSchema(cols, typeOverrides)
				}
			}
		}
	case "ssh":
		return fmt.Errorf("from ssh has no SQL equivalent — it is an ssql-specific distributed feature")
	case "catalog":
		return translateCatalogSource(q, args[1:])
	default:
		// Bare Parquet, several files or a pattern: the command reads
		// them all (from.go routes them to from parquet), so does this.
		if strings.HasSuffix(strings.ToLower(args[0]), ".parquet") {
			files, _ := parquetSourceArgs(args)
			return translateParquetSource(q, files, nil)
		}
		// Bare `from FILE.csv` / `.tsv` reads as `from csv` / `from tsv`
		// (from.go routes it to the same reader), so it translates as that
		// form: its sidecar, -type and -format apply. Until 2026-11-11 it
		// was the bare file, typed by the engine's own sniffing — a
		// sidecar's decimal:2 column came back a double.
		if fi, ok := formatForPath(args[0]); ok && (fi.Name == "csv" || fi.Name == "tsv") {
			return translateFrom(q, append([]string{fi.Name}, args...))
		}
		// Bare: from FILE — seed column tracking from the header as the
		// explicit forms do, so `update -set-expr NEW …` becomes an added
		// column, not a REPLACE of one that does not exist.
		src, err := dialectSource(args[0])
		if err != nil {
			return err
		}
		q.fromClause = src
		q.source = &sqlSource{files: []string{args[0]}}
		switch lower := strings.ToLower(args[0]); {
		case strings.HasSuffix(lower, ".csv"):
			q.columns = delimHeader(args[0], ',')
			seedColumnKinds(args[0], ',')
		case strings.HasSuffix(lower, ".tsv"):
			q.columns = delimHeader(args[0], '\t')
			seedColumnKinds(args[0], '\t')
		}
	}
	if sampleN != "" && sampleN != "0" {
		// reservoir, not system: DuckDB's system sampling is
		// percentage-only. Both sides are unseeded statistical samples
		// of N rows; the duckdb equivalence lane asserts cardinality.
		wrapAsSQLOnly(q, "from -sample", func(src string) string { return sqlSampleRows(src, sampleN) })
		q.hatch = &sqlHatch{sample: sampleN}
		q.sampled = true
		sqlOrder.lost = "a sample"
	sqlOrder.lost = "a sample"
	}
	if lastN != "" && lastN != "0" {
		if sqlDialectCur != dialectDuckDB {
			return dialectRefuse("from -last", "needs DuckDB's ordered read_csv(parallel=false); other engines define no file order")
		}
		// -last N: the last N rows in FILE order. SQL cannot seek, so
		// this is the ordered full read + reversed LIMIT, re-ordered —
		// correct, not fast (the speed win is a Go-lane property).
		// Needs a deterministic row order: read_csv(parallel=false) for
		// a single CSV/TSV file; anything else has no ordered read.
		if q.csvSource == "" {
			return fmt.Errorf("from -last has a SQL translation only for a single CSV/TSV file (file order is undefined for other sources); use generate go")
		}
		extra := "parallel=false"
		if q.csvTypes != "" {
			extra += ", " + q.csvTypes
		}
		src := duckReadCSV([]string{q.csvSource}, q.csvDelim, extra)
		q.fromClause = fmt.Sprintf("(SELECT * EXCLUDE (__rn) FROM (SELECT * FROM (SELECT *, row_number() OVER () AS __rn FROM %s) ORDER BY __rn DESC LIMIT %s) ORDER BY __rn)", src, lastN)
	}
	return applyColumns()
}

// fromFlagArity is how many arguments each of from's value flags takes,
// for walking a from stage's argv for its files (a bare `-sample 5` used
// to read '5' as a second file; `-type date time` read 'time' as one
// until 2026-09-22). A copy of from's grammar (DFC115 legacy exception),
// shared by the SQL translation and the optimiser's column pruning.
var fromFlagArity = map[string]int{
	"-sample": 1, "-sample-seed": 1, "-last": 1, "-type": 2, "-t": 2,
	"-default-type": 1, "-dt": 1, "-source": 1, "-sidecar": 1, "-tz": 1, "-format": 2, "-empty": 1,
	"-columns": 1, "-c": 1, cf.ArgFlag: 1,
}

// translateRangeSource renders `from range N [-start S] [-step K]
// [-field NAME]` (DFC154) as each engine's row generator. N is a row
// count; generate_series is inclusive in every engine, so the end is
// start + (N-1)*step — the half-open range() needed start + N*step, which
// does not fit a BIGINT when the last row is MaxInt64 (DFC155 C's
// widening cases). N = 0 needs a WHERE false (with a negative step that
// end lies past start and would yield rows). An end past int64 refuses.
func translateRangeSource(q *sqlQuery, args []string) error {
	o, err := parseRangeArgs(args)
	if err != nil {
		return err
	}
	col := quoteIdent(o.field)
	span, err := exprfn.CheckedMul(max(o.count-1, 0), o.step)
	if err != nil {
		return fmt.Errorf("from range: the last value does not fit a BIGINT")
	}
	end, err := exprfn.CheckedAdd(o.start, span)
	if err != nil {
		return fmt.Errorf("from range: the last value does not fit a BIGINT")
	}
	where := ""
	if o.count == 0 {
		where = " WHERE false"
	}
	switch sqlDialectCur {
	case dialectPostgres:
		q.fromClause = sqlSubquery(fmt.Sprintf("(SELECT %s FROM generate_series(%d, %d, %d) AS t(%s)%s)",
			col, o.start, end, o.step, col, where))
	case dialectDataFusion:
		q.fromClause = fmt.Sprintf("(SELECT value AS %s FROM generate_series(%d, %d, %d)%s)",
			col, o.start, end, o.step, where)
	default:
		q.fromClause = fmt.Sprintf("(SELECT %s FROM generate_series(%d, %d, %d) AS t(%s)%s)",
			col, o.start, end, o.step, col, where)
	}
	q.columns = []string{o.field}
	q.rangeColumn = o.field
	q.sqlOnly = "from range"
	q.hatch = &sqlHatch{series: true}
	sqlColumnKinds[o.field] = "int"
	return nil
}

func translateWhere(q *sqlQuery, args []string) error {
	// Parse -if and -if-expr conditions
	// Multiple -if within one clause are AND; clauses separated by + are OR
	var orGroups []string
	var currentAnd []string
	currentNot, invert := false, false
	var groups [][]sqlAtom // the tree's twin of orGroups
	var curAtoms []sqlAtom
	var notGrps []bool
	closeGroup := func() {
		if len(currentAnd) == 0 {
			return
		}
		group := strings.Join(currentAnd, " AND ")
		if currentNot {
			group = sqlNot(group)
		}
		orGroups = append(orGroups, group)
		groups = append(groups, curAtoms)
		notGrps = append(notGrps, currentNot)
		curAtoms = nil
		currentAnd = nil
		currentNot = false
	}

	clauseParams, err := sqlClauseParams(args, "+", "-")
	if err != nil {
		return fmt.Errorf("where: %w", err)
	}
	clauseIdx := 0
	i := 0
	for i < len(args) {
		switch args[i] {
		case "-not":
			currentNot = true
			i++
		case "-invert":
			invert = true
			i++
		case "-param", "-p":
			i += 4 // read by sqlClauseParams
		case "-if-field", "+if-field":
			if i+3 >= len(args) {
				return fmt.Errorf("incomplete -if-field condition")
			}
			cond := translateFieldCondition(args[i+1], args[i+2], args[i+3])
			if args[i][0] == '+' {
				cond = sqlNot(cond)
			}
			currentAnd = append(currentAnd, cond)
			curAtoms = append(curAtoms, sqlAtom{field: args[i+1], op: args[i+2], value: args[i+3], isField: true, neg: args[i][0] == '+', blank: sqlBlankCol(args[i+1]), blankVal: sqlBlankCol(args[i+3]), text: cond})
			i += 4
		case "-if", "-i", "+if", "+i":
			if i+3 >= len(args) {
				return fmt.Errorf("incomplete -if condition")
			}
			field, op, value := args[i+1], args[i+2], args[i+3]
			cond := translateCondition(field, op, value)
			if args[i][0] == '+' {
				cond = sqlNot(cond)
			}
			currentAnd = append(currentAnd, cond)
			curAtoms = append(curAtoms, sqlAtom{field: field, op: op, value: value, lit: sqlLiteralFor(field, value), neg: args[i][0] == '+', blank: sqlBlankCol(field), text: cond})
			i += 4
		case "-if-expr", "-x", "+if-expr", "+x":
			if i+1 >= len(args) {
				return fmt.Errorf("incomplete -if-expr")
			}
			cond, err := exprToSQLParams(args[i+1], clauseParams[clauseIdx])
			if err != nil {
				return fmt.Errorf("where -if-expr: %w", err)
			}
			if args[i][0] == '+' {
				cond = sqlNot(cond)
			}
			currentAnd = append(currentAnd, cond)
			curAtoms = append(curAtoms, sqlAtom{text: cond})
			i += 2
		case "+", "-":
			// OR separator between clauses (autocli's "+"; a bare "-" from
			// older pipelines, which update's walk accepts too)
			closeGroup()
			clauseIdx++
			i++
		default:
			i++
		}
	}
	closeGroup()

	entry := ""
	switch {
	case invert && len(orGroups) == 0:
		// -invert/-v: the complement of the whole filter (grep -v). No
		// clauses = match everything, so the complement matches nothing.
		entry = "FALSE"
	case invert:
		wrapped := make([]string, len(orGroups))
		for k, g := range orGroups {
			wrapped[k] = "(" + g + ")"
		}
		entry = sqlNot(strings.Join(wrapped, " OR "))
	case len(orGroups) == 1:
		entry = orGroups[0]
	case len(orGroups) > 1:
		wrapped := make([]string, len(orGroups))
		for i, g := range orGroups {
			wrapped[i] = "(" + g + ")"
		}
		// whereClauses are ANDed at render time (one entry per where
		// stage), so an OR of clauses must be one parenthesised term:
		// `where A + B | where C` is (A OR B) AND C, not A OR (B AND C).
		entry = "(" + strings.Join(wrapped, " OR ") + ")"
	}
	if entry != "" {
		q.whereClauses = append(q.whereClauses, entry)
		q.conds = append(q.conds, sqlCond{text: entry, groups: groups, notGrp: notGrps, invert: invert})
	}
	return nil
}

// sqlNot negates a condition the way ssql does. In ssql a condition on an
// absent value is simply false, so its negation is TRUE: `where +if n ge
// 0` keeps a row with no n. SQL's NOT over a NULL comparison is NULL and
// the row is dropped. COALESCE(…, FALSE) first makes the inner condition
// two-valued — "false when unknown", which is exactly exec's `exists &&
// op` — and then NOT means what it says (DFC128 §6g).
func sqlNot(cond string) string {
	return "NOT COALESCE((" + cond + "), FALSE)"
}

func translateCondition(field, op, value string) string {
	sqlOp := sqlOperator(op)
	col := sqlCondRef(field)
	if sqlOp == "LIKE" {
		// contains, startswith, endswith
		switch op {
		case "contains":
			return fmt.Sprintf("%s LIKE '%%%s%%' ESCAPE '\\'", col, escapeLike(value))
		case "startswith":
			return fmt.Sprintf("%s LIKE '%s%%' ESCAPE '\\'", col, escapeLike(value))
		case "endswith":
			return fmt.Sprintf("%s LIKE '%%%s' ESCAPE '\\'", col, escapeLike(value))
		}
	}
	if op == "regex" {
		return sqlRegexMatch(col, "'"+escapeSQL(value)+"'")
	}
	if sqlColumnKinds[field] == "inet" {
		return sqlInetRange(fmt.Sprintf("%s %s %s", quoteIdent(field), sqlOp, sqlLiteralFor(field, value)), sqlOp)
	}
	return fmt.Sprintf("%s %s %s", col, sqlOp, sqlLiteralFor(field, value))
}

// sqlLiteralFor renders a value token for comparison with, or assignment
// to, FIELD. When the assembler knows the column's kind (sampled from the
// source CSV/TSV, updated by cast) the COLUMN decides: a text column gets
// a quoted literal whatever the token looks like — `where -if zip eq
// 02134`, or `s eq 12` on a column that also holds "abc", rendered `s =
// 12` and DuckDB refused to cast the column (DFC133 random differential).
// Unknown column → the token's own look, as before.
func sqlLiteralFor(field, value string) string {
	if sqlColumnKinds[field] == "string" {
		return "'" + escapeSQL(value) + "'"
	}
	if sqlColumnKinds[field] == "inet" {
		// An address literal, compared as one (DFC162): never text order.
		return "CAST('" + escapeSQL(value) + "' AS " + sqlInetType() + ")"
	}
	return sqlLiteral(value)
}

// sqlSetLiteral renders an `update -set` literal as the value exec's
// ssql.IntoColumn writes, and its kind: into a decimal column at the
// column's scale, into an int column truncated, and a float as a DOUBLE —
// a bare 9.75 is a DECIMAL literal to DuckDB and Postgres, and DuckDB
// printed the float column's new value as the text "9.75" (DFC163 §7).
func sqlSetLiteral(field, value string) (sqlText, kind string) {
	col := sqlColumnKinds[field]
	if base, scale := ssql.ParseWireType(col); base == "decimal" && scale >= 0 {
		if _, err := strconv.ParseFloat(value, 64); err == nil {
			return "CAST('" + escapeSQL(value) + "' AS " + sqlDecimalType(scale) + ")", col
		}
	}
	lit := sqlLiteralFor(field, value)
	if col == "inet" || col == "string" { // sqlLiteralFor cast or quoted it as the column
		return lit, col
	}
	if _, err := strconv.ParseInt(lit, 10, 64); err == nil {
		return lit, "int"
	}
	if f, err := strconv.ParseFloat(lit, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		if col == "int" {
			return "CAST(trunc(" + lit + ") AS BIGINT)", "int" // coerceToInt64 truncates
		}
		return "CAST(" + lit + " AS DOUBLE PRECISION)", "float"
	}
	return lit, ""
}

// sqlLiteral renders a CLI value token as a SQL literal. Numeric and boolean
// tokens stay bare — quoting them as strings is semantically fragile ('9' >
// '15' is true as strings, false as numbers; DuckDB happens to coerce by
// column type but stricter engines don't) — everything else is a
// single-quoted string.
func sqlLiteral(value string) string {
	if _, err := strconv.ParseInt(value, 10, 64); err == nil {
		return value
	}
	if f, err := strconv.ParseFloat(value, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
		return value
	}
	switch strings.ToLower(value) {
	case "true":
		return "TRUE"
	case "false":
		return "FALSE"
	}
	return "'" + escapeSQL(value) + "'"
}

// sqlAgg is one group-by aggregation: the SQL expression over the raw
// rows and the ssql result name; fn, field and extra are the registry
// aggregate and its arguments as typed (DFC157: the Rust renderer builds
// from them, and falls back to expr's text).
type sqlAgg struct {
	expr  string // e.g. COUNT(*), SUM("amount")
	name  string // unquoted ssql field name
	fn    string // registry aggregate name: count, sum, …
	field string // the input field ("" for count)
	extra string // the extra argument ("" when none)
}

func translateGroupBy(q *sqlQuery, args []string) error {
	// Parse: group-by FIELD [FIELD...] [-count name] [-sum field name] [-avg field name] etc.
	i := 0

	// Collect group-by fields (positional args before first flag)
	var fields []string
	for i < len(args) && !strings.HasPrefix(args[i], "-") {
		fields = append(fields, args[i])
		i++
	}

	// Parse aggregation flags
	var aggs []sqlAgg
	var folds []streamExprSpec
	rollup, cube := false, false
	for i < len(args) {
		// Built-in aggregates come from the registry (aggDefs, DFC129 §6):
		// the def renders its own SQL from the quoted field and the extra
		// argument; the result name is always the flag's last argument.
		if d, ok := aggDefByFlag(args[i]); ok {
			n := d.arity()
			if i+n < len(args) {
				if err := aggDialectRefusal(d.fn, false, false); err != nil {
					return err
				}
				if d.hasField {
					if err := sqlAggNotANumber(d.fn, args[i+1]); err != nil {
						return fmt.Errorf("group-by %w", err)
					}
				}
				qf, extra := "", ""
				if d.hasField {
					qf = quoteIdent(args[i+1])
				}
				if d.extraArg != "" {
					extra = args[i+2]
				}
				if err := sqlOrder.readsAgg(d.fn, q); err != nil {
					return err
				}
				aggs = append(aggs, sqlAgg{expr: d.sql(qf, extra), name: args[i+n], fn: d.fn, field: strings.Trim(qf, `"`), extra: extra})
				// The result column's kind, from the registry's own wire-type
				// rule (an extreme of a text column is text; a count is an
				// int) — so a later literal against it is typed by the column
				// (DFC133). Unknown input kind on a type-preserving aggregate
				// → leave the result unknown rather than guess.
				in := ""
				if d.hasField {
					in = sqlColumnKinds[args[i+1]]
				}
				if wt := d.wireType(in); !(d.hasField && in == "" && wt != d.wireType("string")) {
					sqlColumnKinds[args[i+n]] = wt
				} else {
					delete(sqlColumnKinds, args[i+n])
				}
				i += n + 1
			} else {
				i++
			}
			continue
		}
		switch args[i] {
		// Silently dropping an aggregation would produce wrong results —
		// fail loudly on the forms with no SQL translation (yet).
		case "-expr", "-e":
			return fmt.Errorf("group-by -expr has no SQL translation (expression aggregations are ssql-specific)")
		case "-stream-expr":
			if i+4 < len(args) {
				folds = append(folds, streamExprSpec{initExpr: args[i+1], everyExpr: args[i+2], finalExpr: args[i+3], result: args[i+4]})
				i += 5
			} else {
				i++
			}
		case "-spill", "-memory":
			i += 2 // spilling is the engine's job
		case "-rollup":
			rollup = true
			i++
		case "-cube":
			cube = true
			i++
		default:
			i++
		}
	}

	sqlOrder.aggOrder = ""
	sqlOrder.numberRows(q)
	if rollup || cube {
		if rollup && cube {
			return fmt.Errorf("cannot use both -rollup and -cube; choose one")
		}
		if len(fields) == 0 || len(aggs) == 0 {
			return fmt.Errorf("-rollup/-cube requires at least one group-by field and one aggregation")
		}
		mode := ssql.RollupHierarchical
		if cube {
			mode = ssql.RollupCube
		}
		return translateGroupByRollup(q, fields, aggs, mode)
	}
	if len(folds) > 0 {
		// A fold is a recursive CTE per group (DFC156); the registry
		// aggregates ride beside it.
		return translateGroupByFolds(q, fields, aggs, folds)
	}

	for _, f := range fields {
		q.groupBy = append(q.groupBy, quoteIdent(f))
		q.selectExprs = append(q.selectExprs, quoteIdent(f))
	}
	for _, a := range aggs {
		q.selectExprs = append(q.selectExprs, fmt.Sprintf("%s AS %s", a.expr, quoteIdent(a.name)))
	}
	q.groupFields = append([]string(nil), fields...)
	q.aggs = aggs
	return nil
}

// translateGroupByRollup renders ssql's -rollup/-cube: NOT SQL's GROUP BY
// ROLLUP (which adds subtotal ROWS) but exec's enrichment — one row per
// detail group (all fields) carrying every grouping set's aggregates as
// prefixed COLUMNS (ssql.RollupFieldPrefix: "" for the grand total,
// "a_" for (a), "a_b_" for (a, b)). Each set is aggregated over the raw
// rows exactly as exec does, so every aggregate kind (AVG, MIN, LIST…)
// is exact — a window-function rewrite would only be right for
// COUNT/SUM/MIN/MAX. The sets and the naming rule come from the root
// package (RollupGroupingSets / RollupFieldPrefix), never a second copy.
//
// Shape (rollup over a, b with -count n):
//
//	(WITH __src AS (SELECT * FROM <source>)
//	 SELECT __d."a", __d."b", __s0."n", __s1."a_n", __d."a_b_n"
//	 FROM   (SELECT "a", "b", COUNT(*) AS "a_b_n" FROM __src GROUP BY "a", "b") AS __d
//	 JOIN   (SELECT COUNT(*) AS "n" FROM __src) AS __s0 ON TRUE
//	 JOIN   (SELECT "a", COUNT(*) AS "a_n" FROM __src GROUP BY "a") AS __s1
//	          ON (__d."a" IS NOT DISTINCT FROM __s1."a"))
//
// IS NOT DISTINCT FROM keeps NULL group keys matched, as exec's %v-keyed
// grouping does. The result replaces the query as its FROM, so later
// stages apply to the enriched rows.
func translateGroupByRollup(q *sqlQuery, fields []string, aggs []sqlAgg, mode ssql.RollupMode) error {
	// Materialise whatever is accumulated (a WHERE, a join, a sample…)
	// as the source: the sets must all aggregate the same rows.
	if q.hasClauses() {
		wrapAsSubquery(q)
	}
	if q.fromClause == "" {
		return fmt.Errorf("group-by -rollup/-cube: no source to translate")
	}
	wrapAsSQLOnly(q, "group-by -rollup/-cube", func(src string) string {
		return sqlSubquery(rollupBody(src, fields, aggs, mode))
	})
	sqlOnlyReset(q, nil)
	q.hatch = &sqlHatch{rollup: &sqlRollup{fields: fields, aggs: aggs, sets: ssql.RollupGroupingSets(fields, mode)}}
	return nil
}

// rollupBody renders the rollup/cube enrichment over src (translateGroupByRollup).
func rollupBody(src string, fields []string, aggs []sqlAgg, mode ssql.RollupMode) string {
	sets := ssql.RollupGroupingSets(fields, mode)
	detail := len(sets) - 1 // the full field set is always last
	alias := func(i int) string {
		if i == detail {
			return "__d"
		}
		return fmt.Sprintf("__s%d", i)
	}

	var sb strings.Builder
	sb.WriteString("(\n  WITH __src AS (SELECT * FROM " + src + ")\n  SELECT ")
	var sel []string
	for _, f := range fields {
		sel = append(sel, "__d."+quoteIdent(f))
	}
	for i, set := range sets {
		prefix := ssql.RollupFieldPrefix(set)
		for _, a := range aggs {
			sel = append(sel, alias(i)+"."+quoteIdent(prefix+a.name))
		}
	}
	sb.WriteString(strings.Join(sel, ", ") + "\n")

	setSelect := func(set []string) string {
		var cols []string
		for _, f := range set {
			cols = append(cols, quoteIdent(f))
		}
		prefix := ssql.RollupFieldPrefix(set)
		for _, a := range aggs {
			cols = append(cols, fmt.Sprintf("%s AS %s", a.expr, quoteIdent(prefix+a.name)))
		}
		sql := "SELECT " + strings.Join(cols, ", ") + " FROM __src"
		if len(set) > 0 {
			var g []string
			for _, f := range set {
				g = append(g, quoteIdent(f))
			}
			sql += " GROUP BY " + strings.Join(g, ", ")
		}
		return sql
	}

	sb.WriteString("  FROM (" + setSelect(sets[detail]) + ") AS __d\n")
	for i, set := range sets {
		if i == detail {
			continue
		}
		on := "TRUE"
		if len(set) > 0 {
			var conds []string
			for _, f := range set {
				// Parenthesised: DataFusion parses `a IS NOT DISTINCT FROM b AND c`
				// as `a IS NOT DISTINCT FROM (b AND c)` and fails to type it
				// (DFC132); DuckDB and Postgres accept either form.
				conds = append(conds, fmt.Sprintf("(__d.%s IS NOT DISTINCT FROM %s.%s)", quoteIdent(f), alias(i), quoteIdent(f)))
			}
			on = strings.Join(conds, " AND ")
		}
		sb.WriteString("  JOIN (" + setSelect(set) + ") AS " + alias(i) + " ON " + on + "\n")
	}
	sb.WriteString(")")
	return sb.String()
}

func translateSort(q *sqlQuery, args []string) error {
	// Parse fields with per-clause direction: "dept - salary -desc"
	// The "-" is a clause separator; -desc/-asc apply to all fields in their clause.
	// We collect fields per clause, then apply the clause's direction.
	type sortClause struct {
		fields []string
		desc   bool
	}
	var clauses []sortClause
	current := sortClause{}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-spill", "-memory":
			i++ // spilling is the engine's job; the flag and its value are dropped
			continue
		case "-desc", "-d":
			current.desc = true
		case "-asc", "-a":
			current.desc = false
		case "-":
			if len(current.fields) > 0 {
				clauses = append(clauses, current)
			}
			current = sortClause{}
		default:
			if strings.HasPrefix(arg, "-") {
				continue
			}
			current.fields = append(current.fields, arg)
		}
	}
	if len(current.fields) > 0 {
		clauses = append(clauses, current)
	}

	var entries []string
	for _, c := range clauses {
		for _, f := range c.fields {
			entries = append(entries, sqlOrderTerm(quoteIdent(f), c.desc))
		}
	}
	// A later `sort` re-sorts stably: its keys take precedence and any
	// existing order becomes the tie-break — so PREPEND (appending would
	// leave the earlier sort as the primary key).
	q.orderBy = append(entries, q.orderBy...)
	return nil
}

func translateLimit(q *sqlQuery, args []string) error {
	var n string
	last := false
	for _, a := range args {
		switch a {
		case "-last":
			last = true
		case "-generate", "-g":
		default:
			if !strings.HasPrefix(a, "-") && n == "" {
				n = a
			}
		}
	}
	if !last {
		if n != "" {
			if err := sqlOrder.readsRows("limit", q); err != nil {
				return err
			}
			q.limit = n
		}
		return nil
	}
	// limit -last N: the LAST N in the pipeline's current order. SQL
	// has no arrival order, so this is only translatable when the
	// query carries an ORDER BY: take N under the REVERSED order,
	// then restore the original order outside.
	if len(q.orderBy) == 0 {
		return fmt.Errorf("limit -last needs a preceding sort for SQL — arrival order is undefined in SQL; add `ssql sort FIELD` before it, or use generate go")
	}
	if n == "" {
		return fmt.Errorf("limit -last: need N")
	}
	original := append([]string(nil), q.orderBy...)
	reversed := make([]string, len(original))
	for i, e := range original {
		// The whole order backwards, the place of a missing value with it.
		term, desc, _ := splitSortTerm(e)
		reversed[i] = sqlOrderTerm(term, !desc)
	}
	q.orderBy = reversed
	q.limit = n
	wrapAsSubquery(q)
	q.orderBy = original
	return nil
}

// translateSample renders DuckDB's USING SAMPLE on the FROM clause.
// Seeded sampling is REFUSED loudly: DuckDB's RNG cannot match ssql's
// spec-stable generator, so a seeded sample has no cross-engine
// deterministic equivalent (DFC110) — the Go lanes stay byte-identical
// under -seed; the SQL lane covers unseeded, statistically-equivalent
// sampling only.
func translateSample(q *sqlQuery, args []string) error {
	var n, percent string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-seed":
			return fmt.Errorf("sample -seed has no SQL equivalent — DuckDB's RNG cannot reproduce ssql's seeded selection; drop -seed for a statistical sample, or use generate go")
		case "-percent", "-p":
			if i+1 < len(args) {
				percent = args[i+1]
				i++
			}
		case "-generate", "-g":
		default:
			if !strings.HasPrefix(args[i], "-") && n == "" {
				n = args[i]
			}
		}
	}
	// A bare `sample` (pass-through) emits no fragment, so it never
	// reaches here; `sample 0` is a real stage: USING SAMPLE 0 ROWS.
	switch {
	case percent != "":
		wrapAsSQLOnly(q, "sample -percent", func(src string) string { return sqlSamplePercent(src, percent) })
		q.hatch = &sqlHatch{percent: percent}
	case n != "":
		wrapAsSQLOnly(q, "sample", func(src string) string { return sqlSampleRows(src, n) })
		q.hatch = &sqlHatch{sample: n}
	default:
		return fmt.Errorf("sample: need N or -percent")
	}
	q.sampled = true
	sqlOrder.lost = "a sample"
	return nil
}

func translateOffset(q *sqlQuery, args []string) error {
	if len(args) > 0 {
		if err := sqlOrder.readsRows("offset", q); err != nil {
			return err
		}
		q.offset = args[0]
	}
	return nil
}

func translateTop(q *sqlQuery, args []string) error {
	// top [-asc] N -field FIELD → ORDER BY FIELD DESC|ASC LIMIT N.
	// Default is descending (largest first); -asc selects the smallest.
	// N is the first bare positional; the field comes from -field/-f (NOT
	// the long-removed -by). Order-independent so `-asc` before N parses.
	var field, limit string
	asc := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-asc":
			asc = true
		case "-field", "-f":
			if i+1 < len(args) {
				field = args[i+1]
				i++
			}
		default:
			if limit == "" && !strings.HasPrefix(args[i], "-") && !strings.HasPrefix(args[i], "+") {
				limit = args[i]
			}
		}
	}
	if limit != "" {
		q.limit = limit
	}
	if field != "" {
		q.orderBy = append(q.orderBy, sqlOrderTerm(quoteIdent(field), !asc))
	}
	return nil
}

func translateJoin(q *sqlQuery, args []string, funcFrags []*lib.CodeFragment) error {
	if len(args) == 0 {
		return fmt.Errorf("join requires a file argument")
	}

	filePath := args[0]
	if asofIndex := slices.IndexFunc(args, func(a string) bool { return a == "-asof" || a == "-asof-on" }); asofIndex > 0 {
		return translateAsofJoin(q, args, funcFrags)
	}
	if isSQLLookupJoin(args) {
		return translateLookupJoin(q, args, funcFrags)
	}
	var joinCond string
	var leftKey, rightKey []string
	joinKind := "JOIN"
	// -on L R needs both sides named: the accumulated query is folded
	// into a subquery aliased __l and the right source aliased __r
	// (the old rendering said t1/t2, which nothing defined). -using
	// needs no aliases. Until v4.108 -type was ignored: every join was
	// inner.
	aliased := false

	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-using", "-u":
			if i+1 < len(args) {
				joinCond = fmt.Sprintf("USING (%s)", quoteIdent(args[i+1]))
				leftKey, rightKey = []string{args[i+1]}, []string{args[i+1]}
				i++
			}
		case "-on", "-o":
			if i+2 < len(args) {
				leftKey, rightKey = []string{args[i+1]}, []string{args[i+2]}
				if args[i+1] == args[i+2] {
					// one key column in the result, as ssql keeps one field
					joinCond = fmt.Sprintf("USING (%s)", quoteIdent(args[i+1]))
				} else {
					joinCond = fmt.Sprintf("ON __l.%s = __r.%s", quoteIdent(args[i+1]), quoteIdent(args[i+2]))
					aliased = true
				}
				i += 2
			}
		case "-type", "-t":
			if i+1 < len(args) {
				switch args[i+1] {
				case "inner":
				case "left", "right", "full":
					joinKind = strings.ToUpper(args[i+1]) + " JOIN"
				default:
					return fmt.Errorf("join -type %s: unknown join type", args[i+1])
				}
				i++
			}
		case "-suffix", "-exclude-left", "-exclude-right":
			// Silently dropped until v4.108, which changed the columns.
			return fmt.Errorf("join %s has no SQL translation yet — rename or drop the columns with `rename` / `exclude` after the join, or use generate go", args[i])
		}
	}

	if joinCond == "" {
		joinCond = "ON TRUE"
	}

	// A non-key column on both sides: exec refuses (a silent overwrite is
	// a wrong answer); SQL would emit two columns of one name. Refuse the
	// same way when both field lists are known.
	if len(leftKey) > 0 {
		var rightFields []string
		if strings.HasPrefix(filePath, "/dev/fd/") && len(funcFrags) > 0 {
			rightFields = fragmentFields(funcFrags[len(funcFrags)-1].FuncBody)
		} else {
			rightFields = sideFileFields(filePath)
		}
		clauses := []ssql.LookupClause{{LeftField: leftKey[0], RightField: rightKey[0]}}
		if _, err := resolveJoin(q.columns, rightFields, clauses, joinOptions{}); err != nil {
			return err
		}
	}
	// DataFusion cannot resolve a USING key that a previous USING at the same
	// level already merged ("Ambiguous reference to unqualified field"), so
	// `join a -using k | join b -using k` nests the first join.
	if sqlDialectCur == dialectDataFusion && strings.HasPrefix(joinCond, "USING") && len(q.joins) > 0 {
		prev := *q
		*q = sqlQuery{
			fromClause: "(\n" + indentLines(renderSelect(q), "  ") + "\n)",
			comments:   q.comments,
			columns:    q.columns,
			inner:      &prev,
		}
	}
	if aliased {
		prev := *q
		*q = sqlQuery{
			fromClause: "(\n" + indentLines(renderSelect(q), "  ") + "\n) AS __l",
			comments:   q.comments,
			columns:    q.columns,
			inner:      &prev,
		}
	}
	rightAlias := func(src string) string {
		if aliased {
			return src + " AS __r"
		}
		return src
	}
	node := sqlJoin{kind: joinKind, using: strings.HasPrefix(joinCond, "USING"), aliased: aliased}
	if len(leftKey) > 0 {
		node.leftKey, node.rightKey = leftKey[0], rightKey[0]
	}

	// Check if the join file is a process substitution — build a SQL subquery
	// from the func fragment's body commands
	if strings.HasPrefix(filePath, "/dev/fd/") && len(funcFrags) > 0 {
		side := buildJoinQuery(funcFrags[len(funcFrags)-1])
		if side != nil {
			src := "(" + renderSelect(side) + ")"
			if !aliased {
				src = sqlJoinSideSubquery(src, len(q.joins))
			}
			q.joins = append(q.joins, fmt.Sprintf("%s %s %s", joinKind, rightAlias(src), joinCond))
			node.rightQuery = side
			q.joinNodes = append(q.joinNodes, node)
			return nil
		}
		return sqlSideError("join")
	}

	src, side, err := sqlSideFileSource(filePath)
	if err != nil {
		return err
	}
	q.joins = append(q.joins, fmt.Sprintf("%s %s %s", joinKind, rightAlias(src), joinCond))
	node.rightFile, node.rightQuery = filePath, side
	q.joinNodes = append(q.joinNodes, node)
	return nil
}

// translateAsofJoin renders `join … -asof` (DFC137 §2) as DuckDB's
// ASOF JOIN, which the other dialects lack (refused; a LATERAL
// emulation is the day someone needs it). The left side is folded as
// __l and the source aliased __r; the condition is the equality keys and
// one inequality (backward: __l.ts >= __r.ts; -after: <=; -strict
// drops the =). A same-named right key or time column is EXCLUDEd, as
// the record merge keeps the left value. -tolerance is a WHERE after the
// match for the inner form (the nearest row beyond it means no nearer
// one exists); with -type left it would need a CASE and is refused.
func translateAsofJoin(q *sqlQuery, args []string, funcFrags []*lib.CodeFragment) error {
	if sqlDialectCur != dialectDuckDB {
		return dialectRefuse("join -asof", "only DuckDB has ASOF JOIN")
	}
	filePath := args[0]
	var leftKeys, rightKeys []string
	var leftTime, rightTime, tolerance, joinType string
	forward, strict := false, false
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "-using", "-u":
			if i+1 < len(args) {
				leftKeys, rightKeys = append(leftKeys, args[i+1]), append(rightKeys, args[i+1])
				i++
			}
		case "-on", "-o":
			if i+2 < len(args) {
				leftKeys, rightKeys = append(leftKeys, args[i+1]), append(rightKeys, args[i+2])
				i += 2
			}
		case "-asof":
			if i+1 < len(args) {
				leftTime, rightTime = args[i+1], args[i+1]
				i++
			}
		case "-asof-on":
			if i+2 < len(args) {
				leftTime, rightTime = args[i+1], args[i+2]
				i += 2
			}
		case "-after":
			forward = true
		case "-strict":
			strict = true
		case "-tolerance":
			if i+1 < len(args) {
				tolerance = args[i+1]
				i++
			}
		case "-type", "-t":
			if i+1 < len(args) {
				joinType = args[i+1]
				i++
			}
		case "-as", "-suffix", "-exclude-left", "-exclude-right":
			return fmt.Errorf("join -asof: %s is not supported with ASOF", args[i])
		}
	}
	switch joinType {
	case "", "inner", "left":
	default:
		return fmt.Errorf("join -asof: -type %s has no ASOF meaning (inner or left)", joinType)
	}
	if joinType == "left" && tolerance != "" {
		return fmt.Errorf("join -asof -type left -tolerance has no SQL translation yet (the unmatched-beyond-tolerance row needs a CASE) — use generate go")
	}

	// The source, and the collision check with the visible fields.
	var src string
	var rightFields []string
	if strings.HasPrefix(filePath, "/dev/fd/") && len(funcFrags) > 0 {
		sub := buildJoinSubquery(funcFrags[len(funcFrags)-1])
		if sub == "" {
			return sqlSideError("join -asof")
		}
		src = "(" + sub + ")"
		rightFields = fragmentFields(funcFrags[len(funcFrags)-1].FuncBody)
	} else {
		var err error
		if src, _, err = sqlSideFileSource(filePath); err != nil {
			return err
		}
		rightFields = sideFileFields(filePath)
	}
	var clauses []ssql.LookupClause
	for i := range leftKeys {
		clauses = append(clauses, ssql.LookupClause{LeftField: leftKeys[i], RightField: rightKeys[i]})
	}
	if err := asofCheck(q.columns, rightFields, noType, noType, clauses, asofSpec{leftTime: leftTime, rightTime: rightTime}, joinOptions{}); err != nil {
		return err
	}

	var conds []string
	for i := range leftKeys {
		conds = append(conds, fmt.Sprintf("__l.%s = __r.%s", quoteIdent(leftKeys[i]), quoteIdent(rightKeys[i])))
	}
	op := map[[2]bool]string{{false, false}: ">=", {false, true}: ">", {true, false}: "<=", {true, true}: "<"}[[2]bool{forward, strict}]
	conds = append(conds, fmt.Sprintf("__l.%s %s __r.%s", quoteIdent(leftTime), op, quoteIdent(rightTime)))

	var exclude []string
	for i := range leftKeys {
		if leftKeys[i] == rightKeys[i] {
			exclude = append(exclude, quoteIdent(rightKeys[i]))
		}
	}
	if leftTime == rightTime {
		exclude = append(exclude, quoteIdent(rightTime))
	}
	rightStar := "__r.*"
	if len(exclude) > 0 {
		rightStar += " EXCLUDE (" + strings.Join(exclude, ", ") + ")"
	}
	kind := "ASOF JOIN"
	if joinType == "left" {
		kind = "ASOF LEFT JOIN"
	}
	var sb strings.Builder
	sb.WriteString("SELECT __l.*, " + rightStar + "\n")
	sb.WriteString("FROM (\n" + indentLines(renderSelect(q), "  ") + "\n) AS __l\n")
	sb.WriteString(kind + " " + src + " AS __r ON " + strings.Join(conds, " AND "))
	if tolerance != "" {
		tol, err := asofTolerance(tolerance)
		if err != nil {
			return err
		}
		lit := strconv.FormatFloat(tol, 'f', -1, 64)
		if _, err := strconv.ParseFloat(tolerance, 64); err != nil {
			// a duration: nanoseconds → an INTERVAL for a time axis
			lit = fmt.Sprintf("INTERVAL '%d microseconds'", int64(tol/1000))
		}
		far := fmt.Sprintf("__l.%s - __r.%s", quoteIdent(leftTime), quoteIdent(rightTime))
		if forward {
			far = fmt.Sprintf("__r.%s - __l.%s", quoteIdent(rightTime), quoteIdent(leftTime))
		}
		sb.WriteString("\nWHERE " + far + " <= " + lit)
	}
	*q = sqlQuery{
		fromClause: sqlSubquery("(\n" + indentLines(sb.String(), "  ") + "\n)"),
		comments:   q.comments,
	}
	return nil
}

// translateUnion translates `union [-all] -file <(…)…` to a SQL set
// operation: the accumulated query UNION [ALL] each source subquery, wrapped
// as the new FROM. Bare UNION deduplicates — exactly `union` without -all.
// Before v4.56 union was "unsupported"; silently dropping it would return a
// fraction of the rows.
func translateUnion(q *sqlQuery, args []string, funcFrags []*lib.CodeFragment) error {
	if q.fromClause == "" {
		return fmt.Errorf("union requires an upstream source")
	}
	unionAll := false
	var files []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-all", "-a":
			unionAll = true
		case "-file", "-f":
			if i+1 < len(args) {
				files = append(files, args[i+1])
				i++
			}
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("union requires at least one -file source")
	}

	// Process-substitution sources arrive as unionSourceN func fragments, in
	// -file order, emitted just before this fragment.
	var procs []*lib.CodeFragment
	for _, f := range funcFrags {
		if strings.HasPrefix(f.FuncName, "unionSource") {
			procs = append(procs, f)
		}
	}

	op := "UNION"
	if unionAll {
		op = "UNION ALL"
	}
	if len(q.orderBy) > 0 || q.limit != "" || q.offset != "" {
		wrapAsSubquery(q) // `… LIMIT n UNION …` is a syntax error
	}
	left := *q
	parts := []string{renderSelect(q)}
	sides := []*sqlQuery{&left}
	pi := 0
	for _, f := range files {
		var side *sqlQuery
		if strings.HasPrefix(f, "/dev/fd/") {
			if pi >= len(procs) {
				return fmt.Errorf("union: missing source fragment for %s", f)
			}
			side = buildJoinQuery(procs[pi])
			pi++
			if side == nil {
				return sqlSideError("union")
			}
		} else {
			// a named file is `from FILE`, sidecar included, as exec reads
			// it (every named file was refused here until 2026-11-11, with
			// a message from when union read only schema-headed JSONL)
			var err error
			if side, err = sqlSideFileQuery(f); err != nil {
				return fmt.Errorf("union -file %s: %w", f, err)
			}
		}
		parts = append(parts, projectByName(renderSelect(side), q.columns))
		sides = append(sides, side)
	}

	*q = sqlQuery{
		fromClause: sqlSubquery("(\n" + indentLines(strings.Join(parts, "\n"+op+"\n"), "  ") + "\n)"),
		comments:   q.comments,
		columns:    q.columns,
		setOp:      &sqlSetOp{op: "UNION", all: unionAll, sides: sides, projectCols: q.columns},
	}
	return nil
}

// projectByName wraps a set-operation source so its columns come out in
// the pipeline's order: SQL matches UNION / EXCEPT / INTERSECT columns
// by POSITION, ssql matches fields by NAME, so a source file whose header
// is in another order must be projected to the left side's order. When
// the columns are unknown the source is left as is.
func projectByName(sub string, columns []string) string {
	if columns == nil {
		return sub
	}
	cols := make([]string, len(columns))
	for i, c := range columns {
		cols[i] = quoteIdent(c)
	}
	return "SELECT " + strings.Join(cols, ", ") + "\nFROM (\n" + indentLines(sub, "  ") + "\n) AS __r"
}

// translateSetOp translates `except` / `intersect` (DFC137 §3). The
// whole-row form is the SQL set operation: the accumulated query EXCEPT
// [ALL] / INTERSECT [ALL] each source, wrapped as the new FROM; when the
// pipeline's columns are known the source is projected to them in order,
// because SQL matches set-operation columns by POSITION while ssql
// matches fields by name. The keyed form (-using / -on) is the anti- or
// semi-join: NOT EXISTS / EXISTS against the source, correlated on the
// key, which is NULL-safe (a NULL key matches nothing, the absent-key
// rule: except keeps the row, intersect drops it) where NOT IN is not;
// distinct unless -all, as the command is.
func translateSetOp(q *sqlQuery, name string, args []string, funcFrags []*lib.CodeFragment) error {
	if q.fromClause == "" {
		return fmt.Errorf("%s requires an upstream source", name)
	}
	all := false
	var files, leftKey, rightKey []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-all", "-a":
			all = true
		case "-file", "-f":
			if i+1 < len(args) {
				files = append(files, args[i+1])
				i++
			}
		case "-using":
			if i+1 < len(args) {
				leftKey = append(leftKey, args[i+1])
				rightKey = append(rightKey, args[i+1])
				i++
			}
		case "-on":
			if i+2 < len(args) {
				leftKey = append(leftKey, args[i+1])
				rightKey = append(rightKey, args[i+2])
				i += 2
			}
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("%s requires at least one -file source", name)
	}
	var procs []*lib.CodeFragment
	for _, f := range funcFrags {
		if strings.HasPrefix(f.FuncName, name+"Source") {
			procs = append(procs, f)
		}
	}
	// source renders one -file as a SELECT over it (and returns the side's
	// layer for the tree: a file side is a source leaf).
	pi := 0
	source := func(f string) (string, *sqlQuery, error) {
		if strings.HasPrefix(f, "/dev/fd/") {
			if pi >= len(procs) {
				return "", nil, fmt.Errorf("%s: missing source fragment for %s", name, f)
			}
			side := buildJoinQuery(procs[pi])
			pi++
			if side == nil {
				return "", nil, sqlSideError(name)
			}
			return renderSelect(side), side, nil
		}
		src, side, err := sqlSideFileSource(f)
		if err != nil {
			return "", nil, err
		}
		if side == nil {
			side = &sqlQuery{fromClause: src, source: &sqlSource{files: []string{f}}}
		}
		return "SELECT *\nFROM " + src, side, nil
	}
	op := strings.ToUpper(name)
	if all {
		op += " ALL"
	}

	if len(leftKey) == 0 {
		if all && sqlDialectCur == dialectDataFusion {
			// DataFusion's EXCEPT ALL / INTERSECT ALL are membership tests
			// over all columns (every left row whose value is / is not on
			// the right, duplicates kept), not the standard's count
			// arithmetic that DuckDB, Postgres and ssql implement: two
			// left alices against one right alice give two / none there,
			// one / one everywhere else (the equivalence gate's DataFusion
			// lane, v4.108).
			return dialectRefuse(name+" -all", "DataFusion's "+op+" keeps or drops every duplicate rather than one per right row")
		}
		// `SELECT … LIMIT n EXCEPT …` is a syntax error: an ordered or
		// limited left side is folded into a subquery first.
		if len(q.orderBy) > 0 || q.limit != "" || q.offset != "" {
			wrapAsSubquery(q)
		}
		left := *q
		parts := []string{renderSelect(q)}
		sides := []*sqlQuery{&left}
		for _, f := range files {
			sub, side, err := source(f)
			if err != nil {
				return err
			}
			parts = append(parts, projectByName(sub, q.columns))
			sides = append(sides, side)
		}
		*q = sqlQuery{
			fromClause: sqlSubquery("(\n" + indentLines(strings.Join(parts, "\n"+op+"\n"), "  ") + "\n)"),
			comments:   q.comments,
			columns:    q.columns,
			setOp:      &sqlSetOp{op: strings.ToUpper(name), all: all, sides: sides, projectCols: q.columns},
		}
		return nil
	}

	// Keyed: the current query becomes __l; each source a correlated
	// EXISTS test in WHERE. The Rust renderer runs this layer as SQL
	// text over the inner layer (the template keeps the alias).
	prev := *q
	*q = sqlQuery{
		fromClause:   "(\n" + indentLines(renderSelect(q), "  ") + "\n) AS __l",
		fromTemplate: "(\n" + indentLines(sqlFromPlaceholder, "  ") + "\n) AS __l",
		comments:     q.comments,
		columns:      q.columns,
		inner:        &prev,
		sqlOnly:      name + " -using/-on",
		hatch:        &sqlHatch{exists: &sqlExists{anti: name == "except", leftKey: leftKey, rightKey: rightKey}},
	}
	exists := "EXISTS"
	if name == "except" {
		exists = "NOT EXISTS"
	}
	for _, f := range files {
		sub, side, err := source(f)
		if err != nil {
			return err
		}
		q.hatch.exists.sides = append(q.hatch.exists.sides, side)
		var conds []string
		for i := range leftKey {
			conds = append(conds, fmt.Sprintf("__r.%s = __l.%s", quoteIdent(rightKey[i]), quoteIdent(leftKey[i])))
		}
		q.whereClauses = append(q.whereClauses, fmt.Sprintf("%s (SELECT 1 FROM (\n%s\n) AS __r WHERE %s)",
			exists, indentLines(sub, "  "), strings.Join(conds, " AND ")))
	}
	q.distinct = !all
	return nil
}

// delimHeader reads the header row of a delimited file; nil when unreadable
// (column tracking then degrades to unknown rather than failing generation).
func delimHeader(path string, comma rune) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	r := csv.NewReader(f)
	r.Comma = comma
	header, err := r.Read()
	if err != nil || len(header) == 0 {
		return nil
	}
	return header
}

// buildJoinSubquery builds a SQL subquery from a func fragment's body.
func buildJoinSubquery(funcFrag *lib.CodeFragment) string {
	if sub := buildJoinQuery(funcFrag); sub != nil {
		return renderSelect(sub)
	}
	return ""
}

// buildJoinQuery is buildJoinSubquery's layer: the side pipeline's query
// (nil when it cannot be translated), for the tree and the rendering.
// sqlSideOrderRefusal is the order refusal that made the last side unbuildable.
var sqlSideOrderRefusal error

// sqlSideError is the message for a side the translator could not build.
func sqlSideError(stage string) error {
	if err := sqlSideOrderRefusal; err != nil {
		sqlSideOrderRefusal = nil
		return fmt.Errorf("%s: its source pipeline: %w", stage, err)
	}
	return fmt.Errorf("%s: source pipeline is too complex to translate (only from/where are supported inside <(…)>)", stage)
}

func buildJoinQuery(funcFrag *lib.CodeFragment) *sqlQuery {
	if funcFrag == nil {
		return nil
	}

	// Build the side's query from the func body's commands with the SAME
	// translator the main pipeline uses. Until v4.108 only from/where
	// were handled and every other stage inside <(…)> was silently
	// dropped: `join <(ssql from x.csv | ssql include a b)` joined the
	// whole file (the random tester's ASOF stage found it). A stage the
	// translator refuses makes the side unbuildable (""), which the
	// caller reports.
	// The side has its own rows, so its own order: what it does to them says
	// nothing about the main pipeline's. A refusal of its order is kept for the
	// caller's message, which otherwise could only say "too complex".
	mainOrder := sqlOrder
	defer func() { sqlOrder = mainOrder }()
	sqlOrder = sqlOrderState{}
	sub := &sqlQuery{}
	for _, bodyFrag := range funcFrag.FuncBody {
		if bodyFrag.Command == "" {
			continue
		}
		if err := translateFragment(sub, bodyFrag, nil); err != nil {
			if strings.Contains(err.Error(), "reads its input's order") || strings.Contains(err.Error(), "reads the order of a sort") {
				sqlSideOrderRefusal = err
			}
			return nil
		}
	}

	// If we didn't get a FROM, try the func fragment's own Command
	if sub.fromClause == "" && funcFrag.Command != "" {
		args := parseCommandArgs(funcFrag.Command)
		if len(args) >= 2 && args[1] == "from" {
			translateFrom(sub, args[2:])
		}
	}

	if sub.fromClause == "" {
		return nil
	}
	return sub
}

func translateWindow(q *sqlQuery, args []string) error {
	// Parse window clauses separated by "-"
	// Each clause has: partition, order, desc, preceding, following, and function flags
	type windowClause struct {
		partitionBy []string
		orderBy     []string
		desc        bool
		preceding   int
		following   int
		rangeP      string // RANGE frame bounds as typed (DFC130 unit 3); "" = ROWS frame
		rangeF      string
		funcs       []string // pre-built SQL function expressions like "ROW_NUMBER() AS rn"
		flags       []string   // parallel to funcs: the flag that produced each
		fargs       [][]string // parallel to funcs: the flag's arguments as typed (result name last)
		registryFns []string // registry aggregate names used, for the dialect check once the frame is known
		orderFns    []string // flags whose value is the row's place in the partition (ranking, offsets, first/last)
		frameFns    []string // flags that aggregate over the frame
		folds       []streamExprSpec // -stream-expr folds: a recursive CTE over the default frame (DFC156)
	}

	clauses := []windowClause{{preceding: -1, following: 0}}
	cur := &clauses[0]

	i := 0
	for i < len(args) {
		// Registry aggregates over the frame (DFC130 unit 2): FIELD [EXTRA] RESULT.
		if d, ok := isWindowRegistryFlag(args[i]); ok {
			n := d.arity()
			if i+n < len(args) {
				extra := ""
				if d.extraArg != "" {
					extra = args[i+2]
				}
				if err := sqlAggNotANumber(d.fn, args[i+1]); err != nil {
					return fmt.Errorf("window %w", err)
				}
				cur.registryFns = append(cur.registryFns, d.fn)
				cur.frameFns = append(cur.frameFns, d.flag)
				cur.funcs = append(cur.funcs, fmt.Sprintf("%s AS %s", d.sql(quoteIdent(args[i+1]), extra), quoteIdent(args[i+n])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+n + 1])
				i += n + 1
			} else {
				i++
			}
			continue
		}
		switch args[i] {
		case "+", "-":
			// "+" is autocli's clause separator (a bare "-" is accepted for
			// older pipelines). Until v4.100.0 only "-" was recognised, so a
			// two-clause window collapsed into one and the second clause's
			// -desc reordered the first (found by the DFC130 unit-0 gate).
			// Clause separator
			clauses = append(clauses, windowClause{preceding: -1, following: 0})
			cur = &clauses[len(clauses)-1]
			i++
		case "-partition":
			if i+1 < len(args) {
				cur.partitionBy = append(cur.partitionBy, args[i+1])
				i += 2
			} else {
				i++
			}
		case "-order":
			if i+1 < len(args) {
				cur.orderBy = append(cur.orderBy, args[i+1])
				i += 2
			} else {
				i++
			}
		case "-desc", "-d":
			cur.desc = true
			i++
		case "+desc", "+d":
			cur.desc = false // autocli's negated bool: ascending
			i++
		case "-preceding":
			if i+1 < len(args) {
				cur.preceding, _ = strconv.Atoi(args[i+1])
				i += 2
			} else {
				i++
			}
		case "-range-preceding":
			if i+1 < len(args) {
				cur.rangeP = args[i+1]
				i += 2
			} else {
				i++
			}
		case "-range-following":
			if i+1 < len(args) {
				cur.rangeF = args[i+1]
				i += 2
			} else {
				i++
			}
		case "-following":
			if i+1 < len(args) {
				cur.following, _ = strconv.Atoi(args[i+1])
				i += 2
			} else {
				i++
			}
		case "-presorted":
			i++ // ignore for SQL
		// Ranking: 1-arg → result
		case "-row-number":
			if i+1 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("ROW_NUMBER() AS %s", quoteIdent(args[i+1])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+2])
				i += 2
			} else {
				i++
			}
		case "-rank":
			if i+1 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("RANK() AS %s", quoteIdent(args[i+1])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+2])
				i += 2
			} else {
				i++
			}
		case "-dense-rank":
			if i+1 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("DENSE_RANK() AS %s", quoteIdent(args[i+1])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+2])
				i += 2
			} else {
				i++
			}
		case "-percent-rank":
			if i+1 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("PERCENT_RANK() AS %s", quoteIdent(args[i+1])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+2])
				i += 2
			} else {
				i++
			}
		// 1-arg result: -count result
		case "-count":
			if i+1 < len(args) {
				cur.frameFns = append(cur.frameFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("COUNT(*) AS %s", quoteIdent(args[i+1])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+2])
				i += 2
			} else {
				i++
			}
		case "-cume-dist":
			if i+1 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("CUME_DIST() AS %s", quoteIdent(args[i+1])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+2])
				i += 2
			} else {
				i++
			}
		case "-count-field":
			if i+2 < len(args) {
				cur.frameFns = append(cur.frameFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("COUNT(%s) AS %s", quoteIdent(args[i+1]), quoteIdent(args[i+2])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+3])
				i += 3
			} else {
				i++
			}
		case "-nth-value":
			if i+3 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("NTH_VALUE(%s, %s) AS %s", quoteIdent(args[i+1]), args[i+2], quoteIdent(args[i+3])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+4])
				i += 4
			} else {
				i++
			}
		// 4-arg: -lag-default/-lead-default field n default result
		case "-lag-default", "-lead-default":
			if i+4 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				sqlFunc := strings.ToUpper(strings.TrimSuffix(args[i][1:], "-default"))
				def := sqlTypedLiteral(windowDefaultLiteral(args[i+3]))
				if sqlColumnKinds[args[i+1]] == "inet" {
					def = sqlLiteralFor(args[i+1], args[i+3]) // DuckDB casts no text to INET implicitly (DFC163)
				}
				cur.funcs = append(cur.funcs, fmt.Sprintf("%s(%s, %s, %s) AS %s", sqlFunc, quoteIdent(args[i+1]), args[i+2], def, quoteIdent(args[i+4])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+5])
				i += 5
			} else {
				i++
			}
		// 2-arg: -ntile n result
		case "-ntile":
			if i+2 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				cur.funcs = append(cur.funcs, fmt.Sprintf("NTILE(%s) AS %s", args[i+1], quoteIdent(args[i+2])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+3])
				i += 3
			} else {
				i++
			}
		case "-stream-expr":
			if i+4 < len(args) {
				cur.folds = append(cur.folds, streamExprSpec{initExpr: args[i+1], everyExpr: args[i+2], finalExpr: args[i+3], result: args[i+4]})
				i += 5
			} else {
				i++
			}
		// 2-arg: -func field result
		case "-sum", "-avg", "-min", "-max", "-first", "-last":
			if i+2 < len(args) {
				if args[i] == "-first" || args[i] == "-last" {
					cur.orderFns = append(cur.orderFns, args[i])
				} else {
					cur.frameFns = append(cur.frameFns, args[i])
				}
				if err := sqlAggNotANumber(args[i][1:], args[i+1]); err != nil {
					return fmt.Errorf("window %w", err)
				}
				sqlFunc := windowSQLFunc(args[i])
				arg := quoteIdent(args[i+1])
				if args[i] == "-sum" {
					arg = sqlSumArg(arg)
				}
				cur.funcs = append(cur.funcs, fmt.Sprintf("%s(%s) AS %s", sqlFunc, arg, quoteIdent(args[i+2])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+3])
				i += 3
			} else {
				i++
			}
		// 3-arg: -lag/-lead field n result
		case "-lag", "-lead":
			if i+3 < len(args) {
				cur.orderFns = append(cur.orderFns, args[i])
				sqlFunc := strings.ToUpper(args[i][1:])
				cur.funcs = append(cur.funcs, fmt.Sprintf("%s(%s, %s) AS %s", sqlFunc, quoteIdent(args[i+1]), args[i+2], quoteIdent(args[i+3])))
				cur.flags = append(cur.flags, args[i])
				cur.fargs = append(cur.fargs, args[i+1:i+4])
				i += 4
			} else {
				i++
			}
		default:
			i++
		}
	}

	// A function whose value is one of its field's values has the
	// field's kind: an inet lag is an inet, cast to text at the output
	// (sqlInetOutput), and a later literal against it is typed by it.
	// Unrecorded, `-lag ip` printed DuckDB's INET struct (DFC163).
	for _, c := range clauses {
		for j, flag := range c.flags {
			switch flag {
			case "-lag", "-lead", "-lag-default", "-lead-default", "-first", "-last", "-nth-value", "-min", "-max":
				fa := c.fargs[j]
				if kind := sqlColumnKinds[fa[0]]; kind != "" {
					sqlColumnKinds[fa[len(fa)-1]] = kind
				}
			default:
				// A registry aggregate over the frame: its result's kind by
				// the registry's own rule, as group-by records it (a -mode or
				// -arg-max of an inet is an inet; DFC163 §7).
				if d, ok := isWindowRegistryFlag(flag); ok && d.hasField {
					fa := c.fargs[j]
					if in := sqlColumnKinds[fa[0]]; in != "" {
						if wt := d.wireType(in); wt != "" {
							sqlColumnKinds[fa[len(fa)-1]] = wt
						}
					}
				}
			}
		}
	}

	// Window adds new columns — ensure existing columns are preserved
	if len(q.selectExprs) == 0 {
		q.selectExprs = append(q.selectExprs, "*")
		q.star = &sqlStar{}
	}

	// Build SQL OVER clauses
	for _, c := range clauses {
		// A fold over the default frame is a recursive CTE that replaces
		// the query (DFC156); the clause's other functions then apply on
		// top. Over any other frame the fold restarts per row — not a
		// recurrence, and not translated.
		if len(c.folds) > 0 {
			if c.preceding != -1 || c.following != 0 || c.rangeP != "" || c.rangeF != "" {
				return fmt.Errorf("window -stream-expr over a bounded frame has no SQL translation (a sliding fold restarts per row, not a recurrence; use generate go)")
			}
			if err := translateWindowFolds(q, c.partitionBy, c.orderBy, c.desc, c.folds); err != nil {
				return err
			}
			q.selectExprs = append(q.selectExprs, "*")
		}
		// The frame is known only now: a bounded start (N PRECEDING or a
		// finite RANGE bound) is what some engines cannot slide over.
		bounded := c.preceding >= 0 || (c.rangeP != "" && c.rangeP != "unbounded")
		for _, fn := range c.registryFns {
			if err := aggDialectRefusal(fn, true, bounded); err != nil {
				return err
			}
		}
		if len(c.orderBy) == 0 {
			whole := c.preceding < 0 && c.following < 0 && c.rangeP == "" && c.rangeF == ""
			needsOrder := len(c.orderFns) > 0 || (len(c.frameFns) > 0 && !whole)
			if needsOrder && q.rangeColumn != "" && (q.columns == nil || slices.Contains(q.columns, q.rangeColumn)) {
				// A `from range` source's arrival order IS its column (DFC156):
				// the one source whose order SQL can name without a sort.
				c.orderBy = []string{q.rangeColumn}
			} else {
				switch {
				case len(c.orderFns) > 0:
					return windowNeedsOrder(c.orderFns[0], "its value is the row's place among the rows as they arrive")
				case len(c.frameFns) > 0 && !whole:
					return windowNeedsOrder(c.frameFns[0], "the frame runs over the rows as they arrive")
				}
			}
		}
		overParts := []string{}
		var overOrder []string

		if len(c.partitionBy) > 0 {
			quoted := make([]string, len(c.partitionBy))
			for j, f := range c.partitionBy {
				quoted[j] = quoteIdent(f)
			}
			overParts = append(overParts, "PARTITION BY "+strings.Join(quoted, ", "))
		}

		if len(c.orderBy) > 0 {
			// A time-width RANGE frame (14d) orders by a time: exec parses a
			// string timestamp column for it (RangeTime), so the SQL casts a
			// column the assembly does not know as a time to the instant
			// type (DuckDB's sniffer no longer makes a DATE of it; DFC147).
			timeRange := false
			for _, b := range []string{c.rangeP, c.rangeF} {
				if _, isTime, err := parseRangeBound(b); b != "" && err == nil && isTime {
					timeRange = true
				}
			}
			quoted := make([]string, len(c.orderBy))
			for j, f := range c.orderBy {
				switch {
				case sqlTimeColumns[f]:
					quoted[j] = sqlTimeColumnRef(f)
				case timeRange:
					quoted[j] = "CAST(" + quoteIdent(f) + " AS " + sqlTimestampType() + ")"
				default:
					quoted[j] = quoteIdent(f)
				}
				quoted[j] = sqlOrderTerm(quoted[j], c.desc)
			}
			overOrder = quoted
			overParts = append(overParts, "ORDER BY "+strings.Join(quoted, ", "))
		} else if len(c.partitionBy) > 0 {
			// A whole-partition frame without -order: order by the partition
			// keys, a no-op (every row of the partition ties) that keeps
			// DuckDB v1.5.0 off its no-ORDER-BY window path, which fails over
			// a CSV read ("CSVReaderSerialize not implemented"; parquet is
			// fine). Valid in every dialect.
			quoted := make([]string, len(c.partitionBy))
			for j, f := range c.partitionBy {
				quoted[j] = quoteIdent(f)
			}
			overOrder = quoted
			overParts = append(overParts, "ORDER BY "+strings.Join(quoted, ", "))
		}

		// Frame clause — only emit if non-default or if aggregate functions present
		frameSQL := buildFrameSQL(c.preceding, c.following)
		if c.rangeP != "" || c.rangeF != "" {
			var err error
			if frameSQL, err = buildRangeFrameSQL(c.rangeP, c.rangeF); err != nil {
				return err
			}
		}
		if frameSQL != "" {
			overParts = append(overParts, frameSQL)
		}

		over := strings.Join(overParts, " ")

		for fi, f := range c.funcs {
			// f is like "ROW_NUMBER() AS rn" — insert OVER before AS
			asIdx := strings.LastIndex(f, " AS ")
			if asIdx < 0 {
				continue
			}
			funcExpr := f[:asIdx]
			alias := f[asIdx:]
			expr := funcExpr + " OVER (" + over + ")"
			if strings.HasPrefix(funcExpr, "AVG(") && sqlDialectCur != dialectDuckDB {
				// A window average is a float in every dialect (sqlAggAvg's
				// rule); the cast encloses the whole window expression.
				expr = "CAST(" + expr + " AS " + sqlFloatType() + ")"
			}
			q.selectExprs = append(q.selectExprs, expr+alias)
			w := sqlWin{flag: c.flags[fi], args: c.fargs[fi], partition: c.partitionBy, order: c.orderBy, desc: c.desc, frame: frameSQL, preceding: c.preceding, following: c.following, rangeP: c.rangeP, rangeF: c.rangeF, orderTerms: overOrder, fn: funcExpr, text: expr + alias}
			if n := len(w.args); n > 0 {
				w.alias = w.args[n-1]
			}
			q.wins = append(q.wins, w)
		}
	}

	// The output keeps the window's order: exec materialises each
	// partition sorted by -order and emits the partitions in turn, so a
	// limit after the window takes those rows. Carry the last clause's
	// partition and order into the query's ORDER BY (an earlier sort is
	// superseded, as it is in exec). Without it DuckDB's LIMIT took
	// whatever rows came first (seen 2026-09-30; it happened to agree).
	if last := clauses[len(clauses)-1]; len(last.orderBy) > 0 {
		var order []string
		for _, f := range last.partitionBy {
			order = append(order, quoteIdent(f))
		}
		for _, f := range last.orderBy {
			o := quoteIdent(f)
			if sqlTimeColumns[f] {
				o = sqlTimeColumnRef(f)
			}
			order = append(order, sqlOrderTerm(o, last.desc))
		}
		q.orderBy = order
	}
	return nil
}

// sqlOrderTerm renders one ORDER BY term with exec's place for a missing
// value, the smallest (CompareAny): first ascending, last descending. The
// engines' defaults put NULL last ascending (DuckDB, Postgres, DataFusion)
// and Postgres puts it first descending, so `sort` and `window -order`
// ordered the rows with a missing key differently (DFC163 §7).
func sqlOrderTerm(expr string, desc bool) string {
	if desc {
		return expr + " DESC NULLS LAST"
	}
	return expr + " ASC NULLS FIRST"
}

func windowSQLFunc(flag string) string {
	switch flag {
	case "-sum":
		return "SUM"
	case "-avg":
		return "AVG"
	case "-min":
		return "MIN"
	case "-max":
		return "MAX"
	case "-first":
		return "FIRST_VALUE"
	case "-last":
		return "LAST_VALUE"
	default:
		return strings.ToUpper(flag[1:])
	}
}

// sqlTypedLiteral renders a typed CLI literal (windowDefaultLiteral) as
// SQL: numbers and booleans bare, strings quoted.
func sqlTypedLiteral(v any) string {
	switch x := v.(type) {
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case bool:
		return strings.ToUpper(strconv.FormatBool(x))
	case string:
		return sqlStringLiteral(x)
	}
	return fmt.Sprint(v)
}

// buildRangeFrameSQL renders a RANGE frame from the CLI's bounds: numbers
// bare, durations as INTERVAL 'N seconds' (DuckDB and Postgres both accept
// it against a TIMESTAMP or DATE order column), "unbounded" and 0 as
// UNBOUNDED / CURRENT ROW.
func buildRangeFrameSQL(rangeP, rangeF string) (string, error) {
	bound := func(s, side string) (string, error) {
		if s == "" {
			return "CURRENT ROW", nil
		}
		v, isTime, err := parseRangeBound(s)
		if err != nil {
			return "", fmt.Errorf("window -range-%s: %w", side, err)
		}
		switch {
		case v < 0:
			return "UNBOUNDED " + strings.ToUpper(side), nil
		case v == 0:
			return "CURRENT ROW", nil
		case isTime:
			return fmt.Sprintf("INTERVAL '%s seconds' %s", strconv.FormatFloat(v, 'f', -1, 64), strings.ToUpper(side)), nil
		}
		return fmt.Sprintf("%s %s", strconv.FormatFloat(v, 'f', -1, 64), strings.ToUpper(side)), nil
	}
	start, err := bound(rangeP, "preceding")
	if err != nil {
		return "", err
	}
	end, err := bound(rangeF, "following")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("RANGE BETWEEN %s AND %s", start, end), nil
}

// windowNeedsOrder is the refusal for a window clause whose result depends
// on row order but has no -order. exec and the go lanes take the rows in
// arrival order (an upstream sort's, or the file's), which SQL cannot see:
// DuckDB made the whole partition the frame instead, 70.25 on every row
// where exec had 40, 48.75, 70.25 (found 2026-10-20 by a pruning case;
// every window case in the gate had -order). A frame unbounded both ways
// is the whole partition in both, so it translates without -order. The
// "has no DIALECT translation" wording is what the dialect lanes of the
// equivalence gate read as a refusal by design.
func windowNeedsOrder(flag, why string) error {
	return fmt.Errorf("window %s without -order has no %s translation (%s, which SQL cannot see): add -order FIELD, or -preceding -1 -following -1 for the whole partition, or use generate go", flag, sqlDialectCur, why)
}

func buildFrameSQL(preceding, following int) string {
	// ssql's default frame is ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT
	// ROW. SQL's default with an ORDER BY is RANGE … CURRENT ROW, which
	// includes the current row's PEERS (rows tied on the order key) — so a
	// running sum or LAST_VALUE over tied order values differed between exec
	// and DuckDB until v4.100.0 (found by the DFC130 unit-0 gate). Always
	// render the frame explicitly.

	var start, end string
	if preceding < 0 {
		start = "UNBOUNDED PRECEDING"
	} else if preceding == 0 {
		start = "CURRENT ROW"
	} else {
		start = fmt.Sprintf("%d PRECEDING", preceding)
	}

	if following < 0 {
		end = "UNBOUNDED FOLLOWING"
	} else if following == 0 {
		end = "CURRENT ROW"
	} else {
		end = fmt.Sprintf("%d FOLLOWING", following)
	}

	return fmt.Sprintf("ROWS BETWEEN %s AND %s", start, end)
}

func translateRename(q *sqlQuery, args []string) error {
	// DuckDB: SELECT * RENAME ("old" AS "new", ...); explicit column list
	// where the engine lacks the modifier (starProjection).
	var renames []sqlPair
	for i := 0; i < len(args); i++ {
		if args[i] == "-as" && i+2 < len(args) {
			renames = append(renames, sqlPair{args[i+1], args[i+2]})
			i += 2
		}
	}
	for _, r := range renames {
		// A column's kind follows its name: a renamed inet column still
		// needs its output cast, a renamed int its checked arithmetic.
		if k, ok := sqlColumnKinds[r.col]; ok {
			sqlColumnKinds[r.val] = k
			delete(sqlColumnKinds, r.col)
		}
	}
	if len(renames) > 0 {
		sel, err := starProjection(q.columns, nil, nil, renames, "rename")
		if err != nil {
			return err
		}
		q.selectExprs = append(q.selectExprs, sel)
		q.star = &sqlStar{rename: renames}
	}
	return nil
}

func translateCast(q *sqlQuery, args []string) error {
	// DuckDB: SELECT * REPLACE (CAST("field" AS TYPE) AS "field", ...)
	// -invalid missing: a value that cannot be converted becomes NULL —
	// TRY_CAST, where the engine has it. Plain CAST is already strict.
	castFn := "CAST"
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-invalid" && args[i+1] == "missing" {
			switch sqlDialectCur {
			case dialectDuckDB:
				castFn = "TRY_CAST"
			case dialectDataFusion:
				castFn = "try_cast"
			default:
				return dialectRefuse("cast -invalid missing", "Postgres has no TRY_CAST")
			}
		}
	}
	// -format COL PATTERN: the field parses through strptime (DFC147 §7.2);
	// -type COL time is implied.
	formats := timeFormatsFromArgs(args)
	args = append([]string(nil), args...)
	for _, col := range slices.Sorted(maps.Keys(formats)) {
		if !containsTypeFor(args, col) {
			args = append(args, "-type", col, "time")
		}
	}
	var replacements []sqlPair
	for i := 0; i < len(args); i++ {
		if args[i] == "-type" && i+2 < len(args) {
			field, typeName := args[i+1], args[i+2]
			sqlType := mapTypeToSQL(typeName)
			kindBefore := sqlColumnKinds[field] // the cast below updates it
			if ft, err := ssql.ParseFieldType(typeName); err == nil {
				sqlColumnKinds[field] = ft.String()
				delete(sqlTextTimeColumns, field) // the cast makes it a real timestamp
				if ft == ssql.FieldTypeTime {
					sqlTimeColumns[field] = true
				} else {
					delete(sqlTimeColumns, field)
				}
			}
			expr := fmt.Sprintf("%s(%s AS %s)", castFn, quoteIdent(field), sqlType)
			if pattern := formats[field]; pattern != "" {
				if !ssql.IsStrftime(pattern) {
					return fmt.Errorf("cast -format %s: a Go layout has no SQL translation — write the pattern as strftime (%%d/%%m/%%Y)", field)
				}
				sqlNeedsZone = true
				expr = sqlStrptime(quoteIdent(field), pattern)
			}
			if ft, err := ssql.ParseFieldType(typeName); err == nil && (ft == ssql.FieldTypeInt || ft == ssql.FieldTypeInt128) && strings.HasPrefix(kindBefore, "decimal:") {
				// A decimal to an integer truncates toward zero, as a float
				// does; trunc of a DECIMAL is exact, no DOUBLE detour (DFC155 E).
				expr = fmt.Sprintf("%s(trunc(%s) AS %s)", castFn, quoteIdent(field), sqlType)
			} else if err == nil && (ft == ssql.FieldTypeInt || ft == ssql.FieldTypeInt128) && kindBefore != "int" && kindBefore != "int128" {
				// ssql's float → int TRUNCATES (2.9 → 2, as Go and pandas do);
				// SQL's CAST rounds (DuckDB and Postgres give 3). Truncate
				// explicitly — except from a column already known to be an
				// int, where a detour through DOUBLE would corrupt values
				// past 2^53 (DFC133: found re-testing cast).
				expr = fmt.Sprintf("%s(trunc(%s(%s AS %s)) AS %s)", castFn, castFn, quoteIdent(field), sqlFloatType(), sqlType)
			}
			if ft, err := ssql.ParseFieldType(typeName); err == nil && ft.IsDecimal() {
				expr = sqlToDecimal(castFn, quoteIdent(field), sqlDecimalExactKind(kindBefore), ft.Scale())
			}
			if ft, err := ssql.ParseFieldType(typeName); err == nil && ft == ssql.FieldTypeString && kindBefore == "time" {
				expr = sqlTimeText(sqlTimeColumnRef(field))
			}
			if kindBefore == "inet" {
				// An inet casts to its text (abbrev on Postgres, whose ::text
				// adds /32) and to nothing else (DFC162).
				// ssql:domain fixed: casts from an inet
				switch ft, _ := ssql.ParseFieldType(typeName); ft {
				case ssql.FieldTypeString:
					expr = sqlInetText(quoteIdent(field))
				case ssql.FieldTypeInet:
				default:
					return fmt.Errorf("cast %s to %s: an inet has no number or truth value (ipint(x) in -set-expr is its address as an integer)", field, typeName)
				}
			}
			replacements = append(replacements, sqlPair{field, expr})
			i += 2
		}
	}
	if len(replacements) > 0 {
		sel, err := starProjection(q.columns, nil, replacements, nil, "cast")
		if err != nil {
			return err
		}
		q.selectExprs = append(q.selectExprs, sel)
		q.star = &sqlStar{replace: replacements}
	}
	return nil
}

func translateUpdate(q *sqlQuery, args []string) error {
	// DuckDB: SELECT * REPLACE (CASE WHEN cond THEN val ELSE "field" END AS "field")
	// Parse: -if field op val -set field val [-set-expr field expr ...]
	// Multiple -if groups create chained CASE WHEN ... WHEN ... ELSE ... END

	// First pass: collect all target fields and their condition/value pairs.
	// valueSQL is an already-rendered SQL expression (literal or translated
	// -set-expr), inserted verbatim into THEN/ELSE.
	type assignment struct {
		clause   int      // clause index: its conditions come from clauseGroups once the clause is complete
		conds    []string // filled at CASE-build time: own group + first-match-wins guards
		field    string
		valueSQL string
		kind     string // the value's kind when the translator can see it ("int"), else ""
	}
	var assignments []assignment
	var reads []string // every field the update reads: none may be one it creates (checked below)
	var currentConds []string
	currentNot := false
	// clauseConds is the clause's condition group as the CASE arm sees
	// it: the AND of its conditions, or NOT (…) of that under -not.
	// update is first-match-wins: a clause applies only to rows no EARLIER
	// clause matched. So every arm carries NOT(earlier clause) for each
	// preceding conditional clause; an unconditional clause after those
	// (the else) becomes conditional on none of them having matched. The
	// CASE built per field below cannot express this on its own, because a
	// field set only in a later clause has no WHEN arm for the earlier ones.
	var clauseGroups []string // per clause index: its own condition group ANDed ("" = unconditional)
	clauseIdx := 0
	clauseConds := func() []string {
		if !currentNot || len(currentConds) == 0 {
			return append([]string{}, currentConds...)
		}
		return []string{sqlNot(strings.Join(currentConds, " AND "))}
	}
	closeClause := func() {
		clauseGroups = append(clauseGroups, strings.Join(clauseConds(), " AND "))
		currentConds = nil
		currentNot = false
		clauseIdx++
	}

	clauseParams, err := sqlClauseParams(args, "+", "-") // the separators the clause walk below knows
	if err != nil {
		return fmt.Errorf("update: %w", err)
	}
	i := 0
	for i < len(args) {
		switch args[i] {
		case "-not":
			currentNot = true
			i++
		case "-param", "-p":
			i += 4 // read by sqlClauseParams
		case "-if-field", "+if-field":
			if i+3 >= len(args) {
				return fmt.Errorf("incomplete -if-field condition in update")
			}
			cond := translateFieldCondition(args[i+1], args[i+2], args[i+3])
			if args[i][0] == '+' {
				cond = sqlNot(cond)
			}
			currentConds = append(currentConds, cond)
			reads = append(reads, args[i+1], args[i+3])
			i += 4
		case "-set-field":
			// The target takes the source column's value; an absent source
			// is a NULL, which the CASE's ELSE preserves for unmatched rows.
			if i+2 >= len(args) {
				return fmt.Errorf("incomplete -set-field in update")
			}
			assignments = append(assignments, assignment{
				clause:   clauseIdx,
				field:    args[i+1],
				valueSQL: quoteIdent(args[i+2]),
				kind:     sqlColumnKinds[args[i+2]],
			})
			reads = append(reads, args[i+2])
			i += 3
		case "-if", "-i", "+if", "+i":
			if i+3 >= len(args) {
				return fmt.Errorf("incomplete -if condition in update")
			}
			cond := translateCondition(args[i+1], args[i+2], args[i+3])
			if args[i][0] == '+' {
				cond = sqlNot(cond) // ssql negation: true for an absent value (DFC128 §6g; update missed it — DFC133)
			}
			currentConds = append(currentConds, cond)
			reads = append(reads, args[i+1])
			i += 4
		case "-if-expr", "-x", "+if-expr", "+x":
			if i+1 >= len(args) {
				return fmt.Errorf("incomplete -if-expr in update")
			}
			cond, err := exprToSQLParams(args[i+1], clauseParams[clauseIdx])
			if err != nil {
				return fmt.Errorf("update -if-expr: %w", err)
			}
			if args[i][0] == '+' {
				cond = sqlNot(cond) // ssql negation: true for an absent value (DFC128 §6g; update missed it — DFC133)
			}
			currentConds = append(currentConds, cond)
			reads = append(reads, exprFieldRefs(args[i+1])...)
			i += 2
		case "-set", "-s":
			if i+2 >= len(args) {
				return fmt.Errorf("incomplete -set in update")
			}
			valueSQL, kind := sqlSetLiteral(args[i+1], args[i+2])
			assignments = append(assignments, assignment{
				clause:   clauseIdx,
				field:    args[i+1],
				valueSQL: valueSQL,
				kind:     kind,
			})
			i += 3
		case "-set-expr", "-e":
			if i+2 >= len(args) {
				return fmt.Errorf("incomplete -set-expr in update")
			}
			valueSQL, kind, err := exprToSQLKind(args[i+2], clauseParams[clauseIdx])
			if err != nil {
				return fmt.Errorf("update -set-expr: %w", err)
			}
			// A time-valued expression (date_trunc, date_add, tz, now, a
			// time column) makes the column a time for later stages'
			// bucket()/calendar functions (DFC147).
			if exprResultIsTime(args[i+2]) {
				sqlColumnKinds[args[i+1]] = "time"
				sqlTimeColumns[args[i+1]] = true
				delete(sqlTextTimeColumns, args[i+1])
			}
			reads = append(reads, exprFieldRefs(args[i+2])...)
			assignments = append(assignments, assignment{
				clause:   clauseIdx,
				field:    args[i+1],
				valueSQL: valueSQL,
				kind:     kind,
			})
			i += 3
		case "-set-bucket", "-b":
			// The flag spelling of -set-expr FIELD 'bucket(SOURCE, "WIDTH")'.
			if i+3 >= len(args) {
				return fmt.Errorf("incomplete -set-bucket in update")
			}
			se, err := bucketSetExpr(args[i+1], args[i+2], args[i+3])
			if err != nil {
				return err
			}
			valueSQL, err := exprToSQLParams(se.expression, clauseParams[clauseIdx])
			if err != nil {
				return fmt.Errorf("update -set-bucket: %w", err)
			}
			assignments = append(assignments, assignment{
				clause:   clauseIdx,
				field:    se.field,
				valueSQL: valueSQL,
			})
			reads = append(reads, args[i+2])
			i += 4
		case "+", "-":
			// Clause separator (autocli's "+"; a bare "-" from older pipelines):
			// the next clause applies only where this one did not. Until
			// 2026-10-20 only "-" was known here, so `update -if … -set name X
			// + -set name Y` folded the else into the first clause's CASE
			// and DuckDB never applied Y (found by the conditional-new-column
			// else case; the where translator knew "+" all along).
			closeClause()
			i++
		default:
			i++
		}
	}
	closeClause()

	// Every assignment sees the row as it entered (`ssql conventions
	// -category evaluation`): a field this update creates is unknown to
	// its own conditions and expressions, and exec, record and typed stop
	// on it. One SELECT list is the wrong shape to say so: DuckDB resolves
	// an earlier select-list alias (`SELECT *, 100 AS t, t + 1 AS u` gave
	// u = 101 where exec reports t unknown; found 2026-10-31), Postgres
	// and DataFusion fail in their own words.
	if q.columns != nil {
		for _, name := range reads {
			if slices.Contains(q.columns, name) {
				continue
			}
			for _, a := range assignments {
				if a.field == name {
					return updateCreatedHereError(name, q.columns)
				}
			}
		}
	}

	// Group assignments by target field to build a single CASE expression per field
	fieldCases := make(map[string][]assignment)
	var fieldOrder []string
	for _, a := range assignments {
		if _, seen := fieldCases[a.field]; !seen {
			fieldOrder = append(fieldOrder, a.field)
		}
		fieldCases[a.field] = append(fieldCases[a.field], a)
	}

	var replacements []sqlPair
	var additions []string
	resultKinds := map[string]string{} // read by later stages, so recorded after every value here is rendered against the input's kinds
	for _, field := range fieldOrder {
		cases := fieldCases[field]
		// `* REPLACE` requires the column to exist; a NEW field (exec creates
		// it) must be an added select expression instead. Only decidable when
		// column tracking is live — unknown schema assumes the column exists.
		isNew := q.columns != nil && !slices.Contains(q.columns, field)

		// Conditional sets become WHEN arms; an unconditional set becomes the
		// ELSE (last one wins). No conditionals at all → plain value, since
		// `CASE ELSE x END` (no WHEN) is a SQL syntax error.
		// A clause applies only to rows no EARLIER clause matched. CASE
		// gives that for free when every earlier clause has an arm for this
		// field; for an earlier conditional clause that does NOT set the
		// field, the arm carries NOT(that clause) explicitly, so a field set
		// only in a later or else clause is not set on rows an earlier
		// clause claimed.
		var whens []assignment
		elseSQL := quoteIdent(field) // default: preserve original value
		covered := map[int]bool{}
		for _, c := range cases {
			// The clause's own conditions, read AFTER the clause was fully
			// parsed: an -if-expr written after the -set it guards used to
			// be missed (found 2026-09-22 by the -param-field probes).
			var conds []string
			if c.clause < len(clauseGroups) && clauseGroups[c.clause] != "" {
				conds = append(conds, clauseGroups[c.clause])
			}
			for k := 0; k < c.clause && k < len(clauseGroups); k++ {
				if !covered[k] && clauseGroups[k] != "" {
					conds = append(conds, sqlNot(clauseGroups[k]))
				}
			}
			covered[c.clause] = true
			c.conds = conds
			if len(c.conds) > 0 {
				whens = append(whens, c)
			} else {
				elseSQL = c.valueSQL
			}
		}
		if isNew && elseSQL == quoteIdent(field) {
			// No ELSE: some row gets no value. exec leaves the field ABSENT
			// there (DFC124 §3); SQL columns are rectangular, so there is no
			// faithful translation. With an ELSE — an unconditional clause
			// sets the field and every clause before it does too — every
			// row has a value and the CASE is exact (until 2026-10-20 any
			// WHEN arm on a new field was refused, that shape included).
			return fmt.Errorf("update: new field %q is set only under a condition (absent on the other rows), which has no SQL translation: give it an unconditional value in a final clause (+ -set %s VALUE), or use generate go", field, field)
		}
		exprSQL := elseSQL
		if len(whens) > 0 {
			var sb strings.Builder
			sb.WriteString("CASE")
			for _, c := range whens {
				sb.WriteString(" WHEN " + strings.Join(c.conds, " AND ") + " THEN " + c.valueSQL)
			}
			sb.WriteString(" ELSE " + elseSQL + " END")
			exprSQL = sb.String()
		}
		// The column has a kind when every value it can take shares it:
		// each assignment's, and its own where a row keeps it. "int"
		// selects DataFusion's checked arithmetic (sqlCheckedIntArith);
		// "inet" the output cast and the refusals (DFC162).
		var values []string
		if elseSQL == quoteIdent(field) {
			values = append(values, sqlColumnKinds[field])
		}
		for _, c := range cases {
			values = append(values, c.kind)
		}
		kind := ""
		if len(values) > 0 {
			kind = values[0]
		}
		for _, k := range values[1:] {
			if k != kind {
				kind = ""
			}
		}
		resultKinds[field] = kind
		if isNew {
			additions = append(additions, fmt.Sprintf("%s AS %s", exprSQL, quoteIdent(field)))
			q.assigns = append(q.assigns, sqlAssign{name: field, text: exprSQL})
		} else {
			replacements = append(replacements, sqlPair{field, exprSQL})
		}
	}

	switch {
	case len(replacements) > 0:
		sel, err := starProjection(q.columns, nil, replacements, nil, "update")
		if err != nil {
			return err
		}
		q.selectExprs = append(q.selectExprs, sel)
		q.star = &sqlStar{replace: replacements}
	case len(additions) > 0:
		q.selectExprs = append(q.selectExprs, "*")
		q.star = &sqlStar{}
	}
	q.selectExprs = append(q.selectExprs, additions...)
	for field, kind := range resultKinds {
		switch {
		case kind == "int", kind == "inet":
			sqlColumnKinds[field] = kind
		case sqlColumnKinds[field] == "int", sqlColumnKinds[field] == "inet":
			delete(sqlColumnKinds, field) // overwritten with a value the translator cannot type: the claim is stale
		}
	}
	return nil
}

func mapTypeToSQL(typeName string) string {
	if base, scale := ssql.ParseWireType(typeName); base == "decimal" && scale >= 0 {
		return sqlDecimalType(scale)
	}
	// ssql:domain scalar
	switch strings.ToLower(typeName) {
	case "int", "integer", "int64":
		return "BIGINT"
	case "int128", "hugeint":
		return sqlInt128Type()
	case "float", "float64", "double", "number":
		return sqlFloatType()
	case "string", "str", "text":
		return sqlStringType()
	case "bool", "boolean":
		return "BOOLEAN"
	case "time", "timestamp", "datetime":
		return sqlTimestampType()
	case "date":
		return "DATE"
	case "inet":
		return sqlInetType()
	default:
		return strings.ToUpper(typeName)
	}
}

func translateInclude(q *sqlQuery, args []string) error {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			q.selectExprs = append(q.selectExprs, quoteIdent(arg))
			q.includeCols = append(q.includeCols, arg)
		}
	}
	return nil
}

func translateExclude(q *sqlQuery, args []string) error {
	// DuckDB and DataFusion: SELECT * EXCLUDE (col1, col2); Postgres
	// needs the surviving columns spelled out (starProjection).
	var cols []string
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			cols = append(cols, arg)
		}
	}
	if len(cols) > 0 {
		sel, err := starProjection(q.columns, cols, nil, nil, "exclude")
		if err != nil {
			return err
		}
		q.selectExprs = append(q.selectExprs, sel)
		q.star = &sqlStar{exclude: cols}
	}
	return nil
}

func renderSQL(q *sqlQuery) string {
	var sb strings.Builder

	// Comment with original pipeline
	if len(q.comments) > 0 {
		sb.WriteString(fmt.Sprintf("-- Generated by ssql generate sql (dialect: %s)\n", sqlDialectCur))
		sb.WriteString("-- Pipeline:\n")
		for _, c := range q.comments {
			sb.WriteString("--   " + c + "\n")
		}
		// The outer generate sql -optimise passes the pipeline as typed
		// and the rules that rewrote it (optimiseThenSQL).
		if note := os.Getenv(optimiseNoteEnv); note != "" {
			sb.WriteString("--\n")
			for _, line := range strings.Split(note, "\n") {
				sb.WriteString(strings.TrimRight("-- "+line, " ") + "\n")
			}
		}
		sb.WriteString("\n")
	}
	renderZonePrologue(&sb)
	renderPGPrologue(&sb)

	if q.copyTo != "" {
		body := renderSelect(q)
		if q.copyGuard != "" {
			// A filter over a subquery keeps its rows' order on DuckDB
			// (its Order Preservation page: WHERE and subqueries).
			body = "SELECT *\nFROM (\n" + body + "\n) __copy\nWHERE " + q.copyGuard
		}
		sb.WriteString("COPY (\n" + body + "\n) " + q.copyTo + "\n;\n")
		return sb.String()
	}
	sb.WriteString(renderSelect(q))
	sb.WriteString("\n;\n")
	return sb.String()
}

// renderSelect renders the accumulated query as a SELECT statement (no
// pipeline comments, no trailing semicolon) so it can also serve as a
// subquery body for wrapAsSubquery.
func renderSelect(q *sqlQuery) string {
	var sb strings.Builder

	// SELECT
	sel := "*"
	if len(q.selectExprs) > 0 {
		sel = strings.Join(q.selectExprs, ", ")
	}
	if q.distinct {
		sel = "DISTINCT " + sel
	}
	sb.WriteString("SELECT " + sel + "\n")

	// FROM
	if q.fromClause != "" {
		sb.WriteString("FROM " + q.fromClause + "\n")
	}

	// JOINs
	for _, j := range q.joins {
		sb.WriteString(j + "\n")
	}

	// WHERE
	if len(q.whereClauses) > 0 {
		sb.WriteString("WHERE " + strings.Join(q.whereClauses, " AND ") + "\n")
	}

	// GROUP BY
	if len(q.groupBy) > 0 {
		sb.WriteString("GROUP BY " + strings.Join(q.groupBy, ", ") + "\n")
	}

	// ORDER BY
	if len(q.orderBy) > 0 {
		sb.WriteString("ORDER BY " + strings.Join(q.orderBy, ", ") + "\n")
	}

	// LIMIT
	if q.limit != "" {
		sb.WriteString("LIMIT " + q.limit + "\n")
	}

	// OFFSET
	if q.offset != "" {
		sb.WriteString("OFFSET " + q.offset + "\n")
	}

	return strings.TrimRight(sb.String(), "\n")
}

// --- SQL helpers ---

func sqlOperator(op string) string {
	switch op {
	case "eq":
		return "="
	case "ne":
		return "!="
	case "gt":
		return ">"
	case "ge":
		return ">="
	case "lt":
		return "<"
	case "le":
		return "<="
	case "contains", "startswith", "endswith":
		return "LIKE"
	case "regex":
		return "REGEXP"
	default:
		return "="
	}
}

// parquetSourceArgs splits a from parquet stage's arguments into its
// files and its -columns, by arity (a copy of the command's grammar,
// DFC115 legacy exception). -columns was missing from the shared table,
// so `from parquet F -columns a` read `a` as a second file and the query
// used read_csv over all three (found 2026-10-11).
func parquetSourceArgs(args []string) (files, columns []string) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			return
		case a == cf.ArgFlag && i+1 < len(args):
			files = append(files, args[i+1])
			i++
		case (a == "-columns" || a == "-c") && i+1 < len(args):
			columns = append(columns, args[i+1])
			i++
		case a == "-tz" && i+1 < len(args):
			sqlZone = args[i+1] // the pipeline's zone, materialised by the source (DFC147 §5.7)
			i++
		case strings.HasPrefix(a, "-"):
		default:
			files = append(files, a)
		}
	}
	return
}

// translateParquetSource is the FROM for Parquet files. One plain file is
// read by name, as before. Several, a pattern (DuckDB expands it when the
// query runs, as the command does), or a path under a key=value directory
// go through read_parquet with hive_partitioning off: ssql derives no
// partition columns, and DuckDB's auto-detection added one only its lane
// had — `part/type=X/f.parquet` grew a `type` column (found 2026-10-11).
// -columns becomes the projection, in the order given.
func translateParquetSource(q *sqlQuery, files, columns []string) error {
	if len(files) == 0 {
		return fmt.Errorf("from parquet requires a file argument")
	}
	plain := len(files) == 1 && !strings.ContainsAny(files[0], "*?[")
	var src string
	switch {
	case plain && (sqlDialectCur != dialectDuckDB || !strings.Contains(files[0], "=")):
		var err error
		if src, err = dialectSource(files[0]); err != nil {
			return err
		}
	case sqlDialectCur != dialectDuckDB:
		return dialectRefuse("from parquet over several files or a pattern", "needs DuckDB's read_parquet")
	default:
		quoted := make([]string, len(files))
		for i, f := range files {
			if strings.Contains(f, "**") && !ssql.IsHTTPURL(f) {
				return fmt.Errorf("%s: recursive ** is not supported — name each directory level with *", f)
			}
			quoted[i] = quoteFile(f)
		}
		src = "read_parquet([" + strings.Join(quoted, ", ") + "], hive_partitioning=false)"
	}
	if len(columns) > 0 {
		idents := make([]string, len(columns))
		for i, c := range columns {
			idents[i] = quoteIdent(c)
		}
		src = "(SELECT " + strings.Join(idents, ", ") + " FROM " + src + ")"
		q.columns = append([]string(nil), columns...)
	} else {
		// Seed column tracking from the file's own schema, as a CSV header
		// does (delimHeader): without it the assembly assumed every column
		// exists, and `update -set-field who name` on a parquet source
		// became `* REPLACE (… AS who)`, which DuckDB rejects for a column
		// the file lacks — and a conditional set of a new column slipped
		// past the refusal below it (found 2026-10-20). The first literal
		// local file's schema stands for all: the command checks they agree.
		for _, f := range files {
			if strings.ContainsAny(f, "*?[") || ssql.IsHTTPURL(f) {
				continue
			}
			if names, _, err := parquetSchemaFields(f); err == nil {
				q.columns = names
			}
			break
		}
	}
	q.fromClause = src
	q.source = &sqlSource{format: "parquet", files: files, columns: columns}
	return nil
}

// translateCatalogSource is the FROM for a catalog whose pruned shards are
// all local Parquet files (DFC149 §4.6). ssql expands and prunes the
// catalog as the SQL is generated — the -if filters are what the
// optimiser lifts out of a where on a metadata column — so the SQL names
// the surviving files and DuckDB never re-prunes. A -hive layout whose
// metadata is the path's keys alone uses DuckDB's own partition
// derivation, with autocast off so the keys are VARCHAR as ssql's are;
// any other metadata (a catalog's own columns, -shard-field) is a literal
// per file, UNION ALL, in the order the records carry it. Metadata
// columns are registered as text so a where literal on one is quoted.
// Refused: a shard on another host or in another format (the SQL reads
// local Parquet by name), `--` pushdown (ssql runs on the shard),
// -catalog-used (a side effect the SQL cannot have), a catalog that
// prunes to nothing (the SQL would have no columns).
func translateCatalogSource(q *sqlQuery, args []string) error {
	var file, shardField string
	var hive bool
	var filters []ssql.CatalogFilter
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return fmt.Errorf("from catalog -- has no SQL equivalent — the pushdown runs ssql on each shard; use generate go")
		case (a == "-if" || a == "-i" || a == "+if" || a == "+i") && i+3 < len(args):
			filters = append(filters, ssql.CatalogFilter{Field: args[i+1], Operator: args[i+2], Value: args[i+3], Negated: a[0] == '+'})
			i += 3
		case a == "-hive":
			hive = true
		case a == "-shard-field" && i+1 < len(args):
			shardField = args[i+1]
			i++
		case a == "-catalog-used":
			return fmt.Errorf("from catalog -catalog-used has no SQL equivalent — the SQL names the files it reads; drop the flag or use generate go")
		case a == "-tz" && i+1 < len(args):
			sqlZone = args[i+1] // the pipeline's zone, materialised by the source (DFC147 §5.7)
			i++
		case (a == "-remote-bin" || a == "-shard-order" || a == "-shard-concurrency") && i+1 < len(args):
			i++ // how the shards would be run; the SQL reads the files
		case strings.HasPrefix(a, "-") || strings.HasPrefix(a, "+"):
		case file == "":
			file = a
		}
	}
	if file == "" {
		return fmt.Errorf("from catalog requires a catalog file (or, with -hive, a glob)")
	}
	if sqlDialectCur != dialectDuckDB {
		return dialectRefuse("from catalog", "needs DuckDB's read_parquet")
	}
	entries, err := ssql.LoadCatalog(file, hive, filters)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return fmt.Errorf("from catalog %s: no shard survives the -if pruning — the SQL would read nothing", file)
	}
	keysOnly := hive && shardField == ""
	var names [][]string
	var fileCols []map[string]bool
	for _, e := range entries {
		if !ssql.IsLocalHost(e.Host) {
			return fmt.Errorf("from catalog %s: shard %s:%s is on another host — SQL reads local files only; use generate go", file, e.Host, e.Path)
		}
		if f := ssql.CatalogEntryFormat(e); f != "parquet" {
			return fmt.Errorf("from catalog %s: shard %s is read as %s — SQL reads Parquet shards only; use generate go", file, e.Path, f)
		}
		// The file's own columns: a hive key among them is the error the
		// shard reader raises on its first record; a catalog column among
		// them takes the metadata value in place, as the records do.
		cols, _, err := parquetSchemaFields(e.Path)
		if err != nil {
			return fmt.Errorf("from catalog %s: shard %s: %w", file, e.Path, err)
		}
		has := make(map[string]bool, len(cols))
		for _, c := range cols {
			has[c] = true
		}
		for _, k := range e.HiveKeys {
			if has[k] {
				return fmt.Errorf("from catalog %s: shard %s: partition key %q is also a column of the file — rename one of them", file, e.Path, k)
			}
		}
		fileCols = append(fileCols, has)
		n, _ := ssql.CatalogRecordMetadata(e, shardField)
		names = append(names, n)
		if !slices.Equal(n, e.HiveKeys) {
			keysOnly = false
		}
		for _, k := range n {
			sqlColumnKinds[k] = "string"
		}
	}
	if keysOnly {
		quoted := make([]string, len(entries))
		for i, e := range entries {
			quoted[i] = quoteFile(e.Path)
		}
		q.fromClause = "read_parquet([" + strings.Join(quoted, ", ") + "], hive_partitioning=true, hive_types_autocast=false)"
		return nil
	}
	parts := make([]string, len(entries))
	for i, e := range entries {
		_, values := ssql.CatalogRecordMetadata(e, shardField)
		var replaced, added []string
		for j, k := range names[i] {
			lit := "'" + escapeSQL(values[j]) + "' AS " + quoteIdent(k)
			if fileCols[i][k] {
				replaced = append(replaced, lit)
			} else {
				added = append(added, lit)
			}
		}
		cols := []string{"*"}
		if len(replaced) > 0 {
			cols[0] = "* REPLACE (" + strings.Join(replaced, ", ") + ")"
		}
		cols = append(cols, added...)
		parts[i] = "SELECT " + strings.Join(cols, ", ") + " FROM read_parquet(" + quoteFile(e.Path) + ", hive_partitioning=false)"
	}
	if len(parts) == 1 {
		q.fromClause = "(" + parts[0] + ")"
		return nil
	}
	q.fromClause = "(" + strings.Join(parts, " UNION ALL ") + ")"
	return nil
}

func quoteFile(path string) string {
	return "'" + escapeSQL(path) + "'"
}

// duckReadCSV renders DuckDB's read_csv for files ssql wrote or read as
// RFC 4180 delimited text, with the dialect PINNED: quote and escape are
// the double quote and the delimiter is known. Left to its sniffer, DuckDB
// took an apostrophe in a cell (`'; DROP TABLE t; --`) as the quote
// character and merged two rows into one (found by the injection fuzz,
// 2026-09-22). Types are still inferred. extra is appended verbatim
// (`parallel=false` for an ordered read).
func duckReadCSV(files []string, delim byte, extra string) string {
	quoted := make([]string, len(files))
	for i, f := range files {
		quoted[i] = quoteFile(f)
	}
	src := quoted[0]
	if len(quoted) > 1 {
		src = "[" + strings.Join(quoted, ", ") + "]"
	}
	// The same inference ssql's reader applies — int, float, bool, else
	// text (DFC133): DuckDB's sniffer would also make a DATE or TIMESTAMP
	// of a date-looking column, which ssql never does without -type, and
	// a later cast -format / strptime of that column then met a DATE
	// (DFC147). A -type or sidecar still names the exact type in types={}.
	opts := `header=true, quote='"', escape='"', delim=',', auto_type_candidates=['BIGINT', 'DOUBLE', 'BOOLEAN', 'VARCHAR']`
	if delim == '\t' {
		opts = `header=true, quote='"', escape='"', delim='\t', auto_type_candidates=['BIGINT', 'DOUBLE', 'BOOLEAN', 'VARCHAR']`
	}
	if extra != "" {
		opts += ", " + extra
	}
	return fmt.Sprintf("read_csv(%s, %s)", src, opts)
}

// coalesceEmptyCells is `from -empty zero` in SQL: the engine reads an
// empty cell as NULL, so each numeric and boolean column (the sampled
// or declared kinds) is COALESCEd to its zero in a projection over the
// source. A text column is "" to ssql either way and is left alone. An
// explicit column list rather than `* REPLACE`, which Postgres lacks.
func coalesceEmptyCells(src string, columns []string) string {
	zero := map[string]string{}
	for _, p := range emptyZeroDefaults(columns) {
		zero[p.col] = p.val
	}
	cols := make([]string, 0, len(columns))
	for _, c := range columns {
		id := quoteIdent(c)
		if v, ok := zero[c]; ok {
			cols = append(cols, "COALESCE("+id+", "+v+") AS "+id)
		} else {
			cols = append(cols, id)
		}
	}
	return sqlSubquery("(SELECT " + strings.Join(cols, ", ") + " FROM " + src + ")")
}

// emptyZeroDefaults is -empty zero's default per column: 0 for a number,
// FALSE for a bool; a string or time column keeps its absent cells.
func emptyZeroDefaults(columns []string) []sqlPair {
	var out []sqlPair
	for _, c := range columns {
		kind := sqlColumnKinds[c]
		if base, _ := ssql.ParseWireType(kind); base == "decimal" {
			kind = "decimal"
		}
		// ssql:domain numeric+bool
		switch kind {
		case "int", "float", "int128", "decimal":
			out = append(out, sqlPair{c, "0"})
		case "bool":
			out = append(out, sqlPair{c, "FALSE"})
		}
	}
	return out
}

// withSampledWideColumns adds the source columns the sampler typed int128
// (a literal past int64; sqlColumnKinds was seeded from this file) to the
// declared types, so the engine reads them as HUGEINT where its own
// sniffer would make them DOUBLE (DFC155 C). An explicit -type wins.
// rustSourceSchema is the declared schema a Rust reader takes for a
// delimited source: every header column with its ssql kind (the sampled
// kind, a -type or sidecar declaration on top) — or nil, letting
// DataFusion infer, when nothing is declared and no column holds an
// integer past int64. A partial schema is not an option: the reader
// takes all of the columns or none.
func rustSourceSchema(cols []string, overrides map[string]string) []sqlPair {
	if !sqlForRust || len(cols) == 0 || len(withSampledWideColumns(overrides)) == 0 {
		return nil
	}
	schema := make([]sqlPair, 0, len(cols))
	for _, c := range cols {
		kind := sqlColumnKinds[c]
		if kind == "" {
			kind = "string"
		}
		// A time stays a time: the reader takes it as text and the
		// program casts it with to_timestamp (rustGen.source), which
		// honours each value's offset. Read as text alone, a sort or a
		// comparison ordered the spelling (DFC163 §7).
		schema = append(schema, sqlPair{c, kind})
	}
	return schema
}

func withSampledWideColumns(overrides map[string]string) map[string]string {
	var out map[string]string
	for col, kind := range sqlColumnKinds {
		if kind != "int128" {
			continue
		}
		if _, declared := overrides[col]; declared {
			continue
		}
		if out == nil {
			out = make(map[string]string, len(overrides)+1)
			maps.Copy(out, overrides)
		}
		out[col] = "int128"
	}
	if out == nil {
		return overrides
	}
	return out
}

// duckTypesOption renders -type / sidecar overrides as read_csv's
// types={'col': 'TYPE', …} option (sorted; "" when none).
func duckTypesOption(overrides map[string]string) string {
	if len(overrides) == 0 {
		return ""
	}
	cols := slices.Sorted(maps.Keys(overrides))
	parts := make([]string, 0, len(cols))
	for _, c := range cols {
		parts = append(parts, fmt.Sprintf("'%s': '%s'", escapeSQL(c), duckColumnType(overrides[c])))
	}
	return "types={" + strings.Join(parts, ", ") + "}"
}

// duckColumnType is DuckDB's type for an ssql type name (json refused
// upstream).
func duckColumnType(typeName string) string {
	if base, scale := ssql.ParseWireType(typeName); base == "decimal" && scale >= 0 {
		return fmt.Sprintf("DECIMAL(38,%d)", scale) // read_csv rounds the text to the scale, as ssql does
	}
	// ssql:domain scalar
	switch typeName {
	case "int":
		return "BIGINT"
	case "int128":
		return "HUGEINT"
	case "float":
		return "DOUBLE"
	case "bool":
		return "BOOLEAN"
	case "time":
		return sqlTimestampType()
	case "inet":
		return "INET" // read_csv parses the text (DFC162)
	case "string":
		return "VARCHAR"
	}
	return "VARCHAR"
}

// applyTypeOverrideKinds records the source's declared column kinds
// over the sampled ones, as `cast -type` does for its casts.
func applyTypeOverrideKinds(overrides map[string]string) {
	for col, t := range overrides {
		ft, err := ssql.ParseFieldType(t)
		if err != nil || ft == ssql.FieldTypeAuto {
			continue
		}
		sqlColumnKinds[col] = ft.String()
		if ft == ssql.FieldTypeTime {
			sqlTimeColumns[col] = true
		} else {
			delete(sqlTimeColumns, col)
		}
	}
}

// sqlPlainIdent is a name every engine reads bare: ASCII letters, digits
// and _, not starting with a digit. Anything else is quoted.
var sqlPlainIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func quoteIdent(name string) string {
	// DuckDB: quote names that are not plain identifiers (a space, a dash,
	// a dot, a leading digit — `1st` bare is the literal 1 aliased st — a
	// non-ASCII letter) and reserved words. Postgres and DataFusion fold
	// unquoted identifiers to lower case, so a header like "Name" would
	// not resolve — quote everything there.
	if sqlDialectCur != dialectDuckDB || !sqlPlainIdent.MatchString(name) || isSQLReserved(name) {
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	}
	return name
}

func escapeSQL(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

// escapeLike renders a value for a LIKE pattern with ESCAPE '\': the
// backslash first (a literal one in the value must not escape what
// follows), then the two metacharacters, then SQL quoting. The ESCAPE
// clause is required: DuckDB has no default escape character, so without
// it `contains '%'` matched a literal backslash and nothing else (found
// by the injection fuzz, 2026-09-22).
func escapeLike(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "%", "\\%")
	s = strings.ReplaceAll(s, "_", "\\_")
	return escapeSQL(s)
}

func isSQLReserved(name string) bool {
	switch strings.ToUpper(name) {
	case "SELECT", "FROM", "WHERE", "GROUP", "ORDER", "BY", "LIMIT", "OFFSET",
		"JOIN", "ON", "AND", "OR", "NOT", "IN", "BETWEEN", "LIKE", "AS",
		"INSERT", "UPDATE", "DELETE", "CREATE", "DROP", "ALTER", "TABLE",
		"INDEX", "VIEW", "DISTINCT", "HAVING", "UNION", "ALL", "EXISTS",
		"CASE", "WHEN", "THEN", "ELSE", "END", "NULL", "TRUE", "FALSE",
		"ASC", "DESC", "COUNT", "SUM", "AVG", "MIN", "MAX", "DATE", "TIME",
		"TIMESTAMP", "INT", "INTEGER", "FLOAT", "DOUBLE", "VARCHAR", "TEXT",
		"BOOLEAN", "PRIMARY", "KEY", "FOREIGN", "REFERENCES", "DEFAULT",
		"CHECK", "UNIQUE", "SET", "VALUES", "INTO",
		// DuckDB reserved words met by real headers (an `at` column broke
		// the first ASOF time case): the Postgres-style reserved list.
		"AT", "ASOF", "INTERVAL", "CAST", "COLLATE", "COLUMN", "CONSTRAINT",
		"CROSS", "CURRENT_DATE", "CURRENT_TIME", "CURRENT_TIMESTAMP", "EXCEPT",
		"FETCH", "FOR", "FULL", "GRANT", "INNER", "INTERSECT", "IS", "LATERAL",
		"LEFT", "NATURAL", "ONLY", "OUTER", "OVER", "PARTITION", "PIVOT",
		"POSITIONAL", "QUALIFY", "RIGHT", "SEMI", "ANTI", "SIMILAR", "SOME",
		"SYMMETRIC", "TO", "TRAILING", "USING", "WINDOW", "WITH", "ANY", "ARRAY",
		"BOTH", "CURRENT_USER", "DEFERRABLE", "DO", "LEADING",
		"LOCALTIME", "LOCALTIMESTAMP", "PLACING", "RETURNING",
		"SESSION_USER", "USER", "VARIADIC", "VERBOSE":
		return true
	}
	return false
}

// parseCommandArgs splits a command string into args, respecting single quotes.
func parseCommandArgs(cmd string) []string {
	var args []string
	var current []byte
	inQuote, quoted := false, false

	// Bytes, not runes: the three characters that matter are ASCII, and a
	// rune loop rewrote any byte that is not valid UTF-8 (a Latin-1 file
	// name) as U+FFFD. `quoted` keeps an explicitly empty argument — `''`
	// used to vanish, shifting every argument after it (DFC133 fuzzing).
	for k := 0; k < len(cmd); k++ {
		c := cmd[k]
		switch {
		case c == '\'' && !inQuote:
			inQuote, quoted = true, true
		case c == '\'' && inQuote:
			inQuote = false
		case c == ' ' && !inQuote:
			if len(current) > 0 || quoted {
				args = append(args, string(current))
				current, quoted = current[:0], false
			}
		default:
			current = append(current, c)
		}
	}
	if len(current) > 0 || quoted {
		args = append(args, string(current))
	}
	return args
}

// translateResample (DFC121 resolution #4): the DuckDB translation —
// epoch-aligned generate_series grid + ASOF joins. Semantics mirror
// ssql.ResampleRecords exactly (the equivalence harness arbitrates):
// per-field series skip NULLs (raggedness), duplicate timestamps keep
// the highest value, edges clamp to the nearest observation, and the
// epoch unit is detected by magnitude (max |ts|, matching Go's
// thresholds) unless -time-unit pins it.
//
// v1 scope, loud refusals otherwise: numeric epoch timestamps only
// (string timestamps and -time-format need TIMESTAMP-typed handling —
// use generate go), no -from/-to bounds yet.
func translateResample(q *sqlQuery, op *lib.Op, args []string) error {
	if sqlDialectCur != dialectDuckDB {
		return dialectRefuse("resample", "the grid + ASOF JOIN rewrite is DuckDB-specific")
	}
	// Structured path (DFC123 slice 3): the command recorded its own
	// parsed config on the Op — no second implementation of its flag
	// grammar here. Defaults, aliases, and accumulation were already
	// applied by the command itself.
	if t, ok := op.Str("time"); ok {
		if _, refused := op.Str("time_format"); refused {
			return fmt.Errorf("resample over string timestamps has no SQL translation — numeric epochs only; use generate go")
		}
		if _, refused := op.Str("from"); refused {
			return fmt.Errorf("resample -from/-to has no SQL translation yet — use generate go")
		}
		if _, refused := op.Str("to"); refused {
			return fmt.Errorf("resample -from/-to has no SQL translation yet — use generate go")
		}
		everyNs, ok := op.Int64("every")
		if !ok || everyNs <= 0 {
			return fmt.Errorf("resample: bad every in op descriptor")
		}
		values, ok := op.StrList("values")
		if !ok || len(values) == 0 {
			return fmt.Errorf("resample: no values in op descriptor")
		}
		fill, _ := op.Str("fill")
		timeUnit, _ := op.Str("time_unit")
		return buildResampleSQL(q, t, everyNs, values, fill, timeUnit)
	}

	// Fallback: parse the stage's argv (fragments from an older ssql).
	var timeField, everyStr, fill, timeUnit string
	var values []string
	fill = "previous"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-time":
			if i+1 < len(args) {
				timeField = args[i+1]
				i++
			}
		case "-every":
			if i+1 < len(args) {
				everyStr = args[i+1]
				i++
			}
		case "-value":
			if i+1 < len(args) {
				values = append(values, args[i+1])
				i++
			}
		case "-fill":
			if i+1 < len(args) {
				fill = args[i+1]
				i++
			}
		case "-time-unit":
			if i+1 < len(args) {
				timeUnit = args[i+1]
				i++
			}
		case "-from", "-to":
			return fmt.Errorf("resample -from/-to has no SQL translation yet — use generate go")
		case "-time-format":
			return fmt.Errorf("resample over string timestamps has no SQL translation — numeric epochs only; use generate go")
		case "-generate", "-g":
		}
	}
	if timeField == "" || everyStr == "" || len(values) == 0 {
		return fmt.Errorf("resample: -time, -every and at least one -value are required")
	}
	every, err := time.ParseDuration(everyStr)
	if err != nil || every <= 0 {
		return fmt.Errorf("resample: bad -every %q", everyStr)
	}
	return buildResampleSQL(q, timeField, int64(every), values, fill, timeUnit)
}

// buildResampleSQL is the DuckDB lowering of resample's SEMANTIC
// config (epoch grid + ASOF joins) — shared by the structured-Op path
// and the argv fallback, so both produce byte-identical SQL.
func buildResampleSQL(q *sqlQuery, timeField string, everyNs int64, values []string, fill, timeUnit string) error {
	if fill == "" {
		fill = "previous"
	}
	// The kinds exec refuses, refused here rather than cast: DuckDB made a
	// bool value 1.0 (DFC163 §7). A text axis is RFC 3339 text, which the
	// Go lanes format back into its layout.
	// ssql:domain fixed: the kinds with no place on an axis or in a value
	switch sqlColumnKinds[timeField] {
	case "string":
		return fmt.Errorf("resample over string timestamps has no SQL translation — numeric epochs only; use generate go")
	case "bool", "inet", "json":
		return fmt.Errorf("resample: timestamp field %q is a %s (want an int, int128, decimal, float, string or time)", timeField, sqlColumnKinds[timeField])
	}
	for _, v := range values {
		// ssql:domain fixed: the kinds that are not numbers
		switch kind := sqlColumnKinds[v]; kind {
		case "bool", "string", "time", "inet", "json":
			return fmt.Errorf("resample: value field %q is a %s, want a numeric field", v, kind)
		}
	}

	// The epoch unit (in ns): pinned by -time-unit, else detected from
	// the data by magnitude — Go's exact thresholds.
	unitExpr := ""
	switch timeUnit {
	case "ns":
		unitExpr = "1"
	case "us":
		unitExpr = "1000"
	case "ms":
		unitExpr = "1000000"
	case "s":
		unitExpr = "1000000000"
	case "":
		unitExpr = "(CASE WHEN max(abs(__ts)) >= 1e17 THEN 1 WHEN max(abs(__ts)) >= 1e14 THEN 1000 WHEN max(abs(__ts)) >= 1e11 THEN 1000000 ELSE 1000000000 END)"
	default:
		return fmt.Errorf("resample: unknown -time-unit %q (ns|us|ms|s)", timeUnit)
	}

	tsCol := quoteIdent(timeField)
	src := q.fromClause
	if src == "" {
		return fmt.Errorf("resample: no source to translate")
	}
	// tsNum is the timestamp as the integer the grid arithmetic runs on;
	// gridOut turns a grid point back into the column's own family. A
	// numeric epoch column is its own integer. A column an upstream `cast
	// -type F time` made a TIMESTAMP (DFC128 D1) goes through epoch
	// MICROSECONDS — the engine's resolution — with the unit pinned, and
	// comes back as a TIMESTAMP: time in, time out, same epoch grid as
	// every other lane. (-time-unit describes numeric epochs; it has no
	// meaning for a time, in exec as here.)
	tsNum, gridOut := tsCol, "__grid.__g"
	if sqlTimeColumns[timeField] {
		tsNum, gridOut = "epoch_us("+tsCol+")", "make_timestamp(__grid.__g)"
		unitExpr, timeUnit = "1000", "us"
	}
	// A float or decimal epoch runs on exec's own integer, nanoseconds
	// truncated toward zero (tsCodec.toNanos), and comes back the way
	// fromNanos divides it: CAST(… AS BIGINT) in the column's unit rounded
	// 30.25 s to 30 where exec kept 30.25 s, and the grid then took the
	// other neighbour (DFC163 §7).
	kind := sqlColumnKinds[timeField]
	inNanos := kind == "float" || strings.HasPrefix(kind, "decimal")
	if inNanos {
		tsNum = "CAST(trunc(" + tsCol + " * (SELECT u FROM __unit)) AS BIGINT)"
		gridOut = "(CAST(__grid.__g AS DOUBLE) / (SELECT u FROM __unit))"
		if base, scale := ssql.ParseWireType(kind); base == "decimal" {
			gridOut = "CAST(" + gridOut + " AS " + sqlDecimalType(scale) + ")"
		}
	}

	var sb strings.Builder
	sb.WriteString("(\n  WITH __base AS (SELECT * FROM " + src + " WHERE " + tsCol + " IS NOT NULL),\n")
	// step in SOURCE units; error() if -every is finer than the unit
	// (sub-unit grids are unrepresentable in source-unit integers).
	switch {
	case timeUnit != "":
		// Pinned unit: a bare one-row CTE. (Deriving it FROM __base
		// without an aggregate yields one row PER BASE ROW and the
		// cross-join multiplies the grid — caught by the linear
		// equivalence case.)
		sb.WriteString("  __unit AS (SELECT " + unitExpr + " AS u),\n")
	case inNanos:
		sb.WriteString(fmt.Sprintf("  __unit AS (SELECT %s AS u FROM (SELECT %s AS __ts FROM __base)),\n", unitExpr, tsCol))
	default:
		sb.WriteString(fmt.Sprintf("  __unit AS (SELECT %s AS u FROM (SELECT CAST(%s AS BIGINT) AS __ts FROM __base)),\n",
			unitExpr, tsNum))
	}
	if inNanos {
		sb.WriteString(fmt.Sprintf("  __step AS (SELECT %d AS s),\n", everyNs)) // the axis is in nanoseconds
	} else {
		sb.WriteString(fmt.Sprintf("  __step AS (SELECT CASE WHEN %d %% u != 0 THEN CAST(error('resample: -every is finer than the epoch unit — use generate go') AS BIGINT) ELSE %d // u END AS s FROM __unit),\n",
			everyNs, everyNs))
	}
	sb.WriteString(fmt.Sprintf("  __mm AS (SELECT min(%s) AS mn, max(%s) AS mx FROM __base),\n", tsNum, tsNum))
	// The bounds snap toward −∞ in integers (SnapToBucket): floor(mn·1.0/s)
	// is a float, which loses digits at a nanosecond epoch's 1.7e18.
	sb.WriteString("  __bounds AS (SELECT mn - (((mn % s) + s) % s) AS lo, mx - (((mx % s) + s) % s) AS hi, s FROM __mm, __step),\n")
	sb.WriteString("  __grid AS (SELECT __g FROM __bounds, generate_series(lo, hi, s) __t(__g)),\n")
	for i, v := range values {
		sb.WriteString(fmt.Sprintf("  __s%d AS (SELECT CAST(%s AS BIGINT) AS __ts, max(CAST(%s AS DOUBLE)) AS v FROM __base WHERE %s IS NOT NULL GROUP BY __ts),\n",
			i, tsNum, quoteIdent(v), quoteIdent(v)))
	}
	sb.WriteString("  __out AS (\n    SELECT " + gridOut + " AS " + tsCol)
	for i, v := range values {
		vc := quoteIdent(v)
		switch fill {
		case "previous":
			sb.WriteString(fmt.Sprintf(",\n      COALESCE(p%d.v, (SELECT v FROM __s%d ORDER BY __ts LIMIT 1)) AS %s", i, i, vc))
		case "next":
			sb.WriteString(fmt.Sprintf(",\n      COALESCE(n%d.v, (SELECT v FROM __s%d ORDER BY __ts DESC LIMIT 1)) AS %s", i, i, vc))
		case "linear":
			// frac first, then scale — the association ResampleRecords uses
			// (p + ((g-p)/(n-p))·Δv). Multiplying before dividing is the
			// same real number and a different float64 in the last place.
			sb.WriteString(fmt.Sprintf(`,
      CASE
        WHEN p%d.__ts = __grid.__g THEN p%d.v
        WHEN p%d.__ts IS NOT NULL AND n%d.__ts IS NOT NULL THEN p%d.v + (CAST(__grid.__g - p%d.__ts AS DOUBLE) / CAST(n%d.__ts - p%d.__ts AS DOUBLE)) * (n%d.v - p%d.v)
        WHEN p%d.__ts IS NULL THEN n%d.v
        ELSE p%d.v
      END AS %s`, i, i, i, i, i, i, i, i, i, i, i, i, i, vc))
		default:
			return fmt.Errorf("resample: unknown -fill %q (previous|next|linear)", fill)
		}
	}
	sb.WriteString("\n    FROM __grid")
	for i := range values {
		switch fill {
		case "previous":
			sb.WriteString(fmt.Sprintf("\n    ASOF LEFT JOIN __s%d p%d ON __grid.__g >= p%d.__ts", i, i, i))
		case "next":
			sb.WriteString(fmt.Sprintf("\n    ASOF LEFT JOIN __s%d n%d ON __grid.__g <= n%d.__ts", i, i, i))
		case "linear":
			sb.WriteString(fmt.Sprintf("\n    ASOF LEFT JOIN __s%d p%d ON __grid.__g >= p%d.__ts", i, i, i))
			sb.WriteString(fmt.Sprintf("\n    ASOF LEFT JOIN __s%d n%d ON __grid.__g <= n%d.__ts", i, i, i))
		}
	}
	sb.WriteString("\n  )\n  SELECT * FROM __out ORDER BY " + tsCol + "\n)")

	newCols := append([]string{timeField}, values...)
	*q = sqlQuery{
		fromClause: sb.String(),
		comments:   q.comments,
		columns:    newCols,
	}
	return nil
}


// translateDescribe (DFC122 Tier 1): one row per field with the SAME
// definitions as ssql.DescribeRecords — exact distinct, missing =
// NULL or empty string, median = quantile_cont(0.5), numeric stats
// NULL (absent in ssql) for non-numeric fields, type names mapped to
// ssql's int/float/string/bool vocabulary. Needs the source column
// list (tracked from CSV/TSV headers); refuses loudly when unknown.
func translateDescribe(q *sqlQuery, op *lib.Op, args []string) error {
	if sqlDialectCur != dialectDuckDB {
		return dialectRefuse("describe", "the per-column TRY_CAST/median profile is DuckDB-specific")
	}
	fields, ok := op.StrList("fields")
	if !ok {
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				fields = append(fields, a)
			}
		}
	}
	if q.columns == nil {
		return fmt.Errorf("describe: the SQL translator does not know this source's columns (non-CSV/TSV source or an opaque stage upstream) — use generate go")
	}
	if len(fields) == 0 {
		// Same contract as ssql.DescribeRecords: unrestricted → sorted
		// by field name.
		fields = append([]string(nil), q.columns...)
		slices.Sort(fields)
	} else {
		for _, f := range fields {
			if !slices.Contains(q.columns, f) {
				return fmt.Errorf("describe: unknown field %q (available: %s)", f, strings.Join(q.columns, ", "))
			}
		}
	}
	if q.fromClause == "" {
		return fmt.Errorf("describe: no source to translate")
	}
	wrapAsSubquery(q)
	src := q.fromClause

	const numericTypes = "('TINYINT','SMALLINT','INTEGER','BIGINT','HUGEINT','UTINYINT','USMALLINT','UINTEGER','UBIGINT','UHUGEINT','FLOAT','DOUBLE')"
	var sb strings.Builder
	sb.WriteString("(\n  WITH __d AS (SELECT * FROM " + src + ")")
	for i, f := range fields {
		c := quoteIdent(f)
		present := "nullif(CAST(" + c + " AS VARCHAR), '')"
		ty := "typeof(min(" + c + "))"
		isNum := "(" + ty + " IN " + numericTypes + " OR " + ty + " LIKE 'DECIMAL%')"
		isInt := "(" + ty + " IN ('TINYINT','SMALLINT','INTEGER','BIGINT','HUGEINT','UTINYINT','USMALLINT','UINTEGER','UBIGINT','UHUGEINT'))"
		if i == 0 {
			sb.WriteString("\n  SELECT ")
		} else {
			sb.WriteString("\n  UNION ALL SELECT ")
		}
		fmt.Fprintf(&sb, "%d AS __ord, '%s' AS \"field\",\n", i, escapeSQL(f))
		// A DECIMAL column is exec's "decimal" (fieldStats.typeName); it
		// was described as float (DFC163 §7).
		fmt.Fprintf(&sb, "    CASE WHEN %s THEN 'int' WHEN %s LIKE 'DECIMAL%%' THEN 'decimal' WHEN %s THEN 'float' WHEN %s = 'BOOLEAN' THEN 'bool' ELSE 'string' END AS \"type\",\n", isInt, ty, isNum, ty)
		fmt.Fprintf(&sb, "    count(%s) AS \"count\", count(*) - count(%s) AS \"missing\",\n", present, present)
		fmt.Fprintf(&sb, "    count(DISTINCT %s) FILTER (WHERE %s IS NOT NULL) AS \"distinct\",\n", c, present)
		fmt.Fprintf(&sb, "    CASE WHEN %s THEN CAST(min(%s) AS DOUBLE) END AS \"min\", CASE WHEN %s THEN CAST(max(%s) AS DOUBLE) END AS \"max\",\n", isNum, c, isNum, c)
		fmt.Fprintf(&sb, "    CASE WHEN %s THEN avg(TRY_CAST(%s AS DOUBLE)) END AS \"mean\", CASE WHEN %s THEN median(TRY_CAST(%s AS DOUBLE)) END AS \"median\"\n", isNum, c, isNum, c)
		sb.WriteString("  FROM __d")
	}
	sb.WriteString("\n  ORDER BY __ord\n)")
	*q = sqlQuery{
		fromClause:  sb.String(),
		selectExprs: []string{`"field"`, `"type"`, `"count"`, `"missing"`, `"distinct"`, `"min"`, `"max"`, `"mean"`, `"median"`},
		comments:    q.comments,
		columns:     append([]string(nil), describeColumns...),
	}
	return nil
}


// translateUnpivot lowers to DuckDB's native UNPIVOT (DFC122 Tier 1):
// `UNPIVOT src ON v1, v2 INTO NAME col VALUE val`, projected to
// ids + col + val. Default value list (all non-id columns, sorted)
// needs the tracked column list; refuses loudly when unknown. NULLs are
// excluded by UNPIVOT's default — matching UnpivotRecords, which emits
// no row for an absent value. Caveat, documented: DuckDB coerces mixed
// value-column types to a common type (int + varchar → varchar), where
// ssql keeps each row's own type.
func translateUnpivot(q *sqlQuery, op *lib.Op, args []string) error {
	var ids, values []string
	col, val := "name", "value"
	if s, ok := op.StrList("ids"); ok {
		ids = s
		values, _ = op.StrList("values")
		if c, ok := op.Str("col"); ok && c != "" {
			col = c
		}
		if v, ok := op.Str("val"); ok && v != "" {
			val = v
		}
	} else {
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-id":
				if i+1 < len(args) {
					ids = append(ids, args[i+1])
					i++
				}
			case "-value":
				if i+1 < len(args) {
					values = append(values, args[i+1])
					i++
				}
			case "-col":
				if i+1 < len(args) {
					col = args[i+1]
					i++
				}
			case "-val":
				if i+1 < len(args) {
					val = args[i+1]
					i++
				}
			}
		}
	}
	if len(values) == 0 {
		if q.columns == nil {
			return fmt.Errorf("unpivot: no -value fields and the SQL translator does not know this source's columns — name the -value fields, or use generate go")
		}
		isID := map[string]bool{}
		for _, id := range ids {
			isID[id] = true
		}
		for _, c := range q.columns {
			if !isID[c] {
				values = append(values, c)
			}
		}
		slices.Sort(values)
	}
	if len(values) == 0 {
		return fmt.Errorf("unpivot: nothing to fold (every column is an -id)")
	}
	if q.fromClause == "" {
		return fmt.Errorf("unpivot: no source to translate")
	}
	if q.hasClauses() {
		wrapAsSubquery(q)
	}

	var on []string
	for _, v := range values {
		on = append(on, quoteIdent(v))
	}
	var proj []string
	for _, id := range ids {
		proj = append(proj, quoteIdent(id))
	}
	proj = append(proj, quoteIdent(col), quoteIdent(val))
	wrapAsSQLOnly(q, "unpivot", func(src string) string {
		body := fmt.Sprintf("(\n  SELECT %s FROM (\n    UNPIVOT %s ON %s INTO NAME %s VALUE %s\n  )\n)",
			strings.Join(proj, ", "), src, strings.Join(on, ", "), quoteIdent(col), quoteIdent(val))
		if sqlDialectCur != dialectDuckDB {
			body = sqlUnpivotUnion(src, ids, values, col, val)
		}
		return sqlSubquery(body)
	})
	sqlOnlyReset(q, append(append([]string(nil), ids...), col, val))
	q.hatch = &sqlHatch{unpivot: &sqlUnpivot{ids: ids, values: values, col: col, val: val}}
	// The value column holds the folded columns' values: their kind when
	// they share one (an inet's, cast to text at the output; unrecorded it
	// printed DuckDB's INET struct, DFC163 §7), else unknown.
	kind := sqlColumnKinds[values[0]]
	for _, v := range values[1:] {
		if sqlColumnKinds[v] != kind {
			kind = ""
		}
	}
	sqlColumnKinds[col] = "string"
	if kind != "" {
		sqlColumnKinds[val] = kind
	} else {
		delete(sqlColumnKinds, val)
	}
	return nil
}


// translateFill (DFC122 Tier 1): -default → COALESCE(x, v); -down →
// LAST_VALUE(x IGNORE NULLS) OVER (ORDER BY <the query's ORDER BY>
// ROWS UNBOUNDED PRECEDING), both applied with DuckDB's
// `SELECT * REPLACE (...)` so the projection needs no column list.
// -down needs an order: with no preceding sort it refuses loudly (the
// limit -last contract — arrival order is undefined in SQL). DuckDB's
// CSV reader yields NULL for empty cells, matching ssql's missing
// (DFC124); JSON sources with explicit "" strings would differ — the
// documented caveat.
func translateFill(q *sqlQuery, op *lib.Op, args []string) error {
	var down []string
	type dflt struct{ field, value string }
	var defaults []dflt
	if d, ok := op.StrList("down"); ok || (op != nil && op.Args != nil) {
		down = d
		if pairs, ok := op.Args["defaults"].([]any); ok {
			for _, p := range pairs {
				if m, ok := p.(map[string]any); ok {
					f, _ := m["field"].(string)
					v := fmt.Sprintf("%v", m["value"])
					defaults = append(defaults, dflt{f, v})
				}
			}
		}
	} else {
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-down":
				if i+1 < len(args) {
					down = append(down, args[i+1])
					i++
				}
			case "-default":
				if i+2 < len(args) {
					defaults = append(defaults, dflt{args[i+1], args[i+2]})
					i += 2
				}
			}
		}
	}
	if len(down) == 0 && len(defaults) == 0 {
		return fmt.Errorf("fill: nothing to do (need -down FIELD and/or -default FIELD VALUE)")
	}
	if len(down) > 0 && len(q.orderBy) == 0 {
		return fmt.Errorf("fill -down needs a preceding sort for SQL — carry-forward order is undefined in SQL; add `ssql sort FIELD` before it, or use generate go")
	}
	if q.fromClause == "" {
		return fmt.Errorf("fill: no source to translate")
	}
	order := append([]string(nil), q.orderBy...)
	wrapAsSubquery(q)
	q.orderBy = order // the output keeps the pipeline's order
	if len(down) > 0 && sqlDialectCur == dialectPostgres {
		return dialectRefuse("fill -down", "Postgres has no IGNORE NULLS for LAST_VALUE")
	}
	var repl []sqlPair
	for _, f := range down {
		c := quoteIdent(f)
		repl = append(repl, sqlPair{f, fmt.Sprintf("LAST_VALUE(%s IGNORE NULLS) OVER (ORDER BY %s ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW)",
			c, strings.Join(order, ", "))})
	}
	for _, d := range defaults {
		c := quoteIdent(d.field)
		lit := d.value
		if _, err := strconv.ParseFloat(lit, 64); err != nil && lit != "true" && lit != "false" {
			lit = "'" + escapeSQL(lit) + "'"
		}
		// A field defaulted AND carried: default applies after the carry.
		if slices.Contains(down, d.field) {
			for i, r := range repl {
				if r.col == d.field {
					repl[i].val = fmt.Sprintf("COALESCE(%s, %s)", r.val, lit)
				}
			}
			continue
		}
		repl = append(repl, sqlPair{d.field, fmt.Sprintf("COALESCE(%s, %s)", c, lit)})
	}
	sel, err := starProjection(q.columns, nil, repl, nil, "fill")
	if err != nil {
		return err
	}
	q.selectExprs = []string{sel}
	q.star = &sqlStar{replace: repl}
	return nil
}


// translateExtract (DFC122 Tier 1): regexp_extract with the named-group
// list → a STRUCT, projected to fields; the source field dropped unless
// -keep. SQL cannot fail per row, so without -skip the translation is
// REFUSED (a non-match would silently yield empty strings where ssql
// stops loudly); with -skip, WHERE regexp_matches drops non-matches —
// the same rows ssql drops.
func translateExtract(q *sqlQuery, op *lib.Op, args []string) error {
	if sqlDialectCur != dialectDuckDB {
		return dialectRefuse("extract", "named-group regexp_extract is DuckDB-specific")
	}
	var field, re string
	var names []string
	skip, keep := false, false
	if f, ok := op.Str("field"); ok {
		field = f
		re, _ = op.Str("re")
		names, _ = op.StrList("names")
		if b, ok := op.Args["skip"].(bool); ok {
			skip = b
		}
		if b, ok := op.Args["keep"].(bool); ok {
			keep = b
		}
	} else {
		for i := 0; i < len(args); i++ {
			switch args[i] {
			case "-field":
				if i+1 < len(args) {
					field = args[i+1]
					i++
				}
			case "-re":
				if i+1 < len(args) {
					re = args[i+1]
					i++
				}
			case "-skip":
				skip = true
			case "-keep":
				keep = true
			}
		}
	}
	if field == "" || re == "" {
		return fmt.Errorf("extract: -field and -re are required")
	}
	if len(names) == 0 {
		_, ns, err := ssql.CompileExtract(ssql.ExtractConfig{Pattern: re})
		if err != nil {
			return err
		}
		names = ns
	}
	if !skip {
		return fmt.Errorf("extract without -skip has no SQL translation — SQL cannot fail on a non-matching row the way ssql does; add -skip, or use generate go")
	}
	if q.fromClause == "" {
		return fmt.Errorf("extract: no source to translate")
	}
	wrapAsSubquery(q)
	src := q.fromClause
	c := quoteIdent(field)
	lit := "'" + escapeSQL(re) + "'"
	var quotedNames []string
	for _, n := range names {
		quotedNames = append(quotedNames, "'"+escapeSQL(n)+"'")
	}
	exclude := "__m"
	if !keep {
		exclude = c + ", __m"
	}
	var proj []string
	for _, n := range names {
		proj = append(proj, fmt.Sprintf("__m.%s AS %s", quoteIdent(n), quoteIdent(n)))
	}
	body := fmt.Sprintf("(\n  SELECT * EXCLUDE (%s), %s\n  FROM (SELECT *, regexp_extract(%s, %s, [%s]) AS __m FROM %s WHERE regexp_matches(%s, %s))\n)",
		exclude, strings.Join(proj, ", "), c, lit, strings.Join(quotedNames, ", "), src, c, lit)
	var cols []string
	if q.columns != nil {
		for _, col := range q.columns {
			if col != field || keep {
				cols = append(cols, col)
			}
		}
		cols = append(cols, names...)
	}
	*q = sqlQuery{fromClause: body, comments: q.comments, columns: cols}
	return nil
}

// jsonHeader is the column list of a JSON or JSON Lines file for the SQL
// translator: the first object's keys in document order (a `_schema`
// header's field list when the file has one), with sqlColumnKinds seeded
// from the first object's values ("json" for a nested value). nil when
// the file cannot be read, which leaves the schema unknown as before.
func jsonHeader(path string) (cols []string, headed bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	fields, types, records, headed := openJSONSource(bufio.NewReader(f))
	if headed {
		for _, c := range fields {
			sqlColumnKinds[c] = types[c]
			if types[c] == "time" {
				sqlTimeColumns[c] = true // the calendar functions read it (DFC147) …
				sqlTextTimeColumns[c] = true // … through a cast: the engine reads the JSON text as VARCHAR
			}
		}
		return append([]string(nil), fields...), true
	}
	func() {
		defer func() { _ = recover() }() // a malformed first line: unknown schema
		for rec := range records {
			for k := range rec.KeysIter() {
				cols = append(cols, k)
				if v, ok := ssql.Get[any](rec, k); ok {
					sqlColumnKinds[k] = lib.InferTypeString(v)
				}
			}
			break
		}
	}()
	return cols, false
}

// translateExplode (DFC144 Level 2): DuckDB's UNNEST in the select list —
// one row per element, the other columns repeated, an empty or NULL list
// yielding no row, exactly ssql's default. -keep-empty (one row with no
// value) has no single-SELECT form yet and is refused; the other dialects
// have no form for a value whose type the translator does not know.
func translateExplode(q *sqlQuery, op *lib.Op, args []string) error {
	if sqlDialectCur != dialectDuckDB {
		return dialectRefuse("explode", "UNNEST over a nested list is DuckDB's")
	}
	var field string
	keepEmpty := false
	if f, ok := op.Str("field"); ok {
		field = f
		if b, ok := op.Args["keep_empty"].(bool); ok {
			keepEmpty = b
		}
	} else {
		for i := 0; i < len(args); i++ {
			switch {
			case args[i] == "-keep-empty":
				keepEmpty = true
			case args[i] == "-generate", args[i] == "-g":
			case !strings.HasPrefix(args[i], "-") && field == "":
				field = args[i]
			}
		}
	}
	if field == "" {
		return fmt.Errorf("explode: FIELD is required")
	}
	if keepEmpty {
		return fmt.Errorf("explode -keep-empty has no SQL translation (UNNEST drops an empty list; the one-null-row form needs a LATERAL join) — drop the flag, or use generate go")
	}
	if needsWrap(q, "explode") {
		wrapAsSubquery(q)
	}
	sel, err := starProjection(q.columns, nil, []sqlPair{{field, "unnest(" + quoteIdent(field) + ")"}}, nil, "explode")
	if err != nil {
		return err
	}
	q.selectExprs = append(q.selectExprs, sel)
	return nil
}

// containsTypeFor reports whether args already carry `-type col …`.
func containsTypeFor(args []string, col string) bool {
	for i := 0; i+2 < len(args); i++ {
		if (args[i] == "-type" || args[i] == "-t") && args[i+1] == col {
			return true
		}
	}
	return false
}

// quoteSQLString renders s as a SQL string literal (the spelling
// duckTypesOption uses for column names).
func quoteSQLString(s string) string { return "'" + escapeSQL(s) + "'" }
