package interp

import (
	"fmt"
	"go/ast"
	"reflect"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"

	"github.com/rohanthewiz/serr"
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
// SLICING IS WHERE IMMUTABILITY STOPS (N-049). Go's `a[1:3]` ALIASES a:
// `sort.Ints(a[:])` sorts a, and a write through the slice is a write to
// the array. A slice needs memory it can point into, and an interface's
// box is memory nothing may write. So slicing an array that lives in a
// location gives that location an OWNED box -- see "Owned boxes" below.
// A slice of an array that lives nowhere (a call's result; Go refuses to
// slice one) is still taken over a copy.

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
	out.Set(zeroStore(d.RT, d.ST))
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
//
// st is the struct type the zeros are built as, and it is what keeps a
// second interpreter in one process from building the FIRST one's struct
// (N-050; see structIn). Callers holding a TypeDesc pass its ST, which
// typeOf resolved in the current interpreter; callers holding only a
// storage type pass in.slotStruct(t). It is used only where it is stored
// in the slot's own minted type -- anything else, nil included, falls
// back to the type's registered owner, which is what zeroStore built
// before st existed.
func zeroStore(t reflect.Type, st *StructType) reflect.Value {
	if owner := storeOwnerOf(t); owner != nil {
		if st == nil || st.storeT != t {
			st = owner
		}
		return intoStore(st.newZero(), t)
	}
	if t.Kind() != reflect.Array || !arrayHoldsStructs(t) {
		return reflect.Zero(t)
	}
	out := reflect.New(t).Elem()
	for i := 0; i < t.Len(); i++ {
		out.Index(i).Set(zeroStore(t.Elem(), st))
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

// sliceOfArray is a[lo:hi] for an array value that lives in no location:
// a slice over a COPY of it, since its box is memory nothing may write.
func sliceOfArray(rv reflect.Value) reflect.Value {
	cp := reflect.New(rv.Type()).Elem()
	cp.Set(rv)
	return cp
}

// ---- Owned boxes (N-049) ----
//
// An array in an interface is a type word and a pointer to the array's
// memory. Everything above treats that memory as immutable, and reflect
// does too: reading a[i] out of a box it cannot address hands back an
// interface pointing INTO the box rather than a copy, which is why
// reading an [N]int costs no allocation.
//
// A slice that aliases an array has to write that memory. So slicing an
// array held in a location does this, once:
//
//	1. allocate fresh memory for the array and copy it in
//	2. build a box whose data word IS that memory (boxKeyArr's alias)
//	3. store the box back into the location, and record it here
//	4. hand the script a slice over the same memory
//
// The location now OWNS its box, and three rules keep everyone else from
// seeing the box change under them:
//
//	a store copies it       copyOnStore: `b := a` gets an unowned copy, so
//	                        no second location ever shares owned memory
//	a read copies out       indexing, ranging, or reading through a
//	                        pointer goes through addressable memory, and
//	                        reflect copies whatever it boxes from there
//	a write lands in place  `a[i] = v` and `a = [N]T{...}` write the
//	                        owned memory, so an outstanding slice sees them
//
// Every check is behind ownedArrays.n, so a script that never slices an
// array pays one atomic load where it pays anything at all.
//
// THE REGISTRY HOLDS NOTHING ALIVE. It is keyed by the memory's address,
// and each entry keeps a weak pointer to that memory. A live box keeps its
// memory, so a lookup that finds the weak pointer still answering with the
// same address has found this box's memory and nothing reused in its
// place; a cleanup drops the entry once the memory is gone. Only memory
// allocated in step 1 is ever recorded, so nothing shared -- reflect's
// zero value, a registry function's result, a box two names still share
// -- can ever be written in place.
//
// An array whose interface holds it DIRECTLY -- one pointer-shaped
// element, [1]*T or [1]map[K]V -- has no memory behind its box to alias,
// and keeps being sliced from a copy.

// ownedArrays records the boxes slicing made, by the address of their
// memory. n counts live entries: zero, the common case, answers every
// question with one atomic load.
//
// A plain map behind a mutex, not a sync.Map. The reads far outnumber
// the writes, which is sync.Map's case, but it was measured and lost: a
// lookup through its `any` key cost ~15ns against ~5ns for an uncontended
// lock around a map[uintptr], and a script's interpreter runs on one
// goroutine, so the lock is uncontended in practice.
var ownedArrays = struct {
	mu sync.Mutex
	m  map[uintptr]weak.Pointer[byte]
	n  atomic.Int64
}{m: map[uintptr]weak.Pointer[byte]{}}

// ownedEntry is what a cleanup needs to retire one entry; the weak pointer
// is kept so a cleanup that arrives after its address was recorded again
// leaves the new entry alone.
type ownedEntry struct {
	addr uintptr
	w    weak.Pointer[byte]
}

// dropOwnedArray is the cleanup for owned memory that died.
func dropOwnedArray(e ownedEntry) {
	ownedArrays.mu.Lock()
	if ownedArrays.m[e.addr] == e.w {
		delete(ownedArrays.m, e.addr)
		ownedArrays.n.Add(-1)
	}
	ownedArrays.mu.Unlock()
}

// ownedLookup finds the registry entry for v's memory. ok is false for a
// non-array, for an array held directly in its interface, and for every
// value at all while nothing is owned.
func ownedLookup(v Value) (t reflect.Type, data unsafe.Pointer, w weak.Pointer[byte], ok bool) {
	if ownedArrays.n.Load() == 0 || v == nil {
		return nil, nil, w, false
	}
	t = reflect.TypeOf(v)
	if t.Kind() != reflect.Array {
		return nil, nil, w, false
	}
	_, data = unboxKeyArr(v)
	if data == nil {
		return nil, nil, w, false
	}
	ownedArrays.mu.Lock()
	w, ok = ownedArrays.m[uintptr(data)]
	ownedArrays.mu.Unlock()
	if !ok {
		return nil, nil, w, false
	}
	return t, data, w, true
}

// ownedMem returns an addressable view of v's memory when v is an owned
// box -- VALIDATED, for a caller about to write that memory or hand a
// slice of it out. The weak pointer must still answer with the box's own
// address: an entry whose memory died answers nil, so a box that merely
// landed at a recycled address before its cleanup ran is never written.
func ownedMem(v Value) (reflect.Value, bool) {
	t, data, w, ok := ownedLookup(v)
	if !ok || unsafe.Pointer(w.Value()) != data {
		return reflect.Value{}, false
	}
	return reflect.NewAt(t, data).Elem(), true
}

// ownedView is ownedMem without the validation, for a caller that only
// COPIES out of the memory. A stale entry costs that caller a copy it did
// not need, never a wrong answer -- copying is always safe -- so the weak
// pointer, the dearest part of a lookup, is not consulted. The view is
// valid whatever the entry says, because the caller holds v and v holds
// the memory.
func ownedView(v Value) (reflect.Value, bool) {
	t, data, _, ok := ownedLookup(v)
	if !ok {
		return reflect.Value{}, false
	}
	return reflect.NewAt(t, data).Elem(), true
}

// ownArray gives array v an owned box: fresh memory holding a copy, a box
// aliasing it, and a registry entry. The memory comes back addressable for
// the caller to slice. ok is false for an array with no memory behind its
// box (directIface), which cannot be owned.
//
// The copy is SHALLOW on purpose. It replaces the box at the location the
// caller is about to store it into, so the old box is dropped there; an
// array of structs may share its *StructVals with that old box, as a
// plArrElem write's copy does, because no one else keeps it.
func ownArray(v Value) (box Value, mem reflect.Value, ok bool) {
	t := reflect.TypeOf(v)
	// A zero-size array has nothing to alias, and every zero-size
	// allocation shares one address -- which as a registry key would make
	// every [0]T in the program look owned.
	if t.Size() == 0 || directIface(t) {
		return nil, reflect.Value{}, false
	}
	p := reflect.New(t)
	p.Elem().Set(reflect.ValueOf(v))
	data := p.UnsafePointer()
	// The type word is v's own, so the box is exactly an [N]T; only the
	// data word is new.
	box = boxKeyArr(v, data)
	w := weak.Make((*byte)(data))
	// An entry left at this address by memory that died -- its cleanup
	// not yet run -- is replaced without being counted twice. That
	// cleanup will then find the new weak pointer and leave it alone.
	ownedArrays.mu.Lock()
	if _, replaced := ownedArrays.m[uintptr(data)]; !replaced {
		ownedArrays.n.Add(1)
	}
	ownedArrays.m[uintptr(data)] = w
	ownedArrays.mu.Unlock()
	runtime.AddCleanup((*byte)(data), dropOwnedArray, ownedEntry{uintptr(data), w})
	return box, p.Elem(), true
}

// copyOwned is copyOnStore for an owned box: the same array in fresh,
// unowned memory. One allocation -- the box aliases the copy rather than
// copying it a second time, as Interface on an addressable value would.
func copyOwned(v Value, mem reflect.Value) Value {
	p := reflect.New(mem.Type())
	p.Elem().Set(mem)
	return boxKeyArr(v, p.UnsafePointer())
}

// directIfaces caches directIface per array type.
var directIfaces sync.Map // reflect.Type -> bool

// directIface reports whether an interface holds a value of type t in its
// data word itself rather than pointing at it -- true for an array of one
// pointer-shaped element. Asked of the type's zero rather than worked out
// from the type, so it is the runtime's own answer: a zero held directly
// is a nil word, while a zero held indirectly points at storage.
func directIface(t reflect.Type) bool {
	if v, ok := directIfaces.Load(t); ok {
		return v.(bool)
	}
	_, data := unboxKeyArr(reflect.Zero(t).Interface())
	direct := data == nil
	directIfaces.Store(t, direct)
	return direct
}

// arrayMemAt returns addressable memory for the array at pl, so that a
// slice of it aliases the location: a slice element's own memory, an
// owned box's memory, or -- giving the location an owned box first -- a
// fresh one. Nested arrays are found inside their outermost array's
// memory, so `grid[1][:]` aliases grid. ok is false where Go has no
// location to alias (a value, a map entry) or the array cannot be owned.
func arrayMemAt(pl *place) (reflect.Value, bool, error) {
	switch pl.kind {
	case plDeref:
		return arrayMemAt(&pl.ptr.place)
	case plElem:
		// A slice element is already addressable memory, so a slice of
		// it aliases the backing array exactly as Go's does.
		return pl.rv, pl.rv.Kind() == reflect.Array, nil
	case plArrElem:
		outer, ok, err := arrayMemAt(pl.base)
		if err != nil || !ok {
			return reflect.Value{}, false, err
		}
		if pl.idx >= outer.Len() {
			return reflect.Value{}, false, serr.New(fmt.Sprintf("index out of range [%d] with length %d", pl.idx, outer.Len()))
		}
		el := outer.Index(pl.idx)
		return el, el.Kind() == reflect.Array, nil
	case plVar, plField, plCell:
		v, err := pl.load()
		if err != nil {
			return reflect.Value{}, false, err
		}
		if reflect.ValueOf(v).Kind() != reflect.Array {
			return reflect.Value{}, false, nil
		}
		if mem, ok := ownedMem(v); ok {
			return mem, true, nil
		}
		box, mem, ok := ownArray(v)
		if !ok {
			return reflect.Value{}, false, nil
		}
		// The location takes the owned box in place of the one it had.
		// store would coerce it to the declared type, which it already
		// is (coerceField hands a same-typed value back untouched), so
		// the box stored is the box the slice aliases.
		if err := pl.store(box); err != nil {
			return reflect.Value{}, false, err
		}
		return mem, true, nil
	}
	return reflect.Value{}, false, nil
}

// ownedMemAt is arrayMemAt without the side effect: the memory of the
// array at pl when its outermost array is already owned (or lives in a
// slice), for a write to land in place. ok false means write as before.
func ownedMemAt(pl *place) (reflect.Value, bool) {
	if ownedArrays.n.Load() == 0 {
		return reflect.Value{}, false
	}
	switch pl.kind {
	case plDeref:
		return ownedMemAt(&pl.ptr.place)
	case plArrElem:
		outer, ok := ownedMemAt(pl.base)
		if !ok || pl.idx >= outer.Len() {
			return reflect.Value{}, false
		}
		el := outer.Index(pl.idx)
		return el, el.Kind() == reflect.Array
	case plVar, plField, plCell:
		v, err := pl.load()
		if err != nil {
			return reflect.Value{}, false
		}
		return ownedMem(v)
	}
	return reflect.Value{}, false
}

// storeIntoOwned is Go's overwrite-in-place for a location whose old value
// a slice may alias. true means the store is done and the caller must not
// rebind; false means store v as usual.
//
//	array   old is an owned box of v's type: v's contents are written
//	        into it, and the location keeps the box -- true
//	struct  grsh REBINDS a struct variable rather than overwriting it, so
//	        v ADOPTS each owned array box of old's that it replaces, with
//	        v's contents written into it; then v is stored -- false
//
// So `sl := s.Arr[:]; s = P{Arr: x}` leaves sl looking at s.Arr, as Go's
// does. v must be a value the store site already copied -- every caller's
// is -- because adopting writes into v's fields.
func storeIntoOwned(old, v Value) bool {
	switch old.(type) {
	case int, string, float64, bool, nil:
		// What an ordinary assignment replaces, answered without asking
		// reflect anything: this runs on every assignment while a box is
		// owned anywhere.
		return false
	}
	if o, ok := old.(*StructVal); ok {
		nv, _ := v.(*StructVal)
		// Same storage type, not same *StructType: the rule coerceField
		// applies, and the one that holds when a container's zero struct
		// was built under another interpreter's declaration of the shape.
		if o != nil && nv != nil && o != nv && o.Type.storeT != nil && o.Type.storeT == nv.Type.storeT {
			for i := range min(len(o.Vals), len(nv.Vals)) {
				if storeIntoOwned(o.Vals[i], nv.Vals[i]) {
					nv.Vals[i] = o.Vals[i]
				}
			}
		}
		return false
	}
	mem, ok := ownedMem(old)
	if !ok || reflect.TypeOf(v) != mem.Type() {
		return false
	}
	mem.Set(reflect.ValueOf(v))
	return true
}

// unownedArray returns v ready to be KEPT by a reader: v itself, or a copy
// when v is an owned box whose memory a slice may still write. Range
// takes one for Go's range-over-a-copy, and a struct key's field for a
// key that must never change inside its map.
func unownedArray(v Value) Value {
	if mem, ok := ownedView(v); ok {
		return copyOwned(v, mem)
	}
	return v
}

// arrayElem reads element i of an array box for a reader that keeps it.
// From an owned box it reads through addressable memory, which reflect
// copies out of -- reading straight from the box would hand back an
// interface pointing into memory a slice can still write.
func arrayElem(box Value, rv reflect.Value, i int) Value {
	if mem, ok := ownedView(box); ok {
		return fromStore(mem.Index(i))
	}
	return fromStore(rv.Index(i))
}
