# Session: Next-List Run — N-049 and N-059 Both Need the User

Session: f5b91902-b314-4064-92c3-362901b39705
Date: 2026-12-02

## Ask

`/work-next-list` with no arguments: work every item in Open (and any
runnable Validate item) that doesn't need the user's direct input.

## Triage

Open held two items. Validate was empty.

| ID | Verdict | Why |
|---|---|---|
| N-049 | needs the user | The item says "Recommendation, the user's call": decline (6), move (2) and (3) to Roadmap. All three remaining parts depend on that call. |
| N-059 | needs the user | The item says "It needs two decisions first". Checking it showed the first decision is a design fork, not a detail (below). |

No item was doable, so no product code changed.

## N-059: what checking the premise found

The item says `read` is the one builtin a recorded stage cannot be. Its
two open decisions are what `read x` assigns and whether `cmd | read x`
runs on the evaluator goroutine (lastpipe). What happens to `read`
today was not recorded.

- grsh has no `read` builtin, and `read` is not in `bashHints`
  (`internal/shellexec/bashhint.go`), so it falls through to `$PATH`.
- On macOS that is `/usr/bin/read`, a FreeBSD `/bin/sh` wrapper
  (`builtin read "$@"`). It takes a line from stdin in a child process
  and drops it, with status 0.
- Reproduced with a fresh build: a script `read x; cat; type read` fed
  `printf 'first\nsecond\n'` printed `second` and `read is
  /usr/bin/read`. A script that used `{y}` after `read y <<EOF` failed
  with `undefined: y`.
- The registry has no Go-side function that reads a line from the
  shell's stdin (`grep` over `internal/stdlibreg` and `internal/interp`
  found none).
- The wrapper's one working use is a pause: `read -p "Enter to go on"`.

So the first decision is about where the line goes, which touches the
variable model LANGUAGE.md states ("one variable model: Go (`:=`) plus
the environment (`export`)"). The item now asks this as a question
with three options:

- **(a) A Go string variable.** The item's text assumed this. It needs
  a new path from a shell command into the Go env, a classifier change
  so `read x` counts as declaring x, and the lastpipe consumer stage.
- **(b) The environment, like `export`.** No new path, but script
  input goes into every child's environment.
- **(c) No `read` builtin.** Add a Go line-reading function, e.g.
  `readLine(prompt string) (string, error)`, and refuse `read` with a
  hint naming it, as `local` and `set` are refused.

**Recommended: (c).** It keeps the one variable model and needs no
classifier change or consumer stage. `cmd | read x` is already `x :=
$(cmd)`, and `while read` is `for _, l := range lines($(cmd))`. (a) is
the choice if keeping bash's `read` habit matters more.

Every option stops `read` from reaching `$PATH`, so the silent
line-drop ends whichever is picked. A refuse-with-hint stopgap was
considered and not done: it would break the pause use, and it would
be replaced once the question is answered.

## Commits

- `553df30` Next list: N-059 asks where `read x` puts its line

## Waiting on the user

- **N-049:** accept or change the recommendation: decline (6) to
  Non-goals, and move (2) and (3) to Roadmap.
- **N-059:** choose (a), (b) or (c) for where `read x` puts its line.

## Next

Closed: None. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: N-059. Full list: `ai_docs/todo/next-list.md`.
