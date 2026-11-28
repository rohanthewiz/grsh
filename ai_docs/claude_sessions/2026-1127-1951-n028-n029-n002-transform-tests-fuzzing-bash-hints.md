# Session: Transform Tests, Four Fuzzers, and Bash-Habit Hints

Session: 080db88a-f350-4adb-94dc-e0620846b455
Date: 2026-11-27

## Ask

`/work-next-list`, second batch. The previous batch is in
`2026-1127-1925-n017-n009-n013-panic-typed-vars-tour-jobs`.

## What changed

### N-028: `internal/transform` has tests (47d7a18)

- `transform_test.go` (an external test package, so it can classify through
  `runner`). The main test is a property over all 51 golden scripts: parse
  the emitted Go, map every identifier and literal the script spelled back
  through `//line` and `OrigCol`, and require the script to hold that same
  text at that position. It also checks that line counts are preserved.
  With `OrigCol` disabled, 47 tokens fail.
- Smaller tests cover each rewrite, capture skipping, `baseTab`, the
  regions of `OrigCol`, and error positions.
- **Bug found.** A grouped `import (...)` was collapsed onto its first line,
  so an unknown package on line 3 reported `1:22`. Now each `__import` sits
  on its own path's line with two ColEdits, and `evalImport` reports at the
  literal (`3:2`). Regression test: `TestImportErrorIsAtTheFailingPath`.

### N-029: four fuzz targets (bf36d74)

- `FuzzShellparseParse`, `FuzzClassifyFile` (chunks tile the source),
  `FuzzHeredocAgreement` (classify's heredoc scanner against shellparse),
  and `FuzzSessionEvalGoOnly`.
- `FuzzSessionEvalGoOnly` is safe to run unattended. It rejects by token
  any mention of `os`, `filepath`, `sh`, `capture`, `writeFile` and the
  other process- or file-touching names, plus `__` intrinsics and integer
  literals over 65536. It also skips any input with a shell chunk or `$(`,
  runs in a temp dir, and fires `Interrupt` after 200ms.
- **The shell crashed on `x := "a\`.** A trailing backslash in an
  unterminated string stepped `rewriteCaptures` past the end of the line.
  The scan is clamped now, and the session's panic backstop moved up to
  cover classify and transform as well as the evaluator.
- **Four heredoc-scanner divergences**, each of which made the classifier
  swallow following lines as a body the parser never reads:
  - `#` straight after `;`, `&` or `|` starts a comment;
  - `#` straight after a `>&N` dup starts a comment;
  - `<<` inside `$(...)` cannot own a body, so it is skipped
    (`skipShellParen`);
  - in a double-quoted string, `{expr}` and `$(...)` carry their own quotes
    (`skipDoubleQuoted`).
- `scanHeredocLine` reports lines that are malformed (an open quote, or an
  unreadable delimiter), so the harness doesn't compare on input the parser
  rejects whatever was counted.
- Final clean runs: heredoc 3 min (24M execs), session 2 min, classify and
  shellparse 40s or more each.

### N-002: bash habits name the grsh spelling (3aeec8d)

- shellparse refuses `$((…))` (suggesting `{…}`), backticks (suggesting
  `$(...)`; `` \` `` is still a literal), and `$'…'` (suggesting a Go
  string). A failed `function f()` line gets the Go form.
- `shellexec/bashhint.go`: "command not found" for bash builtins and
  keywords appends the grsh spelling. It fires only after the PATH lookup
  has failed, so no real program is shadowed.
- `runner.bashSyntaxHint`: a Go parse error on a bash-shaped `if …; then`,
  `for … in …; do` or `case … in` line names Go's form. It keys on the
  shape bash requires, so a real Go typo keeps go/parser's own message.
- LANGUAGE.md §8 table updated.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1   # all green after each item
go test -fuzz ... (times above)
```

## Decisions worth a second look

- **Backticks inside double quotes are now an error.** They used to print
  literally. bash would run them, so the literal output was always a silent
  wrong answer, but a script that meant the literal must now escape it.
- **Bash forms are refused, not emulated.** This follows the existing stance
  on `${VAR:-x}` and `FOO=bar`.

## Next

Closed: N-002, N-028, N-029. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
