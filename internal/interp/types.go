package interp

import (
	"reflect"
	"strconv"
	"strings"
)

// structValType is the single storage type every script struct erases to.
// It is named once here because three separate decisions turn on the
// comparison: TypeDesc.IsStruct, the map-miss zero in evalIndex, and the
// error/inspector rendering below.
var structValType = reflect.TypeFor[*StructVal]()

// structKeyType is the encoding a script struct takes in map-KEY
// position, and anyType is the element type of the array inside it.
//
// It is no longer a TYPE the interpreter builds maps out of -- a key is
// minted per struct now, and a StructKey only rides INSIDE that minted
// wrapper or inside another key's field array. So eraseNames covers it as
// a BELT rather than for a live path: no message renders one today, and
// the encoding still exists, so the day one leaks it must not print as
// interp.StructKey.
var (
	structKeyType = reflect.TypeFor[StructKey]()
	anyType       = reflect.TypeFor[any]()
)

// TypeDesc is a resolved type in TYPE position: the reflect.Type values
// of it are stored as, plus the script struct that reflect.Type cannot
// name.
//
// reflect cannot mint a NAMED type at runtime, so a script-declared
// struct has no reflect.Type of its own: every script struct erases to
// the same storage type, *StructVal, and `[]P` is stored as
// `[]*StructVal`. ST is what repairs that erasure.
//
// ST is the struct sitting at the LEAF of RT, reached by descending
// element (and map value) edges only:
//
//	P                 RT *StructVal               ST P
//	[]P               RT []*StructVal             ST P
//	map[string][]P    RT map[string][]*StructVal  ST P
//	[]int             RT []int                    ST nil
//
// A map KEY is the second place a struct can sit, and KT names the struct
// at the key edge. A map is the only type that has one:
//
//	map[P]int         RT map[keyOf(P)]int             ST nil  KT P
//	map[string][]P    RT map[string][]storeOf(P)      ST P    KT nil
//	map[P]Q           RT map[keyOf(P)]storeOf(Q)      ST Q    KT P
//
// Minting a key type per struct (see store.go) narrowed KT's job to one
// thing without removing it. RECOGNIZING a key struct no longer needs it
// — map[P]int and map[Q]int are different reflect.Types, so an assertion
// and a rendered type name both read the answer off RT. What still needs
// it is BUILDING a key: a key's identity includes its *StructType
// POINTER, and the registry behind the minted type can only hand back the
// FIRST struct that minted that shape. Two identical declarations of P
// share a minted type and do not share keys, so a key built from the
// registry's P would silently miss every entry stored under the caller's.
// KT is the caller's own struct, carried down from where the type was
// spelled.
//
// TWO leaves is still a bounded claim rather than the start of a general
// tree, and typeOf enforces it: a key must be comparable, which rules out
// a map or slice inside a key, so a key edge is always one hop and never
// leads to another key. A struct NESTED as a field of a key is not a leaf
// here at all — the value encoder handles it (see StructKey), not the
// type descriptor.
//
// Elem drops KT, because whatever sits at the element edge has its own
// key edge or none. What that costs is now only ELISION: a map nested
// inside another container can still be asserted and used exactly, since
// its type names its key struct, but `[]map[P]int{{{1}: 2}}` has no
// StructType to build the key literal from and wants
// `[]map[P]int{{P{1}: 2}}` instead.
//
// The descriptor is three words and travels by value: resolving a type
// still allocates nothing.
type TypeDesc struct {
	RT reflect.Type // storage type; nil only for a type that did not resolve
	ST *StructType  // the script struct at RT's element leaf, if any
	KT *StructType  // the script struct at RT's key leaf, if any

	// el is the element's own full descriptor, for a slice or map built
	// by typeOf, or nil (a scalar, a struct, or a descriptor read off a
	// value). ST and KT summarise ONE level; a container nested in a
	// container needs the level below intact. `[]map[P]int` is the case:
	// the slice's element is a map whose KEY is P, and ST/KT on the
	// slice cannot say that -- its ST is the map's element leaf (none)
	// and a slice has no key -- so the map arrived at its literal knowing
	// its key was some struct but not which, and `{{1}: 2}` had to be
	// refused (N-006). Elem returns el when it is there.
	el *TypeDesc
}

// IsStruct reports whether this descriptor IS a script struct — not a
// container holding one.
//
// All THREE storage types count, because a struct is held differently in
// each of the three positions it can occupy: bare as a *StructVal, inside
// a container as its minted element type, and as a map key as its minted
// key type. What the script builds is an ordinary P in every one of them,
// and every construction path routes on this method -- structComposite
// makes the *StructVal, and convertTo wraps or encodes it on the way into
// whichever slot it is headed for.
//
// The two minted types are compared against d.ST's OWN storeT and keyT
// rather than looked up in the registries, which keeps the answer exact
// for free: a minted type belonging to a DIFFERENT struct is correctly
// not this descriptor's struct. keyT is nil for an incomparable struct,
// so it is checked rather than compared -- a nil RT must not match it.
func (d TypeDesc) IsStruct() bool {
	if d.ST == nil {
		return false
	}
	return d.RT == structValType || d.RT == d.ST.storeT ||
		(d.ST.keyT != nil && d.RT == d.ST.keyT)
}

