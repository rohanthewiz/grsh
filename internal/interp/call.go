package interp

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/grsh/internal/stdlibreg"
	"github.com/rohanthewiz/serr"
)

const maxCallDepth = 10_000

// ---- the shell bridge ----

// runShellStmt executes a statement-position __shell(n): stdio inherited,
// errexit honored.
func (in *Interp) runShellStmt(env *Env, call *ast.CallExpr) (control, error) {
	list, err := in.tabEntry(call)
	if err != nil {
		return control{}, err
	}
	// RunStmt applies errexit itself and reports it as an ExitErr, the same
	// as an `exit` in the list. The status alone is not enough to decide
	// here: it does not say whether an && or || had already looked at the
	// failure, or whether an earlier command of `a; b` failed.
	//
	// The status needs no handling when err is nil: the shell state has it,
	// for status(), ok() and $?.
	_, err = shellexec.RunStmt(in.sh, list, &wordEval{in: in, env: env, node: call}, in.sh.IO)
	return control{}, err // nil, ExitErr or an internal error
}

// evalCapture runs $(...): buffered stdout, trailing newlines trimmed.
// Yields (output, error) — single-value contexts drop the error.
func (in *Interp) evalCapture(env *Env, call *ast.CallExpr) ([]Value, error) {
	list, err := in.tabEntry(call)
	if err != nil {
		return nil, err
	}
	out, status, err := shellexec.Capture(in.sh, list, &wordEval{in: in, env: env, node: call})
	if err != nil {
		return nil, err
	}
	var cmdErr Value
	if status != 0 {
		cmdErr = in.sh.FromCommand(serr.New("command failed", "status", strconv.Itoa(status), "loc", in.pos(call)))
	}
	return []Value{out, cmdErr}, nil
}

