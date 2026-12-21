# Session: N-064, a Script Function Call Allocates Once

Session: a83b0738-166e-4e25-a48d-5db86e41286a
Date: 2026-12-21

## Ask

The user pasted N-064 from the Roadmap: "A script function call still
allocates four times." Those were its frame (pushFrame), its parameter
scope, that scope's bindings, and the `[]Value` its return carries. The
item proposed a frame pool refilled by popFrame and a separate one-value
return path through control and callClosure. At the end the user asked
for a `/sess-wrap`.

## Where the four came from

On the compiled `s = f(i)` shape, 6 allocations per iteration:

| allocation | site |
|---|---|
| frame | `pushFrame`: `&frame{}` |
| parameter scope | `callClosure`: `NewEnv(cl.Env)` |
| its bindings | `scope.reserve(len(params))` |
| return slice | compiled `return a + 1` → `multi` → `[]Value{v}` |
| 2 boxed ints | `i++` and `a + 1` (not a call's cost) |

## Decisions

**Value frames, not a pool.** `Interp.frames` is a `[]frame` now, not
`[]*frame`. A push appends a zero frame into storage that outer calls
already grew, so a call that defers nothing allocates nothing. A pool
would still have had to manage *frame lifetimes, and this removes the
allocation outright. Three rules keep it safe:

- pushFrame returns nothing, since a pointer into the slice dies at the
  next push.
- The defer statement takes `&in.frames[top]` only after evaluating its
  callee and arguments, which may call functions and so move the slice.
- popFrame copies the frame out and clears its slot before running any
  defer. Each deferred call pushes into that same slot, and clearing it
  drops the deferred closures and arguments after they run.

**One block for scope, bindings and return slot (`newCallScope`).**

```
┌──────────────── one allocation ────────────────┐
│ Env{parent, vars, ...} │ [n]binding │ [1]Value │
└────────────┬───────────┴─────▲──────┴────▲─────┘
             └─ vars = [:0:n] ─┘           └─ the return slot
```

- Not a byte saving. Each block lands in the size class its parts
  summed to (48+40+16 = 104 → 112, against 48 + 48 + 16). The saving is
  the allocator's per-object work, twice per call.
- Spelled out for n = 0-4, with and without the slot. Go generics cannot
  slice a type-parameter array without a core type, and unsafe was not
  worth it for 40 lines.
- The slot only goes to calls that can use it (`wantsRetSlot`): the body
  runs compiled, and the function declares exactly one unnamed result.
  Anything else would carry 16 dead bytes, which for most n moves the
  block up a size class.
- n is exact: parameters plus named results, counted in callClosure
  before the scope is made. Past 4 it falls back to the old two
  allocations with no slot.

**The return slot is handed over linearly (`Interp.retBuf`).**
callClosure saves the caller's slot, sets its own (or nil), runs the
body, and restores the caller's before popFrame. The compiled one-value
`return x` evaluates x, then TAKES the slot (reads it, clears it) and
returns `b[:]`. Each slot is part of one call's own allocation and is
written at most once, so a caller may hold the returned slice, which is
the concern evalArgsFor's comment raised. That held whatever the path:

- **Nested calls** in `return a(x) + b(x)`: each callee saves and
  restores around its body, and the take happens after x has run.
- **Deferred calls** run after the restore, with slots of their own.
- **`return g()`** passes g's slice (over g's slot) on, and the
  caller's slot goes unused.
- **A Go panic that skips the restore** leaves a slot that is taken or
  unwritten. No live slice points at either.

No change to `control` was needed. Adding an inline value field would
have widened every statement's return past the register ABI's result
registers.

## What changed

- `interp.go`: `frames []frame`, the `retBuf` field, pushFrame and
  popFrame, and the defer statement addressing its frame late.
- `env.go`: `newCallScope`.
- `call.go`: callClosure sizes the scope for params + named results and
  sets and restores `retBuf` around runBody.
- `compile.go`: `wantsRetSlot`, and returnStmt's one-result case. A call
  or type assertion keeps multi (all its values pass on); any other
  expression writes the slot.

## Measurements

Load average was 5-8. The test binaries were built from HEAD (via a
temporary worktree) and from the change, and run interleaved 8 times:

| shape | before ns/iter | after | allocs/op |
|---|---|---|---|
| closure-call | 174.4 | 136.2 (−21.9%) | −54% |
| closure-in-body | 269.5 | 243.9 (−9.5%) | −21% |
| plain (no call) | 67.1 | 65.0 (−3.1%) | – |

User CPU through the real binary (stable to 0.01s):

| script | before | after |
|---|---|---|
| fib(27) | 0.09s | 0.07s |
| 2M `s = f(i)` | 0.35s | 0.29s |
| 2M `s = add(s, 1)` | 0.41s | 0.34s |

Per-iteration allocations, compiled: closure-call 6 → 3 (the call is 1,
the boxed ints 2), closure-in-body 10 → 8. Walked: 9 → 7 and 11 → 10.

## Verification

- `go test ./...` and `GRSH_INTERP=walk go test ./...` both pass; vet is
  clean.
- `TestLoopAllocationShape` re-baselined to 2/2/4/3/8 compiled and
  3/4/5/7/10 walked. Only the two shapes that call tripped, and
  scope_test.go passed unchanged.
- New `callalloc_test.go`:
  - `TestCallAllocations` prices one call per layout in both modes: 0-4
    params with one result = 1 compiled, 5 params = 3, no result = 1,
    two results = 2 (4 walked).
  - `TestReturnSlotIsPerCall`: a returned slice survives a later call.
  - `TestFrameSlotIsClearedForReuse` uses a deferred Go call, because a
    deferred script call pushes into the popped slot and would hide a
    missing clear.
  - `TestDeferRunsOnceAcrossFrameReuse`.
- Six new differential cases: a slot outliving its value's calls, a
  deferred call's own return, `return inner(x)` pass-through, named
  results with defers, a defer whose arguments recurse 40 deep and grow
  the frame stack, and a deferred call's own defers.
- Mutation checks, each applied and reverted:
  - popFrame not clearing → TestFrameSlotIsClearedForReuse fails.
  - The defer addressing its frame before its arguments → the
    40-deep differential case fails (the defer is lost).
  - One slot shared by all calls → TestReturnSlotIsPerCall and a
    differential case fail.

## Commits

- N-064 change, session doc and next list (this wrap).

## Next

Closed: N-064. Declined: None. Raised: N-066.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
