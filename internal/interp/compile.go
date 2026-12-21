package interp

import (
	"fmt"
	"go/ast"
	"go/token"
	"os"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// ---- the compiled evaluator (N-036) ----
//
// The walker (evalStmt, eval1) decides what every node IS each time it
// runs it: a type switch on the node, then a switch on its operator, then
// a name lookup that hashes at the global scope. A loop body pays all of
// that on every iteration, for answers that never change. This file
// answers them once. Each node becomes a Go closure that already knows
// its kind, its operator and its operands' closures, and the loop runs
// the closures.
//
// It is TIERED, not a replacement. Only code that repeats is compiled,
// meaning loops and function bodies. Inside it, every node kind the compiler
// does not cover is handed back to the walker, so a construct the
// compiler has never heard of still runs, exactly as before:
//
//	walker                                    compiled closures
//	──────                                    ─────────────────
//	top-level statements ─ for / range ────▶  loopCode(n) ──────┐
//	callClosure ────────── function body ──▶  funcCode body ────┤
//	                                                            ▼
//	                                          execFn / evalFn, built once
//	                                          per node per unit, run many
//	                                                            │
//	in.evalStmt / in.eval1 ◀── a node kind the compiler ────────┘
//	                           does not cover
//
// So the walker remains the definition of the language. A compiled node
// MIRRORS its walker case, step for step: the same evaluation order, the
// same helper for every rule (binaryOp, copyOnStore, inferredTypeIn,
// bindRangeVar, singleOf, ...), the same error at the same node. What it
// removes is the dispatch, not the semantics, which is why the compiler
// covers only the hot kinds. A rule that lives in one helper both sides
// call cannot drift, and the cases below call the helper rather than
// restating it.
//
// Three things make the compiled form faster:
//
//  1. Dispatch is paid once. The type switch, the operator switch, the
//     `singleValued` and `assignOp` questions are asked when the closure
//     is built.
//  2. Names resolve through a slot cache (slot, below): small local scopes
//     are still scanned, but the global scope, which hashes the name in
//     the walker, is reached at a remembered position.
//  3. Common operand types take a fast path. `int + int` is computed
//     inline before binaryOp's general ladder of type checks.
//
// A fourth is an allocation: a block that declares nothing runs in its
// parent's scope instead of opening an empty one (block, below). That is
// the per-iteration Env the plain loop used to allocate.
//
// GRSH_INTERP=walk turns all of it off, so the whole test suite can be run
// against the walker it mirrors, and TestCompiledMatchesWalker runs a
// corpus both ways in-process.

// evalFn is a compiled single-valued expression: eval1 for one node.
type evalFn func(in *Interp, env *Env) (Value, error)

// multiFn is a compiled expression in a context that takes all of its
// values (a statement, a return, an assignment): evalExpr for one node.
type multiFn func(in *Interp, env *Env) ([]Value, error)

// execFn is a compiled statement: evalStmt for one node.
type execFn func(in *Interp, env *Env) (control, error)

// condFn is a compiled condition: evalBool for one node.
type condFn func(in *Interp, env *Env) (bool, error)

// walkByDefault is New's walkOnly. Read once, at start-up: it is a switch
// for checking the compiler, not a setting a session changes.
var walkByDefault = os.Getenv("GRSH_INTERP") == "walk"

// codeCacheMax bounds a unit's compiled-code maps, for the reason
// litCacheMax bounds its literals. A {expr} fragment is re-parsed into
// fresh nodes whenever the fragment cache is cleared, and a function
// literal or loop inside one would otherwise add an entry per re-parse
// for the life of the unit. Cleared wholesale; the steady state is small.
const codeCacheMax = 4096

// funcCode is the compiled form of one function literal in one unit,
// shared by every Closure made from that literal.
//
// body is compiled on the first CALL, not when the literal is evaluated.
// A closure that is made and never called (a handler that never fires)
// costs nothing, and the body's types are resolved lazily anyway (see
// paramTypes).
type funcCode struct {
	src  *source
	body execFn
}

// funcCodeIn returns the shared holder for lit in src, making it on
// first use. src nil (a bare harness with no unit) gets a fresh holder
// every time: correct, just never shared.
func funcCodeIn(src *source, lit *ast.FuncLit) *funcCode {
	if src == nil {
		return &funcCode{}
	}
	if fc, ok := src.funcs[lit]; ok {
		return fc
	}
	fc := &funcCode{src: src}
	if src.funcs == nil {
		src.funcs = make(map[*ast.FuncLit]*funcCode, 4)
	} else if len(src.funcs) >= codeCacheMax {
		clear(src.funcs)
	}
	src.funcs[lit] = fc
	return fc
}

// funcCodeFor is funcCodeIn for a literal the walker is evaluating, which
// always belongs to the unit being run.
func (in *Interp) funcCodeFor(lit *ast.FuncLit) *funcCode {
	return funcCodeIn(in.src, lit)
}

// runBody runs cl's body in scope, as callClosure's
// `in.evalStmt(scope, cl.Fn.Body)` did: compiled, unless the compiler is
// off or the closure has no holder.
//
// The compile happens here, under the callee's unit (callClosure has
// entered it), so the holder's src and in.src agree.
func (in *Interp) runBody(cl *Closure, scope *Env) (control, error) {
	fc := cl.code
	if in.walkOnly || fc == nil {
		return in.evalStmt(scope, cl.Fn.Body)
	}
	if fc.body == nil {
		fc.body = (&compiler{src: fc.src}).block(cl.Fn.Body)
	}
	return fc.body(in, scope)
}

// wantsRetSlot reports whether a call of cl should get a one-value return
// slot (newCallScope, Interp.retBuf). That requires two things:
//
//   - The body runs compiled, with runBody's test. Only the compiled
//     `return x` writes the slot; the walker's builds its own slice.
//   - cl declares exactly one result, unnamed: `func(...) T`. With no
//     result there is nothing to carry. Several go in a slice of their
//     own length. Named ones are read back from their bindings after the
//     defers (namedResults.read), so the slot would never be what returns.
//
// Asked per call, from fields already in cache. The answer does not
// change for a given closure, but caching it would add a field to
// Closure, which is at the top of its size class (see Closure.code).
func (in *Interp) wantsRetSlot(cl *Closure) bool {
	if in.walkOnly || cl.code == nil {
		return false
	}
	res := cl.Fn.Type.Results
	return res != nil && len(res.List) == 1 && len(res.List[0].Names) == 0
}

// loopCode returns the compiled core of a for or range loop the walker
// has reached, compiling it on first use. "Core" because evalStmt has
// already run the statement prologue (stmtStart) when it gets here.
//
// Cached on the unit, by node, so a loop the walker runs many times
// (nested in a walked switch, say) is compiled once.
func (in *Interp) loopCode(n ast.Stmt) execFn {
	src := in.src
	if src != nil {
		if fn, ok := src.loops[n]; ok {
			return fn
		}
	}
	c := &compiler{src: src}
	var fn execFn
	switch n := n.(type) {
	case *ast.ForStmt:
		fn = c.forLoop(n)
	case *ast.RangeStmt:
		fn = c.rangeLoop(n)
	default:
		// Only the two loop kinds are handed over (evalStmt).
		return func(in *Interp, env *Env) (control, error) {
			return control{}, in.errAt(n, fmt.Sprintf("internal: loopCode given %T", n))
		}
	}
	if src != nil {
		if src.loops == nil {
			src.loops = make(map[ast.Stmt]execFn, 4)
		} else if len(src.loops) >= codeCacheMax {
			clear(src.loops)
		}
		src.loops[n] = fn
	}
	return fn
}

// stmtStart is evalStmt's prologue, which every compiled statement runs
// first: the Go-ran-last stamp (N-027) and the interrupt check. See
// evalStmt for why both live at the START of a statement. Small enough to
// inline, so the compiled statements pay what the walker pays.
func stmtStart(in *Interp) error {
	in.sh.GoStmtSeq = in.sh.StatusSeq
	if in.sh.Interrupted() && in.sh.TakeInterrupt() {
		return shellexec.ErrInterrupted
	}
	return nil
}

// ---- name resolution ----

// slot resolves one identifier at one place in the code, caching where it
// was found in the OUTERMOST scope.
//
// The walker's lookup (Env.cell) scans each scope from the innermost out.
// The inner scopes are small, a function's parameters or a block's
// locals, and scanning them is cheap. The outermost is the globals:
// every builtin and every top-level name a session has declared, held
// behind a map that hashes the name on every lookup. And a lookup ends
// there more often than not. A global variable's read does, and so does
// every `nil`, `true` and `false`, which are only found after the whole
// chain has missed.
//
// So slot scans the inner scopes exactly as cell does, and only the last
// scope is cached:
//
//	env ─▶ block ─▶ params ─▶ ... ─▶ globals
//	       scan     scan             cached: (scope, position) or
//	                                         (scope, length) for a miss
//
// It is EXACT, not a heuristic, because scopes are append-only. Nothing
// ever removes a binding or reorders them; a redeclaration overwrites in
// place (DefineTyped), and pointers into a scope already rely on
// positions being stable (pointer.go). So in the same scope:
//
//   - a name found at position i is at position i forever, and
//   - a name absent while the scope held n bindings is still absent while
//     it holds n.
//
// The inner scopes are never cached, so a shadowing binding declared
// nearer than the cached one is always seen first, as cell sees it.
// Nothing here relies on the same node always running under the same
// chain of scopes (a {expr} fragment's need not).
//
// One slot per compiled identifier, used only from the evaluator's
// goroutine (see Closure.paramList for the same assumption).
type slot struct {
	id    *ast.Ident
	outer *Env // the outermost scope the cache describes; nil: none yet
	idx   int  // the name's position in outer, or -1 when absent
	n     int  // len(outer.vars) when the absence was recorded
}

func newSlot(id *ast.Ident) *slot { return &slot{id: id, idx: -1} }

// cell returns the binding the name resolves to from env, or nil when no
// scope binds it: Env.cell's answer. The pointer is valid until the next
// Define into its scope, so the caller uses it at once.
func (s *slot) cell(env *Env) *binding {
	name := s.id.Name
	sc := env
	for sc.parent != nil {
		if i := sc.find(name); i >= 0 {
			return &sc.vars[i]
		}
		sc = sc.parent
	}
	if sc == s.outer {
		if s.idx >= 0 {
			return &sc.vars[s.idx]
		}
		if len(sc.vars) == s.n {
			return nil
		}
	}
	i := sc.find(name)
	s.outer, s.idx, s.n = sc, i, len(sc.vars)
	if i < 0 {
		return nil
	}
	return &sc.vars[i]
}

// read is eval1's *ast.Ident case.
func (s *slot) read(in *Interp, env *Env) (Value, error) {
	if b := s.cell(env); b != nil {
		return b.val, nil
	}
	return in.unboundIdent(s.id)
}

// write is setLValue's *ast.Ident case for a name that is not `_`: the
// value is copied as any store copies it, then written through the
// binding's own rule (binding.store, shared with Env.Assign).
func (s *slot) write(in *Interp, env *Env, v Value) error {
	v = copyOnStore(v)
	b := s.cell(env)
	if b == nil {
		return in.errAt(s.id, "undefined: "+s.id.Name+" (use := to declare)")
	}
	if err := b.store(v); err != nil {
		return in.wrapAt(s.id, err, "var", s.id.Name)
	}
	return nil
}

// unboundIdent is eval1's answer for a name no scope binds: one of the
// three predeclared values, else undefined. They are checked AFTER the
// scopes, as in Go, because a script may shadow them.
func (in *Interp) unboundIdent(n *ast.Ident) (Value, error) {
	switch n.Name {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "nil":
		return nil, nil
	}
	return nil, in.errAt(n, "undefined: "+n.Name)
}

// ---- the compiler ----

// compiler builds the closures for one unit's AST. src is that unit, which
// a function literal's shared holder is keyed on. It holds nothing else:
// a closure it builds captures only nodes, other closures and constants,
// never the compiler, so compiled code is free to outlive it.
type compiler struct {
	src *source
}

// ---- expressions ----

// expr compiles a single-valued expression, eval1's cases.
func (c *compiler) expr(e ast.Expr) evalFn {
	switch n := e.(type) {
	case *ast.Ident:
		s := newSlot(n)
		return s.read

	case *ast.BasicLit:
		// Folded to its value now. Interp.literal parses a literal once
		// per unit too; this just moves the once to compile time. A
		// literal that does not parse is left to literal, which reports it
		// at run time exactly as the walker does.
		if v, err := litValue(n); err == nil {
			return func(*Interp, *Env) (Value, error) { return v, nil }
		}
		return func(in *Interp, _ *Env) (Value, error) { return in.literal(n) }

	case *ast.ParenExpr:
		return c.expr(n.X)

	case *ast.BinaryExpr:
		return c.binary(n)

	case *ast.UnaryExpr:
		return c.unary(n)

	case *ast.SelectorExpr:
		return c.selector(n)

	case *ast.IndexExpr:
		x, i := c.expr(n.X), c.expr(n.Index)
		return func(in *Interp, env *Env) (Value, error) {
			cv, err := x(in, env)
			if err != nil {
				return nil, err
			}
			iv, err := i(in, env)
			if err != nil {
				return nil, err
			}
			return in.indexValue(n, cv, iv)
		}

	case *ast.FuncLit:
		// The holder is found now, so making a closure at run time is one
		// allocation and no lookup.
		fc := funcCodeIn(c.src, n)
		return func(_ *Interp, env *Env) (Value, error) {
			return &Closure{Fn: n, Env: env, code: fc}, nil
		}

	case *ast.CallExpr:
		return c.call1(n)
	}
	// Everything else: a type assertion, *p, a slice expression, a
	// composite literal, and the kinds nothing supports (the walker
	// reports those).
	return func(in *Interp, env *Env) (Value, error) { return in.eval1(env, e) }
}

// multi compiles an expression in a context that takes all its values,
// evalExpr's cases.
func (c *compiler) multi(e ast.Expr) multiFn {
	switch n := e.(type) {
	case *ast.ParenExpr:
		return c.multi(n.X)
	case *ast.CallExpr:
		return c.call(n)
	case *ast.TypeAssertExpr:
		return func(in *Interp, env *Env) ([]Value, error) { return in.evalExpr(env, n) }
	}
	x := c.expr(e)
	return func(in *Interp, env *Env) ([]Value, error) {
		v, err := x(in, env)
		if err != nil {
			return nil, err
		}
		return []Value{v}, nil
	}
}

// cond compiles a condition, evalBool.
func (c *compiler) cond(e ast.Expr) condFn {
	x := c.expr(e)
	return func(in *Interp, env *Env) (bool, error) {
		v, err := x(in, env)
		if err != nil {
			return false, err
		}
		b, ok := v.(bool)
		if !ok {
			return false, in.errAt(e, fmt.Sprintf("condition must be bool, got %s", valTypeName(v)))
		}
		return b, nil
	}
}

// operands evaluates a binary expression's two sides, left first.
func operands(in *Interp, env *Env, x, y evalFn) (Value, Value, error) {
	a, err := x(in, env)
	if err != nil {
		return nil, nil, err
	}
	b, err := y(in, env)
	if err != nil {
		return nil, nil, err
	}
	return a, b, nil
}

// binary compiles evalBinary.
//
// The operator is fixed by the node, so each gets a closure of its own,
// with the case worth special-casing done inline: two ints. binaryOp
// reaches the same answer only after asking whether both are strings and
// whether both are bools, then converting each through toI64, then a
// switch on the operator. Anything that is not two ints (two float64s,
// for the arithmetic) goes to binaryOp, which stays the definition of
// every operator. That covers a string, a named numeric, a struct and
// an int/float mix.
//
// The inline results are binaryOp's: intOp computes `int(int64(x) op
// int64(y))`, which for two ints is `x op y` on every platform (the
// low bits of a sum, difference or product do not depend on the width it
// was computed at). / and % are not inlined: their zero-divisor error
// belongs to intOp.
func (c *compiler) binary(n *ast.BinaryExpr) evalFn {
	op := n.Op
	switch op {
	case token.LAND:
		x, y := c.cond(n.X), c.cond(n.Y)
		return func(in *Interp, env *Env) (Value, error) {
			l, err := x(in, env)
			if err != nil || !l {
				return l, err
			}
			r, err := y(in, env)
			if err != nil {
				return nil, err
			}
			return r, nil
		}
	case token.LOR:
		x, y := c.cond(n.X), c.cond(n.Y)
		return func(in *Interp, env *Env) (Value, error) {
			l, err := x(in, env)
			if err != nil || l {
				return l, err
			}
			r, err := y(in, env)
			if err != nil {
				return nil, err
			}
			return r, nil
		}
	}

	x, y := c.expr(n.X), c.expr(n.Y)
	switch op {
	case token.ADD:
		return func(in *Interp, env *Env) (Value, error) {
			a, b, err := operands(in, env, x, y)
			if err != nil {
				return nil, err
			}
			if ai, ok := a.(int); ok {
				if bi, ok := b.(int); ok {
					return ai + bi, nil
				}
			} else if af, ok := a.(float64); ok {
				if bf, ok := b.(float64); ok {
					return af + bf, nil
				}
			}
			return in.binaryOp(n, op, a, b)
		}
	case token.SUB:
		return func(in *Interp, env *Env) (Value, error) {
			a, b, err := operands(in, env, x, y)
			if err != nil {
				return nil, err
			}
			if ai, ok := a.(int); ok {
				if bi, ok := b.(int); ok {
					return ai - bi, nil
				}
			} else if af, ok := a.(float64); ok {
				if bf, ok := b.(float64); ok {
					return af - bf, nil
				}
			}
			return in.binaryOp(n, op, a, b)
		}
	case token.MUL:
		return func(in *Interp, env *Env) (Value, error) {
			a, b, err := operands(in, env, x, y)
			if err != nil {
				return nil, err
			}
			if ai, ok := a.(int); ok {
				if bi, ok := b.(int); ok {
					return ai * bi, nil
				}
			} else if af, ok := a.(float64); ok {
				if bf, ok := b.(float64); ok {
					return af * bf, nil
				}
			}
			return in.binaryOp(n, op, a, b)
		}
	case token.LSS:
		return intCompare(n, x, y, func(a, b int) bool { return a < b })
	case token.LEQ:
		return intCompare(n, x, y, func(a, b int) bool { return a <= b })
	case token.GTR:
		return intCompare(n, x, y, func(a, b int) bool { return a > b })
	case token.GEQ:
		return intCompare(n, x, y, func(a, b int) bool { return a >= b })
	case token.EQL:
		return intCompare(n, x, y, func(a, b int) bool { return a == b })
	case token.NEQ:
		return intCompare(n, x, y, func(a, b int) bool { return a != b })
	}
	return func(in *Interp, env *Env) (Value, error) {
		a, b, err := operands(in, env, x, y)
		if err != nil {
			return nil, err
		}
		return in.binaryOp(n, op, a, b)
	}
}

// intCompare is a comparison with two ints compared inline. cmp is a
// literal passed at each call site; intCompare is small enough to inline
// there, and the literal with it, so the comparison compiles to a direct
// instruction rather than an indirect call.
func intCompare(n *ast.BinaryExpr, x, y evalFn, cmp func(a, b int) bool) evalFn {
	op := n.Op
	return func(in *Interp, env *Env) (Value, error) {
		a, b, err := operands(in, env, x, y)
		if err != nil {
			return nil, err
		}
		if ai, ok := a.(int); ok {
			if bi, ok := b.(int); ok {
				return cmp(ai, bi), nil
			}
		}
		return in.binaryOp(n, op, a, b)
	}
}

// unary compiles eval1's *ast.UnaryExpr case: &x resolves a location
// (pointer.go) and is the walker's; the rest evaluate x and apply
// unaryOp, with `-int` and `!bool` inline.
func (c *compiler) unary(n *ast.UnaryExpr) evalFn {
	if n.Op == token.AND {
		return func(in *Interp, env *Env) (Value, error) { return in.addressOf(env, n) }
	}
	x := c.expr(n.X)
	op := n.Op
	return func(in *Interp, env *Env) (Value, error) {
		v, err := x(in, env)
		if err != nil {
			return nil, err
		}
		switch op {
		case token.SUB:
			if i, ok := v.(int); ok {
				return -i, nil
			}
		case token.NOT:
			if b, ok := v.(bool); ok {
				return !b, nil
			}
		}
		return in.unaryOp(n, op, v)
	}
}

// selector compiles evalSelector. `pkg.Sym` is a package symbol only
// while no scope binds pkg, and that is asked on every evaluation, as the
// walker asks it: a later `fmt := ...` shadows the package.
func (c *compiler) selector(n *ast.SelectorExpr) evalFn {
	if pkg, ok := n.X.(*ast.Ident); ok {
		s := newSlot(pkg)
		sym := n.Sel.Name
		return func(in *Interp, env *Env) (Value, error) {
			if b := s.cell(env); b != nil {
				return in.evalSelectorOn(n, b.val)
			}
			if v, ok := in.lookupPkg(pkg.Name, sym); ok {
				return v, nil
			}
			// Unbound and not a package: whatever eval1 makes of the bare
			// name (nil.X, or undefined), then the selection on it.
			v, err := in.unboundIdent(pkg)
			if err != nil {
				return nil, err
			}
			return in.evalSelectorOn(n, v)
		}
	}
	x := c.expr(n.X)
	return func(in *Interp, env *Env) (Value, error) {
		v, err := x(in, env)
		if err != nil {
			return nil, err
		}
		return in.evalSelectorOn(n, v)
	}
}

// call1 is a call in a single-value context: eval1's tail for a
// *ast.CallExpr. No value is an error, and two or more go through the
// single-value rule (multivalue.go).
func (c *compiler) call1(n *ast.CallExpr) evalFn {
	m := c.call(n)
	return func(in *Interp, env *Env) (Value, error) {
		vals, err := m(in, env)
		if err != nil {
			return nil, err
		}
		if len(vals) == 0 {
			return nil, in.errAt(n, "expression has no value")
		}
		if len(vals) > 1 {
			return in.singleOf(n, vals, in.lastSig)
		}
		return vals[0], nil
	}
}

// call compiles evalCall for the shape worth compiling, `f(a, b)` with f
// a name, and leaves every other shape to the walker whole.
//
// For `f(a, b)` the walker's path is: f unbound → a Go builtin, else a
// conversion, else undefined; f bound → callValue, which evaluates the
// arguments (evalArgsFor → evalArgs, each copied on the way in) and calls
// a script closure through callClosure or anything else through reflect.
// Compiled, the arguments are compiled closures and a script closure is
// called directly. The other branches call the same helpers the walker
// does.
//
// Left to the walker entirely:
//
//	__shell(n) __capture(n) __import(p)   intrinsics
//	f(xs...)                              callValue refuses it
//	f(g())                                the spread rule (evalArgsFor)
//	pkg.F(x), v.M(x), (f)(x), func(){}()  method dispatch, receivers,
//	                                      registry lookups: walked
func (c *compiler) call(n *ast.CallExpr) multiFn {
	walk := func(in *Interp, env *Env) ([]Value, error) { return in.evalCall(env, n) }
	id, ok := n.Fun.(*ast.Ident)
	if !ok || n.Ellipsis.IsValid() {
		return walk
	}
	switch id.Name {
	case "__shell", "__capture", "__import":
		return walk
	}
	if len(n.Args) == 1 {
		if g, ok := ast.Unparen(n.Args[0]).(*ast.CallExpr); ok && !isCaptureCall(g) {
			return walk
		}
	}
	args := make([]evalFn, len(n.Args))
	for i, a := range n.Args {
		args[i] = c.expr(a)
	}
	s := newSlot(id)
	return func(in *Interp, env *Env) ([]Value, error) {
		b := s.cell(env)
		if b == nil {
			if vals, handled, err := in.goBuiltin(env, id.Name, n); handled {
				return vals, err
			}
			if v, handled, err := in.conversion(env, id.Name, n); handled {
				return []Value{v}, err
			}
			return nil, in.errAt(id, "undefined: "+id.Name)
		}
		// Read now: an argument may declare into the scope f lives in,
		// and b does not survive that.
		fn := b.val
		cl, ok := fn.(*Closure)
		if !ok {
			return in.callValue(env, n, fn, id.Name)
		}
		// evalArgs, with compiled arguments: nil for none, each copied
		// as a parameter is a fresh location.
		var argv []Value
		if len(args) > 0 {
			argv = make([]Value, len(args))
			for i, a := range args {
				v, err := a(in, env)
				if err != nil {
					return nil, err
				}
				argv[i] = copyOnStore(v)
			}
		}
		return in.callClosure(n, cl, argv)
	}
}

// ---- statements ----

// stmt compiles one statement, evalStmt's cases. Each compiled statement
// begins with stmtStart, as evalStmt does; one left to the walker gets it
// from evalStmt itself.
func (c *compiler) stmt(st ast.Stmt) execFn {
	switch n := st.(type) {
	case *ast.ExprStmt:
		return c.exprStmt(n)
	case *ast.AssignStmt:
		return c.assign(n)
	case *ast.IncDecStmt:
		return c.incDec(n)
	case *ast.IfStmt:
		return c.ifStmt(n)
	case *ast.BlockStmt:
		return c.block(n)
	case *ast.ForStmt:
		return withStart(c.forLoop(n))
	case *ast.RangeStmt:
		return withStart(c.rangeLoop(n))
	case *ast.ReturnStmt:
		return c.returnStmt(n)
	case *ast.BranchStmt:
		return c.branch(n)
	case *ast.LabeledStmt:
		return c.labeled(n)
	case *ast.EmptyStmt:
		return func(in *Interp, _ *Env) (control, error) { return control{}, stmtStart(in) }
	}
	// Declarations, switches, type switches, defer, and the kinds nothing
	// supports.
	return func(in *Interp, env *Env) (control, error) { return in.evalStmt(env, st) }
}

// withStart prefixes a loop's core with the statement prologue.
func withStart(core execFn) execFn {
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		return core(in, env)
	}
}

