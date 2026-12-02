package interp

import (
	"fmt"
	"go/ast"
	"reflect"
	"sync"
)

// Fixed-size arrays (N-005).
//
// A script array is a native Go array: `[3]int` is a reflect.ArrayOf(3,
// int) held in an interface, exactly as a registry function returning a
// [32]byte hands one back. That buys Go's own behaviour for free where Go
// defines it by the type -- == compares element-wise, an array of
// comparable elements is a map key, fmt prints [1 2 3], `x.([3]int)` is
// exact -- and it is how every other value in the interpreter is held.
//
// VALUE SEMANTICS COME FROM IMMUTABILITY. An array in an interface is not
// addressable, so nothing can write into it: `a[0] = 1` copies the array,
// writes the copy, and stores the copy back through a's place (pointer.go,
// plArrElem). So two names may share one box safely -- `b := a` copies
// nothing, and a later write to either rebinds that one name to a new box.
// The same immutability makes `for i, v := range a` range over a copy, as
// Go's does, even if the body writes a.
//
// The exception is an array of STRUCTS, because a struct element is held
// as a *StructVal and a struct is mutated in place (`a[0].X = 1` writes
// the element's struct, which is how a field write has always worked).
// Two names sharing that box would share the structs. So copyOnStore
// copies such an array, element structs included, at every store -- the
// rule it already applies to a struct, one container out.
//
// Slicing is where the model shows. Go's `a[1:3]` ALIASES a: writes
// through the slice reach the array. A boxed array cannot be aliased, so
// slicing one copies it first: the slice reads correctly -- `sum[:]` of a
// hash, the overwhelmingly common use -- but a write through it does not
// reach the array. Documented in LANGUAGE.md.

// maxArrayBytes bounds what one array type may occupy. reflect.ArrayOf
// panics on a size the address space cannot hold, and allocating a
// gigabyte to back `var a [1 << 27]int` is not a script's intent either.
const maxArrayBytes = 1 << 30

// arrayTypeOf resolves [N]T. n is the length when the caller already knows
// it (a [...]T literal, which counts its own elements), or -1 to evaluate
// the length expression.
//
// Go requires the length to be a constant. grsh has no constants apart
// from bindings, so any integer expression is accepted; the price of that
// looseness is a reflect type minted per distinct length, which a
// constant would have bounded by the source and a computed `[n]int` in a
// loop does not. Every Go program grsh runs keeps the bound.
func (in *Interp) arrayTypeOf(env *Env, t *ast.ArrayType, n int) (TypeDesc, error) {
	if n < 0 {
		if _, ok := t.Len.(*ast.Ellipsis); ok {
			return TypeDesc{}, in.errAt(t, "invalid use of [...] array (outside a composite literal)")
		}
		v, err := in.eval1(env, t.Len)
		if err != nil {
			return TypeDesc{}, err
		}
		i, ok := toI64(v)
		if !ok {
			return TypeDesc{}, in.errAt(t.Len, fmt.Sprintf("array length must be an integer, got %s", valTypeName(v)))
		}
		if i < 0 {
			return TypeDesc{}, in.errAt(t.Len, fmt.Sprintf("invalid array length %d (negative)", i))
		}
		n = int(i)
	}
	el, err := in.typeOf(env, t.Elt)
	if err != nil {
		return TypeDesc{}, err
	}
	et := el.storeRT()
	if size := et.Size(); size > 0 && uint64(n) > maxArrayBytes/uint64(size) {
		return TypeDesc{}, in.errAt(t, fmt.Sprintf("array of %d %s is too large (over %d bytes)", n, el, maxArrayBytes))
	}
	// Built over the element's SLOT type, as a slice is: a [3]P holds P's
	// minted storage type, so [3]P and [3]Q are different types and the
	// element knows its struct even when nothing has been stored in it.
	return TypeDesc{RT: reflect.ArrayOf(n, et), ST: el.ST, el: inSlot(el)}, nil
}

// ellipsisLen is the length of a [...]T{...} literal: one past the
// highest index it sets, counting keyed elements (`[...]string{5: "x"}`
// has length 6) as Go does.
func (in *Interp) ellipsisLen(env *Env, n *ast.CompositeLit) (int, error) {
	pos, hi := 0, 0
	for _, el := range n.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			i, err := in.arrayIndexKey(env, kv.Key)
			if err != nil {
				return 0, err
			}
			pos = i
		}
		pos++
		hi = max(hi, pos)
	}
	return hi, nil
}

// arrayIndexKey evaluates the key of a keyed array element, `{2: x}`.
func (in *Interp) arrayIndexKey(env *Env, e ast.Expr) (int, error) {
	v, err := in.eval1(env, e)
	if err != nil {
		return 0, err
	}
	i, ok := toI64(v)
	if !ok || i < 0 {
		return 0, in.errAt(e, fmt.Sprintf("index %s must be a non-negative integer", exprText(e)))
	}
	return int(i), nil
}

