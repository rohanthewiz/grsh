# Session: N-069, N-068, N-074 — JSON of Structs, Returns That Fit, Unclosed Captures

Session: 97641601-0672-41d8-baa8-921f55f257f5
Date: 2026-12-22

First batch of a `/work-next-list` run over the whole Open section.

## Triage

Doable: N-069, N-068, N-074, N-072, N-066, N-071, N-073 (in part).
Left for the user: N-070. It asks whether `errexit` should exempt `a && b` as
bash does, or stay as it is and be documented. The item recommends neither, and
either one changes what existing scripts do.

## N-069: json.Marshal of a script struct (401bcf5)

`encoding/json` reflects over what it is given, and a script struct is held as
`*interp.StructVal`. So it wrote grsh's bookkeeping, with no error.

- `internal/interp/json.go` (new) walks the parts of a value that can hold
  something of grsh's own: structs, pointers, funcs, and containers of them or
  of `any`. Everything else goes to `encoding/json` whole.
- The registry's `Marshal` and `MarshalIndent` reach it through a hook,
  `stdlibreg.MarshalJSON`, the way `%T` reaches `TypeName`.
- **Not a MarshalJSON method**, which is what the item asked for. A method has
  to call `json.Marshal` per field, and that shares no state with its caller.
  json's cycle check lives in that state, so `n.Next = &n` would recurse until
  the stack overflowed, which Go cannot recover from. One encoder with its own
  state reports the cycle.
- **Lower-case fields are left out**, as in Go. A script has no packages for
  them to be private to, but pasted Go should write the same JSON.
- Also fixed on the way: `json.Marshal(&p)` wrote `{}`, and a func wrote its
  syntax tree.

Tests take their expectations from `encoding/json` run on the equivalent Go
value. Struct tags are still ignored: raised as N-075.

## N-068: return g() fits the declared results (a1ed30f)

`return $(date)` from a `func() string` returned two values.

- `fitReturn` (multivalue.go) applies the rule `x := g()` follows. It runs once
  in `callClosure`, so the walker and the compiler share it, and before the
  defers, so they see an abort.
- It was wider than reported. `return v.(string)` from a `func(any) string`
  failed the same way, because the assertion's ok value was passed on.
- Values the rule cannot fit are refused at the return, in Go's words. A
  function that declares no results may still `return g()`: some scripts use it
  as "do this and leave".
- `x := ($(cmd))` was refused for its parentheses, and is fixed.

Probing this showed that unnamed results are never converted or checked:
`func half() float64 { return 1 }` makes `half()/2` 0. Raised as N-076, high.

## N-074: an unclosed $(...) (0bb106d)

- `consumeGo` returns `ScanCapture`'s message as `openCaptureErr`, which is not
  `ErrIncomplete`, with the line the capture is on.
- The item suggested ending the line there and leaving the report to the
  transform. That misses `f := func() string { return $(echo hi }`, where the
  open brace still asks for more, and lets a later incomplete line hide the
  message.
- `consumeGoRef` changed with it. The differential tests now compare which
  error came back and its line, not only that there was one.

## Checks

- The full suite, `go vet` and `gofmt` are clean after each item, in compiled
  mode and with `GRSH_INTERP=walk`.
- `FuzzConsumeGoMatchesRef`, 20 s, 405k runs, no mismatch.
- New goldens: `json_structs`, `return_capture`.

## Notes

- `GRSH_INTERP=walk go test` can answer `(cached)` with the compiled mode's
  result. Use `-count=1`.
- `internal/repl` takes 26 s on its own because 13 pty tests run in series.
  Dealing its tests into shards of one compiled test binary, beside the other
  packages, brings the whole suite to about 10 s.
- `docs/book/examples/playground.grsh` builds in `~/grsh-book` unless it is
  given a path. Pass one when testing.

## Next

Closed: N-069, N-068, N-074. Declined: None. Raised: N-075, N-076.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