// exprStmt compiles evalStmt's *ast.ExprStmt case: a shell statement, or
// an expression whose values are dropped, except that a call's non-nil
// trailing error aborts (see evalStmt for that rule's reasoning).
func (c *compiler) exprStmt(n *ast.ExprStmt) execFn {
	call, isCall := n.X.(*ast.CallExpr)
	if isCall {
		if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "__shell" {
			return func(in *Interp, env *Env) (control, error) {
				if err := stmtStart(in); err != nil {
					return control{}, err
				}
				return in.runShellStmt(env, call)
			}
		}
	}
	m := c.multi(n.X)
	abortOnErr := isCall && !isCaptureCall(n.X)
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		vals, err := m(in, env)
		if err != nil {
			return control{}, err
		}
		if abortOnErr && len(vals) > 0 {
			if last, ok := vals[len(vals)-1].(error); ok && last != nil {
				return control{}, in.wrapAt(n.X, last)
			}
		}
		return control{}, nil
	}
}

// assign compiles Interp.assign for its common shapes:
//
//	x op= e            one name, compound
//	x = e   x := e     one target, one single-valued source
//	v, err := f(x)     any targets, one call (assignRHS's rules, by fitRHS)
//	a, b = x, y        as many sources as targets
//
// The rest go to assign itself: a comma-ok index or type assertion, a
// parenthesised call, a count that does not pair up, a compound or :=
// whose target is not a name (assign reports or handles each).
func (c *compiler) assign(as *ast.AssignStmt) execFn {
	walk := func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		return control{}, in.assign(env, as)
	}
	_, compound := assignOp(as.Tok)
	if len(as.Lhs) == 1 && len(as.Rhs) == 1 && (compound || singleValued(as.Rhs[0])) {
		return c.assignOne(as, walk)
	}
	if compound || (as.Tok != token.DEFINE && as.Tok != token.ASSIGN) {
		return walk
	}
	ts, ok := c.targets(as)
	if !ok {
		return walk
	}
	nLhs := len(as.Lhs)

	if len(as.Rhs) == 1 {
		call, ok := as.Rhs[0].(*ast.CallExpr)
		if !ok {
			return walk
		}
		// assign → assignRHS → evalExpr(call), then fitRHS: a trailing
		// declared error is dropped when nil and aborts when not, a
		// $(...)'s status is dropped, any other count is a mismatch.
		m := c.call(call)
		return func(in *Interp, env *Env) (control, error) {
			if err := stmtStart(in); err != nil {
				return control{}, err
			}
			vals, err := m(in, env)
			if err != nil {
				return control{}, err
			}
			if vals, err = in.fitRHS(call, nLhs, vals); err != nil {
				return control{}, err
			}
			if len(vals) != nLhs {
				return control{}, in.assignMismatch(nLhs, as.Rhs, len(vals))
			}
			return control{}, in.bindTargets(env, as, ts, vals)
		}
	}

	if len(as.Rhs) != nLhs {
		return walk
	}
	// assignRHS evaluates each source as one value, left to right.
	srcs := make([]evalFn, nLhs)
	for i, r := range as.Rhs {
		srcs[i] = c.expr(r)
	}
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		vals := make([]Value, nLhs)
		for i, s := range srcs {
			v, err := s(in, env)
			if err != nil {
				return control{}, err
			}
			vals[i] = v
		}
		return control{}, in.bindTargets(env, as, ts, vals)
	}
}

