# Session: N-049, Array Slices Alias and Pointers Key by Location

Session: dc8a3bb4-8730-4e9d-aff0-315a97c12337
Date: 2026-12-02

## Ask

The user pasted N-049 again: what N-005 (pointers and arrays) left
behind. Item (5) was closed by the previous session. This session closed
(1) and (4), and recorded why (2), (3) and (6) are left, with a
recommendation the user has to decide on.

## What changed

### (4) A pointer keys a map by its location (`pointer.go`)

Before, only `&x` (interned per scope) and cells (`&T{}`, `new`) were
canonical. `&xs[i]`, `&s.F` and `&arr[i]` were built fresh per `&`, so
`seen[&nodes[i]]` written twice held two entries, even though `==` said
the two pointers were equal.

- **Canonical at the key crossing only.** `keyFor(k)` runs at all six
  places a map key converts: index read, comma-ok read, index write,
  `delete`, map literal, and `placeOf`'s map case. A pointer there is
  swapped for the one `*Pointer` recorded for its location. Building
  `p := &xs[i]` costs nothing new.
- **A location's identity** is the root its place chain starts from
  (variable, cell, slice element, or receiver struct), plus the field and
  array steps out from it. That is what `samePlace` compares, so `==` and
  map keys cannot disagree.
- **The table holds nothing alive.** It stores the root as an address and
  the pointer as `weak.Pointer`. A live canonical pointer keeps its own
  root alive, and a dead one reads back nil before the root's memory can
  be reused. `runtime.AddCleanup` drops the entry. A cleanup that arrives
  after its slot was refilled leaves the new entry alone.
- **Struct and array keys.** `keyValue` canonicalizes pointer fields, so
  `map[Edge]bool` with `Edge{&ns[0], &ns[1]}` works. `keyOf` does the
  same for `[N]*T` keys.
- **`keyFor` inlines** (cost 67), so a string, int or struct key pays a
  few type-word compares. A non-inlined `convertKey` wrapper measured
  +3–7% on map shapes and was replaced by it.

### (1) A slice of an array aliases it (`array.go`, "Owned boxes")

An array in an interface is a box whose memory reflect treats as
immutable. Reading `a[i]` out of it hands back a pointer *into* the box.
A slice needs memory it can write, so slicing an array that lives in a
location does this once:

