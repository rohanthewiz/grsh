# Session: N-049, Struct Clause Variables Are Per-Iteration

Session: 7e4a82c4-cb15-4715-9b86-50d133fbf580
Date: 2026-12-02

## Ask

The user pasted N-049, the six things N-005 (pointers and arrays) left
behind. Each was already documented in LANGUAGE.md. The session fixed
item (5), which turned out to be wider than the item said, and left the
other five open with the reason for each.

## What changed

### Item (5) was one symptom of a wider bug

The item said: a pointer-receiver call on a `for i := ...` clause
variable takes its address without `loopCaptures` seeing it, so a method
that keeps its receiver shares one cell across iterations.

Probing it against `go run` showed the capture scan was only half of it.
A **struct** clause variable was shared across iterations even when the
scan did fire, because the per-iteration cell was defined with the
holder's value as-is. A struct is held as a `*StructVal`, so every
iteration's cell named the same struct, and the post statement's `c.N++`
wrote through all of them.

| loop over `for c := (C{}); c.N < 3; c.N++` keeps | Go | grsh before | grsh now |
|---|---|---|---|
| `c.Keep()` (pointer method returning its receiver) | `0 1 2` | `3 3 3` | `0 1 2` |
| `&c` | `0 1 2` | `3 3 3` | `0 1 2` |
| a closure reading `c.N` | `0 1 2` | `3 3 3` | `0 1 2` |
| `w.In.Keep()`, `w.Arr[1].Keep()` | `0 0 1 10 2 20` | `3 30 3 30 3 30` | matches Go |

Only the first row was on the list. Range loops were already right:
`evalRange` copies each element into a fresh scope.

A third defect sat in the same lines. The per-iteration cell was made
with `Define`, which drops the declared type, so a loop holding a closure
accepted `i = "s"` for an `int` clause variable while the same loop
without one refused it.

### The fix (`internal/interp/interp.go`)

- **The per-iteration cell is a copy.** `evalFor` now defines each
  iteration's cell as `copyOnStore(holder value)` with the holder's
  declared type (`DefineTyped`). The copy-back to the holder is
  unchanged; the next iteration copies again, so iteration k's struct is
  never touched after iteration k ends, as in Go 1.22.
- **The capture scan sees implicit `&`.** `loopCaptures` became a method
  taking the clause scope, and asks `ptrMethodOnClause` about every
  call. That answers true for a pointer-receiver method called on storage
  *inside* a clause variable:

  ```
  c.Keep()          the variable itself           counts
  w.In.Keep()       a struct field of it          counts
  w.Arr[1].Keep()   an array element of it        counts
  w.Items[0].Keep() a slice element               no: every copy shares it, in Go too
  w.P.Keep()        a pointer's target            no: not part of the variable
  c.Val()           a value receiver              no: the method gets a copy
  c.F()             a func-typed field            no: not a method
  d.String()        a registry value's method     no: runs on a reflect copy
  ```

  `clauseStorage` walks the receiver expression from the clause
  variable outward through fields and array elements, reading the live
  values that `Init` just produced, and stops at anything the variable
  only refers to. Whether `.Keep` is a pointer method is not syntax, so
  it is answered from the struct's method table at loop start. A typed
  `:=` cannot change the struct's type, so the answer holds for the whole
  loop.
- **Cheap questions first.** An ordinary call's receiver is a package
  name or an outer variable, which `clauseStorage` turns away with one
  scan of the clause scope's few bindings. A name that is a field is
  skipped before `lookupMethod`, which builds a string.

### What was left, and why

N-049 stays Open, with item (5) marked done and the reason recorded for
each remaining item:

- **(1) slicing an array copies it,** so writes through `a[:]` do not
  reach `a`. Fixing it needs arrays held addressable rather than as
  immutable interface boxes.
- **(2) `[]*P` does not check its pointers' targets.** Fixing it needs a
  minted storage type per pointer target, as structs are minted.
- **(6) a pointer method on `xs[i]` gets the struct in hand,** not the
  slot. This was N-005's deliberate trade for speed (+69% down to +24%).
- **(3) arrays of structs as map keys** would touch every place a map
  key is encoded or decoded.
- **(4) `&xs[i]` as a map key** needs an identity table holding weak
  references; doing it at every `&xs[i]` would slow the common
  `p := &xs[i]` idiom. `&s.F` alone could be interned on its variable's
  pointer.

(1), (2) and (6) are representation trades, each with a fast-path cost to
measure first. Declining some of them is the user's call.

## Verification

- **Go parity.** Five new programs in `internal/runner/pointers_test.go`,
  each expected output taken from `go run`. One is the counter-case: a
  slice element inside the clause variable is shared, and Go prints
  `2 2 2`.
- **grsh-specific.** `internal/interp/scope_test.go` gained:
  - `TestScopeLoopStructClauseVarIsCopiedPerIteration`: closures over a
    struct clause variable. This uses `[]any`, because `[]func()` is not
    a supported type.
  - `TestScopeLoopCapturedClauseVarKeepsItsType`: `i = "s"` is refused
    with and without a closure.
  - `TestLoopCapturesSeesPointerMethodsOnClauseVars`: the scan's verdict
    on 12 loop shapes, asked directly, because an over-eager scan shows
    up only as a slower loop. Values holding a func literal or an `&` are
    built in the setup, since the scan covers `Init` too.
- **Mutation pass.** Each of these mutations failed at least one test:
  dropping the copy, dropping the type, dropping the new scan, counting
  value methods, walking into slices, skipping the array step, and
  skipping the field step. Removing the field-name check survives, as
  expected: a field and a method cannot share a name, so the check only
  saves the `lookupMethod` string build.
- **Speed.** Old and new test binaries were run interleaved, minimum of
  several runs:
  - The `BenchmarkLoop` shapes are unchanged, within noise.
  - A deliberately worst-case shape (an inner loop with four calls,
    restarted 300 times for 3 iterations each) measured +4.5% once and
    +1.8% on a rerun of 8. That is noise-level for a shape built to
    stress the scan, so no per-ForStmt cache was added.
  - `TestLoopAllocationShape` is unmoved.
- **Final run.** `gofmt -l` is empty, `go vet ./...` is clean, and
  `go test ./...` passes. `go test -race` over `interp` and `runner` is
  green.

`docs/LANGUAGE.md`'s Pointers bullet now says the per-iteration rule
covers a struct clause variable and a pointer method's implicit `&`.

## Next

Closed: None. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: N-049.
Full list: `ai_docs/todo/next-list.md`.