// target is one left-hand side of a compiled assignment: a name with its
// slot, `_`, or a place (a field, an element, *p) left to setLValue.
type target struct {
	lhs ast.Expr
	id  *ast.Ident // nil for a place
	s   *slot      // nil for `_` and for a place
}

// targets compiles an assignment's left side. false sends the statement
// to the walker: a := whose target is not a name, which assign refuses
// after evaluating the source.
func (c *compiler) targets(as *ast.AssignStmt) ([]target, bool) {
	ts := make([]target, len(as.Lhs))
	for i, lhs := range as.Lhs {
		ts[i].lhs = lhs
		id, ok := lhs.(*ast.Ident)
		if !ok {
			if as.Tok == token.DEFINE {
				return nil, false
			}
			continue
		}
		ts[i].id = id
		if id.Name != "_" {
			ts[i].s = newSlot(id)
		}
	}
	return ts, true
}

// bindTargets is assign's loop over its targets once the values are in
// hand: := declares each name (with the type the paired source gives it,
// inferredTypeIn), = stores into each target, and `_` takes nothing.
func (in *Interp) bindTargets(env *Env, as *ast.AssignStmt, ts []target, vals []Value) error {
	define := as.Tok == token.DEFINE
	paired := len(as.Rhs) == len(as.Lhs)
	for i := range ts {
		t := &ts[i]
		if define {
			if t.s == nil {
				continue // `_`
			}
			var d *TypeDesc
			if paired {
				d = in.inferredTypeIn(env, as.Rhs[i], vals[i])
			}
			env.DefineTyped(t.id.Name, copyOnStore(vals[i]), d)
			continue
		}
		var err error
		switch {
		case t.s != nil:
			err = t.s.write(in, env, vals[i])
		case t.id == nil:
			err = in.setLValue(env, t.lhs, vals[i])
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// assignOne is assign for one target and one source: compound, or a
// single-valued source.
func (c *compiler) assignOne(as *ast.AssignStmt, walk execFn) execFn {
	if op, ok := assignOp(as.Tok); ok {
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok || id.Name == "_" {
			return walk
		}
		// assign: the target's value, then the source, then binaryOp
		// placed at the statement, then setLValue. The name is looked up
		// again for the write, because evaluating the source can declare
		// into the scope that holds it.
		s := newSlot(id)
		rhs := c.expr(as.Rhs[0])
		return func(in *Interp, env *Env) (control, error) {
			if err := stmtStart(in); err != nil {
				return control{}, err
			}
			cur, err := s.read(in, env)
			if err != nil {
				return control{}, err
			}
			r, err := rhs(in, env)
			if err != nil {
				return control{}, err
			}
			var nv Value
			if ci, ok := cur.(int); ok && op == token.ADD {
				if ri, ok := r.(int); ok {
					nv = ci + ri
				}
			}
			if nv == nil {
				if nv, err = in.binaryOp(as, op, cur, r); err != nil {
					return control{}, err
				}
			}
			return control{}, s.write(in, env, nv)
		}
	}

	rhs := c.expr(as.Rhs[0])
	id, isIdent := as.Lhs[0].(*ast.Ident)

	if as.Tok != token.DEFINE {
		if !isIdent {
			// A field, an element, *p: the walker's setLValue, which
			// resolves the place, given the compiled source's value.
			lhs := as.Lhs[0]
			return func(in *Interp, env *Env) (control, error) {
				if err := stmtStart(in); err != nil {
					return control{}, err
				}
				v, err := rhs(in, env)
				if err != nil {
					return control{}, err
				}
				return control{}, in.setLValue(env, lhs, v)
			}
		}
		if id.Name == "_" {
			return func(in *Interp, env *Env) (control, error) {
				if err := stmtStart(in); err != nil {
					return control{}, err
				}
				_, err := rhs(in, env)
				return control{}, err
			}
		}
		s := newSlot(id)
		return func(in *Interp, env *Env) (control, error) {
			if err := stmtStart(in); err != nil {
				return control{}, err
			}
			v, err := rhs(in, env)
			if err != nil {
				return control{}, err
			}
			return control{}, s.write(in, env, v)
		}
	}

	if !isIdent || id.Name == "_" {
		return walk // assign evaluates the source, then refuses or drops it
	}
	src := as.Rhs[0]
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		v, err := rhs(in, env)
		if err != nil {
			return control{}, err
		}
		env.DefineTyped(id.Name, copyOnStore(v), in.inferredTypeIn(env, src, v))
		return control{}, nil
	}
}

// incDec compiles evalStmt's *ast.IncDecStmt case for a name: read it,
// binaryOp(n, ±, x, 1) with an int done inline, write it back. Any other
// target (xs[i]++, p.N++) goes to the walker.
func (c *compiler) incDec(n *ast.IncDecStmt) execFn {
	id, ok := n.X.(*ast.Ident)
	if !ok || id.Name == "_" {
		return func(in *Interp, env *Env) (control, error) { return in.evalStmt(env, n) }
	}
	op, delta := token.ADD, 1
	if n.Tok == token.DEC {
		op, delta = token.SUB, -1
	}
	s := newSlot(id)
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		cur, err := s.read(in, env)
		if err != nil {
			return control{}, err
		}
		var nv Value
		if i, ok := cur.(int); ok {
			nv = i + delta
		} else if nv, err = in.binaryOp(n, op, cur, 1); err != nil {
			return control{}, err
		}
		return control{}, s.write(in, env, nv)
	}
}

// ifStmt compiles evalStmt's *ast.IfStmt case: a scope only for an init,
// then the condition, then the body or the else (a block or another if).
func (c *compiler) ifStmt(n *ast.IfStmt) execFn {
	var init, els execFn
	if n.Init != nil {
		init = c.stmt(n.Init)
	}
	if n.Else != nil {
		els = c.stmt(n.Else)
	}
	cond := c.cond(n.Cond)
	body := c.block(n.Body)
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		scope := env
		if init != nil {
			scope = NewEnv(env)
			if _, err := init(in, scope); err != nil {
				return control{}, err
			}
		}
		ok, err := cond(in, scope)
		if err != nil {
			return control{}, err
		}
		if ok {
			return body(in, scope)
		}
		if els != nil {
			return els(in, scope)
		}
		return control{}, nil
	}
}

