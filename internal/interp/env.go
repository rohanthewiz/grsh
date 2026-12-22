package interp

// Value is a script value: native Go values boxed in any. The only
// interpreter-owned types are *Closure (and *StructVal in a later
// milestone); everything else flows to/from stdlib functions unwrapped.
type Value = any

// binding is one name in a scope, with its value held inline.
//
// typ is the variable's declared type, or nil for a dynamically typed
// binding. Go gives every variable a static type and converts (or
// rejects) whatever is stored in it; grsh has no static types, so a
// binding that knows its type carries it here and Set applies it on
// every write (see coerceField). nil is the common case and the old
// behaviour: anything may be stored. It is a pointer so the binding stays
// five words -- most bindings never have one, and the scope's backing
// array is the allocation every function call pays.
type binding struct {
	name string
	val  Value
	typ  *TypeDesc
}

// envScanMax is the scope size up to which a lookup scans the bindings
// instead of consulting an index. Eight names is past nearly every scope
// a script creates -- a function's parameters, a block's locals -- and
// still a scan that fits in two cache lines of binding headers.
const envScanMax = 8

// Env is a lexical scope: a chain of scopes, each holding its bindings in
// declaration order.
//
//	inner block ──parent──▶ function body ──parent──▶ ... ──▶ globals
//	  []                      [n, sum]                          [fmt-free:
//	                                                             builtins,
//	                                                             user funcs]
//
// SMALL SCOPES ARE A SLICE, NOT A MAP. Each scope was a map[string]*Value
// until this was measured: a script function call spent more on its
// parameter scope than on its body. A one-entry Go map is a ~200-byte
// header-plus-group allocation, each binding needed a separately
// allocated cell for the map to point at, and every lookup hashed the
// name at every level of the chain it walked -- for scopes that hold one
// to four names, where comparing against each is cheaper than hashing
// once. Holding the values inline in a slice makes declaring into a scope
// one allocation (the backing array) however many names follow, and makes
// a lookup at each level a short scan with no hashing at all.
//
// The global scope is the exception, and the reason index exists. It
// holds every builtin and every top-level name the session has declared
// -- dozens to hundreds -- and a miss there is routine, not rare: reading
// `nil`, `true` or a package name walks the whole chain and falls off the
// end. Past envScanMax bindings a scope builds a name → position index
// and uses it from then on.
//
// vars is allocated on first Define, not at construction. Most scopes the
// evaluator builds never hold a binding at all -- a loop body that only
// assigns to variables further out, an if body that just calls something
// -- and an empty scope still has to exist so that a declaration reaching
// it lands locally rather than leaking outward.
//
// Closures share mutation with their defining scope by holding the *Env
// itself, never a pointer to an individual binding, which is what makes
// inline values safe: nothing outside this file keeps an address into
// vars, so the slice is free to move when it grows.
type Env struct {
	parent *Env
	vars   []binding
	index  map[string]int // name → position in vars; nil while vars is scanned

	// ptrs interns the pointer to each binding whose address the script
	// has taken (pointer.go), indexed by position in vars, so `&x` is the
	// same *Pointer every time: == and map keys then work on pointers to
	// variables with Go's own identity, and a pointer-receiver method
	// called on a variable in a loop allocates its receiver once. nil
	// until the first `&`, which most scopes never see.
	//
	// It is ONE word, behind a pointer, because every block allocates an
	// Env: at 40 bytes it sat in the 48-byte size class, and a word fills
	// that for free, where an inline slice header would push every scope
	// into the 64-byte class to serve the few that take an address.
	ptrs *[]*Pointer
}

func NewEnv(parent *Env) *Env {
	return &Env{parent: parent}
}

// find returns the position of name in this scope alone, or -1.
func (e *Env) find(name string) int {
	if e.index != nil {
		if i, ok := e.index[name]; ok {
			return i
		}
		return -1
	}
	for i := range e.vars {
		if e.vars[i].name == name {
			return i
		}
	}
	return -1
}

