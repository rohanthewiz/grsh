# Session: N-008, One Struct Type per Shape

Session: 105dbffb-629d-4e69-b36d-c8441317c758
Date: 2026-11-27

## Ask

"do N-008 - one type". N-008 had been left Open with a question: should
identical re-declarations of a struct be one key type, or one type per
declaration? The user chose **one type**.

## What changed

### N-008: an identical re-declaration is one type

- **Cause, as recorded before.** `StructKey` carries `T *StructType`, but
  storage interns struct types by shape. After `type P struct{X int}` was
  typed again, `m[P{1}]` missed the key stored under the first P. Scripts
  also saw `==` and `x.(P)` return false across the re-declaration, while
  a `[]P` accepted either P.
- **Fix.** This is not the reverted `keyOwnerOf` re-encoding from the
  last session. Here `buildStructType` interns the `*StructType` itself:
  - It works per interpreter, through `Interp.structBySig`, keyed on the
    signature `structSig` already builds.
  - The check runs right after the field loop. A re-declaration therefore
    costs field resolution only, with no minting.
  - The first declaration of each shape is registered and stays.
  - So a re-declared P *is* the first P. Map keys, `==`, `x.(P)`, type
    switches and nested struct keys all agree. A type declared inside a
    loop is one type, which is also what Go says.
- **`sameDeclaration` guards the swap.** Every unresolved field spells
  `?` in the signature, so `F func()` (incomparable) and another
  unmodelled field type sign the same. The guard compares the `noCmp`
  verdict, and each field's `RT`/`ST`/`KT` by identity. It skips `el`,
  which is rebuilt per resolution.
- **Why per interpreter.** It follows the `anonByName` precedent: a type
  is a binding in one session's world. Minted reflect types stay
  process-wide. So P declared in two interpreters is still two
  StructTypes that share a key type, which is the case `keyCmp` still
  declines on.
- **The three tests the question named did not need re-baselining.**
  `declare` builds a fresh interpreter per call, so they still produce
  two StructTypes under one key type. Their comments, and the
  `keyCmp`/`structSig` comments, now say "two interpreters" instead of
  "a re-declared P". `TestTwoDeclarationsOfAStructShareAFieldSlot` is
  kept, and its comment explains why.
- **New tests** in `internal/interp/n008_test.go`:
  `TestARedeclaredStructIsTheSameType` (seven cases, including "a changed
  shape is still a different type"), `TestALoopDeclaredStructIsOneType`,
  and `TestSameDeclarationKeepsTheComparabilityVerdict`.
- **Before and after** (a script file run through `cmd/grsh`): before,
  the lookup missed and `==` and `x.(P)` were both false. After, it
  prints `one true` / `true`.

### Found on the way: N-048

The first loop test used `map[any]int` with `m[P{1}]++`, and it failed
even with a **single** declaration (`len == 2`). A struct in an
interface-typed key position goes in as the erased `*StructVal` and is
hashed by pointer. That is a separate defect, now filed as N-048. The
loop test checks `==` instead and has a comment pointing at N-048.

## Verification

`go vet ./...` is clean, and `go test ./...` passes in every package.

## Next

Closed: N-008. Declined: None. Raised: N-048. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
