# Plan: the journal — `grsh resume`, `--plan`, `xtrace`

*Drafted 2026-12-26, decisions settled the same day. The work is N-032 and
N-097 to N-102 in `ai_docs/todo/next-list.md`, which says what is built.*

## Concept

A script run with `--journal` writes down each command as it finishes. When
the run fails, you fix the cause, edit the script if you need to, and
`grsh resume` carries on from the command that failed. Finished commands are
not run again.

```
$ grsh --journal release.grsh v1.4
grsh: release.grsh:31: git push origin v1.4 failed (status 1)
  12 commands done. 1 cleanup is waiting and has NOT run:
    line 9   rm -rf {tmp}
  grsh resume release.grsh     continue from line 31
  grsh abandon release.grsh    run the cleanup and close the run
$ grsh resume release.grsh
grsh: 12 commands already done, continuing at line 31
```

Resuming does not restore a saved interpreter. It **runs the script again from
the top**, for real, and answers each request to the outside world from the
journal until the journal runs out:

```
            first run                         resume
 Go code    runs                              runs again
 command    starts a process, result kept     skipped, recorded result returned
 time.Now   real clock, value kept            the recorded value
 readFile   real file, contents kept          the recorded contents
 cd, export runs                              runs again (it changes THIS process)
                                              ── journal exhausted ──
                                              everything is real from here
```

That works only if the Go code does the same thing twice, and grsh's nearly
does: there are no goroutines, and a map ranges in sorted key order
(`sortMapKeys`, expr.go). The exceptions are listed under "Limits".

One rule governs the design:

> **Until it fails, a journaled run is the same run.** Same commands, same
> output, same status. The journal only observes.

After a failure there is one deliberate difference, and it is the subject of
the next section.

## The `defer` problem

### What goes wrong

```go
errexit(true)
tmp := $(mktemp -d)
defer func() {
    rm -rf {tmp}
}()
go build -o {tmp}/app ./cmd/app
tar czf app.tgz -C {tmp} app        // fails: the disk is full
```

`defer` runs on the way out of a failure, as it should. So at `resume` the
journal says `mktemp` and `go build` are done, and both are skipped, but the
directory they filled is gone. `tar` fails for a reason that has nothing to do
with the script.

### Which cleanups matter

Not all of them. A function that returned normally has its acquire *and* its
cleanup in the journal. Both are done, both are skipped, and nothing later
needs what was cleaned up. Only frames that are still **open** when the run
fails are affected: their cleanups run because of the failure, ahead of time.

```
 main            open     defer rm -rf {tmp}     ◀── early: this is the problem
 └─ package()    open     defer umount {img}     ◀── early: this too
    └─ tar ...   FAILS
 build()         closed   its defers ran at its end: replayed with it, harmless
```

### Options

| | What a failure does | Verdict |
|---|---|---|
| A. Run cleanups, resume anyway | as today | The bug above |
| B. Run cleanups, redo what they undid | needs to know what `rm -rf` undid | Not knowable |
| C. Explicit `step("name", func)` blocks | only whole steps are skipped | Same bug as soon as one step uses another's temp directory, and every script must be rewritten |
| **D. Hold the cleanups** | open frames' defers do not run | **Chosen** |

**Why D.** A `kill -9` or a dead battery already leaves a run in exactly this
state: failed, with no cleanup done. Resume has to cope with that state
anyway. Holding makes an ordinary failure and a crash the *same case*, with
one mechanism and one set of tests.

Holding costs nothing to store. A deferred call is a closure over live
variables and could not be written to disk, but it does not need to be:
replaying the script registers it again.

### What happens to a held cleanup

- **`resume`** replays the script, which registers the defers again. They run
  when their frames end, as if the failure had never happened.
- **`abandon`** replays the *whole* journal, including the failed command and
  its recorded status. The script fails again at the same place, this time
  with holding off, so the defers run for real. No special unwinding code.
