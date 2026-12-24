# Session: N-096, N-095 — Delete, Home and End; vi `;` and `,`

Session: 79cffd2e-51b0-4c13-8db9-47fecf852b2d
Date: 2026-12-24

The last batch of the `/work-next-list` run. The earlier batches are
`2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert` and
`2026-1224-0857-n090-n093-n094-control-chars-macros-function-keys`. Both items
in this batch were raised by the run itself. The Open section is now empty.

## N-096: emacs, Delete, Home and End work (dadbe81)

The emacs overlay (`internal/readline/internal/keymap/emacs.go`) binds:

- `ESC[3~` to `delete-char`.
- `ESC[1~` and `ESC[7~` to `beginning-of-line`.
- `ESC[4~` and `ESC[8~` to `end-of-line`.

These are the VT220 forms (tmux, screen, the Linux console) and the rxvt
forms. The GNU defaults bind none of them, and this library does not read
terminfo, which is where bash gets them. vi-insert and vi-command already
bound Delete but lacked the same Home and End forms, and now have them.

Checked by `TestDeleteHomeAndEndAreBound` and
`TestReefDeleteHomeAndEndEndToEnd`. The first covers seven sequences in three
modes; 13 of its 21 subtests fail on the old code. The second uses Home, End
and Delete at grsh's default prompt, and also fails on the old code.

## N-095: vi `;` and `,` repeat the last find (acf13e6)

`viFindChar` now keeps the search in `Shell.lastFind` (character, direction,
skip), then calls `viFindTo`, which applies the count. `viCharSearch` sends `;`
and `,` to `viRepeatFind`. That replays the kept search the same way or the
other way, and reads no key. A repeat does not change the kept search. It
lasts from one line to the next, as in GNU readline.

One minor decision: a repeated `t` or `T` starts one place further on, so it
moves past the character it stopped beside. That is Vim's default. GNU
readline does not do this, so `;` after `t` stays where it is there. The
doc comment on `viFindTo` says so.

Checked by `TestViRepeatFind` (seven sequences, each a run of commands) and
`TestReefViRepeatFindEndToEnd` (`Bfb;;,x` on `abcabcabc` gives `abcacabc`).
Both fail on the old code.

## The run as a whole

Eight items closed, three of them raised along the way:

| Item | Commit | What |
|---|---|---|
| N-089 | dbb2a97 | Shift+F3 no longer freezes the prompt |
| N-091 | 559e125 | vi counted find reads its character once |
| N-092 | 65f7495 | vi: each line starts in insert mode |
| N-090 | db0036b | Ctrl+V inserts the key itself, drawn as `^A` |
| N-093 | 2d34f92 | Macro keys go before the keys typed behind them |
| N-094 | 8386ce9 | An unbound function key is dropped whole |
| N-096 | dadbe81 | emacs: Delete, Home and End work |
| N-095 | acf13e6 | vi: `;` and `,` repeat the last find |

Every item has a pty test that fails on the old code. The editor README's "What
differs from upstream" list names each change.

## Checks

- Full `go test ./...` and `go vet ./...` after each item.

## Next

Closed: N-096, N-095. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