1. Allocate fresh memory and copy the array into it.
2. Build a box whose data word *is* that memory (`boxKeyArr`'s alias).
3. Store the box back into the location, and record it in `ownedArrays`.
4. Slice that memory.

Three rules keep the owned memory from showing through elsewhere:

| rule | where |
|---|---|
| a store copies it | `copyOnStore` → `copyOwned` (one allocation) |
| a read copies out | `indexValue` (`arrayElem`), range (`unownedArray`), `plArrElem.load`, `keyOf` / `keyValue` |
| a write lands in place | `plArrElem.store` element writes; whole stores via `storeIntoOwned` in `Env.Assign`, `setStructField`, `place.store` (var, field, cell, `plStruct`) |

Each rule has a test that breaks if the rule is missing: the slice's
later write shows through.

- **A struct replaced whole keeps its sliced arrays.** grsh rebinds a
  struct variable instead of overwriting it. So in `storeIntoOwned` the
  new struct ADOPTS each owned array box of the old one, with the new
  contents written into it. This applies at `s = P{}`, `xs[i] = P{}`
  (`setIndexed`, `plElem`), array element stores, and `*c = C{}` in a
  pointer method on an element or field (`plStruct`).
- **Nested and indirect forms alias.** `grid[1][:]`, `s.Cells[:]`,
  `p[:]` and `(*p)[:]` through a pointer, and `xs[i][:]` of a `[][N]T`.
  The last needs no owned box: a slice element is already addressable.
- **Gated.** Every check sits behind `ownedArrays.n`, an atomic count of
  live entries. A script that never slices an array pays one atomic load
  where it pays anything.
- **Two lookups.** `ownedMem` checks the weak pointer and is used for
  writes and for handing out a slice. `ownedView` checks membership only,
  for readers that copy out: a stale entry costs them an unneeded copy,
  never a wrong answer.
- **Never owned.** Zero-size arrays (all share one address) and arrays an
  interface holds directly (`[1]*T`, `[1]map`). `directIface` asks the
  runtime's own answer: is the zero value's data word nil?
- **`copy(bytes, "string")`** works; it was refused before. It is Go's
  canonical use of a `buf[:]`.

Still slicing a copy, documented and pinned (`TestSlicesThatStillCopy`):

- a call's result, `f()[:]` (Go refuses this);
- an impure operand such as `get().Arr[:]`;
- a `[1]*T`-shaped array.

### Measured and rejected

- **`sync.Map` for the registry.** It lost to a mutex around a
  `map[uintptr]`: 32ns vs 19ns on a validated hit, 9.7ns vs 6.3ns on a
  miss. Hashing an `any` key dominates.
- **Weak check on reads.** Skipping it for copy-out readers took an owned
  element read from 32ns to 26.5ns.

### Found on the way

- **N-050 (raised).** In a second interpreter in one process, container
  zero structs carry the first interpreter's StructType. So
  `make([]In, 1)[0] == In{}` is false and `any(xs[0]).(In)` fails. It
  reproduces on `main` through `runner.NewSession`. For that reason,
  `storeIntoOwned` compares `storeT`, not `*StructType`.
- **Registry overcount.** Re-recording an address whose earlier entry was
  still awaiting its cleanup incremented `n` twice. The gate could then
  never close. Fixed before landing.

## Verification

- **Go parity.** 12 new programs in `internal/runner/pointers_test.go`,
  each expected output from `go run`:
  - 5 for pointer keys, including comma-ok and `&m[k].V`;
  - 7 for array aliasing: `sort.Ints`, `copy`, nested, through pointers,
    reads after slicing, overwrites, a struct replaced whole, and a
    resetting pointer method on an element or field.
- **grsh-specific.**
  - `TestKeyPointersAreCanonicalPerLocation`: same location gives the
    same key, different locations (including an element and its first
    field) give different keys.
  - `TestAnOwnedArrayLeaksNoWindow` (9 cases), `TestSlicesThatStillCopy`,
    `TestDirectIfaceArrays`.
  - Two registry-drain tests, two cleanup-guard tests, and a forged stale
    entry.
  - `TestAnOwnedArrayIsWrittenInPlace`, an allocation test: about 995
    fewer allocations per 1000 writes.
  - `TestAnElementReceiverIsTheStructInHand` pins (6). Go prints
    `true / 9 / 1`; grsh prints `false / 2 / 0`.
- **Mutation pass.** About 50 single-line mutations, and every one fails
  a test. Two survivors pointed at gaps, each closed with a new test: the
  in-place element write (perf-only, now the allocation test) and the
  `plStruct` overwrite loop (now a parity case). Mutations that first
  failed to compile were redone so they compile.
- **Flake fixed.** Both drain tests first compared against a global
  count, which an earlier test's cleanups could move mid-run (seen under
  `-race`: 9 → 200). Each now counts only its own run's entries.
- **Speed.** Old and new test binaries run interleaved, minimum of 7–9
  runs, Apple M3. `BenchmarkArray` is new, with plain and `-owned` pairs.

  | shape | change |
  |---|---|
  | `BenchmarkLoop` (5 shapes) | within ±1% |
  | map and struct-field shapes | −1% to +3% |
  | `KeyCrossing/encode` | −9% to −13% (`keyValue` lost a second type lookup) |
  | `Array/read`, `Array/write`, nothing owned | +2–3% |
  | `Array/read-owned` | +23%: one copy-out allocation per read |
  | `Array/write-owned` | −5% and one allocation fewer (in place) |
  | `Array/slice` | +12%: the validated lookup an aliasing slice needs |
  | `Array/assign-owned` | +2.7% |

- **Final run.** `gofmt -l` is empty, `go vet ./...` is clean, and
  `go test ./...` passes (14 packages). `go test -race` over `interp`
  passed 6 times in a row, and over `runner` it passes.

`docs/LANGUAGE.md` changes:

- The Pointers bullet gains pointer map keys.
- The Arrays bullet gains aliasing slices.
- `copy` notes the string form.
- "Slicing an array copies it" became the three forms that still copy.
- "`&xs[i]` … two keys" became the (6) divergence. It had never actually
  been written down.

## Next

Closed: None. Declined: None. Raised: N-050. Deferred: None.
Promoted: None. Moved: None. Updated: N-049 ((1) and (4) done; (2),
(3), (6) left with a recommendation for the user to decide on).
Full list: `ai_docs/todo/next-list.md`.
