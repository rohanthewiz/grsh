# Session: N-055, `x := g()` Drops Only a Declared Error

Session: f364d29d-5d18-4b5e-8b74-599e1cad2889
Date: 2026-12-02

## Ask

The user pasted Next-list item N-055, raised in the previous session
(`2026-1202-1403-n054-spread-and-loud-errors`). `x := g()` dropped g's
last result whenever that value was an error or nil. A nil error and a
nil `*P` arrive as the same untyped nil, so `x := pair()` for `func
pair() (int, *P) { return 7, nil }` bound 7 and silently lost the
pointer, where Go refuses. N-054's `Interp.lastSig` already records
each call's declared results, which answers this question. The item
also suggested taking Go's wording for the mismatch message.

## Go's actual messages

Checked against `go build -gcflags=-e` (go1.25.4) rather than from
memory. One detail differs from the item's draft: Go names the callee
without parentheses.

| Source | Go's message |
|---|---|
| `x := pair()` | `assignment mismatch: 1 variable but pair returns 2 values` |
| `a, b := one()` | `assignment mismatch: 2 variables but one returns 1 value` |
| `x := t.pair()` | `... 1 variable but t.pair returns 2 values` |
| `f, g := 1, 2, 3` | `assignment mismatch: 2 variables but 3 values` |
| `y := none()` / `a, b := none()` | `none() (no value) used as value` |
| `var z = pair()` | `multiple-value pair() (value of type (int, *P)) in single-value context` |
| func literal | `... but func() (int, *P) {…} returns 2 values` |

Go positions all of these at the right-hand side, not the targets.

## What changed

**`internal/interp/expr.go`**

- `assignRHS`: when a call yields one value more than there are
  targets, the extra value is dropped only if `in.lastSig.errLast()`
  says the last result is declared `error`. The nil-or-error test on
  the value then decides between a drop and an abort, as before. A
  typed nil that implements error is still a live error, as `isNil`
  documents. `$(...)` stays exempt.
- **No value-based fall-back.** Only a call can reach this path: the
  one other multi-valued kind is a type assertion, which is answered
  earlier for a single target. Every call with 2+ results except
  `$(...)` records its signature in `callClosure` or `callReflect`,
  including methods through `callStructMethod` and
  `callThroughPointer`, and no builtin returns 2 values. A fall-back
  would let `x := g()` and `upper(g())` (singleOf, same field)
  disagree about the same g.
- New `assignMismatch(as, n)` gives Go's wording for every count
  mismatch, positioned at `as.Rhs[0]`. `calleeText` spells `$(...)`
  instead of the transform's `__capture`, and `func literal` because
  `exprText` has no FuncLit rendering. `countOf` matches Go's
  `measure()` plurals.
- Also fixed: the single-target type-assertion check now Unparens, so
  `x := (v.(int))` no longer reaches the general path as two values
  and fails as a count mismatch. This was pre-existing, in the same
  function.

**Docs:** `docs/LANGUAGE.md`'s error-return convention now says that
only a declared `error` is dropped, and that mismatches use Go's
wording.

## Tests

- `internal/interp/multivalue_test.go`, new assignment section:
  - `TestAssignReadsTheDeclaredResultsNotTheValues`: a script
    function, a method (via the `__m_T_pair` spelling the interp
    harness needs), a registry `(string, bool)`
    (`strings.CutPrefix`), and `=` as well as `:=`.
  - `TestAssignStillAppliesTheErrorConvention`: a nil error is
    dropped and a non-nil one aborts, for 1 and 2 targets, from
    script and registry functions.
  - `TestAssignIsNotFooledByCallsInsideG`: (T, error) calls made
    inside g, including deferred ones, don't make g look like one.
  - `TestAssignMismatchIsGosMessage`: call form, list form, no
    value, func literal.
  - `TestAssignParenthesisedTypeAssertion`.
- `internal/interp/call_test.go`: one expectation updated, `1 variables
  but 0 values` → `f() (no value) used as value`.
- `internal/runner/errors_test.go` `TestErrorPositions`, two rows:
  - A real `func (r T) pair()` method, pinning the message at Go's
    column (`err.grsh:5:6`).
  - `a, b, c := $(true)`, pinning the `$(...)` spelling. Captures
    need the transform's side table, so this can't live in the interp
    harness.

`go test ./...` passes across all 15 packages; `gofmt` and `go vet` are clean.
The CLI probes print Go's message for `x := pair()`, and `x :=
(v.(int))` prints 3.

## Found on the way

- `var n, err = strconv.Atoi("12")` fails with `declaration needs a
  type or a value`. evalDecl evaluates each name's value with eval1,
  so one call can never fill two names. Raised as N-056 (medium).
- `func (T) pair() ...` with an unnamed receiver doesn't parse.
  `methodRe` in `internal/transform/transform.go` requires a receiver
  name, so the declaration is never rewritten. Raised as N-057 (low).
  The runner test uses a named receiver for this reason.

## Next

Closed: N-055. Declined: None. Raised: N-056, N-057. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
