package commands

import (
	"fmt"

	"github.com/rosscartlidge/ssql/v4"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib"
	"github.com/rosscartlidge/ssql/v4/cmd/ssql/lib/runtime"
)

// exprCheck is one expression a stage evaluates, and how to find the
// fields it reads that a header lacks.
type exprCheck struct {
	what    string // the flag and its expression, for the message: -set-expr 'a * 2'
	unknown func(fields []string) ([]string, error)
}

// rowExprCheck is an expression evaluated per row (-set-expr, -if-expr):
// exec's first-record check, against the header. declared are the
// clause's parameter names.
func rowExprCheck(flag, expression string, declared []string) exprCheck {
	return exprCheck{
		what: fmt.Sprintf("%s %s", flag, ssql.ShellQuote(expression)),
		unknown: func(fields []string) ([]string, error) {
			return runtime.UnknownExprFields(expression, fields, declared)
		},
	}
}

// checkExprFields refuses, with the input's header and before any row, an
// expression that reads a field the header lacks: the error exec raised
// only at the first record, which schema mode, `run -check` and a
// header-only input never reach. Until 2026-11-29 they all accepted
// `update -set-expr diff 'top_earner_wage - avg_wage'` after a group-by
// that made no top_earner_wage, and the FAQ called it checked (DFC170).
// An expression that does not compile is left to the stage's own
// compile, which reports it.
func checkExprFields(schema *lib.Schema, command string, checks []exprCheck) error {
	if schema == nil {
		return nil // no header: the first-record check remains
	}
	for _, c := range checks {
		missing, err := c.unknown(schema.Fields)
		if err != nil || len(missing) == 0 {
			continue
		}
		return ssql.UnknownFieldsError(command+" "+c.what, missing, schema.Fields)
	}
	return nil
}

// aggExprCheck is a `group-by -expr` aggregation: ExprAgg's names.
func aggExprCheck(expression string) exprCheck {
	return exprCheck{
		what: "-expr " + ssql.ShellQuote(expression),
		unknown: func(fields []string) ([]string, error) {
			return ssql.ExprAggUnknownFields(expression, fields)
		},
	}
}

// foldExprCheck is a `-stream-expr INIT EVERY FINAL` fold, group-by's or
// window's: the fold's own scopes (ssql.FoldUnknownFields).
func foldExprCheck(initExpr, everyExpr, finalExpr string) exprCheck {
	return exprCheck{
		what: fmt.Sprintf("-stream-expr %s %s %s", ssql.ShellQuote(initExpr), ssql.ShellQuote(everyExpr), ssql.ShellQuote(finalExpr)),
		unknown: func(fields []string) ([]string, error) {
			return ssql.FoldUnknownFields(initExpr, everyExpr, finalExpr, fields)
		},
	}
}