// block compiles evalStmt's *ast.BlockStmt case, with one difference: the
// walker opens a scope for every block, and a block whose statements
// declare nothing into it runs in its parent's scope here instead.
//
// Why that is invisible. A scope is observable only through what is
// declared IN it. A name the block itself declares is the only binding it
// could ever hold. The statements that open their own scopes (if with an
// init, for, range, switch, a nested block) declare into those. A closure
// made in the block captures the block's scope, which with nothing in it
// resolves every name exactly as its parent does. So a block that cannot
// declare is a scope that stays empty, and an empty scope in the chain
// changes no lookup.
//
// The saving is an allocation per execution. A loop body like
// `{ s = s + i }` ran one NewEnv per iteration (the "floor" allocation
// TestLoopAllocationShape pinned) for a scope nothing ever went into.
// A function body that declares nothing saves it too.
//
// declaresHere is the test, and it errs toward keeping the scope: a
// statement kind it does not know is assumed to declare.
func (c *compiler) block(b *ast.BlockStmt) execFn {
	stmts := make([]execFn, len(b.List))
	own := false
	for i, st := range b.List {
		stmts[i] = c.stmt(st)
		own = own || declaresHere(st)
	}
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		scope := env
		if own {
			scope = NewEnv(env)
		}
		for _, s := range stmts {
			ctl, err := s(in, scope)
			if err != nil || ctl.kind != ctlNone {
				return ctl, err
			}
		}
		return control{}, nil
	}
}

