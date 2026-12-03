package interp

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"unsafe"
	"weak"

	"github.com/rohanthewiz/serr"
)

// Pointers and places (N-005).
//
// A Go pointer is the address of one storage location. grsh has no
// addresses -- a variable is a slot in a scope's binding slice, a slice
// element lives behind reflect, an array is an immutable box inside an
// interface -- so a script pointer is instead a DESCRIPTION of a location
// that can be read and written: a place.
//
//	&x          the binding x in the scope that declares it
//	&xs[i]      element i of the slice's backing array (aliased, as Go's)
//	&s.F        field F of whatever struct lives at s's place
//	&arr[i]     element i of whatever array lives at arr's place
//	&P{...}     a fresh anonymous cell, as are new(T) and a temporary
//	            receiver
//	*p          the place p describes
//
// The same machinery serves assignment. `arr[i] = v` cannot write into
// the array -- a [N]T held in an interface is not addressable -- so it
// copies the array, changes the copy, and stores the copy back through the
// array's OWN place, which may itself be a field, an element of another
// array, or a pointer's target. That cascade is what makes
// `grid[1][2] = 5` and `s.Cells[4] = 1` work at any depth.
//
// WHY A PLACE IS A PATH AND NOT A SNAPSHOT. A struct field place could
// simply hold the *StructVal it was taken from, and for an immediate
// write it does (see snapshot below). A POINTER cannot: Go's `p := &s.F;
// s = P{F: 9}` makes *p read 9, because s is overwritten in place, while
// grsh's `s = ...` rebinds s to a fresh *StructVal. So a pointer's field
// place re-reads its base each time, and follows the rebinding. The rule
// that falls out:
//
//	a REFERENCE the path passes through (a slice, a pointer) is captured
//	BY VALUE when the place is taken -- as Go evaluates p in &p.F once;
//	a VALUE the path passes through (a variable, a struct, an array) is
//	re-read through its own place on every access.
//
// Pointers to a variable are CANONICAL: &x hands back the same *Pointer
// every time (Env.ptrs), so `&x == &x` and a map keyed by `&x` behave as
// Go's do with no help. A pointer from &P{...} or new is its own cell and
// so is canonical by construction. Element and field pointers are built
// fresh per `&`; == compares them by location (samePlace), and a map key
// is made canonical where it crosses into the map (asKey, below).

// pointerType is the single storage type every script pointer erases to,
// whatever it points at. A TypeDesc for `*T` carries T in el.
var pointerType = reflect.TypeFor[*Pointer]()

// placeKind says which of the location shapes a place is.
type placeKind uint8

// mapDepth is place.inMap: whether, and how deep, a place lies inside a
// map entry's value.
type mapDepth uint8

const (
	notInMap  mapDepth = iota
	mapField           // a field of the struct the entry holds: m[k].X
	mapDeeper          // anything further in: m[k].I.X, m[k][0], m[k][0].X
)

const (
	// plCell: the value lives in the place itself -- the anonymous
	// variable &P{...}, new(T) and a non-addressable receiver allocate.
	plCell placeKind = iota
	// plVar: binding idx of scope. A binding never moves to another index
	// (a scope only appends), so the pair stays valid as the scope grows.
	plVar
	// plElem: an addressable reflect element -- a slice element, which
	// aliases the backing array exactly as Go's &xs[i] does.
	plElem
	// plField: field idx of a script struct, either of sv itself (a
	// snapshot, for an immediate write) or of whatever struct base holds
	// (a path, for a pointer).
	plField
	// plArrElem: element idx of the array that base holds.
	plArrElem
	// plMapEntry: m[key]. Write-back only -- Go has no &m[k] -- so it is
	// never handed to a script.
	plMapEntry
	// plValue: a value with no location (a call's result, a literal). It
	// reads, and refuses a write.
	plValue
	// plDeref: *p -- whatever ptr points at. A forwarding kind rather
	// than a copy of ptr's place, because a cell's value lives IN its
	// place: a copy would take the write and the cell would never see it.
	plDeref
	// plStruct: the struct sv itself, for a method receiver that is not a
	// variable (`items[i].Bump()`, `s.In.Bump()`). Every location owns its
	// struct (copyOnStore), so the *StructVal in hand IS that location's
	// memory: a field write lands in it, and storing a whole struct
	// copies the fields INTO it, as Go overwrites the location. Reading it
	// costs nothing, where an element place reads back through reflect on
	// every access. What it does not follow is the slot being given a new
	// struct later -- `items[i] = P{}` -- which only matters to a method
	// that keeps its receiver; declined as N-063 (Next list, Non-goals),
	// because a slot place here costs every element method call.
	plStruct
)

// place is one assignable location. It is a value type so that resolving
// the target of an ordinary assignment allocates nothing; only a place
// that must outlive the statement (inside a Pointer) or a path base
// reaches the heap.
type place struct {
	kind placeKind
	// inMap marks a place Go cannot assign through because it lies INSIDE
	// a map entry's value: a field of the struct m[k] holds (`m[k].X`,
	// `m[k].In.X`) or an element of the array it holds (`m[k][0]`), with
	// no pointer between the entry and the place (N-052). A map entry
	// itself is storable -- `m[k] = v` -- but its value is a copy in Go,
	// not a location, so what lies inside it is not one either. store and
	// addressOf refuse such a place with Go's own messages. It sits in the
	// padding after kind, so it costs a place nothing.
	//
	// The value is how deep: mapField for a field of the entry's struct
	// itself, mapDeeper for anything further in. The two only differ in
	// Go's wording -- `m[k].X` is a "struct field ... in map", `m[k].I.X`
	// and `m[k][0]` are "neither addressable nor a map index expression".
	inMap mapDepth
	idx   int           // plVar: binding index; plField: field; plArrElem: element
	scope *Env          // plVar
	cell  Value         // plCell: the pointee; plValue: the value
	typ   *TypeDesc     // plCell: the declared pointee type, held on store like a binding's
	rv    reflect.Value // plElem: the element; plMapEntry: the map
	key   reflect.Value // plMapEntry: the converted key
	sv    *StructVal    // plField, snapshot form: the struct itself
	st    *StructType   // plField, path form: the type idx is a field of; plMapEntry: a miss's struct (zeroInSlotAs)
	base  *place        // plField (path form), plArrElem: where the container lives
	ptr   *Pointer      // plDeref: the pointer followed
	node  ast.Node      // what the script wrote, for "cannot assign to" messages
}

