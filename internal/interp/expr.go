package interp

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"github.com/rohanthewiz/grsh/internal/stdlibreg"
	"go/ast"
	"go/token"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// evalExpr evaluates an expression to its values (calls and __capture are
// natively multi-valued).
//
// Only three kinds of expression can yield more than one value -- a call,
// a type assertion in comma-ok position, and a parenthesised one of those
// -- and only those are evaluated here. Everything else has exactly one
// value and is evaluated by eval1, which returns it directly; this
// function merely wraps that value for the callers that want the slice
// form. The split exists for allocation: see eval1.
func (in *Interp) evalExpr(env *Env, e ast.Expr) ([]Value, error) {
	switch n := e.(type) {
	case *ast.ParenExpr:
		return in.evalExpr(env, n.X) // (f()) is as multi-valued as f()

	case *ast.CallExpr:
		return in.evalCall(env, n)

	case *ast.TypeAssertExpr:
		if n.Type == nil {
			// x.(type) is only legal as a type switch's guard, which
			// evalTypeSwitch takes apart without evaluating it here.
			return nil, in.errAt(n, "use of .(type) outside a type switch")
		}
		v, err := in.eval1(env, n.X)
		if err != nil {
			return nil, err
		}
		d, err := in.typeOf(env, n.Type)
		if err != nil {
			return nil, err
		}
		if holdsType(v, d) {
			return []Value{v, true}, nil
		}
		return []Value{d.Zero(), false}, nil

	default:
		// Every remaining kind is single-valued (or unsupported, which
		// eval1 reports).
		v, err := in.eval1(env, e)
		if err != nil {
			return nil, err
		}
		return []Value{v}, nil
	}
}

// holdsType is the test both x.(T) and a type switch's `case T:` apply:
// does the dynamic value v hold type d?
func holdsType(v Value, d TypeDesc) bool {
	// Every script struct erases to the same *StructVal, so AssignableTo
	// would answer yes for x.(P) whatever struct x actually holds.
	// Compare the declared type itself instead.
	if d.IsStruct() {
		sv, ok := v.(*StructVal)
		return ok && sv != nil && sv.Type == d.ST
	}
	// Every pointer is a *Pointer, so the target decides. A nil one
	// carries no target, and is taken to be whichever pointer type was
	// asked about.
	if d.RT == pointerType {
		p, ok := v.(*Pointer)
		return ok && (d.el == nil || p.pointsTo(*d.el))
	}
	// A container answers on its TYPE alone, at both leaves: its element
	// type and its key type are each minted per struct, so []P and []Q —
	// and map[P]int and map[Q]int — are genuinely different reflect.Types.
	// This used to need a walk over the values to decide the key leaf,
	// which could not answer for an EMPTY map; the type answers for one
	// now.
	return v != nil && reflect.TypeOf(v).AssignableTo(d.RT)
}

// singleValued reports whether e is a kind of expression that always
// yields exactly one value, whatever it evaluates to -- i.e. everything
// except a call, a type assertion, and a parenthesised expression (which
// may wrap either). Callers use it to decide whether the multi-value
// assignment rules can possibly apply.
func singleValued(e ast.Expr) bool {
	switch e.(type) {
	case *ast.Ident, *ast.BasicLit, *ast.BinaryExpr, *ast.UnaryExpr,
		*ast.SelectorExpr, *ast.IndexExpr, *ast.SliceExpr,
		*ast.CompositeLit, *ast.FuncLit, *ast.StarExpr:
		return true
	}
	return false
}

// eval1 evaluates to exactly one value (extra values, e.g. the error from
// $(...), are dropped in single-value contexts).
//
// This is the evaluator's hot path, and it is written to return the value
// DIRECTLY rather than through evalExpr's []Value. That used to be the
// other way round -- eval1 called evalExpr and unwrapped -- which meant
// every identifier read, every literal and every operator allocated a
// one-element slice just to carry its result one frame up:
//
//	sum = sum + i     Ident, Ident, BinaryExpr  -> 3 slices
//	i < n             Ident, Ident, BinaryExpr  -> 3 slices
//	i++               Ident                     -> 1 slice
//
// Seven of the ten allocations a plain counting loop made per iteration
// were those slices, and a quarter of its time was the garbage collector
// clearing them away. The kinds below cannot be multi-valued, so nothing
// is lost by answering them here; the multi-valued kinds fall through to
// evalExpr exactly as before.
func (in *Interp) eval1(env *Env, e ast.Expr) (Value, error) {
	switch n := e.(type) {
	case *ast.Ident:
		if v, ok := env.Get(n.Name); ok {
			return v, nil
		}
		switch n.Name {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "nil":
			return nil, nil
		}
		return nil, in.errAt(n, "undefined: "+n.Name)

	case *ast.BasicLit:
		return in.literal(n)

	case *ast.ParenExpr:
		// In a single-value context the parentheses are transparent, and
		// recursing keeps `(a + b)` on this path instead of sending it
		// through evalExpr for the sake of a wrapper node.
		return in.eval1(env, n.X)

	case *ast.BinaryExpr:
		return in.evalBinary(env, n)

	case *ast.UnaryExpr:
		// &x is about x's LOCATION, not its value, so it is resolved
		// before x would be evaluated (pointer.go).
		if n.Op == token.AND {
			return in.addressOf(env, n)
		}
		v, err := in.eval1(env, n.X)
		if err != nil {
			return nil, err
		}
		return in.unaryOp(n, n.Op, v)

	case *ast.StarExpr:
		return in.evalDeref(env, n)

	case *ast.SelectorExpr:
		return in.evalSelector(env, n)

	case *ast.IndexExpr:
		return in.evalIndex(env, n)

	case *ast.SliceExpr:
		return in.evalSlice(env, n)

	case *ast.CompositeLit:
		return in.evalComposite(env, n)

	case *ast.FuncLit:
		return &Closure{Fn: n, Env: env, code: in.funcCodeFor(n)}, nil

	case *ast.CallExpr, *ast.TypeAssertExpr:
		// Multi-valued kinds: evaluated below, first value kept.

	default:
		return nil, in.errAt(e, fmt.Sprintf("%T expression is not supported yet", e))
	}

	vals, err := in.evalExpr(env, e)
	if err != nil {
		return nil, err
	}
	if len(vals) == 0 {
		return nil, in.errAt(e, "expression has no value")
	}
	// A failed single-value type assertion is an error (Go panics here).
	if ta, ok := e.(*ast.TypeAssertExpr); ok && len(vals) == 2 {
		if okv, isBool := vals[1].(bool); isBool && !okv {
			return nil, in.errAt(ta, "type assertion failed")
		}
	}
	// A call with more results than the one wanted here: its first value
	// when it is (T, error) and the error is nil, an abort when it is not,
	// and a refusal for any other shape (multivalue.go). This used to
	// keep vals[0] whatever followed it, error included.
	if len(vals) > 1 {
		if c, ok := e.(*ast.CallExpr); ok {
			return in.singleOf(c, vals, in.lastSig)
		}
	}
	return vals[0], nil
}

func (in *Interp) evalBool(env *Env, e ast.Expr) (bool, error) {
	v, err := in.eval1(env, e)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, in.errAt(e, fmt.Sprintf("condition must be bool, got %s", valTypeName(v)))
	}
	return b, nil
}

// litCacheMax bounds a unit's literal cache. A hand-written unit has a
// few dozen literals and never comes near it; the bound is for {expr}
// fragments, which are re-parsed into fresh nodes whenever the fragment
// cache is cleared (see exprCacheMax) and would otherwise leave their old
// nodes pinned here for the life of the unit. Like that cache it is
// cleared wholesale: the steady state is small and a hit rate near 1.
const litCacheMax = 4096

// literal returns a literal's value, parsing its text at most once per
// unit.
//
// basicLit converts the SOURCE TEXT of a literal -- strconv.ParseInt for
// `10`, strconv.Unquote for `"hello"` -- and it used to run on every
// evaluation, so a literal inside a loop was re-parsed each time round,
// and a string literal allocated a fresh copy of itself each time as
// well. The value of a literal never changes, and the values are
// immutable scalars, so one parse can be shared by every evaluation.
//
// The cache lives on the source (the unit the node was parsed from)
// rather than on the interpreter. Keyed by node pointer, an
// interpreter-wide map would pin the AST of every input a long REPL
// session had ever evaluated; on the source it is collected with the
// unit, which lives exactly as long as some closure still needs its
// nodes.
func (in *Interp) literal(n *ast.BasicLit) (Value, error) {
	src := in.src
	if src == nil {
		return in.basicLit(n) // no unit to cache on (a bare test harness)
	}
	if v, ok := src.lits[n]; ok {
		return v, nil
	}
	v, err := in.basicLit(n)
	if err != nil {
		return nil, err
	}
	if src.lits == nil {
		src.lits = make(map[*ast.BasicLit]Value, 8)
	} else if len(src.lits) >= litCacheMax {
		clear(src.lits)
	}
	src.lits[n] = v
	return v, nil
}

func (in *Interp) basicLit(n *ast.BasicLit) (Value, error) {
	v, err := litValue(n)
	switch {
	case err == nil:
		return v, nil
	case err == errUnsupportedLit:
		return nil, in.errAt(n, "unsupported literal "+n.Value)
	}
	return nil, in.wrapAt(n, err)
}

// errUnsupportedLit is litValue's answer for a literal kind grsh has no
// value for (an imaginary number); basicLit turns it into its message.
var errUnsupportedLit = errors.New("unsupported literal")

// litValue is a literal's value with its error left unpositioned.
//
// It is basicLit without the Interp, so the compiler (compile.go) can
// fold a literal to a constant while it builds the closure tree, when no
// unit may be entered yet to place an error against. A literal that
// fails here is not folded: the compiled code calls Interp.literal at run
// time instead, which reports it exactly as the walker always has.
func litValue(n *ast.BasicLit) (Value, error) {
	switch n.Kind {
	case token.INT:
		i, err := strconv.ParseInt(n.Value, 0, 64)
		if err != nil {
			return nil, err
		}
		return int(i), nil
	case token.FLOAT:
		f, err := strconv.ParseFloat(n.Value, 64)
		if err != nil {
			return nil, err
		}
		return f, nil
	case token.STRING:
		s, err := strconv.Unquote(n.Value)
		if err != nil {
			return nil, err
		}
		return s, nil
	case token.CHAR:
		s, err := strconv.Unquote(n.Value)
		if err != nil {
			return nil, err
		}
		return []rune(s)[0], nil
	}
	return nil, errUnsupportedLit
}

// evalBinary evaluates a binary expression to its one value. (It returned
// a one-element slice until eval1 stopped going through evalExpr; a
// binary expression has never had more than one.)
func (in *Interp) evalBinary(env *Env, n *ast.BinaryExpr) (Value, error) {
	// Short-circuit logic.
	if n.Op == token.LAND || n.Op == token.LOR {
		l, err := in.evalBool(env, n.X)
		if err != nil {
			return nil, err
		}
		if (n.Op == token.LAND && !l) || (n.Op == token.LOR && l) {
			return l, nil
		}
		r, err := in.evalBool(env, n.Y)
		if err != nil {
			return nil, err
		}
		return r, nil
	}
	x, err := in.eval1(env, n.X)
	if err != nil {
		return nil, err
	}
	y, err := in.eval1(env, n.Y)
	if err != nil {
		return nil, err
	}
	return in.binaryOp(n, n.Op, x, y)
}

func (in *Interp) unaryOp(n ast.Node, op token.Token, v Value) (Value, error) {
	switch op {
	case token.NOT:
		b, ok := v.(bool)
		if !ok {
			return nil, in.errAt(n, fmt.Sprintf("operator ! requires bool, got %s", valTypeName(v)))
		}
		return !b, nil
	case token.SUB:
		if i, ok := toI64(v); ok {
			return int(-i), nil
		}
		if f, ok := toF64(v); ok {
			return -f, nil
		}
		// A named numeric (`-d` on a time.Duration) negates in its own
		// type; see namedNumericOp for why these need reflection.
		if rv := reflect.ValueOf(v); v != nil && rv.Type().PkgPath() != "" {
			switch classOf(rv.Kind()) {
			case intClass:
				return reflect.ValueOf(-reflectI64(rv)).Convert(rv.Type()).Interface(), nil
			case floatClass:
				return reflect.ValueOf(-rv.Float()).Convert(rv.Type()).Interface(), nil
			}
		}
		return nil, in.errAt(n, fmt.Sprintf("operator - requires a number, got %s", valTypeName(v)))
	case token.ADD:
		return v, nil
	case token.XOR:
		// Bitwise complement: ^x on integers.
		if i, ok := toI64(v); ok {
			return int(^i), nil
		}
		return nil, in.errAt(n, fmt.Sprintf("operator ^ requires an integer, got %s", valTypeName(v)))
	}
	return nil, in.errAt(n, "unary operator "+op.String()+" is not supported")
}

