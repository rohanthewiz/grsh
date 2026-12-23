# Session: N-082 — The Prompt Keeps Keys Typed During a Probe

Session: 82253750-7d9c-4daf-b518-213084b38227
Date: 2026-12-23

Typed quickly, `failed` reached the prompt as `faied`. N-082 had the cause
from reading the editor, and no test reproduced it.

## The cause, confirmed

The editor asks the terminal where the cursor is (`ESC[6n`) on every repaint,
so once per key, and waits for `ESC[row;colR`. In reeflective/readline v1.3.0,
a read that held both the answer and a typed key used the answer and discarded
the key.

## The fix

Upstream merged it on 2026-08-02 (#118), after v1.3.0, and has not released
it. go.mod now pins upstream master at `60a4fa9`, with a comment that says why.
The diff from v1.3.0 is six files, all read. Besides #118 it has:

- #121: with the probe off, a prompt on the window's last row is no longer
  erased by its own repaint.
- #122: the external editor falls back from `$VISUAL` to `$EDITOR`.
- #123: no stray newline when an empty buffer is repainted.

Upstream issue #124 describes the same bug and is open, but it was filed
against v1.3.0 and is answered by #118.

Not chosen:

- **A `replace` to a fork.** `go install ...@latest`, which the README
  documents, refuses a module with `replace` lines.
- **Turning the probe off.** v1.3.0 has the option. It needs the cursor's row
  to keep a prompt off the last row, where a shell's prompt usually is.

## Checks

- `TestReefProbeKeepsTypedKeysEndToEnd` (e2e_pty_test.go). The harness's
  terminal sends each key and a cursor answer in one write, so the collision
  is certain. It fails on v1.3.0 with only the first key on the line, and
  passed 20 runs of 20 on the pin. It has to turn the probe back on, since the
  harness turns it off for every other test.
- A throwaway script typed 40 lines per row below, with the answers on their
  own schedule. Lines that ran as typed:

| Key every | Answer after | v1.3.0 | Pinned commit |
|---|---|---|---|
| 4 ms | 0 ms | 38/40 | 40/40 |
| 4 ms | 4 ms | 0/40 | 40/40 |
| 4 ms | 30 ms | 26/40 | 40/40 |
| 30 ms | 30 ms | 0/40 | 40/40 |

  The last row is about a held key over ssh, so it was not only scripts.
- Full suite and `go vet` pass on macOS. For Linux, `cmd/grsh` was built and
  not run.

## Found on the way

Two more faults in how the editor reads keys, both reproduced and both still
upstream: N-085 (an answer split over two reads stops the prompt) and N-086
(Ctrl+V drops the keys that arrive with its argument).

Upstream's maintainer has said that the open pull requests will be reviewed
after Christmas. When a release follows, the pin can become a tag, and N-035
may come with it (#127).

## Next

Closed: N-082. Declined: None. Raised: N-085, N-086. Deferred: None.
Promoted: None. Moved: None. Updated: N-035 (upstream #127), N-081 (the
highlighter was fixed in 19b997f; only the README's picture is left).
Full list: `ai_docs/todo/next-list.md`.
