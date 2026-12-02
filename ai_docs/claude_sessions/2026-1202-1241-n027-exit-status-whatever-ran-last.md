# Session: N-027, a Unit's Status Is Whatever Ran Last

Session: 0cc0b2a1-064c-48ff-b8af-c18c71b376c5
Date: 2026-12-02

## Ask

The user pasted N-027, a decision item: a grsh script's exit status
ignored Go code that ran after the last shell command. Options on the
item were "leave it" or "let a `$()` whose error was bound to a variable
not count."

## Findings before deciding

The leak was wider than the item said. Any shell failure followed only
by Go code leaked out, not just a bound-err `$()`. Measured on the
pre-change build:

| script | grsh exited | bash equivalent |
|---|---|---|
| `out, err := $(grep zzz f)` / `if err != nil { fmt.Println(...) }` | 1 | 0 |
| `ls /nonexistent` / `x := 5` / `fmt.Println(x)` | 1 | 0 |
| `out := $(grep zzz f)` / `fmt.Println(out)` | 1 | 0 |
| `ls /nope` / `if !ok() { fmt.Println("handled") }` | 1 | 0 |

The item's proposed fix would have fixed only row 1. It would also have
broken `$?` after a capture: bash's `x=$(false); echo $?` gives 1.

## Decision (the user's)

Four options were offered: "last statement" (recommended), full bash
(`$?` also reset by every Go statement), bound-err `$()` only, and leave
it. **The user picked "last statement":**

- A unit's FINAL status (a script's exit code, the prompt's `[n]`) is
  whatever ran last.
  - A shell command's own status if a command ran last.
  - 0 if Go statements ran after the last command.
  - 1 if the unit ended in a Go error, even after a successful command.
- A statement that ran shell inside it (`x := $(false)`,
  `fmt.Println($(false))`) counts as shell, as in bash's `x=$(false)`.
- `status()`, `ok()` and `$?` INSIDE a unit are unchanged: they still
  read the last shell pipeline. So `grep -q x f; n := 3; if !ok() {...}`
  still sees grep's failure. grsh departs from bash here on purpose
  (bash's `x=1` resets `$?`).

## What changed

### `shellexec.State.GoStmtSeq` (`internal/shellexec/state.go`)

A new counter next to `StatusSeq`. It holds the value `StatusSeq` had
when the interpreter last STARTED a statement. Equal to `StatusSeq` at
the end of a unit means a statement started after the last shell status
write and no shell ran since, so Go had the last word. Its zero value is
safe: it is only consulted after the shell spoke in the unit, when
`StatusSeq >= 1`.

### The stamp (`internal/interp/interp.go`, `evalStmt`)

One line at the top of `evalStmt`:
`in.sh.GoStmtSeq = in.sh.StatusSeq`.

**Why stamp at the start, not the finish.** They give the same answer.
A statement that runs no shell leaves `StatusSeq` where it was, so its
start stamp still matches when it finishes. One that runs shell moves
`StatusSeq` past its own stamp, which is the same as never stamping.

The first version stamped at the finish, from a wrapper around a renamed
`execStmt`. That wrapper cost 93 against Go's inline budget of 80, so it
added a frame to every statement: +3% on `BenchmarkLoop/plain` and +8%
on `nested-if`. Stamping at the start needs no wrapper, and the
benchmarks came back within noise (interleaved old/new binaries, 6 runs
each):

| BenchmarkLoop | old ns/iter | new ns/iter |
|---|---|---|
| plain | 122.3 | 119.4 |
| nested-if | 165.6 | 168.4 |
| range | 130.2 | 129.6 |
| closure-call | 277.0 | 274.4 |
| closure-in-body | 328.8 | 327.8 |

### Two places the stamp is adjusted

- **A `for` loop's post statement** (`evalFor`) runs after the last body
  pass, so `i++` would have erased the status of a command that ended
  the body. The stamp is saved and restored around the post: bash's
  `for ((i=0;i<2;i++)); do false; done` leaves 1, and so does grsh. A
  plain skip would not do, because a post like `x = step(x)` runs a Go
  func whose own statements stamp. This was found by the
  `loop ending in a command` test failing on the first version.
- **Hoisted top-level `f := func(){}`** (`RunUnitSource`) never reaches
  `evalStmt`, so its place in the unit stamps explicitly, as a bash
  function definition sets `$?` to 0.

### The reconciliation (`internal/runner/session.go`, `RunSource`)

The deferred status block now:

1. Interrupted → 130 (unchanged).
2. `ExitErr` → leave it (unchanged; moved ahead of the error check).
3. Any other error → 1. **Changed:** this used to keep the shell's
   status when a command had run earlier in the unit. The error ended
   the unit, so it ran last.
4. Shell spoke in the unit and Go did not run after it → keep the
   shell's status.
5. Otherwise → 0.

The long comment above it carries a table of unit → last-to-run →
status, and says why the old rule ("a mixed unit keeps its last shell
pipeline's status") was right for a one-line prompt but wrong for a
script.

### Docs

- `docs/LANGUAGE.md`:
  - the exit-code table row now says "whatever ran last";
  - a new paragraph and example under the status section explains that
    `status()`/`ok()`/`$?` keep the last command's status while the exit
    code follows bash. The example was run on the built binary.
- `session.go` (public `LastStatus`) and `internal/runner/session.go`
  doc comments describe the new rule.

## Verification

- **Unit tests, `TestGoUnitStatus`** (`internal/runner/status_test.go`).
  - One old case encoded the replaced rule and was re-baselined:
    `s := $(false); fmt.Println(len(s))` was 1 and is now 0.
  - 14 cases added:
    - capture as the last statement, and inside a Go call (both 1);
    - handled capture error, Go after a failed command, `ok()` checked
      after a failure, an `if` whose branch doesn't run, a hoisted func
      definition (all 0);
    - a loop ending in a command (1) or in Go (0);
    - a loop post that calls Go code (1);
    - a zero-pass loop after a failure (0);
    - a Go func whose last statement is a command (1), or that handles
      its command (0);
    - a Go error after a successful command (1).
- **`TestStatusMidUnitIsLastPipeline`** pins the part that must not
  change: `false; n := 1; fmt.Println(ok(), status(), n); echo $?`
  prints `false 1 1` and `1`, and the unit ends 0.
- **CLI, `TestCLI`** (`cmd/grsh/main_test.go`): real script exit codes
  for a handled capture (0), Go after a failed command (0), an
  unhandled capture last (1), and a failed command last (1).
- **The four repro scripts** from the findings table all exit 0 on the
  new binary.
- **Full suite** `go test ./...` passes; `gofmt` and `go vet` are clean.

## Next

Closed: N-027. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