// binaryOp implements arithmetic, comparison and string ops over native
// values. ints stay int; any float operand promotes to float64.
func (in *Interp) binaryOp(n ast.Node, op token.Token, x, y Value) (Value, error) {
	// String ops.
	xs, xok := x.(string)
	ys, yok := y.(string)
	if xok && yok {
		switch op {
		case token.ADD:
			return xs + ys, nil
		case token.EQL:
			return xs == ys, nil
		case token.NEQ:
			return xs != ys, nil
		case token.LSS:
			return xs < ys, nil
		case token.LEQ:
			return xs <= ys, nil
		case token.GTR:
			return xs > ys, nil
		case token.GEQ:
			return xs >= ys, nil
		}
		return nil, in.errAt(n, "operator "+op.String()+" is not defined on strings")
	}

	// Bool equality.
	if xb, ok := x.(bool); ok {
		if yb, ok := y.(bool); ok {
			switch op {
			case token.EQL:
				return xb == yb, nil
			case token.NEQ:
				return xb != yb, nil
			}
		}
	}

	// Numeric ops: pure-int stays int; otherwise promote to float64.
	xi, xIsInt := toI64(x)
	yi, yIsInt := toI64(y)
	if xIsInt && yIsInt {
		return intOp(in, n, op, xi, yi)
	}
	xf, xIsNum := toF64(x)
	yf, yIsNum := toF64(y)
	if xIsNum && yIsNum {
		return floatOp(in, n, op, xf, yf)
	}

	// Named numeric types (time.Duration, time.Month, os.FileMode, ...).
	// Placed after the builtin-kind paths above so those never pay for the
	// reflection, and before the fallback equality below, which would
	// otherwise answer `d == 0` with false for comparing a Duration to an
	// int by dynamic type.
	if v, handled, err := in.namedNumericOp(n, op, x, y); handled {
		return v, err
	}

	// Script structs compare FIELD-WISE, so they have to be intercepted
	// before the fallback below -- a *StructVal is a pointer, and the
	// fallback's `x == y` would compare two identities and call every
	// separately-built pair of equal structs unequal.
	//
	// Ordering: this sits last among the typed cases because a struct is
	// none of the kinds above, so no hot path pays for the two assertions.
	// Non-equality operators fall THROUGH to the message at the bottom;
	// there is no ordering on structs, in Go or here.
	_, xIsStruct := x.(*StructVal)
	_, yIsStruct := y.(*StructVal)
	// Two pointers are equal when they name the same location, which two
	// *Pointers built by separate `&xs[i]`s do without being one object.
	// An array of structs compares its elements as structs, not as the
	// pointers its storage holds them by.
	_, xIsPtr := x.(*Pointer)
	_, yIsPtr := y.(*Pointer)
	if xIsPtr || yIsPtr || (valueHoldsStructArray(x) && valueHoldsStructArray(y)) {
		xIsStruct = true
	}
	if (xIsStruct || yIsStruct) && (op == token.EQL || op == token.NEQ) {
		eq, err := in.valuesEqual(n, x, y)
		if err != nil {
			return nil, err
		}
		return eq == (op == token.EQL), nil
	}

	// Fallback equality for everything else (nil, errors, slices...).
	switch op {
	case token.EQL:
		return safeEqual(x, y), nil
	case token.NEQ:
		return !safeEqual(x, y), nil
	}
	// %T would print grsh's own *interp.StructVal here, at the one place
	// the message is meant to describe the script's own values.
	return nil, in.errAt(n, fmt.Sprintf("operator %s is not defined on %s and %s",
		op, valTypeName(x), valTypeName(y)))
}

// numClass sorts a reflect.Kind into the two arithmetic families grsh
// computes in. Unsigned kinds ride in the integer family, as they do in
// toI64 -- the interpreter's integers are int64 throughout.
type numClass uint8

const (
	notNumeric numClass = iota
	intClass
	floatClass
)

func classOf(k reflect.Kind) numClass {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return intClass
	case reflect.Float32, reflect.Float64:
		return floatClass
	}
	return notNumeric
}

// namedNumericOp implements arithmetic, comparison and bit operations when
// at least one operand is a NAMED numeric type -- one declared in a
// package, like time.Duration -- which the type switches in toI64/toF64
// cannot see (a Duration is not an int64 to a type switch, only to
// reflection). Before this, every one of these failed with "operator * is
// not defined on int and time.Duration":
//
//	time.Sleep(2 * time.Second)
//	time.Second / 100
//	time.Since(start) < time.Second
//	d == 0
//
// handled is false when neither operand is such a type; the caller's
// ordinary paths and its fallback equality then apply untouched.
//
// The result type follows Go where Go has an answer, and is deliberately
// more permissive where grsh cannot tell what Go would need to know:
//
//	Duration op Duration   -> Duration   (Go: same)
//	Duration op 2          -> Duration   (Go: same, 2 is an untyped const)
//	Duration op n  (n int) -> Duration   (Go: compile error)
//	1.5 * Duration         -> Duration   (Go: error, 1.5 truncates)
//	Duration op Month      -> error      (Go: same -- mismatched types)
//
// grsh has no untyped constants: by the time a literal reaches here it is
// a plain int or float64, indistinguishable from a variable holding one.
// Rejecting `d * n` to match Go would therefore also reject `d * 2`, so
// the builtin operand adopts the named operand's type in both cases. A
// float against an integer-kinded named type is computed in float64 and
// then converted, which is what makes `1.5 * time.Second` a second and a
// half rather than an error or a silently truncated one second.
//
// Comparisons return bool; everything else is converted back to the named
// type so the value keeps its methods (`(2 * time.Second).String()`) and
// still satisfies a parameter of that type at the reflect boundary.
func (in *Interp) namedNumericOp(n ast.Node, op token.Token, x, y Value) (Value, bool, error) {
	if x == nil || y == nil {
		return nil, false, nil
	}
	xv, yv := reflect.ValueOf(x), reflect.ValueOf(y)
	xc, yc := classOf(xv.Kind()), classOf(yv.Kind())
	if xc == notNumeric || yc == notNumeric {
		return nil, false, nil
	}
	// PkgPath is empty for every predeclared type and set for every type
	// declared in a package, which is exactly the builtin/named split.
	xt, yt := xv.Type(), yv.Type()
	xNamed, yNamed := xt.PkgPath() != "", yt.PkgPath() != ""
	var rt reflect.Type
	switch {
	case xNamed && yNamed:
		if xt != yt {
			return nil, true, in.errAt(n, fmt.Sprintf("mismatched types %s and %s for operator %s", xt, yt, op))
		}
		rt = xt
	case xNamed:
		rt = xt
	case yNamed:
		rt = yt
	default:
		return nil, false, nil // two builtin kinds: not this function's business
	}

	// Compute in the wider family, then bring the answer home.
	var out Value
	var err error
	if xc == intClass && yc == intClass {
		out, err = intOp(in, n, op, reflectI64(xv), reflectI64(yv))
	} else {
		out, err = floatOp(in, n, op, reflectF64(xv), reflectF64(yv))
	}
	if err != nil {
		return nil, true, err
	}
	if _, isBool := out.(bool); isBool {
		return out, true, nil // a comparison's answer has no type to restore
	}
	return reflect.ValueOf(out).Convert(rt).Interface(), true, nil
}

// reflectI64 reads an integer-kinded value of any width or signedness.
func reflectI64(v reflect.Value) int64 {
	if v.CanInt() {
		return v.Int()
	}
	return int64(v.Uint())
}

// reflectF64 reads any numeric-kinded value as a float64.
func reflectF64(v reflect.Value) float64 {
	if v.CanFloat() {
		return v.Float()
	}
	return float64(reflectI64(v))
}

func intOp(in *Interp, n ast.Node, op token.Token, x, y int64) (Value, error) {
	switch op {
	case token.ADD:
		return int(x + y), nil
	case token.SUB:
		return int(x - y), nil
	case token.MUL:
		return int(x * y), nil
	case token.QUO:
		if y == 0 {
			return nil, in.errAt(n, "integer division by zero")
		}
		return int(x / y), nil
	case token.REM:
		if y == 0 {
			return nil, in.errAt(n, "integer modulo by zero")
		}
		return int(x % y), nil
	case token.EQL:
		return x == y, nil
	case token.NEQ:
		return x != y, nil
	case token.LSS:
		return x < y, nil
	case token.LEQ:
		return x <= y, nil
	case token.GTR:
		return x > y, nil
	case token.GEQ:
		return x >= y, nil
	case token.AND:
		return int(x & y), nil
	case token.OR:
		return int(x | y), nil
	case token.XOR:
		return int(x ^ y), nil
	case token.SHL:
		if y < 0 {
			return nil, in.errAt(n, "negative shift amount")
		}
		return int(x << uint(y)), nil
	case token.SHR:
		if y < 0 {
			return nil, in.errAt(n, "negative shift amount")
		}
		return int(x >> uint(y)), nil
	case token.AND_NOT:
		return int(x &^ y), nil
	}
	return nil, in.errAt(n, "operator "+op.String()+" is not supported on integers")
}

func floatOp(in *Interp, n ast.Node, op token.Token, x, y float64) (Value, error) {
	switch op {
	case token.ADD:
		return x + y, nil
	case token.SUB:
		return x - y, nil
	case token.MUL:
		return x * y, nil
	case token.QUO:
		return x / y, nil
	case token.EQL:
		return x == y, nil
	case token.NEQ:
		return x != y, nil
	case token.LSS:
		return x < y, nil
	case token.LEQ:
		return x <= y, nil
	case token.GTR:
		return x > y, nil
	case token.GEQ:
		return x >= y, nil
	}
	return nil, in.errAt(n, "operator "+op.String()+" is not supported on floats")
}

// valTypeName is %T for a script-facing message, with the struct erasure
// undone: `operator < is not defined on P and P`, not on two
// *interp.StructVal, at the one place whose whole job is describing the
// script's own values.
//
// The NAME is read off the instance, since reflect.TypeOf sees only the
// erased storage type and could never say which struct it is. A typed nil
// has no instance to read, and falls back to scriptTypeName's neutral
// word.
func valTypeName(v Value) string {
	if v == nil {
		return "<nil>"
	}
	if sv, ok := v.(*StructVal); ok && sv != nil {
		return sv.Type.Name
	}
	if _, ok := v.(*Closure); ok {
		return "func" // the carrier, *interp.Closure, is grsh's, not the script's
	}
	if p, ok := v.(*Pointer); ok && p != nil {
		return p.typeName()
	}
	if name, ok := pointerContainerName(v); ok {
		return name
	}
	return scriptTypeName(reflect.TypeOf(v))
}

// fmt's %T reports the script's own type names, as valTypeName spells
// them for error messages: P, []P, map[string][]P (N-007).
func init() { stdlibreg.TypeName = valTypeName }

// safeEqual is `==` for everything binaryOp's typed cases did not claim:
// nil, errors, slices, maps, and whatever a Go builtin handed back.
func safeEqual(x, y Value) bool {
	if x == nil || y == nil {
		// The `nil` literal arrives as an untyped Go nil, but a nil MAP,
		// SLICE, FUNC or CHAN does NOT: `var n map[string]int` stores
		// what reflect.Zero hands back, which is a non-nil interface
		// wrapping a nil header. Comparing the two interfaces alone
		// therefore answers false for `n == nil` -- so the other side is
		// unwrapped and asked whether it is nil directly.
		return isNilRef(x) && isNilRef(y)
	}
	defer func() { recover() }() //nolint: uncomparable types compare unequal
	return x == y
}

// errorInterface is `error` as a reflect.Type, for the one question
// isNilRef has to ask about a pointer.
var errorInterface = reflect.TypeOf((*error)(nil)).Elem()

// isNilRef reports whether v counts as nil against the `nil` literal:
// either an untyped nil, or one of the kinds whose nil the interpreter
// materializes as a non-nil interface wrapping a nil.
//
// A STRUCT is not among them and does not need to be: a *StructVal never
// reaches safeEqual through `==`, because binaryOp routes it to
// valuesEqual, which already answers true for a typed nil.
func isNilRef(v Value) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()

	case reflect.Pointer:
		// A nil pointer is nil, and scripts do get handed one:
		// `re, err := regexp.Compile("(")` leaves re a nil
		// *regexp.Regexp beside its error, and Go calls that nil.
		//
		// UNLESS the pointer's type implements error. Then this is the
		// value grsh's own error rule acts on -- assignRHS and the
		// statement-position abort both detect a failure with
		// `.(error)`, an assertion that SUCCEEDS on a typed nil and
		// treats it as live. Calling it nil here would split the script
		// from its own runtime over a single value: `if err != nil`
		// would step past an error that a one-value call would have
		// aborted the script on. Go's interface rule reaches the same
		// answer, from its own direction.
		//
		// The cut is exactly `.(error)`'s, not a judgement about which
		// pointers matter -- that is what keeps the two in agreement no
		// matter what a callee returns.
		return !rv.Type().Implements(errorInterface) && rv.IsNil()
	}
	return false
}

// toI64 accepts integer-kinded values (int, byte, rune, int64, ...).
func toI64(v Value) (int64, bool) {
	switch t := v.(type) {
	case int:
		return int64(t), true
	case int64:
		return t, true
	case int32:
		return int64(t), true
	case byte:
		return int64(t), true
	case int8, int16, uint, uint16, uint32, uint64:
		rv := reflect.ValueOf(v)
		if rv.CanInt() {
			return rv.Int(), true
		}
		return int64(rv.Uint()), true
	}
	return 0, false
}

func toF64(v Value) (float64, bool) {
	if i, ok := toI64(v); ok {
		return float64(i), true
	}
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	}
	return 0, false
}

// ---- assignment ----

func (in *Interp) assign(env *Env, as *ast.AssignStmt) error {
	// Compound assignment: x += y and friends.
	if op, ok := assignOp(as.Tok); ok {
		if len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return in.errAt(as, "compound assignment needs exactly one operand")
		}
		cur, err := in.eval1(env, as.Lhs[0])
		if err != nil {
			return err
		}
		rhs, err := in.eval1(env, as.Rhs[0])
		if err != nil {
			return err
		}
		nv, err := in.binaryOp(as, op, cur, rhs)
		if err != nil {
			return err
		}
		return in.setLValue(env, as.Lhs[0], nv)
	}

	// One target, one single-valued source: `x := y + 1`, `s = s + i`.
	// This is most assignments, and none of assignRHS's rules can apply to
	// it -- they concern calls, comma-ok and multi-value spreading -- so
	// it is answered here without building the []Value those rules need.
	if len(as.Lhs) == 1 && len(as.Rhs) == 1 && singleValued(as.Rhs[0]) {
		v, err := in.eval1(env, as.Rhs[0])
		if err != nil {
			return err
		}
		if as.Tok != token.DEFINE {
			return in.setLValue(env, as.Lhs[0], v)
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok {
			return in.errAt(as.Lhs[0], ":= target must be an identifier")
		}
		if id.Name != "_" {
			// see the general case below
			env.DefineTyped(id.Name, copyOnStore(v), in.inferredTypeIn(env, as.Rhs[0], v))
		}
		return nil
	}

	vals, err := in.assignRHS(env, len(as.Lhs), as.Rhs)
	if err != nil {
		return err
	}
	if len(vals) != len(as.Lhs) {
		return in.assignMismatch(len(as.Lhs), as.Rhs, len(vals))
	}
	for i, lhs := range as.Lhs {
		if as.Tok == token.DEFINE {
			id, ok := lhs.(*ast.Ident)
			if !ok {
				return in.errAt(lhs, ":= target must be an identifier")
			}
			if id.Name == "_" {
				continue
			}
			// A struct RHS is copied into the new binding: `b := a` must
			// give b a struct of its own (copyOnStore).
			//
			// Only a pairwise `a, b := x, y` can see the expression a value
			// came from; `v, err := f()` has one call for two names, and a
			// call's result is not self-typed anyway (see inferredType).
			var t *TypeDesc
			if len(as.Rhs) == len(as.Lhs) {
				t = in.inferredTypeIn(env, as.Rhs[i], vals[i])
			}
			env.DefineTyped(id.Name, copyOnStore(vals[i]), t)
			continue
		}
		if err := in.setLValue(env, lhs, vals[i]); err != nil {
			return err
		}
	}
	return nil
}

