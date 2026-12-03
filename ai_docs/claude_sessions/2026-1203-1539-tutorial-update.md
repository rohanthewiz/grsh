# Session: Bring the `grsh tutor` Chapters Up to Date

Session: a80c6769-2f1a-4dd8-9eab-059f5ead9a4b
Date: 2026-12-03

## Ask

"Pls update the tutorial of grsh." Then: "Add a step for the newer Go
features then commit."

The tutorial is the lesson content in `internal/tutor/content/NN-*.md`,
which `grsh tutor` and `grsh-tour` share. It had not changed since
2026-08-30, apart from the engine work in `a74c8da`. Some 40 feature
commits had landed since then.

## How the stale claims were found

1. Read all eight chapters and `FORMAT.md`.
2. Listed the non-session-doc commits since 2026-08-31, then checked each
   candidate against `docs/LANGUAGE.md` (builtins, background jobs,
   failure behavior, words and quoting).
3. Ran a scratch script through a freshly built `grsh` in a copy of the
   playground's shape, to confirm the behavior each new step would grade
   on:
   - `cp access.log{,.bak}` works;
   - `ls notes/**/*.md | wc -l` counts 3;
   - `echo {24 * 60 * 60}` prints 86400;
   - `$((…))`, backticks and `read` are refused, with messages that name
     the replacement;
   - `$?` and `$!` expand;
   - `jobs | grep` works;
   - `%T` of `&count` is `*int`.

   A parse-time refusal fails the whole script, so the refused forms were
   run one per script.

## What changed

### Claims that had become false

| ch | was | now |
|---|---|---|
| 4 `fail` | "There is no `$?`." | Dropped. `read-status` says `$?` expands to the same number in a shell word, and that `status()`/`ok()`/`$?` read the last *command's* status, so `x := 1` in between does not reset it (N-027). |
| 7 `background` | "builtins cannot be backgrounded" | A builtin that changes the shell (`cd`, `export`) is refused with `&`. One that only reports, like `echo`, runs at launch (N-047). |
| 7 `jobs-list` | — | Says `jobs` only reports, so it works as a pipeline stage (`jobs \| grep sleep`). |
| 7 `kill-job` | "There is no `$!`" | `$!` is the newest job's pid. A job spec reaches the whole process group. |

### New steps

- **ch1 `globstar`** (after `pipe-count`): `ls notes/**/*.md | wc -l`
  must print 3, and the line must use `**`. The sandbox's
  `notes/archive/old.md` is the file a single-level glob would miss.
- **ch1 `brace-backup`** (after `redirect`): `cp access.log{,.bak}`.
  - It is graded by the file it creates (`file access.log.bak
    contains=500`) together with `used-construct \{,`, so typing the
    name twice does not pass.
  - The prose says a `{...}` is a list only when it has a top-level
    comma, and points ahead to chapter 4 for `{expr}`.
- **ch3 `pointer`** (last step, so `count` changing to 10 affects no
  later step):
  - The prose says structs, pointers (`&x`, `*p`, `new(T)`), `[N]T`
    arrays and type switches all work at the prompt, and that a `type`
    declared there persists.
  - The task is `p := &count; *p = 10`, graded on
    `used-construct \*p\s*=`, `var p type=^\*int$` and
    `var count value=^10$`.
  - **Known wrinkle:** a student who types the two statements as
    separate units gets a miss on the first. That is why the prose asks
    for one line joined with `;`. The user was offered a split into two
    steps and did not take it up.
- **ch6 `arith`** (last step):
  - The prose says `$((1+2))` → `{1+2}`, backticks → `$(...)`, and
    `read x` → `readLine("prompt: ")` (N-059).
  - The task is `echo {24 * 60 * 60}`, graded on `output-exact 86400`
    and on a brace holding a `*`.
  - The intro no longer says "Five places". It now says each refusal
    names the grsh spelling.

### Smaller prose changes

- ch5 `glob-helper`: `glob` uses the shell's matcher, `**` included. The
  task asks for files directly inside `notes/` — "so no `**` this time".

### Tests

- `internal/tutor/testdata/chapter01.golden` was regenerated with
  `-update`. The diff is the two new panels and the counters going from
  `/6` to `/8`, nothing else.
- `TestTutorEndToEnd` (`internal/repl/e2e_pty_test.go`) walks chapter 1
  on a real pty, waiting for each step's prose. It had waited for
  `errs.txt` right after the pipe step. It now also sends the globstar
  and brace-backup answers, waiting for "at any depth" and "typing the
  name twice".
- `go vet ./...` and `go test ./...` are clean. `TestContentSolutionsPass`
  replays every solution in order in one session, which covers the new
  steps.

The README's tutor section names only the chapter titles and the
fixtures, so it needed no change.

## Commits

- `a65c4c5` Bring the tutorial up to date with the shell it teaches

## Next

Closed: None. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
