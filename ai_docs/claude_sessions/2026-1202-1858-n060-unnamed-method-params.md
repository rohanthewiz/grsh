# Session: N-060, a Method's Unnamed Parameters Are Named `_`

Session: 982669c7-93e2-4e34-9aab-a4b18256dc0c
Date: 2026-12-02

## Ask

The user pasted Next-list item N-060, raised in
`2026-1202-1453-n057-unnamed-method-receiver`. `func (t T) f(int) int`
is legal Go, but the method hoist emitted `__m_T_f := func(t T, int)`.
That list mixes named and unnamed parameters, so go/parser refused it
with `missing parameter type`. An unnamed receiver had the same
problem, because N-057 emits it as `_ T`. The item asked for one form:
all unnamed (possible only with an unnamed receiver) or all named (a
second edit inside the list).

## Reproduced

A four-line script failed at `2:17: missing parameter type`. It had a
named receiver with `(int)`, an unnamed receiver with `(int, string)`,
and a pointer receiver whose `(int, ...string)` list spans lines.
After the fix it prints `3 7 4`.

## Decision: all named

The receiver is always a named parameter: `t T`, or `_ T` since N-057.
So every unnamed method parameter is named `_`:

    func (t T) f(int) int           →  __m_T_f := func(t T, _ int) int
    func (T) g(int, ...string) int  →  __m_T_g := func(_ T, _ int, _ ...string) int

The all-unnamed form (`func(T, int)`) was not taken. It works only
when the receiver is also unnamed, so it would be a second code path
covering a subset of the first. The interpreter needed nothing.
`flattenParams` (call.go) already binds an unnamed parameter as `_`,
so naming it `_` explicitly gives the same binding.

## What changed

**`internal/transform/params.go`** (new)

- `unnamedParamSites(lines, open)` returns the script positions (chunk
  line, byte offset) where `_ ` goes. It returns nil for an empty list,
  for already-named parameters, and for a list that cannot be read as
  Go.
- `matchParamParen` finds the list's closing paren with go/scanner, on
  the chunk joined from `open` onward. The list can span lines, and a
  `)` inside a string, rune or comment does not end it. Only
  parentheses are counted, because brackets and braces are balanced in
  any legal list. Any ILLEGAL token or scanner error gives up. The
  likely cause is a `$(...)` capture where a parameter should be, and
  go/parser then reports it at the real place.
- go/parser decides named versus unnamed, from `"func" + list` parsed
  by `ParseExprFrom` as a func type. Reading the text cannot settle
  this: `(a, b)` is two unnamed types and `(a, b int)` is two named
  ints. Each unnamed field's `Type.Pos()` is where `_ ` goes: the `...`
  of a variadic, or the `func` of a func type. A func type's own inner
  list is untouched.
- `siteOf` maps an offset in the joined text back to a line and an
  offset within it.

**`internal/transform/transform.go`**

- `rewriteGoChunk` reads the sites before the hoist rewrites line 0,
  so they are in script columns. It inserts `_ ` left to right. On
  `s.line`, the emitted offset is the script offset plus `growth()` of
  the edits already on that line: the hoist's growth on line 0, and 2
  bytes for each earlier insertion. Each insertion is a ColEdit with an
  empty original range (`OrigStart == OrigEnd`). OrigCol therefore
  sends a column on the `_ ` to the type it precedes, and shifts later
  columns back by 2.
- The single `hoist *ColEdit` became `pre map[int][]ColEdit`, the
  edits that come before captures, by chunk line. The capture shift now
  subtracts `growth(pre[i])` on every line, where it used to subtract
  the hoist's growth on line 0 only. All of those edits come before any
  capture on their line: the hoisted prefix ends at the list's `(`, and
  a list containing `$(` is never given `_ `.
- New helper `growth(edits)`, next to `ColEdit`.
- The N-057 comment on the unnamed receiver now says the method's own
  parameters are named `_` below.

**`docs/LANGUAGE.md`**: the Struct methods bullet now says the method's
own parameters may be unnamed (`func (p Point) At(int) float64`).

## Tests

- `TestMethodHoistForEveryReceiverSpelling` gained nine exact-emission
  cases, each also parsed by go/parser:
  - `(int)` with a named receiver
  - `(int, string)` with an unnamed receiver
  - `(...int)` with an unnamed pointer receiver
  - `( int )` with spaces inside the parens
  - `(func(int) int, []string)`, where the inner `(int)` is untouched
  - `(P, P)`, read as two types
  - `(int /* ) */, string)`, where the `)` in the comment does not end
    the list
  - named `(a, b int)` and `(a int, s string)`, left alone
- New `TestMethodHoistNamesUnnamedParamsAcrossLines`:
  - a list across three lines gets `_ ` on each parameter's own line
    and keeps the line count;
  - `Get($(echo int))` is given no `_ `.
- `TestEachRewriteKeepsPositions` gained two cases:
  - "method with unnamed params then a capture": `$(echo hi)` and
    `tail` follow two insertions on the hoisted line;
  - "method with unnamed params across lines".
- `testdata/scripts/struct_methods.grsh/.want` gained three methods
  with unnamed parameters:
  - `func (r Rect) Scaled(float64)`
  - `func (Unit) Join(string, ...string)`
  - `func (r *Rect) Grow(` with a list spanning lines
  They print `30 joined 4`. The golden position test checks the script
  too.
- With HEAD's `transform.go` put back temporarily, all three changed
  transform test functions fail.
- `go test ./...` passes in every package, and `gofmt` and `go vet`
  are clean.

The interp tests that hand-write `__m_T_f := func(...)` (pointer_test,
scope_test, multivalue_test, structs_test) feed already-hoisted Go to
the interpreter directly. They are not workarounds and were left as
they are.

## Commits

- `17636f6` func (t T) f(int) parses: a method's unnamed parameters are
  named _ (N-060)

## Next

Closed: N-060. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
