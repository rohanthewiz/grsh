package interp

import (
	"fmt"
	"go/ast"
	"reflect"
	"strings"
)

// What a call with more than one result means where it is not the whole
// right side of an assignment: an argument, an operand, a condition, an
// index (N-054).
//
// Go has two rules here, and grsh keeps one of them and bends the other:
//
//   - f(g()), g() the ONLY argument: Go passes all of g's results as f's
//     arguments. grsh does too -- unless g's last result is an error and
//     f does not declare exactly g's results. Then the single-value rule
//     below applies instead, which is what keeps the idiom grsh teaches,
//     `lines(readFile(p))` and `fmt.Println(json.Parse(...))`, working
//     where Go refuses it or prints a trailing <nil>.
//
//   - anywhere else one value is wanted: Go refuses a multi-value call
//     outright. grsh takes the first value of a (T, error) call, applying
//     the error-return convention that `v := g()` applies -- a non-nil
//     error aborts -- and refuses every other shape with Go's message.
//
// Laid out as the decision it is:
//
//	                       g() has 2+ results
//	                               │
//	            sole argument of a function whose params are known?
//	                 no ──────────────┴────────────── yes
//	                 │                                 │
//	                 │                    g's last result is error?
//	                 │              no ────────────┴──────────── yes
//	                 │              │                             │
//	                 │        SPREAD (Go's rule);     f non-variadic with exactly
//	                 │        a count mismatch is     len(results) params?
//	                 │        Go's too many / not     yes → SPREAD, error included
//	                 │        enough arguments        no  ─┐
//	                 ▼                                     ▼
//	         ┌──────────────────── single-value rule ────────────────────┐
//	         │ $(...)        → its stdout; never aborts (status() reports) │
//	         │ (T, error)    → T; a non-nil error aborts                   │
//	         │ anything else → multiple-value g() (value of type (...))    │
//	         │                 in single-value context                     │
//	         └─────────────────────────────────────────────────────────────┘
//
// Why the error case does not spread into a variadic f: fmt.Println is
// the variadic function a script hands a (T, error) to, and there the
// spread would print a trailing <nil> after every success -- and, worse,
// print a failure and carry on, which is the silent continuation the
// convention exists to stop. A function that DECLARES the error, say
// `func must(s string, err error) string`, asked for it, so it gets it.
//
// Builtins (len, append, min, println, ...) take the single-value rule
// only. Go spreads into its variadic ones too, but they check their
// argument count against the source text before evaluating anything, and
// `min(two())` is not an idiom worth reshaping them for; the rule refuses
// it loudly rather than computing something else.
//
// Before this, every one of these contexts quietly took the first value
// and dropped the rest -- the error included -- so `lines(readFile("nope"))`
// ran on "" and `fmt.Println(strconv.Atoi("x"))` printed 0.

// resultSig is the declared result list of the call that most recently
// returned: a script function's signature, or a registry function's
// reflect type. At most one is set.
//
// The rule above needs g's DECLARED results, not the values it returned:
// a nil error and a nil *P arrive as the same untyped nil, so the values
// alone cannot tell `(int, error)` from `(int, *P)`. Every call that
// can return more than one value -- $(...) aside, which the rule names
// by its syntax -- goes through callClosure or callReflect, and each
// records its signature as the last thing it does. Read immediately after
// evaluating g, before anything else can run, the field is g's.
//
// A side channel rather than a return value because evalCall's []Value is
// the currency of a dozen call paths; this costs one two-word store per
// call and is read only when a call yields 2+ values somewhere other than
// an assignment.
type resultSig struct {
	ft *ast.FuncType // a script function or method
	rt reflect.Type  // a registry function, or a method on a Go value
}