// assignRHS evaluates the right side rhs for nLhs targets, applying the
// multi-value rules:
//   - out := $(cmd)        → capture string only (status via status())
//   - out, err := $(cmd)   → both
//   - v := f()             → f's (T, error): non-nil error aborts
//   - v, err := f()        → caller handles the error
//
// It takes the target COUNT and the right side rather than the statement
// because a declaration answers to the same rules: `var n, err =
// strconv.Atoi(s)` is a ValueSpec, not an AssignStmt (declareValues). The
// rules never look at the targets themselves, only at how many there are.
func (in *Interp) assignRHS(env *Env, nLhs int, rhs []ast.Expr) ([]Value, error) {
	if len(rhs) != 1 {
		var vals []Value
		for _, r := range rhs {
			v, err := in.eval1(env, r)
			if err != nil {
				return nil, err
			}
			vals = append(vals, v)
		}
		return vals, nil
	}

	e := rhs[0]

	// Single-target type assertion: failure is an error, and the ok value
	// must not leak into the assignment. Unparen'd because evalExpr sees
	// through parentheses: `x := (v.(int))` used to reach the general
	// path below as two values and fail as a count mismatch.
	if _, isAssert := ast.Unparen(e).(*ast.TypeAssertExpr); isAssert && nLhs == 1 {
		v, err := in.eval1(env, e)
		if err != nil {
			return nil, err
		}
		return []Value{v}, nil
	}

	// Comma-ok on map lookup: v, ok := m[k]
	if idx, ok := e.(*ast.IndexExpr); ok && nLhs == 2 {
		container, err := in.eval1(env, idx.X)
		if err != nil {
			return nil, err
		}
		rv := reflect.ValueOf(container)
		if rv.Kind() == reflect.Map {
			key, err := in.eval1(env, idx.Index)
			if err != nil {
				return nil, err
			}
			k, cerr := keyFor(key, rv.Type().Key())
			if cerr != nil {
				return nil, in.wrapAt(idx, cerr)
			}
			kv, cerr := convertTo(k, rv.Type().Key())
			if cerr != nil {
				return nil, in.wrapAt(idx, cerr)
			}
			out := rv.MapIndex(kv)
			if out.IsValid() {
				return []Value{fromStore(out), true}, nil
			}
			return []Value{in.zeroInSlot(rv.Type().Elem()), false}, nil
		}
	}

	vals, err := in.evalExpr(env, e)
	if err != nil {
		return nil, err
	}
	return in.fitRHS(e, nLhs, vals)
}

// fitRHS applies the multi-value rules to vals, what the single source e
// yielded, for nLhs targets: assignRHS's second half, shared with the
// compiled assignment (compile.go), which evaluates e itself.
func (in *Interp) fitRHS(e ast.Expr, nLhs int, vals []Value) ([]Value, error) {
	if len(vals) == nLhs {
		return vals, nil
	}
	if len(vals) == nLhs+1 {
		if isCaptureCall(ast.Unparen(e)) {
			// $(...) in single-value context never aborts; check status().
			return vals[:len(vals)-1], nil
		}
		// One value too many is the error-return convention's shape only
		// when the call DECLARES its last result `error` (N-055). This
		// used to be read off the value -- an error or a nil -- and a nil
		// error and a nil *P arrive as the same untyped nil, so `x :=
		// pair()` for `func pair() (int, *P)` bound 7 and silently dropped
		// the pointer where Go refuses. g's signature says which it is;
		// see Interp.lastSig.
		//
		// Read straight after evaluating e: the next call to return
		// replaces it. Only a call can be here -- a type assertion, the
		// one other multi-valued kind, yields 2 values and is answered
		// above for one target -- and every call with 2+ results apart
		// from $(...) records its signature, so a fresh sig is always in
		// hand. There is deliberately no fall-back to judging the value:
		// that would let `x := g()` and `upper(g())` (singleOf, which
		// reads the same field) disagree about the same g.
		if in.lastSig.errLast() {
			last := vals[len(vals)-1]
			// A typed nil that implements error is a live error here, as
			// it is to the statement-position abort; see isNil.
			if lastErr, ok := last.(error); ok || last == nil {
				if ok && lastErr != nil {
					return nil, in.wrapAt(e, lastErr)
				}
				return vals[:len(vals)-1], nil
			}
		}
	}
	// Any other count is the caller's mismatch (assignMismatch).
	return vals, nil
}

// assignMismatch reports n values from rhs that do not fit nLhs targets,
// in Go's words, so the message a script gets is the one `go build` gives:
//
//	x := pair()        assignment mismatch: 1 variable but pair returns 2 values
//	a, b := 1, 2, 3    assignment mismatch: 2 variables but 3 values
//	x := none()        none() (no value) used as value
//
// Go names the callee without its parentheses in the first form, and the
// whole call in the third; both are kept. It is placed at the right side,
// as Go places it: the targets are not what is wrong.
func (in *Interp) assignMismatch(nLhs int, rhs []ast.Expr, n int) error {
	vars := countOf(nLhs, "variable")
	if len(rhs) == 1 {
		if c, ok := ast.Unparen(rhs[0]).(*ast.CallExpr); ok {
			if n == 0 {
				return in.errAt(c, callText(c)+" (no value) used as value")
			}
			return in.errAt(rhs[0], fmt.Sprintf("assignment mismatch: %s but %s returns %s",
				vars, calleeText(c), countOf(n, "value")))
		}
	}
	return in.errAt(rhs[0], fmt.Sprintf("assignment mismatch: %s but %s", vars, countOf(n, "value")))
}

// calleeText names a call's function for assignMismatch. The rewrites the
// source went through before parsing are spelled back as the script wrote
// them: `$(...)` reaches the AST as `__capture(...)`. A function literal
// is named as one -- exprText has no rendering for it, and Go's own,
// `func() (int, *P) {…}`, would need the type printer exprText avoids.
func calleeText(c *ast.CallExpr) string {
	if isCaptureCall(c) {
		return "$(...)"
	}
	if _, ok := c.Fun.(*ast.FuncLit); ok {
		return "func literal"
	}
	return exprText(c.Fun)
}

