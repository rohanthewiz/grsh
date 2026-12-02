# Session: N-057, a Method With an Unnamed Receiver Parses

Session: 1f69637c-c1d2-44e1-82c6-58d76c7feab4
Date: 2026-12-02

## Ask

The user pasted Next-list item N-057, raised in
`2026-1202-1415-n055-declared-error-in-assignment`. `func (T) pair()
...` is legal Go but failed with `expected ';', found '{'`. The
transform's `methodRe` required a receiver name, so the declaration
was never rewritten to `__m_T_pair := func(...)` and reached go/parser
as a declaration inside `__main`. N-055 had worked around it with a
hand-written `__m_T_pair := func(T) ...` in
`internal/interp/multivalue_test.go`. The item proposed making the
name group optional and substituting `_` when the name is missing.

## What changed

**`internal/transform/transform.go`**

- `methodRe`'s receiver-name group is now optional:
  `\(\s*(?:(NAME)\s+)?(\*?)\s*(TYPE)\s*\)`. It stays unambiguous
  without lookahead. In `(T)` the group takes `T`, then needs
  whitespace and finds `)`, so it matches nothing and `T` goes to the
  type group. In `(*T)` the group cannot start at `*`. `(p T)`,
  `(p *T)`, `(T)`, `(*T)` and `( * T )` all match. The regex has a doc
  comment naming its five groups. gofmt then dropped `topFuncRe`'s
  alignment, because a comment line ends an alignment run.
- `rewriteGoChunk` emits a missing name as `_`: `func (T) Get(k int)`
  becomes `__m_T_Get := func(_ T, k int)`. A bare `T` was rejected.
  With named parameters, `func(T, k int)` parses as two `int`
  parameters named `T` and `k`, so the receiver would bind silently to
  the wrong slot instead of failing.
- The ColEdit is unchanged, as the item expected. The hoist is still
  one contiguous replacement of the declaration's opening, and only
  the emitted head's length differs.
- The interpreter needed nothing: `call.go` already binds a parameter
  named `_` by skipping it, and method dispatch looks methods up by the
  `__m_<Type>_<Name>` global name alone.

**`docs/LANGUAGE.md`**: the Struct methods bullet now says the
receiver may be unnamed, as in Go (`func (Point) Kind() string`).

## Not fixed, raised as N-060

A method whose own parameters are unnamed still fails, with either
receiver form. `func (t T) f(int) int` hoists to `func(t T, int)`, and
`func (T) f(int)` to `func(_ T, int)`. Both mix named and unnamed
parameters, which go/parser refuses (`missing parameter type`, checked
on the CLI). This predates N-057, and plain `func g(int) int` works.
The failure is loud and at the declaration. A fix has to read the
method's parameter list, which may span lines, and pick one form: all
unnamed (`func(T, int)`, possible only for an unnamed receiver) or all
named (`func(t T, _ int)`, which needs a second edit and a second
ColEdit). The user was told before the commit, and it was raised at
low value.

## Tests

- `internal/transform/transform_test.go`:
  - `TestMethodHoistForEveryReceiverSpelling`: the exact emitted head
    for `(p P)`, `(p *P)`, `(P)`, `(*P)`, `( * P )` and a
    no-parameter `(P)`, plus a go/parser parse of each emitted program.
  - `TestEachRewriteKeepsPositions` gained "method with an unnamed
    receiver" and "pointer method with an unnamed receiver". Each has a
    token after the hoist, which is where an uncorrected column would
    be off by the hoist's growth.
  - With HEAD's transform.go put back temporarily, both tests fail.
    With the fix they pass.
- `testdata/scripts/struct_methods.grsh/.want`: a `Unit` type with
  `func (Unit) Name()` and `func (*Unit) Times(k int)` prints `unit
  30`. `TestTransformPreservesLinesAndColumnsOverTheGoldenScripts`
  also position-checks this script.

`go test ./...` passes across all 15 packages, and `gofmt` and `go
vet` are clean.

## Commits

- `c07b906` func (T) f() parses: the method hoist takes an unnamed
  receiver (N-057)

## Next

Closed: N-057. Declined: None. Raised: N-060. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
