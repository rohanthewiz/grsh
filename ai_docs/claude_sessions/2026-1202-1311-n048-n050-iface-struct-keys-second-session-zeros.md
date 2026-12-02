# Session: N-048 and N-050, Interface Struct Keys and Second-Session Zeros

Session: fe4896f0-5e74-4bbb-9041-c73c6c05cae5
Date: 2026-12-02

## Ask

`/work-next-list`: work every Open and Validate item that does not need
the user. Triage:

| ID | verdict |
|---|---|
| N-048 | done here |
| N-050 | done here |
| N-031 (Validate) | doable: Docker is on this machine, so a Linux run with a Playwright Chromium and no system Chrome can be staged. Next batch. |
| N-047 | needs the user: in-process goroutine stages vs forking grsh decides all three runners, and the item names no default |
| N-049 | needs the user: the item says declining (6) and moving (2)/(3) to Roadmap is the user's call |

## What changed

### N-048: a struct in a `map[any]` key is one key per value

Before, `m := map[any]int{}; m[P{1}]++; m[P{1}]++` left two entries.
A `*StructVal` is assignable to `any`, so `convertTo` stored the pointer
and Go's map compared addresses. Lookups with a fresh literal missed, and
`delete` did nothing.

- **Encode (`pointer.go`).** `keyFor(v, kt)` now takes the map's key
  type and returns `(Value, error)`. It still inlines; string and int
  keys answer first. Every other key goes to `keyIn`. When `kt` is an
  interface, `keyIn` encodes a struct into the same minted key type a
  `map[P]` holds, boxed in the interface (`ifaceStructKey`). That gives
  one encoding for both positions, and fmt still prints it as `P{X: 1}`
  through the carrier's `String`.
- **Refusals instead of address keys.**
  - An incomparable struct (it has no `keyT`) fails with Go's runtime
    message, `hash of unhashable type P`. There is no prefix of its own:
    `recover()` adds `runtime error: `, which first produced a doubled
    prefix.
  - An array of structs gets the typed map's refusal.
- **Six key-crossing sites** (index read, comma-ok, write, delete,
  literal, `placeOf`) became `k, err := keyFor(...)` then `convertTo`.
- **Decode (`expr.go`).** `decodeIfaceKeys` runs before the sort in a
  map range. It rewrites encoded keys in place to the decoded
  `*StructVal`, still as interface-kind Values (one `[]any` slab). Three
  things depend on that:
  - `orderNativeKeys` picks its comparator from `keys[0]`'s Kind.
  - `keyCmp.field` orders `*StructVal` field by field. A minted value
    would hit the `*StructType` pointer and decline to text order.
  - Replacing keys is sound only because an interface key type always
    gets paired `vals` (`mayNotEqualItself`), so nothing looks a value up
    by the decoded key.

### N-050: a second interpreter builds container zeros as its own struct

Minted storage types are process-wide and remember the first
StructType that minted each shape. So in a later interpreter,
`make([]In, 1)[0]`, zero array elements and map misses carried a
foreign StructType, and `==` / `x.(T)` failed. Methods were never
affected, since they resolve by name in the current interpreter.

- `Interp.id`, a process counter, and `StructType.home`. It is a
  number, not a pointer, so the global owner table cannot keep a whole
  interpreter alive.
- `Interp.structIn(st)` returns `st` when it is this interpreter's
  type. Otherwise it looks up `structBySig[st.sig]` (checking `storeT`),
  behind a one-entry cache. That cache never goes stale: the first
  declaration of a shape stays for the interpreter's life. A miss is not
  cached.
- `zeroStore(t, st)` takes the struct to build.
  - A TypeDesc's ST where one is in hand: make, `var`, array literals,
    field zeros.
  - `slotStruct(t)` otherwise: map miss, comma-ok, `clear`.
  - The map-entry place records `st` from `placeOf`, since a place has
    no interpreter.
- `zeroInSlot` became a method. Its bare-struct case reads the owner
  table once. The first version read it twice plus a string lookup,
  which measured +8.5% on `map-miss-struct` in a benchmark binary, where
  no shape is owned by the interpreter reading it.
- **`clear` on `[][N]P`** now refills zero structs too. It left nil ones
  that failed on the first field read (`nil struct has no field X`).
  This was found while probing nearby shapes.

### Found and raised

- **N-051.** Named results do not work. `r = 3` in `func f() (r int)`
  classifies as a shell command. A closure assigning `r` says
  `undefined: r`. So Go's recover-into-err idiom cannot be written.
- **N-052.** `m["x"].X = 1` silently does nothing, where Go refuses it
  at compile time.
- **N-053.** Reslicing up to capacity is refused, even for `[]int`
  (`xs[:2]` with len 0, cap 4).

## Verification

- **N-048.**
  - 9 programs whose expected output came from `go run`
    (`internal/runner/ifacekeys_test.go`).
  - 4 grsh-specific tests (`internal/interp/ifacekey_test.go`):
    - range yields `*interp.StructVal` in field order;
    - a mixed key map decodes only its struct keys;
    - a repeated literal key keeps the last value;
    - the refusals, including through `recover`.
  - `TestALoopDeclaredStructIsOneType` gained the `map[any]` check its
    comment used to say it skipped.
  - Disabling the encode fails 12 tests; disabling the decode fails 4.
- **N-050.**
  - `TestASecondSessionBuildsItsOwnZeroStructs`: 7 shapes, each in a
    session run after one that minted the types.
  - A `clear` case for `[][2]P` in `TestPrintClearNew`.
  - Three mutations each fail them: `structIn` as identity, `zeroStore`
    ignoring `st`, and `clear` skipping arrays.
- **Speed.** Interleaved old/new test binaries, minimum of 5–8 runs,
  Apple M3. Every `BenchmarkLoop` shape and every map/struct-container
  shape is within ±1% for N-048, and within noise for N-050 once the
  miss path read the owner table once.
- **Final runs.**
  - `gofmt -l` is empty, `go vet ./...` is clean, and `go test ./...`
    passes (14 packages).
  - `go test -race` passes over `interp` and `runner`.

`docs/LANGUAGE.md` now says that a struct key in a `map[any]V` keys by
value, and names the unhashable error.

Commits:
- `9f310a3` Key map[any] struct keys by value, not by pointer (N-048)
- `44cb7a2` Build container zeros as the current interpreter's struct
  (N-050)

## Next

Closed: N-048, N-050. Declined: None. Raised: N-051, N-052, N-053.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