// countOf is "1 variable", "2 variables": Go's measure().
func countOf(n int, unit string) string {
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

func isCaptureCall(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	id, ok := call.Fun.(*ast.Ident)
	return ok && id.Name == "__capture"
}

func assignOp(tok token.Token) (token.Token, bool) {
	switch tok {
	case token.ADD_ASSIGN:
		return token.ADD, true
	case token.SUB_ASSIGN:
		return token.SUB, true
	case token.MUL_ASSIGN:
		return token.MUL, true
	case token.QUO_ASSIGN:
		return token.QUO, true
	case token.REM_ASSIGN:
		return token.REM, true
	case token.AND_ASSIGN:
		return token.AND, true
	case token.OR_ASSIGN:
		return token.OR, true
	case token.XOR_ASSIGN:
		return token.XOR, true
	case token.SHL_ASSIGN:
		return token.SHL, true
	case token.SHR_ASSIGN:
		return token.SHR, true
	case token.AND_NOT_ASSIGN:
		return token.AND_NOT, true
	}
	return tok, false
}

// setLValue writes v to an assignable target. Every target here is a
// storage location, so the value is copied on the way in for all of them
// -- a name, a container slot, a struct field, a pointer's target.
//
// The common targets keep their direct paths: a name, a slice or map
// element whose container is a name, and a field. Everything else -- an
// array element, *p, a container reached through another expression --
// goes through placeOf, which evaluates each sub-expression once and
// writes back through as many levels as the target needs (pointer.go).
func (in *Interp) setLValue(env *Env, lhs ast.Expr, v Value) error {
	v = copyOnStore(v)
	switch t := lhs.(type) {
	case *ast.Ident:
		if t.Name == "_" {
			return nil
		}
		found, err := env.Assign(t.Name, v)
		if !found {
			return in.errAt(t, "undefined: "+t.Name+" (use := to declare)")
		}
		if err != nil {
			return in.wrapAt(t, err, "var", t.Name)
		}
		return nil
	case *ast.IndexExpr:
		// xs[i] = v, s.Items[i] = v, grid[i][j] = v: when the container is
		// a slice or a map it is a reference, so writing into the value in
		// hand IS the write and nothing needs to come back -- evaluate it
		// as before and be done. Only an array (or a pointer to one) needs
		// the write carried back through its place.
		//
		// That fallback re-reads t.X, which is only harmless when reading
		// it has no side effect: pureExpr. An impure container -- one with
		// a call in it, `rows[next()][0] = v` -- goes to placeOf directly,
		// which evaluates every part once.
		if pureExpr(t.X) {
			container, err := in.eval1(env, t.X)
			if err != nil {
				return err
			}
			if k := reflect.ValueOf(container).Kind(); k == reflect.Slice || k == reflect.Map {
				idx, err := in.eval1(env, t.Index)
				if err != nil {
					return err
				}
				return in.setIndexed(t, container, idx, v)
			}
		}
		return in.storeAtPlace(env, t, v)
	case *ast.SelectorExpr:
		// A chain that may lie inside a map entry's value -- `m[k].X`,
		// `m[k].In.X`, `m[k][0].X` -- is resolved as a place, so that Go's
		// refusal applies (place.inMap, N-052) instead of the write
		// landing in the map's own struct on a hit and in a dropped zero
		// on a miss. Everything else keeps the cheaper path below, and
		// fieldReceiver evaluates its receiver while deciding, so the
		// decision re-reads nothing. (Resolving `xs[i].X` as a place
		// instead cost ~30% on an element field write.)
		//
		// The receiver is evaluated, not resolved as a place: a field
		// write lands in the struct in hand, which IS its location's
		// struct (copyOnStore gives every location its own). That is
		// true even inside an array, whose box the array's location owns
		// alone for the same reason.
		recv, inMap, err := in.fieldReceiver(env, t.X)
		if err != nil {
			return err
		}
		if inMap {
			return in.storeAtPlace(env, t, v)
		}
		if p, ok := recv.(*Pointer); ok {
			if p == nil {
				return in.errAt(t, errNilDeref)
			}
			if recv, err = p.load(); err != nil {
				return in.wrapAt(t, err)
			}
		}
		if sv, ok := recv.(*StructVal); ok {
			return in.setStructField(t, sv, t.Sel.Name, v)
		}
		return in.errAt(lhs, fmt.Sprintf("cannot assign to field of %s", valTypeName(recv)))
	case *ast.StarExpr, *ast.ParenExpr:
		return in.storeAtPlace(env, t, v)
	default:
		return in.errAt(lhs, fmt.Sprintf("cannot assign to %T yet", lhs))
	}
}

// mayLieInMap reports whether the value x names could lie inside a map
// entry's value, where Go gives it no address. It is a FILTER in front of
// placeOf, which decides exactly (a pointer anywhere in the chain clears
// it): a no here must be certain, a yes only means "resolve the place".
//
// Only a chain whose selections start at an index expression `c[i]` can.
// Then it depends on c: a map -- yes; a slice -- no, a slice element is
// addressable wherever the slice came from; an array -- only if the array
// itself could be in a map, asked the same way of c. A c that cannot be
// re-read harmlessly (a call in it) answers yes, leaving it to the place,
// which evaluates every part once.
//
// The common no -- `xs[i].X = v`, `items[i].Bump()` -- costs one extra
// read of xs, normally a name lookup.
func (in *Interp) mayLieInMap(env *Env, x ast.Expr) bool {
	ix, ok := selectorRoot(x).(*ast.IndexExpr)
	if !ok {
		return false
	}
	if !pureExpr(ix.X) {
		return true
	}
	c, err := in.eval1(env, ix.X)
	if err != nil {
		// The real evaluation will raise it, positioned; the place path
		// is the one that evaluates the chain once.
		return true
	}
	switch reflect.ValueOf(c).Kind() {
	case reflect.Map:
		return true
	case reflect.Array:
		return in.mayLieInMap(env, ix.X)
	}
	return false
}

// fieldReceiver evaluates x, the receiver of a field store `x.F = v`, and
// reports instead -- leaving recv nil -- when x may lie inside a map entry's
// value, for the caller to resolve as a place. It is mayLieInMap's test
// with the evaluation folded in: when the answer is no, the container it
// had to read to decide is the one x is built from, so x is finished from
// it (index, then each selection above) rather than evaluated again.
// That is eval1's own order -- container, index, indexValue, then each
// selector's evalSelectorOn -- so the value and any error are the ones
// eval1(x) gives.
func (in *Interp) fieldReceiver(env *Env, x ast.Expr) (recv Value, inMap bool, err error) {
	ix, ok := selectorRoot(x).(*ast.IndexExpr)
	if !ok {
		recv, err = in.eval1(env, x)
		return recv, false, err
	}
	if !pureExpr(ix.X) {
		return nil, true, nil
	}
	c, err := in.eval1(env, ix.X)
	if err != nil {
		return nil, false, err
	}
	switch reflect.ValueOf(c).Kind() {
	case reflect.Map:
		return nil, true, nil
	case reflect.Array:
		if in.mayLieInMap(env, ix.X) {
			return nil, true, nil
		}
	}
	idx, err := in.eval1(env, ix.Index)
	if err != nil {
		return nil, false, err
	}
	root, err := in.indexValue(ix, c, idx)
	if err != nil {
		return nil, false, err
	}
	recv, err = in.selectFrom(x, root)
	return recv, false, err
}

// selectFrom finishes evaluating x given the value of its selector chain's
// root (selectorRoot(x)): each selection above the root, innermost first.
func (in *Interp) selectFrom(x ast.Expr, root Value) (Value, error) {
	switch t := x.(type) {
	case *ast.ParenExpr:
		return in.selectFrom(t.X, root)
	case *ast.SelectorExpr:
		base, err := in.selectFrom(t.X, root)
		if err != nil {
			return nil, err
		}
		return in.evalSelectorOn(t, base)
	}
	return root, nil
}

// selectorRoot is the expression a chain of field selections starts from:
// `s.In.X` → s, `m[k].In` → m[k], `(p).X` → p.
func selectorRoot(e ast.Expr) ast.Expr {
	for {
		switch t := e.(type) {
		case *ast.SelectorExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		default:
			return e
		}
	}
}

// storeAtPlace is setLValue for a target that needs resolving: v is
// already copied.
func (in *Interp) storeAtPlace(env *Env, lhs ast.Expr, v Value) error {
	pl, err := in.placeOf(env, lhs, false)
	if err != nil {
		return err
	}
	if err := pl.store(v); err != nil {
		return in.wrapAt(lhs, err)
	}
	return nil
}

func (in *Interp) setIndexed(n ast.Node, container, idx, v Value) error {
	rv := reflect.ValueOf(container)
	switch rv.Kind() {
	case reflect.Map:
		// SetMapIndex panics on a typed nil map (`var m map[string]int`);
		// surface Go's runtime message as a positioned error instead.
		if rv.IsNil() {
			return in.errAt(n, "assignment to entry in nil map (use make or a literal first)")
		}
		k, err := keyFor(idx, rv.Type().Key())
		if err != nil {
			return in.wrapAt(n, err)
		}
		kv, err := convertTo(k, rv.Type().Key())
		if err != nil {
			return in.wrapAt(n, err)
		}
		vv, err := convertTo(v, rv.Type().Elem())
		if err != nil {
			return in.wrapAt(n, err)
		}
		rv.SetMapIndex(kv, vv)
		return nil
	case reflect.Slice:
		i, ok := toI64(idx)
		if !ok {
			return in.errAt(n, "slice index must be an integer")
		}
		if i < 0 || int(i) >= rv.Len() {
			return in.errAt(n, fmt.Sprintf("index out of range [%d] with length %d", i, rv.Len()))
		}
		// A struct replacing the element adopts the array boxes a slice
		// aliases in the struct it replaces (array.go, storeIntoOwned).
		if ownedArrays.n.Load() != 0 {
			storeIntoOwned(fromStore(rv.Index(int(i))), v)
		}
		vv, err := convertTo(v, rv.Type().Elem())
		if err != nil {
			return in.wrapAt(n, err)
		}
		rv.Index(int(i)).Set(vv)
		return nil
	}
	return in.errAt(n, fmt.Sprintf("cannot index-assign into %s", valTypeName(container)))
}

// ---- indexing / slicing / selectors ----

func (in *Interp) evalIndex(env *Env, n *ast.IndexExpr) (Value, error) {
	container, err := in.eval1(env, n.X)
	if err != nil {
		return nil, err
	}
	idx, err := in.eval1(env, n.Index)
	if err != nil {
		return nil, err
	}
	return in.indexValue(n, container, idx)
}

// indexValue is container[idx] once both have been evaluated -- evalIndex's
// second half, shared with placeOf, which must not evaluate them twice.
func (in *Interp) indexValue(n *ast.IndexExpr, container, idx Value) (Value, error) {
	rv := reflect.ValueOf(container)
	switch rv.Kind() {
	case reflect.Map:
		k, err := keyFor(idx, rv.Type().Key())
		if err != nil {
			return nil, in.wrapAt(n, err)
		}
		kv, err := convertTo(k, rv.Type().Key())
		if err != nil {
			return nil, in.wrapAt(n, err)
		}
		out := rv.MapIndex(kv)
		if !out.IsValid() {
			// A missing entry yields the element type's zero, and for a
			// script struct that is Go's zero STRUCT -- not nil. The slot
			// has no value to read a StructType off, so this works only
			// because the element TYPE names one: see zeroInSlot.
			return in.zeroInSlot(rv.Type().Elem()), nil
		}
		return fromStore(out), nil
	case reflect.Slice, reflect.Array, reflect.String:
		i, ok := toI64(idx)
		if !ok {
			return nil, in.errAt(n, "index must be an integer")
		}
		if i < 0 || int(i) >= rv.Len() {
			return nil, in.errAt(n, fmt.Sprintf("index out of range [%d] with length %d", i, rv.Len()))
		}
		if rv.Kind() == reflect.Array && ownedArrays.n.Load() != 0 {
			// An owned box's element is read out by copy (array.go). The
			// count is read here so a script with nothing owned makes no
			// call for it.
			return arrayElem(container, rv, int(i)), nil
		}
		return fromStore(rv.Index(int(i))), nil
	case reflect.Pointer:
		// p[i] on a pointer to an array is (*p)[i], as in Go. Last among
		// the cases so the slice and map reads above never ask.
		if p, ok := container.(*Pointer); ok && p != nil {
			if v, err := p.load(); err == nil && reflect.ValueOf(v).Kind() == reflect.Array {
				return in.indexValue(n, v, idx)
			}
		}
	}
	return nil, in.errAt(n, fmt.Sprintf("cannot index %s", valTypeName(container)))
}

func (in *Interp) evalSlice(env *Env, n *ast.SliceExpr) (Value, error) {
	container, err := in.eval1(env, n.X)
	if err != nil {
		return nil, err
	}
	// Where the array lives, if it is one: a slice of it aliases that
	// location (array.go, "Owned boxes"). Asked only once the operand has
	// turned out to be an array, so slicing a slice or a string -- nearly
	// every slice expression -- resolves no place at all.
	var arrPlace *place
	// p[lo:hi] on a pointer to an array slices the array, as in Go.
	if p, ok := container.(*Pointer); ok && p != nil {
		if v, err := p.load(); err == nil && reflect.ValueOf(v).Kind() == reflect.Array {
			container, arrPlace = v, &p.place
		}
	} else if reflect.ValueOf(container).Kind() == reflect.Array && pureExpr(n.X) {
		// Resolving the place re-reads n.X, which is harmless only when
		// reading it has no effect. An impure operand that is an array is
		// a call's result or reached through one, which Go cannot slice
		// unless a pointer intervenes; it keeps the copy below.
		pl, err := in.placeOf(env, n.X, false)
		if err != nil {
			return nil, err
		}
		arrPlace = &pl
	}
	rv := reflect.ValueOf(container)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.String && rv.Kind() != reflect.Array {
		return nil, in.errAt(n, fmt.Sprintf("cannot slice %s", valTypeName(container)))
	}
	lo, hi := 0, rv.Len()
	if n.Low != nil {
		v, err := in.eval1(env, n.Low)
		if err != nil {
			return nil, err
		}
		i, ok := toI64(v)
		if !ok {
			return nil, in.errAt(n.Low, "slice bound must be an integer")
		}
		lo = int(i)
	}
	if n.High != nil {
		v, err := in.eval1(env, n.High)
		if err != nil {
			return nil, err
		}
		i, ok := toI64(v)
		if !ok {
			return nil, in.errAt(n.High, "slice bound must be an integer")
		}
		hi = int(i)
	}
	// s[lo:hi:max], the full slice expression, sets the result's capacity
	// to max-lo. Go requires all three indices there (the parser does)
	// and refuses it on a string. It used to be parsed and then ignored,
	// so xs[0:1:2] kept all of xs's capacity (N-053).
	maxIdx := -1
	if n.Slice3 {
		if rv.Kind() == reflect.String {
			return nil, in.errAt(n, "3-index slice of string")
		}
		v, err := in.eval1(env, n.Max)
		if err != nil {
			return nil, err
		}
		i, ok := toI64(v)
		if !ok {
			return nil, in.errAt(n.Max, "slice bound must be an integer")
		}
		maxIdx = int(i)
	}
	if err := sliceBoundsErr(rv, lo, hi, maxIdx, n.Slice3); err != "" {
		return nil, in.errAt(n, err)
	}
	// reflect cannot slice an array that is not addressable, and one in
	// an interface never is -- this used to panic on a registry [32]byte.
	// An array in a location is sliced in its own memory, so the slice
	// aliases it as Go's does; one in no location, or one whose box holds
	// it directly, is sliced from a copy (array.go).
	if rv.Kind() == reflect.Array {
		mem, ok := reflect.Value{}, false
		if arrPlace != nil {
			if mem, ok, err = arrayMemAt(arrPlace); err != nil {
				return nil, in.wrapAt(n, err)
			}
		}
		if ok {
			rv = mem
		} else {
			rv = sliceOfArray(rv)
		}
	}
	var out reflect.Value
	if n.Slice3 {
		out = rv.Slice3(lo, hi, maxIdx)
	} else {
		out = rv.Slice(lo, hi)
	}
	// Reslicing past the length re-exposes slots that may never have
	// held a value: make([]P, 0, n) fills only its length, and append's
	// growth leaves the new backing array's tail at reflect's zero -- for
	// a script struct, a nil pointer that fails on the first field read,
	// where Go has a zero struct. Such slots are given one as they come
	// into view. A slot that DID hold a struct (`xs = xs[:1]` and back)
	// is not nil and keeps it, as Go's memory does.
	if rv.Kind() == reflect.Slice && hi > rv.Len() {
		if et := rv.Type().Elem(); needsZeroFill(et) {
			var st *StructType
			for i := max(lo, rv.Len()); i < hi; i++ {
				if slot := out.Index(i - lo); slot.IsZero() {
					if st == nil {
						st = in.slotStruct(et)
					}
					slot.Set(zeroStore(et, st))
				}
			}
		}
	}
	return out.Interface(), nil
}

// sliceBoundsErr checks a slice expression's indices as Go's runtime does
// and returns its message, or "" when they are in range. The upper bound
// is the CAPACITY for a slice -- s[:cap(s)] is legal however short s is
// (N-053) -- and the length for a string or an array, where the two are
// equal. max is the third index of s[lo:hi:max] (three is set).
func sliceBoundsErr(rv reflect.Value, lo, hi, max int, three bool) string {
	limit, what := rv.Len(), "length"
	if rv.Kind() != reflect.String {
		limit, what = rv.Cap(), "capacity"
		if rv.Kind() == reflect.Array {
			limit = rv.Len()
		}
	}
	switch {
	case three && max > limit:
		return fmt.Sprintf("slice bounds out of range [::%d] with %s %d", max, what, limit)
	case three && hi > max:
		return fmt.Sprintf("slice bounds out of range [:%d:%d]", hi, max)
	case !three && hi > limit:
		return fmt.Sprintf("slice bounds out of range [:%d] with %s %d", hi, what, limit)
	case lo < 0 || lo > hi:
		if three {
			return fmt.Sprintf("slice bounds out of range [%d:%d:]", lo, hi)
		}
		return fmt.Sprintf("slice bounds out of range [%d:%d]", lo, hi)
	}
	return ""
}

func (in *Interp) evalSelector(env *Env, n *ast.SelectorExpr) (Value, error) {
	// Package symbol: fmt.Println, time.Second, ...
	if pkg, ok := n.X.(*ast.Ident); ok {
		if _, bound := env.Get(pkg.Name); !bound {
			if v, ok := in.lookupPkg(pkg.Name, n.Sel.Name); ok {
				return v, nil
			}
		}
	}
	// Struct field access on a value.
	v, err := in.eval1(env, n.X)
	if err != nil {
		return nil, err
	}
	return in.evalSelectorOn(n, v)
}

// evalSelectorOn is v.Sel once v has been evaluated -- evalSelector's
// second half, shared with placeOf.
func (in *Interp) evalSelectorOn(n *ast.SelectorExpr, v Value) (Value, error) {
	// p.F on a pointer is (*p).F, as in Go.
	if p, ok := v.(*Pointer); ok {
		if p == nil {
			return nil, in.errAt(n, errNilDeref)
		}
		pv, err := p.load()
		if err != nil {
			return nil, in.wrapAt(n, err)
		}
		v = pv
	}
	if sv, ok := v.(*StructVal); ok {
		return in.structField(n, sv, n.Sel.Name)
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Struct {
		f := rv.FieldByName(n.Sel.Name)
		if f.IsValid() && f.CanInterface() {
			return f.Interface(), nil
		}
	}
	return nil, in.errAt(n, fmt.Sprintf("unknown selector %s on %s", n.Sel.Name, valTypeName(v)))
}

// ---- range ----

func (in *Interp) rangeOver(n *ast.RangeStmt, x Value, iterate func(k, v Value) (bool, error)) error {
	if x == nil {
		return nil
	}
	// Ranging over a pointer to an array ranges over the array, as Go's
	// does; any other pointer falls to the error below.
	if p, ok := x.(*Pointer); ok && p != nil {
		if v, err := p.load(); err == nil && reflect.ValueOf(v).Kind() == reflect.Array {
			x = v
		}
	}
	// Go ranges over a COPY of an array. An immutable box already is one;
	// an owned box can still be written by the body, through a slice or
	// in place, so the range takes its own copy first (array.go).
	x = unownedArray(x)
	rv := reflect.ValueOf(x)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < rv.Len(); i++ {
			cont, err := iterate(i, fromStore(rv.Index(i)))
			if err != nil || !cont {
				return err
			}
		}
	case reflect.String:
		for i, r := range x.(string) {
			cont, err := iterate(i, r)
			if err != nil || !cont {
				return err
			}
		}
	case reflect.Map:
		// Sort keys when possible so scripts are deterministic -- and,
		// for a struct-keyed map, in the same order fmt prints them.
		//
		// vals is non-nil only when the key type makes MapIndex an unsafe
		// way to reach a value; see mapKeysAndVals. When it is non-nil it
		// is held in step with keys by every sort below, so vals[i] is
		// keys[i]'s value however the keys were reordered.
		keys, vals := mapKeysAndVals(rv)
		// An interface-keyed map may hold struct keys in their encoded
		// form (keyIn); they are decoded back to the script's P before
		// the sort, so ordering and the range variable both see P.
		if rv.Type().Key().Kind() == reflect.Interface {
			decodeIfaceKeys(keys)
		}
		// sortMapKeys hands back the script's own keys for a struct-keyed
		// map, because ordering had to decode every one of them anyway.
		// Decoding again in this loop would do that work twice per key.
		decoded := sortMapKeys(keys, vals)
		for i, k := range keys {
			// The key erasure is undone by that decode: a struct-keyed
			// map stores a minted key wrapping a StructKey, and the
			// script must range over its own P. Each key's struct was
			// rebuilt fresh and is used by exactly one iteration, so
			// assigning to the range variable's fields can reach neither
			// the key inside the map nor another iteration.
			var key Value
			if decoded != nil {
				key = decoded[i]
			} else {
				key = k.Interface()
			}
			// The value comes from the key when a lookup by key is
			// sound, which is the common case and costs one hash and no
			// second slice; otherwise it was pulled beside the key by
			// the one pass that read them both. See mapKeysAndVals.
			var val reflect.Value
			if vals != nil {
				val = vals[i]
			} else {
				val = rv.MapIndex(k)
			}
			cont, err := iterate(key, fromStore(val))
			if err != nil || !cont {
				return err
			}
		}
	case reflect.Int, reflect.Int64:
		max := rv.Int()
		for i := int64(0); i < max; i++ {
			cont, err := iterate(int(i), nil)
			if err != nil || !cont {
				return err
			}
		}
	default:
		return in.errAt(n, fmt.Sprintf("cannot range over %s", valTypeName(x)))
	}
	return nil
}

// mapKeysAndVals reads a map's keys, and reads its VALUES beside them
// when reading them any other way would be unsound.
//
// THE UNSOUND WAY IS MapIndex, and what breaks it is a key that is not
// equal to itself. A range used to walk keys from MapKeys and fetch each
// value with rv.MapIndex(k); a NaN key is a live entry of the map that no
// lookup can ever find, so MapIndex handed back the zero Value and the
// range died on it:
//
//	nan := math.NaN()
//	for k, v := range map[float64]int{1: 1, nan: 2} { ... }
//	grsh: grsh internal error: reflect: call of reflect.Value.Interface on zero Value
//
// It is not only a bare float key. A NaN reaches a map key through any
// container that carries one -- a map[any]V holding one, a script struct
// with a float field -- and every one of those keys is equally unfindable.
//
// THE FIX IS ONE MapRange PASS that takes the key and the value together,
// because an iterator hands over the entry it is standing on and never
// has to find it. The cost is a second slice of n Values plus keeping it
// in step with the keys through the sort; what it buys back is the n hash
// lookups the MapIndex loop was paying, and WHICH OF THE TWO IS BIGGER
// DEPENDS ENTIRELY ON HOW EXPENSIVE THE KEY IS TO HASH.
// BenchmarkRangeMapEntries, whole acquisition, 64 entries, ns per entry,
// Apple M3, minimum of eight runs:
//
//	key         paired   by key
//	 int          58.1     58.6     same route, so same number
//	 string       70.6     70.1     same route
//	 float64      74.5     68.5     +9%, and two allocations
//	 struct P    108.1    142.7     -24%, and one allocation
//
// A float hashes in a few instructions, so paying a slice to skip 64 of
// those lookups loses by 9%. A minted struct key is four words with an
// interface field in it, and skipping those lookups wins by 24% -- so the
// map with no choice about the route is the one the route suits.
//
// WHICH MAPS PAY IS DECIDED ONCE, BY TYPE, which is why the first two
// rows are flat: the two commonest maps a script writes -- string-keyed
// and int-keyed -- stay on the old path exactly, allocate no second
// slice, and sort as they always did. Only a key type that CAN hold a NaN
// takes the paired pass.
//
// The question is asked of the type rather than of the keys because
// asking the keys means a pass over them, and the pass is the thing being
// decided on. A type-level yes is therefore conservative: a map[P]int
// whose P has only int fields still takes the paired pass, because P's
// stored key form holds its fields as `any` and the type cannot say what
// went into them. The struct row above is why that is left alone -- the
// conservative answer is the faster one there, so a refinement that put
// some struct-keyed maps back on MapIndex would be a pessimisation
// dressed as a narrowing.
func mapKeysAndVals(rv reflect.Value) (keys, vals []reflect.Value) {
	if !mayNotEqualItself(rv.Type().Key()) {
		return rv.MapKeys(), nil
	}
	// Len is a hint for the capacity and not a bound on the loop: the
	// iterator decides how many entries there are, and appending keeps
	// the two slices the same length whatever it says.
	n := rv.Len()
	keys = make([]reflect.Value, 0, n)
	vals = make([]reflect.Value, 0, n)
	for iter := rv.MapRange(); iter.Next(); {
		// Key and Value mint a Value each, exactly as MapKeys and
		// MapIndex did; what is saved is the lookup between them. They
		// cannot be SetIterKey'd into scratch, because all n keys are
		// alive at once for the sort.
		keys = append(keys, iter.Key())
		vals = append(vals, iter.Value())
	}
	return keys, vals
}

// decodeIfaceKeys rewrites, in place, every key of an interface-keyed map
// that holds an ENCODED script struct -- a minted key type boxed in the
// interface, which is what keyIn puts there -- into the *StructVal the
// script wrote, still as an interface-kind Value.
//
// It is the decode half of N-048, and it runs BEFORE the sort for two
// reasons. The ordering then sees *StructVal keys and orders them field
// by field (keyCmp.field's *StructVal case), exactly as it did when
// such a map held the pointers themselves; a minted value would fall to
// keyCmp.rv, hit the *StructType pointer inside the encoding and decline
// the whole map to text order. And the range loop then reads each key
// with a plain Interface(), with no second decode.
//
// REPLACING A KEY IS SOUND ONLY BECAUSE vals IS PAIRED. A decoded key is
// not the map's key -- MapIndex with it would miss -- so the caller must
// not look values up by these keys. It does not: an interface key type
// is one mayNotEqualItself answers yes for, so mapKeysAndVals always
// hands back vals alongside, and every sort moves the two together.
//
// The replacement stays INTERFACE-kind on purpose. orderNativeKeys picks
// its comparator from keys[0]'s Kind, and a *StructVal-typed Value there
// would read as a pointer key and skip ordering. The interfaces live in
// one slab, so the whole map costs one allocation here plus the decodes.
//
// A map with no struct keys pays one Elem and one Kind test per key, and
// nothing at all when no struct has ever minted a key type.
func decodeIfaceKeys(keys []reflect.Value) {
	if keyOwners.Load() == nil {
		return
	}
	var slab []any
	for i, k := range keys {
		if k.IsNil() {
			continue
		}
		e := k.Elem()
		if keyOwnerOf(e.Type()) == nil {
			continue
		}
		if slab == nil {
			slab = make([]any, len(keys))
		}
		// e came out of a map key, so it is not addressable and the
		// carrier lift inside decodeMintedKey copies nothing.
		slab[i] = decodeMintedKey(e, nil)
		keys[i] = reflect.ValueOf(&slab[i]).Elem()
	}
}

// mayNotEqualItself reports whether a value of type t can fail x == x,
// which is exactly the property that makes a map entry unfindable by its
// own key.
//
// Only NaN has it, so the answer is: t is a float or a complex, t is an
// interface and so could box either, or t is a composite built out of
// something that is. Everything else -- ints, strings, bools, pointers,
// channels -- is equal to itself always.
//
// A struct's own fields are walked rather than the script struct's, and
// that is what makes it right for a MINTED key type, whose single field
// is a carrier holding the script's fields as `any`. The interface case
// catches it, which is the conservative yes mapKeysAndVals describes.
//
// The recursion terminates because Go has no value-recursive type: a
// struct cannot contain itself by value, and an array's element type is
// strictly smaller in the same sense.
func mayNotEqualItself(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		return true
	case reflect.Interface:
		return true
	case reflect.Array:
		return mayNotEqualItself(t.Elem())
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			if mayNotEqualItself(t.Field(i).Type) {
				return true
			}
		}
	}
	return false
}

