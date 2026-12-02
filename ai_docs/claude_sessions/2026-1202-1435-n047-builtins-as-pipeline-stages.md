# Session: N-047, Builtins as Pipeline Stages

Session: b6f30e69-ba0a-4f01-b7e6-a0c4b907d0c0
Date: 2026-12-02

## Ask

The user pasted Next-list item N-047. Every pipeline stage was an
`exec.Cmd` in all three runners, so builtins were refused in a pipeline
and in the background. The in-process `echo`/`true`/`false`/`pwd` fell
back to the external program there. The item said it needed a design
first. It framed two options: an in-process goroutine stage, or forking
grsh itself. It listed the job-control questions either would have to
answer: the group leader, ^Z, `kill %1`, `SignalForeground`, and `$!`
for `echo x | cat &`.

## What was wrong, checked before designing

- `echo -e 'a\tb' | cat` printed `-e a\tb` on macOS. The pipeline ran
  `/bin/echo`, which knows only `-n`. The bare command printed `a<TAB>b`.
  So the output was silently wrong, not just a missing feature.
- `alias | grep g`, `history | grep x` and `jobs | wc -l` were refused:
  `builtin 'alias' cannot be used in a pipeline`.
- `type ls | cat` classified as Go, so it failed with `expected type,
  found '|'`.

## The design: a recorded stage

Every builtin that makes sense as a stage reads no stdin. Its output
depends only on its arguments and the shell's state. So it can run to
completion when the pipeline is set up, which is the moment bash forks
its subshell. It runs on the evaluator's goroutine, before any process
exists. Its fd1/fd2 writes are recorded in order. The recording is then
played into the stage's stdio, after pipe wiring and redirections.
Output bound for the pipe goes through a feeder goroutine, as a
heredoc's body does. Everything else is written synchronously before the
processes start, while the shell still owns the terminal, so no write
can be a background one that SIGTTOU would stop.

| | goroutine stage | fork grsh per stage | recorded stage |
|---|---|---|---|
| pid / pgroup | none | its own | none, and none needed |
| ^Z, `kill %1` | cannot reach it | exact | it has already finished |
| `$!` for `b \| c &` | undefined | the fork's pid | c's pid |
| embedded host | works | `os.Executable()` is the host: no grsh | works |
| cost per stage | a goroutine | fork + exec of the interpreter | a buffer |
| reads stdin | yes | yes | no |

The job-control answers fall out of that. The first EXTERNAL stage leads
the group and takes the terminal. ^Z, `kill %1` and `SignalForeground`
reach the processes, which are all that is still running. `$!` is the
leader's pid, so for `echo x | cat &` it is cat's. An all-builtin
background job leaves `$!` empty. The feeder blocks while its reader is
stopped and ends with EPIPE when the reader dies (Go raises SIGPIPE only
for fds 1 and 2).

Given up, and documented:

- **stdin.** The stage before a builtin writes into a pipe whose read
  end the shell closes, so it gets SIGPIPE, as in bash (`yes | true`
  ends with 141).
- **Streaming.** Output is buffered whole.
- **The racy 141.** Under pipefail, bash may report 141 for a builtin
  stage cut off by its reader. A recorded stage reports the builtin's
  own status.

The full comparison is the file comment of `internal/shellexec/stage.go`.

## What changed

**`internal/shellexec/stage.go`** (new)
- `stageBuiltin(name, args)`: the `inProcess` table, plus `jobs`,
  `history`, `type`, a listing `alias` (no `=`) and `dirs` without `-c`.
- `recording` / `fdRecorder`: one chunk per run of same-fd writes.
- `recordStage` and `play(sio, pipeW)`. A write to a destination that
  fails sets status 1, as the in-process echo does.
- `feedPipe`.
- `wireStages` / `stageWiring`. A builtin stage's pipe write end is
  owned by its feeder, so it is kept out of parentFiles. `abort()` closes
  every pipe end the shell still holds.
- `refusedStage`: the refusal now gives the reason ("a stage is a copy
  of the shell, so what it changes would be lost").

**`exec.go` `runPipes`**
- `execs[i]` is nil for a builtin stage.
- All redirections are applied before any stage runs. Builtins are then
  recorded and played, and their statuses are prefilled at their
  positions.
- An all-builtin pipeline starts nothing and returns directly.

**`jobcontrol.go`, `embedded.go`**
- `runForegroundJobControl` and `runForegroundEmbedded` take the
  prefilled `statuses` (nil means a fresh slice) and skip nil execs.
- A ^Z'd `history | less` is adopted with history's status already
  filled in.

**`jobs.go`**
- `launchJob` records builtin stages at launch, on the evaluator
  goroutine: the job goroutine may not touch session state, and `type`
  asks the interpreter. `preparedCmd.rec` carries the recording.
- `runPreparedPipeline` uses `wireStages` and plays the recording only
  when the chain reaches that pipeline, so `false && type x | cat &`
  prints nothing.

**`builtins.go`**
- `jobs` became `listJobs(st, stdio, reap)`. A stage passes
  `reap=false`: a copy's listing does not count as the shell reporting
  a finished job, as in bash.

**`classify.go` rule 4a**
- `type NAME` followed by `|`, `>`, `&`, `;` or `1>`/`2>` is the
  builtin, since none of these can begin a Go type. `<` is excluded
  because `<-chan T` is a type.

**`docs/LANGUAGE.md`**
- The echo row and the type row are updated.
- New "Builtins in a pipeline" subsection.
- The background-jobs and Ctrl+Z bullets and the §8 table are updated.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1    # green
go test -race ./internal/shellexec/ -count=1         # clean
go test ./internal/classify -fuzz FuzzClassifyFile -fuzztime 30s   # clean
```

**New tests**, in `stage_test.go`:
- `TestEchoInAPipelineIsTheBuiltin`
- `TestListingBuiltinsAsStages`
- `TestBuiltinStageStatuses`
- `TestBuiltinStageCutsOffItsWriter` (`yes | true` → 141 under pipefail)
- `TestBuiltinStageBigOutput` (500KB of history through `wc -l` and
  `head -1`)
- `TestBuiltinStageRedirections`
- `TestStateChangingBuiltinsRefusedAsStages`
- `TestJobsStageDoesNotReap`
- `TestBackgroundBuiltinStages`
- `TestEmbeddedBuiltinStage`
- `TestStageBuiltinSplit`
- `TestRecordingKeepsWriteOrder`

**Also added:**
- Classifier cases in `TestTypeBuiltinVersusDeclaration`.
- On a pty, `TestBuiltinStageJobControlEndToEnd`: `history | tr`,
  `type ls | tr`, then ^Z on `echo x | sleep 2`, `jobs`, `fg`. If the
  terminal had not gone to the external stage, ^Z would hit grsh and the
  test would hang.

**Perf**, measured against HEAD's binary:

| Loop | Before | After |
|---|---|---|
| 300× `echo {i} \| cat >/dev/null` | 0.82 s | 0.63 s |
| 300× `echo {i} \| true` | 0.51 s | ~0 s |

## Decisions worth a second look

- **The item's two options were set aside for a third.** This rests on
  "no stage builtin reads stdin". `read` breaks that assumption and is
  raised separately (N-059).
- **An all-builtin background job has an empty `$!`.** bash gives the
  subshell's pid.
- **`jobs | …` does not reap.** The next prompt still announces the
  finished job.
- **The refusal message got longer**, to give the reason.
  `TestPipelineErrorIsClean` pins the new text.

## Next

Closed: N-047. Declined: None. Raised: N-058, N-059.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