// declaresHere reports whether st can bind a name in the scope it runs
// in, as opposed to one it opens for itself.
//
// Only `:=` and a declaration (var, const, type) do. Everything that
// opens a scope binds into that one (an if's init, a for clause, a range
// clause, a switch's init and its case bodies, a type switch's symbol,
// and a block). A shell statement reaches the Go scopes only to read
// {expr} fragments, which are expressions, and `source` declares into
// the globals.
func declaresHere(st ast.Stmt) bool {
	switch n := st.(type) {
	case *ast.AssignStmt:
		return n.Tok == token.DEFINE
	case *ast.LabeledStmt:
		return declaresHere(n.Stmt)
	case *ast.ExprStmt, *ast.IncDecStmt, *ast.IfStmt, *ast.ForStmt,
		*ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt, *ast.BlockStmt,
		*ast.ReturnStmt, *ast.BranchStmt, *ast.EmptyStmt, *ast.DeferStmt:
		return false
	}
	return true // *ast.DeclStmt, and any kind not listed: keep the scope
}

// forLoop compiles evalFor, the loop's core, with no statement prologue
// (see loopCode, withStart). It is evalFor line for line. The comments
// there explain the Go 1.22 per-iteration clause variable, the post
// statement at the top of the iteration, the stamp saved around the post,
// and the break/continue/return handling. They are not repeated here.
//
// One thing is moved, not changed. evalFor asks loopCaptures, an
// ast.Inspect over the whole loop, every time the loop STARTS, which for
// an inner loop means once per outer iteration. Most of that question is
// syntax (is there a func literal, is there an `&`) and is answered here
// once. The part that is not, whether a call is a pointer method on a
// clause variable, depends on the variable's value, so the calls that
// could be one are collected now and asked about at each start, as
// evalFor asks.
func (c *compiler) forLoop(n *ast.ForStmt) execFn {
	var init, post execFn
	var cond condFn
	if n.Init != nil {
		init = c.stmt(n.Init)
	}
	if n.Post != nil {
		post = c.stmt(n.Post)
	}
	if n.Cond != nil {
		cond = c.cond(n.Cond)
	}
	body := c.block(n.Body)
	capturesAlways, methodCalls := captureScan(n)
	clause := clauseVars(n)

	return func(in *Interp, env *Env) (control, error) {
		label := in.takeLabel()

		scope := env
		if init != nil {
			scope = NewEnv(env)
			if _, err := init(in, scope); err != nil {
				return control{}, err
			}
		}
		var vars []string
		if init != nil && (capturesAlways || in.ptrMethodOnAny(methodCalls, scope)) {
			vars = clause
		}

		first := true
		for i := 0; ; i++ {
			if in.loopLimit > 0 && i >= in.loopLimit {
				return control{}, in.errAt(n, fmt.Sprintf("loop iteration limit exceeded (%d)", in.loopLimit))
			}
			if in.sh.Interrupted() && in.sh.TakeInterrupt() {
				return control{}, shellexec.ErrInterrupted
			}

			iter := scope
			if len(vars) > 0 {
				iter = NewEnv(env)
				for _, name := range vars {
					if i := scope.find(name); i >= 0 {
						b := &scope.vars[i]
						iter.DefineTyped(name, copyOnStore(b.val), b.typ)
					}
				}
			}

			if !first && post != nil {
				stamp := in.sh.GoStmtSeq
				_, err := post(in, iter)
				in.sh.GoStmtSeq = stamp
				if err != nil {
					return control{}, err
				}
			}
			first = false

			if cond != nil {
				ok, err := cond(in, iter)
				if err != nil {
					return control{}, err
				}
				if !ok {
					break
				}
			}
			ctl, err := body(in, iter)
			if err != nil {
				return control{}, err
			}
			if ctl.kind == ctlBreak {
				if ctl.passes(label) {
					return ctl, nil
				}
				break
			}
			if ctl.kind == ctlReturn {
				return ctl, nil
			}
			if ctl.kind == ctlContinue && ctl.passes(label) {
				return ctl, nil
			}

			for _, name := range vars {
				v, _ := iter.Get(name)
				scope.Set(name, v)
			}
		}
		return control{}, nil
	}
}

