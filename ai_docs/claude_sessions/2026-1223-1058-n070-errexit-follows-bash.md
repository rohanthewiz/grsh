# Session: N-070 — errexit Follows Bash's Rule for Lists

Session: a792b83f-3254-4115-a318-95136b529cf7
Date: 2026-12-23

N-070 had waited for a decision: should `a && b` end a script under
`errexit(true)` when `a` fails? The user chose to match bash.

## What was wrong

`runShellStmt` (call.go) tested the final status of the whole line. That
cannot say which command failed, and it was wrong in both directions:

| Under errexit | grsh before | bash |
|---|---|---|
| `false && echo x` | ended the script | goes on |
| `false; echo x` | went on, printed `x` | ends at `false` |
| `true && false; echo y` | went on, printed `y` | ends |

Only the first was in N-070. The other two contradicted LANGUAGE.md, so they
would have been fixed whatever the decision.

## What changed

- **`shellexec.RunStmt`** is `Run` for statement position. It tests errexit
  after each item of the list and returns `ExitErr` there, so it can stop
  partway. `Run` still ignores errexit: `$()` and `sh()` hand the failure to
  the script as a value.
- **`runAndOr` reports `tested`**: the last pipeline that ran was not the
  chain's final one. The rule is about position, so `true && false` still
  trips.
- **`State.errExitOff`** carries the exemption into what an exempt command
  runs, so `source lib.grsh || echo caught` reaches its fallback. A count,
  since a sourced file can have chains of its own, and restored by `defer`,
  since a panic below it is recovered in a session that may live on.
- Interactive sessions never trip, as before (`State.errExitActive`).

## Which bash

Shells disagree about a file sourced from an exempt position. bash 5.2, zsh
and ksh keep the exemption inside it; bash 3.2 (macOS's own) and dash do not.
grsh follows bash 5. The 5.2 answers came from a throwaway container
(`postgres:17`, already on the machine). Every other case gave the same answer
in both versions.

A chain at the end of a sourced file is exempt inside it, yet leaves 1 as the
status of `source`, which then trips on its own. bash does the same.

## Behaviour to know about

A script that relied on `a && b` stopping when `a` fails now goes on. One with
`false; something` on a line now stops.

## Checks

- `TestErrExitLists` (shellexec) for single lines, `TestErrexitNested` (runner)
  for sourced files, functions, loops and captures. Eight of the runner's
  results fail with the old call.go put back.
- Full suite, the walker (`GRSH_INTERP=walk`) on interp, runner and repl, and
  `-race` on shellexec and runner: all pass. The book's new example in
  chapter 9 is replayed by the book test.

## Docs

LANGUAGE.md ("Failure behavior") has the rule with a table. Chapter 9 has an
example where it had a warning, and chapter 18 loses its entry.

A first draft of LANGUAGE.md said that a capture never ends the script.
Checking it showed otherwise: a file sourced inside one still does. The text
names the exception, and it is raised as N-084.

## Next

Closed: N-070. Declined: None. Raised: N-084. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