// sortMapKeys orders a map's keys so a range over it is deterministic,
// and returns the SCRIPT-facing key for each slot, in the sorted order,
// or nil when the keys need no decoding.
//
// The two jobs are one function because for a struct-keyed map they are
// one piece of work: ordering needs every key decoded, and the decoded
// struct is exactly what the range variable must be. Kept apart, every
// key of every range was decoded twice.
//
// THE ORDER IS fmt's, for every key type but three. A struct-keyed map is
// ordered field by field by keyCmp -- the same comparator
// appendStructKeyedMap uses to reproduce internal/fmtsort -- and
// everything else goes to orderNativeKeys, so `for k := range m` and
// `fmt.Println(m)` visit the entries in the same order.
//
// The three are POINTER, CHANNEL and unsafe.Pointer keys, which fmt
// itself orders by a machine address; those range in the map's own order,
// and scalarKeyCmp says why they are the whole residue.
//
// Neither was true before. A struct-keyed map was ordered by each key's
// RENDERED TEXT, which puts P{N: 10} before P{N: 2} because '0' < '}',
// while fmt compares the fields themselves and puts 2 first: two
// deterministic orders, neither wrong, that disagreed. And a map keyed by
// anything other than a string or a struct -- an int-keyed map, the
// commonest map there is after a string-keyed one -- was not ordered at
// all, so it ranged differently on every run while fmt printed it in
// numeric order. Both are closed here.
//
// DROPPING THE RENDER IS WHY IT ALSO GOT FASTER, and it was a SHAPE
// trade rather than a free win. The text order had to render every key
// before the first comparison -- n renders of text nothing would ever
// read -- where keyCmp reads the decoded fields the range variable is
// made of anyway. But a render is paid n times and a comparison n log n
// times, so what came out grows more slowly than what replaced it, and
// at ONE INT FIELD the two rows crossed: past ~256 keys the field-wise
// order was slower than the text it replaced, 18% of it at a thousand,
// because one int compare is about as cheap as bytes.Compare on the text
// and there was no longer a render to save.
//
// PROJECTING THE FIRST FIELD IS WHAT CLOSED THAT CROSSING. projectedOrder
// keeps the n-time pass the render had and spends it on a token that is
// cheaper to COMPARE than the text as well as cheaper to build, so both
// halves of the trade improve at once and there is nothing left to cross.
//
// BenchmarkSortMapKeys, ns per key, Apple M3, minimum of eight runs.
// "text" is the order this function used before keyCmp, measured again
// rather than quoted from the session that removed it; "fields" is keyCmp
// with projectMinKeys raised out of reach; "projected" is what runs now.
//
//	keys              4      8     16     64    256   1024
//	 1 int field
//	  text         62.0   60.6   59.0   63.7   71.2   87.8
//	  fields       45.0   38.8   39.3   61.7   82.6  113.5
//	  projected    39.4   38.5   38.4   36.9   40.8   51.4
//	 10 int fields
//	  text        212.9  195.5  195.0  200.1  213.2  227.4
//	  fields       72.8   65.6   69.8   76.3  102.2  138.0
//	  projected    62.5   53.7   52.0   55.5   57.5   74.0
//	 1 string field
//	  text         61.4   57.6   55.1   55.6   64.9   82.9
//	  fields       40.8   46.3   54.4   70.9   92.4  133.7
//	  projected    39.6   46.0   46.7   60.4   76.9  107.5
//	 10 int fields, the first CONSTANT
//	  text        210.9  192.3  192.1  194.5  205.9  236.5
//	  fields       64.0   63.5   77.0   97.5  132.3  188.7
//	  projected    69.1   60.3   81.2   97.7  128.9  171.6
//
// Read nothing smaller than 5% out of it: the nativestruct row, which
// none of these three code paths can touch, moved that much between the
// runs.
//
// The one int field at a thousand keys -- the row the crossing was
// measured on -- is now 55% off the field-wise order and 41% off the text
// order it lost to. The bottom block is the shape a projection can only
// lose on, and it tracks the fields row because projectedBy refuses a
// first field that separates nothing.
//
// A STRING FIRST FIELD IS THE ONE PLACE THE TEXT ORDER IS STILL AHEAD, by
// 23% at a thousand keys, and it is not an option: the text order is not
// fmt's, so it is reachable only as a decline's fallback. The projection
// still takes 20% off what a string-keyed field cost before it. What the
// render has there is locality -- its []byte views all point into ONE
// slab, in order -- where a []string holds a header per key and the sort
// chases a separate body for each comparison.
//
// The allocations the render's removal saved were the slab and its
// doubling steps, the bounds, and the slice of views. A projection adds
// ONE back, per map: the token array.
//
// Read the table knowing the benchmark's keys differ in their FIRST
// field, which is the projection's best case and the render's worst --
// except in the bottom block, which is the other end of that range.
//
// A DECLINED MAP FALLS BACK TO THE TEXT ORDER. keyCmp refuses to invent
// an answer wherever fmtsort's own comes from a machine address -- two
// keys carrying different *StructTypes, one field holding two different
// dynamic types, a field type it has no case for -- and in exactly those
// cases fmt has no order to match: its answer changes between runs. So
// the fallback's job is not parity but DETERMINISM, and the rendered text
// is the order that already had that property.
//
// THE DECLINE IS FOUND BY THE SORT, not by a pass over the keys first,
// and that is deliberate rather than lazy. A pre-pass would have to
// declare a whole field position declined the moment two keys disagree
// about its type, including when no comparison ever reaches that field --
// P{A: 1, B: 1} and P{A: 2, B: "x"} are settled by A, by fmt as well as
// here, so declining them would give up a map the two agree on. Finding
// it in the comparator gives up only the pairs actually asked about.
//
// What makes that safe is that a pair the sort SKIPS cannot be a pair the
// answer depends on. A correct comparison sort has to compare every pair
// that ends up adjacent in its output, so a skipped pair x,y has some z
// between them with x < z < y; those two comparisons did not decline, so
// fmt orders them the same way, and fmt therefore puts x before y for the
// same reason this does. The pairs whose order rests on an address are
// exactly the adjacent ones, and those are exactly the ones compared.
//
// vals, when non-nil, is the map's values in the same slots as keys, and
// every sort below moves it with them. mapKeysAndVals says when a caller
// has to supply one; a caller that reaches its values by key passes nil.
func sortMapKeys(keys, vals []reflect.Value) []*StructVal {
	n := len(keys)
	if n == 0 {
		return nil
	}
	// The type is asked, not the value: every key in a map shares one
	// type, so one lookup settles the whole slice. It is hoisted above
	// everything else because the struct case needs the type itself and
	// not merely the fact that there is one; a non-struct key kind leaves
	// keyOwnerOf on its first line, so the hoist costs the others nothing.
	kt := keyOwnerOf(keys[0].Type())
	// A MAP OF ONE KEY IS ALREADY ORDERED. Everything below exists to
	// establish an order, so a single key skips straight to the decode.
	//
	// For a STRUCT key that shortcut is worth 16-18ns a key, which is the
	// decode it still has to do minus the ordering pass it does not. For
	// a scalar key it is worth almost nothing -- a one-element
	// slices.SortFunc is a length check -- and no test pins it, because
	// removing that half changes no answer. It is written as one branch
	// because the two questions are one question: is there an order to
	// establish.
	if n == 1 {
		if kt != nil {
			return []*StructVal{decodeMintedKey(keys[0], nil)}
		}
		return nil
	}
	if kt == nil {
		// Every non-struct key: nothing to decode, so the sort is the
		// whole job and the caller reads the map's own keys.
		orderNativeKeys(keys, vals)
		// nil: the script's keys are the map's own, so the caller has
		// nothing to read here.
		return nil
	}

	// One arena for the whole map. Every key is decoded HERE, before the
	// caller's loop body runs even once, so all of them are alive
	// together whether they came from an arena or not -- the slab changes
	// where they live, not for how long.
	//
	// Maps of two keys ask for none: two slabs cost more than the two
	// fused blocks they would replace, and there is too little to
	// amortise them over. Three is where it turns, and BenchmarkMapKeyArena
	// is where that was measured.
	var arena *keyArena
	if n > 2 {
		arena = newKeyArena(kt, n)
	}
	// Held as the *StructVal it is, so a nil key stays the typed nil the
	// script sees everywhere else. keyCmp and appendTo both answer for it.
	decoded := make([]*StructVal, n)
	for i, k := range keys {
		decoded[i] = decodeMintedKey(k, arena)
	}

	pair := &keyOrder{keys: keys, vals: vals, decoded: decoded}
	// The comparator records a decline rather than returning one, which
	// is what lets it mirror fmtsort's own recursive shape instead of
	// threading an error through it. A declined sort leaves a meaningless
	// order behind, which the fallback below overwrites entirely.
	var c keyCmp
	// A projected order when the keys allow one and there are enough of
	// them to pay for it, and the general field-wise order otherwise. The
	// two produce the SAME sequence -- projectedOrderOf says why -- so
	// this is a speed choice and nothing else, including for the decline
	// flag the fallback below reads.
	if s := projectedOrderOf(pair, &c); s != nil {
		sort.Sort(s)
	} else {
		sort.Sort(&fieldOrder{keyOrder: pair, cmp: &c})
	}
	if !c.declined {
		return decoded
	}

	// THE FALLBACK. Render every key once and order by that text.
	//
	// ord holds one VIEW per key of that text; buf holds all of it end to
	// end. Views cannot be taken while buf is still growing -- an append
	// that reallocates would leave them pointing at the old array -- so
	// the render records bounds and the views are cut once, after.
	ord := make([][]byte, n)
	bounds := make([]int, n+1)
	var buf []byte
	for i, sv := range decoded {
		buf = sv.appendTo(buf)
		bounds[i+1] = len(buf)
		if i == 0 {
			buf = growForRest(buf, n)
		}
	}
	for i := range ord {
		ord[i] = buf[bounds[i]:bounds[i+1]]
	}
	sort.Sort(&textOrder{keys: keys, vals: vals, decoded: decoded, ord: ord})
	return decoded
}