// Pointer is a script pointer value: a place the script can hold, copy,
// compare, and dereference. It is always used as *Pointer, and a nil
// *Pointer is the nil pointer `var p *P` starts as.
//
// It deliberately has ONE exported method, String, and is never embedded
// in a minted type, so the promotion trap store.go describes cannot reach
// it.
type Pointer struct {
	place
}

// newCell returns a pointer to a fresh anonymous variable holding v.
func newCell(v Value, typ *TypeDesc) *Pointer {
	return &Pointer{place{kind: plCell, cell: v, typ: typ}}
}

// errNilDeref is Go's own runtime message, so a script that recovers it
// reads what a Go program would.
const errNilDeref = "invalid memory address or nil pointer dereference"

// load reads the location.
func (pl *place) load() (Value, error) {
	switch pl.kind {
	case plCell, plValue:
		return pl.cell, nil
	case plVar:
		return pl.scope.vars[pl.idx].val, nil
	case plElem:
		return fromStore(pl.rv), nil
	case plField:
		sv, err := pl.structAt()
		if err != nil {
			return nil, err
		}
		return sv.Vals[pl.idx], nil
	case plArrElem:
		// From an owned box, read through its memory so the value read
		// is a copy rather than a window a slice can still write.
		if mem, ok := ownedMemAt(pl.base); ok && pl.idx < mem.Len() {
			return fromStore(mem.Index(pl.idx)), nil
		}
		arr, err := pl.arrayAt()
		if err != nil {
			return nil, err
		}
		return fromStore(arr.Index(pl.idx)), nil
	case plMapEntry:
		out := pl.rv.MapIndex(pl.key)
		if !out.IsValid() {
			// pl.st is this interpreter's struct for the map's value
			// slots, recorded by placeOf: a place has no interpreter of
			// its own to resolve one with (N-050).
			return zeroInSlotAs(pl.rv.Type().Elem(), pl.st), nil
		}
		return fromStore(out), nil
	case plDeref:
		return pl.ptr.load()
	case plStruct:
		return pl.sv, nil
	}
	return nil, serr.New("grsh: unknown place kind")
}

// store writes v to the location. v has already been copied by the
// caller's store site (copyOnStore); every kind applies the conversion its
// location would apply to any other write -- a binding's declared type, a
// field's type, a container slot's element type -- so a write through a
// pointer is held to exactly what a direct write is.
func (pl *place) store(v Value) error {
	if pl.inMap != notInMap {
		return pl.notAssignable()
	}
	switch pl.kind {
	case plCell:
		if pl.typ != nil {
			cv, err := coerceField(*pl.typ, v)
			if err != nil {
				return err
			}
			v = cv
		}
		// An array a slice aliases is overwritten in place (array.go);
		// the same holds at a binding and a field below.
		if ownedArrays.n.Load() != 0 && storeIntoOwned(pl.cell, v) {
			return nil
		}
		pl.cell = v
		return nil
	case plVar:
		b := &pl.scope.vars[pl.idx]
		if b.typ != nil {
			cv, err := coerceField(*b.typ, v)
			if err != nil {
				return err
			}
			v = cv
		}
		if ownedArrays.n.Load() != 0 && storeIntoOwned(b.val, v) {
			return nil
		}
		b.val = v
		return nil
	case plElem:
		// A struct replacing the element adopts its predecessor's sliced
		// array boxes (array.go, storeIntoOwned); so does one replacing an
		// array's element below.
		if ownedArrays.n.Load() != 0 {
			storeIntoOwned(fromStore(pl.rv), v)
		}
		ev, err := convertTo(v, pl.rv.Type())
		if err != nil {
			return err
		}
		pl.rv.Set(ev)
		return nil
	case plField:
		sv, err := pl.structAt()
		if err != nil {
			return err
		}
		fv, err := coerceField(sv.Type.FieldTypes[pl.idx], v)
		if err != nil {
			return serr.Wrap(err, "field", sv.Type.Name+"."+sv.Type.Fields[pl.idx])
		}
		if ownedArrays.n.Load() != 0 && storeIntoOwned(sv.Vals[pl.idx], fv) {
			return nil
		}
		sv.Vals[pl.idx] = fv
		return nil
	case plArrElem:
		// An OWNED box is written in place, so a slice of the array sees
		// the write as Go's does (array.go). Bounds are checked against
		// the memory in hand: the base may hold a shorter array by now.
		if mem, ok := ownedMemAt(pl.base); ok {
			if pl.idx >= mem.Len() {
				return serr.New(fmt.Sprintf("index out of range [%d] with length %d", pl.idx, mem.Len()))
			}
			storeIntoOwned(fromStore(mem.Index(pl.idx)), v)
			ev, err := convertTo(v, mem.Type().Elem())
			if err != nil {
				return err
			}
			mem.Index(pl.idx).Set(ev)
			return nil
		}
		// COPY, MODIFY, REBIND. The array in hand is an interface's box
		// and cannot be written; a copy can, and storing the copy back
		// through the array's own place is the write. The old box is
		// dropped by that store, so sharing its struct elements with the
		// copy (Set copies their pointers) aliases nothing anyone keeps.
		arr, err := pl.arrayAt()
		if err != nil {
			return err
		}
		cp := reflect.New(arr.Type()).Elem()
		cp.Set(arr)
		if ownedArrays.n.Load() != 0 {
			storeIntoOwned(fromStore(arr.Index(pl.idx)), v)
		}
		ev, err := convertTo(v, arr.Type().Elem())
		if err != nil {
			return err
		}
		cp.Index(pl.idx).Set(ev)
		return pl.base.store(cp.Interface())
	case plMapEntry:
		if pl.rv.IsNil() {
			return serr.New("assignment to entry in nil map (use make or a literal first)")
		}
		ev, err := convertTo(v, pl.rv.Type().Elem())
		if err != nil {
			return err
		}
		pl.rv.SetMapIndex(pl.key, ev)
		return nil
	case plValue:
		return serr.New("cannot assign to " + exprText(pl.node) + " (it is a value, not a variable)")
	case plDeref:
		return pl.ptr.store(v)
	case plStruct:
		// Overwrite in place. v is already a copy of its own (the store
		// site copied it), so its field values can be taken as they are.
		cv, err := coerceField(*pl.sv.Type.desc, v)
		if err != nil {
			return err
		}
		nv, _ := cv.(*StructVal)
		if nv == nil {
			return serr.New("cannot store nil into a " + pl.sv.Type.Name)
		}
		if ownedArrays.n.Load() != 0 {
			// Field by field, so an array field a slice aliases is
			// overwritten in place rather than replaced (array.go).
			for i, fv := range nv.Vals[:min(len(nv.Vals), len(pl.sv.Vals))] {
				if !storeIntoOwned(pl.sv.Vals[i], fv) {
					pl.sv.Vals[i] = fv
				}
			}
			return nil
		}
		copy(pl.sv.Vals, nv.Vals)
		return nil
	}
	return serr.New("grsh: unknown place kind")
}

