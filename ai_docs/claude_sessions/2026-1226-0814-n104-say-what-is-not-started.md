# Session: grsh says what it did not start

Session: b44b1d55-1b10-4e96-ad33-8cca2ac8460d
Date: 2026-12-26 (saved 08:14)

N-104, with the way out that the user chose (option 3): in `a && b &`, b is not
started if a is still running when the script ends. grsh leaves as it did, and now
says so:

    grsh: not started, as sleep 60 is still running: && ./deploy &

## How it fits together

All in `internal/shellexec/jobs.go`:

- `away` belongs to the pipeline a job is at, and not to its first one.
  `advance(j, i)` is called by the job's goroutine before pipeline i, and makes a
  new one. `pipelineAway` ignores a late feeder of an earlier pipeline.
- `settle` waits until the job's current pipeline is away, and goes along if the job
  gets to the next one meanwhile. Then it sets `stay`, on which `advance` blocks.
- `Unsettle` closes `stay`. Only `exec` needs it, when it fails and the script goes
  on.
- `Step.from(i)` (`recorder.go`) renders the rest of a chain, as xtrace does.

## Decisions

- **After the message nothing more is started.** Without that, a could end while the
  journal is being closed, and b would start after grsh had said it did not.
- **A cut job has no end in the journal.** It stays in doubt for `resume`. If a fails
  and b is passed over anyway, the job is over and its end is recorded.
- **`||` is reported too.** b is only missed if a fails, but nobody is there to see
  that. The operator is in the message, so the two can be told apart.
- **A pipeline of builtins only is never away.** The job goes on at once, so b of
  `echo x && b &` is started. Before, it was mostly lost, like N-103.
- The exit status is unchanged. A signal that ends grsh leaves no message.
- The message about a fifo that nobody opens now shows the command as written,
  `command cat < fifo &` and not `cat &`, and works for any pipeline of the chain.

## Found on the way

- `jobs` shows `a && b &` as `a | b &` (N-105).
- `resume --in-doubt=done` takes a cut job as finished, so b never runs (N-106).

## For next time

- A test that measures when grsh exits needs a file for its stderr. With a buffer,
  `exec.Cmd.Run` waits until the background job closes the pipe.
- Fault injection in copies of the tree can run next to the race detector: 10 faults,
  3 at a time, in about a minute.

## Checks

gofmt on changed files, vet (also for Linux) and all packages; the `walk` evaluator
on interp, runner, repl, shellexec and cmd; the race detector for shellexec, interp
and journal (without TestCrash). The job tests ran 15 times over under the race
detector. 10 faults put in on purpose were found; one had survived at first, and got
TestNoProcessIsNotAway. Everything ran on macOS.

## Next

Closed: N-104. Declined: None. Raised: N-105, N-106. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
