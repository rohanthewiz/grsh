# Session: N-086 — The Keys Behind the Key

Session: 9626a90c-3d3b-4838-80bd-83c6af186e43
Date: 2026-12-23

Same session as `2026-1223-1644-n085-the-editor-moves-in-and-split-answers`,
which put the line editor in this repo. A command that reads one more key
(Ctrl+V, vi's `f`, `t`, `r`, `R`) took the first key of a new read, dropped the
others, and did not see the keys already queued.

## The fix (e4ab411)

In `internal/readline/internal/core/keys.go`, `ReadKey` takes the next key from
the queue, reads only when that is empty, and queues what is left of the read.

Three things followed from keeping what used to be dropped:

- **An arrow key as the argument.** It is an Esc, which cancels, and then `[C`,
  which would now run as commands. When `[` or `O` follows the Esc, all of it
  stays queued: the command is cancelled and the key does what it does at the
  prompt. After an Esc with anything else behind it, the Esc is used up and the
  rest is kept.
- **Ctrl+V wants the Esc.** It uses a new `ReadLiteral`, which has no abort key.
  Ctrl+V and Up gives `^[[A`, all of the key, where it gave `^[`.
- **`prefix-meta` feeds its key back.** It put it behind the keys typed after it.
  It goes in front now. Checked by hand, with no test of its own.

A macro's keys still come before typed ones here, as before.

## Measured on a pty, before and after

| Typed (one write between bars) | Before | After |
|---|---|---|
| Ctrl+V, `abcd` | line broken | `abcd` |
| Ctrl+V and `abcd` in one | waits | `abcd` |
| `0fxrZ` on `abxcd` | waits | `abZcd` |
| `R`, `YYY`, Esc on `abxcd` | `Ybxcd` | `YYYcd` |
| `f`, Right, `rZ` on `abxcd` | line not run | `aZxcd` |

## Checks

- `TestReadKeyKeepsTheKeysBehind`, `TestReadLiteralTakesAnEscape` and
  `TestReadKeyWhileAnotherRoutineWaits` call the reader alone, 20 runs under
  `-race`. `TestReefKeyArgumentKeepsKeysEndToEnd` does Ctrl+V and vi at a real
  prompt; each of its three parts fails on the editor before the fix.
- Full suite and `go vet` on macOS, the editor's packages under `-race`. On
  Linux, the `internal/core` tests in a container.
- The `internal/core` package fails when run with `-count=2`
  (`TestCursor_Char`). Upstream's does too: a test changes what the next run
  starts from.

## Found on the way

Five more faults in the editor, all there before this change, none fixed:
N-089 to N-093. The one to look at first is N-089: Shift+F3 freezes the prompt,
and Ctrl+C does not get it back. A stack dump shows the editor taking the key
for an answer to its cursor probe and handing it to nobody.

## Next

Closed: N-086. Declined: None. Raised: N-089, N-090, N-091, N-092, N-093.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