// structAt is the struct a field place reads into. The path form re-reads
// its base and checks the struct there is still of the type the field
// index was taken against: a dynamically typed variable can be rebound to
// a different struct, and indexing that one by the old position would
// read the wrong field.
func (pl *place) structAt() (*StructVal, error) {
	if pl.sv != nil {
		return pl.sv, nil
	}
	v, err := pl.base.load()
	if err != nil {
		return nil, err
	}
	sv, ok := v.(*StructVal)
	if !ok || sv == nil {
		return nil, serr.New(errNilDeref)
	}
	if sv.Type != pl.st {
		return nil, serr.New(fmt.Sprintf("the pointer's struct is now a %s, not the %s it was taken from", sv.Type.Name, pl.st.Name))
	}
	return sv, nil
}

// arrayAt is the array an element place reads into, re-read through its
// base and bounds-checked again: the base may hold a different array --
// even a different length, for a dynamically typed variable -- by now.
func (pl *place) arrayAt() (reflect.Value, error) {
	v, err := pl.base.load()
	if err != nil {
		return reflect.Value{}, err
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Array {
		return reflect.Value{}, serr.New("the pointer's array is now a " + valTypeName(v))
	}
	if pl.idx >= rv.Len() {
		return reflect.Value{}, serr.New(fmt.Sprintf("index out of range [%d] with length %d", pl.idx, rv.Len()))
	}
	return rv, nil
}

// samePlace is pointer equality: do a and b name the same storage?
//
// Canonical pointers -- cells, variables -- are equal exactly when they
// are the same *Pointer, which the first line answers. The rest compare
// by what they lead to, as Go's addresses would: a slice element by its
// address, a field or array element by its base and position.
func samePlace(a, b *place) bool {
	// *p names what p names, so a forwarding place compares as its target.
	for a != nil && a.kind == plDeref {
		a = &a.ptr.place
	}
	for b != nil && b.kind == plDeref {
		b = &b.ptr.place
	}
	if a == b {
		return true
	}
	if a == nil || b == nil || a.kind != b.kind {
		return false
	}
	switch a.kind {
	case plVar:
		return a.scope == b.scope && a.idx == b.idx
	case plElem:
		return a.rv.Type() == b.rv.Type() && a.rv.Addr().UnsafePointer() == b.rv.Addr().UnsafePointer()
	case plField:
		if a.idx != b.idx {
			return false
		}
		if a.sv != nil || b.sv != nil {
			sa, ea := a.structAt()
			sb, eb := b.structAt()
			return ea == nil && eb == nil && sa == sb
		}
		return samePlace(a.base, b.base)
	case plArrElem:
		return a.idx == b.idx && samePlace(a.base, b.base)
	case plStruct:
		return a.sv == b.sv
	}
	// A cell is equal only to itself, which the identity check above
	// already answered.
	return false
}

// ---- pointers as map keys (N-049) ----
//
// Go hashes a pointer key by its address, so `seen[&nodes[i]]` written
// twice is one entry. A grsh map hashes a *Pointer by ITS address, which
// is the location's only for the canonical kinds: &x (interned on its
// scope) and a cell (&T{}, new). &xs[i], &s.F and &arr[i] are built
// fresh per `&`, so before this each one was a key of its own -- `==`
// said two of them were equal while the map held both.
//
// The map cannot be taught samePlace, so the key is made canonical where
// it CROSSES INTO the map and nowhere else: keyFor swaps a pointer for
// the one *Pointer recorded for its location. `p := &xs[i]` stays one
// allocation, and the table is consulted only by a map operation whose
// key is a non-canonical pointer.
//
// A location's identity is the ROOT its place chain starts from plus the
// field and array steps out from it -- exactly what samePlace compares,
// so == and map keys cannot disagree:
//
//	&xs[i]            root: the element (address, type)   path: none
//	&xs[i].F          root: the element (address, type)   path: .F
//	&s.F              root: variable s                     path: .F
//	&s.Arr[2].F       root: variable s                     path: .Arr [2] .F
//	&c.F, c := &P{}   root: the cell c                     path: .F
//	&r.F in a method  root: the receiver's struct          path: .F
//
// A field step follows its variable as a pointer does: `s = P{}` leaves
// &s.F the same location, as Go's overwrite-in-place does.
//
// THE TABLE HOLDS NOTHING ALIVE. An entry's pointer is weak, and its root
// is an address rather than a reference. That is sound because a LIVE
// canonical pointer keeps its own root alive through its place chain, so
// the address still names that root; and a dead one reads back nil from
// weak.Value before its root's memory can be reused, so a stale entry is
// replaced, never believed. A cleanup removes the entry once the pointer
// is gone; a map holding the pointer as a key is what keeps it.

// locKey is one location's identity, comparable so it can key the table.
type locKey struct {
	kind placeKind    // the root's kind, so roots of two kinds never collide
	root uintptr      // the root's address: scope, cell, element or struct
	idx  int          // plVar: the binding index within the scope
	typ  reflect.Type // plElem: the element's type; a zero-size element shares its address
	path string       // the field (.N) and array ([N) steps, read leaf to root
}

// keyPointers is the canonical pointer recorded per location. Global, not
// per interpreter, because cleanups run on the runtime's own goroutine and
// need somewhere fixed to delete from; the mutex is held for a lookup or
// an insert, never across a call out.
var keyPointers = struct {
	mu sync.Mutex
	m  map[locKey]weak.Pointer[Pointer]
}{m: map[locKey]weak.Pointer[Pointer]{}}

// keyEntry is what a cleanup needs to retire one table entry: the key, and
// the weak pointer it was recorded with -- so a cleanup arriving after the
// entry was already REPLACED (its old pointer died, a new one took the
// slot) leaves the new one alone.
type keyEntry struct {
	k locKey
	w weak.Pointer[Pointer]
}

// dropKeyPointer is the cleanup for a canonical pointer that died.
func dropKeyPointer(e keyEntry) {
	keyPointers.mu.Lock()
	if keyPointers.m[e.k] == e.w {
		delete(keyPointers.m, e.k)
	}
	keyPointers.mu.Unlock()
}

// locKeyOf walks a place out to its root, recording the steps. ok is false
// for a place with no lasting identity -- a value, a map entry -- whose
// pointer is then used as it is, as before.
func locKeyOf(pl *place) (locKey, bool) {
	var path []byte
	for {
		switch pl.kind {
		case plDeref:
			pl = &pl.ptr.place
		case plField:
			path = strconv.AppendInt(append(path, '.'), int64(pl.idx), 10)
			if pl.sv != nil {
				// A snapshot is rooted at its struct, which is how samePlace
				// matches it against a path through a receiver (plStruct).
				return locKey{kind: plStruct, root: uintptr(unsafe.Pointer(pl.sv)), path: string(path)}, true
			}
			pl = pl.base
		case plArrElem:
			path = strconv.AppendInt(append(path, '['), int64(pl.idx), 10)
			pl = pl.base
		case plVar:
			return locKey{kind: plVar, root: uintptr(unsafe.Pointer(pl.scope)), idx: pl.idx, path: string(path)}, true
		case plCell:
			// A cell's place lives inside its Pointer and never moves.
			return locKey{kind: plCell, root: uintptr(unsafe.Pointer(pl)), path: string(path)}, true
		case plElem:
			return locKey{kind: plElem, root: uintptr(pl.rv.Addr().UnsafePointer()), typ: pl.rv.Type(), path: string(path)}, true
		case plStruct:
			return locKey{kind: plStruct, root: uintptr(unsafe.Pointer(pl.sv)), path: string(path)}, true
		default:
			return locKey{}, false
		}
	}
}

// asKey returns the pointer a map should hold for p's location: the one
// already recorded for it while that is alive, or p itself, recorded now.
func (p *Pointer) asKey() *Pointer {
	if p == nil {
		return nil
	}
	// *p is never handed to a script (&*p is p), but following it costs
	// nothing and keeps the answer right if one ever is.
	for p.kind == plDeref {
		p = p.ptr
	}
	// &x and a cell are canonical by construction, and they are most of
	// the pointer keys a script writes.
	if p.kind == plVar || p.kind == plCell {
		return p
	}
	k, ok := locKeyOf(&p.place)
	if !ok {
		return p
	}
	keyPointers.mu.Lock()
	defer keyPointers.mu.Unlock()
	if w, ok := keyPointers.m[k]; ok {
		if q := w.Value(); q != nil {
			return q
		}
	}
	w := weak.Make(p)
	keyPointers.m[k] = w
	runtime.AddCleanup(p, dropKeyPointer, keyEntry{k, w})
	return p
}

// keyOf readies a value for a map's key position: a pointer becomes its
// location's canonical pointer, and so does every pointer inside an array
// key. An array a slice aliases is copied, because a map[any] keeps the
// key's box itself and its hash must never change under it. Anything
// else is returned as it is; a struct key's fields come through here one
// at a time from keyValue, which encodes the struct.
func keyOf(v Value) Value {
	switch x := v.(type) {
	case *Pointer:
		return x.asKey()
	case string, int, *StructVal, nil:
		// The common keys, answered before reflect is asked anything.
		return v
	}
	if t := reflect.TypeOf(v); t.Kind() == reflect.Array {
		if arrayHoldsPointers(t) {
			// A copy already, built in fresh memory.
			return canonArray(reflect.ValueOf(v)).Interface()
		}
		return unownedArray(v)
	}
	return v
}

// arrayHoldsPointers reports whether an array type has script pointers as
// its elements, directly or through nested arrays.
func arrayHoldsPointers(t reflect.Type) bool {
	for et := t.Elem(); ; et = et.Elem() {
		if et == pointerType {
			return true
		}
		if et.Kind() != reflect.Array {
			return false
		}
	}
}

// canonArray copies an array of pointers with each made canonical. A copy,
// because the array in hand may be an interface's immutable box.
func canonArray(rv reflect.Value) reflect.Value {
	cp := reflect.New(rv.Type()).Elem()
	for i := 0; i < rv.Len(); i++ {
		e := rv.Index(i)
		switch {
		case e.Type() == pointerType:
			p, _ := e.Interface().(*Pointer)
			cp.Index(i).Set(reflect.ValueOf(p.asKey()))
		case e.Kind() == reflect.Array:
			cp.Index(i).Set(canonArray(e))
		default:
			cp.Index(i).Set(e)
		}
	}
	return cp
}

// keyFor readies a key for convertTo, and is how every map key crosses in:
// every read, write, comma-ok read, delete and literal entry of a map
// converts `k, err := keyFor(k, keyType)` and then `convertTo(k,
// keyType)`. It is keyIn with the commonest keys answered first, and small
// enough to inline: what a map operation on a string or int key pays for
// the other kinds is then a type-word compare, not a call.
//
// kt is the map's key type. It matters for one question only -- whether
// the key position is an INTERFACE -- and keyIn asks it.
func keyFor(v Value, kt reflect.Type) (Value, error) {
	switch v.(type) {
	case string, int:
		return v, nil
	}
	return keyIn(v, kt)
}

// keyIn is keyFor past its inlined fast path: a struct key is encoded
// when the map's key type is an interface, and every other key goes
// through keyOf.
//
// WHY AN INTERFACE KEY NEEDS ITS OWN ENCODE. A map[P]V converts its key
// through convertTo's keyOwnerOf case into P's minted key type, which Go
// compares field by field. A map[any]V has no minted key type to reach:
// a *StructVal is assignable to `any`, so convertTo stores the pointer
// and Go's map compares ADDRESSES -- `m[P{1}]++` twice left two entries
// (N-048). So a struct crossing into an interface key position is
// encoded here into the same minted key a map[P] would hold, boxed in the
// interface:
//
//	map[P]int     key  struct{ ScriptKey "grsh:..." }       (convertTo)
//	map[any]int   key  any(struct{ ScriptKey "grsh:..." })  (here)
//
// One encoding for both positions means P{1} is one key in either map
// and the decode side has one form to recognise (decodeIfaceKeys). The
// minted type is a fmt.Stringer through its carrier, so fmt prints the
// boxed key as `P{X: 1}` without being told.
//
// It is a separate, non-inlined function so keyFor stays under the
// inliner's budget. A struct key on a typed map[P] pays the call and one
// Kind() for it -- a few ns on an encode that costs tens.
func keyIn(v Value, kt reflect.Type) (Value, error) {
	if sv, ok := v.(*StructVal); ok {
		if sv != nil && kt.Kind() == reflect.Interface {
			return ifaceStructKey(sv)
		}
		// A typed map[P]: convertTo's keyOwnerOf case encodes it. A nil
		// struct stays the nil pointer in an interface position, which
		// is equal only to itself, as Go's nil is.
		return v, nil
	}
	// An array of structs holds its elements as pointers, which Go would
	// compare by address. A typed map[[N]P] is refused when its type is
	// built (typeOf); an interface key position gets the same refusal
	// here rather than keying by those addresses.
	if t := reflect.TypeOf(v); t != nil && t.Kind() == reflect.Array && arrayHoldsStructs(t) {
		return nil, serr.New("an array of structs cannot be a map key yet")
	}
	return keyOf(v), nil
}

// ifaceStructKey is a script struct encoded for an interface-typed map
// key: P's minted key type, boxed, so Go's own map equality is P's ==.
//
// An INCOMPARABLE struct -- a slice or map field -- has no minted key
// type (buildStructType mints one only when noCmp is nil). Go accepts
// `m[any(P{...})]` at compile time and panics when the map hashes it, so
// this refuses with Go's runtime message rather than keying by address.
// The message has no "runtime error: " prefix of its own: recover() adds
// one (RuntimeError), as it does for every interpreter error.
func ifaceStructKey(sv *StructVal) (Value, error) {
	if sv.Type.keyT == nil {
		return nil, serr.New("hash of unhashable type " + sv.Type.Name)
	}
	k, err := structKeyOf(sv)
	if err != nil {
		return nil, err
	}
	return intoKeyStore(k, sv.Type.keyT).Interface(), nil
}

// pointersEqual is == on two values at least one of which is a pointer.
// nil is equal only to a nil pointer.
func pointersEqual(x, y Value) bool {
	px, _ := x.(*Pointer)
	py, _ := y.(*Pointer)
	switch {
	case px == nil || py == nil:
		return isNilRef(x) && isNilRef(y)
	}
	return samePlace(&px.place, &py.place)
}

// elemDesc is the type the pointer points at, when anything says: the
// declared type of the cell or binding, a struct field's declared type, a
// container's element type -- or failing those, the dynamic type of what
// it currently holds. ok is false only for an untyped location holding
// nil, which has no type to report.
func (p *Pointer) elemDesc() (TypeDesc, bool) {
	switch p.kind {
	case plDeref:
		return p.ptr.elemDesc()
	case plStruct:
		return *p.sv.Type.desc, true
	}
	switch p.kind {
	case plCell:
		if p.typ != nil {
			return *p.typ, true
		}
	case plVar:
		if t := p.scope.vars[p.idx].typ; t != nil {
			return *t, true
		}
	case plElem:
		return descOfStorage(p.rv.Type()), true
	case plField:
		if sv, err := p.structAt(); err == nil && sv.Type.FieldTypes[p.idx].RT != nil {
			return sv.Type.FieldTypes[p.idx], true
		}
	case plArrElem:
		if arr, err := p.arrayAt(); err == nil {
			return descOfStorage(arr.Type().Elem()), true
		}
	}
	v, err := p.load()
	if err != nil || v == nil {
		return TypeDesc{}, false
	}
	return descOfValue(v), true
}

// descOfStorage turns a container's element type back into the type the
// script wrote: a minted struct slot is its struct.
func descOfStorage(t reflect.Type) TypeDesc {
	if st := storeOwnerOf(t); st != nil {
		return *st.desc
	}
	return TypeDesc{RT: t}
}

// descOfValue is the type a value carries on its own.
func descOfValue(v Value) TypeDesc {
	switch x := v.(type) {
	case *StructVal:
		if x != nil {
			return *x.Type.desc
		}
	case *Pointer:
		if x != nil {
			if el, ok := x.elemDesc(); ok {
				return TypeDesc{RT: pointerType, el: &el}
			}
		}
	}
	return TypeDesc{RT: reflect.TypeOf(v)}
}

// pointsTo reports whether p may be held where a *want is declared.
//
// A struct is compared by its minted storage type, the rule coerceField
// and convertTo already apply, so the three can never disagree about
// which P is which. A pointee whose type nothing records (an untyped
// variable holding nil) is accepted: there is nothing to refuse it on,
// and refusing would reject valid programs. A *any accepts any pointee
// for the same reason an `any` variable accepts any value.
func (p *Pointer) pointsTo(want TypeDesc) bool {
	if p == nil || want.RT == nil || want.RT.Kind() == reflect.Interface {
		return true
	}
	got, ok := p.elemDesc()
	if !ok {
		return true
	}
	if want.IsStruct() {
		return got.IsStruct() && got.ST.storeT == want.ST.storeT
	}
	if got.IsStruct() {
		return false
	}
	return got.RT == want.RT
}

// coercePointer is coerceField's rule for a *T slot: a pointer whose
// target is a T, or nil. Nothing is converted -- a pointer converted to
// another pointer type would point at a different variable.
func coercePointer(d TypeDesc, v Value) (Value, error) {
	p, ok := v.(*Pointer)
	if !ok {
		return nil, serr.New(fmt.Sprintf("cannot use %v (%s) as %s", v, valTypeName(v), d))
	}
	if d.el != nil && !p.pointsTo(*d.el) {
		return nil, serr.New(fmt.Sprintf("cannot use %s value as %s", valTypeName(p), d))
	}
	return p, nil
}

// typeName renders the pointer's type as the script spells it, *P or
// *int; a pointer to a location of unknown type reads as a bare pointer.
func (p *Pointer) typeName() string {
	if el, ok := p.elemDesc(); ok {
		return "*" + el.String()
	}
	return "pointer"
}

// pointerContainerName names a slice, array or map of pointers by an
// element's target, `[]*P` rather than the `[]*pointer` its storage type
// alone can say: every pointer is a *Pointer, so the container type has
// lost where they point, but any element it holds still knows. An empty
// container, or one holding only nils, keeps the neutral spelling.
func pointerContainerName(v Value) (string, bool) {
	rv := reflect.ValueOf(v)
	var prefix string
	switch rv.Kind() {
	case reflect.Slice:
		prefix = "[]"
	case reflect.Array:
		prefix = "[" + strconv.Itoa(rv.Len()) + "]"
	case reflect.Map:
		prefix = "map[" + scriptTypeName(rv.Type().Key()) + "]"
	default:
		return "", false
	}
	if rv.Type().Elem() != pointerType {
		return "", false
	}
	if rv.Kind() == reflect.Map {
		for it := rv.MapRange(); it.Next(); {
			if p, _ := it.Value().Interface().(*Pointer); p != nil {
				return prefix + p.typeName(), true
			}
		}
		return "", false
	}
	for i := 0; i < rv.Len(); i++ {
		if p, _ := rv.Index(i).Interface().(*Pointer); p != nil {
			return prefix + p.typeName(), true
		}
	}
	return "", false
}

// String is what fmt prints for a pointer, following Go's own %v: a
// pointer to a struct, array, slice or map prints as & and the value, any
// other pointer as its address. A nil one prints <nil>.
//
// Only ONE level is expanded. The struct's own fields render through
// appendValue, which prints a nested pointer as an address -- so a linked
// list, or a cycle, prints one node rather than recursing forever. That is
// also Go's rule, and for the same reason.
func (p *Pointer) String() string {
	if p == nil {
		return "<nil>"
	}
	v, err := p.load()
	if err != nil {
		return "<" + serr.WrapAsSErr(err).GetError().Error() + ">"
	}
	if sv, ok := v.(*StructVal); ok && sv != nil {
		return "&" + sv.String()
	}
	switch reflect.ValueOf(v).Kind() {
	case reflect.Array, reflect.Slice, reflect.Map:
		return "&" + string(appendValue(nil, v))
	}
	return string(p.appendAddr(nil))
}

// appendAddr writes the pointer the way fmt writes a pointer it does not
// expand: 0x and an address. The address is whatever stands for the
// location's identity -- the element itself for a slice element, the
// field's slot for a field, the Pointer for a cell or a variable (which
// are canonical, so that is stable) -- and, as in Go, it is for telling
// two pointers apart, not for reading.
func (p *Pointer) appendAddr(b []byte) []byte {
	if p == nil {
		return append(b, "<nil>"...)
	}
	switch p.kind {
	case plElem:
		return fmt.Appendf(b, "%p", p.rv.Addr().UnsafePointer())
	case plField:
		if sv, err := p.structAt(); err == nil {
			return fmt.Appendf(b, "%p", &sv.Vals[p.idx])
		}
	case plStruct:
		return fmt.Appendf(b, "%p", p.sv)
	}
	return fmt.Appendf(b, "%p", p)
}

// ---- resolving places ----

// placeOf resolves an expression to the location it names, evaluating
// each sub-expression ONCE -- `grid[next()][0] = 1` calls next one time,
// even though the write has to come back through grid[next()].
//
// forAddr asks for a place that may outlive the statement (it is going
// into a Pointer), and makes a field place a path through its base rather
// than a snapshot of the struct in hand.
//
// Whether the place may be ADDRESSED is not decided here. An expression
// with no location comes back as plValue, and a map entry as plMapEntry,
// at every depth -- because at an inner depth it can still lead somewhere
// addressable: `&f().X` and `&m[k].X` are fine Go when f() and m[k] hold
// a POINTER, which containerPlace follows. Only the outermost `&` refuses
// one (addressOf); an assignment refuses a value when it tries to store.
func (in *Interp) placeOf(env *Env, e ast.Expr, forAddr bool) (place, error) {
	switch t := e.(type) {
	case *ast.ParenExpr:
		return in.placeOf(env, t.X, forAddr)

	case *ast.Ident:
		if t.Name == "_" {
			return place{}, in.errAt(t, "cannot use _ as value")
		}
		for sc := env; sc != nil; sc = sc.parent {
			if i := sc.find(t.Name); i >= 0 {
				return place{kind: plVar, scope: sc, idx: i, node: t}, nil
			}
		}
		// true, false and nil are not bindings, so a read of one is the
		// only thing left to try: eval1 knows them, and errors with the
		// usual "undefined" for anything else.
		v, err := in.eval1(env, t)
		if err != nil {
			return place{}, err
		}
		return place{kind: plValue, cell: v, node: t}, nil

	case *ast.StarExpr:
		v, err := in.eval1(env, t.X)
		if err != nil {
			return place{}, err
		}
		p, err := in.derefOperand(t, v)
		if err != nil {
			return place{}, err
		}
		return place{kind: plDeref, ptr: p, node: t}, nil

	case *ast.SelectorExpr:
		// A package symbol (os.Args) is not a variable grsh can write.
		if pkg, ok := t.X.(*ast.Ident); ok {
			if _, bound := env.Get(pkg.Name); !bound {
				if v, isPkg := in.lookupPkg(pkg.Name, t.Sel.Name); isPkg {
					return place{kind: plValue, cell: v, node: t}, nil
				}
			}
		}
		base, cur, err := in.containerPlace(env, t.X, forAddr)
		if err != nil {
			return place{}, err
		}
		sv, ok := cur.(*StructVal)
		if !ok {
			// A field of a Go value from the registry: readable, never a
			// location grsh can hand out or write.
			v, err := in.evalSelectorOn(t, cur)
			if err != nil {
				return place{}, err
			}
			return place{kind: plValue, cell: v, node: t}, nil
		}
		if sv == nil {
			return place{}, in.errAt(t, errNilDeref)
		}
		idx, ok := sv.Type.Index[t.Sel.Name]
		if !ok {
			_, err := in.structField(t, sv, t.Sel.Name) // the usual "unknown field"/"is a method" message
			return place{}, err
		}
		inMap := base.insideMap(true)
		if !forAddr {
			return place{kind: plField, inMap: inMap, sv: sv, idx: idx, node: t}, nil
		}
		return place{kind: plField, inMap: inMap, base: base.heap(), st: sv.Type, idx: idx, node: t}, nil

	case *ast.IndexExpr:
		base, cur, err := in.containerPlace(env, t.X, forAddr)
		if err != nil {
			return place{}, err
		}
		idx, err := in.eval1(env, t.Index)
		if err != nil {
			return place{}, err
		}
		rv := reflect.ValueOf(cur)
		switch rv.Kind() {
		case reflect.Slice, reflect.Array:
			i, ok := toI64(idx)
			if !ok {
				return place{}, in.errAt(t, "index must be an integer")
			}
			if i < 0 || int(i) >= rv.Len() {
				return place{}, in.errAt(t, fmt.Sprintf("index out of range [%d] with length %d", i, rv.Len()))
			}
			// A slice element is addressable wherever the slice came from
			// -- a slice is a reference -- so only an ARRAY element can
			// lie inside a map entry's value.
			if rv.Kind() == reflect.Slice {
				return place{kind: plElem, rv: rv.Index(int(i)), node: t}, nil
			}
			return place{kind: plArrElem, inMap: base.insideMap(false), base: base.heap(), idx: int(i), node: t}, nil
		case reflect.Map:
			k, err := keyFor(idx, rv.Type().Key())
			if err != nil {
				return place{}, in.wrapAt(t, err)
			}
			kv, err := convertTo(k, rv.Type().Key())
			if err != nil {
				return place{}, in.wrapAt(t, err)
			}
			return place{kind: plMapEntry, rv: rv, key: kv, st: in.slotStruct(rv.Type().Elem()), node: t}, nil
		}
		v, err := in.indexValue(t, cur, idx)
		if err != nil {
			return place{}, err
		}
		return place{kind: plValue, cell: v, node: t}, nil
	}

	v, err := in.eval1(env, e)
	if err != nil {
		return place{}, err
	}
	return place{kind: plValue, cell: v, node: e}, nil
}

// containerPlace resolves the X of x.F or x[i]: the place the container
// lives at, and what is there now.
//
// A pointer found there is FOLLOWED, which is Go's automatic dereference
// -- p.F is (*p).F, and p[i] on a pointer to an array is (*p)[i] -- and
// following it means the pointer's own place replaces x's: from here on
// the path runs through the pointee, captured as p is now, exactly as Go
// evaluates p once.
//
// The base comes back as a baseRef rather than a *place so that it stays
// on the stack unless something keeps it. Only a PATH place keeps its
// base -- an array element, or a field taken for a pointer -- and those
// ask for it with heap(). A slice element, a map entry and a snapshot
// field need only cur, so `s.Items[i] = v` and `grid[i][j] = v` resolve
// without allocating, as they did before places existed.
func (in *Interp) containerPlace(env *Env, x ast.Expr, forAddr bool) (baseRef, Value, error) {
	b, err := in.placeOf(env, x, forAddr)
	if err != nil {
		return baseRef{}, nil, err
	}
	cur, err := b.load()
	if err != nil {
		return baseRef{}, nil, in.wrapAt(x, err)
	}
	if p, ok := cur.(*Pointer); ok {
		if p == nil {
			return baseRef{}, nil, in.errAt(x, errNilDeref)
		}
		// The pointer's own place is already on the heap, inside the
		// Pointer, and is the one a cell's writes must reach.
		if cur, err = p.load(); err != nil {
			return baseRef{}, nil, in.wrapAt(x, err)
		}
		return baseRef{ptr: &p.place}, cur, nil
	}
	return baseRef{val: b}, cur, nil
}

// baseRef is where a container was found: a place held by value, or --
// when the container was reached through a pointer -- that pointer's own
// place.
type baseRef struct {
	val place
	ptr *place
}

// insideMap is place.inMap for what is found in this container: mapField
// for a field of the map entry itself (field reports that the place being
// built is a field), mapDeeper for anything else inside an entry's value,
// notInMap otherwise. A container reached through a POINTER is not inside
// the map -- `m[k].X = v` on a map[K]*P writes the pointee, as Go allows.
func (b baseRef) insideMap(field bool) mapDepth {
	switch {
	case b.ptr != nil:
		return notInMap
	case b.val.kind == plMapEntry:
		if field {
			return mapField
		}
		return mapDeeper
	case b.val.inMap != notInMap:
		return mapDeeper
	}
	return notInMap
}

// heap returns the base as a *place a path place can keep, moving it to
// the heap only now, when one is actually being built.
func (b *baseRef) heap() *place {
	if b.ptr != nil {
		return b.ptr
	}
	p := new(place)
	*p = b.val
	return p
}

// derefOperand is the check *v needs: v must be a non-nil pointer.
func (in *Interp) derefOperand(n ast.Node, v Value) (*Pointer, error) {
	p, ok := v.(*Pointer)
	switch {
	case !ok && v != nil:
		return nil, in.errAt(n, fmt.Sprintf("invalid indirect of %s (%s is not a pointer)", exprText(n), valTypeName(v)))
	case p == nil:
		return nil, in.errAt(n, errNilDeref)
	}
	return p, nil
}

// evalDeref evaluates *x.
func (in *Interp) evalDeref(env *Env, n *ast.StarExpr) (Value, error) {
	v, err := in.eval1(env, n.X)
	if err != nil {
		return nil, err
	}
	p, err := in.derefOperand(n, v)
	if err != nil {
		return nil, err
	}
	out, err := p.load()
	if err != nil {
		return nil, in.wrapAt(n, err)
	}
	return out, nil
}

// addressOf evaluates &x.
//
// &T{...} is the common case and the simplest: the literal is a fresh
// value nothing else holds, so it becomes a new cell as it is -- no copy.
// Everything else names an existing location, and the pointer is that
// location; a variable's pointer is interned on its scope so it is the
// same *Pointer every time.
func (in *Interp) addressOf(env *Env, n *ast.UnaryExpr) (Value, error) {
	if lit, ok := unparen(n.X).(*ast.CompositeLit); ok {
		v, err := in.eval1(env, lit)
		if err != nil {
			return nil, err
		}
		return newCell(v, cellType(v)), nil
	}
	pl, err := in.placeOf(env, n.X, true)
	if err != nil {
		return nil, err
	}
	// The one place addressability is decided; see placeOf.
	switch pl.kind {
	case plMapEntry:
		return nil, in.errAt(n.X, "cannot take the address of a map element",
			"hint", "a map entry moves as the map grows; hold a pointer in the map instead (map[K]*V)")
	case plValue:
		return nil, in.errAt(n.X, "cannot take the address of "+exprText(n.X)+" (it is a value, not a variable)")
	}
	// &m[k].X and &m[k][0] would hand out a pointer into the map's own
	// copy of the value, through which writes would land in the map.
	if pl.inMap != notInMap {
		return nil, in.errAt(n.X, "cannot take the address of "+exprText(n.X)+" (it is inside a map entry)",
			"hint", "hold a pointer in the map instead (map[K]*V)")
	}
	return pointerAt(pl), nil
}

// notAssignable is Go's refusal of a store into a place inside a map
// entry's value (place.inMap), worded as the compiler words it.
func (pl *place) notAssignable() error {
	if pl.inMap == mapField {
		return serr.New("cannot assign to struct field " + exprText(pl.node) + " in map")
	}
	return serr.New("cannot assign to " + exprText(pl.node) + " (neither addressable nor a map index expression)")
}

// pointerAt makes the Pointer for a resolved place, interning a
// variable's on its scope.
func pointerAt(pl place) *Pointer {
	switch pl.kind {
	case plVar:
		return pl.scope.pointerTo(pl.idx)
	case plDeref:
		return pl.ptr // &*p is p
	}
	if pl.kind == plValue {
		// A temporary: the receiver of a pointer method called on a value
		// that is not a variable (`P{1}.Bump()`, `f().Bump()`). Go
		// refuses those; grsh has always let them run against the
		// temporary, so the pointer is to a cell holding it -- uncopied,
		// so a mutation still lands where it used to.
		return newCell(pl.cell, cellType(pl.cell))
	}
	pl.node = nil // the expression is not needed once the place is held
	return &Pointer{pl}
}

// cellType is the declared type a fresh cell is held to: the type of the
// value it starts with, when that type is a script struct (the one a
// later *p = v must match). Anything else stays dynamic, as an untyped
// variable would.
func cellType(v Value) *TypeDesc {
	if sv, ok := v.(*StructVal); ok && sv != nil {
		return sv.Type.desc
	}
	return scalarDesc(v)
}

// pointerTo returns the canonical pointer to binding i of this scope.
//
// The table is a slice indexed by binding position, not a map: a lookup is
// then a bounds check and a load, which matters because a pointer-receiver
// method called on a variable asks for it on every call. It never grows
// past the scope's own size, and only scopes that had an address taken
// have one at all.
func (e *Env) pointerTo(i int) *Pointer {
	if e.ptrs == nil {
		e.ptrs = new([]*Pointer)
	}
	tab := *e.ptrs
	if i < len(tab) {
		if p := tab[i]; p != nil {
			return p
		}
	} else {
		grown := make([]*Pointer, len(e.vars))
		copy(grown, tab)
		tab = grown
		*e.ptrs = tab
	}
	p := &Pointer{place{kind: plVar, scope: e, idx: i}}
	tab[i] = p
	return p
}

// receiverPointer is the pointer a pointer-receiver method gets when its
// receiver is not a variable: the struct itself (plStruct).
func receiverPointer(sv *StructVal) *Pointer {
	return &Pointer{place{kind: plStruct, sv: sv}}
}

// pointerToName is &name for a bound name, or nil when nothing binds it.
func (e *Env) pointerToName(name string) *Pointer {
	for sc := e; sc != nil; sc = sc.parent {
		if i := sc.find(name); i >= 0 {
			return sc.pointerTo(i)
		}
	}
	return nil
}

// newBuiltin evaluates new(T): a pointer to a fresh zero T.
func (in *Interp) newBuiltin(env *Env, call *ast.CallExpr) ([]Value, error) {
	if len(call.Args) != 1 {
		return nil, in.errAt(call, "new expects one type")
	}
	d, err := in.typeOf(env, call.Args[0])
	if err != nil {
		return nil, err
	}
	typ := &d
	if d.IsStruct() {
		typ = d.ST.desc
	}
	return []Value{newCell(d.Zero(), typ)}, nil
}

// exprText renders a short expression back into source form for a
// message. It covers the shapes a message names; anything else reads as
// "expression".
func exprText(n ast.Node) string {
	switch t := n.(type) {
	case nil:
		return "expression"
	case *ast.Ident:
		return t.Name
	case *ast.ParenExpr:
		return "(" + exprText(t.X) + ")"
	case *ast.StarExpr:
		return "*" + exprText(t.X)
	case *ast.UnaryExpr:
		return t.Op.String() + exprText(t.X)
	case *ast.SelectorExpr:
		return exprText(t.X) + "." + t.Sel.Name
	case *ast.IndexExpr:
		return exprText(t.X) + "[" + exprText(t.Index) + "]"
	case *ast.BasicLit:
		return t.Value
	case *ast.CallExpr:
		return exprText(t.Fun) + "(...)"
	case *ast.CompositeLit:
		if t.Type != nil {
			return exprText(t.Type) + "{...}"
		}
		return "{...}"
	case *ast.ArrayType:
		if t.Len == nil {
			return "[]" + exprText(t.Elt)
		}
		return "[" + exprText(t.Len) + "]" + exprText(t.Elt)
	case *ast.Ellipsis:
		// `[...]T`'s length has no element; a variadic `...T` does.
		if t.Elt == nil {
			return "..."
		}
		return "..." + exprText(t.Elt)
	case *ast.MapType:
		return "map[" + exprText(t.Key) + "]" + exprText(t.Value)
	case *ast.InterfaceType:
		// grsh's interfaces are any and error; a method set has nothing
		// to say here that the bare word does not.
		if t.Methods == nil || len(t.Methods.List) == 0 {
			return "any"
		}
		return "interface{...}"
	case *ast.FuncType:
		return "func(...)"
	}
	return "expression"
}

// pureExpr reports whether evaluating e can have no side effect, so that
// evaluating it twice is the same as evaluating it once: names, fields,
// literals, and indexing and arithmetic over those. A call, a receive, a
// composite literal or a closure is not pure. It is syntactic and costs a
// few type switches, which is what lets the hot paths -- a slice write
// through a field, a method on a variable -- take the cheap evaluation
// first and fall back to resolving a place only when they need one.
func pureExpr(e ast.Expr) bool {
	switch t := e.(type) {
	case *ast.Ident, *ast.BasicLit:
		return true
	case *ast.ParenExpr:
		return pureExpr(t.X)
	case *ast.SelectorExpr:
		return pureExpr(t.X)
	case *ast.IndexExpr:
		return pureExpr(t.X) && pureExpr(t.Index)
	case *ast.StarExpr:
		return pureExpr(t.X)
	case *ast.UnaryExpr:
		return t.Op != token.ARROW && pureExpr(t.X)
	case *ast.BinaryExpr:
		return pureExpr(t.X) && pureExpr(t.Y)
	}
	return false
}

// isAddrOf reports whether e is &x, for the loop-capture scan.
func isAddrOf(e ast.Node) bool {
	u, ok := e.(*ast.UnaryExpr)
	return ok && u.Op == token.AND
}
