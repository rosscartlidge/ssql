package lib

import "fmt"
import "os"

// Op is the language-neutral operation descriptor on a CodeFragment
// (DFC123 slice 2, DFC099 §4a): what the stage MEANS, structurally,
// alongside the command-owned Go lowering in Code.
//
// AUTHORITY INVARIANT (DFC123 §5): Op describes; Code lowers. Op's
// consumers are the backends that cannot call Go functions anyway —
// today the `generate ssql` optimiser (which previously re-tokenized
// the shell-quoted Command string, a lossy round-trip: its tokenizer
// cannot even represent an embedded single quote). Backends MUST fall
// back to Command-string parsing when Op is absent: fragments can
// arrive from an older ssql across an SSH boundary, and version skew
// must degrade to the old behavior, never to a wrong parse.
//
// Argv is the stage's own argument vector (after the command name),
// taken verbatim from the emitting process's os.Args — lossless by
// construction, no quoting round-trip. Kind is the command name
// (os.Args[1]). Fields/Args carry per-command structured facts and
// are populated incrementally as backends grow consumers for them
// (slice 3: the SQL translator).
type Op struct {
	Kind   string         `json:"kind"`
	Argv   []string       `json:"argv,omitempty"`
	Fields []string       `json:"fields,omitempty"`
	Args   map[string]any `json:"args,omitempty"`

	// Order is the command's declared effect on record order (DFC123
	// §7 / slice 4): OrderTransparent, OrderReset, or OrderConsumes.
	// Empty means undeclared — consumers must treat that as
	// OrderConsumes (the conservative default: never assume a stage
	// ignores order). Declared by the command via DeclareOrder in its
	// Register function; stamped here so the optimiser reads the
	// command's own statement instead of a central table.
	Order string `json:"order,omitempty"`
}

// Order behaviors. A stage is:
//   - OrderTransparent: neither consumes nor destroys input order
//     (where, include, rename, …) — a sort upstream still reaches
//     whatever follows.
//   - OrderReset: destroys input order without consuming it (sort,
//     top, group-by, resample) — a sort whose output flows only
//     through transparent stages into a reset did nothing observable.
//   - OrderConsumes: input order affects the result (limit selects
//     WHICH rows, window aggregates neighbours, tee/to fix output
//     order). The default for anything undeclared.
const (
	OrderTransparent = "transparent"
	OrderReset       = "reset"
	OrderConsumes    = "consumes"
)

// orderRegistry holds each command's declaration, keyed by the kind
// that appears as os.Args[1]. Populated at registration time.
var orderRegistry = map[string]string{}

// DeclareOrder records a command's order behavior. Call it from the
// command's Register function — the declaration lives with the
// command (DFC115: the command is the authority on itself), and the
// fragment constructors stamp it onto every Op the command emits.
func DeclareOrder(kind, order string) {
	switch order {
	case OrderTransparent, OrderReset, OrderConsumes:
	default:
		panic(fmt.Errorf("lib.DeclareOrder: unknown order behavior %s for %s", order, kind))
	}
	orderRegistry[kind] = order
}

// orderFlagOverrides records commands whose order behavior depends on
// one of their flags: group-by is OrderReset, but `group-by -presorted`
// CONSUMES order (it groups contiguous runs, so a sort feeding it is
// load-bearing — the optimiser dropped that sort and every codegen lane
// grouped row by row until v4.99.0), and so does a group-by with an
// aggregate that reads the rows' arrival order (-first, -last, a
// -stream-expr fold…; DFC156 found the sort before such a group-by
// dropped too). Several flags may override one kind.
var orderFlagOverrides = map[string][]struct{ flag, order string }{}

// DeclareOrderWhenFlag records that KIND behaves as ORDER when FLAG is
// present on its argv, overriding DeclareOrder's default. Call it from
// the command's Register function next to DeclareOrder, once per flag.
func DeclareOrderWhenFlag(kind, flag, order string) {
	switch order {
	case OrderTransparent, OrderReset, OrderConsumes:
	default:
		panic(fmt.Errorf("lib.DeclareOrderWhenFlag: unknown order behavior %s for %s", order, kind))
	}
	orderFlagOverrides[kind] = append(orderFlagOverrides[kind], struct{ flag, order string }{flag, order})
}