- **Neither**: the run stays listed by `grsh runs` with its cleanups pending.
- **`--no-hold`**: cleanups run at the failure as they do today, and the run
  is closed. It keeps its journal as a record but cannot be resumed. This is
  the mode for CI and for anyone who only wants the audit trail.

A run is therefore either resumable or cleaned up, never something in between.

### When is a failure final?

Holding must not break `recover()`. A deferred function that is about to
recover is control flow, not cleanup, and has to run. So `popFrame` holds only
when nothing can still catch the error. Checked against today's behaviour:

| Can it catch a failure? | Ctrl+C | `exit`, errexit | Go error, panic |
|---|---|---|---|
| `recover()` in a deferred func | no | no | **yes** |
| a `{expr}` in a command word | no | no ¹ | **yes** |
| `source lib.grsh \|\| ...` | no | no | no |
| `x, err := f()` | not unwinding: an ordinary return | | |

¹ It could until N-097 was fixed; see "Found on the way".

A failure is final when both of these hold:

1. No `{expr}` is being evaluated. This needs a depth counter in
   `wordEval.EvalGoExpr`, the one place they start.
2. The error is not `recoverable()`, **or** no open frame has deferred a
   function that calls `recover()`. Go requires `recover()` to be called
   *directly* by the deferred function, so scanning that function's own body,
   and not nested literals, is enough.

`in.frames` already holds every open frame, across `source` too, so the scan
needs no new bookkeeping. It runs once per failure.

When some frame *might* recover, defers run innermost-first as today. If one
does recover, the script carries on and those defers were ordinary commands.
If none does (a conditional recover that declined), cleanup has already run
and the run is closed. That is rare, and the message says so.

A failure *inside* a deferred call is final by the same test: the remaining
defers are held and `resume` goes back to the one that failed.

### The invariant

Holding covers failures. Two other things can move the resume point backwards:
`resume --from LINE`, and the guess made for `exit 1` (below). Both could land
inside a frame that has since closed, whose temp directory is gone. So one
check guards every resume, however the point was chosen:

> **Never go live at a point P if a cleanup registered before P has already
> run after P.**

Each deferred command's event stores the event number at which its `defer` was
registered (`defer_reg`), so this is one scan of the events after P. When it
fails, grsh refuses and names the nearest safe line, which is where that
frame was entered.

### What holding gets wrong

A held cleanup may be one that *must not wait*: a lock, a cordoned node, a
site in maintenance mode. Running it at the failure is no use without redoing
the acquire on resume, and grsh cannot guess the pair. The author has to state
it:

```go
bracket(func() {
    kubectl cordon {node}
}, func() {
    kubectl uncordon {node}
})
```

The second function runs at a failure even under `--journal`, and on resume
the first runs again for real. So: `defer` for state you want kept (files),
`bracket` for state you must not keep (locks). It is phase 4. Until then the
failure message lists every held cleanup, so nothing waits silently.

## Where to resume

| The run ended by | Resume at | Asks? |
|---|---|---|
| errexit | the command that tripped it | no |
| a Go error that carries a command's failure (`panic(err)` after a capture) | that command | no |
| any other Go error | the end of the journal | no |
| Ctrl+C | the interrupted command | no |
| `exit N`, nonzero | the last command with a nonzero status | if anything but prints ran since |
| a crash | the command with a start and no end | **always** |

- The second row needs `evalCapture` to add an `event` attribute to the error
  it already builds with `status` and `loc`.
- `exit 1` is ambiguous because the usual idiom is
  `if !ok() { echo "failed"; exit 1 }`: the command to retry is not the last
  one. grsh proposes, and lists every finished command that would run again.
- A command that was running at a crash is **in doubt**. It may have done its
  work. The choices are run it again, treat it as done, or stop.
- With no terminal to ask on, every "ask" becomes a refusal that names the
  flag to pass (`--from LINE`, `--in-doubt=rerun|done`).

### When the script no longer matches