// storeRT is the reflect.Type this descriptor's values take when they sit
// INSIDE a container, which is the only position where the erasure costs
// something (store.go says what and why). Everywhere else -- a variable, a
// struct field, an argument -- a script struct stays the plain *StructVal
// it has always been, so nothing outside a container slot has to know
// this type exists.
func (d TypeDesc) storeRT() reflect.Type {
	if d.RT == structValType && d.ST != nil {
		return d.ST.storeT
	}
	return d.RT
}

// Elem is the element descriptor of a slice or map type. ST rides along
// because the leaf it names is reached through element edges; KT does not,
// because a key edge belongs to one map only.
func (d TypeDesc) Elem() TypeDesc {
	if d.el != nil {
		return *d.el
	}
	return TypeDesc{RT: d.RT.Elem(), ST: d.ST}
}

// inSlot is d as an element descriptor: the same type, held as it is
// inside a container -- a script struct as its minted storage type rather
// than the bare *StructVal -- which is what Elem has always answered with.
func inSlot(d TypeDesc) *TypeDesc {
	d.RT = d.storeRT()
	return &d
}

// Key is the key descriptor of a map type, and KT becomes its ST: from
// here down, the key's struct is the one that matters.
//
// It deliberately does NOT fall back to keyOwnerOf when KT is absent.
// That would look like an improvement -- a nested map could then elide
// its key literals -- and it would be a silent bug: the registry answers
// with the first struct to mint the shape, and a key built from a
// different declaration of P than the map's other keys matches none of
// them. A missing KT has to stay an error, not a guess.
func (d TypeDesc) Key() TypeDesc { return TypeDesc{RT: d.RT.Key(), ST: d.KT} }

// Zero builds the value a `var x T` or an unset slot starts at.
//
// A script struct's zero is a fresh instance with every field zeroed, not
// the nil that reflect.Zero would hand back for the erased *StructVal —
// which is the whole reason this is a method and not a reflect call at
// each site.
//
// A KEY descriptor would return a *StructVal here rather than the
// StructKey its RT names. Nothing asks: a map key has no zero-valued slot
// to fill, so the callers (var, a struct field's zero, make's fill) never
// hold one.
func (d TypeDesc) Zero() Value {
	switch {
	case d.RT == nil:
		return nil
	case d.IsStruct():
		return d.ST.newZero()
	case d.RT.Kind() == reflect.Array:
		// An array of structs zeroes to real structs (array.go).
		return zeroStore(d.RT, d.ST).Interface()
	}
	return reflect.Zero(d.RT).Interface()
}

// String renders the type the way the script spelled it: the erased
// *interp.StructVal is replaced by the struct's own name, at whatever
// depth it appears, so `[]P` reads as `[]P` in an error message.
func (d TypeDesc) String() string {
	if d.RT == nil {
		return "?"
	}
	// A descriptor that IS a struct answers with the name directly, which
	// also settles the key case: ST names it whichever storage type RT
	// happens to be.
	if d.IsStruct() {
		return d.ST.Name
	}
	// A pointer is one type in storage whatever it points at, so it is
	// spelled from el; and so is any container with a pointer inside,
	// whose RT has lost the target the same way.
	if d.RT == pointerType {
		if d.el == nil {
			return "pointer"
		}
		return "*" + d.el.String()
	}
	if d.el != nil && strings.Contains(d.RT.String(), pointerType.String()) {
		switch d.RT.Kind() {
		case reflect.Slice:
			return "[]" + d.el.String()
		case reflect.Array:
			return "[" + strconv.Itoa(d.RT.Len()) + "]" + d.el.String()
		case reflect.Map:
			return "map[" + d.Key().String() + "]" + d.el.String()
		}
	}
	// Minted names go first and unconditionally: one CONTAINS
	// *interp.StructVal, so a pass looking for that erasure would cut a
	// minted name in half. storeReplace turns the whole thing into the
	// script's own name, which is what makes []P read as []P.
	s := storeReplace(d.RT.String())
	if d.ST != nil {
		s = strings.ReplaceAll(s, structValType.String(), d.ST.Name)
	}
	// A key needs no clause of its own, KT or not: its minted name
	// carries the struct, so storeReplace above already turned it into
	// the script's word -- which is why a map nested in a container
	// prints its key struct now even though KT did not survive the trip.
	// What is left is any erasure the descriptor could not name, which
	// still must not print as grsh's internals.
	return eraseNames(s, "struct")
}

// scriptTypeName renders a reflect.Type for a script-facing message where
// no TypeDesc survived to say WHICH struct — inside convertTo, for one,
// which sees only the storage type. The neutral word "struct" is all that
// is honest there; naming grsh's internal *interp.StructVal is not.
func scriptTypeName(t reflect.Type) string {
	return eraseNames(t.String(), "struct")
}

// eraseNames replaces every storage type a script struct erases to with
// the given name. Both erasures are handled together because a single
// value can carry both: a struct field NESTED inside a map key is encoded
// as its own StructKey, inside a key whose own type is minted.
func eraseNames(s, name string) string {
	// A minted type -- element or key -- names its struct exactly, so it
	// is replaced with that name rather than the neutral word, and it is
	// replaced FIRST, for the reason TypeDesc.String gives.
	s = storeReplace(s)
	for _, erased := range [2]string{structValType.String(), structKeyType.String()} {
		s = strings.ReplaceAll(s, erased, name)
	}
	// A pointer with nothing to say where it points: the storage type
	// already reads *interp.Pointer, so dropping the package leaves the
	// neutral *pointer rather than grsh's internals.
	return strings.ReplaceAll(s, pointerType.String(), "*pointer")
}
