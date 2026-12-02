# Session: N-054, Go's Spread and Loud Errors for Multi-Value Calls

Session: 7dce34de-b12b-42c4-9865-a0aac799762d
Date: 2026-12-02

## Ask

The user pasted Next-list item N-054, which the previous session
(`2026-1202-1342-n054-n031-n053-spread-question-browser-ci-reslice`)
had turned into a question for them: when a multi-value call `g()`
stands where one value is wanted, should grsh follow Go's spread or
keep its first-value idiom? The silent half was the urgent one: in
argument position a trailing error was DROPPED, so
`lines(readFile("nope"))` ran on `""`.

## Survey before the question

A temporary probe (not committed) logged every multi-value call that
landed in a single-value spot while `go test ./...` ran. It found 27,
all taught idioms:

- `lines(readFile(p))`, `json.Parse(readFile(p))`
- `lines($(...))`, `fields($(...))`
- `fmt.Println(json.Parse(readFile("data.json")))` (tutor
  `05-helpers.md`) and `fmt.Println($(echo hi))`

So option (a), Go's spread, would print a trailing `<nil>` in two
taught lines as well as break `lines(readFile(p))`. Also found: the
first-value drop is in `eval1`, so it covered EVERY single-value
context (operands, conditions, `{expr}`), not only arguments.

## Decision

The user chose **(c) plus an exact-arity rule**:

- `f(g())`, g the only argument, g without a trailing error: spread,
  as Go does.
- g with a trailing error: spread only if f is non-variadic and
  declares exactly g's results (`must(readFile(p))`). Otherwise f gets
  g's value, and a non-nil error aborts as `x := g()` does.
- Anywhere else one value is wanted: `(T, error)` gives T or aborts.
  Any other multi-value call is refused with Go's message.
- `$(...)` stays exempt: its single-value form never aborts.

## What changed

### The rule (`internal/interp/multivalue.go`, new)

- **`resultSig` and `Interp.lastSig`.** Whether g "has a trailing
  error" is read from g's DECLARED results, not its values, because a
  nil error and a nil `*P` are the same untyped nil. `callClosure`
  records `cl.Fn.Type` in its existing deferred cleanup, so the record
  comes after the body's calls and the frame's deferred calls.
  `callReflect` records the func's reflect type after `fv.Call`, since
  a Go function can call back into script closures. Only `$(...)`, a
  type assertion and a map comma-ok yield 2+ values any other way, and
  none of them is a call that needs the record.
- **`evalArgsFor`** replaces `evalArgs` in `callValue`,
  `callStructMethod` (skip 1: the receiver heads the method's
  parameter list) and `defer`. It only acts when the single argument
  is a non-capture call (parentheses allowed, as in Go). A count
  mismatch on spread is Go's `too many / not enough arguments in call
  to f: have (...), want (...)`, placed at g.
- **`singleOf`** is the single-value rule, used by `evalArgsFor` and
  by `eval1` (expr.go) for every other context. The refusal reads
  `multiple-value two() (value of type (int, int)) in single-value
  context`.
- **Builtins never spread.** Go accepts `println(two())`,
  `append(two2())` and `min(two())` (checked with the Go compiler), but
  grsh's builtins check `len(call.Args)` before evaluating, so they
  refuse loudly instead.
- **`exprText`** (pointer.go) now renders `map[K]V`, `any`, `func(...)`
  and variadic `...T` for the have/want lists. It does not use
  `go/types.ExprString`, which costs 1.6MB of binary, per the existing
  note in structs.go.

### Docs

`docs/LANGUAGE.md`: the Functions bullet states the rule (it said
"which rule grsh should follow is open"), and the Error-return
convention section shows the argument and statement forms.

## Verification

- **Against `go run`:** 12 lines (spread into script, variadic and
  registry functions, value and pointer methods, parentheses, `(int,
  *P)` printing `<nil>`, `must`) are identical.
- **Deviations, by hand:**
  - `lines(readFile("nope"))`, `fmt.Println(strconv.Atoi("x"))`,
    `if readFile("nope") == ""` and `echo {readFile("nope")}` abort
    with the error at the call's position.
  - `fmt.Println($(false))` prints `` and status 1.
  - `x := two() + 1`, `len(two())`, `a, b := two(), 1` and a
    `(int, string, error)` into `fmt.Println` are refused.
- **Tests.** 16 in `internal/interp/multivalue_test.go`, plus the
  golden `testdata/scripts/multi_value_args` through the whole
  pipeline (top-level funcs, a method, `$(...)`, readFile).
- **Seven mutations** each fail at least one test:
  1. eval1 back to first-value.
  2. callReflect records nothing.
  3. callClosure records at entry rather than last (caught by a g
     whose deferred call is a `(T, error)` call).
  4. No exact-arity spread.
  5. Every result list treated as ending in error.
  6. The method receiver counted as an argument.
  7. `defer` not spreading.

  The first attempt at the mutation loop restored files with `git
  checkout`, which would have discarded the uncommitted work; the
  permission classifier blocked it. Restores then came from scratchpad
  backups, checked with `cmp`.
- **Benchmarks.** `BenchmarkLoop/plain` and `/closure-call`: bytes and
  allocs per op unchanged (62,360 B / 2,731 and 260,682 B / 8,502);
  time within this machine's noise.
- **Final runs.** `gofmt -l` is empty, `go vet ./...` is clean, and
  `go test ./...` passes, tour and goldens included.

## Found on the way

`x := pair()` with `pair() (int, *P)` returning `7, nil` binds 7: Go
refuses it. assignRHS still judges the trailing error by its value.
With `lastSig` this is a small fix, but it changes assignment rather
than N-054's contexts, so it was raised as N-055 instead of folded in.
Its message could take Go's wording at the same time (`1 variable but
pair() returns 2 values`).

## Next

Closed: N-054. Declined: None. Raised: N-055. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