// arrayComposite builds [N]T{...}: positional elements in order, keyed
// ones (`{3: x}`) at their index -- after which positional ones carry on
// from there, as in Go -- and every element not mentioned at its zero.
func (in *Interp) arrayComposite(env *Env, d TypeDesc, n *ast.CompositeLit) (Value, error) {
	out := reflect.New(d.RT).Elem()
	// Start from the type's zero rather than reflect's: an unmentioned
	// struct element must be a struct, not a nil (see zeroStore).
	out.Set(zeroStore(d.RT))
	elem := d.Elem()
	pos := 0
	seen := make(map[int]bool, len(n.Elts))
	for _, el := range n.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok {
			i, err := in.arrayIndexKey(env, kv.Key)
			if err != nil {
				return nil, err
			}
			pos, el = i, kv.Value
		}
		if pos >= d.RT.Len() {
			return nil, in.errAt(el, fmt.Sprintf("index %d out of bounds [0:%d]", pos, d.RT.Len()))
		}
		if seen[pos] {
			return nil, in.errAt(el, fmt.Sprintf("duplicate index %d in array literal", pos))
		}
		seen[pos] = true
		v, err := in.elidedElem(env, el, elem)
		if err != nil {
			return nil, err
		}
		ev, cerr := convertTo(copyOnStore(v), elem.RT)
		if cerr != nil {
			return nil, in.wrapAt(el, cerr)
		}
		out.Index(pos).Set(ev)
		pos++
	}
	return out.Interface(), nil
}

// structArrays caches, per array type, whether the array holds script
// structs at any depth of nested arrays -- the one question copyOnStore
// asks of an array on every store. Keyed by type, so a [3]int pays one
// lookup to learn it never needs copying.
var structArrays sync.Map // reflect.Type -> bool

// arrayHoldsStructs reports whether an array of type t has struct
// elements, directly or through nested arrays. A slice or map element
// does not count: those are references, and a Go copy of the array
// shares them too.
func arrayHoldsStructs(t reflect.Type) bool {
	if v, ok := structArrays.Load(t); ok {
		return v.(bool)
	}
	holds := false
	for et := t.Elem(); ; et = et.Elem() {
		if storeOwnerOf(et) != nil || et == structValType {
			holds = true
			break
		}
		if et.Kind() != reflect.Array {
			break
		}
	}
	structArrays.Store(t, holds)
	return holds
}

// valueHoldsStructArray is arrayHoldsStructs for a value in hand.
func valueHoldsStructArray(v Value) bool {
	t := reflect.TypeOf(v)
	return t != nil && t.Kind() == reflect.Array && arrayHoldsStructs(t)
}

// copyArray duplicates an array of structs at Go's copy depth: every
// struct element, and every nested array of them, gets its own copy;
// anything else in it is shared as a Go copy shares it.
func copyArray(rv reflect.Value) reflect.Value {
	cp := reflect.New(rv.Type()).Elem()
	et := rv.Type().Elem()
	for i := 0; i < rv.Len(); i++ {
		e := rv.Index(i)
		switch {
		case storeOwnerOf(et) != nil:
			sv, _ := fromStore(e).(*StructVal)
			if sv != nil {
				sv = sv.copyStruct()
			}
			cp.Index(i).Set(intoStore(sv, et))
		case et.Kind() == reflect.Array && arrayHoldsStructs(et):
			cp.Index(i).Set(copyArray(e))
		default:
			cp.Index(i).Set(e)
		}
	}
	return cp
}

// zeroStore is reflect.Zero for a storage type, repaired for script
// structs at any depth of arrays: Go's zero [2]P is two zero P's, and
// reflect's would be two nil pointers that fail on the first field
// access. Every other type is reflect's own zero, which is Go's.
//
// It answers in STORAGE form -- a struct as its minted slot type -- so
// the result can be Set into a container slot; TypeDesc.Zero and
// zeroInSlot turn a bare struct back into the *StructVal a script holds.
func zeroStore(t reflect.Type) reflect.Value {
	if st := storeOwnerOf(t); st != nil {
		return intoStore(st.newZero(), t)
	}
	if t.Kind() != reflect.Array || !arrayHoldsStructs(t) {
		return reflect.Zero(t)
	}
	out := reflect.New(t).Elem()
	for i := 0; i < t.Len(); i++ {
		out.Index(i).Set(zeroStore(t.Elem()))
	}
	return out
}

// needsZeroFill reports whether a container slot of type t must be
// filled with zeroStore rather than left at reflect's zero: a struct, or
// an array of them. make([]P, n) and make([][2]P, n) both ask.
func needsZeroFill(t reflect.Type) bool {
	return storeOwnerOf(t) != nil || (t.Kind() == reflect.Array && arrayHoldsStructs(t))
}

// arraysEqual is == on two arrays of structs: element-wise under struct
// equality, since Go's own == on the storage would compare the struct
// pointers. Arrays of anything else never come here -- Go's == on them is
// already the answer.
func (in *Interp) arraysEqual(n ast.Node, x, y reflect.Value) (bool, error) {
	if x.Type() != y.Type() {
		return false, nil
	}
	for i := 0; i < x.Len(); i++ {
		eq, err := in.valuesEqual(n, fromStore(x.Index(i)), fromStore(y.Index(i)))
		if err != nil || !eq {
			return false, err
		}
	}
	return true, nil
}

// sliceOfArray is a[lo:hi] for an array value: a slice over a COPY of
// the array, since the array itself is an immutable box with no memory a
// slice could alias. See the package note above.
func sliceOfArray(rv reflect.Value) reflect.Value {
	cp := reflect.New(rv.Type()).Elem()
	cp.Set(rv)
	return cp
}