Each event has a fingerprint: the expanded words, prefix assignments, resolved
redirections, heredoc text and working directory. Line numbers are not in it,
so comments, reordered functions and edits after the failure cost nothing.

If command N of the replay does not match event N, grsh stops **before running
anything** and shows both:

```
grsh: release.grsh:12 has changed since it ran
  then   go build -o /tmp/x1/app ./cmd/app
  now    go build -race -o /tmp/x1/app ./cmd/app
[r]un from here   [k]eep the old result   [q]uit
```

There is no searching ahead for a later match. Guessing wrong there would skip
a command that never ran.

## What gets recorded

### Commands

The unit is the **pipeline**, because that is what `&&` and `||` join:
`a && b || c` is up to three events, and `runAndOr` replays unchanged from
their recorded statuses.

| Kind | First run | Replay |
|---|---|---|
| external pipeline | start row, run, end row | skip, return status |
| the same inside `$(...)` | also keeps what it wrote to the capture | write that back |
| `echo` `printf` `test` `pwd` `type` ... | end row only (cannot stop half way) | skip, return status |
| `cd` `export` `alias` `pushd` `source` ... | run, end row | **run again**, compare the status |
| `cmd &` | start row at launch, end row from the job | recreate the finished job |
| a job still running when the run ended | start row only | in doubt, as after a crash |
| what such a job had still to start (`b` of `a && b &`) | a fact in the run table, `lost N` | started, if `a` is said to be done |
| where such a job began, if a resume has started it in the middle | a fact in the run table, `began N` | it begins there, if it is started again |

Three consequences worth stating:

- **`test -f x` is replayed, not re-asked.** The file may exist now *because*
  a later step made it.
- **Redirections must not be opened during replay.** `> out.txt` truncates
  when opened, which would destroy the output of a command that is then
  skipped. `resolveRedirs` and `applyResolved` are already separate for the
  sake of jobs. `runSimple` and `runPipes` have to resolve, ask the journal,
  and only then apply. A `source x > log` replays with its file opened for
  append.
- **Statement output is not recorded.** The child has the real terminal, and
  putting a pipe there would change what it prints. Only its status is kept.

Captures over 64 KiB go to a file beside the database, since bytdb keeps its
data in memory.

### Go calls

Every registry function and builtin gets an effect class:

| Class | Functions | Replay |
|---|---|---|
| pure | `strings` `strconv` `math` `sort` `regexp` `json` `errors` `serr`, `lines` `fields` `trim`, most of `filepath`, `fmt.Sprint*` | call |
| observe | `time.Now` `time.Since` `readFile` `exists` `glob` `readLine` `os.ReadFile` `os.Getpid` `os.Hostname` `filepath.Glob` | recorded value |
| act | `writeFile` `appendFile` `os.WriteFile` `os.Mkdir*` `os.Remove*` `os.Rename` | skip, recorded result |
| process | `cd` `setenv` `os.Setenv` `os.Unsetenv` `errexit` `pipefail` | call |
| print | `fmt.Print*` `print` `println` `logger.*` | silent |
| live | `env` `os.Getenv` `os.Environ` `os.UserHomeDir` `os.TempDir` `pwd` `os.Getwd` `status` `ok` `args` | call |
| shell | `sh` `capture` | call: the pipelines inside are events of their own |
| sleep | `time.Sleep` | skip |

