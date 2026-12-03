# Session: N-058, printf, test and [ Inside the Shell

Session: 00b948fa-406d-4bf3-96d0-c9f51c3b7a47
Date: 2026-12-02

## Ask

The user pasted Next-list item N-058, raised in
`2026-1202-1435-n047-builtins-as-pipeline-stages`. N-047 made an entry
in the `inProcess` table (builtins_more.go) run in every position:
simple command, pipeline stage, background job. So `printf` and
`test`/`[` became pure functions to write. The item listed bash's
`printf` conversions (`%s %d %i %x %X %o %c %b %q %%`, width and
precision, the format reused, `\`-escapes) and `test`'s unary file and
string tests, `= != -eq ... -ge`, `!`, `-a`/`-o`, parentheses and
`[`'s closing `]`.

## Checked before writing

- All three already worked by forking `/bin/[`, `/usr/bin/test` and
  `/usr/bin/printf`. So the change saves forks and makes the behaviour
  bash-exact, and adds no new syntax. The classifier sends `[ ...` to
  the shell (no leading identifier, rule 7). A bare `[` word that
  matches no glob passes through literally.
- The only bash on the machine is 3.2. It served as the reference
  wherever it agrees with bash 5. Where they differ, bash 5's source
  was followed: `%c` and `'c` read a whole UTF-8 character, `%q` puts
  a backslash before a leading `~` or one after `:`/`=`, `\u`/`\U`
  escapes exist, and `[ ! ! a ]` is true.
- Probed in bash: what `%d 12abc` prints (0, a warning, status 1,
  printing carries on); that an invalid directive stops output with
  status 1; that `%5%` is invalid; that width and precision count
  bytes (`%3s` of é is one space); that `%05s` pads with zeros; that
  `%c` of an empty argument prints nothing; and that diagnostics come
  before the output under `2>&1`, because stdout is buffered until the
  builtin returns. For test: its messages, statuses and the
  three-argument precedence (`[ ! -a f ]` is "!" AND "f").

## What changed

**`internal/shellexec/printf.go`** (new)

- `builtinPrintf`: bash's option handling. `--` is accepted.
  `-v` is refused, since variables are Go (`x := fmt.Sprintf(...)`).
  A first argument that is any other `-x` is an invalid option with
  status 2, as in bash, so `printf -%s` is refused there too.
- `printfRun`: one invocation. It holds a `bufio.Writer` flushed at
  the end, the arguments, a cursor and the status. The format is run
  again while arguments remain and the last run consumed one.
- `directive`: flags `-+ 0#'`, width and precision (`*` takes an
  argument; a negative width means `-`, a negative precision means
  none), and bash's length modifiers `hjlLtz`. Then the conversions
  `s c b q d i o u x X e E f F g G`. `%(fmt)T`, `%a/%A` and `%Q` get
  named refusals.
- Number arguments go through `parseCInt` (strtoimax base 0) and
  `parseCFloat` (strtold, via ParseFloat with underscores rejected and
  `p0` added to hex). A quoted first character (`'A`) gives the
  character's code. Overflow warns "Result too large" and saturates
  without changing the status. `%u/%o/%x` negate in uint64.
- `emit` does all padding itself. It counts bytes, as C does (Go's
  fmt counts runes). Zeros go after the sign and `0x`. Padding is
  written byte by byte into the buffer, so a huge width never builds a
  string. Integers are formatted by hand, with C's precision and `#`
  rules and no `+` for unsigned. Floats use Go's fmt on the magnitude
  with an explicit precision, since Go's default `%g` precision is not
  C's 6. inf and nan get C's spelling. Precision is capped at 1100,
  past float64's exact digits.
- `printfEscape` is bash's tescape for both dialects: the format's
  `\NNN` and `\0NN`, versus %b's `\0NNN`, `\c` and kept `\' \" \?`.
  It also covers `\x`, `\u` and `\U`, with bash's warnings for missing
  digits.
- `shellQuote` (%q) returns `''`, ANSI-C `$'...'` when anything is
  non-printable, or a backslash before each character in bash's
  `bstab`, plus `#` at the start and `~` at the start or after `:`/`=`.

**`internal/shellexec/testcmd.go`** (new)

- `builtinBracket` requires the closing `]`. `runTest` maps true,
  false and error to 0, 1 and 2.
- `tester` ports test.c. `eval` is posixtest: the 0/1/2/3/4-argument
  cases, then `expr`/`and`/`term`. It also checks for trailing
  arguments ("too many arguments", "syntax error: `-x' unexpected").
  Both sides of `-a`/`-o` are evaluated, as in bash. `-t` in the
  grammar takes its operand only if it is a number.
- Operators: `-e -a -f -d -s -b -c -p -S -g -u -k` by stat, `-h -L` by
  lstat, `-r -w -x` by `Faccessat(AT_EACCESS)` (effective ids, as
  bash's eaccess), and `-O -G -N` through `unix.Stat` (Atim/Mtim exist
  on darwin and linux). `-nt -ot -ef` follow symlinks, and a file that
  exists is newer than one that does not. `<`/`>` compare bytes, and
  integers use bash's legal_number.
- `-t` reads the builtin's own stdio for fds 0-2. So it is false inside
  `$(...)`, as in bash, and false for fd 2 in a pipeline stage, where
  bash would see the terminal (documented).
- `-v`, `-R` and `-o OPT` are refused with status 2 and the reason.
- For `[`, an unclosed `(` reports "found ]". bash keeps the `]` in its
  argument array, and this was the one message the differential run
  showed different.

**`builtins_more.go`**: the table gains `printf`, `test` and `[`.
`stage.go`'s file comment is updated. **`docs/LANGUAGE.md`**: new rows
in the builtins table, and the "Builtins in a pipeline" list and
example now include them.

## Bugs found during the session

- `q` was in the length-modifier set (BSD's quad), which swallowed
  `%q`. bash's LENMODS is `hjlLtz`. The differential run caught it.
- A benchmark script was first written with zsh's `echo`, which turned
  `\n` into a real newline. It was regenerated with `printf`.

## Verification

- A differential run of each line through grsh and `/bin/bash`,
  comparing stdout, stderr and status: 91 printf cases and 100
  test/`[` cases on a fixture tree (fifo, symlink, `/dev/null`, timed
  files). Everything matches except `printf '\u'`, which bash 3.2
  predates.
- Timing: 300 lines of `[ -f x ] && printf "%s\n" x >/dev/null` took
  0.03 s, against 1.29 s with `command [` and `command printf`.
- An end-to-end script covered `$(printf ...)` with `{n}`, `[ -n
  {name} ]`, a `for` over files, `printf ... > f &` then `wait`, and
  `status()` after a false test and after a bad number.
- `go test ./...` passes in all 15 packages, and `go vet` and `gofmt`
  are clean. Existing tests that pipe `printf` now go through the
  builtin.

## Tests

- `printf_test.go`:
  - `TestPrintfConversions` (about 70 bash-checked rows) and
    `TestPrintfQuotesNonPrintable`.
  - `TestPrintfErrors`: output, stderr and status for bad numbers,
    overflow, bad directives, refusals and options.
  - `TestPrintfDiagnosticsPrecedeOutput`.
  - `TestPrintfHugeWidth`.
  - `TestPrintfAndTestRunInProcess`: with `$PATH` empty, chains,
    builtin-to-builtin pipes and redirects still work, and `command
    printf` gives 127.
  - `TestPrintfAsPipelineStage`: also checks that `type` reports each
    name as a builtin.
- `testcmd_test.go`:
  - `TestTestBuiltinGrammar` and `TestTestBuiltinErrors`.
  - `TestTestBuiltinFiles`: every file operator, plus dangling links,
    `-nt/-ot/-ef` and a path with a space.
  - `TestTestBuiltinTerminal`.

## Commits

- `109bae5` printf, test and [ run inside the shell (N-058)

## Next

Closed: N-058. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
