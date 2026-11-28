# Session: `**` and Brace Lists, Completion, and the Everyday Builtins

Session: 080db88a-f350-4adb-94dc-e0620846b455
Date: 2026-11-27

## Ask

`/work-next-list`, third batch. The earlier batches are in
`2026-1127-1925-…` and `2026-1127-1951-…`.

## What changed

### N-026: `**` globs and brace lists (f558aa8)

- `shellexec/globstar.go`. A path segment that is exactly `**` walks the
  tree with bash globstar's rules: zero or more directories, hidden names
  skipped, and symlinked directories listed but not descended into. The
  `glob()` builtin shares the walker through `shellexec.Glob`.
- `shellparse/brace.go`. A `{...}` is a brace list when it has a comma at
  Go nesting depth 0 and no blank, or when it is an integer or letter
  range. Anything else stays `{expr}`, and nothing inside double quotes is
  a list.
- Lists expand at parse time, which is bash's order: one `Word` per
  alternative, and each alternative is parsed as a shell word of its own.
  Expansion is capped at 10000 words. A redirect target that expands to
  more than one word is an "ambiguous redirect".

### N-023: completion (fe2a98d)

- **Bug found: Tab doubled the typed word in the default editor.**
  `cat plai<TAB>` inserted `plaiplainname.txt`. `completeReef` called
  `.Prefix(word)`, which prepends `word` to every inserted value; the
  intent was the `PREFIX` field, which names the text to replace. No test
  had driven Tab through the real editor. `TestReefCompletesAFilenameWithASpace`
  does now, on a pty, and it fails on the old code.
- File candidates are backslash-escaped, including `{` and `}`.
  `currentWord` treats `\ ` as part of the word.
- The `$PATH` cache is rebuilt when `$PATH` changes or a directory's mtime
  moves. The mtimes are checked at most once a second.
- `$NAME` and `${NAME` complete from the environment. `cd` and `pushd`
  offer directories only.

### N-003: builtins (3599dae)

- New builtins: `pushd`/`popd`/`dirs`, `type`, `history` and `exec`.
  `type` finds Go functions through `Interp.IsFunc`; `history` reads the
  REPL's units through `Session.SetHistory`.
- `echo`, `true`, `false`, `pwd` and `:` run in-process when they are a
  simple command. In a pipeline the external program runs, because a
  pipeline stage is still an `exec.Cmd`. 300 `true`s went from 0.38s to
  ~0.
- Classifier rule 4a: `type NAME` with exactly one word is the builtin.
- The `exec` entry was removed from `bashHints`.
- Split off as new item **N-047**: builtins as pipeline stages, plus
  `read`, `test`/`[` and `printf` in-process.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1   # green after each item
go test -fuzz FuzzShellparseParse -fuzztime 45s     # clean over brace code
```

## Decisions worth a second look

- **In a pipeline, `echo -e` now behaves differently from a bare `echo -e`
  on macOS.** A bare `echo -e` runs bash-compatible in-process; in a
  pipeline `/bin/echo` runs, and it knows only `-n`. This is the same split
  bash itself has.
- **`type A B` is Go.** Asking about several names needs `command type a b`.
- **`KillJobs`, `exec`'s refusals and `cd` directories-only** are each
  small, reversible choices, recorded in the code comments.

## Next

Closed: N-003, N-023, N-026. Declined: None. Raised: N-047.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
