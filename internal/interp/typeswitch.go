package interp

import (
	"go/ast"
	"go/token"
	"reflect"
)

// evalTypeSwitch runs `switch x := v.(type) { case T1, T2: ... }`.
//
// It was the construct a script most needed and could not write: the
// natural way to take apart json.Parse output, whose values are any
// (N-005). Each case's types are tested in source order with holdsType,
// the same test x.(T) applies, and `nil` matches a nil interface value.
//
// The bound variable follows Go's rule as far as grsh's dynamic values
// let it: in a clause naming one type it is that type's value, and
// otherwise (several types, or default) it is the switch value itself.
// Values carry their dynamic type here, so both are the same value; what
// differs is the binding's declared type, which a single-type clause
// gives so that the clause body is held to it (see Env.Assign).
//
// fallthrough is not permitted in a type switch, as in Go; runCaseBody
// would accept it, so it is refused here before any clause runs.
func (in *Interp) evalTypeSwitch(env *Env, n *ast.TypeSwitchStmt) (control, error) {
	label := in.takeLabel()
	scope := env
	if n.Init != nil {
		scope = NewEnv(env)
		if _, err := in.evalStmt(scope, n.Init); err != nil {
			return control{}, err
		}
	}

	// The guard is `v.(type)` or `x := v.(type)`.
	var bind string
	var guard ast.Expr
	switch a := n.Assign.(type) {
	case *ast.ExprStmt:
		guard = a.X
	case *ast.AssignStmt:
		if len(a.Lhs) != 1 || len(a.Rhs) != 1 || a.Tok != token.DEFINE {
			return control{}, in.errAt(a, "type switch guard must be x := v.(type)")
		}
		id, ok := a.Lhs[0].(*ast.Ident)
		if !ok {
			return control{}, in.errAt(a.Lhs[0], "type switch guard must bind an identifier")
		}
		bind, guard = id.Name, a.Rhs[0]
	default:
		return control{}, in.errAt(n.Assign, "unsupported type switch guard")
	}
	ta, ok := guard.(*ast.TypeAssertExpr)
	if !ok || ta.Type != nil {
		return control{}, in.errAt(guard, "type switch guard must be v.(type)")
	}
	v, err := in.eval1(scope, ta.X)
	if err != nil {
		return control{}, err
	}

	for _, st := range n.Body.List {
		cc := st.(*ast.CaseClause)
		if k := len(cc.Body); k > 0 {
			if br, ok := cc.Body[k-1].(*ast.BranchStmt); ok && br.Tok == token.FALLTHROUGH {
				return control{}, in.errAt(br, "cannot fallthrough in type switch")
			}
		}
	}

	var deflt *ast.CaseClause
	for _, st := range n.Body.List {
		cc := st.(*ast.CaseClause)
		if cc.List == nil {
			deflt = cc
			continue
		}
		for _, te := range cc.List {
			matched, desc, err := in.typeCaseMatches(scope, te, v)
			if err != nil {
				return control{}, err
			}
			if !matched {
				continue
			}
			// One type named: the binding has that type. Several, or the
			// nil case: it is the switch value, dynamically typed.
			var typ *TypeDesc
			if len(cc.List) == 1 && desc != nil {
				typ = scalarOrStruct(desc)
			}
			return in.runTypeCase(scope, cc, bind, v, typ, label)
		}
	}
	if deflt != nil {
		return in.runTypeCase(scope, deflt, bind, v, nil, label)
	}
	return control{}, nil
}

// typeCaseMatches tests one `case` type against v. desc is the resolved
// type, nil for the `nil` case.
func (in *Interp) typeCaseMatches(env *Env, te ast.Expr, v Value) (bool, *TypeDesc, error) {
	if id, ok := te.(*ast.Ident); ok && id.Name == "nil" {
		if _, shadowed := env.Get("nil"); !shadowed {
			return v == nil, nil, nil
		}
	}
	d, err := in.typeOf(env, te)
	if err != nil {
		return false, nil, err
	}
	return holdsType(v, d), &d, nil
}

// scalarOrStruct returns d as a binding's declared type when it is one
// bindings are held to (see inferredTypeIn), or nil.
func scalarOrStruct(d *TypeDesc) *TypeDesc {
	if d.IsStruct() {
		return d.ST.desc
	}
	// An interface case (`case error:`) leaves the binding dynamic, as
	// does any type whose zero is nil -- scalarDesc reads the type off a
	// value, and nil has none.
	if d.RT == nil || d.RT.Kind() == reflect.Interface {
		return nil
	}
	z := d.Zero()
	if z == nil {
		return nil
	}
	return scalarDesc(z)
}

// runTypeCase runs one clause with the guard's variable bound in a scope
// of its own -- each clause gets a fresh x, as in Go, so a clause that
// assigns to x does not change what the next switch sees.
func (in *Interp) runTypeCase(env *Env, cc *ast.CaseClause, bind string, v Value, typ *TypeDesc, label string) (control, error) {
	scope := env
	if bind != "" && bind != "_" {
		scope = NewEnv(env)
		scope.DefineTyped(bind, copyOnStore(v), typ)
	}
	return in.runCaseBody(scope, cc, label)
}
