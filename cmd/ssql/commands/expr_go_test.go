package commands

import (
	"strings"
	"testing"

	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
)

// exprGoTestSchema covers all four MVP scalar types plus a time.Time field
// (which must REFUSE to transpile, forcing fallback).
func exprGoTestSchema() *lib.TypedSchema {
	return &lib.TypedSchema{
		TypeName: "Row",
		Fields: []lib.TypedSchemaField{
			{Name: "pop", GoName: "Pop", GoType: "int64"},
			{Name: "price", GoName: "Price", GoType: "float64"},
			{Name: "qty", GoName: "Qty", GoType: "int64"},
			{Name: "city", GoName: "City", GoType: "string"},
			{Name: "active", GoName: "Active", GoType: "bool"},
			{Name: "when", GoName: "When", GoType: "time.Time"},
			{Name: "date", GoName: "Date", GoType: "string"}, // named like the date() builtin
			{Name: "amt", GoName: "Amt", GoType: "ssql.Decimal", Scale: 2}, // the decimal:2 column (DFC155 E)
			{Name: "ip", GoName: "Ip", GoType: "ssql.Inet"},                // the inet column (DFC162), named like ip()
		},
	}
}

// TestExprToGo pins the exact emitted source for every semantics row in the
// implementation plan's §2 tables (doc/research/expr-transpiler-implementation-plan.md).
// The single most important row: int/int division is ALWAYS float64.
func TestExprToGo(t *testing.T) {
	schema := exprGoTestSchema()

	tests := []struct {
		name     string
		expr     string
		wantSrc  string
		wantType exprGoType
		wantImp  string // one import that must be present ("" = none required)
	}{
		// §2a arithmetic and numeric promotion
		{"int division is float", "pop / qty", "(float64(r.Pop) / float64(r.Qty))", exprGoFloat, ""},
		{"literal division is float", "7 / 2", "(float64(7) / 2)", exprGoFloat, ""},
		// A constant zero divisor is a Go compile error ("division by zero"),
		// so it goes through a call Go cannot fold (TODO triage 2026-12-19).
		{"constant zero divisor", "0.0 / 0.0", "exprfn.Div(0.0, 0.0)", exprGoFloat, exprfnImport},
		{"field over constant zero", "pop / 0", "exprfn.Div(float64(r.Pop), 0)", exprGoFloat, exprfnImport},
		{"float division no double wrap", "price / 2", "(price...)", exprGoFloat, ""}, // checked via prefix below
		{"int modulo stays int", "pop % 3", "(r.Pop % 3)", exprGoInt, ""},
		{"int add stays int", "pop + 1", "exprfn.Add(r.Pop, 1)", exprGoInt, ""}, // checked: an overflow is an error (DFC155 B)
		{"int sub is checked", "pop - qty", "exprfn.Sub(r.Pop, r.Qty)", exprGoInt, ""},
		{"int mul is checked", "pop * 2", "exprfn.Mul(r.Pop, 2)", exprGoInt, ""},
		{"float arithmetic is bare", "price * 2", "(r.Price * 2)", exprGoFloat, ""},
		{"int beside float is float", "pop * price", "(float64(r.Pop) * r.Price)", exprGoFloat, ""},
		{"nested int arithmetic", "pop * 2 + 1", "exprfn.Add(exprfn.Mul(r.Pop, 2), 1)", exprGoInt, ""},
		{"mixed add promotes", "pop + price", "(float64(r.Pop) + r.Price)", exprGoFloat, ""},
		{"int literal adapts in float context", "price * 2", "(r.Price * 2)", exprGoFloat, ""},
		{"power is math.Pow", "pop ** 2", "math.Pow(float64(r.Pop), 2)", exprGoFloat, "math"},
		{"caret is power too", "price ^ 2", "math.Pow(r.Price, 2)", exprGoFloat, "math"},
		// DFC155 E: a decimal beside an exact number is a decimal through
		// the checked methods, beside a float a float; `/` is a float.
		{"decimal plus int keeps scale", "amt + 1", "r.Amt.Add(ssql.DecimalFromInt64(1, 0))", exprGoDecimal, ssqlImport},
		{"decimal times int", "amt * qty", "r.Amt.Mul(ssql.DecimalFromInt64(r.Qty, 0))", exprGoDecimal, ""},
		{"decimal beside float is float", "amt + price", "(r.Amt.Float64() + r.Price)", exprGoFloat, ""},
		{"decimal division is float", "amt / qty", "(r.Amt.Float64() / float64(r.Qty))", exprGoFloat, ""},
		{"decimal modulo stays decimal", "amt % 2", "r.Amt.Rem(ssql.DecimalFromInt64(2, 0))", exprGoDecimal, ""},
		{"decimal compares exactly", "amt > 1", "(r.Amt.Cmp(ssql.DecimalFromInt64(1, 0)) > 0)", exprGoBool, ""},
		{"decimal beside float compares as floats", "amt > price", "(r.Amt.Float64() > r.Price)", exprGoBool, ""},
		{"decimal rounds to places", "round(amt, 1)", "r.Amt.MustRescale(1)", exprGoDecimal, ""},
		{"decimal floor is scale 0", "floor(amt)", "r.Amt.Floor()", exprGoDecimal, ""},
		{"int of decimal truncates", "int(amt)", "ssql.MustInt64(r.Amt.Trunc())", exprGoInt, ""},
		{"float of decimal", "float(amt)", "r.Amt.Float64()", exprGoFloat, ""},
		{"decimal of int at scale", "decimal(qty, 2)", "ssql.DecimalFromInt64(r.Qty, 2)", exprGoDecimal, ""},
		{"decimal of float at scale", "decimal(price, 2)", "ssql.MustDecimalFromFloat(r.Price, 2)", exprGoDecimal, ""},
		{"negated decimal", "-amt", "r.Amt.Neg()", exprGoDecimal, ""},
		{"unary minus preserves type", "-pop", "exprfn.Neg(r.Pop)", exprGoInt, ""}, // checked: -MinInt64 is an error (DFC155 B)
		{"unary minus of a literal stays a literal", "-5 + pop", "exprfn.Add((-5), r.Pop)", exprGoInt, ""},
		{"unary minus of a float is bare", "-price", "(-r.Price)", exprGoFloat, ""},
		{"string concat", `city + "!"`, `(r.City + "!")`, exprGoString, ""},

		// bucket() (DFC121)
		{"bucket int keeps int", `bucket(pop, "10s")`, `exprfn.BucketInt64(r.Pop, 10000000000)`, exprGoInt, "github.com/rosscartlidge/ssql/v4/exprfn"},
		// DFC147 calendar functions over a time column: the pipeline zone
		// unless tz() names one; results are times or int64s.
		{"time part in the pipeline zone", `hour(when)`, `ssql.MustTimePart(r.When, "hour", ssql.StreamLocation())`, exprGoInt, "github.com/rosscartlidge/ssql/v4"},
		{"time part in a tz zone", `hour(tz(when, "Australia/Sydney"))`, `ssql.MustTimePart(r.When.In(exprLoc` + exprGoHash("Australia/Sydney") + `), "hour", exprLoc` + exprGoHash("Australia/Sydney") + `)`, exprGoInt, "github.com/rosscartlidge/ssql/v4"},
		{"date_trunc is a time", `date_trunc(when, "month")`, `ssql.MustTruncTime(r.When, "month", ssql.StreamLocation())`, exprGoTime, ""},
		{"date_add", `date_add(when, 1, "month")`, `ssql.MustAddCalendar(r.When, int64(1), "month", ssql.StreamLocation())`, exprGoTime, ""},
		{"date_diff", `date_diff("day", when, when)`, `ssql.MustDiffCalendar("day", r.When, r.When, ssql.StreamLocation())`, exprGoInt, ""},
		{"time compare", `when > date_add(when, 1, "day")`, `(r.When.Compare(ssql.MustAddCalendar(r.When, int64(1), "day", ssql.StreamLocation())) > 0)`, exprGoBool, ""},
		{"time equality", `when == when`, `r.When.Equal(r.When)`, exprGoBool, ""},
		{"bucket over a time", `bucket(when, "1h")`, `ssql.BucketTime(r.When, 3600000000000)`, exprGoTime, ""},
		{"now in the pipeline zone", `now()`, `time.Now().In(ssql.StreamLocation())`, exprGoTime, "time"},
		{"strftime in the pipeline zone", `strftime(when, "%Y-%m-%d")`, `ssql.MustFormatStrftime(r.When, "%Y-%m-%d", ssql.StreamLocation())`, exprGoString, ""},
		{"strptime of a string column", `strptime(city, "%d/%m/%Y")`, `ssql.MustParseTimeLayout(r.City, "%d/%m/%Y", "city")`, exprGoTime, ""},
		{"date with a strftime pattern", `date(city, "%d/%m/%Y")`, `ssql.MustParseTimeLayout(r.City, "%d/%m/%Y", "city")`, exprGoTime, ""},
		{"bucket float keeps float", `bucket(price, "3s")`, `exprfn.BucketFloat64(r.Price, 3000000000)`, exprGoFloat, "github.com/rosscartlidge/ssql/v4/exprfn"},

		// §2b comparison
		{"int literal compare", "pop > 15", "(r.Pop > 15)", exprGoBool, ""},
		{"float field int literal", "price > 15", "(r.Price > 15)", exprGoBool, ""},
		{"mixed compare promotes", "pop > price", "(float64(r.Pop) > r.Price)", exprGoBool, ""},
		{"numeric equality cross-width", "pop == 7.0", "(float64(r.Pop) == 7.0)", exprGoBool, ""},
		{"string compare", `city >= "M"`, `(r.City >= "M")`, exprGoBool, ""},
		{"chained comparison desugars", "1 < pop < 3", "((1 < r.Pop) && (r.Pop < 3))", exprGoBool, ""},

		// §2c missing fields and helpers
		{"has known field folds true", `has("pop")`, "true", exprGoBool, ""},
		{"has unknown field folds false", `has("nope")`, "false", exprGoBool, ""},
		{"getOr known field is the field", `getOr("pop", 0)`, "r.Pop", exprGoInt, ""},
		{"getOr unknown field is the default", `getOr("nope", 5)`, "5", exprGoInt, ""},
		{"coalesce on field is the field", "pop ?? 0", "r.Pop", exprGoInt, ""},
		{"coalesce on unknown is the default", "nope ?? 5", "5", exprGoInt, ""},

		// §2d built-ins
		{"len counts runes", "len(city)", "exprfn.RuneLen(r.City)", exprGoInt, exprfnImport},
		{"abs preserves int", "abs(pop)", "exprfn.Abs(r.Pop)", exprGoInt, exprfnImport},
		{"abs preserves float", "abs(price)", "exprfn.Abs(r.Price)", exprGoFloat, exprfnImport},
		{"round half away from zero", "round(price)", "math.Round(r.Price)", exprGoFloat, "math"},
		// DFC153 numeric functions: floats of floats, ints promoted
		{"sqrt of a float", "sqrt(price)", "math.Sqrt(r.Price)", exprGoFloat, "math"},
		{"sqrt promotes an int", "sqrt(pop)", "math.Sqrt(float64(r.Pop))", exprGoFloat, "math"},
		{"ln is natural", "ln(price)", "math.Log(r.Price)", exprGoFloat, "math"},
		{"log10", "log10(pop)", "math.Log10(float64(r.Pop))", exprGoFloat, "math"},
		{"log with a base", "log(2, pop)", "exprfn.Log(2, float64(r.Pop))", exprGoFloat, exprfnImport},
		{"atan2", "atan2(price, pop)", "math.Atan2(r.Price, float64(r.Pop))", exprGoFloat, "math"},
		{"pow", "pow(pop, 2)", "math.Pow(float64(r.Pop), 2)", exprGoFloat, "math"},
		{"trig", "cos(price)", "math.Cos(r.Price)", exprGoFloat, "math"},
		{"hyperbolic", "atanh(price)", "math.Atanh(r.Price)", exprGoFloat, "math"},
		{"degrees via exprfn", "degrees(pop)", "exprfn.Degrees(float64(r.Pop))", exprGoFloat, exprfnImport},
		{"pi", "pi() * 2", "(math.Pi * 2)", exprGoFloat, "math"},
		{"sign keeps int type out", "sign(price)", "exprfn.Sign(r.Price)", exprGoInt, exprfnImport},
		{"trunc is a float", "trunc(price)", "math.Trunc(r.Price)", exprGoFloat, "math"},
		{"round to places", "round(price, 2)", "exprfn.RoundTo(r.Price, 2)", exprGoFloat, exprfnImport},
		{"isfinite", "isfinite(price)", "(!math.IsNaN(r.Price) && !math.IsInf(r.Price, 0))", exprGoBool, "math"},
		{"isnan", "isnan(price)", "math.IsNaN(r.Price)", exprGoBool, "math"},
		{"gcd", "gcd(pop, qty)", "exprfn.GCD(r.Pop, r.Qty)", exprGoInt, exprfnImport},
		{"factorial", "factorial(qty)", "exprfn.Factorial(r.Qty)", exprGoInt, exprfnImport},
		{"lgamma", "lgamma(price)", "exprfn.Lgamma(r.Price)", exprGoFloat, exprfnImport},
		{"hash", "hash(pop)", "exprfn.Hash(r.Pop, 0)", exprGoInt, exprfnImport},
		{"hash with a seed", "hash(pop, 7)", "exprfn.Hash(r.Pop, 7)", exprGoInt, exprfnImport},
		{"md5", "md5(city)", "exprfn.MD5(r.City)", exprGoString, exprfnImport},
		{"ip of an inet", "ip(ip)", "r.Ip.String()", exprGoString, ""},
		{"ipint", "ipint(ip)", "r.Ip.Int128()", exprGoInt128, ""},
		{"ipnet", "ipnet(ip, 8)", "r.Ip.MustNetwork(8)", exprGoInet, ""},
		{"inet compare", `ip >= city`, "(r.Ip.Compare(ssql.MustParseInet(r.City)) >= 0)", exprGoBool, ssqlImport},
		{"isip of text", "isip(city)", "ssql.IsInetText(r.City)", exprGoBool, ssqlImport},
		{"uuid4", "uuid4()", "exprfn.UUID4()", exprGoString, exprfnImport},
		{"uuid7", "uuid7()", "exprfn.UUID7()", exprGoString, exprfnImport},
		{"uuid5", `uuid5("dns", city)`, `exprfn.UUID5("dns", r.City)`, exprGoString, exprfnImport},
		{"sha256 of a cast", "sha256(string(pop))", "exprfn.SHA256(strconv.FormatInt(r.Pop, 10))", exprGoString, exprfnImport},
		{"round coerces int arg", "round(pop)", "math.Round(float64(r.Pop))", exprGoFloat, "math"},
		{"floor", "floor(price)", "math.Floor(r.Price)", exprGoFloat, "math"},
		{"min same type uses builtin", "min(pop, qty)", "min(r.Pop, r.Qty)", exprGoInt, ""},
		{"int of float truncates", "int(price)", "int64(r.Price)", exprGoInt, ""},
		{"float of int", "float(pop)", "float64(r.Pop)", exprGoFloat, ""},
		{"string of int", "string(pop)", "strconv.FormatInt(r.Pop, 10)", exprGoString, "strconv"},
		{"string of time", "string(when)", "ssql.TimeText(r.When)", exprGoString, ssqlImport},
		{"upper", "upper(city)", "strings.ToUpper(r.City)", exprGoString, "strings"},
		{"pipe desugars", "city | upper()", "strings.ToUpper(r.City)", exprGoString, "strings"},
		{"contains operator", `city contains "x"`, `strings.Contains(r.City, "x")`, exprGoBool, "strings"},
		{"startsWith operator", `city startsWith "A"`, `strings.HasPrefix(r.City, "A")`, exprGoBool, "strings"},
		{"hasPrefix call form", `hasPrefix(city, "A")`, `strings.HasPrefix(r.City, "A")`, exprGoBool, "strings"},
		{"in list literal", `city in ["a", "b"]`, `((r.City == "a") || (r.City == "b"))`, exprGoBool, ""},
		{"in numeric list", "pop in [1, 2]", "((r.Pop == 1) || (r.Pop == 2))", exprGoBool, ""},
		{"ternary same type", `active ? "y" : "n"`, `func() string { if r.Active { return "y" }; return "n" }()`, exprGoString, ""},
		{"ternary numeric unifies to float", "active ? 1 : 2.5", "func() float64 { if r.Active { return 1 }; return 2.5 }()", exprGoFloat, ""},

		// logic
		{"and or not", `pop > 5 && !(city == "x") || active`,
			`(((r.Pop > 5) && !((r.City == "x"))) || r.Active)`, exprGoBool, ""},
		{"word operators", `pop > 5 and active`, `((r.Pop > 5) && r.Active)`, exprGoBool, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := exprToGo(tt.expr, schema, "r")
			if err != nil {
				t.Fatalf("exprToGo(%q) error: %v", tt.expr, err)
			}
			if tt.name == "float division no double wrap" {
				// price is already float64: no float64() wrap on the left.
				if strings.Contains(got.Src, "float64(r.Price)") {
					t.Errorf("redundant coercion of float field: %s", got.Src)
				}
				return
			}
			if got.Src != tt.wantSrc {
				t.Errorf("exprToGo(%q)\n  got  %s\n  want %s", tt.expr, got.Src, tt.wantSrc)
			}
			if got.Type != tt.wantType {
				t.Errorf("exprToGo(%q) type = %s, want %s", tt.expr, got.Type, tt.wantType)
			}
			if tt.wantImp != "" {
				found := false
				for _, imp := range got.Imports {
					if imp == tt.wantImp {
						found = true
					}
				}
				if !found {
					t.Errorf("exprToGo(%q) imports %v missing %q", tt.expr, got.Imports, tt.wantImp)
				}
			}
		})
	}
}

