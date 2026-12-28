# Session: walk, and go test's cache

Session: e205f1cc-7da0-4c4c-bcbd-8d86baa54e3f
Date: 2026-12-28 (saved 13:19)

N-108. After a usual `go test`, `GRSH_INTERP=walk go test` said `(cached)` for all
eight packages that were tried, and had run nothing. Now it runs.

## Why

`go test` keeps results by the variables that the test binary reads, and notes these
only while the tests run:

    package init ─▶ TestMain ─▶ m.Run: ┌ noted: test, test, ... ┐ ─▶ exit
          ▲            ▲               └───────────▲────────────┘
          was here     the item's idea,            └ the first interp.New: here now
                       too early as well

## How

- `walkByDefault` (`interp/compile.go`) is a `sync.OnceValue` that the first `New`
  calls. A test without an interpreter does not depend on the variable, and stays
  cached.
- Tests that only start other processes have no `New` of their own, so they read the
  variable themselves: `buildBinary` in cmd/grsh, `runTour` in cmd/grsh-tour,
  `noteEvaluator` in tour, and TestCrash for its shards.
- `startShellArgs` in `repl` makes up the environment of its shell, and left the
  variable out. So the pty tests had always run compiled, whatever earlier sessions
  said of `walk`. `interpEnv` passes it on, for them and for the book.
- TestEvaluatorIsNoted looks for the variable in the test log of another test. With
  the read back at start-up it fails, and with one in a TestMain as well.

## What to expect of the cache

The same evaluator twice is `(cached)`. After going to the other one and back,
runner, tour, tutor, zshimport and journal run again. Go keeps one list of inputs
for a package, and the directories a test changes to are in it, temporary ones too.
So the list of the last run does not fit the one before. It is the same for any other
variable, and was so before. It costs time, and never gives a wrong answer.

## Found on the way

- Starting a process took up to 28 ms on this machine, at 1% CPU, with
  `opendirectoryd` at 40 to 97%. More than four at once were no faster. TestCrash
  starts thousands, and took over four minutes. The code from before the change took
  as long for the same script.
- Tests of cmd/grsh with a time limit do not stand that (N-110).
- The shards of TestCrash go on after `go test` has timed out (N-111).

## Checks

- All packages passed with both evaluators, `walk` not from the cache. For `walk`
  that includes TestCrash and the pty tests, for the first time.
- cmd/grsh failed in 3 of 6 runs, with both evaluators, in the tests of N-110. The
  last run with `walk` passed. The last compiled one failed in `over in time`, which
  then passed five times by itself.
- gofmt on changed files, vet (also for Linux), and the race detector for interp and
  tour. Everything ran on macOS.

## Next

Closed: N-108. Declined: None. Raised: N-110, N-111. Deferred: None. Promoted: None.
Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
