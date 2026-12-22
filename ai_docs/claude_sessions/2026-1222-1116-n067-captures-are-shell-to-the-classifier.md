# Session: N-067, a Capture Is Shell to the Classifier Too

Session: 7a16ec32-0573-4833-a800-0290c23ed891
Date: 2026-12-22

## Ask

Next list item N-067: `//` or `/*` inside a Go line's `$(...)` is read as a
comment, so `x := $(curl https://example.com/)` fails with `incomplete Go
statement at end of script` and hangs the prompt on `...`.

## Cause

Two stages read a Go line, and they disagreed about a capture. The transform
scans `$(...)` by shell quoting. The classifier, which runs first, put
go/scanner straight through it. Reproducing it showed the item was narrower
than the defect: any interior that is not balanced Go was misread.

| in a capture | go/scanner saw | effect |
|---|---|---|
| `https://x`, `notes/*.md`, `.//d` | a comment, closing paren and all | never completes |
| `it\'s` | an unterminated rune | never completes |
| `\(`, `[` | an open bracket | never completes |
| `type ls`, `var ls`, `ls := 1` | a declaration | `ls [a-c]*` became Go |
| `{`, `}` | a block brace | block depth moved |

The last two come from `trackGoLine`, which lexes the finished line a second
time through `tokensOf`. Fixing `consumeGo` alone would have left them, and
`if $(ls .//d) != "" {` would have lost its brace.

## What changed

- `internal/classify/capture.go` (new). `ScanCapture` is the transform's
  `scanShellParen`, moved unchanged. `BlankCapture` overwrites the interior
  with spaces in the byte copy being scanned, leaving `$`, `(` and `)`.
- `golines.go`: `consumeGo` and `tokensOf` call `BlankCapture` when the
  scanner returns `$`.
- `transform.go`: calls `classify.ScanCapture`.
- `internal/repl/highlight.go`: `highlightGo` is a method now, and paints a
  capture's interior with `shellLine`. It had the same flaw and would have
  dimmed a URL that runs.

## Decisions

- **Blank in place, on the `$` token.** go/scanner has by then ruled out a
  `$(` in a string, a raw string or a comment, so none of that is repeated.
  It is sound because the scanner keeps the slice it is given and looks one
  character ahead, which is always the `(`. `$(//bin/echo x)` in the tests
  would catch a scanner that looked further. The alternative, restarting a
  scanner at the `)`, needs a token.File per capture and rebased line
  numbers.
- **Blank only after the line-end check in `consumeGo`.** The scanner reads
  one token into the next line before it stops, and that line is lexed from
  the same bytes later.
- **`ScanCapture` lives in classify**, not shellparse. The transform already
  imports classify, and the classifier is the stage that decides first.
- **An unclosed capture is left as it was** in the classifier: still
  incomplete. That is its own defect, raised as N-074. The highlighter does
  treat the rest of the line as the command, since unclosed is the normal
  state while typing.
- **The reference oracle changes with the live version**, because both read
  tokens through `tokensOf`. That is what golines_ref_test.go asks for when
  behavior changes on purpose.

## Checks

- `capture_test.go`: 18 one-line captures (line end, `NeedsMore`, depth), a
  capture in a block header, nothing declared from a capture, unclosed and
  quoted `$(` unchanged, and `BlankCapture` itself.
- `testdata/scripts/capture_slashes.grsh`, a golden script.
- `TestHighlightCaptureInGo`, plus new entries in the text-preservation,
  consumeGo differential and fuzz corpora.
- Five mutations through build overlays, all caught.
- `FuzzConsumeGoMatchesRef`, 25 s, about 410k runs, no mismatch. The new
  behavior is shared by both sides, so this checks that blanking one line
  never reaches another, not the blanking itself.
- The full Go suite passes; `go vet` and `gofmt` are clean.
- Speed: `BenchmarkConsumeGo` and `BenchmarkFile` at 512 lines measured 3-7%
  slower with identical allocations. The two runs used different bench
  times, so part of that may be noise.

Not done: the book was not replayed. Its checker was not kept (N-072). The
changes there are one section removed and two paragraphs reworded; no
recorded output was edited.

## Docs

- LANGUAGE.md §4: a capture's interior is shell text, and it has to close on
  the line it opens on.
- Book: chapter 7 lost "Quote your slashes" and its two recorded outputs.
  Chapters 12 and 18 no longer mention the workaround.

## Next

Closed: N-067. Declined: None. Raised: N-074.
Deferred: None. Promoted: None. Moved: None.
Updated: N-072 (the book now records 132 outputs).
Full list: `ai_docs/todo/next-list.md`.