// TestExprToGoRecord pins the record-mode emission (expr-transpiler Phase
// 4): identifiers become typed ssql.GetOr calls with the type from the
// advisory map; all §2 semantics (division!, promotion) carry over.
func TestExprToGoRecord(t *testing.T) {
	advisory := map[string]string{
		"pop": "int64", "price": "float64", "city": "string", "active": "bool", "when": "time.Time",
	}

	tests := []struct {
		name     string
		expr     string
		wantSrc  string
		wantType exprGoType
	}{
		{"int field compare", "pop > 15", `(ssql.GetOr(r, "pop", int64(0)) > 15)`, exprGoBool},
		{"string field", `city == "Oslo"`, `(ssql.GetOr(r, "city", "") == "Oslo")`, exprGoBool},
		{"division is float", "pop / 2", `(float64(ssql.GetOr(r, "pop", int64(0))) / 2)`, exprGoFloat},
		{"int arithmetic stays int", "pop + 1", `exprfn.Add(ssql.GetOr(r, "pop", int64(0)), 1)`, exprGoInt},
		{"mixed promotes", "pop + price", `(float64(ssql.GetOr(r, "pop", int64(0))) + ssql.GetOr(r, "price", float64(0)))`, exprGoFloat},
		{"bool field", "active", `ssql.GetOr(r, "active", false)`, exprGoBool},
		{"has folds against advisory", `has("pop") && has("nope")`, "(true && false)", exprGoBool},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := exprToGoRecord(tt.expr, advisory, "r")
			if err != nil {
				t.Fatalf("exprToGoRecord(%q) error: %v", tt.expr, err)
			}
			if got.Src != tt.wantSrc {
				t.Errorf("exprToGoRecord(%q)\n  got  %s\n  want %s", tt.expr, got.Src, tt.wantSrc)
			}
			if got.Type != tt.wantType {
				t.Errorf("type = %s, want %s", got.Type, tt.wantType)
			}
		})
	}

	t.Run("advisory time field reads with a zero default", func(t *testing.T) {
		got, err := exprToGoRecord(`hour(when)`, advisory, "r")
		if err != nil {
			t.Fatalf("time.Time advisory field: %v", err)
		}
		if want := `ssql.MustTimePart(ssql.GetOr(r, "when", time.Time{}), "hour", ssql.StreamLocation())`; got.Src != want {
			t.Errorf("got %s\nwant %s", got.Src, want)
		}
	})
	t.Run("unknown field errors", func(t *testing.T) {
		_, err := exprToGoRecord("missing > 5", advisory, "r")
		if err == nil {
			t.Fatalf("unknown field accepted")
		}
	})
}

