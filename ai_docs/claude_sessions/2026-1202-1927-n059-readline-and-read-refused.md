# Session: N-059, `readLine()` Reads a Line and `read` Is Refused

Session: f5b91902-b314-4064-92c3-362901b39705
Date: 2026-12-02

## Ask

Same session as `2026-1202-1906-next-list-run-n049-n059-need-the-user`
and `2026-1202-1913-n049-split-to-roadmap-and-non-goals`. The earlier
run turned N-059 into a question with three options for where `read x`
should put its line. The user answered "go with (c)":

- no `read` builtin;
- a Go function that reads a line from the shell's stdin;
- `read` refused with a hint naming that function.

## Why `read` had to be refused before `$PATH`

`read` was not a grsh command, so it fell through to `$PATH`. On macOS
that is `/usr/bin/read`, a `/bin/sh` wrapper around sh's builtin. Run
from grsh, it reads the line into a child shell and drops it, with
status 0. A script running `read x; cat` with `first\nsecond` piped in
printed only `second`.

grsh's bash hints (`bashhint.go`) only fire after a lookup fails. Here
the lookup succeeds, so `read` needed a separate step that refuses it
before the lookup.

## What changed

### `readLine(prompt...) (string, error)` (`internal/shellexec/linein.go`)

**`State.ReadLine(stdio, prompt)`**, bound in `internal/builtins` as
`readLine`.

- **The prompt is variadic**, so the common call is `readLine()`.
  Several arguments are joined.
- **Being in the helper map is enough for the classifier.** Every
  helper there is predeclared to the classifier, so `readLine()` alone
  on a line classifies as Go with no change to the classifier.

**It takes one line and nothing more.** A script mixes Go and commands
that share stdin, so a bufio read-ahead would lose input that `cat`
needs:

