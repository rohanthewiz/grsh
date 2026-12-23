# Session: N-083, N-084, N-087 — The README Replayed, Sourced Files Put Right

Session: e5dd5f16-94d5-4707-89e4-9cccd5f137d1
Date: 2026-12-23

First batch of a `/work-next-list` run. N-087 was found while fixing N-084 and
done in the same batch.

## N-083: the README's samples are replayed (234e1f4)

TestBookExamples covered `docs/book` only. It now runs README.md as well, as the
`front-page` subtest (`README` is the book's own first page).

- **Its own rules for a block** (`replayReadme`). `go` or `bash` followed by
  `text` is a grsh sample. A block that begins `$ grsh` is typed into the live
  shell, started in HOME. A `go` block with `grsh.NewSession` is real Go, and
  goes through `go run` against this module. Any other labelled block is an
  error, so a sample cannot drop out by accident.
- **A playground per sample**, where a chapter's blocks share one. The setup
  that `replayChapter` did inline is now `bookPlace`.
- **Links.** TestBookLinks replaces the link check in TestBookListings. It takes
  in the README and `docs/*.md`, and checks the heading a link names, using
  GitHub's rule for anchors. There are 92 links, 4 of them to a heading.
- Nothing in the README was wrong. Nine planted mistakes were all caught.

Running one chapter with `-run` still ends in a FAIL for the parent test,
because of its minimum count of outputs. That was so before.

## N-084: errexit and a file sourced in a capture (6b2eee8)

`x, err := $(source lib.grsh)` ended the script at lib.grsh's first failure.
`Run` ignored errexit for its own list, and the file's statements go through
`RunStmt`.

- The exemption is now in `Run`, not in `Capture` as the item suggested. `sh()`
  calls `Run` directly and had the fault too.
- `runList`'s `stmt` flag said the same thing for the list alone, so it is gone.
  `exemptErrExit` is the one way to raise the count, and `runTested` uses it.
- Five cases compared with bash 5.2 in a container, all the same.

## N-087: a sourced file prints where its `source` does (a51cfc0)

Seen while trying N-084 by hand: `x` came back empty and the output was on the
terminal. `source f > out.txt` made an empty file. LANGUAGE.md already promised
that Go's output could be captured and redirected.

- **One copy of the streams.** The interpreter, the builtins and captures each
  kept the session's. `State.IO` replaces all three, and is read at the time of
  use. `builtinSource` swaps it and restores it in a defer.
- `interp.New` and `builtins.Make` no longer take a Stdio, and
  `State.CaptureErr` is gone: it was `IO.Err`.
- **fmt's functions** are bound to writers that look IO up at each write
  (`State.Out`, `State.Err`). Otherwise `say := fmt.Println` in a file sourced
  with `>` would go on writing to a closed file.
- `source f < in.txt` works too, for `readLine`, commands and captures.
- Left alone: an embedded session's captures read EOF even then, to keep off the
  host's stdin. And `exit` in a file sourced in a capture still ends the script,
  where bash ends only the subshell.

## Checks

Full suite and `go vet` on macOS after each item, and the race detector on the
sourcing, errexit, capture and job tests. TestTourInABrowser failed once, in the
cleanup of its temporary directory. It passed when run again, and is N-088.

## Next

Closed: N-083, N-084, N-087. Declined: None. Raised: N-087, N-088.
Deferred: None. Promoted: None. Moved: None. Updated: N-085, N-086 (a question
for the user: where the fix goes). Full list: `ai_docs/todo/next-list.md`.