// captureScan splits loopCaptures into its static and dynamic halves.
// always is true when the loop holds a func literal or an `&`, which
// capture whatever the clause variables hold. Otherwise calls are the
// method-shaped calls (`x.M(...)`) that ptrMethodOnClause must judge
// against the clause scope at each start. loopCaptures is an OR over the
// same nodes, and ptrMethodOnClause only reads, so the split answers as
// loopCaptures does.
func captureScan(n *ast.ForStmt) (always bool, calls []*ast.CallExpr) {
	ast.Inspect(n, func(node ast.Node) bool {
		if always {
			return false
		}
		if _, ok := node.(*ast.FuncLit); ok || isAddrOf(node) {
			always = true
			return false
		}
		if call, ok := node.(*ast.CallExpr); ok {
			if _, ok := call.Fun.(*ast.SelectorExpr); ok {
				calls = append(calls, call)
			}
		}
		return true
	})
	if always {
		calls = nil
	}
	return always, calls
}

// ptrMethodOnAny is the dynamic half of loopCaptures (see captureScan).
func (in *Interp) ptrMethodOnAny(calls []*ast.CallExpr, clause *Env) bool {
	for _, call := range calls {
		if in.ptrMethodOnClause(call, clause) {
			return true
		}
	}
	return false
}