Two observations are not function calls and need their own hook in
`expandWord`: **globs in command words** (`rm *.tmp` matches nothing the second
time, so the words would differ) and **`$$` and `$!`** (`/tmp/build.$$` must
keep the first run's number).

The environment is deliberately *live*. The commonest reason to resume is a
token that expired, and the new one must be seen. If an earlier command had
the old token among its words, the fingerprint differs and grsh asks.

Observations are buffered and written in the same transaction as the next
command's start row. Nothing outside the process can depend on one before
then, so `time.Now()` in a hot loop costs no extra writes.

## Architecture

```
 cmd/grsh        --journal  --no-hold  --plan  -x
                 resume  abandon  runs
    │
    ▼
 internal/runner     builds the session with a Recorder (nil = off)
    │
    ├── internal/interp      popFrame: hold     lookupPkg: wrap by class
    │
    └── internal/shellexec   runSimple, runPipes, launchJob: Begin / End
             │
             ▼  Recorder interface, declared in shellexec
        internal/journal
             store.go     run directory, lock, bytdb tables
             cursor.go    replay position, fingerprints, going live
             effects.go   the class of every Go function
             trace.go     xtrace: a Recorder that only prints
             plan.go      --plan: a Recorder that answers "skip"
```

```go
// Recorder sees every step after expansion and before anything is opened or
// started. A Step is a foreground pipeline, or a whole background job.
type Recorder interface {
    Begin(*Step) (Verdict, error) // run, skip (with status and output), or stop
    End(*Step, Result)            // from the job's goroutine, for a job
}
```

*As built (N-032, `shellexec/recorder.go`):* the session has two of them. The
`Recorder` decides whether a step runs, and the `Trace` is shown the ones that
do, so `xtrace(true)` works inside a journaled run. With neither, a pipeline
costs what it did before (measured on `[ a = a ]`: 500 ns, 29 allocations).

*As built (N-098, `internal/journal`):* recording is `journal.go`, with
`store.go`, `read.go`, `runs.go`, `effects.go` and `codec.go`. Where it differs
from this plan, or adds to it:

- `Result` has the status, what the step added to its capture, and whether the
  failure went unnoticed. A `Recorder` that is also a `Watcher` is asked for
  globs, `$$` and `$!`, and told when the script reads the last status. The
  wrapping is `State.WrapGo`.
- Results of Go functions are kept as gob, since JSON replaces bytes that are
  not UTF-8. An error comes back as its message.
- `grsh runs` never opens a run's database. It reads a copy, because opening
  one is a write: it cuts off a half-written record, which in a live run is one
  being written.
- A run directory has one more file, `whole`. It is removed when the recording
  stops before the run does. On a full disk nothing can be written to say so,
  and the run would look like a crash with fewer commands than were run. **A
  resume must refuse a run without it.**
- The run stops being recorded at about 512 MB of memory, some 200,000 events
  (bytdb keeps every row in memory, about 2.5 KB each here).
- Ctrl+C reaches the command and grsh at once, and the journal catches it, so
  the script could get to its next command before grsh died. The end of every
  command now waits for a signal that is on its way (`afterSignal`). Whatever
  2a does at an interrupt has to keep that.

*As built (N-099, `replay.go`, `resume.go`, `shellexec/cleanups.go`,
`interp/cleanups.go`):* `defer_reg`, `held`, `superseded` and the piped-input
warning are there now. Where it differs from this plan, or adds to it:

- **A mismatch ends the process** (`refuse`), and is not an error in the script.
  An error on its way up would run deferred calls and could be recovered.
- **Prints are counted.** No event stands for a `fmt.Println`, so each command's
  row has how many there were since the one before (`said`), and a resume
  swallows that many after the last command it skips. A print beyond that is
  new, and starts the live part. `time.Sleep` counts as a print.
- **The error is followed back to its command** by identity: the error at the
  bottom of the chain is the same value however it is wrapped, joined or given
  to `panic`. No attribute is added, since `%v` of an error would show it.
- **A Go error asks if commands other than prints ran since** the one it came
  from. Those would run twice. (N-099 refused it, N-100 asks.)
- **A run whose defers ran because of the failure is refused** (`cleaned`): one
  that might have recovered and did not, or one that failed itself on the way.
- **`abandon` runs the saved copies** of the script and of what it sources, so it
  works whatever has become of them. After Ctrl+C or a crash the script does not
  fail by itself the second time. It is interrupted at the first thing it had
  not done, and not before, because a `defer` may come after the last event.
- **A deferred call that has begun is completed by `abandon`**, and stays in the
  list of held ones until it is over. After Ctrl+C in the middle of a cleanup,
  nothing has been cleaned up.
- **An `abandon` that is interrupted can be repeated.** The cleanups it did have
  events, and `unwound` says which is the first.
- **A `source` has a kind of its own.** It runs again, silent if its file was
  done before the resume point and with its redirections appending otherwise.
  Which it was is in `until`, the last event in the file.
- **The piped-input warning is part of the failure message**, and not at the
  start, so a run that succeeds says nothing extra.
- `time.Time` values lose their monotonic clock reading in the first run too, or
  a difference between two would not be the same again.

*As built (N-100, `resume.go`, `note.go`, `cmd/grsh/resume.go`):*

- **A question is data** (`question`): a text, and answers that each have a flag.
  At a terminal it is asked. Without one it is the error, with the flags listed,
  so the two cannot say different things.
- **`--from` is exact.** A line where several commands ran is not enough, and grsh
  lists them as `12.1`, `12.2` ... `runs show` numbers them in the same way.
  `--from end` is after the last command. Lines are those of the script when the
  commands ran, and a resume moves the rows it goes over to the new lines, so a
  run never has lines of two versions.
- **The invariant needs two numbers.** `defer_reg` is when the deferred call was
  registered and `defer_at` the first event in it. A point P is refused for a
  command with `defer_reg <= P < defer_at`. With `defer_reg` alone, going on in
  the middle of a cleanup would be refused too. If nothing before P is skipped,
  any P is safe.
- **`exit N` with no failed command** goes on at the `exit`, and not after it: by
  then the script may not have it any more.
- **A script whose last line failed** goes on at that line. The table above does
  not have that case.
- **"Done" cannot be said of a command in a `$(...)`**, since nobody knows what it
  printed. A capture is marked in the fingerprint for that.
- **A job that is started again waits until the replay is over**
  (`Verdict.After`), so that a resume refused later on has started nothing. It
  is not offered if the script has read `$!`: the script would go on with the
  old number, and may `kill` it.
- **A restart of the machine is known by the boot ID.** With a command in doubt it
  only changes the words of the question. Without one it asks whether to go on
  after the last command known.
- **Prints may repeat after `kill -9`**, those since the last command. A row for
  each would cost more than the commands do. A builtin like `echo` has no row
  until it is over, so one that was running at that moment runs again.

`xtrace`, `--plan`, recording and replay are four implementations of this one
interface. That is why `xtrace` is phase 0: it proves the hook is in the right
place at no risk.

**Go calls are wrapped at lookup, not at the call.** `lookupPkg` is the one
place a registry function is fetched, and the builtins are one map from
`builtins.Make`. With a Recorder set, both hand back a `reflect.MakeFunc` of
the same type. The walker and the compiled closures then need no change and
cannot disagree about it.

**Silence during replay** belongs in `currentOut` and `currentErr`, which look
up the stream on every write. `print` and `println` write to `IO.Err` directly
and must move to `Err()`.

### Storage

```
~/.grsh_runs/                     0700
  2026-1226-0931-release-k3f9/
    lock            flock, held while running or resuming
    journal.db      bytdb: tables run, events, held, superseded
    script.grsh     the source as last run, plus each sourced file
    out/17          a capture too large for a row
```

**One database per run, not one for all.** bytdb allows one process per file
and does no locking of its own, and two scripts may well run at once. The cost
is that SQL reaches one run at a time; `grsh runs` opens each to build its
list. grsh takes the `flock` itself so that two `resume`s cannot meet.

`events`: `seq` (key), `kind`, `line`, `text`, `fingerprint`, `cwd`, `status`,
`out`, `started`, `ended`, `defer_reg`. When a resume goes live at P, rows from
P on move to `superseded` with their attempt number. Nothing is deleted.

**Sync policy: every second.** Measured on this machine (median):

| | per row |
|---|---|
| insert, fsync always (bytdb's default) | 3.9 ms |
| insert, fsync left to the OS | 0.009 ms |
| start `/usr/bin/true` and wait | 1.05 ms |

At two rows per command, always syncing would cost about 8 ms for a 1 ms
command. It buys nothing against a crash of grsh: after `kill -9` all 50 of 50
unsynced rows were still there, because each insert reaches the kernel. It
matters only when the power fails, and `SyncEverySecond` limits that loss to
about a second. If the machine has restarted since a run ended without a
finish, resume says the last second may be missing and lists the last commands
it knows of.

Measured for N-098, one policy at a time and at a script's pace (median, p99):

| | insert | update |
|---|---|---|
| fsync always | 3.05 ms, 4.1 ms | 3.79 ms, 4.0 ms |
| every second | 0.029 ms, 0.071 ms | 0.041 ms, 0.086 ms |
| never | 0.027 ms, 0.066 ms | 0.039 ms, 0.079 ms |

So every second costs what never does, and it stays. A whole command comes to
about 0.14 ms (1000 × `command true`: 1.26 s, and 1.40 s with a journal), and a
run to about 12 ms for making and closing the database.

**Secrets.** Command words and captures can hold them. Hence: only with
`--journal`, directories 0700 and files 0600, `grsh runs rm`, and a finished
run is deleted once 20 newer ones exist. An unfinished run is never deleted
automatically, since it may have cleanups pending.

## `xtrace` and `--plan`

**`xtrace(true)`, `grsh -x`** (closes N-032): each pipeline on stderr after
expansion, before it runs, quoted so it can be pasted back:
`+ tar czf app.tgz -C '/tmp/my dir' app`.

**`grsh --plan script`** runs the Go, prints statement commands and "act"
calls instead of doing them, and treats every skipped command as a success.
Captures are the difficulty: the script needs their values, but
`$(docker run -d ...)` is an effect. A capture runs only if you allow it, once
per command name, or with `--plan-run=git,date`. After the first skipped
command the world is no longer the one the script expects, so captures from
there on are marked `(may differ)`. A plan is a good preview, not a promise,
and the documentation must say that.

*As built (N-101, `internal/journal/plan.go`):*

- **It goes by the effect classes** of the journal. What a resume must not do
  twice is what a plan must not do once. Builtins such as `echo` and `test` run,
  unless they are redirected to a file.
- **A capture that does not run gives its own text**, `$(mktemp -d)`, where the
  first idea was nothing at all. `rm -rf '$(mktemp -d)/x'` can be read, and
  `rm -rf /x` would be a lie. Without a terminal that is what every capture gives
  that `--plan-run` does not name, so a plan needs no flags to be of use.
- **`cd` into a directory that a skipped command makes** goes to an empty stand-in
  (`State.Dir`). `git clone url app` and then `cd app` is too common to end a plan.
  No capture runs in there.
- **A line that does the same thing 1000 times ends the plan.** Scripts poll, and
  what they wait for was never started.
- **`exec` ends it**, and the deferred calls are not shown, as they would not run.
- It works for `-c` and piped scripts as well, and not together with `--journal`.

## Limits

- **"Done" means the command finished, not that its effect is still there.** A
  reboot can empty `/tmp`; somebody can delete a tag.
- **Scripts only.** Not the prompt, `-c`, piped scripts or embedded sessions
  in the first version.
- **Nothing is retried halfway.** An interrupted `rsync` starts over.
- **Piped input is gone.** `cat list | grsh --journal s.grsh` resumes with
  whatever stdin it is given then. grsh says so when such a run fails.
- **Code that can differ between runs**: ranging over a map with pointer or
  channel keys, or printing a pointer's address. The fingerprint check
  notices if it reaches a command.
- **`exec cmd`** ends the journal: grsh is no longer there to see the result.
- **Without `errexit(true)` a failed command does not stop a script**, so
  there is nothing to resume. At the end, a journaled run lists the commands
  that failed and were passed over, with the `--from` line for each.

## Phases

Each phase is an item in `ai_docs/todo/next-list.md`, which has its status.

| Phase | Item | Needs |
|---|---|---|
| — `exit` inside `{f()}` | N-097 | |
| 0. The hook and `xtrace` | N-032 | |
| 1. Recording | N-098 | N-032 |
| 2a. Resume where the point is certain | N-099 | N-097, N-098 |
| 2b. Resume where it has to ask | N-100 | N-099 |
| 3. `--plan` | N-101 | N-098 |
| 4. `bracket` | N-102 (Roadmap) | N-099 |

**0. The hook and `xtrace`.** `Recorder`, `trace.go`, resolve-then-apply in
`runSimple` and `runPipes`.
*Done when* the golden scripts pass unchanged and N-032 closes.

**1. Recording.** `--journal`, storage, effect classes, `grsh runs`,
`runs show`, `runs rm`. A journal can be read but not resumed. Time
`SyncEverySecond` here, before settling on it.
*Done when* all 56 golden scripts give identical output and status with and
without `--journal`, and a test fails if any registry function or builtin has
no effect class.

**2a. Resume where the point is certain.** Replay, fingerprints, holding,
`resume`, `abandon`, `--no-hold`, for the rows of "Where to resume" that ask
nothing: errexit, Go errors, Ctrl+C. The other rows, and a script that no
longer matches, are refused with the reason. Replay and holding ship
together: replay without holding is the bug this document opens with.
*Done when* the crash test passes for a command that fails.

**2b. Resume where it has to ask.** `exit N`, commands in doubt after a crash,
jobs still running at the failure, `--from`, the choices when a script no
longer matches, and the check behind the invariant, which only a point moved
backwards can violate.
*Done when* the crash test passes for both kinds of `kill -9`.

**3. `--plan`.**

**4. `bracket`**, then whatever real use asks for.

### The crash test

The one test that matters most, and it writes its own cases. For each golden
script, and for every event k in it:

```
 plain run                          ──▶ files A, output A, status A
 stop at event k ──▶ resume         ──▶ files B, output B1+B2, status B
 stop at event k ──▶ abandon        ──▶ no held cleanup left
 require  A == B,  and that replay started no process
```

Stopping means three things in turn: the command fails, grsh gets `kill -9`
before the end row, and `kill -9` after it. It runs under both evaluators
(`GRSH_INTERP=walk` and compiled). Scripts whose output is naturally different
each time, such as a printed pid, are listed by name with the reason.

The golden corpus was not written with cleanup in mind, so it needs new scripts
for: a temp directory with a defer, nested functions with defers, a defer that
recovers, one that declines to, a failure inside a defer, a defer in a sourced
file, and a job still running at the failure.

## Decisions

Settled by the user on 2026-12-26, all four as recommended.

1. **Cleanups are held by default.** The alternative was `--hold` as an opt-in,
   which makes a plain `--journal` run unresumable in the common
   temp-directory case.
2. **`--journal` does not switch errexit on.** That would break
   "the same run", and a script whose harmless `grep` fails would start
   stopping. The end-of-run list covers the gap.
3. **The environment is live on resume**, for the expired token. The cost is a question when an old value was in a command's words.
4. **Names.** `resume`, `abandon` and `runs` become subcommands, so a script
   file with one of those names needs `./`, as `init` and `tutor` do today.

## Found on the way

`exit` inside a function called from a command word does not exit:

```go
func f() string {
    exit 7
    return "x"
}
echo a{f()}b                              // grsh: exit 7 (in: {f()})
echo "went on, status was {status()}"     // went on, status was 1
```

`userErr` lets only `ErrInterrupted` through and turns everything else into
status 1, `ExitErr` included. The comment on `recoverable` says an `ExitErr`
"must reach the top with its status", and here it does not. With
`errexit(true)` the script does stop, but with status 1 instead of 7, because
it is the `echo` that is seen to fail.

Fixed on 2026-12-26 (N-097): `userErr` lets an `ExitErr` through as it does
`ErrInterrupted`. The marked cell in the "can it catch a failure" table is a
"no" since then.