// tabEntry resolves __shell(n)/__capture(n) to its side-table fragment.
func (in *Interp) tabEntry(call *ast.CallExpr) (*shellparse.CmdList, error) {
	if len(call.Args) != 1 {
		return nil, in.errAt(call, "internal: malformed shell reference")
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok || lit.Kind != token.INT {
		return nil, in.errAt(call, "internal: malformed shell reference")
	}
	i, err := strconv.Atoi(lit.Value)
	if err != nil || i < 0 || i >= len(in.tab) {
		return nil, in.errAt(call, "internal: shell table index out of range")
	}
	return in.tab[i], nil
}

// wordEval lets shellexec evaluate {expr} interpolations in the
// environment current at the moment the shell fragment runs. node is the
// enclosing __shell/__capture call, whose position anchors error messages
// (the fragment source itself has no coordinates of its own).
type wordEval struct {
	in   *Interp
	env  *Env
	node ast.Node
}

// Loc is the line of the command whose words these are, for the recorder.
func (w *wordEval) Loc() shellexec.Loc { return w.in.locOf(w.node) }

func (in *Interp) locOf(n ast.Node) shellexec.Loc {
	p := in.fset.Position(n.Pos())
	return shellexec.Loc{File: p.Filename, Line: p.Line}
}

func (w *wordEval) EvalGoExpr(src string) (fields []string, err error) {
	done := w.in.sh.EnterExpr()
	defer func() { done(err) }()
	e, err := w.in.parseFragment(src, w.node)
	if err != nil {
		return nil, err
	}
	// Eval errors already carry a correct loc (the fragment was parsed
	// into the interpreter's fileset); the caller adds the {expr} context.
	v, err := w.in.eval1(w.env, e)
	if err != nil {
		return nil, err
	}
	switch t := v.(type) {
	case string:
		return []string{t}, nil
	case []string:
		return t, nil
	default:
		return []string{stringOf(v)}, nil
	}
}

// exprCacheMax bounds the fragment cache.
//
// The keys are (fragment source, script line) and both come from the
// script's own text, so within one Run the entry count is bounded by the
// number of distinct {expr} sites that actually execute — a handful for
// anything hand-written, and the cache is dropped whenever fset is
// replaced. The cap is for the script that is generated rather than
// written, where "bounded by the source" is not a small number: without it
// one long Run holds every fragment it has ever seen, each with its
// go/parser AST.
//
// Eviction is a wholesale clear rather than an LRU. The steady state here
// is a few entries and a hit rate near 1; at that shape a clear costs one
// re-parse per live site per 1024 new ones, and an LRU would add a list
// and a per-hit write to a path whose whole job is to be cheaper than
// parsing. Note that the fileset itself still grows with every parse —
// this bounds the ASTs, not the positions.
const exprCacheMax = 1024

// parseFragment parses a {expr} interior into the interpreter's own
// fileset so its nodes resolve to real positions everywhere errAt is used
// (a private fileset here would make eval errors report bogus near-line-1
// locations). The fragment file's line info is remapped to the enclosing
// shell statement's script line, //line-directive style. Parsed fragments
// are cached per (src, line) — a {expr} inside a loop body would otherwise
// pay a full go/parser invocation, and grow the fileset, every iteration.
func (in *Interp) parseFragment(src string, node ast.Node) (ast.Expr, error) {
	p := in.fset.Position(node.Pos())
	key := fmt.Sprintf("%s@%d", src, p.Line)
	if e, ok := in.exprCache[key]; ok {
		return e, nil
	}
	e, err := goparser.ParseExprFrom(in.fset, "{"+src+"}", src, 0)
	if err != nil {
		return nil, serr.Wrap(err, "in", "{"+src+"}", "loc", fmt.Sprintf("%s:%d", p.Filename, p.Line))
	}
	if tf := in.fset.File(e.Pos()); tf != nil {
		if line, col, ok := in.fragmentAt(src, p.Line); ok {
			tf.AddLineColumnInfo(0, p.Filename, line, col)
		} else {
			tf.AddLineInfo(0, p.Filename, p.Line)
		}
	}
	if in.exprCache == nil {
		in.exprCache = make(map[string]ast.Expr, 8)
	} else if len(in.exprCache) >= exprCacheMax {
		clear(in.exprCache) // see exprCacheMax: bounded, not evicted one by one
	}
	in.exprCache[key] = e
	return e, nil
}

// fragmentAt finds where the fragment src sits in the script: the line
// and the 1-based column of its first character, just inside the `{`.
//
// A shell word does not record where it started -- the shell side table
// holds parsed commands, not positions -- so a fragment used to be placed
// at its statement's line and at its OWN column 1, and `echo {nope}`
// reported `:1:1` with the REPL's caret under the `e` of echo (N-043).
// The unit's text is the authority on where `{nope}` is written, so it is
// looked up there: on the statement's line first, then the lines after
// it, which is where a fragment on a backslash-continued shell line lives
// (that also corrects its LINE, which used to be the statement's first).
//
// The first occurrence wins. A line that spells one fragment twice
// (`echo {x} {x}`) gets the first, which is the same expression and so
// the same error. Not found -- no text, or the shell line was joined in a
// way that split the braces -- falls back to the old line-only placement.
func (in *Interp) fragmentAt(src string, line int) (int, int, bool) {
	const lookahead = 50 // a continued shell line longer than this is not one anybody wrote
	needle := "{" + src + "}"
	for l := line; l < line+lookahead; l++ {
		text := in.src.line(l)
		if text == "" && l > line {
			// Past the end, or a blank line: a continuation never spans one.
			return 0, 0, false
		}
		if i := strings.Index(text, needle); i >= 0 {
			return l, utf8.RuneCountInString(text[:i]) + 2, true
		}
	}
	return 0, 0, false
}

// ---- calls ----

func (in *Interp) evalCall(env *Env, call *ast.CallExpr) ([]Value, error) {
	switch fn := call.Fun.(type) {
	case *ast.ParenExpr:
		inner := *call
		inner.Fun = fn.X
		return in.evalCall(env, &inner)

	case *ast.Ident:
		// Interpreter intrinsics.
		switch fn.Name {
		case "__shell":
			ctl, err := in.runShellStmt(env, call)
			_ = ctl
			return []Value{in.sh.LastStatus}, err
		case "__capture":
			return in.evalCapture(env, call)
		case "__import":
			return nil, in.evalImport(call)
		}
		// Go builtins and conversions apply unless shadowed.
		if _, shadowed := env.Get(fn.Name); !shadowed {
			if vals, handled, err := in.goBuiltin(env, fn.Name, call); handled {
				return vals, err
			}
			if v, handled, err := in.conversion(env, fn.Name, call); handled {
				return []Value{v}, err
			}
		}
		v, ok := env.Get(fn.Name)
		if !ok {
			return nil, in.errAt(fn, "undefined: "+fn.Name)
		}
		return in.callValue(env, call, v, fn.Name)

	case *ast.SelectorExpr:
		// Package function: fmt.Println(...)
		if pkg, ok := fn.X.(*ast.Ident); ok {
			if _, bound := env.Get(pkg.Name); !bound {
				if sym, ok := in.lookupPkg(pkg.Name, fn.Sel.Name); ok {
					// A registry symbol that IS a type makes the call a
					// conversion: time.Duration(n). The registry holds
					// such a type as its reflect.Type.
					if rt, isType := sym.(reflect.Type); isType {
						v, err := in.convertToNamed(env, call, rt, pkg.Name+"."+fn.Sel.Name)
						return []Value{v}, err
					}
					return in.callValue(env, call, sym, pkg.Name+"."+fn.Sel.Name)
				}
				if stdlibreg.Has(pkg.Name) {
					return nil, in.errAt(fn, fmt.Sprintf("%s.%s is not in the grsh registry", pkg.Name, fn.Sel.Name),
						"hint", "the curated stdlib surface grows per milestone")
				}
			}
		}
		// Method on a value: script-declared struct methods dispatch
		// through the __m_Type_Name globals; everything else reflects.
		//
		// A pointer-receiver method called on a variable takes the
		// variable's address -- Go's implicit &v -- and an address is made
		// from a PLACE, which plain evaluation does not produce. Resolving
		// one costs more than evaluating, though, and most receivers never
		// need it: so a pure receiver (`c`, `s.c`, `cs[i]`) is evaluated
		// as before and resolved as a place only when the method turns out
		// to want its address, re-reading it harmlessly. An impure one
		// (`items[next()]`) is resolved first, so it is evaluated once.
		recv, rp, err := in.receiverOf(env, fn.X)
		if err != nil {
			return nil, err
		}
		if p, ok := recv.(*Pointer); ok {
			return in.callThroughPointer(env, call, p, fn.X, rp, fn.Sel.Name)
		}
		if recv == nil {
			// An untyped nil in a variable declared *P is still a *P.
			pl, err := rp.place(in, env, fn.X)
			if err != nil {
				return nil, err
			}
			if st := declaredPointee(&pl); st != nil {
				return in.callStructMethod(env, call, st, nil, nil, nil, fn.Sel.Name)
			}
		}
		if sv, ok := recv.(*StructVal); ok {
			if sv == nil {
				return in.callStructMethod(env, call, nil, nil, nil, nil, fn.Sel.Name)
			}
			cl, _ := in.lookupMethod(sv.Type.Name, fn.Sel.Name)
			var self *Pointer
			if cl != nil && methodHasPtrRecv(cl) {
				// A variable's receiver is the binding's interned pointer,
				// reached straight from the name. Any other receiver --
				// an element, a field, a temporary -- points at the struct
				// in hand, which is that location's own (plStruct): no
				// place to resolve, and no reflect on each access.
				if id, ok := fn.X.(*ast.Ident); ok {
					self = env.pointerToName(id.Name)
				}
				if self == nil {
					// A struct inside a map entry's value has no address
					// to give the method, and Go refuses the call; grsh
					// used to run it on the map's own struct (a hit) or a
					// dropped zero (a miss). N-052.
					if inMap, err := in.receiverInMap(env, fn.X, rp); err != nil {
						return nil, err
					} else if inMap {
						return nil, in.errAt(fn, fmt.Sprintf("cannot call pointer method %s on %s", fn.Sel.Name, sv.Type.Name))
					}
					self = receiverPointer(sv)
				}
			}
			return in.callStructMethod(env, call, sv.Type, sv, self, cl, fn.Sel.Name)
		}
		m := reflect.ValueOf(recv).MethodByName(fn.Sel.Name)
		if !m.IsValid() {
			return nil, in.errAt(fn, fmt.Sprintf("unknown method %s on %s", fn.Sel.Name, valTypeName(recv)))
		}
		return in.callValue(env, call, m.Interface(), fn.Sel.Name)

	case *ast.FuncLit:
		return in.callValue(env, call, &Closure{Fn: fn, Env: env, code: in.funcCodeFor(fn)}, "func literal")

	default:
		return nil, in.errAt(call, fmt.Sprintf("cannot call %T", call.Fun))
	}
}

// receiverInMap reports whether a pointer method's receiver x -- one that
// is not a plain variable -- lies inside a map entry's value, where Go
// gives it no address: `m[k].Inc()`, `m[k].In.Inc()`, `m[k][0].Inc()`.
//
// mayLieInMap filters first, so `s.In.Bump()` resolves nothing and
// `items[i].Bump()` pays one read of items. A receiver that passes is
// resolved as a place -- re-reading a pure receiver, which rp.place does
// harmlessly, the same way the nil-receiver path above does -- and the
// place says whether it is a map entry or inside one (place.inMap), with
// a pointer anywhere between clearing it.
func (in *Interp) receiverInMap(env *Env, x ast.Expr, rp recvPlace) (bool, error) {
	if !in.mayLieInMap(env, x) {
		return false, nil
	}
	pl, err := rp.place(in, env, x)
	if err != nil {
		return false, err
	}
	return pl.kind == plMapEntry || pl.inMap != notInMap, nil
}

// convertToNamed evaluates T(x) for a registry type T -- the conversion
// form of a call, as in time.Duration(n). Only numeric-to-numeric is
// offered: reflect's ConvertibleTo also allows int -> string (a rune
// conversion, almost never what a script means) and that is refused here
// the same way the builtin conversions refuse it.
func (in *Interp) convertToNamed(env *Env, call *ast.CallExpr, rt reflect.Type, name string) (Value, error) {
	if len(call.Args) != 1 {
		return nil, in.errAt(call, name+" conversion expects one argument")
	}
	v, err := in.eval1(env, call.Args[0])
	if err != nil {
		return nil, err
	}
	rv := reflect.ValueOf(v)
	if v == nil || classOf(rv.Kind()) == notNumeric || classOf(rt.Kind()) == notNumeric {
		return nil, in.errAt(call, fmt.Sprintf("cannot convert %s to %s", valTypeName(v), name))
	}
	return rv.Convert(rt).Interface(), nil
}

func (in *Interp) evalImport(call *ast.CallExpr) error {
	if len(call.Args) != 1 {
		return in.errAt(call, "import needs one path")
	}
	lit, ok := call.Args[0].(*ast.BasicLit)
	if !ok {
		return in.errAt(call, "import needs a string path")
	}
	path, _ := strconv.Unquote(lit.Value)
	// Accept both "path/filepath" and "filepath" spellings.
	short := path
	if i := lastSlash(path); i >= 0 {
		short = path[i+1:]
	}
	if !stdlibreg.Has(short) {
		// At the path, not the call: the call's opening `__import(` is
		// the transform's spelling, and maps back to column 1.
		return in.errAt(lit, "package "+path+" is not available in grsh",
			"hint", "available: "+fmt.Sprint(stdlibreg.Names()))
	}
	return nil
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}

// lookupPkg finds a registry symbol. It is the one way there, for the walker
// and the compiled code alike, and that makes it the place to put something
// else in a function's place (State.WrapGo).
func (in *Interp) lookupPkg(pkg, sym string) (any, bool) {
	v, ok := in.lookupSym(pkg, sym)
	if ok && in.sh.WrapGo != nil {
		v = in.sh.WrapGo(pkg+"."+sym, v)
	}
	return v, ok
}

func (in *Interp) lookupSym(pkg, sym string) (any, bool) {
	// time.Sleep is the one registry function bound to the SESSION rather
	// than to the standard library or to stdio. The real one cannot be
	// woken, and the evaluator only notices an interrupt between
	// statements -- so `time.Sleep(time.Minute)` at a prompt was a minute
	// during which Ctrl+C did nothing. The session's Sleep wakes on the
	// interrupt and returns ErrInterrupted, which the statement-position
	// rule (a returned error aborts) then propagates like any other.
	//
	// It is intercepted here, not registered in stdlibreg, because the
	// registry is process-wide and has no session to bind to; its own
	// entry stays as the real time.Sleep so signature help still reads
	// `time.Sleep(time.Duration)`.
	if pkg == "time" && sym == "Sleep" {
		return in.sh.Sleep, true
	}
	if v, ok := stdlibreg.LookupBound(pkg, sym, in.sh.Out(), in.sh.Err()); ok {
		return v, true
	}
	return stdlibreg.Lookup(pkg, sym)
}

func (in *Interp) evalArgs(env *Env, call *ast.CallExpr) ([]Value, error) {
	// Sized up front: the count is known, and growing by append cost an
	// allocation per doubling on every call with more than one argument.
	// A call with no arguments keeps a nil slice, as before.
	var args []Value
	if len(call.Args) > 0 {
		args = make([]Value, 0, len(call.Args))
	}
	for _, a := range call.Args {
		v, err := in.eval1(env, a)
		if err != nil {
			return nil, err
		}
		// A parameter is a storage location: Go passes structs by value,
		// so the callee must not be able to reach the caller's instance.
		//
		// The copy belongs HERE and not in callClosure, because a method
		// with a pointer receiver has to share: callStructMethod prepends
		// the receiver to this list afterwards, precisely so that it
		// bypasses this.
		args = append(args, copyOnStore(v))
	}
	return args, nil
}

func (in *Interp) callValue(env *Env, call *ast.CallExpr, fn Value, name string) ([]Value, error) {
	if call.Ellipsis.IsValid() {
		return nil, in.errAt(call, "spread calls (xs...) are not supported yet")
	}
	// f(g()) passes all of g's results when f can take them (multivalue.go).
	args, err := in.evalArgsFor(env, call, fn, 0, name)
	if err != nil {
		return nil, err
	}
	if cl, ok := fn.(*Closure); ok {
		return in.callClosure(call, cl, args)
	}
	return in.callReflect(call, fn, args, name)
}

func (in *Interp) callClosure(call ast.Node, cl *Closure, args []Value) ([]Value, error) {
	if len(in.callChain) >= maxCallDepth {
		return nil, in.errAt(call, "call depth exceeded (runaway recursion?)")
	}
	// The chain doubles as the depth counter: pushing the name here is
	// what lets a failing call report the path that reached it without
	// every frame on the way out having to say so. nameOrFunc reads a
	// field, and the backing array is reused across calls, so the happy
	// path pays an append and nothing else.
	in.callChain = append(in.callChain, nameOrFunc(cl))
	defer func() {
		in.callChain = in.callChain[:len(in.callChain)-1]
		// Last thing the call does, so it outlasts every call made
		// inside it -- the body's and the deferred ones' -- and is this
		// function's own when the caller reads it (multivalue.go).
		in.lastSig = resultSig{ft: cl.Fn.Type}
	}()

	params := in.paramTypes(cl)
	// The scope is made for exactly the bindings it will receive: one per
	// parameter, then one per named result (bindResults, below). A blank
	// `_` result binds nothing and over-counts by one, which is harmless.
	// Asking for the named results here, before the argument check, has
	// no effect beyond building them on the first call, which the check
	// failing would only have postponed.
	nb, nret := len(params), len(cl.params)-int(cl.nIn)
	ni := cl.namedResultList()
	if ni != nil {
		nret = len(ni.params)
		nb += nret
	}
	// One allocation for the scope, its bindings and the return slot
	// (newCallScope). ret is nil when there is no slot of that size.
	scope, ret := newCallScope(cl.Env, nb, nret)
	variadic := len(params) > 0 && params[len(params)-1].variadic

	fixed := len(params)
	if variadic {
		fixed--
	}
	if (!variadic && len(args) != len(params)) || (variadic && len(args) < fixed) {
		return nil, in.errAt(call, fmt.Sprintf("%s expects %d argument(s), got %d",
			nameOrFunc(cl), len(params), len(args)))
	}
	for i := 0; i < fixed; i++ {
		v := args[i]
		if t := params[i].typ; t != nil {
			// The argument converts to the parameter's type, as a struct
			// field write does: f(1) into a float64 parameter is 1.0, and
			// f("s") into an int one is refused at the call.
			cv, err := coerceField(*t, v)
			if err != nil {
				return nil, in.wrapAt(call, err, "arg", strconv.Itoa(i+1), "func", nameOrFunc(cl))
			}
			v = cv
		}
		scope.DefineTyped(params[i].name, v, params[i].typ)
	}
	if variadic {
		rest := make([]Value, 0, len(args)-fixed)
		rest = append(rest, args[fixed:]...)
		scope.Define(params[len(params)-1].name, rest)
	}

	// Evaluate the body under the source it was parsed from. In the common
	// case -- caller and callee in the same unit -- the two pointers are
	// equal and this is one comparison. When they differ (a function from
	// an earlier REPL input, from ~/.grshrc, from a sourced library) the
	// body's positions index a different fileset from the caller's, and
	// reporting them against the caller's printed `:0:0:` for every error
	// raised inside the function.
	//
	// The switch sits AFTER the argument-count check above on purpose:
	// that error is positioned at the call expression, which belongs to
	// the caller. It is undone by defer so the frame's own deferred calls,
	// which popFrame runs below and which are also the callee's AST, still
	// see the callee's source.
	if src := cl.source(); src != nil && src != in.src {
		prev, prevCache := in.enter(src), in.exprCache
		in.exprCache = nil // its entries hold positions in the caller's fileset
		defer func() {
			in.enter(prev)
			in.exprCache = prevCache
		}()
	}

	// Named results are variables of the function's own scope, at their
	// zero values, before the body runs (N-051). nil for every function
	// whose results are unnamed, which then pays this one check.
	var results *namedResults
	if ni != nil {
		results = in.bindResults(cl, ni, scope)
	}

	in.pushFrame()
	// The body's `return x` writes into this call's slot (takeRet). The
	// caller's slot is saved and put back right after the body, BEFORE
	// popFrame: each deferred call sets its own, and the caller's must be
	// in place when control returns to it, which may still be partway
	// through its own `return f(...) + 1`.
	//
	// If a Go panic skips the restore, a slot is left behind that is either
	// already taken (nil) or one nothing has written yet. In either case
	// no live slice points at it, since the slot is taken at most once.
	savedRet := in.retBuf
	in.retBuf = ret
	ctl, err := in.runBody(cl, scope)
	in.retBuf = savedRet
	// Fit what was returned to what is declared: the count, then each
	// value's type. Done here, once for the walker and the compiler both,
	// and before the defers, so that a refusal is one they can see.
	if err == nil && ctl.kind == ctlReturn && len(ctl.vals) > 0 {
		ctl.vals, err = in.fitReturn(cl, ctl.vals)
	}
	// `return a, b` ASSIGNS the named results, and does so before the
	// deferred calls run -- which is what lets a deferred closure read
	// and change what the function returns.
	if results != nil && err == nil && ctl.kind == ctlReturn && len(ctl.vals) > 0 {
		if aerr := results.assign(in, ctl.vals); aerr != nil {
			err = in.wrapAt(in.lastReturn, aerr)
		}
	}
	recovered, err := in.popFrame(err)
	if err != nil {
		// Attach the script-level call chain ONCE, instead of having every
		// frame wrap the error again on the way out.
		//
		// Per-frame wrapping was quadratic. serr.Wrap copies the whole
		// accumulated field list into a fresh error on each call, so an
		// error raised N calls deep did O(N^2) field copying while it
		// unwound. At the 10,000-frame recursion limit that was over two
		// seconds spent producing a forty-character message -- long enough
		// at a prompt to read as a hung shell. Descending those same
		// 10,000 frames takes about 14ms, so essentially all of it was the
		// unwind.
		//
		// The two halves happen at different frames, and they have to:
		//
		//	depth   3  raised here      <- chain is complete, render it
		//	        2  passes through
		//	        1  outermost frame  <- exactly one serr.Wrap
		//
		// Only the innermost failing frame still has the full chain (each
		// frame pops its own name as it returns), and only the outermost
		// one can know no further frame will add to it. ExitErr carries a
		// status rather than a diagnosis, so it is left alone -- but the
		// reset at the bottom still runs, so nothing leaks into the next
		// error.
		_, isExit := err.(shellexec.ExitErr)
		if !isExit && in.errChain == "" {
			in.errChain = renderCallChain(in.callChain)
		}
		if len(in.callChain) == 1 {
			if !isExit && in.errChain != "" {
				err = serr.Wrap(err, "in_func", in.errChain)
			}
			in.errChain = ""
		}
		return nil, err
	}
	// With named results the function returns whatever they hold NOW --
	// after the deferred calls, so a deferred `err = ...` (Go's
	// recover-into-err idiom) is what the caller gets. That holds for a
	// bare `return`, a `return a, b` (assigned above), a recovered panic,
	// and a body that ends without a return.
	if results != nil {
		return results.read(ret), nil
	}
	if ctl.kind == ctlReturn {
		return ctl.vals, nil
	}
	// A function whose panic was recovered returns its results' zero
	// values, as Go's does. (A function with NAMED results returned
	// above, with whatever they had been set to before the panic.)
	// Without this `x := f()` after a recovered panic in f fails with
	// "expression has no value".
	if recovered {
		return in.zeroResults(cl), nil
	}
	// A label does not reach across a function boundary.
	if err := in.strayBranch(cl.Fn, ctl); err != nil {
		return nil, err
	}
	return nil, nil
}

// paramTypes returns cl's parameters with their declared types resolved,
// doing the resolution on the first call and keeping it.
//
// It is lazy rather than done at declaration because a function may name
// a struct type declared after it (declarations are hoisted, types are
// not), and by the first call that type exists. A type that still does
// not resolve leaves the parameter dynamically typed instead of failing a
// call that has always worked.
//
// Only scalars and script structs get a type. Converting a CONTAINER
// argument would go through convertTo, which builds a new slice when the
// element types differ -- and a callee writing xs[0] must write the
// caller's slice, as Go's would.
func (in *Interp) paramTypes(cl *Closure) []param {
	ps := cl.paramList()
	if cl.typesReady {
		return ps
	}
	cl.typesReady = true
	for i := range ps {
		if ps[i].variadic || ps[i].texpr == nil {
			continue
		}
		d, err := in.typeOf(cl.Env, ps[i].texpr)
		if err != nil {
			continue
		}
		ps[i].typ = bindingType(d)
	}
	return ps
}

// resultTypes returns cl's unnamed results with their declared types
// resolved, as paramTypes does for the parameters and just as lazily.
//
// A result is held to what a parameter of the same type would be
// (bindingType), so a container or an `any` is left alone, with one
// addition: `error` is checked. A parameter's argument is written out at
// the call for anyone to see, but `return $(make)` from a `func() error`
// looks right and would hand back make's output as the error.
func (in *Interp) resultTypes(cl *Closure) []param {
	rs := cl.unnamedResults()
	if cl.outReady {
		return rs
	}
	cl.outReady = true
	for i := range rs {
		d, err := in.typeOf(cl.Env, rs[i].texpr)
		if err != nil {
			continue
		}
		if d.RT == errorInterface {
			rs[i].typ = errorDesc
			continue
		}
		rs[i].typ = bindingType(d)
	}
	return rs
}

// errorDesc is the descriptor of a declared `error` result.
var errorDesc = &TypeDesc{RT: errorInterface}

// checkError refuses a value returned as an `error` that is not one. A
// script's own error type is: a struct, or a pointer to one, with an Error
// method, which Go's interface cannot see because the method is a script
// function.
func (in *Interp) checkError(v Value) error {
	var st *StructType
	switch x := v.(type) {
	case nil, error:
		return nil
	case *StructVal:
		if x == nil {
			return nil
		}
		st = x.Type
	case *Pointer:
		if x == nil {
			return nil
		}
		if d, ok := x.elemDesc(); ok && d.IsStruct() {
			st = d.ST
		}
	}
	if st != nil {
		if _, ok := in.lookupMethod(st.Name, "Error"); ok {
			return nil
		}
	}
	return serr.New(fmt.Sprintf("cannot use %v (%s) as error", v, valTypeName(v)))
}

// bindingType is the declared type a parameter -- or a named result --
// binding keeps, given what its type expression resolved to; nil leaves
// the binding dynamically typed. The rule is paramTypes' and is shared so
// a result is held to exactly what a parameter of the same type would be.
func bindingType(d TypeDesc) *TypeDesc {
	if d.RT == nil {
		return nil
	}
	if d.IsStruct() {
		return d.ST.desc
	}
	// A pointer parameter is checked and never converted (see
	// coercePointer), so typing it costs none of the aliasing a
	// container conversion would: f(&q) into a *P parameter is
	// refused, and the callee shares the caller's variable as Go's
	// does. It is also what types a method's pointer receiver.
	if d.RT == pointerType {
		// Copied here so that only this path pays for it: &d itself would
		// put d on the heap at every call of this function.
		pd := d
		return &pd
	}
	switch d.RT.Kind() {
	case reflect.Interface, reflect.Slice, reflect.Map, reflect.Array,
		reflect.Func, reflect.Chan, reflect.Pointer, reflect.Struct:
		return nil
	}
	// What is left is a scalar, and its descriptor is shared. A literal in a
	// loop body resolves its types on its first call, so every iteration,
	// and a descriptor of its own for each int was an allocation per slot.
	return internScalar(d.RT)
}

// namedResults is one call's named result variables: the scope they are
// bound in, and a value per slot for the blank ones (`_`), which have no
// binding to hold them.
type namedResults struct {
	params []param
	descs  []TypeDesc // the declared types, indexed like params
	scope  *Env
	blanks []Value // indexed like params; set only at `_` slots
}

// bindResults defines cl's named results in scope at fresh zero values of
// their declared types and returns the call's handle on them.
//
// The binding is TYPED by the same rule as a parameter (bindingType), so
// `n = "s"` into an `(n int)` result is refused, as Go refuses it. The
// zero is built per call -- a struct result must not be shared between
// calls -- from the full descriptor, which is resolved once per closure
// and kept, as paramTypes keeps a parameter's. A result type that does
// not resolve leaves that result untyped and nil.
func (in *Interp) bindResults(cl *Closure, ni *namedInfo, scope *Env) *namedResults {
	rs := ni.params
	if ni.descs == nil {
		ni.descs = make([]TypeDesc, len(rs))
		for i := range rs {
			if d, err := in.typeOf(cl.Env, rs[i].texpr); err == nil {
				ni.descs[i] = d
			}
		}
	}
	nr := &namedResults{params: rs, descs: ni.descs, scope: scope}
	for i := range rs {
		d := ni.descs[i]
		zero := d.Zero()
		if rs[i].name == "_" {
			if nr.blanks == nil {
				nr.blanks = make([]Value, len(rs))
			}
			nr.blanks[i] = zero
			continue
		}
		scope.DefineTyped(rs[i].name, zero, bindingType(d))
	}
	return nr
}

// assign stores a `return`'s values into the named results, through each
// binding's declared type. There is one per result: fitReturn has seen to it.
func (nr *namedResults) assign(in *Interp, vals []Value) error {
	for i, p := range nr.params {
		// The binding of an `error` is dynamically typed, so it takes
		// anything; a return is held to more (see resultTypes).
		if nr.descs[i].RT == errorInterface {
			if err := in.checkError(vals[i]); err != nil {
				return serr.Wrap(err, "result", p.name)
			}
		}
		if p.name == "_" {
			nr.blanks[i] = vals[i]
			continue
		}
		if _, err := nr.scope.Assign(p.name, vals[i]); err != nil {
			return serr.Wrap(err, "result", p.name)
		}
	}
	return nil
}

// read returns the named results' current values, in order, in slot when the
// call has one. A `return a, b` in the body may have used the slot already,
// to carry a and b as far as assign. They are in the bindings now, and
// nothing else has seen that slice, so writing over it is safe.
func (nr *namedResults) read(slot []Value) []Value {
	out := slot
	if len(out) != len(nr.params) {
		out = make([]Value, len(nr.params))
	}
	for i, p := range nr.params {
		if p.name == "_" {
			out[i] = nr.blanks[i]
			continue
		}
		out[i], _ = nr.scope.Get(p.name)
	}
	return out
}

// zeroResults returns one zero value per declared result of cl, or nil
// for a function with none. A result type that does not resolve (it
// cannot, if the function was ever called) yields nil for that slot
// rather than an error: this runs on the recovery path, where reporting
// a second failure would hide the fact that the first was handled.
func (in *Interp) zeroResults(cl *Closure) []Value {
	res := cl.Fn.Type.Results
	if res == nil {
		return nil
	}
	var out []Value
	for _, f := range res.List {
		n := max(len(f.Names), 1) // (int, error) has no names, one slot each
		d, err := in.typeOf(cl.Env, f.Type)
		for range n {
			if err != nil {
				out = append(out, nil)
				continue
			}
			out = append(out, d.Zero())
		}
	}
	return out
}

func nameOrFunc(cl *Closure) string {
	if cl.Name != "" {
		return cl.Name
	}
	return "function"
}

// chainMaxEntries bounds the rendered call chain. A field nobody can read
// is not worth the bytes, and the two ends are what identify a path.
const chainMaxEntries = 32

// renderCallChain formats a call stack, outermost first, for the
// "in_func" error field.
//
// Consecutive repeats collapse to `name x N`, which is what makes a
// runaway legible: `run > f x9999` rather than ten thousand copies of one
// name. Recursion is precisely the case that produces a chain too long to
// read, and precisely the case that collapses to nothing. What survives
// the collapse is then capped at both ends, because a mutually recursive
// chain alternates and so collapses not at all.
func renderCallChain(chain []string) string {
	if len(chain) == 0 {
		return ""
	}
	parts := make([]string, 0, len(chain))
	for i := 0; i < len(chain); {
		j := i + 1
		for j < len(chain) && chain[j] == chain[i] {
			j++
		}
		if j-i > 1 {
			parts = append(parts, fmt.Sprintf("%s x%d", chain[i], j-i))
		} else {
			parts = append(parts, chain[i])
		}
		i = j
	}
	if len(parts) > chainMaxEntries {
		half := chainMaxEntries / 2
		kept := make([]string, 0, chainMaxEntries+1)
		kept = append(kept, parts[:half]...)
		kept = append(kept, fmt.Sprintf("... %d more ...", len(parts)-2*half))
		kept = append(kept, parts[len(parts)-half:]...)
		parts = kept
	}
	return strings.Join(parts, " > ")
}

type param struct {
	name     string
	variadic bool

	// texpr is the parameter's type as written, and typ what it resolved
	// to: the declared type the argument is converted to and the binding
	// then keeps. typ stays nil for a variadic parameter, for any type
	// that is not a scalar or a script struct, and for one typeOf cannot
	// resolve (func types, *P) -- all dynamically typed, as before. See
	// Interp.paramTypes for why containers are left out.
	texpr ast.Expr
	typ   *TypeDesc
}

// flattenParams appends a slot per name in fl to out, or per field where the
// field is unnamed.
func flattenParams(out []param, fl *ast.FieldList) []param {
	if fl == nil {
		return out
	}
	for _, f := range fl.List {
		_, variadic := f.Type.(*ast.Ellipsis)
		if len(f.Names) == 0 {
			out = append(out, param{name: "_", variadic: variadic, texpr: f.Type})
			continue
		}
		for _, n := range f.Names {
			out = append(out, param{name: n.Name, variadic: variadic, texpr: f.Type})
		}
	}
	return out
}

// callReflect is the single boundary through which registered Go
// functions are invoked.
func (in *Interp) callReflect(call ast.Node, fn Value, args []Value, name string) (vals []Value, err error) {
	fv := reflect.ValueOf(fn)
	if !fv.IsValid() || fv.Kind() != reflect.Func {
		return nil, in.errAt(call, name+" is not callable")
	}
	t := fv.Type()
	numIn := t.NumIn()
	if t.IsVariadic() {
		if len(args) < numIn-1 {
			return nil, in.errAt(call, fmt.Sprintf("%s expects at least %d argument(s), got %d", name, numIn-1, len(args)))
		}
	} else if len(args) != numIn {
		return nil, in.errAt(call, fmt.Sprintf("%s expects %d argument(s), got %d", name, numIn, len(args)))
	}

	rargs := make([]reflect.Value, len(args))
	for i, a := range args {
		var pt reflect.Type
		if t.IsVariadic() && i >= numIn-1 {
			pt = t.In(numIn - 1).Elem()
		} else {
			pt = t.In(i)
		}
		rv, cerr := convertTo(a, pt)
		if cerr != nil {
			return nil, in.wrapAt(call, cerr, "arg", strconv.Itoa(i+1), "func", name)
		}
		rargs[i] = rv
	}

	defer func() {
		if r := recover(); r != nil {
			err = in.errAt(call, fmt.Sprintf("panic in %s: %v", name, r))
		}
	}()
	// Say where the call is, for a recorder to note. Saved and put back since
	// calls nest: sh("source f") runs a file, and its calls have places too.
	if in.sh.Recorder != nil {
		defer func(outer shellexec.Loc) { in.sh.At = outer }(in.sh.At)
		in.sh.At = in.locOf(call)
	}
	outs := fv.Call(rargs)
	in.lastSig = resultSig{rt: t} // see Interp.lastSig
	vals = make([]Value, len(outs))
	for i, o := range outs {
		vals[i] = o.Interface()
		// Ctrl+C is a request to stop and not a result. As one, it could be
		// dropped: `e := sh("source f")` would go on to the next statement.
		if vals[i] == shellexec.ErrInterrupted {
			return nil, shellexec.ErrInterrupted
		}
	}
	return vals, nil
}

// convertTo adapts a script value to a Go parameter type.
func convertTo(v Value, pt reflect.Type) (reflect.Value, error) {
	if v == nil {
		return reflect.Zero(pt), nil
	}
	rv := reflect.ValueOf(v)
	if rv.Type().AssignableTo(pt) {
		return rv, nil
	}
	// A script struct crossing into a CONTAINER slot becomes the type
	// minted for its own struct. This is the sibling of the key case
	// above and lands for the same reason: every write into a slice or
	// map element -- a literal, an append, an index-assign, make's fill,
	// an argument conversion -- already had to reach the element type
	// through here.
	//
	// It is also where a []P stops accepting a Q. The check is against
	// the value's OWN storage type rather than against st, so it agrees
	// with the interning in store.go: two identical declarations of P
	// share a storage type and are mutually acceptable, while a Q is not.
	if st := storeOwnerOf(pt); st != nil {
		sv, ok := v.(*StructVal)
		if !ok {
			return reflect.Value{}, serr.New(fmt.Sprintf("cannot use %v (%s) as %s", v, scriptTypeName(rv.Type()), st.Name))
		}
		if sv != nil && sv.Type.storeT != pt {
			return reflect.Value{}, serr.New(fmt.Sprintf("cannot use %v (%s) as %s", v, sv.Type.Name, st.Name))
		}
		return intoStore(sv, pt), nil
	}
	// A script struct crossing into a map's KEY position becomes the
	// comparable stand-in the map can actually hash, wrapped in the key
	// type minted for its struct.
	//
	// This is the ONE hook the feature needs, and that is not luck: every
	// key crossing in the interpreter — a read, the comma-ok read, a
	// write, delete, and a map literal — already routed through convertTo
	// to reach the map's key type. Sitting after the AssignableTo check
	// above means a key handed back in (nothing does today) passes
	// through rather than being encoded twice.
	//
	// It sits after the ELEMENT case rather than before it, which costs a
	// key one failed registry lookup and saves every element write one.
	// Element writes are the common path by a wide margin; both are
	// behind the same Kind guard, so nothing else pays either.
	if kt := keyOwnerOf(pt); kt != nil {
		sv, ok := v.(*StructVal)
		if !ok {
			return reflect.Value{}, serr.New(fmt.Sprintf("cannot use %v (%s) as %s", v, scriptTypeName(rv.Type()), kt.Name))
		}
		// A Q is refused at a map[P]... key for the reason a Q is refused
		// at a []P slot, and by the same test: the value's own minted
		// type against the slot's. Comparing minted types rather than
		// StructTypes is what keeps this agreeing with the interning
		// rule in store.go.
		if sv != nil && sv.Type.keyT != pt {
			return reflect.Value{}, serr.New(fmt.Sprintf("cannot use %v (%s) as %s", v, sv.Type.Name, kt.Name))
		}
		k, err := structKeyOf(sv)
		if err != nil {
			return reflect.Value{}, err
		}
		return intoKeyStore(k, pt), nil
	}
	// int → string would produce a rune-string surprise; refuse it.
	if rv.Kind() != reflect.String && pt.Kind() == reflect.String && rv.CanInt() {
		return reflect.Value{}, serr.New(fmt.Sprintf("cannot use %v (%s) as string (use strconv.Itoa)", v, valTypeName(v)))
	}
	if rv.Type().ConvertibleTo(pt) {
		return rv.Convert(pt), nil
	}
	// []any → []T for variadic-ish flexibility.
	if rv.Kind() == reflect.Slice && pt.Kind() == reflect.Slice {
		out := reflect.MakeSlice(pt, rv.Len(), rv.Len())
		for i := 0; i < rv.Len(); i++ {
			// fromStore, not Interface: the SOURCE may itself be a
			// container of minted values, and what crosses into the
			// target's element type must be the script's struct.
			ev, err := convertTo(fromStore(rv.Index(i)), pt.Elem())
			if err != nil {
				return reflect.Value{}, err
			}
			out.Index(i).Set(ev)
		}
		return out, nil
	}
	return reflect.Value{}, serr.New(fmt.Sprintf("cannot use %v (%s) as %s", v, valTypeName(v), scriptTypeName(pt)))
}

// ---- Go builtins ----

func (in *Interp) goBuiltin(env *Env, name string, call *ast.CallExpr) ([]Value, bool, error) {
	switch name {
	// The non-container builtins live in panic.go; see the comment there
	// for how panic and recover map onto the frame/defer machinery.
	case "panic":
		vals, err := in.panicBuiltin(env, call)
		return vals, true, err
	case "recover":
		vals, err := in.recoverBuiltin(call)
		return vals, true, err
	case "print", "println":
		vals, err := in.printBuiltin(env, call, name == "println")
		return vals, true, err
	case "clear":
		vals, err := in.clearBuiltin(env, call)
		return vals, true, err
	case "new":
		vals, err := in.newBuiltin(env, call)
		return vals, true, err

	case "iff":
		// Lazy ternary — grsh's stand-in for Go's missing `cond ? a : b`:
		// the condition evaluates first, then ONLY the chosen branch (so
		// iff(len(xs) > 0, xs[0], "none") never panics on the dead arm).
		if len(call.Args) != 3 {
			return nil, true, in.errAt(call, "iff expects (condition, thenValue, elseValue)")
		}
		cond, err := in.evalBool(env, call.Args[0])
		if err != nil {
			return nil, true, err
		}
		branch := call.Args[1]
		if !cond {
			branch = call.Args[2]
		}
		v, err := in.eval1(env, branch)
		return []Value{v}, true, err

	case "len", "cap":
		if len(call.Args) != 1 {
			return nil, true, in.errAt(call, name+" expects one argument")
		}
		v, err := in.eval1(env, call.Args[0])
		if err != nil {
			return nil, true, err
		}
		if v == nil {
			return []Value{0}, true, nil
		}
		// len(p) on a pointer to an array is the array's length, as in Go.
		if p, ok := v.(*Pointer); ok && p != nil {
			if pv, err := p.load(); err == nil && reflect.ValueOf(pv).Kind() == reflect.Array {
				v = pv
			}
		}
		rv := reflect.ValueOf(v)
		switch rv.Kind() {
		case reflect.String, reflect.Slice, reflect.Array, reflect.Map, reflect.Chan:
			if name == "cap" && (rv.Kind() == reflect.String || rv.Kind() == reflect.Map) {
				return nil, true, in.errAt(call, "cap is not defined on "+rv.Kind().String())
			}
			if name == "cap" {
				return []Value{rv.Cap()}, true, nil
			}
			return []Value{rv.Len()}, true, nil
		}
		return nil, true, in.errAt(call, fmt.Sprintf("%s is not defined on %s", name, valTypeName(v)))

	case "append":
		if len(call.Args) < 1 {
			return nil, true, in.errAt(call, "append expects at least one argument")
		}
		args, err := in.evalArgs(env, call)
		if err != nil {
			return nil, true, err
		}
		base := args[0]
		if base == nil {
			base = []Value{}
		}
		rv := reflect.ValueOf(base)
		if rv.Kind() != reflect.Slice {
			return nil, true, in.errAt(call, fmt.Sprintf("append target must be a slice, got %s", valTypeName(args[0])))
		}
		for _, a := range args[1:] {
			ev, cerr := convertTo(a, rv.Type().Elem())
			if cerr != nil {
				return nil, true, in.wrapAt(call, cerr)
			}
			rv = reflect.Append(rv, ev)
		}
		return []Value{rv.Interface()}, true, nil

	case "delete":
		if len(call.Args) != 2 {
			return nil, true, in.errAt(call, "delete expects a map and a key")
		}
		args, err := in.evalArgs(env, call)
		if err != nil {
			return nil, true, err
		}
		rv := reflect.ValueOf(args[0])
		if rv.Kind() != reflect.Map {
			return nil, true, in.errAt(call, "delete target must be a map")
		}
		// Go's delete on a nil map is a no-op; reflect's SetMapIndex panics.
		if rv.IsNil() {
			return nil, true, nil
		}
		k, cerr := keyFor(args[1], rv.Type().Key())
		if cerr != nil {
			return nil, true, in.wrapAt(call, cerr)
		}
		kv, cerr := convertTo(k, rv.Type().Key())
		if cerr != nil {
			return nil, true, in.wrapAt(call, cerr)
		}
		rv.SetMapIndex(kv, reflect.Value{})
		return nil, true, nil

	case "copy":
		if len(call.Args) != 2 {
			return nil, true, in.errAt(call, "copy expects two slices")
		}
		args, err := in.evalArgs(env, call)
		if err != nil {
			return nil, true, err
		}
		dst, src := reflect.ValueOf(args[0]), reflect.ValueOf(args[1])
		// Go's one special case: bytes may be copied out of a string,
		// `copy(buf[:], "abc")`. reflect.Copy takes it as it stands.
		if dst.Kind() == reflect.Slice && src.Kind() == reflect.String && dst.Type().Elem().Kind() == reflect.Uint8 {
			return []Value{reflect.Copy(dst, src)}, true, nil
		}
		if dst.Kind() != reflect.Slice || src.Kind() != reflect.Slice {
			return nil, true, in.errAt(call, "copy arguments must be slices")
		}
		// reflect.Copy panics on mismatched element types; check up front.
		if !src.Type().Elem().AssignableTo(dst.Type().Elem()) {
			return nil, true, in.errAt(call, fmt.Sprintf("copy: cannot copy %s into %s", src.Type(), dst.Type()))
		}
		return []Value{reflect.Copy(dst, src)}, true, nil

	case "min", "max":
		if len(call.Args) == 0 {
			return nil, true, in.errAt(call, name+" expects at least one argument")
		}
		args, err := in.evalArgs(env, call)
		if err != nil {
			return nil, true, err
		}
		best := args[0]
		for _, a := range args[1:] {
			op := token.LSS
			if name == "max" {
				op = token.GTR
			}
			better, berr := in.binaryOp(call, op, a, best)
			if berr != nil {
				return nil, true, berr
			}
			if better == true {
				best = a
			}
		}
		return []Value{best}, true, nil

	case "make":
		if len(call.Args) < 1 {
			return nil, true, in.errAt(call, "make expects a type")
		}
		d, err := in.typeOf(env, call.Args[0])
		if err != nil {
			return nil, true, err
		}
		var n0, n1 int
		if len(call.Args) > 1 {
			v, err := in.eval1(env, call.Args[1])
			if err != nil {
				return nil, true, err
			}
			i, ok := toI64(v)
			if !ok {
				return nil, true, in.errAt(call, "make length must be an integer")
			}
			n0 = int(i)
		}
		n1 = n0
		if len(call.Args) > 2 {
			v, err := in.eval1(env, call.Args[2])
			if err != nil {
				return nil, true, err
			}
			i, ok := toI64(v)
			if !ok {
				return nil, true, in.errAt(call, "make capacity must be an integer")
			}
			n1 = int(i)
		}
		// reflect.MakeSlice panics on negative or inverted sizes; validate
		// first so scripts get a positioned error instead of a crash.
		if n0 < 0 {
			return nil, true, in.errAt(call, "make: negative length")
		}
		if n1 < n0 {
			return nil, true, in.errAt(call, "make: length larger than capacity")
		}
		switch d.RT.Kind() {
		case reflect.Slice:
			out := reflect.MakeSlice(d.RT, n0, n1)
			// Go's zero for a struct element is a zero STRUCT. Once the
			// element type has erased to *StructVal, reflect.MakeSlice
			// leaves nil pointers there instead — so make([]P, 3) would
			// hand back three nils that panic on the first field access.
			// Fill them. make([][]P, 3) is NOT this case: its element is
			// a slice, and a nil slice IS Go's zero.
			// make([][2]P, n) is the same case one level in: an array of
			// structs zeroes to structs, which zeroStore builds fresh per
			// slot just as newZero does for a bare struct.
			if et := d.RT.Elem(); needsZeroFill(et) {
				for i := 0; i < n0; i++ {
					// zeroStore answers in the slot's minted type, and
					// builds every struct in it fresh, which is the
					// aliasing newZero exists to stop.
					out.Index(i).Set(zeroStore(et, d.ST))
				}
			}
			return []Value{out.Interface()}, true, nil
		case reflect.Map:
			return []Value{reflect.MakeMap(d.RT).Interface()}, true, nil
		case reflect.Array:
			// Go's own refusal: an array has a fixed size, so there is
			// nothing for make to size. Its zero is `var a [3]int`.
			return nil, true, in.errAt(call, "cannot make "+d.String()+": make takes a slice, map or channel type",
				"hint", "an array needs no make: var a "+d.String())
		}
		return nil, true, in.errAt(call, "make supports slices and maps (not yet channels)")
	}
	return nil, false, nil
}

// ---- conversions ----

func (in *Interp) conversion(env *Env, name string, call *ast.CallExpr) (Value, bool, error) {
	var target reflect.Type
	switch name {
	case "int":
		target = reflect.TypeFor[int]()
	case "int64":
		target = reflect.TypeFor[int64]()
	case "float64":
		target = reflect.TypeFor[float64]()
	case "rune":
		target = reflect.TypeFor[rune]()
	case "byte":
		target = reflect.TypeFor[byte]()
	case "string":
		target = reflect.TypeFor[string]()
	case "any":
		// any(x) is x: every value already is one. It is how a script
		// gets an interface-typed value to switch on, `switch any(n).(type)`.
		if len(call.Args) != 1 {
			return nil, true, in.errAt(call, "any conversion expects one argument")
		}
		v, err := in.eval1(env, call.Args[0])
		return v, true, err
	default:
		// The sized numeric types: int8(x), uint32(x), float32(x). They
		// are in typeIdents for type position, and a conversion is the
		// same name in call position, so one table serves both.
		rt, ok := typeIdents[name]
		if !ok || classOf(rt.Kind()) == notNumeric {
			return nil, false, nil
		}
		target = rt
	}
	if len(call.Args) != 1 {
		return nil, true, in.errAt(call, name+" conversion expects one argument")
	}
	v, err := in.eval1(env, call.Args[0])
	if err != nil {
		return nil, true, err
	}
	if name == "string" {
		switch t := v.(type) {
		case string:
			return t, true, nil
		case rune:
			return string(t), true, nil
		case byte:
			return string(t), true, nil
		case []byte:
			return string(t), true, nil
		case int:
			return string(rune(t)), true, nil
		}
		return nil, true, in.errAt(call, fmt.Sprintf("cannot convert %s to string (use fmt.Sprint or strconv)", valTypeName(v)))
	}
	rv := reflect.ValueOf(v)
	if rv.IsValid() && rv.Type().ConvertibleTo(target) && rv.Kind() != reflect.String {
		return rv.Convert(target).Interface(), true, nil
	}
	return nil, true, in.errAt(call, fmt.Sprintf("cannot convert %s to %s (use strconv)", valTypeName(v), name))
}

// ---- types & composites ----

var typeIdents = map[string]reflect.Type{
	"int":     reflect.TypeFor[int](),
	"int64":   reflect.TypeFor[int64](),
	"float64": reflect.TypeFor[float64](),
	"string":  reflect.TypeFor[string](),
	"bool":    reflect.TypeFor[bool](),
	"byte":    reflect.TypeFor[byte](),
	"rune":    reflect.TypeFor[rune](),
	"any":     reflect.TypeFor[any](),
	"error":   reflect.TypeFor[error](),

	// The sized numeric types. Arithmetic on them still computes in int /
	// float64 (binaryOp); a variable declared with one of these types gets
	// the answer converted back on store, which wraps the way Go's runtime
	// arithmetic does (`var i8 int8 = 127; i8++` is -128).
	"int8":    reflect.TypeFor[int8](),
	"int16":   reflect.TypeFor[int16](),
	"int32":   reflect.TypeFor[int32](),
	"uint":    reflect.TypeFor[uint](),
	"uint8":   reflect.TypeFor[uint8](),
	"uint16":  reflect.TypeFor[uint16](),
	"uint32":  reflect.TypeFor[uint32](),
	"uint64":  reflect.TypeFor[uint64](),
	"uintptr": reflect.TypeFor[uintptr](),
	"float32": reflect.TypeFor[float32](),
}

// typeOf resolves a type expression to the descriptor the rest of the
// interpreter builds values from.
//
// It takes an env because script struct types are ordinary bindings:
// `type P struct{...}` defines P in the scope it appears in, so a type
// name resolves by the same lookup — and obeys the same shadowing — as
// any other identifier. Native type names are checked first, so a script
// cannot redefine `int` out from under a literal.
func (in *Interp) typeOf(env *Env, e ast.Expr) (TypeDesc, error) {
	switch t := e.(type) {
	case *ast.Ident:
		if rt, ok := typeIdents[t.Name]; ok {
			return TypeDesc{RT: rt}, nil
		}
		if st, ok := lookupStructType(env, t); ok {
			return TypeDesc{RT: structValType, ST: st}, nil
		}
		return TypeDesc{}, in.errAt(e, "unknown type "+t.Name)
	case *ast.ArrayType:
		if t.Len != nil {
			return in.arrayTypeOf(env, t, -1)
		}
		el, err := in.typeOf(env, t.Elt)
		if err != nil {
			return TypeDesc{}, err
		}
		// ST rides up from the element: []P is a container whose leaf is
		// the script struct P. storeRT is what the SLICE is built over --
		// a script struct in a slot is its own minted type, so []P and
		// []Q stop being the same reflect.Type here (see store.go).
		return TypeDesc{RT: reflect.SliceOf(el.storeRT()), ST: el.ST, el: inSlot(el)}, nil
	case *ast.MapType:
		k, err := in.typeOf(env, t.Key)
		if err != nil {
			return TypeDesc{}, err
		}
		// A script struct key does NOT go into the map as itself. It
		// erases to a POINTER, and a pointer is comparable — so map[P]V
		// would build happily and then compare identities instead of
		// field values, making every lookup with a freshly built key
		// miss. StructKey is the comparable stand-in Go's own map
		// equality already gets right, and convertTo does the swap.
		//
		// The swap targets the struct's OWN minted key type rather than
		// the shared StructKey, which is what makes map[P]int and
		// map[Q]int different reflect.Types — exact even when the map is
		// empty and there is no key to read a struct off.
		keyRT := k.RT
		// IsStruct, not `k.ST != nil`: ST names the struct at an ELEMENT
		// leaf too, so `map[[]P]int` would otherwise take this branch and
		// build a map keyed by P — accepting a declaration Go rejects,
		// then failing at the first write with a confusing message. A
		// slice key falls through to the comparability check below and is
		// refused where Go refuses it.
		// An array of structs is comparable in Go, but its elements are
		// held as struct POINTERS here, which a map would hash by
		// identity: every lookup with a freshly built key would miss.
		// Refused rather than silently wrong, as a struct key once was.
		// Lifting it is Roadmap N-062: an [N]keyOf(P) storage type.
		if k.RT.Kind() == reflect.Array && arrayHoldsStructs(k.RT) {
			return TypeDesc{}, in.errAt(t.Key, "an array of structs cannot be a map key yet",
				"hint", "key by a struct holding the fields instead")
		}
		if k.IsStruct() {
			// Go refuses a map key type that is not comparable, and a
			// struct with a slice, map or func field is exactly that.
			// The verdict already exists — it is the one `==` uses — so
			// the two answers cannot drift apart. It is also what decides
			// whether keyT was minted at all, so this check comes first.
			if c := k.ST.noCmp; c != nil {
				return TypeDesc{}, in.errAt(t.Key,
					fmt.Sprintf("invalid map key type %s: field %s has type %s", k.ST.Name, c.Path, c.Type),
					"hint", "key by one of its fields, or use a slice")
			}
			keyRT = k.ST.keyT
		}
		// reflect.MapOf PANICS on a key type that is not comparable, so
		// the check has to happen before the call. `map[[]int]int{}`
		// used to reach it and surface through the top-level recover as
		// an unpositioned "grsh internal error"; it is an ordinary
		// positioned script error now. A minted key type passes it, which
		// is the point of minting one.
		if !keyRT.Comparable() {
			return TypeDesc{}, in.errAt(t.Key, "invalid map key type "+k.String())
		}
		v, err := in.typeOf(env, t.Value)
		if err != nil {
			return TypeDesc{}, err
		}
		return TypeDesc{RT: reflect.MapOf(keyRT, v.storeRT()), ST: v.ST, KT: k.ST, el: inSlot(v)}, nil
	case *ast.InterfaceType:
		if len(t.Methods.List) == 0 {
			return TypeDesc{RT: typeIdents["any"]}, nil
		}
	case *ast.ParenExpr:
		return in.typeOf(env, t.X)
	case *ast.StarExpr:
		// *T erases to the one pointer type, *Pointer, and T rides in el
		// -- the leaf a pointer has, as a slice has its element. ST stays
		// nil: ST names a struct held by VALUE at the leaf, and a []*P
		// holds no P.
		//
		// The struct being declared may be named here, and only here and
		// through a container of pointers: `Next *Node` inside Node.
		// Everything else about a struct must be known before it can be
		// used -- its zero, its storage type, its comparability -- which
		// is why a field's type must otherwise be declared first. A
		// pointer needs none of that from its target: its zero is nil and
		// it is comparable whatever it points at. So the target can be a
		// struct still being built, and later be checked against with
		// pointsTo once the struct is finished.
		if id, ok := t.X.(*ast.Ident); ok && in.declaring != nil && id.Name == in.declaring.Name {
			return TypeDesc{RT: pointerType, el: &TypeDesc{RT: structValType, ST: in.declaring}}, nil
		}
		el, err := in.typeOf(env, t.X)
		if err != nil {
			return TypeDesc{}, err
		}
		return TypeDesc{RT: pointerType, el: &el}, nil
	case *ast.StructType:
		st, err := in.anonStruct(env, t)
		if err != nil {
			return TypeDesc{}, err
		}
		return TypeDesc{RT: structValType, ST: st}, nil
	case *ast.SelectorExpr:
		// A qualified type: time.Duration, os.FileMode. The registry holds
		// a type as its reflect.Type (convertToNamed reads the same
		// entries for the conversion form), so a symbol that is anything
		// else -- time.Now -- is not a type and falls to the error below.
		if pkg, ok := t.X.(*ast.Ident); ok {
			if _, bound := env.Get(pkg.Name); !bound {
				if sym, ok := in.lookupPkg(pkg.Name, t.Sel.Name); ok {
					if rt, isType := sym.(reflect.Type); isType {
						return TypeDesc{RT: rt}, nil
					}
				}
				return TypeDesc{}, in.errAt(e, "unknown type "+pkg.Name+"."+t.Sel.Name)
			}
		}
	}
	return TypeDesc{}, in.errAt(e, fmt.Sprintf("unsupported type %T yet", e))
}

// evalComposite builds a composite literal that spells its own type.
//
// Go lets a NESTED literal elide that type -- the inner []int of
// [][]int{{1, 2}} is implied by the outer element type -- so the actual
// construction lives in compositeOf, which takes the type as a parameter
// rather than reading it off the node. This function is the entry point
// for the one literal that has to name a type: the outermost.
func (in *Interp) evalComposite(env *Env, n *ast.CompositeLit) (Value, error) {
	if n.Type == nil {
		// Reachable only where nothing supplies a type from outside --
		// a bare `{1, 2}` in expression position. Every nested position
		// routes through elidedElem instead.
		return nil, in.errAt(n, "composite literal needs an explicit type here")
	}
	// [...]T{...} counts its own length, so its type can only be built
	// once the elements are known; typeOf alone refuses the ellipsis.
	if at, ok := n.Type.(*ast.ArrayType); ok {
		if _, ok := at.Len.(*ast.Ellipsis); ok {
			size, err := in.ellipsisLen(env, n)
			if err != nil {
				return nil, err
			}
			d, err := in.arrayTypeOf(env, at, size)
			if err != nil {
				return nil, err
			}
			return in.compositeOf(env, d, n)
		}
	}
	d, err := in.typeOf(env, n.Type)
	if err != nil {
		return nil, err
	}
	return in.compositeOf(env, d, n)
}

// compositeOf builds a literal of a type already resolved by the caller.
//
// Splitting this from evalComposite is what makes elision work at any
// depth: each level hands its element type down, and a nested literal
// with no type of its own is built against what it was handed. The
// recursion needs no depth limit of its own -- it is bounded by the
// nesting the parser already accepted.
func (in *Interp) compositeOf(env *Env, d TypeDesc, n *ast.CompositeLit) (Value, error) {
	// A script struct reaches this through exactly the same door as a
	// slice or a map, which is what makes []P{{1, 2}} work: elidedElem
	// hands the element descriptor down without caring which kind it is.
	if d.IsStruct() {
		return in.structComposite(env, d.ST, n)
	}
	switch d.RT.Kind() {
	case reflect.Slice:
		out := reflect.MakeSlice(d.RT, 0, len(n.Elts))
		elem := d.Elem()
		for _, el := range n.Elts {
			v, err := in.elidedElem(env, el, elem)
			if err != nil {
				return nil, err
			}
			ev, cerr := convertTo(copyOnStore(v), elem.RT)
			if cerr != nil {
				return nil, in.wrapAt(el, cerr)
			}
			out = reflect.Append(out, ev)
		}
		return out.Interface(), nil
	case reflect.Map:
		out := reflect.MakeMapWithSize(d.RT, len(n.Elts))
		key, elem := d.Key(), d.Elem()
		for _, el := range n.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				return nil, in.errAt(el, "map literal elements need key: value")
			}
			// The key routes through elidedElem for symmetry with the
			// value, but no composite type can currently BE a map key
			// here: arrays are unsupported by typeOf, script structs are
			// refused there outright, and slices and maps are not
			// comparable. So this is uniform rather than useful, and it
			// becomes useful the day arrays land.
			k, err := in.elidedElem(env, kv.Key, key)
			if err != nil {
				return nil, err
			}
			v, err := in.elidedElem(env, kv.Value, elem)
			if err != nil {
				return nil, err
			}
			ck, cerr := keyFor(k, key.RT)
			if cerr != nil {
				return nil, in.wrapAt(kv.Key, cerr)
			}
			rk, cerr := convertTo(ck, key.RT)
			if cerr != nil {
				return nil, in.wrapAt(kv.Key, cerr)
			}
			rv, cerr := convertTo(copyOnStore(v), elem.RT)
			if cerr != nil {
				return nil, in.wrapAt(kv.Value, cerr)
			}
			out.SetMapIndex(rk, rv)
		}
		return out.Interface(), nil
	case reflect.Array:
		return in.arrayComposite(env, d, n)
	}
	return nil, in.errAt(n, "unsupported composite literal type yet")
}

