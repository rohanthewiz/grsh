# Session: N-005, Pointers and Fixed-Size Arrays

Session: 462b9906-ae4e-4f79-80fc-3282c9bfad87
Date: 2026-12-02

## Ask

The user pasted N-005, the last of grsh's type-position gaps: pointer
types (`*P` beyond method receivers) and fixed-size arrays. The item
already said both were value-semantics work rather than parsing work.

## What changed

### One idea under both features: the place

A *place* is an assignable location: a variable's binding, a slice
element, an array element, a struct field, a map entry, a heap cell, or
`*p`. Each place can be read and written (`internal/interp/pointer.go`).

- **A pointer is a place the script holds.** `&x` hands one out, and `*p`
  reads or writes it.
- **An array element write goes back through a place.** An array held in
  an interface cannot be written, so `arr[i] = v` copies the array,
  changes the copy, and stores the copy through the array's own place.
  That place may itself be a field, another array's element, or a
  pointer's target, which is what makes `grid[1][2] = 5` and
  `s.Cells[4] = 1` work at any depth.

```
&x          binding x in the scope that declares it   (plVar)
&xs[i]      the slice element, aliased as Go's is      (plElem)
&s.F        field F of whatever lives at s's place     (plField, path)
&arr[i]     element i of whatever lives at arr's place (plArrElem)
&P{...}     a fresh anonymous cell; so are new(T)      (plCell)
*p          whatever p names                           (plDeref)
```

**Some places record a path; others capture a reference.**

- A reference on the way to the target (a slice, a pointer) is captured
  when `&` runs, as Go evaluates `p` once in `&p.F`.
- A value on the way (a variable, a struct, an array) is re-read through
  its own place on every access.

The case that decides it: Go's `p := &s.F; s = P{F: 9}` makes `*p` read 9,
because Go overwrites `s` in place. grsh's `s = ...` rebinds `s` to a
fresh `*StructVal`, so a field pointer that held the old struct would go
stale. A path follows the rebinding.

**Every sub-expression is evaluated once.** `placeOf` evaluates each part
of the target a single time, so `grid[next()][1] = 5` calls `next` once
even though the write comes back through `grid[next()]`.

### Pointers

- **Representation.** Every pointer is a `*Pointer`, which embeds its
  place. The type `*T` resolves to `TypeDesc{RT: pointerType, el: &T}`;
  the target rides in `el`, as a slice's element does.
- **`&x` is canonical.** It is interned per scope in `Env.ptrs`, so
  `&x == &x` and `&x` works as a map key with Go's identity. `&T{}` and
  `new(T)` are their own cells, so they are canonical too.
  - `Env.ptrs` is one word behind a pointer. `Env` was 40 bytes and sat
    in the 48-byte allocation class, which the word fills for free. An
    inline slice header would have pushed every scope into the 64-byte
    class.
- **`&xs[i]` and `&s.F` are built per use.** `==` compares them by
  location (`samePlace`).
- **Type checks.** A declared `*T` (a variable, a parameter, a field, or
  `p := &x`) is held to its target by `coercePointer`. It checks and never
  converts, so typing a pointer parameter costs none of the aliasing that
  converting a container would.
- **Self-reference.** `Next *Node` may name the struct being declared
  (`Interp.declaring`), as may `[]*Node` and `map[K]*Node`.
  - A pointer needs nothing from its target to exist: its zero is nil,
    and it is comparable whatever it points at. That is why it is the one
    reference allowed before a declaration finishes.
  - The struct signature now spells pointer targets out (`*{A|...}`), and
    a self-pointer as `*^`, so `X *A` and `X *B` stop signing alike.
  - `sameDeclaration` treats two self-pointers as the same field, so
    N-008 still holds for a self-referencing struct.
- **Pointer receivers get a real pointer.**
  - On a variable, the receiver is the binding's interned pointer, so a
    method can replace its struct whole (`*c = C{}`) or keep the pointer.
  - On an element, a field or a temporary, the receiver is `plStruct`:
    the struct in hand. Every location owns its struct, so that struct
    *is* the location's memory, and `*c = C{}` copies the fields into it.
    This cut an element's pointer-method cost from +69% to +24%. It is
    exact for anything the method does, but does not follow a later
    `xs[i] = P{}` (N-049).
  - A method called on a nil `*Node` runs with a nil receiver when the
    variable, parameter or field holding the nil declares `*Node`
    (`declaredPointee`). This is the recursive `Len` idiom.
- **Printing follows Go's `%v`.**
  - A pointer to a struct, array, slice or map prints as `&` plus the
    value (`&P{X: 1}`).
  - Any other pointer, and any pointer nested inside a printed value,
    prints as an address. That keeps a cycle from printing forever.
  - `%T` and the inspector name pointers `*P`. A `[]*P` reads its target
    off an element.
- **Smaller pieces.**
  - `new(T)` works; it used to be refused.
  - `p.F` and `p.M()` dereference automatically.
  - `p[i]`, `len(p)` and `range p` work on a pointer to an array.
  - `[]*P{{1}}` elides `&P`.
  - A nil dereference is a recoverable runtime error with Go's message.
  - `loopCaptures` treats `&` like a closure, so `&i` taken in three
    iterations of a `for i := ...` loop is three pointers.

