# Session: N-085 — The Editor Moves In, and Split Answers

Session: 9626a90c-3d3b-4838-80bd-83c6af186e43
Date: 2026-12-23

The editor waited for good when the terminal's answer to its cursor probe
(`ESC[row;colR`) came over two reads. The list had left one thing to the user:
where a fix to reeflective/readline should go.

## Decided by the user: a copy under `internal/`

The fix was written and tested against a clone of upstream first, since it is
the same code wherever it goes. Asked then, the user chose a copy in this repo
over a pull request (the list's suggestion) and a public fork. It holds for
N-086 too. Nothing was sent upstream.

## The copy (e11ce40)

`internal/readline` is upstream at `60a4fa9`, the commit go.mod pinned.

- Only import paths changed. Each changed file says so on its first line, which
  the Apache 2.0 license asks for. `inputrc/` is MIT and keeps its own license.
- `internal/readline/README.md` lists what differs from upstream, and has the
  commands that undo the mechanical edits. Run against the original, before the
  fix went in, they left no difference in the code.
- Upstream's tests came along. They add two test-only requirements to go.mod,
  `creack/pty` and `hinshun/vt10x`.
- `inputrc/bind.go` is not gofmt-clean. Upstream's is not either; it was left.

## The fix (759867c)

`GetCursorPos` holds back the end of a read when it could be the start of an
answer, and matches it together with the next read. Everything before it is
queued as keys at once. An Esc or arrow key held that way is queued when the
answer comes, or when the probe gives up.

Not changed: `readInputFiltered` also looks for an answer one read at a time.
That matters only when another goroutine calls `Shell.Printf` or
`PrintTransientf` while the prompt waits, and grsh calls neither.

## Checks

- `TestGetCursorPosAnswerSplitAcrossReads` cuts the answer at all six places,
  and has three cases with an Esc or arrow key before it. Without the fix the
  six cuts and one of the three wait for good.
- `TestReefSplitProbeAnswerEndToEnd` types a line at a real prompt with every
  answer cut. On the pinned commit the prompt stops at the first answer. With
  the fix it passed 5 runs of 5.
- Full suite on macOS, the editor's packages under `-race`. On Linux, the
  `internal/core` tests ran in a container; the rest was vetted, not run.

## Next

Closed: N-085. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: N-086 (where its fix goes is settled),
N-035 (upstream's #127 has to be ported now, not awaited).
Full list: `ai_docs/todo/next-list.md`.