// TestExprToGoMatches pins the hoisted-regex emission for `matches`.
func TestExprToGoMatches(t *testing.T) {
	got, err := exprToGo(`city matches "^A"`, exprGoTestSchema(), "r")
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if !strings.Contains(got.Src, ".MatchString(r.City)") {
		t.Errorf("src = %s, want a .MatchString(r.City) call", got.Src)
	}
	if len(got.Hoisted) != 1 || !strings.Contains(got.Hoisted[0], `regexp.MustCompile("^A")`) {
		t.Errorf("hoisted = %v, want one regexp.MustCompile var", got.Hoisted)
	}
	// Content-addressed name: the same pattern must produce the identical
	// declaration (so the assembler's dedup collapses them).
	again, err := exprToGo(`city matches "^A"`, exprGoTestSchema(), "r")
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	if again.Hoisted[0] != got.Hoisted[0] {
		t.Errorf("same pattern produced different hoisted decls: %q vs %q", got.Hoisted[0], again.Hoisted[0])
	}
}

// TestExprToGoErrors: every refusal must be loud and name the construct —
// the caller turns these into fallback decisions, and -explain (Phase 1.5)
// will surface the text.
func TestExprToGoErrors(t *testing.T) {
	schema := exprGoTestSchema()

	tests := []struct {
		name    string
		expr    string
		wantErr string // substring the error must contain
	}{
		{"unknown identifier", "missing > 5", `unknown field "missing"`},
		{"unknown identifier lists fields", "missing > 5", "pop, price, qty, city, active, when"},
		{"string plus int", `city + 1`, "numeric"},
		{"string compared to int", `city > 5`, "cannot compare"},
		{"cross-type equality", `city == 7`, "cannot compare"},
		{"time compared with a number", `when > 5`, "cannot compare time.Time"},
		{"time arithmetic is the VM's", `when - when`, "numeric"},
		{"date_trunc needs a literal unit", `date_trunc(when, city)`, "literal unit"},
		{"date_trunc bad unit", `date_trunc(when, "fortnight")`, "fortnight"},
		{"part over a string column", `hour(city)`, "time column"},
		{"tz bad zone", `tz(when, "Mars/Olympus")`, "Mars"},
		{"strftime bad directive", `strftime(when, "%Q")`, "%Q"},
		{"strptime slow directive", `strptime(city, "%j")`, "cannot be parsed"},
		{"float modulo", "price % 2", "integer"},
		{"log with one argument names ln and log10", "log(pop)", "ln(x) is the natural logarithm"},
		{"sqrt of a string", "sqrt(city)", "numeric"},
		{"gcd of a float", "gcd(price, qty)", "integer"},
		{"hash of a float", "hash(price)", "integer"},
		{"md5 of an int", "md5(pop)", "string"},
		{"uuid5 of an int", `uuid5("dns", pop)`, "string"},
		{"uuid5 bad namespace", `uuid5("dnsx", city)`, "not a UUID or one of dns"},
		{"uuid4 with an argument", "uuid4(pop)", "no arguments"},
		{"round places must be an int", "round(price, price)", "integer"},
		{"dynamic matches pattern", "city matches city", "literal pattern"},
		// The VM returns the winning operand with its OWN type (min(-3, -2.5)
		// is int64 -3) — caught by the differential harness on its first run;
		// no static Go type can express it.
		{"mixed min keeps winner type", "min(pop, price)", "winner's type"},
		{"in non-literal list", "pop in pop", "list literal"},
		{"unsupported function", `fromJSON(city)`, `function "fromJSON"`},
		{"coalesce non-field", `upper(city) ?? "x"`, "field on the left"},
		{"int of string", `int(city)`, "int() of a string"},
		{"ternary mixed branches", `active ? 1 : "x"`, "incompatible types"},
		{"map literal", `{a: 1}`, "no native Go emission"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := exprToGo(tt.expr, schema, "r")
			if err == nil {
				t.Fatalf("exprToGo(%q) succeeded, want error containing %q", tt.expr, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("exprToGo(%q) error %q does not contain %q", tt.expr, err.Error(), tt.wantErr)
			}
		})
	}
}

