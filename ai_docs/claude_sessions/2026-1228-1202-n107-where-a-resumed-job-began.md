# Session: where a resumed job began

Session: e205f1cc-7da0-4c4c-bcbd-8d86baa54e3f
Date: 2026-12-28 (saved 12:02)

N-107. A resume with "done" starts `b` of `a && b &`. If that run was cut off as
well, "start it again" ran `a` a second time. Now it begins at `b`.

    attempt 1   a && b &   a is running at the end, and b is lost
    attempt 2       b &    "done" was said of a
    attempt 3       b &    only b is in doubt, and only b is started again

## How

- `began` (`journal/lost.go`) is the pipeline the job began with, and `Front`, the
  text before it with its operator: `a &&`. It is kept as a fact, `began N`, beside
  `lost N`, so `format` is still 3.
- `again` settles it (`Event.began`) and `goLive` writes it, in the transaction that
  makes the run live. The job waits for that (`Verdict.After`), so the fact is there
  before anything starts, and a `kill -9` does not lose it. `lost` cannot do that.
- `goLive` also takes back the facts of events from the resume point on, since other
  events get their numbers, and that of a job which begins at its beginning again.
- `Step.Front` (`shellexec/recorder.go`) is new. `Step.Line` begins with it and a
  space, so the journal takes the texts apart without parsing (`began.after`).
- `JobTable.launched` gets the pipeline to begin with. If Settle gave up on a job
  before its goroutine had got anywhere, what was lost would have begun at 0, and the
  next resume would have run `a` again.

## Decisions

- The operator is part of `Front`. After an edit of `a && b` to `a || b`, `b` is not
  what follows if `a` went well, so that is another job, and all of it runs.
- An edit in what was done makes it another job too. The choice says which it is:
  "start the rest of the new one", or "start the new one".
- The question has a line "This was done before:", and the answer is "start it again,
  without what was done".
- For a first attempt nothing changes: "This may be running now" still names all that
  is in front of what was not started.
- Runs that were resumed by an older grsh have no such fact, and all of the job is in
  doubt, as before.

## Found on the way

- A `$!` that was read in the first attempt keeps `b` from being started again, though
  the number is `a`'s (N-109). Seen with the binary.

## Checks

gofmt on changed files, vet (also for Linux) and all packages; the `walk` evaluator,
uncached, on interp, runner, repl, shellexec and cmd; the race detector for shellexec,
interp and journal (without TestCrash). The binary by hand, with a real `kill -9`
while `b` ran: the log is `a b b c end`. Everything ran on macOS.

10 faults were put in on purpose, each in a copy of the tree, three at a time. Nine
were found. The tenth, a job that was edited and begun anew keeping the old fact, was
not, and has a test now ("new start, cut off").

With other work on the machine the whole suite took about 100 s, and not the 35 s of
the last session: journal and repl are the long ones.

## Next

Closed: N-107. Declined: None. Raised: N-109. Deferred: None. Promoted: None.
Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