// Define binds name in THIS scope, shadowing any outer binding. Defining
// a name the scope already holds replaces its value in place -- the
// redeclaration a REPL does all day (`x := 1`, later `x := 2`) -- so a
// scope never carries two entries for one name.
func (e *Env) Define(name string, v Value) { e.DefineTyped(name, v, nil) }

// DefineTyped is Define with a declared type for the new binding; typ
// nil is a dynamically typed binding. The caller has already coerced v
// to typ. A redeclaration replaces the type along with the value, so
// `x := 1` followed by `x := "s"` at a prompt rebinds x as a string, as
// a fresh declaration should.
func (e *Env) DefineTyped(name string, v Value, typ *TypeDesc) {
	if i := e.find(name); i >= 0 {
		e.vars[i].val = v
		e.vars[i].typ = typ
		return
	}
	if e.vars == nil {
		// Room for a typical scope in the one allocation it will make.
		//
		// Three, not four, because of the allocator's size classes: a
		// binding is 40 bytes since it gained its declared type, so four
		// is 160 bytes -- the next class up from the 128 four 32-byte
		// bindings used to fit in -- while three is 120 and stays in the
		// 128-byte class. Measured, the bigger class cost ~10ns on every
		// scope that declares anything. A function's parameter scope does
		// not depend on this guess; reserve sizes it exactly.
		e.vars = make([]binding, 0, 3)
	}
	e.vars = append(e.vars, binding{name: name, val: v, typ: typ})
	switch {
	case e.index != nil:
		e.index[name] = len(e.vars) - 1
	case len(e.vars) > envScanMax:
		// Crossing the threshold: index everything declared so far. This
		// happens once per scope, and in practice only to the globals.
		e.index = make(map[string]int, len(e.vars)*2)
		for i := range e.vars {
			e.index[e.vars[i].name] = i
		}
	}
}

// cell returns the address of name's value in the nearest scope that
// binds it. The pointer is valid only until the next Define into that
// scope (the slice may move); Get and Set use it immediately and nothing
// else may retain one.
func (e *Env) cell(name string) (*Value, bool) {
	for sc := e; sc != nil; sc = sc.parent {
		if i := sc.find(name); i >= 0 {
			return &sc.vars[i].val, true
		}
	}
	return nil, false
}

func (e *Env) Get(name string) (Value, bool) {
	c, ok := e.cell(name)
	if !ok {
		return nil, false
	}
	return *c, true
}

// Set assigns to an existing binding, walking outward. False if unbound.
// It stores v as given; assignment from script code goes through Assign,
// which applies the binding's declared type.
func (e *Env) Set(name string, v Value) bool {
	c, ok := e.cell(name)
	if !ok {
		return false
	}
	*c = v
	return true
}

// Assign is Set for a script assignment: when the binding has a declared
// type, v is converted to it or refused, exactly as a struct field write
// is (coerceField). found is false for an unbound name.
func (e *Env) Assign(name string, v Value) (found bool, err error) {
	for sc := e; sc != nil; sc = sc.parent {
		i := sc.find(name)
		if i < 0 {
			continue
		}
		return true, sc.vars[i].store(v)
	}
	return false, nil
}

// store is a script assignment's write into one binding, once the
// binding has been found: Assign finds it by walking the chain, the
// compiled evaluator by its slot cache (compile.go). Both write through
// here, so the rule a typed variable is held to cannot drift between them.
func (b *binding) store(v Value) (err error) {
	if b.typ != nil {
		if v, err = coerceField(*b.typ, v); err != nil {
			return err
		}
	}
	// An array a slice aliases is overwritten in place, as Go's is,
	// so the slice sees the new contents (array.go, "Owned boxes").
	// The count is read here rather than inside storeIntoOwned so
	// that every other assignment pays one load and no call.
	if ownedArrays.n.Load() != 0 && storeIntoOwned(b.val, v) {
		return nil
	}
	b.val = v
	return nil
}

// reserve sizes an empty scope's bindings for n names, so a scope whose
// size is known up front -- a call's parameters -- makes its one
// allocation at the right size instead of growing from Define's guess.
func (e *Env) reserve(n int) {
	if e.vars == nil && n > 0 {
		e.vars = make([]binding, 0, n)
	}
}

