package interp

// Value is a script value: native Go values boxed in any. The only
// interpreter-owned types are *Closure (and *StructVal in a later
// milestone); everything else flows to/from stdlib functions unwrapped.
type Value = any

// binding is one name in a scope, with its value held inline.
type binding struct {
	name string
	val  Value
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
func (e *Env) Define(name string, v Value) {
	if i := e.find(name); i >= 0 {
		e.vars[i].val = v
		return
	}
	if e.vars == nil {
		// Room for a typical scope in the one allocation it will make.
		e.vars = make([]binding, 0, 4)
	}
	e.vars = append(e.vars, binding{name: name, val: v})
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
func (e *Env) Set(name string, v Value) bool {
	c, ok := e.cell(name)
	if !ok {
		return false
	}
	*c = v
	return true
}

// hasLocal reports whether name is bound in this scope itself, ignoring
// its parents.
func (e *Env) hasLocal(name string) bool { return e.find(name) >= 0 }
