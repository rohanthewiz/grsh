# Session: the journal and `grsh resume`, designed

Session: 544f5129-478e-46c4-9b1f-36782c240a78
Date: 2026-12-26

A design session. It began with "what could take grsh to another level?" and
ended with a plan and a set of list items. No product code changed.

## The idea chosen

A script run that can be stopped, fixed and continued. `grsh --journal` records
each command as it finishes, and `grsh resume` runs the script again from the
top, skipping the commands the journal says are done. The plan is
`ai_docs/plans/journal-and-resume-plan.md`.

grsh suits this for reasons it already has: no goroutines, map ranges in key
order, every external command started in `shellexec`, and Go functions
fetched in two places only (`lookupPkg` and `builtins.Make`).

## Decisions (user, all as recommended)

- **Cleanups are held when a run fails.** Only frames still open at the failure
  are affected. `resume` registers them again by replaying, and `abandon`
  replays up to the failure and lets them run. A failure then looks the same
  as a `kill -9`, so there is one case and not two.
- **`--journal` does not turn errexit on.** Until it fails, a journaled run is
  the same run. Failures that were passed over are listed at the end.
- **The environment is live on resume**, since an expired token is a common
  reason to resume.
- **`resume`, `abandon` and `runs` become subcommands.**

## What was tried and measured

With a build of `5be3ffb`:

- With `errexit(true)`, a failed command runs the defers on the way out, so a
  temp directory is gone by the time of a resume. This is the problem the plan
  opens with.
- `recover()` does not stop errexit. `source f || ...` does not catch a Go
  error in f. A `{expr}` in a command word catches everything but Ctrl+C.
- **A bug, raised as N-097:** `exit 7` in a function called from a command word
  does not exit. Seen in a plain command, a capture, a redirection target, a
  pipeline and with `&`. Under errexit the script stops with status 1, not 7.
- One journal row in bytdb, median: 3.9 ms with fsync on every row, 0.009 ms
  with fsync left to the OS. Starting `/usr/bin/true` takes 1.05 ms.
- 50 of 50 unsynced rows were there after the writer got `kill -9`.
- `SyncEverySecond`, which the plan proposes, was not timed. N-098 does that.

## Ideas talked about, not raised

These are not in the list, since the user has not chosen them:

- Captures parsed by the declared type: `var n int = $(wc -l < f)`, or a struct
  from JSON. An error today, so the syntax is free. `json.Parse` cannot fill a
  struct either.
- `on(hosts, func)` over ssh and `par(items, func)` in local processes:
  functions run by other grsh processes, as an answer to the missing
  goroutines.
- Script options declared as a struct, giving flags, `--help` and completion.
- A shell for AI agents, built on the journal and `--plan`.

## Checks

None run on the repo: only Markdown changed.

## Next

Closed: None. Declined: None. Raised: N-097, N-098, N-099, N-100, N-101, N-102
(Roadmap). Deferred: None. Promoted: N-032 → Open. Moved: None.
Updated: N-032 (now also the journal's first phase).
Full list: `ai_docs/todo/next-list.md`.