// TestExprToGoBool enforces the boolean-result contract for -if-expr.
func TestExprToGoBool(t *testing.T) {
	schema := exprGoTestSchema()
	if _, err := exprToGoBool("pop > 5", schema, "r"); err != nil {
		t.Errorf("bool predicate rejected: %v", err)
	}
	if _, err := exprToGoBool("pop + 5", schema, "r"); err == nil {
		t.Errorf("non-bool expression accepted as predicate")
	} else if !strings.Contains(err.Error(), "not a boolean predicate") {
		t.Errorf("error %q should name the boolean contract", err)
	}
}

// A `json` field (a nested value held as its text) has no native emission:
// len(), indexing, member access and even a bare reference mean the list
// or map, which only the VM has (DFC144 Level 1). A silent string-length
// len() would be the wrong answer the CLI gave before 2026-10-08.
func TestExprToGoNestedFieldRefuses(t *testing.T) {
	schema := &lib.TypedSchema{TypeName: "Row", Fields: []lib.TypedSchemaField{
		{Name: "tags", GoName: "Tags", GoType: "string", JSON: true},
		{Name: "n", GoName: "N", GoType: "int64"},
	}}
	for _, expr := range []string{"len(tags)", `tags == "x"`, "tags + 1"} {
		if _, err := exprToGo(expr, schema, "r"); err == nil || !strings.Contains(err.Error(), "nested value") {
			t.Errorf("exprToGo(%q) = %v, want a nested-value refusal", expr, err)
		}
	}
	// Indexing and `in` over a field refuse before the field is even
	// looked at (member access, non-literal list): still a refusal.
	for _, expr := range []string{"tags[0]", `"go" in tags`} {
		if _, err := exprToGo(expr, schema, "r"); err == nil {
			t.Errorf("exprToGo(%q) succeeded; it must refuse (VM fallback)", expr)
		}
	}
	if _, err := exprToGoRecord("len(tags)", map[string]string{"tags": "json", "n": "int64"}, "r"); err == nil || !strings.Contains(err.Error(), "json") {
		t.Errorf("record advisory json field: %v, want a refusal naming json", err)
	}
	if _, err := exprToGo("n + 1", schema, "r"); err != nil {
		t.Errorf("a scalar beside a json field still transpiles: %v", err)
	}
}
