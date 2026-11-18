# Session: An Audit, a Living Next List, and the First Eight Items

Session: b9ea8257-326a-4525-b5c6-1f09d1f25851
Date: 2026-11-18

## Ask

Take a deep look at grsh for reliability, performance and usability; make
a plan; make Next-list items; begin executing.

## Method

Read the executor, runner, REPL loop and interpreter core, then stopped
reading and started *running*: about a hundred one-line probes through the
built binary (bash habits, Go idioms, error paths), plus timing against
bash and CPython and a CPU/alloc profile of the plain counting loop. The
probes found more than the reading did, and found it faster. Nearly every
item below is something a probe printed, not something inferred.

The plan is `ai_docs/todo/next-list.md` — the living list this project had
a skill for and no file. It is seeded from the audit and from what the
session docs were still carrying (the struct-key thread, tutor Phase 4,
the tour, Rounds 4 and 5 of the improvement plan). 46 items; eight closed
this session.

## What was wrong, and is not now

**Ctrl+C only ever killed one process.** `for {}` held the shell until the
100M-iteration cap; a loop of commands needed one Ctrl+C per iteration;
`wait` on a background job could not be interrupted at all. There is now a
pending-interrupt request on the shell state, raised from outside the
evaluator and taken at its next safe point (`shellexec/interrupt.go` has
the diagram). Two decisions carry it:

- *Taking consumes.* The request becomes `ErrInterrupted` exactly once and
  then unwinds as an ordinary error, so deferred functions run. A flag
  left raised would stop a deferred closure at its first statement.
- *Raising is not aborting.* A lone `sleep 10` killed by Ctrl+C raises the
  request and finishes with 130; nothing takes it, nothing is reported.

The keystroke reaches the shell by two different routes and both needed
handling: with no child running the shell gets the SIGINT; with a
job-controlled child running the *child's* group owns the terminal and the
shell gets nothing — it has to read the key off the wait status. Only the
pipeline's last command counts, so Ctrl+C in `git log | less` does not
cancel the loop around it.

**`2 * time.Second` did not run.** `binaryOp` knew the builtin kinds only;
a `time.Duration` is not an `int64` to a type switch. Named numerics now
have arithmetic, comparison and bit operations, and keep their type.
Deliberately more permissive than Go: grsh has no untyped constants, so a
literal and an int variable are indistinguishable by the time they arrive.

**Labeled `break` silently ran as unlabeled.** The interpreter had a test
asserting labels were *rejected*, with a comment warning what would happen
if they ever parsed while `BranchStmt` ignored the label. That was already
happening: the classifier took `outer:` for a shell command, so no
`LabeledStmt` ever reached the interpreter to be refused, while the
`break outer` beneath it did. The harness that held the test feeds the
evaluator directly and could not see it. Labels are implemented.

**Shell errors printed grsh's source locations**, `echo $?` printed `$?`.

## Two things nobody had noticed

**The REPL's error caret had never fired.** `//line name:1` tells go/token
that columns are unknown from there on, so every position — parse errors
included — came back with column 0. `TestUserMsgCaret` passed because it
hands `userMsg` a column it made up. The directive is `:1:1` now, and
`transform.Result.OrigCol` maps columns back on the lines the transform
rewrites.

**Errors inside a function defined in an earlier input printed `:0:0:`.**
Each Run has its own fileset; a closure's body was resolved against the
caller's. At a prompt that is every function. A `Closure` now carries the
parse it came from. A session-wide fileset was the obvious fix and the
wrong one: a `FileSet` never forgets a file.

## Performance

| | before | after |
|---|---|---|
| plain loop, ns/iter | 240 | 111 |
| plain loop, allocs/iter | 11 | 3 |
| closure call, ns/iter | 477 | 245 |
| 2M-iteration script | 0.57s | 0.26s |
| `fib(27)` | 0.26s | 0.15s |

Seven of the eleven allocations were one-element `[]Value` slices built to
return a single value. The eighth was a literal being re-parsed. Then
scopes: a one-entry Go map is ~200 bytes plus a cell per binding, for
scopes holding one to four names. `TestLoopAllocationShape` tripped its
*lower* bound both times, which is what that bound is for.

## Verification

```
gofmt -l .
go build ./... && go vet ./... && go test ./... -count=1     # 13 packages ok
go test -race ./internal/runner ./internal/shellexec ./internal/interp ./internal/classify .
```

`TestCtrlCStopsEvaluationEndToEnd` presses the real key on a pty. It was
checked to bite, not assumed: with the REPL's signal forwarding removed it
fails at the `for {}` phase; with the wait-status route removed it fails
at the loop-of-commands phase.

One timing-based test, `TestConsumeGoLinear`, failed once under a full
`go test ./...` and passes alone five of five. Not caused here (`consumeGo`
is untouched); recorded as N-046.

## Decisions worth a second look

- **`$?` expands.** LANGUAGE.md said "There is no `$?`". The bug was that
  it printed literally; rejecting it with a hint would also have fixed
  that. Expanding was the choice. Recorded on N-019.
- **`time.Sleep` in a script is the session's, not the standard
  library's.** It has to be, to wake on Ctrl+C. It returns an error on
  interrupt, which the statement-position rule then propagates.

## Files

```
internal/shellexec/interrupt.go   new — the request, Sleep, waitJob, noteChildDeath
internal/shellexec/usererr.go     new — userText
internal/shellexec/{exec,jobs,jobcontrol,embedded,builtins,expand,state}.go
internal/shellparse/parse.go      $? $$ $!
internal/transform/transform.go   //line :1:1, ColEdit, OrigCol
internal/interp/interp.go         source, labels, interrupt checks, pos
internal/interp/expr.go           eval1 fast path, literal cache, namedNumericOp
internal/interp/env.go            slice-backed scopes
internal/interp/call.go           source switch in callClosure, time.Duration(x)
internal/classify/classify.go     isLabelLine
internal/runner/session.go        Interrupt, Kill, CallChain, depth
internal/repl/repl.go             SIGINT → Interrupt, earlier-input rendering
session.go, docs/, README.md      Interrupted(err); Ctrl+C, labels, Duration
ai_docs/todo/next-list.md         new — the living list
+ tests: interrupt, positions, labels (x3), named numerics, special params
```

## Next

Closed: N-001, N-015, N-016, N-018, N-019, N-020, N-021, N-022, N-041.
Declined: None. Raised: N-041, N-042, N-043, N-044, N-045, N-046.
Deferred: None. Promoted: None. Moved: None.
Updated: N-002. Full list: `ai_docs/todo/next-list.md`.

This session also created that file: N-001 through N-040 were seeded from
the audit and from what earlier session docs were still carrying, each
with the stem of the doc that first raised it. N-041 was raised and closed
here. N-027 (a script's exit status ignores Go that ran last) is waiting
on a decision.