| stdin | how a line is read |
|---|---|
| regular file | a 512-byte chunk, then `Seek` back over what followed the newline. The offset is shared with children, so `cat` resumes right after the line. |
| pipe, tty, socket | one byte per `read(2)`, after `select(2)` says it is there |
| other `io.Reader` (an embedder's) | one byte per `Read`; gives up after 100 empty reads with `io.ErrNoProgress` |

**Interrupts.**
- The wait is a `select(2)` with a 100 ms timeout, re-checking
  `st.Interrupted()` between rounds. It uses select, not poll, because
  macOS's `poll(2)` does not support devices, and a terminal is the case
  that matters.
- A descriptor at or above `FD_SETSIZE` blocks in `read` instead. Only
  an embedder's own file could get there.
- The request is **left pending**, not taken (compare `State.Sleep`).
  readLine returns two values, so `line, _ := readLine()` would
  otherwise swallow Ctrl+C. Left pending, it is taken at the next
  statement and abandons the unit, and deferred calls still run.

**Prompt and end of input.**
- The prompt goes to stderr, and only when stdin is a terminal. This is
  bash's `read -p` rule: a script fed from a file prints no prompts into
  its output.
- A trailing `\r` is dropped, as `bufio.ScanLines` does.
- End of input follows `bufio.Scanner`. A last line with no newline is
  returned with a nil error. After that, readLine returns `""` and
  `readLine: end of input`, which unwraps to `io.EOF` for embedders.
- A bare `readLine()` at end of input aborts the unit with that
  message, by grsh's rule for an error nobody bound.

### `read` refused (`bashhint.go`, `exec.go`, `jobs.go`, `builtins_more.go`)

- `bashHints["read"]`: `reading a line is Go: line, err :=
  readLine("prompt: "); a command's output is x := $(cmd)`.
- **New `refusedNames`** (`read` only) with `isRefused` and
  `refuseCommand`. The message is `grsh: read: not a grsh command — …`,
  with status 127.
  - 127 matches the other bash habits.
  - "not found" would be untrue on macOS, where the program exists.
- **Checked in every place a command is launched:**
  - `runSimple`, after the in-process builtins;
  - `runPipes`, before any stage starts;
  - `launchJob`, before the job exists. It now records whether
    `command` was stripped (`forced`).
- **`type read`** prints the refusal with status 1, instead of naming
  `/usr/bin/read`.
- **`command read` still runs the program**, since `command` always
  skips grsh's own handling. Its one working use is a pause.

### Docs

- **`docs/LANGUAGE.md`:**
  - a `read` row in the shell Builtins table;
  - a `readLine` row in §5 Helper builtins;
  - a row in §8's bash-differences table: `read x`, `cmd | read x` and
    `while read l` map to `readLine()`, `$(cmd)` and
    `lines($(cmd))`.
- **`README.md`:** `readLine` added to the helper list.
- **`docs/EMBEDDING.md`:** `readLine` reads `Options.Stdin`. An
  `*os.File` is interruptible; any other reader is not, if its `Read`
  blocks.

## Verification

- **`internal/shellexec/linein_test.go`**
  - `TestReadLineTakesOneLineAndNoMore`: a regular file, a pipe and a
    Reader. A 1300-byte line spans the file path's chunks. Afterwards,
    `io.ReadAll` gets exactly the rest.
  - `TestReadLineEndOfInput`: the bufio.Scanner rules, `errors.Is(err,
    io.EOF)`, and the message.
  - `TestReadLineInterruptEndsTheWait`: the wait ends within 2 s with
    `ErrInterrupted`, the request is still pending, and a line written
    afterwards is still there.
  - `TestReadLinePromptOnlyOnATerminal` and
    `TestReadLineGivesUpOnAStuckReader`.
  - `TestReadIsRefusedWithTheGrshSpelling`: alone, in a pipeline, with
    `-p`, and in the background (no job made). It also covers
    `type read`, and `command read` reaching the program, which is
    skipped where `$PATH` has no `read`.
- **`internal/runner/readline_test.go`**
  - `TestReadLineSharesStdinWithCommands`: a session with a real `cat`
    child, stdin a file and a pipe. Output is `first: a <nil>`, then
    `b c`, then the end-of-input error; nothing goes to stderr.
  - `TestBareReadLineIsGo`.
- **`internal/repl/e2e_pty_test.go`: `TestReadLineEndToEnd`**
  - On a pty: the prompt `Who? ` appears, `bob` comes back as the
    value, and Ctrl+C at a waiting readLine gives `[130]`. The rest of
    that one-line unit never prints, and the shell evaluates the next
    line.
  - The editor hands the terminal back in cooked mode, so the typed
    line echoes.
  - New helper `waitPast`. `waitFor` consumes output through each match,
    so checking `p.out` afterwards cannot see what was printed between
    two waits. `TestCtrlCStopsEvaluationEndToEnd`'s `iter 1` check has
    that weakness and was left as it is.
- **Mutation pass, all 13 caught:**
  - the interrupt taken rather than left pending;
  - a pipe read 64 bytes ahead;
  - no seek back;
  - no select wait;
  - the prompt written always;
  - the `\r` kept;
  - the unterminated last line dropped;
  - a stuck reader allowed to spin;
  - the refusal removed from each of simple, pipeline and background;
  - `command read` refused too;
  - `type` not refused.
- **Final run:** `gofmt -l .` empty, `go vet ./...` clean, and
  `go test ./...` green across 14 packages. `go test -race` over
  `shellexec` and `runner` passes, and the readLine tests pass 20
  times in a row.

## Decisions worth a second look

- **The interrupt is left pending.** As a result, a `readLine` that is
  the last statement of a unit, with its error bound, ends the unit with
  the status of whatever ran last, not 130. The runner clears the stale
  request before the next unit.
- **127 for a refused `read`**, matching `local` and the other bash
  habits, rather than 1 or 2.
- **Variadic prompt**, so `readLine()` needs no `""`. It is not a Go
  idiom.
- **Throughput from a pipe:** one byte per syscall, plus a select. Bulk
  input belongs to `lines(readFile(p))` or `lines($(cmd))`, and
  LANGUAGE.md says so.

## Commits

- `cd74acb` readLine() reads a line of stdin; `read` is refused with
  that spelling (N-059)

## Next

Closed: N-059. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
