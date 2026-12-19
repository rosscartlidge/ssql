package commands

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestExprGoDifferential is the transpiler's semantic gate: for every corpus
// expression it runs the TRANSPILED Go closure and the expr-lang VM
// (runtime.CompileExpr, exactly what exec and Tier-V use) over the same rows
// and asserts identical results — type and value, after normalising Go's
// int to int64. This is what catches coercion drift; the unit test pins
// source text, this pins meaning.
//
// The corpus deliberately EXCLUDES documented divergences (see the plan's
// §6): mixed-numeric ternary branches (the VM keeps each branch's own type;
// the transpiler unifies to float64) and constructs that refuse to
// transpile (which are fallback decisions, not divergences).
//
// Build pattern follows goRunGenerated: one temp module, ONE go build for
// the whole corpus.
func TestExprGoDifferential(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a generated program")
	}

	schema := exprGoTestSchema() // pop/qty int64, price float64, city string, active bool (+ time field, unused)

	corpus := []string{
		// §2a arithmetic and promotion — division is the headline
		"pop / qty", // includes a divide-by-zero row: both paths must give +Inf
		"7 / 2",
		"0.0 / 0.0", "pop / 0", "price / 0.0", "1 / 0", // a constant zero divisor: NaN and ±Inf, not a compile error
		"pop % 3",
		"pop + 1",
		"pop - qty",
		"pop * qty",
		"pop * 2 + 1", "(pop - qty) * 3", "len(city) + pop", "len(city) * 2", // DFC155 B: checked int arithmetic, int kinds mixed
		"pop + price",
		"price * 2",
		"pop ** 2",
		"price ^ 2",
		// DFC153 numeric functions: the rows hold a negative, a zero and
		// ±2.5, so domain errors (NaN), overflow and half-away rounding
		// are compared too.
		"sqrt(pop)", "sqrt(price)", "cbrt(price)", "exp(pop)", "ln(price)", "log10(pop)", "log2(qty)", "log(2, pop)",
		"pow(price, qty)", "sin(price)", "cos(pop)", "tan(price)", "asin(price)", "acos(pop)", "atan(price)", "atan2(price, pop)",
		"sinh(price)", "cosh(pop)", "tanh(price)", "asinh(price)", "acosh(pop)", "atanh(price)",
		"degrees(price)", "radians(pop)", "pi() * qty", "sign(price)", "sign(pop)", "trunc(price)",
		"round(price, 1)", "round(pop, 1)", "isnan(sqrt(pop))", "isinf(1.0 / qty)", "isfinite(ln(price))",
		"gcd(pop, qty)", "lcm(pop, qty)", "factorial(qty)", "gamma(price)", "lgamma(price)",
		"hash(pop)", "hash(pop, 7)", "hash(qty, pop)", "hash(pop, -3)", "md5(city)", "sha1(city)", "sha256(city)",
		"ip(ip)", "ipfamily(ip)", "ipint(ip)", "ipkey(ip)", "ipnet(ip, 8)", `ipin(ip, "10.0.0.0/8")`, "isip(city)", "isip(ip)", // DFC162
		`ip > "10.0.0.5"`, `ip == "10.0.0.9/32"`, `"::" <= ip`, "string(ip)", `inet("10.0.0.9") == ip`, `ipnet(ip, 16) < ip`,
		`uuid5("dns", city)`, `uuid5("6BA7B811-9DAD-11D1-80B4-00C04FD430C8", city + "!")`, // DFC162; uuid4/uuid7 are random
		"-pop",
		`city + "!"`,
		// DFC155 E: a decimal beside an exact number stays a decimal (the
		// scales: `+ -` the larger, `*` the sum), beside a float a float;
		// the conversions, rounding and extremes by the VM's rules.
		"amt + 1", "amt - qty", "amt * qty", "amt * pop", "amt + price", "amt * price", "amt / qty", "amt / 4", "amt % 2", "amt ** 2", "-amt",
		`amt + decimal("0.10")`, `amt * decimal("1.5")`, `decimal("0.10") + decimal("0.20")`, `amt * decimal("1.0725")`,
		"amt > 1", "amt >= qty", "amt == 2.5", "amt < price", `amt == decimal("2.50")`, `amt != decimal("2.500")`, "1 < amt",
		"abs(amt)", "int(amt)", "float(amt)", "string(amt)", "round(amt, 1)", "round(amt)", "floor(amt)", "ceil(amt)", "trunc(amt)",
		"min(amt, qty)", "max(amt, pop)", "decimal(qty, 2)", "decimal(pop, 3)", "decimal(price, 2)", "decimal(amt, 1)",
		// §2b comparisons
		"pop > 15",
		"price > 15",
		"pop > price",
		"pop >= qty",
		"pop == 7.0",
		"pop != qty",
		`city >= "M"`,
		`city == "Oslo"`,
		"1 < pop < 3",
		// §2c helpers
		`has("pop")`,
		`has("nope")`,
		`getOr("pop", 0)`,
		`getOr("nope", 5)`,
		"pop ?? 0",
		"nope ?? 5",
		// §2d built-ins
		"len(city)", // rune count — corpus includes a multi-byte city
		// bucket() (DFC121): epoch snap must agree between VM (via
		// ssql.BucketValue) and transpiled (exprfn.BucketInt64/Float64)
		// — one implementation, but the gate proves it stays that way.
		`bucket(pop, "10s")`,
		`bucket(price, "3s")`,
		`bucket(pop * 1000, "1m")`,
		"abs(pop)",
		"abs(price)",
		"round(price)", // corpus includes ±2.5 — half away from zero
		"round(pop)",
		"floor(price)",
		"ceil(price)",
		"min(pop, qty)",
		"max(pop, qty)",
		// NB min(pop, price) — mixed int/float — is deliberately absent: the
		// VM returns the winner with its own type, so it refuses to transpile.
		"int(price)", // truncates toward zero — corpus includes negatives
		"float(pop)",
		"string(pop)",
		"string(when)",
		"string(price)",
		"upper(city)",
		"lower(city)",
		"trim(city)",
		`city contains "o"`,
		`city startsWith "O"`,
		`city endsWith "o"`,
		`hasPrefix(city, "A")`,
		`hasSuffix(city, "o")`,
		`city matches "^[A-Z]"`,
		`city in ["Oslo", "cairo"]`,
		"pop in [7, 20]",
		"city | upper()",
		// ternary (same-type branches only — mixed numeric is a documented
		// divergence: VM keeps branch types, transpiler unifies to float64)
		`active ? "y" : "n"`,
		"active ? 1 : 2",
		"active ? 1.5 : 2.5",
		// logic
		`pop > 5 && city != "Oslo"`,
		`pop > 5 || active`,
		`not active`,
		`pop > 5 and not (city == "cairo")`,
		// a field named like a builtin: bare = the field (the VM patches it
		// to $env["date"], the transpiler always read it as a field)
		`date >= "2026-02-01"`,
		`date == "" ? "none" : date`,
		`len(date) == 10 && date != ""`,
		// DFC147 calendar functions: the pipeline zone (set to Sydney by
		// the program), tz(), month-end clamping, boundary differences,
		// a time compare, bucket over a time. `when` has +11:00, Z and
		// -05:00 rows, a leap day and a month end.
		`hour(when)`, `day(when)`, `dow(when)`, `doy(when)`, `week(when)`, `quarter(when)`, `epoch(when)`,
		`year(when)`, `month(when)`, `minute(when)`, `second(when)`,
		`hour(tz(when, "UTC"))`, `day(tz(when, "America/New_York"))`,
		`date_trunc(when, "month")`, `date_trunc(when, "week")`, `date_trunc(tz(when, "UTC"), "day")`,
		`date_add(when, 1, "month")`, `date_add(when, 1, "year")`, `date_add(when, -3, "day")`, `date_add(when, 36, "hour")`,
		`date_diff("month", when, date_add(when, 1, "month"))`, `date_diff("day", when, date_trunc(when, "month"))`,
		`date_diff("hour", tz(when, "UTC"), when)`,
		`when > date_trunc(when, "day")`, `when == date_trunc(when, "second")`,
		`bucket(when, "1h")`,
		`hour(date_trunc(when, "day"))`, `hour(date_add(tz(when, "UTC"), 1, "day"))`,
		`strftime(when, "%Y-%m-%d %H:%M:%S")`, `strftime(when, "%d/%m/%y %I:%M %p")`, `strftime(tz(when, "UTC"), "%a %b %-d %j %V %u")`,
		`strptime("05/01/2026", "%d/%m/%Y") < when`, `date("2026-01-05", "2006-01-02") == strptime("2026-01-05", "%Y-%m-%d")`,
		`hour(strptime("05/01/2026 10:30", "%d/%m/%Y %H:%M"))`, // parsed as UTC, read in the pipeline zone
	}

	var body strings.Builder
	imports := map[string]bool{
		"fmt": true, "os": true, "reflect": true, "time": true,
		"github.com/rosscartlidge/ssql/v4":                      true,
		"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib/runtime": true,
	}
	hoisted := map[string]bool{}
	var hoistedOrder []string

	for i, expr := range corpus {
		res, err := exprToGo(expr, schema, "r")
		if err != nil {
			t.Fatalf("corpus expression %q does not transpile: %v", expr, err)
		}
		for _, imp := range res.Imports {
			imports[imp] = true
		}
		for _, h := range res.Hoisted {
			if !hoisted[h] {
				hoisted[h] = true
				hoistedOrder = append(hoistedOrder, h)
			}
		}
		fmt.Fprintf(&body, `	{
		native := func(r Row) %s { return %s }
		eval := runtime.MustCompileExpr(%s)
		for i, r := range rows {
			vm, err := eval(records[i])
			if err != nil {
				fmt.Printf("VMERR expr=%%q row=%%d err=%%v\n", %s, i, err)
				fail++
				continue
			}
			if !same(any(native(r)), vm) {
				fmt.Printf("MISMATCH expr=%%q row=%%d native=%%#v (%%T) vm=%%#v (%%T)\n", %s, i, native(r), native(r), vm, vm)
				fail++
			}
		}
	}
`, res.Type, res.Src, strconv.Quote(expr), strconv.Quote(expr), strconv.Quote(expr))
		_ = i
	}

	var importList []string
	for imp := range imports {
		importList = append(importList, strconv.Quote(imp))
	}
	sort.Strings(importList)

	src := fmt.Sprintf(`package main

import (
	%s
)

type Row struct {
	Pop    int64
	Price  float64
	Qty    int64
	City   string
	Active bool
	Date   string // named like the date() builtin
	When   time.Time
	Amt    ssql.Decimal // the decimal:2 column (DFC155 E)
	Ip     ssql.Inet    // the inet column (DFC162)
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// Rows are chosen to make wrong emissions diverge: negative values (int()
// truncation, abs), ±2.5 (round half away from zero), a zero divisor (+Inf
// parity), multi-byte runes (len), mixed case and affixes (string ops).
var rows = []Row{
	{Pop: 7, Price: 2.5, Qty: 2, City: "Oslo", Active: true, Date: "2026-01-05", When: mustTime("2026-01-04T23:30:00Z"), Amt: ssql.MustParseDecimal("2.50"), Ip: ssql.MustParseInet("10.0.0.9")},
	{Pop: -3, Price: -2.5, Qty: 3, City: "cairo", Active: false, Date: "2026-02-02", When: mustTime("2026-01-31T12:00:00+11:00"), Amt: ssql.MustParseDecimal("-0.05"), Ip: ssql.MustParseInet("2001:db8::1")},
	{Pop: 20, Price: 15.5, Qty: 0, City: " héllo ", Active: true, Date: "", When: mustTime("2024-02-29T20:15:30-05:00"), Amt: ssql.MustParseDecimal("1234.56"), Ip: ssql.MustParseInet("10.0.0.1/24")},
	{Pop: 0, Price: 0, Qty: 1, City: "Ao", Active: false, Date: "2026-02-28", When: mustTime("2026-04-05T02:30:00+11:00"), Amt: ssql.MustParseDecimal("0.00"), Ip: ssql.MustParseInet("fe80::1")},
}

%s

// same compares a transpiled result with a VM result, normalising machine
// ints to int64. Type differences (int64 vs float64) are REAL mismatches —
// coercion drift is exactly what this harness exists to catch.
func same(a, b any) bool {
	return reflect.DeepEqual(norm(a), norm(b))
}

func norm(v any) any {
	switch x := v.(type) {
	case time.Time:
		return x.UTC().Format(time.RFC3339Nano) // the instant; a tz() Location is not a difference
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case float32:
		return float64(x)
	case float64:
		if math.IsNaN(x) {
			return "NaN" // NaN != NaN; two NaNs agree (sqrt of a negative, DFC153)
		}
	}
	return v
}

func main() {
	ssql.MustSetStreamZone("Australia/Sydney") // the pipeline zone both paths read
	records := make([]ssql.Record, len(rows))
	for i, r := range rows {
		records[i] = ssql.MakeMutableRecord().
			Int("pop", r.Pop).
			Float("price", r.Price).
			Int("qty", r.Qty).
			String("city", r.City).
			Bool("active", r.Active).
			String("date", r.Date).
			Time("when", r.When).
			Decimal("amt", r.Amt).
			Inet("ip", r.Ip).
			Freeze()
	}
	fail := 0
%s
	if fail > 0 {
		fmt.Printf("%%d mismatches\n", fail)
		os.Exit(1)
	}
	fmt.Println("OK")
}
`, strings.Join(importList, "\n\t"), strings.Join(hoistedOrder, "\n"), body.String())

	out := buildAndRunExprProgram(t, src)
	if !strings.Contains(out, "OK") {
		t.Fatalf("differential harness reported mismatches:\n%s", out)
	}
}

// buildAndRunExprProgram writes src to a temp module (replace-directive to
// this repo), builds it once, runs it, and returns combined output.
func buildAndRunExprProgram(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	repo, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	mod := "module exprdiff\n\ngo 1.24\n\nrequire github.com/rosscartlidge/ssql/v4 v4.0.0\n\nreplace github.com/rosscartlidge/ssql/v4 => " + repo + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		t.Fatal(err)
	}
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = dir
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("go mod tidy: %v\n%s", err, out)
	}
	build := exec.Command("go", "build", "-o", "prog", ".")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build generated:\n%s\n--- source:\n%s", out, src)
	}
	run := exec.Command(filepath.Join(dir, "prog"))
	out, _ := run.CombinedOutput()
	return string(out)
}
