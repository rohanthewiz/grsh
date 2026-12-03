# Session: N-049 Split — Done Parts Close It, (2) and (3) to Roadmap, (6) Declined

Session: f5b91902-b314-4064-92c3-362901b39705
Date: 2026-12-02

## Ask

Same session as `2026-1202-1906-next-list-run-n049-n059-need-the-user`.
That run left N-049 waiting on the user's call. The user first said "do
N-049". I read that as building the remaining parts and started reading
the storage code. Then the user interrupted: "let's go with your
original recommendation". That is the item's own recommendation, which
the earlier report repeated:

- decline (6), the element receiver;
- move (2), pointer container targets, and (3), array-of-struct map
  keys, to Roadmap.

No code had been changed when the interruption came.

## What the reading found, for whoever picks up N-061

The few minutes spent on (2) are recorded here because they narrow the
design.

- **Element storage types come from one gateway.** `TypeDesc.storeRT`
  (types.go) supplies them, and only three sites build a container over
  it: the slice case of `typeOf` (call.go), the map case of `typeOf`
  (call.go), and `arrayTypeOf` (array.go).
- **A pointer has a single storage type today.** `storeRT` returns
  `d.RT` unchanged for one, so every `*T` is stored as `*Pointer`. A
  storage type minted per pointer target would go in there.
- **The read/write boundary already exists.** Struct elements use
  `fromStore` on the way out of a container and `convertTo` on the way
  in, and a minted pointer type would hook in at both. `fromStore`
  tests `Kind() == Struct` and then asks `storeOwnerOf`. A second owner
  table for pointer types would add one lookup for every struct-kind
  value that is not a minted struct (registry structs), so price that
  first.
- **Count of call sites:** about 23 `fromStore` and 20 `convertTo` calls
  outside tests, and about 22 non-test mentions of `pointerType`. That
  is the "every pointer container" the item warned about.

## What changed

`ai_docs/todo/next-list.md`

- **N-049 → Closed.** Its three finished parts are recorded with the
  docs that did them: (1) array slices alias and (4) pointers key by
  location, both in `2026-1202-1158-n049-array-aliasing-pointer-keys`;
  (5) per-iteration struct clause variables, in
  `2026-1202-1114-n049-struct-clause-vars-per-iteration`. It also points
  at the three split-off IDs.
- **N-061 → Roadmap**, value low: a container of pointers checks its
  targets, via a storage type minted per target at `storeRT`.
- **N-062 → Roadmap**, value low: an array of structs as a map key, via
  an `[N]keyOf(P)` storage type. Its decode sites are the
  `decodeMintedKey` callers in expr.go: range ordering and
  `decodeIfaceKeys`. The two refusals it would lift are
  `an array of structs cannot be a map key yet` (typeOf in call.go) and
  `… cannot be part of a map key yet` (structs.go).
- **N-063 → Non-goals:** an element or field pointer receiver is the
  struct in hand (`plStruct`). The reason: only a method that keeps its
  receiver can see the difference, and a slot place would undo N-005's
  +69% → +24% trade on every element method call.
- **Next ID** went from N-061 to N-064.

Splitting into new IDs, instead of moving N-049 whole, follows the
list's precedent of N-003 splitting off N-047 and N-005 leaving N-049.
N-049's done parts should not sit in Roadmap, and one ID cannot be in
both Roadmap and Non-goals.

Comments only, no behavior change:

- `internal/interp/pointer.go`: the `plStruct` comment says the
  divergence was declined as N-063, and why.
- `internal/runner/pointers_test.go`: the comment on
  `TestAnElementReceiverIsTheStructInHand` says (6) was declined as
  N-063.
- `internal/interp/call.go` and `internal/interp/structs.go`: both
  array-of-structs key refusals name Roadmap N-062.

`docs/LANGUAGE.md` was not changed. It already documents all three:
"A container of pointers does not check what they point at", "A
pointer method on an element or a field gets the struct in hand", and
the arrays-of-structs key refusal.

## Verification

`gofmt -l internal` is empty. `go vet` over `interp` and `runner` is
clean. `go test ./internal/interp ./internal/runner` passes.

## Commits

- `a552504` N-049: close it, split (2) and (3) to Roadmap, decline (6)

## Next

Closed: N-049. Declined: N-063. Raised: N-061, N-062, N-063.
Deferred: N-061, N-062. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
