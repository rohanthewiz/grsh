# Session: N-056, `var a, b = g()` Binds Every Result

Session: 58fd8993-e8de-4c4e-b10a-72dfe1d332b7
Date: 2026-12-02

## Ask

The user pasted Next-list item N-056, raised in the previous session
(`2026-1202-1415-n055-declared-error-in-assignment`). `var n, err =
strconv.Atoi("12")` failed with `declaration needs a type or a value`.
evalDecl evaluated each name's value with eval1, so one call on the
right filled the first name through the single-value rule and left the
second with nothing. The item proposed sending a one-value, many-name
spec through assignRHS's rules, then applying the spec's type to each
name.

## Go's actual messages

Checked against `go build -gcflags=-e` (go1.25.4). A declaration has
one check that `:=` lacks: types2's `Checker.arity`, which runs before
the count check.

| Source | Go's message | Placed at |
|---|---|---|
| `var a, b, c = 1, 2` | `missing init expr for c` | the name `c` |
| `var a, b, c int = 1, 2` | `missing init expr for c` | the name `c` |
| `const a, b = 1` | `missing init expr for b` | the name `b` |
| `var d, e = 1, 2, 3` | `extra init expr 3` | the value `3` |
| `var c, d = 1, "s", pair()` | `extra init expr pair()` | the value |
| `var f, g = one()` | `assignment mismatch: 2 variables but one returns 1 value` | the right side |
| `var h, i = 1` / `var j, k int = 1` | `assignment mismatch: 2 variables but 1 value` | the right side |
| `var l, m, n = pair()` | `assignment mismatch: 3 variables but pair returns 2 values` | the right side |
| `var o, p = none()` | `none() (no value) used as value` | the right side |
| `var x = pair()` | `multiple-value pair() (value of type (int, *P)) in single-value context` | the call |

The item's premise for the last row was right. One name with one value
is single-value context for a `var`, unlike `x := pair()`, which gets
the assignment-mismatch wording. A const spec never takes the
one-value, many-name form: `arity` reports a missing init expr for a
const whatever the right side is, since a constant cannot come from a
call.

## What changed

**`internal/interp/expr.go`**

- `assignRHS(env, nLhs, rhs)` and `assignMismatch(nLhs, rhs, n)` take
  the target count and the right side instead of an `*ast.AssignStmt`.
  Their rules only ever read `len(as.Lhs)` and `as.Rhs`, so a
  `ValueSpec` can now use them. `assign` is their other caller and
  passes `len(as.Lhs), as.Rhs`. Inside assignRHS, the single
  expression is now named `e`; the body is otherwise unchanged.
- evalDecl now handles a spec with values through the new
  `declareValues`. The no-value path (zero of the declared type, or
  `declaration needs a type or a value`) stays in evalDecl. It keeps
  `copyOnStore(typ.Zero())` per name, so its behaviour is exactly as
  before.
- `declareValues(env, tok, vs, typ)`:
  1. **Go's arity check first.** `l < r` gives `extra init expr X` at
     `values[l]`. `l > r` with a const, or with `r != 1`, gives
     `missing init expr for N` at `names[r]`. The case `l > 1, r == 1`
     for a var is left to the count check, since it may be one call
     with that many results.
  2. **The right side, whole.** One name (and so one value) uses eval1
     into a `[1]Value` stack array. Everything else goes through
     `assignRHS`: its list form evaluates pairwise specs with eval1 per
     value, and its single-expression form applies the count check, the
     declared-error drop, `$(...)`'s `(string, error)`, and comma-ok on
     `m[k]` and `x.(T)`. A count that still doesn't fit goes to
     `assignMismatch`.
  3. **Convert and type everything, then bind everything.**
     `constantFits` and `coerceField` run against the value's source
     expression: `values[i]` for a pairwise spec, the one expression
     otherwise, which is also where a conversion error is placed.
     `inferredTypeIn` runs only for a pairwise spec, because a call's
     result is not self-typed (as `v, err := f()` infers none). Types
     go into a `[4]*TypeDesc` stack buffer. Only then is any name
     bound.