// rangeLoop compiles evalRange, the loop's core: evalRange line for line,
// with a compiled body and range expression. The scope per iteration,
// and why, is explained there.
func (c *compiler) rangeLoop(n *ast.RangeStmt) execFn {
	x := c.expr(n.X)
	body := c.block(n.Body)
	declares := rangeVarsDeclare(n)
	return func(in *Interp, env *Env) (control, error) {
		label := in.takeLabel()
		xv, err := x(in, env)
		if err != nil {
			return control{}, err
		}
		var ret control
		iterate := func(k, v Value) (bool, error) {
			scope := env
			if declares {
				scope = NewEnv(env)
			}
			if err := in.bindRangeVar(scope, n.Key, n.Tok, k); err != nil {
				return false, err
			}
			if err := in.bindRangeVar(scope, n.Value, n.Tok, v); err != nil {
				return false, err
			}
			ctl, err := body(in, scope)
			if err != nil {
				return false, err
			}
			switch ctl.kind {
			case ctlBreak:
				if ctl.passes(label) {
					ret = ctl
				}
				return false, nil
			case ctlContinue:
				if ctl.passes(label) {
					ret = ctl
					return false, nil
				}
			case ctlReturn:
				ret = ctl
				return false, nil
			}
			return true, nil
		}
		if err := in.rangeOver(n, xv, iterate); err != nil {
			return control{}, err
		}
		return ret, nil
	}
}