// orderNativeKeys puts a map's keys in fmt's order when the key type is
// one fmt orders reproducibly, and leaves them alone when it is not.
//
// NATIVE means every key type that is not a minted script struct -- the
// keys sortMapKeys hands over undecoded. This is the whole job for such a
// map. There is nothing to decode -- a script's int key IS the map's int
// key -- so the keys are sorted in place, the caller reads them directly,
// and for every SCALAR key type that cannot hold a NaN no memory is
// touched at all.
// BenchmarkSortMapKeys, ns per key, Apple M3, minimum of six runs, zero
// allocations at every count:
//
//	keys        4    16    64   256  1024
//	 int      8.2  13.0  20.9  26.6  39.2
//	 string   8.2  13.9  27.1  35.0  50.2
//
// which is the price of a determinism an int-keyed map did not have
// before, and it is the sort and nothing else. The string row is the
// comparison worth making: same shape, same sort, one Int() load against
// one String() header load.
//
// IT SWITCHES ON KIND, WHICH IS THE OPPOSITE OF WHAT mapValRender DOES,
// and the two are both right. Rendering a named integer type has to go by
// TYPE identity, because %v calls its String method and prints a
// time.Duration as "3s". ORDERING never calls String: fmtsort switches on
// reflect.Kind and compares the numbers, so two time.Durations sort 1
// before 2 however they print. Kind is exactly the question here.
//
// The kinds are grouped as families rather than as the types a script can
// actually spell -- typeIdents offers int, int64, rune, byte, float64,
// bool, string and any -- because a map does not have to come from a
// script's own type expression. A stdlib call can hand back a map[uint32]T
// to range, and fmtsort orders one; there is no reason to be narrower
// than the thing being reproduced.
//
// THE KINDS SPLIT THREE WAYS, and the split is what this function is:
//
//	scalar       int, uint, float, complex, string, bool
//	             one comparator, no decline possible, sorted right here
//	declinable   array, native struct, interface
//	             a comparator that CAN give up, so a fallback follows it
//	unordered    pointer, chan, unsafe.Pointer
//	             left in the map's own order; see scalarKeyCmp
//
// The middle group is not a second kind of ordering, only a second kind
// of ANSWER. Each of those three can hold something fmt orders by a
// machine address -- an element, a field, a dynamic type -- and the
// comparator gives up when a comparison actually reaches one. Giving up
// needs somewhere to go, which is the rendered text, and carrying that
// fallback is the whole reason they keep a path of their own. The two
// members are orderCompositeKeys and orderInterfaceKeys, which differ
// only in the comparator they hand to orderDeclinableKeys.
//
// WHICH KINDS GET AN ORDER AT ALL, and which are left in the map's own,
// is scalarKeyCmp's answer; it also holds the comparators themselves,
// because there are two ways in here and both must sort identically.
func orderNativeKeys(keys, vals []reflect.Value) {
	switch keys[0].Kind() {
	case reflect.Interface:
		// An interface key can hold two different dynamic types, which is
		// fmt's address rule and so a decline.
		orderInterfaceKeys(keys, vals)
		return
	case reflect.Array, reflect.Struct:
		// A composite can hold a pointer at any depth, which is the same
		// address rule one or more levels down.
		orderCompositeKeys(keys, vals)
		return
	}
	// A nil comparator is a kind with no reproducible order; the keys are
	// left in the map's own.
	cmpKeys := scalarKeyCmp(keys[0].Kind())
	if cmpKeys == nil {
		return
	}
	if vals != nil {
		// A map that had to pull its values beside its keys sorts through
		// sort.Interface, because that is the only shape that can move a
		// second slice on every swap. It costs one allocation for the
		// sorter, which only the key types mapKeysAndVals singles out
		// ever pay -- a float, a complex, or an interface key.
		sort.Sort(&pairedOrder{keys: keys, vals: vals, cmp: cmpKeys})
		return
	}
	// The path every string- and int-keyed map takes: no second slice to
	// keep in step, so the sort touches no memory at all.
	slices.SortFunc(keys, cmpKeys)
}

// scalarKeyCmp is fmt's comparison for one KIND of map key, or nil for a
// kind fmt orders by something no reproduction can predict.
//
// The comparators are named functions rather than closures written at the
// two call sites because there are two call sites: orderNativeKeys sorts
// the keys alone, and sorts them beside their values when the map had to
// be read in one pass. One definition each is what keeps those two paths
// provably the same order.
//
// WHAT IS LEFT UNORDERED -- a nil return -- is POINTER, CHANNEL AND
// unsafe.Pointer keys, and they are the whole residue. fmt orders those
// three by a machine address, so its own order for them changes between
// runs; and a decline's usual escape, the rendered text, is no escape
// here, because the text of a pointer IS that address. There is nothing
// deterministic left to sort by, so such a map ranges in the map's own
// randomised order.
//
// Complex, array and native-struct keys USED TO BE IN THAT LIST, on the
// grounds that no script can spell one. Two things were wrong with that.
// fmtsort orders all three reproducibly -- a complex by real then imag,
// the other two element by element -- so there was an order to reproduce;
// and "no script can spell it" is not the same as "no script can reach
// it", because a map[any]V key boxes whatever a stdlib call handed back.
// They go through orderCompositeKeys now. See keyCmp.rv.
func scalarKeyCmp(k reflect.Kind) func(a, b reflect.Value) int {
	switch k {
	case reflect.String:
		return cmpStringKeys
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return cmpIntKeys
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return cmpUintKeys
	case reflect.Float32, reflect.Float64:
		return cmpFloatKeys
	case reflect.Complex64, reflect.Complex128:
		return cmpComplexKeys
	case reflect.Bool:
		return cmpBoolKeys
	}
	return nil
}

// cmpStringKeys orders string keys, and A STRING KEY IS ALREADY THE TEXT
// IT SORTS BY, so this touches no memory at all -- reflect.Value.String
// on a string key is a header load -- and it was already fmt's order:
// fmtsort compares string keys with strings.Compare, which is this.
//
// Two other shapes were written first. All three in one binary, minimum
// of eight runs at a fixed iteration count, Apple M3, ns per key:
//
//	keys                            4    16    64    256    1024
//	 insertion sort on a []string 10.3  22.3  58.2  179.5   779.9   1 alloc
//	 sort.Sort on a []string      16.3  16.1  27.1   34.4    46.7   2 allocs
//	 this                          6.4  12.9  25.9   34.8    51.5   0 allocs
//
// The []string wins at a thousand keys because it calls String once per
// key where this calls it n log n times -- but it pays an allocation for
// the slice and another for the sorter, which escapes into sort.Sort's
// interface, and those two ARE what a four-key map costs. Small
// string-keyed maps are the common case in a shell. One allocation-free
// path that leads everywhere up to 256 keys and trails by 10% at 1024
// beat two paths and a threshold between them.
func cmpStringKeys(a, b reflect.Value) int { return strings.Compare(a.String(), b.String()) }

func cmpIntKeys(a, b reflect.Value) int { return cmp.Compare(a.Int(), b.Int()) }

func cmpUintKeys(a, b reflect.Value) int { return cmp.Compare(a.Uint(), b.Uint()) }

// cmpFloatKeys leans on cmp.Compare, which puts NaN below every other
// float and calls two NaNs equal -- fmtsort's floatCompare exactly. Two
// NaN keys are still distinct map entries whose relative order neither
// fmt nor this fixes: the only tie two distinct scalar keys can produce.
//
// A NaN key is also the reason mapKeysAndVals exists, and this is the
// comparator that runs beside it: a float-keyed map is sorted with its
// values held in step, because no NaN key can find its own value again.
func cmpFloatKeys(a, b reflect.Value) int { return cmp.Compare(a.Float(), b.Float()) }

// cmpComplexKeys orders by the real part and breaks its ties with the
// imaginary one, which is fmtsort's rule for a complex.
//
// It cannot decline. A complex is two floats, cmp.Compare answers for
// both -- NaN low in each part, exactly as cmpFloatKeys -- so a
// complex-keyed map is ordered outright rather than through the composite
// path, and needs no fallback. That is also why it is written here beside
// the other scalars instead of being left to keyCmp.rv, which holds the
// identical two lines for a complex sitting INSIDE a key.
//
// A complex key can hold a NaN, so mapKeysAndVals hands this one its
// values to keep in step for the same reason cmpFloatKeys gets them.
func cmpComplexKeys(a, b reflect.Value) int {
	x, y := a.Complex(), b.Complex()
	if r := cmp.Compare(real(x), real(y)); r != 0 {
		return r
	}
	return cmp.Compare(imag(x), imag(y))
}

// cmpBoolKeys puts false before true, which is fmtsort's rule and Go's
// own convention everywhere else.
func cmpBoolKeys(a, b reflect.Value) int {
	switch {
	case a.Bool() == b.Bool():
		return 0
	case a.Bool():
		return 1
	default:
		return -1
	}
}

// orderInterfaceKeys orders the keys of a map[any]V or a map[error]V.
//
// An interface key is the SAME SHAPE OF PROBLEM as a struct key's field:
// fmtsort puts a nil interface first, then orders by the address of the
// dynamic TYPE, then by the value. So this is keyCmp.field, unchanged and
// already tested -- a map[any]int whose keys are all ints is ordered
// numerically, which is reproducibly what fmt does, and one holding an
// int and a string declines, because fmt's answer there is which of int
// and string was linked at the lower address.
//
// A DECLINE STILL HAS TO BE DETERMINISTIC, which is why the fallback
// renders. It is the same fallback a declined struct-keyed map takes, and
// it is reached for the same reason: fmt has an answer, it is an address,
// and the only thing left worth having is that the script sees the same
// order every run.
//
// The render is worth nothing to the accepted path, so it is not built
// until the decline is known -- a map[any]int of plain ints pays one
// wasted sort and no memory.
//
// It goes through keyCmp.field rather than keyCmp.rv, which would answer
// identically, because field carries a fast path for the types a script
// writes: an int or a string key is compared without a reflect.Value in
// sight, and only what field has no case for pays for rv underneath it.
func orderInterfaceKeys(keys, vals []reflect.Value) {
	var c keyCmp
	orderDeclinableKeys(keys, vals, &c, func(a, b reflect.Value) int {
		return c.field(a.Interface(), b.Interface())
	})
}