### Arrays (`internal/interp/array.go`)

- **Representation.** `[N]T` is a native `reflect.ArrayOf(N, slotType)`,
  built over the minted slot type as a slice is, so `[2]P` and `[2]Q`
  differ. Go's `==`, map keys (`map[[2]int]bool`), `fmt` and `x.([3]int)`
  all come for free.
- **Literals.** `[...]T{...}` counts its own elements, keyed elements
  work, and the length may be any integer expression (Go requires a
  constant).
- **Arrays of structs are the special case.** Their structs are held by
  pointer.
  - `copyOnStore` copies them, deeply.
  - `zeroStore` fills their zero with real structs, at every birth: a
    `var`, a literal, `make` of a slice of them, a map miss, a field's
    zero.
  - `newZero` copies an array-of-structs field per instance.
  - `==` compares them field-wise.
  - They are refused as a map key, or as part of a struct key, rather
    than hashed by struct identity.
- **Slicing an array copies it.** An array in an interface cannot be
  aliased, so reads through the slice are right but writes do not reach
  the array. This also fixes a `reflect` panic when slicing a registry
  `[N]byte`.

### Classifier: rule 7b

A line starting `*p = 5` used to run as a SHELL line. `*p` globbed, and
in one test it matched a file (`testdata`) and ran it. A dereference of a
declared name followed by Go punctuation is now Go:

- `*p = 7`, `*p++`, `**pp = 1` and `*a, *b = *b, *a` are Go.
- `*q = 1` (undeclared), `*p extra` and `*.txt` stay shell.

### Keeping the hot paths cheap

The first working version cost +3–8% on every loop shape and +23–69% on
some writes and method calls. I took the pieces apart one at a time
against compiled old and new test binaries:

- **`copyOnStore`.** A two-case type switch (`*StructVal`, `int`), then
  `reflect.ValueOf(v).Kind()`, which is a flag read. The longer type list
  compiled to a hash search and measured slower.
- **`coerceField`.** It tests `d.el != nil` before `d.RT == pointerType`:
  `el` is nil for every scalar and already in hand, while `pointerType`
  is a global load.
- **Writes.** `pureExpr` lets `s.Items[i] = v` and `grid[i][j] = v` with
  slices evaluate the old way. Only an array, or an impure container,
  pays for `placeOf`.
- **Container bases.** They stay on the stack (`baseRef`) unless a path
  place keeps them. Before this fix they cost two 144-byte allocations
  per write.
- **Receivers.** A pure receiver is evaluated cheaply; a variable's
  pointer comes straight from the name (`pointerToName`); and the method
  is looked up once instead of twice.

Measured minimum of five interleaved runs, Apple M3. Allocations are
unchanged on every pre-existing benchmark.

| shape | before | after | |
|---|---|---|---|
| Loop/plain | 114.3 | 116.1 | +1.6% |
| median of the 28 existing shapes | | | +2.8% |
| write `grid[i][1] = i` ([][]int) | 166.4 | 179.3 | +7.8% |
| value-receiver method on a variable | 300.8 | 315.0 | +4.7% |
| pointer-receiver method on a variable | 266 | 307 | +15%, 0 allocs |
| pointer-receiver method on an element | 281 | 348 | +24%, +1 alloc |

The pointer-receiver rows are the price of the receiver being a real,
typed `*T` that the method body dereferences on every field access. The
extra allocation is the element receiver's `Pointer`.

## Verification

- **Go parity.** `internal/runner/pointers_test.go` holds 46 programs
  that are also valid Go. Each expected output is what `go run` printed
  (types and funcs hoisted into a main package), not what grsh was
  believed to print. They run through the whole pipeline: classify,
  transform, interpret.
- **grsh-specific behaviour.** `internal/interp/pointer_test.go` and
  `array_test.go` cover printing, type names, the inspector, error
  messages, declared-type checks, path semantics, and the pinned
  divergences.
- **Classifier.** `TestDerefOfADeclaredName` covers rule 7b.
- **Golden script.** `testdata/scripts/pointers_arrays.grsh` covers a
  linked list, pointer methods, `*p` lines, `new`, and arrays alongside
  shell lines.
- **Guard pass, 17 mutations, all bite.** Two missed at first:
  - Breaking `newZero` was caught nowhere, because every ordinary store
    copies the struct anyway. `make([]W, n)` is the caller with no store
    in between, so the test goes through `make`.
  - The self-pointer test asserted `x.(*Node)`, which compares minted
    storage that two declarations share. It now asserts `x.(Node)` and
    `==`, which compare struct-type identity.
- **Final run.** `gofmt -l` is empty, `go vet ./...` is clean, and
  `go test ./...` passes. `go test -race` over `interp`, `runner` and
  `classify` is green.

Two existing tests pinned the old refusals and were updated: `new(int)`
and `make([3]int)` (Go's own refusal now). `docs/LANGUAGE.md` gained the
Pointers and Arrays bullets, rule 7b, four semantics notes for the
divergences, and lost "fixed-size arrays, pointers" from Not supported.

## Next

Closed: N-005. Declined: None. Raised: N-049. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
