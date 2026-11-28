# Session: Anonymous Structs, and the End of the Next-List Run

Session: 080db88a-f350-4adb-94dc-e0620846b455
Date: 2026-11-27

## Ask

`/work-next-list`, last batch, and the summary of the whole run.

## What changed in this batch

### N-005: anonymous struct types (ae5041d)

- `buildStructType` was extracted from `declareType`.
- `typeOf` now handles `*ast.StructType` through `anonStruct`. The type is
  named with its own Go spelling (for example `struct{A int}`), and it is
  interned by that name, so identical anonymous types are one type as in
  Go. It is also cached per AST node.
- N-005 stays Open for pointer types and fixed-size arrays. The item now
  explains why both are value-semantics work rather than parsing work.

### N-047: needs a design

- I investigated N-047 but did not start building it. The open question
  is what job control should do with an in-process pipeline stage.
  The specific questions are written into the item:
  - what leads the pipeline's process group;
  - what ^Z does to that stage;
  - what `kill %1` and `SignalForeground` reach;
  - what `$!` refers to.
- The alternative is forking grsh itself for each builtin stage.

## The run as a whole

Commits across this session, in order:

| Item | Commit | One line |
|---|---|---|
| N-017 | 7ad890e | panic/recover/print/println/clear/new predeclared and implemented |
| N-009 | 4aae7f3 | variables hold their declared types |
| N-013 | 78d0115 | background jobs end with their chapter |
| N-028 | 47d7a18 | transform tests; grouped-import positions fixed |
| N-029 | bf36d74 | four fuzz targets; a shell crash and four heredoc divergences fixed |
| N-002 | 3aeec8d | bash habits name the grsh spelling |
| N-026 | f558aa8 | `**` globs and brace lists |
| N-023 | fe2a98d | completion escapes, rescans PATH, `$VAR`, `cd` dirs; Tab no longer doubles the word |
| N-003 | 3599dae | pushd/popd/dirs, type, history, exec; in-process echo/true/false/pwd |
| N-005 | 4601b82, ae5041d | type switches, fallthrough, any(x), anonymous structs |
| N-006, N-004 | 887fa26 | nested struct-key elision; ^E ghost text was already done |
| N-007 | ef7ff21, 5c55d24 | `%T` names script types. ef7ff21 was pushed red and fixed in 5c55d24 |
| N-008 | a4f19eb | question recorded; the fix was tried and reverted |
| N-010/11/12 | a74c8da | `:back` crosses chapters; skips persist; the panel wraps |
| N-014 | e9ef48a | in-process shutdown; mostly already fixed by N-001 |
| N-024 | a93a560 | unit history bounded |
| N-025 | a17d8dd | `%g` follows `.git` files |
| N-042 | a7df98d | same-line labels |
| N-043 | b09a3c6 | `{expr}` errors at their script column |
| N-044 | 790b835 | positioned end-of-input errors |
| N-045 | f787d76 | loop cap is an option, off by default |
| N-030, N-046 | 3b0a53b | growForRest pinned; linearity test made deterministic |
| N-031 | bbd2e61 | CI browser discovery; a hand check on a CI image remains |

Bugs found on the way that weren't on the list:
- `x := "a\` crashed the shell.
- Tab in the default editor doubled the typed word.
- Grouped import errors were reported at the wrong line.
- Four heredoc-scanner divergences.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1               # all green
go test -race ./internal/{interp,runner,shellexec,classify,tutor} .
```

## Next

Closed: None. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: N-005 (anonymous structs done; pointers and arrays remain, with
what they need), N-047 (design questions written in). Full list:
`ai_docs/todo/next-list.md`.
