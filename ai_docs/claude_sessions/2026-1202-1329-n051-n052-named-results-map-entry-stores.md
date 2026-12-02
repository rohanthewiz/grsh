# Session: N-051 and N-052, Named Results and Map-Entry Stores

Session: fe4896f0-5e74-4bbb-9041-c73c6c05cae5
Date: 2026-12-02

## Ask

This is the second batch of the same `/work-next-list` run. The first
batch is in `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros`.
That batch raised N-051, N-052 and N-053. None of them needs the user,
so the run takes them in value order: N-051 and N-052 (medium) here,
then N-031 and N-053 (low).

Still skipped as the user's to decide:
- **N-047:** in-process stages vs forking grsh.
- **N-049:** decline (6), and move (2) and (3) to Roadmap.

## What changed

### N-051: named results, and a method's parameters

There were two halves, and both were broken.

- **Classifier (`classify/golines.go`, `trackGoLine`'s `func` case).**
  - It recorded the func's name and the idents of the FIRST
    parenthesised group only. For a method, that group is the receiver.
    So a method's parameters were never Go names either:
    `func (p *P) Scale(f int) { f = f * 2 }` ran the shell command `f`,
    printed `command not found`, and kept the old `f`.
  - It now records every ident inside every paren group up to the body's
    `{` at paren depth 0.
  - It deliberately leaves out idents outside the parens: a method's
    name, and a bare result type. A method name is no variable, and
    recording it would let it shadow a command of the same name.
- **Interpreter (`call.go`, `callClosure`).**
  - `bindResults` defines named results in the function's scope at
    fresh zeros of their declared types. They are typed by the
    parameters' rule, now shared as `bindingType`.
  - A `return a, b` is assigned to the results BEFORE `popFrame` runs
    the deferred calls.
  - The function then returns what the results hold afterwards. That
    covers a bare return, a deferred `r *= 2` after `return 3`, a
    recovered panic, and Go's recover-into-err idiom.
  - Blank (`_`) results keep their value in a side slice.
  - A wrong type or count is positioned at the return.
    `Interp.lastReturn` is set after a return's values are evaluated,
    one store per return.
- **Closure size.** The per-closure cache (`namedInfo`) sits behind one
  pointer. The two slices inline moved `Closure` from the 80-byte size
  class to 128, which cost +48 B on every func literal a loop builds
  (`closure-in-body`).

### N-052: a map entry's value is not a location

The item's premise was half right. On a miss the write went to a zero
that was dropped. On a HIT, `m[k].X = 5` wrote into the map's own
struct, because `fromStore` hands back the stored pointer. Three more
forms wrote into the map too:
- `m[k].Inc()`;
- `m[k][0] = 9` on a map of arrays, through `plArrElem`'s base;
- `&m[k].X`, which handed out a pointer into the entry.

The fix:
- **`place.inMap`** (`mapDepth`: none, `mapField`, `mapDeeper`). It is
  set by `baseRef.insideMap` when a field or array element is reached
  through a map entry with no pointer in between, and it fits in the
  padding after `kind`. `store` and `addressOf` refuse it with Go's
  wording:
  - `m[k].X`: "cannot assign to struct field … in map";
  - deeper places: "… (neither addressable nor a map index
    expression)".
- **Filter, not a rewrite.** Resolving every non-variable field store
  as a place cost ~30% on `xs[i].X = v`. So:
  - `mayLieInMap` answers no unless the selector chain's root index
    reads a map, or an array that may itself be in one.
  - `fieldReceiver` finishes evaluating the receiver from the container
    it read to decide (`selectFrom`, via `evalSelectorOn`), so nothing
    is read twice.
  - Pointer methods go through `receiverInMap`, which uses the same
    filter and then resolves the place only if the filter says yes.
- **Benchmark.** A new `BenchmarkElementStore` (runner) covers a field
  store, a nested `++` and a pointer method on a slice element. All
  three are within noise of HEAD.

### Found and raised

- **N-054.** A multi-value call does not spread into another call's
  arguments. `fmt.Println(two())` prints only the first value, and
  `add(two())` fails its argument count. LANGUAGE.md now says to write
  `a, b := f()` first.
- **Not raised.** The divide-by-zero message says "integer division by
  zero" where Go says "integer divide by zero". It is cosmetic and
  pinned by several tests, so it was left alone.

## Verification

- **N-051.**
  - 13 programs whose expected output came from `go run`, run through
    the whole pipeline.
  - 3 positioned error cases.
  - 10 classifier cases. 5 of them fail on the old rule (checked by
    stashing `golines.go`).
  - Two interpreter mutations fail them: no assign before the deferred
    calls, and no read after them.
  - `FuzzClassifyFile` and `FuzzSessionEvalGoOnly` ran 30 s each with no
    failures.
  - Call benchmarks are within noise; bytes and allocations are
    unchanged.
- **N-052.**
  - 12 refusals whose messages match `go build` word for word.
  - 6 legal shapes against `go run`: pointers in between, a slice in
    the entry, a map in the entry, reads, and an array in a variable.
  - Three mutations fail them: the store guard, the field filter, and
    the pointer-method check.
- **Final runs.** `gofmt -l` is empty, `go vet ./...` is clean, and
  `go test ./...` passes after each item.

Commits:
- `2c68ffa` Support named results; method parameters are Go names
  (N-051)
- `8539033` Refuse stores into a map entry's value, as Go does (N-052)

## Next

Closed: N-051, N-052. Declined: None. Raised: N-054. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
