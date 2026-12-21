# Session: N-036, the AST Compiles to Closures

Session: a83b0738-166e-4e25-a48d-5db86e41286a
Date: 2026-12-20

## Ask

The user pasted N-036 from the Roadmap: "Compile the AST to closures
instead of re-walking it. N-021 and N-022 take the cheap wins; this is
the 5-10x one, and it is a rewrite of the evaluator's core. Not before
the language surface settles."

## Decision: tiered, not a rewrite

`internal/interp` is about 15k lines of evaluator, with many carefully
pinned semantics: struct storage, pointers, aliasing arrays, Go 1.22
clause variables, labels, panics, multi-value rules. Rewriting all of it
at once was too risky. The compiler instead covers the hot node kinds
and hands every other kind back to the walker:

```
walker                                    compiled closures
──────                                    ─────────────────
top-level statements ─ for / range ────▶  loopCode(n) ──────┐
callClosure ────────── function body ──▶  funcCode body ────┤
                                                            ▼
                                          execFn / evalFn, built once
                                          per node per unit, run many
                                                            │
in.evalStmt / in.eval1 ◀── a node kind the compiler ────────┘
                           does not cover
```

Each compiled node mirrors its walker case step for step and calls the
same helpers: binaryOp, copyOnStore, inferredTypeIn, bindRangeVar,
singleOf, fitRHS, binding.store. A rule held in one helper cannot drift
between the two evaluators. The walker stays the definition of the
language. That also answers "not before the surface settles": new
syntax lands in the walker and gets compiled when it is worth it.

## What changed

- **`compile.go`** (new). Compiled kinds:
  - **Expressions:** Ident, BasicLit (folded to a constant), Paren,
    Binary, Unary, Selector, Index, FuncLit, Call (`f(a, b)` with `f` a
    name).
  - **Statements:** Expr, Assign, IncDec, If, Block, For, Range,
    Return, Branch, Labeled, Empty.
  - **Assignment shapes:** single target, compound, `v, err := f()` (by
    fitRHS), and `a, b = x, y`.
- **Name resolution (`slot`).** Inner scopes are scanned as `Env.cell`
  does. Only the outermost scope is cached: `(scope, position)` for a
  hit, `(scope, length)` for a miss. This is exact, because scopes are
  append-only (pointer.go already relies on positions being stable).
  - A name found at position i stays at i.
  - A name absent while the scope held n bindings is still absent at n.
  - A shadow declared nearer is always seen first, because inner scopes
    are never cached.
  - No result depends on a node running under one fixed chain of
    scopes; `{expr}` fragments need not.
- **Block scope elision.** A block whose statements cannot declare into
  it runs in its parent's scope (`declaresHere`). An empty scope changes
  no lookup, so this cannot be observed.
- **Inline fast paths.** `int op int` for + - * and the comparisons,
  float64 for + - *, `-int`, `!bool`, `i++`, and `x += int`. Everything
  else goes to binaryOp or unaryOp.
- **Loops.** `forLoop` and `rangeLoop` are evalFor and evalRange line for
  line. loopCaptures' AST scan, which ran at every loop start, is split:
  the syntactic half (a func literal or an `&`) is decided at compile
  time, and only the pointer-method calls are checked at each start
  (`captureScan`, `ptrMethodOnAny`).
- **Entry points.**
  - RunUnitSource compiles each top-level statement. This is not for
    speed: it makes the existing test suite exercise the compiler.
  - callClosure runs the body via `runBody`, compiled on the first call.
  - The walker's ForStmt/RangeStmt cases hand off to `loopCode`, which
    is cached per unit.
- **`Closure.src` → `Closure.code *funcCode`**, a holder shared per
  literal per unit, which also holds the compiled body. Adding a field
  would have pushed Closure from 80 bytes into the 96-byte size class.
- **Small extractions, so both evaluators share one rule:**
  `binding.store` (from Env.Assign), `litValue` (from basicLit), and
  `fitRHS` (from assignRHS).
- **`GRSH_INTERP=walk`** (`Interp.walkOnly`) runs the walker alone.
  Documented in LANGUAGE.md §7. README and the package comment updated.

## Measurements

Load average was 7-15 throughout, so wall-clock benchmarks swung by up
to ±100%. User CPU through the real binary was stable to 0.01s:

| script | walker | compiled |
|---|---|---|
| fib(27) | 0.16s | 0.09s |
| 2M-iteration `s = s + i` loop | 0.25s | 0.13s |

Interleaved benchstat, ns/iter, n=6, early run: plain 116 → 66,
nested-if 165 → 83, range 128 → 93. The closure-call figure of
277 → 205 was taken before call assignments were compiled.
Allocations per iteration went from 3/4/5/9/11 to 2/2/4/6/10.

**Not 5-10x.** Profiles show most of what is left is not dispatch:

- Boxing: two new ints per iteration of the plain loop (`Value = any`,
  convT64 ~17%).
- A call's four allocations: frame, parameter scope, its bindings, and
  the return `[]Value`.

5-10x would need unboxed, statically resolved slots, which is a change
of value representation, not of evaluator.

The profile turned up one gap mid-session. `s = f(i)` was still walked,
because a call on the right goes through assignRHS's multi-value rules.
Compiling `v, err := f()` shapes through `fitRHS` fixed it.

Also learned: the compiled call's argument slice, `make([]Value, n)`, does
not escape, so Go 1.26 keeps it on the stack. The walker's `evalArgs`
slice escapes.

## Verification

- The full suite passes in both modes: `go test ./...` and
  `GRSH_INTERP=walk go test ./...`.
- `TestCompiledMatchesWalker`: 40 scripts, each run under both
  evaluators in-process, with identical output and error text,
  positions included. Key cases also pin their expected output.
- `TestCompiledCodeIsWhatRuns`: a body is compiled on its first call, a
  loop in a walked switch is compiled and cached, and nothing is
  compiled under walk mode.
- `TestSlotSeesALaterShadow`, `TestSlotSeesALaterGlobal`,
  `TestSlotAcrossChains`: the cached lookup gives `Env.cell`'s answer.
- `TestDeclaresHere`: the elision decision for each statement kind.
- `TestLoopAllocationShape` now has a count for each mode.

## Commits

- `2488f99` Compile the AST to closures; the walker covers the rest
  (N-036)

## Next

Closed: N-036. Declined: None. Raised: N-064, N-065.
Deferred: N-064, N-065 (raised straight into Roadmap as future work).
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
