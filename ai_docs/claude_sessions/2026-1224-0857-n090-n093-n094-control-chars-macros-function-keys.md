# Session: N-090, N-093, N-094 — control characters, macro order, unbound function keys

Session: 79cffd2e-51b0-4c13-8db9-47fecf852b2d
Date: 2026-12-23 to 2026-12-24

The second batch of the `/work-next-list` run that began in
`2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert`. All three items are in
the line editor, `internal/readline`. Its README lists each change under "What
differs from upstream".

## N-090: Ctrl+V inserts the key itself (db0036b)

`quotedInsert` used to insert `strutil.Quote`'s picture of the key: `^A` as two
characters, and `^[i` for é. It now inserts the key. The display had never had
to draw a control character, so that was the bulk of the work:

- `strutil.QuoteControls` draws C0 controls (other than tab and newline) and
  DEL in caret notation. It copies SGR sequences (`ESC[...m`) whole, because by
  then the line is already highlighted.
- `displayLine` calls it after `FormatTabs`, once every color is in. Selections
  and highlights are placed by rune, so they still line up.
- `LineSpan`, which only the input line's coordinates use, measures
  `QuoteControls` of the line, so the cursor lands where the picture puts it.
- An Esc the user puts in the line, followed by text that looks like a color,
  is taken for a color by both. They always agree, and the case is said in
  the comment.

Checked by `TestQuoteControls`, `TestLineSpanCountsAControlCharacterAsTwoColumns`,
`TestQuotedInsertDrawsAControlCharacter` and
`TestReefQuotedInsertPutsTheCharacterEndToEnd`. The third checks the screen and
the cursor column in the vt10x harness, the fourth checks through `od` that a
command gets `58 01 59`. Both pty tests fail on the old code. macOS `od` puts
two spaces between bytes, so the test squeezes them with `tr`.

## N-093: macro keys go before the keys typed behind them (2d34f92)

Every function that takes a key from the stack (`PeekKey`, `PopKey`, `PeekChar`,
`PopChar`, `PopForce`, `Pop`) now reads the macro queue first. `nextKey`
already did. The commands that feed keys (a macro bind in `run`,
`RunLastMacro`, `RunMacro`, `doLowercaseVersion`) now call `Feed(true, …)`, so
a macro run by another one goes before the rest of that one, as in GNU
readline.

`MatchedKeys` puts back the keys a local keymap read and did not use. Those
used to go to the typed queue, which with macro-first reading would reorder
them. The new `putBack` sends them to the front of whichever queue is read
first. That keeps the order they were taken in (the doc comment shows both
cases). `MatchedPrefix` needed no change: a prefix is only left over when
every key has been read.

Checked by `TestMacroKeysGoFirst`, `TestPutBackKeepsTheOrder` and
`TestReefMacroKeysGoFirstEndToEnd`: Ctrl+X m z gives `helloz`, a nested macro
`ahellobz`, Ctrl+X e z `ababz`. All three fail on the old code.

grsh's auto-indent comment (`internal/repl/editor_reef.go`) said that fed keys
lose to type-ahead. That is no longer so; the comment now gives the reasons the
accept-line override still stands (dd30327, 07785f9).

## N-094: an unbound function key is dropped whole (8386ce9)

`MatchMain` now asks `unboundCSI` whether the keys it read, and did not match,
are the start of a CSI sequence that no bind has. If so, it reads the rest of
the sequence to its final byte from keys already in the stack, and drops all of
it with no command. Before, the tail ran as typed keys: F5 left `~`, Shift+F3
left `R`. In vi insert mode the Esc's bind ran first, so F5 went to command
mode and its `~` changed case. Local keymaps are left alone, because they hand
keys they do not match on to the main keymap. SS3 (`ESC O x`) was left out on
purpose: in vi, Esc then `O` (open a line) can arrive in one read over ssh.

Checked by `TestUnboundFunctionKeyIsDroppedWhole` (seven unbound keys in emacs
and vi-insert, three bound ones that still run) and
`TestReefUnboundFunctionKeyEndToEnd` (F5, F12 and Shift+F3 in emacs and vi).
The pty test fails on the old code.

## Found on the way

- **N-096**, medium. The emacs keymap has no bind for Delete (`ESC[3~`), or
  for the `~` forms of Home and End, so they do nothing. Measured on a pty:
  `abc`, Left twice, Delete, `X` gives `aXbc`. vi-insert does bind Delete.

## Checks

- Full `go test ./...` and `go vet ./...` after each item. The editor's
  packages ran under `-race` three times, one count at a time. With
  `-count=3`, `TestCursor_Char` fails, as the N-086 doc records, for upstream
  too.

## Next

Closed: N-090, N-093, N-094. Declined: None. Raised: N-096.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
