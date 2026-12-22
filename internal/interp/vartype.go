package interp

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"sync"

	"github.com/rohanthewiz/serr"
)

// Declared types on variables.
//
// Go gives every variable a static type and converts -- or refuses --
// whatever is stored in it. grsh evaluates without static types, so
// before this a variable was whatever it last held: `var x int = "s"`
// stored the string, `x := 1; x = "str"` rebound x as a string, and
// `var d time.Duration = 5` held a plain int that printed as `5`, not
// `5ns`. Struct fields were already held to their type (coerceField);
// variables now are too, by the same function, so the three store sites
// -- a declaration, an assignment, a field write -- agree on one rule.
//
// Where a binding's type comes from:
//
//	var x T [= v]          T, always
//	var x = v / x := v     the value's own type, when the expression is
//	                       one whose type IS its value's (inferredType)
//	func f(x T)            T, for a scalar or struct T (paramType)
//
// Anything else stays dynamically typed, as every binding used to be.
// That is the conservative direction on purpose: holding a variable to
// the wrong type rejects a valid program, and holding it to none merely
// keeps the old looseness.

// constantFits refuses `var i8 int8 = 200`. Go rejects an untyped
// constant that overflows the type it is given; grsh's store-time
// conversion wraps instead (as runtime arithmetic must: i8++ at 127 is
// -128), so a LITERAL is checked before it gets that far. Only a literal,
// because only there does grsh know the value is a constant.
func constantFits(e ast.Expr, v Value, rt reflect.Type) error {
	// A signed literal is a unary expression over one: -1 is not a
	// BasicLit, and is exactly the constant `var u uint = -1` must refuse.
	x := unparen(e)
	spelled := ""
	if u, ok := x.(*ast.UnaryExpr); ok && (u.Op == token.SUB || u.Op == token.ADD) {
		x, spelled = unparen(u.X), u.Op.String()
	}
	lit, ok := x.(*ast.BasicLit)
	if !ok || rt == nil || (lit.Kind != token.INT && lit.Kind != token.CHAR) {
		return nil
	}
	spelled += lit.Value
	i, ok := toI64(v)
	if !ok {
		return nil
	}
	z := reflect.Zero(rt)
	switch {
	case z.CanInt():
		if z.OverflowInt(i) {
			return serr.New(fmt.Sprintf("constant %s overflows %s", spelled, rt))
		}
	case z.CanUint():
		if i < 0 || z.OverflowUint(uint64(i)) {
			return serr.New(fmt.Sprintf("constant %s overflows %s", spelled, rt))
		}
	}
	return nil
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// inferredTypeIn is the type `x := e` gives x, or nil to leave x
// dynamically typed.
//
// It answers only for expressions whose static type is their value's
// dynamic type, which grsh can know without a type checker:
//
//	1, "s", 2.5, 'r'            a literal
//	T(x)                        a conversion to a known type
//	pkg.F(x)                    a registry function whose result type
//	                            is concrete (strings.ToUpper, time.Since)
//	a + b, -a, a < b, !a        an operator (its result is concrete:
//	                            Go has no arithmetic on interfaces)
//	P{...}                      a struct literal
//	&x, &P{...}                 an address: *T, T read off the target
//	y                           a variable that already has a type
//
// and never for a call, an index or a field read, where the static type
// may be an interface the dynamic value merely implements: `v :=
// data["k"]` on a map[string]any holds a float64 today and may be asked
// to hold a string tomorrow, and refusing that would reject valid Go.
//
// The type recorded is also limited to scalars and structs. A container
// type would make a later assignment CONVERT through convertTo, which
// copies a slice element by element -- correct for Go's assignability
// but a silent break of aliasing where none was asked for.
func (in *Interp) inferredTypeIn(env *Env, e ast.Expr, v Value) *TypeDesc {
	if v == nil {
		return nil
	}
	switch x := unparen(e).(type) {
	case *ast.BasicLit, *ast.BinaryExpr, *ast.CompositeLit:
	case *ast.UnaryExpr:
		if x.Op == token.AND {
			// `p := &x` makes p a *T, so `p = 5` and `p = &s` of another
			// type are refused as Go refuses them. Unlike a container's,
			// a pointer's declared type never converts what is stored --
			// coercePointer only checks -- so holding p to it aliases
			// nothing, which is the reason containers are left out below.
			if p, ok := v.(*Pointer); ok && p != nil {
				if el, ok := p.elemDesc(); ok {
					return &TypeDesc{RT: pointerType, el: &el}
				}
			}
			return nil
		}
		if x.Op == token.ARROW {
			return nil
		}
	case *ast.CallExpr:
		if !in.selfTypedCall(env, x) {
			return nil
		}
	case *ast.Ident:
		return env.typeOfBinding(x.Name)
	default:
		return nil
	}
	return scalarDesc(v)
}

// selfTypedCall reports whether call's result has a static type equal to
// its dynamic one: T(x) for a type grsh knows by name -- int(x),
// float32(x), time.Duration(x) -- or a registry function whose (first)
// result type is not an interface. A name the script has rebound is an
// ordinary call, by the same shadowing rule evalCall applies, and so is
// anything returning `any` or `error`.
func (in *Interp) selfTypedCall(env *Env, call *ast.CallExpr) bool {
	switch f := unparen(call.Fun).(type) {
	case *ast.Ident:
		if _, shadowed := env.Get(f.Name); shadowed {
			return false
		}
		_, ok := typeIdents[f.Name]
		return ok
	case *ast.SelectorExpr:
		pkg, ok := f.X.(*ast.Ident)
		if !ok {
			return false
		}
		if _, bound := env.Get(pkg.Name); bound {
			return false // a method call on a value: result type unknown here
		}
		sym, ok := in.lookupPkg(pkg.Name, f.Sel.Name)
		if !ok {
			return false
		}
		if _, isType := sym.(reflect.Type); isType {
			return true
		}
		ft := reflect.TypeOf(sym)
		return ft.Kind() == reflect.Func && ft.NumOut() > 0 && ft.Out(0).Kind() != reflect.Interface
	}
	return false
}

// scalarDescs interns the descriptor for each scalar type a binding is
// inferred to have. The predeclared ones are fixed and few; a named type
// (time.Duration) is added on first sight. Interned so that `i := 0` at
// the top of a loop costs a lookup and not an allocation.
var scalarDescs sync.Map // reflect.Type -> *TypeDesc

// scalarDesc returns the declared type for a binding that holds v, or nil
// when v's type is not one a binding is inferred to have (see
// inferredTypeIn for why containers are left out).
func scalarDesc(v Value) *TypeDesc {
	if sv, ok := v.(*StructVal); ok {
		if sv == nil {
			return nil
		}
		return sv.Type.desc
	}
	rt := reflect.TypeOf(v)
	switch rt.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64:
	default:
		return nil
	}
	return internScalar(rt)
}

// internScalar returns the one descriptor for scalar type rt.
func internScalar(rt reflect.Type) *TypeDesc {
	if d, ok := scalarDescs.Load(rt); ok {
		return d.(*TypeDesc)
	}
	d, _ := scalarDescs.LoadOrStore(rt, &TypeDesc{RT: rt})
	return d.(*TypeDesc)
}