// orderCompositeKeys orders the keys of a map whose key is an ARRAY or a
// NATIVE STRUCT -- a map[[32]byte]T of digests, a map[time.Time]T.
//
// These are the keys no script can SPELL: typeIdents has no array type
// and no foreign struct, so such a map can only arrive from a stdlib call
// or a registered symbol. That is why they were left unordered until now,
// and it was the wrong test to apply -- unspellable is not unreachable,
// and fmtsort orders both kinds element by element, reproducibly, so
// there was an order to match and a script ranging such a map was not
// getting it.
//
// A composite CAN decline where an int cannot: an element or a field may
// be a pointer, or an interface holding two different dynamic types. So
// this takes the same shape orderInterfaceKeys does -- one declinable
// sort, then the rendered-text fallback -- and for the same reason. What
// it does NOT do is refuse the whole map because the type contains a
// pointer somewhere: keyCmp.rv stops at the first element that differs,
// so a struct whose last field is a *Location still orders on the fields
// in front of it.
//
// WHAT IT COSTS is a comparison that recurses per element where an int's
// is one load. BenchmarkSortMapKeys, ns per key, Apple M3, minimum of ten
// runs, with the scalar rows above it for scale:
//
//	keys              4     16     64    256   1024
//	 int            6.4   11.7   20.4   31.0   37.3
//	 string         6.9   12.0   25.4   36.0   49.0
//	 complex        8.8   15.4   25.4   34.3   53.1
//	 [4]int        24.9   46.9   77.0  120.4  150.3
//	 struct{int;string}
//	               27.7   54.1   89.7  125.1  155.2
//	 any(Duration) 29.2   55.1   90.0  128.6  160.2
//
// The complex row sits with the scalars because it IS one -- two floats,
// compared by cmpComplexKeys with no recursion and no decline. The three
// below it are 3-4x an int, which is the reflect.Value walk: a Kind
// switch and an Index or Field call per element per comparison. That is
// the price of an order those maps did not have at all, paid only by maps
// that reach this function, and none of the maps a script writes directly
// do.
//
// TWO ALLOCATIONS PER MAP, not per key, and they are the escaping keyCmp
// and the method value built around it -- which is what orderInterfaceKeys
// has always cost. The scalar rows still allocate nothing.
func orderCompositeKeys(keys, vals []reflect.Value) {
	var c keyCmp
	orderDeclinableKeys(keys, vals, &c, c.rv)
}

// orderDeclinableKeys is the shape every key type with a DECLINE takes:
// sort by cmpKeys, and if the comparator gave up anywhere, throw that
// order away and sort by the keys' rendered text instead.
//
// The fallback's job is DETERMINISM, not parity. A decline means fmt's
// own answer came from a machine address and changes between runs, so
// there is nothing left to agree with; what a script still needs is to
// see the same order twice. The rendered text has that property and is
// what a struct-keyed map has fallen back to since before keyCmp existed.
//
// c is the caller's, not this function's, because the caller built the
// comparator around it -- the decline flag is the only channel a
// comparator with sort's signature has to report through.
//
// vals, when non-nil, is moved with the keys by both sorts. mapKeysAndVals
// says which maps have to supply one; every caller that can decline is a
// key type that may hold a NaN, so in practice it is always supplied by a
// range and nil only from a test.
func orderDeclinableKeys(keys, vals []reflect.Value, c *keyCmp, cmpKeys func(a, b reflect.Value) int) {
	if vals != nil {
		sort.Sort(&pairedOrder{keys: keys, vals: vals, cmp: cmpKeys})
	} else {
		slices.SortFunc(keys, cmpKeys)
	}
	if !c.declined {
		return
	}
	// THE FALLBACK, built only now: the accepted path pays one wasted
	// sort and no memory. Bounds are recorded first and the views cut
	// after, because a view taken while buf is still growing would point
	// into the array append reallocated away -- the same care sortMapKeys
	// takes over the same slab.
	n := len(keys)
	ord := make([][]byte, n)
	bounds := make([]int, n+1)
	var buf []byte
	for i, k := range keys {
		// Interface() is legal on a map's own key -- it did not come from
		// an unexported field, which is the case keyCmp.rv has to avoid.
		buf = appendValue(buf, k.Interface())
		bounds[i+1] = len(buf)
		if i == 0 {
			buf = growForRest(buf, n)
		}
	}
	for i := range ord {
		ord[i] = buf[bounds[i]:bounds[i+1]]
	}
	sort.Sort(&textOrder{keys: keys, vals: vals, ord: ord})
}

// growForRest sizes the render slab from its first entry, so a map of a
// thousand keys grows its buffer once instead of ten times.
//
// The first entry is a good estimator for the rest and a harmless one
// when it is not: every caller renders n instances of ONE type -- the
// fallbacks below render a map's keys, appendStructKeyedMap renders its
// values -- so the only spread is in how wide one instance comes out, and
// a guess that comes up short simply falls back on append's own doubling.
// The eighth is headroom for that spread; over-guessing costs a slab that
// is dropped when the render is done with it.
func growForRest(buf []byte, n int) []byte {
	return slices.Grow(buf, (n-1)*len(buf)+len(buf)/8+16)
}

// keyOrder is the set of slices any ordering of a struct-keyed map has to
// keep in step: the map's own keys, the decoded structs it hands the
// script as the range variable, and -- when the caller could not look its
// values up by key -- those values. A Swap that moved one and not the
// others would still produce sorted output, and would pair every key with
// another key's value.
//
// It carries no Less. fieldOrder supplies that, and is the only thing
// that embeds it; the text order below keeps its own slices, because it
// serves a caller that has no decoded keys at all.
//
// It is deliberately not inspect.go's keySorter. That one sorts two
// slices by a []string it keeps and PRINTS afterwards; this one sorts by
// something that is scratch either way and is dropped on return. Merging
// them would force one caller to carry the other's cost.
//
// The receivers are POINTERS so Less and Swap do not copy slice headers
// on every call of a sort's inner loop.
type keyOrder struct {
	keys    []reflect.Value
	vals    []reflect.Value
	decoded []*StructVal
}

func (s *keyOrder) Len() int { return len(s.keys) }

func (s *keyOrder) Swap(i, j int) {
	s.keys[i], s.keys[j] = s.keys[j], s.keys[i]
	s.decoded[i], s.decoded[j] = s.decoded[j], s.decoded[i]
	// A ranged map always supplies vals for a struct key -- a minted key
	// holds its fields as `any`, so mapKeysAndVals cannot rule out a NaN
	// in one. It is still checked, because the ordering tests call
	// sortMapKeys with keys alone.
	if s.vals != nil {
		s.vals[i], s.vals[j] = s.vals[j], s.vals[i]
	}
}

// fieldOrder is fmt's order: keyCmp over the decoded structs, which is
// internal/fmtsort's comparison rewritten over keys that have already
// been decoded. cmp is shared with the caller, which reads its decline
// flag once the sort is done.
type fieldOrder struct {
	*keyOrder
	cmp *keyCmp
}

func (s *fieldOrder) Less(i, j int) bool { return s.cmp.keys(s.decoded[i], s.decoded[j]) < 0 }

// projectedOrder is fieldOrder with the FIRST FIELD LIFTED OUT OF ITS
// INTERFACE, into a dense array of the field's own type that the sort
// reads instead of unpacking that field on every comparison.
//
// It is the render's trade made again with a better token. sortMapKeys'
// doc explains why ordering by rendered text lost: a render is paid n
// times and a comparison n log n times, so the render's linear cost only
// pays when a comparison is dear -- and against one int field it is not,
// which is where the one place it lost came from. A projection
// pays the same n up front and hands the sort a token that is CHEAPER to
// compare than the text, not merely cheaper to build: two loads from one
// contiguous array against a *StructVal deref, a slice header load, an
// interface unpack and a type switch. Both sides of the trade improve, so
// the crossover disappears instead of moving.
//
// THE ORDER IS UNCHANGED, which is what makes this a speed choice rather
// than a behaviour one. projectedOrderOf builds p only when every key
// shares one *StructType and one dynamic type in field 0, and under those
// two conditions keyCmp.keys is forced through its field loop to
// keyCmp.field, which takes the same case for both sides and compares the
// same two values p holds. So p[i] != p[j] is exactly "field 0 settles
// it", with the same sign; a tie in p is exactly "field 0 ties", and
// falls through to the general comparator, which redoes that field --
// cheap, and only on the pairs that need what comes after it.
//
// THE DECLINE STILL REACHES c. Only a pair that field 0 settles skips
// keys, and such a pair cannot decline: under projectedOrderOf's two
// conditions field 0 is a kind keyCmp answers outright. Every pair that
// could declare a decline -- a later field of two dynamic types, a nested
// pointer -- ties in p and goes the long way.
//
// The receiver is a POINTER for the reason keyOrder's are, and Len comes
// from the embedded keyOrder.
type projectedOrder[T int | int64 | rune | byte | string] struct {
	*keyOrder
	cmp *keyCmp
	p   []T
}

func (s *projectedOrder[T]) Less(i, j int) bool {
	if a, b := s.p[i], s.p[j]; a != b {
		return a < b
	}
	return s.cmp.keys(s.decoded[i], s.decoded[j]) < 0
}

// Swap moves p with everything else keyOrder keeps in step. A projection
// left behind would pair every key with another key's sort token, which
// -- unlike a dropped decoded or vals -- would still produce output the
// sort itself calls sorted.
func (s *projectedOrder[T]) Swap(i, j int) {
	s.keyOrder.Swap(i, j)
	s.p[i], s.p[j] = s.p[j], s.p[i]
}

// projectMinKeys is the key count from which a projection is built, and
// it is a MEASUREMENT rather than a principle: below it the scan and the
// array it fills cost more than the comparisons they save.
//
// It cannot be read off BenchmarkSortMapKeys, because at four keys both
// of that benchmark's arms take the same path -- this constant is what
// decides which -- so the numbers below come from a throwaway harness
// that forced the projection at every count. ns per key, Apple M3,
// minimum of six runs, with and without it:
//
//	keys           2     4     8    16    64   256  1024
//	 1 int field
//	  general   46.0  33.1  35.8  42.8  54.5  73.3 102.2
//	  projected 52.7  36.2  32.7  31.7  32.9  35.5  42.4
//	 1 string field
//	  general   47.8  41.4  38.8  46.6  66.1  91.4 133.4
//	  projected 58.2  45.7  39.3  42.7  55.7  71.2  97.4
//
// EIGHT IS THE FIRST COUNT THAT IS NOT A LOSS, and it is the same eight
// for both field types. Four costs 9-10% and two costs 15-22%, which are
// the only gaps here bigger than the noise. What that buys is the two-
// to four-key map a shell actually ranges, left on the path it was
// already fastest on -- the same reason newKeyArena is not built below
// three keys.
const projectMinKeys = 8

// projectedOrderOf is the projected sort for these keys, or nil when they
// do not project and the general field-wise order has to run.
//
// THE TWO CONDITIONS ARE WHAT MAKE THE PROJECTION FAITHFUL, and both are
// checked over every key rather than assumed from the first:
//
//	one *StructType   keyCmp.keys declines outright on two of them, so a
//	                  projected sort that skipped keys could return an
//	                  order with the decline never recorded. Requiring one
//	                  type means the pairs that would have declared it are
//	                  exactly the pairs that still call keys.
//	one dynamic type  keyCmp.field compares the concrete types first and
//	  in field 0      declines when they differ. Ints and strings both
//	                  project, but an int against a string must not: fmt
//	                  orders that pair by which type was linked lower.
//
// A NIL KEY REFUSES THE PROJECTION rather than being given a token. It
// sorts before every other key, which no value of the field's type can be
// made to mean, and it has no field 0 to read in any case.
//
// THE KINDS THAT PROJECT are the integers and strings, which is narrower
// than keyCmp.field's own switch and deliberately so. A float would need
// cmp.Compare's NaN rule, and NaN breaks the != that the fast path is --
// two NaN tokens are unequal and neither is less, so Less would answer
// both ways for one pair and the sort would be free to produce anything.
// A bool discriminates two ways, so nearly every pair would tie and pay
// for the projection twice over. Both fall to the general comparator,
// which already answers for them.
//
// It reads the FIRST field only. fmtsort compares fields in order and
// stops at the first that differs, so field 0 settles most pairs of most
// maps; projecting further fields would cost another array and another
// scan to shorten a tail that is already rare.
func projectedOrderOf(pair *keyOrder, c *keyCmp) sort.Interface {
	if len(pair.keys) < projectMinKeys {
		return nil
	}
	sv := pair.decoded[0]
	// A zero-field struct cannot reach here with two distinct keys -- it
	// has one value -- but the read below indexes Vals, so it is checked
	// rather than argued. Every other key shares this one's type and so
	// its arity, which is the same premise keyCmp.keys ranges on.
	if sv == nil || len(sv.Vals) == 0 {
		return nil
	}
	switch sv.Vals[0].(type) {
	case int:
		return projectedBy[int](pair, c)
	case int64:
		return projectedBy[int64](pair, c)
	case rune: // int32
		return projectedBy[rune](pair, c)
	case byte: // uint8
		return projectedBy[byte](pair, c)
	case string:
		return projectedBy[string](pair, c)
	}
	return nil
}

// projectedBy builds the projection for one field type and wraps it, or
// returns nil the moment a key disagrees about its *StructType or about
// the type in field 0.
//
// The token is the FIELD'S OWN TYPE, not a widened one. Widening the
// integers into a single []int64 would collapse four instantiations into
// one, at the cost of a conversion per key and of an implied claim -- that
// every integer field orders the same way once widened -- which holds for
// these four and would quietly stop holding the day a uint64 field was
// added to the switch above.
//
// A PROJECTION THAT SEPARATES NOTHING IS REFUSED, which is the degenerate
// case rather than a tuned exception: when every key carries the same
// field 0 -- map[P]V keyed by P{Kind, Name} with one Kind in it -- no
// comparison is ever settled by p, every one of them pays for the array
// and then does the general comparison anyway, and the sort comes out
// slower than if nothing had been projected. The benchmark's tie10 row
// prices it with this check disabled: 27% at eight keys and 13% at
// sixty-four, against the general order. Seeing it costs one comparison
// per key inside a loop that is already touching every key, and it is the
// only shape where a projection can lose at all.
//
// FEWER TIES THAN THAT ARE LEFT ALONE. Two distinct values over a
// thousand keys still ties about half its comparisons, and half of a
// large win is still a win; there is no cheap way to count distinct
// values, and the all-equal case is the only one worth a check that comes
// free.
func projectedBy[T int | int64 | rune | byte | string](pair *keyOrder, c *keyCmp) sort.Interface {
	t := pair.decoded[0].Type
	p := make([]T, len(pair.decoded))
	same := true
	for i, sv := range pair.decoded {
		if sv == nil || sv.Type != t {
			return nil
		}
		v, ok := sv.Vals[0].(T)
		if !ok {
			return nil
		}
		p[i] = v
		same = same && v == p[0]
	}
	if same {
		return nil
	}
	return &projectedOrder[T]{keyOrder: pair, cmp: c, p: p}
}