// newCallScope makes a function call's parameter scope, with room for n
// bindings and a return slot for nret values (see Interp.retBuf), all in
// ONE allocation.
//
// The scope used to be two allocations, the Env and the backing array
// reserve gave it, and a function's `return` allocated a third, the
// []Value carrying the results back. All three live exactly as long as
// the call does (or as long as something keeps the scope, such as a
// closure made in the body, or a caller holding the returned slice), so
// they are one block:
//
//	┌────────────────── one allocation ─────────────────┐
//	│ Env{parent, vars, ...} │ [n]binding │ [nret]Value │
//	└────────────┬───────────┴─────▲──────┴──────▲──────┘
//	             └─ vars = [:0:n] ─┘             └─ the return slot
//
// It is not a byte saving. Each block lands in the size class the parts
// summed to, e.g. 48+40+16 = 104 -> 112 against 48 + 48 + 16. What it
// saves is the allocator's per-object work, twice per call.
//
// The arrays are fixed sizes, so a shape is spelled out for each n up to
// four and each nret up to two. That covers nearly every script function,
// `(T, error)` included (N-066). More results get no slot (a nil slot makes
// the return allocate, as before), and more bindings fall back to the old
// two allocations, with no slot either. n is exact (callClosure counts the
// parameters and named results the scope will receive), so vars never
// outgrows the array. If it ever did, append would move it to the heap,
// which is correct, just not cheaper.
//
// The slot is exactly the size the function declares, and absent when it
// declares nothing. A value that is never used is 16 dead bytes, which for
// most n moves the block up a size class.
func newCallScope(parent *Env, n, nret int) (*Env, []Value) {
	if nret > 2 {
		nret = 0 // no slot that size, but the scope can still be one block
	}
	switch nret {
	case 0:
		switch n {
		case 1:
			b := new(struct {
				env  Env
				vars [1]binding
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, nil
		case 2:
			b := new(struct {
				env  Env
				vars [2]binding
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, nil
		case 3:
			b := new(struct {
				env  Env
				vars [3]binding
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, nil
		case 4:
			b := new(struct {
				env  Env
				vars [4]binding
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, nil
		}
	case 1:
		switch n {
		case 0:
			b := new(struct {
				env Env
				ret [1]Value
			})
			b.env.parent = parent
			return &b.env, b.ret[:]
		case 1:
			b := new(struct {
				env  Env
				vars [1]binding
				ret  [1]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		case 2:
			b := new(struct {
				env  Env
				vars [2]binding
				ret  [1]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		case 3:
			b := new(struct {
				env  Env
				vars [3]binding
				ret  [1]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		case 4:
			b := new(struct {
				env  Env
				vars [4]binding
				ret  [1]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		}
	case 2:
		switch n {
		case 0:
			b := new(struct {
				env Env
				ret [2]Value
			})
			b.env.parent = parent
			return &b.env, b.ret[:]
		case 1:
			b := new(struct {
				env  Env
				vars [1]binding
				ret  [2]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		case 2:
			b := new(struct {
				env  Env
				vars [2]binding
				ret  [2]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		case 3:
			b := new(struct {
				env  Env
				vars [3]binding
				ret  [2]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		case 4:
			b := new(struct {
				env  Env
				vars [4]binding
				ret  [2]Value
			})
			b.env.parent, b.env.vars = parent, b.vars[:0]
			return &b.env, b.ret[:]
		}
	}
	// n == 0 without a slot: a bare Env, as NewEnv makes; reserve does
	// nothing for 0. Otherwise n is past the shapes.
	e := NewEnv(parent)
	e.reserve(n)
	return e, nil
}

// typeOfBinding returns the declared type of the nearest binding of name,
// or nil when it is unbound or dynamically typed.
func (e *Env) typeOfBinding(name string) *TypeDesc {
	for sc := e; sc != nil; sc = sc.parent {
		if i := sc.find(name); i >= 0 {
			return sc.vars[i].typ
		}
	}
	return nil
}

// hasLocal reports whether name is bound in this scope itself, ignoring
// its parents.
func (e *Env) hasLocal(name string) bool { return e.find(name) >= 0 }