// elidedElem evaluates one element of a composite literal, supplying the
// type when the element is itself a literal that left its own out.
//
//	[][]int{{1, 2}}          want = []int      -- built here
//	[][]int{[]int{1, 2}}     want ignored      -- the node names its type
//	[]P{{1, 2}}              want = P          -- built here too
//	[]int{1, 2}              not a literal     -- ordinary evaluation
//
// Anything that is not an untyped literal takes the ordinary path, so
// this costs one type switch per element and changes nothing else.
func (in *Interp) elidedElem(env *Env, e ast.Expr, want TypeDesc) (Value, error) {
	lit, ok := e.(*ast.CompositeLit)
	if !ok || lit.Type != nil {
		return in.eval1(env, e)
	}
	if want.RT == nil {
		return nil, in.errAt(e, "composite literal needs an explicit type here")
	}
	// `[]any{{1}}` lands here: an interface element type says nothing
	// about what to build, and Go rejects it for the same reason. Naming
	// the type is the fix in both languages, so say so.
	// A struct map key whose identity did not survive the trip. A type
	// typeOf built carries every level's descriptor down (TypeDesc.el),
	// so `[]map[P]int{{{1}: 2}}` knows its key is P and never gets here
	// (N-006). A descriptor read off a VALUE has no such tree: it knows a
	// key is some struct but not which. The minted type could name a
	// struct of that SHAPE, and that is exactly what must not be guessed
	// at -- see TypeDesc.Key. The literal has to name it.
	if keyOwnerOf(want.RT) != nil && want.ST == nil {
		return nil, in.errAt(e, "a struct map key must name its type here",
			"hint", "write P{...} instead of {...}: a map nested in another container does not carry its key type down")
	}
	// []*P{{1}} is []*P{&P{1}}: Go lets an element literal of pointer type
	// elide the &T as well as the T.
	if want.RT == pointerType && want.el != nil && want.el.IsStruct() {
		v, err := in.compositeOf(env, *want.el, lit)
		if err != nil {
			return nil, err
		}
		return newCell(v, want.el.ST.desc), nil
	}
	if k := want.RT.Kind(); !want.IsStruct() && k != reflect.Slice && k != reflect.Map && k != reflect.Array {
		return nil, in.errAt(e, fmt.Sprintf("composite literal needs an explicit type here: %s is not a composite type", want))
	}
	return in.compositeOf(env, want, lit)
}