// errLast reports whether the last declared result is `error`.
func (s resultSig) errLast() bool {
	switch {
	case s.ft != nil:
		r := s.ft.Results
		if r == nil || len(r.List) == 0 {
			return false
		}
		id, ok := r.List[len(r.List)-1].Type.(*ast.Ident)
		return ok && id.Name == "error"
	case s.rt != nil:
		n := s.rt.NumOut()
		return n > 0 && s.rt.Out(n-1) == errorInterface
	}
	return false
}

// render spells the result types as Go's messages do: "(int, error)".
// vals stand in when there is no signature, which nothing is expected to
// reach; it keeps the message useful rather than empty if something does.
func (s resultSig) render(vals []Value) string {
	var parts []string
	switch {
	case s.ft != nil && s.ft.Results != nil:
		for _, f := range s.ft.Results.List {
			// `(a, b int)` is two results of one field.
			for range max(len(f.Names), 1) {
				parts = append(parts, exprText(f.Type))
			}
		}
	case s.rt != nil:
		for i := range s.rt.NumOut() {
			parts = append(parts, goTypeText(s.rt.Out(i)))
		}
	default:
		for _, v := range vals {
			parts = append(parts, valTypeName(v))
		}
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// calleeShape is f's parameter list, as the spread rule needs it: a
// script function's -- less a method's receiver, which the function's
// own parameter list carries first -- or a Go function's reflect type.
// The zero value is an unknown callee, which never spreads.
type calleeShape struct {
	cl   *Closure
	skip int // leading parameters that are not arguments: 1 for a method
	rt   reflect.Type
}

// shapeOf describes fn as a callee. Built only on the path that needs
// it, so an ordinary call never pays the reflect.ValueOf.
func shapeOf(fn Value, skip int) calleeShape {
	if cl, ok := fn.(*Closure); ok {
		return calleeShape{cl: cl, skip: skip}
	}
	if fv := reflect.ValueOf(fn); fv.Kind() == reflect.Func {
		return calleeShape{rt: fv.Type()}
	}
	return calleeShape{}
}

// params returns the number of declared parameters (the variadic one
// counted once), whether the last is variadic, and whether the shape is
// known at all.
func (s calleeShape) params() (n int, variadic, known bool) {
	switch {
	case s.cl != nil:
		ps := s.cl.paramList()
		if s.skip > len(ps) {
			return 0, false, false
		}
		ps = ps[s.skip:]
		return len(ps), len(ps) > 0 && ps[len(ps)-1].variadic, true
	case s.rt != nil:
		return s.rt.NumIn(), s.rt.IsVariadic(), true
	}
	return 0, false, false
}

// render spells the parameter types as Go's "want (...)" does.
func (s calleeShape) render() string {
	var parts []string
	switch {
	case s.cl != nil:
		ps := s.cl.paramList()
		for _, p := range ps[min(s.skip, len(ps)):] {
			parts = append(parts, exprText(p.texpr))
		}
	case s.rt != nil:
		n := s.rt.NumIn()
		for i := range n {
			if i == n-1 && s.rt.IsVariadic() {
				parts = append(parts, "..."+goTypeText(s.rt.In(i).Elem()))
				continue
			}
			parts = append(parts, goTypeText(s.rt.In(i)))
		}
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// goTypeText is a Go type as a script would write it: the script's own
// struct names (scriptTypeName), and `any` for the empty interface that
// reflect spells `interface {}`.
func goTypeText(t reflect.Type) string {
	return strings.ReplaceAll(scriptTypeName(t), "interface {}", "any")
}

// callText names a call in a message: `two()` when it takes nothing, and
// `strconv.Atoi(...)` when it takes something -- the position the error
// carries points at the arguments, and rendering them would need an AST
// printer (see exprText for what that costs the binary).
func callText(c *ast.CallExpr) string {
	if len(c.Args) == 0 {
		return exprText(c.Fun) + "()"
	}
	return exprText(c.Fun) + "(...)"
}

// singleOf applies the single-value rule to the results of call g, which
// has already yielded vals (two or more). sig is g's signature, read by
// the caller straight after evaluating g.
func (in *Interp) singleOf(g *ast.CallExpr, vals []Value, sig resultSig) (Value, error) {
	// $(...)'s second value is its exit as an error, and a single-value
	// capture never aborts: a non-zero exit is data, reported through
	// status(). `lines($(grep x f))` on no match is an empty list.
	if isCaptureCall(g) {
		return vals[0], nil
	}
	// The error-return convention, exactly as `v := g()` applies it
	// (assignRHS): the value, or an abort carrying the error.
	if len(vals) == 2 && sig.errLast() {
		if e, ok := vals[1].(error); ok && e != nil {
			return nil, in.wrapAt(g, e)
		}
		return vals[0], nil
	}
	// (T, U) and (T, U, error): there is no one value to pick without
	// discarding a result the script did not say to discard.
	return nil, in.errAt(g, fmt.Sprintf("multiple-value %s (value of type %s) in single-value context",
		callText(g), sig.render(vals)))
}

// fitReturn fits the values a return statement yielded to the results cl
// declares: how many there are (N-068), then the type of each (N-076). vals
// is not empty; a bare `return` has nothing to fit.
//
// THE COUNT. A return is an assignment to the function's results, so one
// expression that yields too many follows the rule `x := g()` does (fitRHS):
//
//	func f() string { return $(date) }          the output; status() has the rest
//	func f() int    { return strconv.Atoi(s) }  the number, or an abort
//	func f() string { return v.(string) }       the string, or an abort
//
// All of g's values used to be passed on whatever f declared, so each of
// these returned two and `x := f()` was refused in f's name, for a mistake
// that is not in the caller and that Go would not call one in the last case.
// A function that declares NO results is left alone: `return g()` is how
// some scripts write "do this and leave", and nothing receives the values.
//
// THE TYPES. Each value converts to its declared type as an argument does to
// its parameter's, so `func half() float64 { return 1 }` returns 1.0 and
// half()/2 is 0.5. It used to return the int, and half()/2 was 0. Named
// results are converted by their bindings, in namedResults.assign.
//
// The conversion writes into vals, which is this call's to write: a returned
// slice belongs to whoever receives it (see Interp.retBuf).
func (in *Interp) fitReturn(cl *Closure, vals []Value) ([]Value, error) {
	// Read directly once resolved: resultTypes is the first call's work.
	var results []param
	if cl.outReady {
		results = cl.params[cl.nIn:]
	} else {
		results = in.resultTypes(cl)
	}
	want := len(results)
	if want == 0 {
		// None are declared, or they are named.
		if want = cl.Fn.Type.Results.NumFields(); want == 0 {
			return vals, nil
		}
	}
	if len(vals) != want {
		var err error
		if vals, err = in.fitReturnCount(cl, want, vals); err != nil {
			return nil, err
		}
	}
	for i := range results {
		t := results[i].typ
		if t == nil {
			continue
		}
		// Nearly every return is already of its declared scalar type, and
		// this runs on every call. So that case is settled here, on one
		// type word, without copying the descriptor for coerceField or
		// writing back a value that did not change. A struct and a pointer
		// say too little in their type word, hence ST and el.
		if t.ST == nil && t.el == nil && reflect.TypeOf(vals[i]) == t.RT {
			continue
		}
		if t == errorDesc {
			if err := in.checkError(vals[i]); err != nil {
				return nil, in.wrapAt(in.lastReturn, err)
			}
			continue
		}
		v, err := coerceField(*t, vals[i])
		if err != nil {
			return nil, in.wrapAt(in.lastReturn, err)
		}
		vals[i] = v
	}
	return vals, nil
}

// fitReturnCount is fitReturn's first half, for a count that is not already
// right. What the rule cannot fit is reported in Go's words, at the return.
func (in *Interp) fitReturnCount(cl *Closure, want int, vals []Value) ([]Value, error) {
	// lastReturn is the statement that yielded vals: it is recorded after
	// the results are evaluated, and nothing has run since.
	n, have := in.lastReturn, resultSig{}
	if len(n.Results) == 1 && len(vals) > 1 {
		e := ast.Unparen(n.Results[0])
		if ta, ok := e.(*ast.TypeAssertExpr); ok && want == 1 {
			// The ok value was not asked for, so a failure is an error, as
			// in eval1.
			if held, _ := vals[1].(bool); !held {
				return nil, in.errAt(ta, "type assertion failed")
			}
			return vals[:1], nil
		}
		if _, ok := e.(*ast.CallExpr); ok {
			// The signature is read before the message is built and after
			// fitRHS, which evaluates nothing.
			fitted, err := in.fitRHS(e, want, vals)
			if err != nil || len(fitted) == want {
				return fitted, err
			}
			have = in.lastSig
		}
	}
	what := "too many"
	if len(vals) < want {
		what = "not enough"
	}
	return nil, in.errAt(n, fmt.Sprintf("%s return values: have %s, want %s",
		what, have.render(vals), resultSig{ft: cl.Fn.Type}.render(nil)))
}

// evalArgsFor evaluates call's arguments for callee fn, applying the
// spread rule when the only argument is itself a call. skip is the number
// of fn's declared parameters that are not arguments (a method's
// receiver); name is fn's name for messages.
//
// Every other shape -- no arguments, several, one that is not a call, or
// a $(...) capture -- is evalArgs unchanged, so the common call pays one
// length check and one type switch for this.
func (in *Interp) evalArgsFor(env *Env, call *ast.CallExpr, fn Value, skip int, name string) ([]Value, error) {
	if len(call.Args) != 1 {
		return in.evalArgs(env, call)
	}
	// f((g())) spreads as f(g()) does, in Go as here: the parentheses
	// do not make g single-valued.
	g, ok := ast.Unparen(call.Args[0]).(*ast.CallExpr)
	if !ok || isCaptureCall(g) {
		return in.evalArgs(env, call)
	}
	vals, err := in.evalExpr(env, g)
	if err != nil {
		return nil, err
	}
	switch len(vals) {
	case 0:
		return nil, in.errAt(g, "expression has no value")
	case 1:
		// The overwhelmingly common case: f(g(x)) with a single-result
		// g. A fresh slice, as evalArgs would make, because vals may be
		// a slice the callee still holds (a return statement's values).
		return []Value{copyOnStore(vals[0])}, nil
	}
	// Read before anything else runs: the next call to return replaces it.
	sig := in.lastSig

	shape := shapeOf(fn, skip)
	n, variadic, known := shape.params()
	switch {
	case known && !sig.errLast():
		// Go's rule, Go's messages. A count mismatch is reported here
		// rather than by the callee, whose "expects 1 argument(s), got
		// 2" would puzzle a reader looking at one argument.
		if !variadic && len(vals) > n {
			return nil, in.errAt(g, fmt.Sprintf("too many arguments in call to %s: have %s, want %s",
				name, sig.render(vals), shape.render()))
		}
		if (!variadic && len(vals) < n) || (variadic && len(vals) < n-1) {
			return nil, in.errAt(g, fmt.Sprintf("not enough arguments in call to %s: have %s, want %s",
				name, sig.render(vals), shape.render()))
		}
		return spreadArgs(vals), nil
	case known && !variadic && len(vals) == n:
		// f declares exactly g's results, error included: `must(g())`.
		return spreadArgs(vals), nil
	}
	v, err := in.singleOf(g, vals, sig)
	if err != nil {
		return nil, err
	}
	return []Value{copyOnStore(v)}, nil
}

// spreadArgs makes g's results f's arguments. Each is copied on the way
// in, as evalArgs copies every argument: a struct is passed by value.
func spreadArgs(vals []Value) []Value {
	args := make([]Value, len(vals))
	for i, v := range vals {
		args[i] = copyOnStore(v)
	}
	return args
}