- New `initText(e)` spells an extra initializer. A call is spelled as
  `callText` gives it, `$(...)` as the script wrote it, and anything
  else through `exprText`. Where `exprText` has no rendering (it
  returns "expression", e.g. for a BinaryExpr), the message is the
  bare `extra init expr` and relies on its position.

### The order change

Go's spec: the scope of a variable declared in a function begins at
the **end** of its VarSpec. The old loop evaluated, converted and bound
one name at a time, so a later value saw the earlier new name:
`var x, y = y, x` didn't swap, and `var a, b = 1, a` gave `1 1`.
`inferredTypeIn` was affected too, because it looks up the binding an
identifier names. Evaluating, converting and typing everything before
binding fixes all three. This matches `:=`, and it was needed anyway
for one call to fill several names.

### Silent outcomes now refused

- `var a, b, c int = 1, 2` used to give `c` the zero value. It is now
  `missing init expr for c`.
- `var a, b = 1, 2, 3` used to never evaluate the `3`. It is now
  `extra init expr 3`.

### Allocation

- `go build -gcflags=-m` shows `one` and `tbuf` stay on the stack.
- `var x = i` in a loop body costs what `x := i` costs, 3 allocations
  per iteration, both before and after the change.
- `var x int = i` costs 4. That was measured on an untouched HEAD
  worktree too, so it is not new. The source is evalDecl's `typ = &d`
  (`moved to heap: d`): the binding keeps the resolved `*TypeDesc`.
  The user was told about this and offered it as a `[perf]` item; it
  was not raised.

**Docs:** `docs/LANGUAGE.md`'s error-return convention gained a
paragraph. A `var` binds as `:=` does, its type converts every name,
the right side is evaluated before any name is bound, and arity uses
Go's words.

## Tests

- `internal/interp/multivalue_test.go`, new declaration section:
  - `TestVarSpecBindsEveryResult`: registry `(T, error)` with nil and
    live errors (two names never abort), a script `(T, U)`,
    `strings.CutPrefix`, comma-ok on a map and on type assertions, and
    a blank name.
  - `TestVarSpecAppliesTheErrorConvention`: a declared error is
    dropped when nil and aborts when live, for two names from a
    three-result function and for one name.
  - `TestVarSpecTypeAppliesToEveryName`: `var a, b int64 = two()`
    gives `int64` for both and is held to its type later (`a = 1.9` →
    1). A string result for an `int` spec is refused.
  - `TestVarSpecCountIsGos`: every row of the table above, plus a
    multi-valued call in a pairwise list.
  - `TestVarSpecBindsAfterItsWholeRightSide`: `var x, y = y, x` swaps
    from the outer pair, and in `var a, b = 1, a` b reads and is typed
    from the outer string `a`. The old code printed `1 1` and refused
    the later string assignment.
  - `TestVarSpecCostsWhatDefineCosts`: measured with
    `perIterationAllocs`. A one-name var equals `:=`, and a typed one
    equals `:=` + 1. It is checked against `:=` rather than pinned to
    a count, so `bench_test.go`'s loop shapes remain the only place a
    baseline lives.
- `internal/runner/errors_test.go` `TestErrorPositions`, three rows:
  - `missing init expr for c` at `err.grsh:2:11`.
  - `extra init expr $(...)` at `err.grsh:1:12`, pinning the capture
    spelling.
  - `var a, b, c = $(true)` gives `3 variables but $(...) returns 2
    values`.
- `testdata/scripts/var_decls.grsh/.want`: `var n, err =
  strconv.Atoi("12")` and `var out, cerr = $(false)`.

`go test -count=1 ./...` passes across all 15 packages; `gofmt` and
`go vet` are clean. CLI probes covered every happy-path and error case
above, with columns matching Go's (Go's are one more only because the
probe file was tab-indented).

## Next

Closed: N-056. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