// returnStmt compiles evalStmt's *ast.ReturnStmt case: one result keeps
// all of its values (`return g()` passes g's results on), several are
// one value each. in.lastReturn is recorded after the results, as there.
func (c *compiler) returnStmt(n *ast.ReturnStmt) execFn {
	switch len(n.Results) {
	case 0:
		return func(in *Interp, _ *Env) (control, error) {
			if err := stmtStart(in); err != nil {
				return control{}, err
			}
			in.lastReturn = n
			return control{kind: ctlReturn}, nil
		}
	case 1:
		// A call or a type assertion may yield several values, and the
		// return passes them all on: multi, as the walker's evalExpr.
		switch ast.Unparen(n.Results[0]).(type) {
		case *ast.CallExpr, *ast.TypeAssertExpr:
			m := c.multi(n.Results[0])
			return func(in *Interp, env *Env) (control, error) {
				if err := stmtStart(in); err != nil {
					return control{}, err
				}
				vals, err := m(in, env)
				if err != nil {
					return control{}, err
				}
				in.lastReturn = n
				return control{kind: ctlReturn, vals: vals}, nil
			}
		}
		// Any other expression is exactly one value, the case multi
		// would wrap in a fresh []Value{v}. That slice was one of the four
		// allocations of every script function call, so the value goes
		// into the call's return slot instead (Interp.retBuf), when it has
		// one, which a `func(...) T` called from compiled code does.
		//
		// The slot is TAKEN: read, then cleared, so that it is written
		// once and the slice returned over it belongs to whoever receives
		// it. That is what makes it safe for callers to hold a returned
		// slice, as they may (evalArgsFor). The slot is part of this call's
		// own scope allocation, nothing else refers to it, and no later
		// return can find it. The take comes after x has run, because the
		// calls x makes each set and restore the slot around their bodies.
		x := c.expr(n.Results[0])
		return func(in *Interp, env *Env) (control, error) {
			if err := stmtStart(in); err != nil {
				return control{}, err
			}
			v, err := x(in, env)
			if err != nil {
				return control{}, err
			}
			in.lastReturn = n
			if b := in.retBuf; b != nil {
				in.retBuf = nil
				b[0] = v
				return control{kind: ctlReturn, vals: b[:]}, nil
			}
			return control{kind: ctlReturn, vals: []Value{v}}, nil
		}
	}
	results := make([]evalFn, len(n.Results))
	for i, r := range n.Results {
		results[i] = c.expr(r)
	}
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		vals := make([]Value, len(results))
		for i, r := range results {
			v, err := r(in, env)
			if err != nil {
				return control{}, err
			}
			vals[i] = v
		}
		in.lastReturn = n
		return control{kind: ctlReturn, vals: vals}, nil
	}
}

// branch compiles break and continue, whose control value is fixed by the
// node. fallthrough out of place and goto are the walker's errors.
func (c *compiler) branch(n *ast.BranchStmt) execFn {
	label := ""
	if n.Label != nil {
		label = n.Label.Name
	}
	var ctl control
	switch n.Tok {
	case token.BREAK:
		ctl = control{kind: ctlBreak, label: label}
	case token.CONTINUE:
		ctl = control{kind: ctlContinue, label: label}
	default:
		return func(in *Interp, env *Env) (control, error) { return in.evalStmt(env, n) }
	}
	return func(in *Interp, _ *Env) (control, error) {
		return ctl, stmtStart(in)
	}
}

// labeled compiles evalStmt's *ast.LabeledStmt case: the label rides to
// the statement it names in in.label (see takeLabel). A label on anything
// but a loop or a switch is the walker's error.
func (c *compiler) labeled(n *ast.LabeledStmt) execFn {
	switch n.Stmt.(type) {
	case *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt:
	default:
		return func(in *Interp, env *Env) (control, error) { return in.evalStmt(env, n) }
	}
	inner := c.stmt(n.Stmt)
	name := n.Label.Name
	return func(in *Interp, env *Env) (control, error) {
		if err := stmtStart(in); err != nil {
			return control{}, err
		}
		in.label = name
		return inner(in, env)
	}
}
