# Session: `grsh resume`, `grsh abandon`, and jobs on the last line

Session: 0aaf9374-fb21-4ed4-bcff-ede6434d76e5
Date: 2026-12-26 (saved 02:15)

A run of `/work-next-list` over the whole Open section. This doc has its first
three items. N-101 comes after it. The plan behind N-099 and N-100 is
`ai_docs/plans/journal-and-resume-plan.md`, with "as built" notes for both.

| Item | Commit | |
|---|---|---|
| N-099 | `acf8283` | `grsh resume` and `grsh abandon`, where the point is certain |
| N-100 | `09fe2fd` | questions, `--from LINE`, `--in-doubt=rerun\|done` |
| N-103 | `d214284` | a background job on a script's last line runs |

## How it fits together

- **A resume runs the script again from the top.** `internal/journal/replay.go`
  answers each command and Go call from the recording, by order and
  fingerprint, until the resume point. Then it goes live (`goLive`).
- `resume.go` finds the point: `propose` says where a run would go on, `choose`
  and `where` settle it with the flags and the answers. `note.go` writes what a
  failed run says about itself. Both `grsh runs show` and the note use
  `propose`, so they cannot differ.
- **A question is data** (`question`): a text, and answers that each have a flag.
  At a terminal it is asked. Without one it is the error, listing the flags.
- Deferred calls are held after a failure (`shellexec/cleanups.go`,
  `interp/cleanups.go`), and run at the end of a resumed run or by `abandon`.
- **The invariant** (`Run.safe`): no going on at P if a command of a deferred call
  has `defer_reg <= P < defer_at`. What it cleaned up is not made again.
- `Verdict.After` holds a job back until the replay is over, so a resume that is
  refused later on has started nothing.
- `JobTable.Settle` waits, before exit and before `exec`, until each job's first
  pipeline is started and fed.

## Decisions

- "Done" is not offered for a command in `$(...)`, since what it printed is not
  known. Starting a job again is not offered if the script has read `$!`.
- After `exit N` with no failed command, the run goes on at the `exit`, which the
  script may not have any more. A script whose last line failed goes on there.
- After `kill -9`, prints since the last recorded command may come again, and so
  may an `echo` that was running. A row for each print would cost more than the
  commands do.
- The wait for a job is not in `launchJob`: `cat < fifo &` is stuck until the
  script's next line, so that would be a deadlock. The limit is a second, then a
  message.

## Found on the way

- `State.begin` lost the recorder's verdict for a step that runs, so
  `Verdict.After` had no effect. A mutation that nothing caught led to it.
- A run started under a symlinked directory could not be resumed from elsewhere:
  `$PWD` was another one. `resume` sets it to the recorded one.
- In `a && b &`, b is lost when the script ends first. Raised as N-104, with a
  question for the user.

## For next time

- When a mutation survives, look at whether the test can see the fault at all. Of
  the four here, one was a real bug and three were tests that proved nothing.
- `/bin/bash` 3.2 loses what follows `command x &&` in the background. Compare
  with plain words, and with zsh as well.
- A test that sets `HOME` does so after `go build`, which has its module cache
  there, read-only.
- `TestCrash` runs in 8 shards, as subprocesses, without fsync (`NoDisk`), in
  about 28 s.
- `internal/readline/inputrc/bind.go` is not gofmt-clean. It is a copy of an
  upstream file and was left alone.

## Checks

gofmt on changed files, vet and all packages; the `walk` evaluator; the race
detector for shellexec, interp and journal (without TestCrash since N-100, which
ran under it for N-099). TestCrash stops scripts at every command in several ways:
1198 cases, on both evaluators. The faults put in on purpose were found, after the
tests above were repaired. Linux: `go vet` only, for N-100. Everything ran on
macOS.

## Next

Closed: N-099, N-100, N-103. Declined: None. Raised: N-103, N-104.
Deferred: None. Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