// OrderForArgv is the order behavior of one invocation: the flag
// override when one of its flags is present, else the declared default
// ("" if undeclared). Backends that must fall back to argv (Op-less
// fragments) can call it with the parsed kind and args.
func OrderForArgv(kind string, argv []string) string {
	for _, ov := range orderFlagOverrides[kind] {
		for _, a := range argv {
			if a == ov.flag {
				return ov.order
			}
		}
	}
	return orderRegistry[kind]
}

// DeclaredOrder returns a command's declared order behavior, or ""
// when the command has not declared one.
func DeclaredOrder(kind string) string {
	return orderRegistry[kind]
}

// opFromProcessArgs builds the Op for the CURRENT process's stage from
// os.Args, mirroring getCommandString's -generate/-g filtering so Op
// and Command always describe the same invocation. Returns nil when
// the process has no subcommand (nothing to describe).
//
// Called only by the fragment constructors, and only for fragments
// carrying a non-empty Command: a command's continuation fragments
// (e.g. group-by's second fragment) pass command == "" and stay
// Op-less, exactly as they are Command-less — one stage, one Op.
// StripGenerateFlag returns a command line (the subcommand path first, as
// os.Args[1:]) without the -generate / -g flag, which the generation
// context implies. It asks the command's own parser (autocli's
// WithoutFlag, registered by SetFlagRemover), so a word spelled -generate
// that is something else stays: a flag's argument (`where -if name eq
// -generate` lost its value in generate ssql and sql until 2026-12-20,
// TODO triage item 4) or the VALUE of an -arg (a column really can be
// called "-generate": DFC134 §5.2).
func StripGenerateFlag(args []string) []string {
	if flagRemover == nil {
		panic(fmt.Errorf("lib.StripGenerateFlag: no flag remover registered (lib.SetFlagRemover from the program's root command)"))
	}
	out, _ := flagRemover(args, "-generate")
	return out
}

// flagRemover is the root command's WithoutFlag. lib cannot import the
// command tree, so each entry point (cmd/ssql, the playground) registers
// it: a word list is read only by the parser that owns its grammar
// (DFC115), never by a second scan here.
var flagRemover func(args []string, name string) ([]string, bool)

// SetFlagRemover registers the program's flag remover: its root command's
// WithoutFlag.
func SetFlagRemover(f func(args []string, name string) ([]string, bool)) { flagRemover = f }

func opFromProcessArgs() *Op {
	if len(os.Args) < 2 {
		return nil
	}
	op := &Op{Kind: os.Args[1], Argv: StripGenerateFlag(os.Args[1:])[1:]}
	op.Order = OrderForArgv(op.Kind, op.Argv)
	return op
}

// The accessors below tolerate the JSON round-trip: fragment streams
// cross process boundaries as JSON, so Args values decode as float64
// and []any regardless of what the emitting command stored.

// Str returns Args[key] as a string.
func (o *Op) Str(key string) (string, bool) {
	if o == nil || o.Args == nil {
		return "", false
	}
	s, ok := o.Args[key].(string)
	return s, ok
}

// StrList returns Args[key] as a string slice (accepting []string or
// a JSON-decoded []any of strings).
func (o *Op) StrList(key string) ([]string, bool) {
	if o == nil || o.Args == nil {
		return nil, false
	}
	switch v := o.Args[key].(type) {
	case []string:
		return v, true
	case []any:
		out := make([]string, 0, len(v))
		for _, e := range v {
			s, ok := e.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// Int64 returns Args[key] as an int64 (accepting int64, int, or the
// JSON-decoded float64).
func (o *Op) Int64(key string) (int64, bool) {
	if o == nil || o.Args == nil {
		return 0, false
	}
	switch v := o.Args[key].(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	}
	return 0, false
}
