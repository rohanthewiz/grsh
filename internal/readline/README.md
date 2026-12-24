# The line editor

A copy of [reeflective/readline](https://github.com/reeflective/readline), taken
at commit `60a4fa9ff0ac` (2026-09-30, after v1.3.0), with grsh's own fixes.

It is a copy because grsh needs fixes that upstream has not released. A
`replace` line in go.mod cannot point at a fork: `go install ...@latest`, which
the README documents, refuses a module that has one.

## Licenses

Apache 2.0 ([LICENSE](LICENSE)), and MIT for `inputrc/`
([inputrc/LICENSE](inputrc/LICENSE)). A file that differs from upstream says
`Changed for grsh` on its first line.

## What differs from upstream

- Import paths, `github.com/reeflective/readline` to
  `github.com/rohanthewiz/grsh/internal/readline`.
- `GetCursorPos` matches a cursor answer that arrives over two reads (N-085).
  An answer that another goroutine's `Shell.Printf` asked for is still looked
  for one read at a time, in `readInputFiltered`; grsh does not call it.
- `ReadKey`, for commands that take a key as their argument, looks at the keys
  already queued, and queues the ones that come behind the one it returns
  (N-086). An arrow or function key cancels the command and is then run.
  Ctrl+V (`quoted-insert`) reads with the new `ReadLiteral`, where Esc is a key
  like any other, and `prefix-meta` puts its key in front of those behind it.
- A cursor answer is taken out of the input only while a probe waits for one
  (N-089). Shift+F3 (`ESC[1;2R`) and Ctrl+F3 (`ESC[1;5R`) have the form of an
  answer, and taking one with no probe waiting blocked the key reader for good.
- vi's `f`, `F`, `t` and `T` read their character once and apply the count
  in one place, stepping from one occurrence to the next (N-091).
- Each line edited in vi starts in insert mode, as in bash, whatever mode the
  last one was accepted in (N-092).
- Ctrl+V (`quoted-insert`) puts the key itself in the line, not its picture
  (`^A`). The display draws a control character in caret notation and counts
  it as two columns (`strutil.QuoteControls`, used by `displayLine` and
  `LineSpan`) (N-090).
- A macro's keys are taken before the typed keys still queued, and a macro is
  fed in front of what is left of the one that ran it, as in GNU readline.
  Keys a local keymap reads and does not use go back where they came from
  (`putBack`) (N-093).
- A function key nothing is bound to is dropped whole in the main keymap: the
  dispatcher reads a CSI sequence to its final byte (`unboundCSI`) instead of
  leaving its tail to run as typed keys (N-094).
- Delete (`ESC[3~`) is bound in emacs, and Home and End in their `~` forms
  (`ESC[1~`, `ESC[7~`, `ESC[4~`, `ESC[8~`) in emacs, vi-insert and vi-command
  (N-096).
- vi's `;` and `,` repeat the last `f`, `F`, `t` or `T`, forward and back. A
  repeated `t` or `T` steps past the character it stopped beside, as Vim does
  (N-095).
- Left out: upstream's README, go.mod, go.sum, `.gitignore`, `.golangci.yml` and
  `.github/`.

## Taking a change from upstream

Undo the mechanical edits on a copy of this directory, and what is left is a
plain diff against an upstream checkout:

```sh
cp -R internal/readline /tmp/ours
find /tmp/ours -name '*.go' -exec perl -0pi -e '
  s|\A// Changed for grsh: [^\n]*\n\n||;
  s|"github\.com/rohanthewiz/grsh/internal/readline|"github.com/reeflective/readline|g' {} +
diff -r /path/to/upstream /tmp/ours
```