// textOrder is the fallback both declining paths take: the keys ordered
// as the text they render to, which is what a struct-keyed map was
// ordered by before keyCmp existed and is still the only deterministic
// answer for a map fmt itself orders by an address.
//
// It does not embed keyOrder, because its two callers do not agree on
// what there is to keep in step: a declined struct-keyed map has decoded
// structs to move with the keys, and a declined map[any]V has only keys
// and the values pulled beside them. decoded is nil for the second, and
// Swap says so rather than making the struct path's own sort carry the
// check; vals is checked the same way, and for the same reason keyOrder
// checks it -- a map ranged by a script always has one, and the ordering
// tests do not.
//
// Ties -- two distinct keys with identical text, an int 1 and a string
// "1" -- keep whatever order the declined sort before this left them in,
// which is the map's own randomised one. That was true of the text order
// before this too: the sort was never stable.
type textOrder struct {
	keys    []reflect.Value
	vals    []reflect.Value
	decoded []*StructVal
	ord     [][]byte
}

func (s *textOrder) Len() int { return len(s.keys) }

func (s *textOrder) Less(i, j int) bool { return bytes.Compare(s.ord[i], s.ord[j]) < 0 }

func (s *textOrder) Swap(i, j int) {
	s.ord[i], s.ord[j] = s.ord[j], s.ord[i]
	s.keys[i], s.keys[j] = s.keys[j], s.keys[i]
	if s.decoded != nil {
		s.decoded[i], s.decoded[j] = s.decoded[j], s.decoded[i]
	}
	if s.vals != nil {
		s.vals[i], s.vals[j] = s.vals[j], s.vals[i]
	}
}

// pairedOrder sorts a map's keys with its VALUES held in step, for the
// maps that had to read both in one pass because their keys cannot look a
// value up again. See mapKeysAndVals for which those are.
//
// It exists because slices.SortFunc cannot move a second slice: it swaps
// the elements of the one slice it was given. sort.Interface can, so the
// paired path pays the one allocation that escaping into that interface
// costs -- and only that path pays it, which is why the keys-only sort
// was not simply replaced by this.
//
// cmp is the same comparator the keys-only path uses, taken from
// scalarKeyCmp or built by orderInterfaceKeys or orderCompositeKeys, so
// the two paths cannot drift into two different orders. It is named for
// the PAIRING rather than for the scalar keys it started out serving:
// every declinable key type reaches it too.
//
// The receivers are POINTERS so Less and Swap do not copy slice headers
// on every call of a sort's inner loop.
type pairedOrder struct {
	keys []reflect.Value
	vals []reflect.Value
	cmp  func(a, b reflect.Value) int
}

func (s *pairedOrder) Len() int { return len(s.keys) }

func (s *pairedOrder) Less(i, j int) bool { return s.cmp(s.keys[i], s.keys[j]) < 0 }

func (s *pairedOrder) Swap(i, j int) {
	s.keys[i], s.keys[j] = s.keys[j], s.keys[i]
	s.vals[i], s.vals[j] = s.vals[j], s.vals[i]
}

// ---- declarations & switch ----

func (in *Interp) evalDecl(env *Env, ds *ast.DeclStmt) error {
	gd, ok := ds.Decl.(*ast.GenDecl)
	if !ok {
		return in.errAt(ds, "unsupported declaration")
	}
	switch gd.Tok {
	case token.VAR, token.CONST:
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				return in.errAt(spec, "unsupported declaration")
			}
			// The declared type, resolved once for every name the spec
			// declares. With a value it is applied to the value -- before
			// this, `var x int = "s"` never resolved the type at all and
			// stored the string -- and either way it stays on the binding
			// so later assignments are held to it too.
			var typ *TypeDesc
			if vs.Type != nil {
				d, err := in.typeOf(env, vs.Type)
				if err != nil {
					return err
				}
				typ = &d
			}
			// A spec with values is bound by declareValues, which takes
			// the right side whole before binding any name (N-056).
			if len(vs.Values) > 0 {
				if err := in.declareValues(env, gd.Tok, vs, typ); err != nil {
					return err
				}
				continue
			}
			for _, name := range vs.Names {
				if typ == nil {
					return in.errAt(name, "declaration needs a type or a value")
				}
				if name.Name != "_" {
					// TypeDesc.Zero covers `var p P` and `var xs []P`
					// alike: a script struct zeroes to a fresh instance,
					// a container holding one to reflect's own zero.
					// Each name gets its own: `var a, b P` are two structs.
					env.DefineTyped(name.Name, copyOnStore(typ.Zero()), typ)
				}
			}
		}
		return nil
	case token.TYPE:
		for _, spec := range gd.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				return in.errAt(spec, "unsupported type declaration")
			}
			if err := in.declareType(env, ts); err != nil {
				return err
			}
		}
		return nil
	}
	return in.errAt(ds, "unsupported declaration "+gd.Tok.String())
}

// declareValues binds the names of a value spec that has values: `var x
// = 0`, `var a, b = 1, "s"`, `var n, err = strconv.Atoi(s)`, `const k =
// 3`. typ is the spec's declared type, resolved once by the caller, or
// nil.
//
// Which value each name gets follows Go's checker:
//
//	var a = g()          one name: single-value context (eval1), so a
//	                     (T, error) drops a nil error and aborts on a
//	                     live one; any other multi-value is Go's
//	                     "multiple-value g() ... in single-value context"
//	var a, b = x, y      pairwise: each value single-valued, likewise
//	var a, b = g()       one value for many names: exactly `a, b :=
//	                     g()`'s rules (assignRHS) -- the count check, the
//	                     declared-error drop, $(...)'s (string, error),
//	                     comma-ok on m[k] and x.(T)
//	var a, b, c = 1, 2   Go's arity check: "missing init expr for c"
//	var a = 1, 2         and "extra init expr 2"
//
// Before N-056 every name took eval1 of ITS OWN value, so the third form
// filled a through the single-value rule and failed on b with "needs a
// type or a value". A const spec never takes that form: a constant cannot
// come from a call, and Go reports `const a, b = 1` as a missing init
// expr, not as a count mismatch.
//
// The order is Go's, and :='s: every value is evaluated, converted to
// typ and typed before ANY of the spec's names is bound. The scope of a
// name declared in a function begins at the end of its VarSpec, so `var
// a, b = 1, a` reads the outer a and `var x, y = y, x` swaps from the
// outer pair. Binding name by name, as this used to, let the first name
// shadow what the later values read -- including inferredTypeIn, which
// looks up the binding an identifier names.
//
//	evaluate all ──► convert + type all ──► bind all
//	 (vals)          (vals in place, types)   (DefineTyped)
func (in *Interp) declareValues(env *Env, tok token.Token, vs *ast.ValueSpec, typ *TypeDesc) error {
	names, values := vs.Names, vs.Values
	l, r := len(names), len(values)

	// Go's arity check (types2's Checker.arity), before anything runs. r
	// == 1 with more names is left to the count check below for a var: it
	// may be one call with as many results.
	switch {
	case l < r:
		msg := "extra init expr"
		if t := initText(values[l]); t != "" {
			msg += " " + t
		}
		return in.errAt(values[l], msg)
	case l > r && (tok == token.CONST || r != 1):
		return in.errAt(names[r], "missing init expr for "+names[r].Name)
	}

	// The right side, whole. One name -- and so one value, after the
	// arity check -- is by far the common spec (`var x = 0`, in a loop
	// body as often as not), and it is answered into a stack array: the
	// []Value assignRHS builds would be an allocation per declaration
	// that the name-by-name loop this replaced never made.
	var one [1]Value
	var vals []Value
	if l == 1 {
		v, err := in.eval1(env, values[0])
		if err != nil {
			return err
		}
		one[0] = v
		vals = one[:]
	} else {
		// Pairwise (l == r) is assignRHS's list form, eval1 per value;
		// one value for many names is its single-expression form.
		var err error
		if vals, err = in.assignRHS(env, l, values); err != nil {
			return err
		}
		if len(vals) != l {
			return in.assignMismatch(l, values, len(vals))
		}
	}

	// Convert and type every value while the env still holds only what the
	// right side saw. The source of name i's value is values[i] pairwise,
	// and the one expression otherwise: that is where a conversion error
	// is placed. A call's result is not self-typed (see inferredType), so
	// a name filled from one of several results infers no type, as `v,
	// err := f()` infers none.
	pairwise := l == r
	var tbuf [4]*TypeDesc
	types := tbuf[:0]
	for i, name := range names {
		src := values[0]
		if pairwise {
			src = values[i]
		}
		v := vals[i]
		if typ != nil {
			if err := constantFits(src, v, typ.RT); err != nil {
				return in.wrapAt(src, err)
			}
			var err error
			if v, err = coerceField(*typ, v); err != nil {
				return in.wrapAt(src, err, "var", name.Name)
			}
			vals[i] = v
		}
		// `var b = a` with no type infers one the way := does.
		t := typ
		if t == nil && pairwise && name.Name != "_" {
			t = in.inferredTypeIn(env, src, v)
		}
		types = append(types, t)
	}

	for i, name := range names {
		if name.Name == "_" {
			continue
		}
		// `var b = a` stores, exactly as `b := a` does.
		env.DefineTyped(name.Name, copyOnStore(vals[i]), types[i])
	}
	return nil
}

// initText spells an initializer for "extra init expr", as Go names the
// expression it is placed at: a call as callText spells it, `$(...)` as
// the script wrote it rather than as the transform's __capture(n). It is
// "" where exprText has no rendering of its own, and the message then
// leans on its position alone.
func initText(e ast.Expr) string {
	if c, ok := e.(*ast.CallExpr); ok {
		if isCaptureCall(c) {
			return "$(...)"
		}
		return callText(c)
	}
	if t := exprText(e); t != "expression" {
		return t
	}
	return ""
}

func (in *Interp) evalSwitch(env *Env, n *ast.SwitchStmt) (control, error) {
	label := in.takeLabel() // before Init or Tag can run a loop; see evalFor
	// As with if: this scope carries `switch x := f(); x` and nothing
	// else, since a case expression cannot declare. The per-case body
	// scope in runCaseBody is a separate matter and stays -- a CaseClause
	// body is a bare statement list, so nothing else wraps it.
	scope := env
	if n.Init != nil {
		scope = NewEnv(env)
		if _, err := in.evalStmt(scope, n.Init); err != nil {
			return control{}, err
		}
	}
	var tag Value = true
	hasTag := n.Tag != nil
	if hasTag {
		var err error
		tag, err = in.eval1(scope, n.Tag)
		if err != nil {
			return control{}, err
		}
	}

	var deflt *ast.CaseClause
	for _, stmt := range n.Body.List {
		cc := stmt.(*ast.CaseClause)
		if cc.List == nil {
			deflt = cc
			continue
		}
		for _, ce := range cc.List {
			v, err := in.eval1(scope, ce)
			if err != nil {
				return control{}, err
			}
			match := false
			if hasTag {
				eq, err := in.binaryOp(ce, token.EQL, tag, v)
				if err != nil {
					return control{}, err
				}
				match = eq == true
			} else {
				b, ok := v.(bool)
				if !ok {
					return control{}, in.errAt(ce, "switch case must be bool")
				}
				match = b
			}
			if match {
				return in.runCasesFrom(scope, n.Body, cc, label)
			}
		}
	}
	if deflt != nil {
		return in.runCasesFrom(scope, n.Body, deflt, label)
	}
	return control{}, nil
}

// runCasesFrom runs the clause cc and, for as long as each one ends in
// `fallthrough`, the clause after it in SOURCE order -- which is Go's
// rule, and why the default clause, wherever it is written, falls into
// whatever follows it rather than being skipped.
func (in *Interp) runCasesFrom(env *Env, body *ast.BlockStmt, cc *ast.CaseClause, label string) (control, error) {
	i := 0
	for i < len(body.List) && body.List[i] != ast.Stmt(cc) {
		i++
	}
	for {
		cur := body.List[i].(*ast.CaseClause)
		ctl, err := in.runCaseBody(env, cur, label)
		if err != nil || ctl.kind != ctlFallthrough {
			return ctl, err
		}
		i++
		if i >= len(body.List) {
			return control{}, in.errAt(cur.Body[len(cur.Body)-1], "cannot fallthrough final case in switch")
		}
	}
}

// runCaseBody runs one case's statements. label is the enclosing switch's
// own label ("" if it has none), which decides whose a labeled break is.
//
// A `fallthrough` is recognised here, syntactically, as the clause's last
// statement, and reported as ctlFallthrough for runCasesFrom to act on.
// It is never evaluated as a statement: anywhere else -- mid-clause, in a
// loop body, in a type switch -- it is an error at evalStmt, so the
// control kind cannot leak out of the switch that owns it.
func (in *Interp) runCaseBody(env *Env, cc *ast.CaseClause, label string) (control, error) {
	scope := NewEnv(env)
	stmts := cc.Body
	falls := false
	if k := len(stmts); k > 0 {
		if br, ok := stmts[k-1].(*ast.BranchStmt); ok && br.Tok == token.FALLTHROUGH {
			stmts, falls = stmts[:k-1], true
		}
	}
	ctl, err := in.runClauseStmts(scope, stmts, label)
	if err == nil && falls && ctl.kind == ctlNone {
		return control{kind: ctlFallthrough}, nil
	}
	return ctl, err
}

// runClauseStmts runs a case body's statements in scope.
func (in *Interp) runClauseStmts(scope *Env, stmts []ast.Stmt, label string) (control, error) {
	for _, s := range stmts {
		ctl, err := in.evalStmt(scope, s)
		if err != nil {
			return control{}, err
		}
		switch ctl.kind {
		case ctlBreak:
			// A plain break, or one naming this switch, leaves the
			// switch. One naming an enclosing loop is that loop's: the
			// common `break outer` from inside a switch inside a loop.
			if ctl.passes(label) {
				return ctl, nil
			}
			return control{}, nil
		case ctlReturn, ctlContinue:
			return ctl, nil // continue is never a switch's to handle
		}
	}
	return control{}, nil
}

// stringOf renders a value for interpolation into shell words.
func stringOf(v Value) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
