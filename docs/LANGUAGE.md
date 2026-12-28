# The grsh Language

grsh scripts (`.grsh` files) interleave two worlds in one file:

- **Shell lines** — run as processes, exactly as you'd type them in bash.
- **Go lines** — a practical subset of Go for all logic.

Every line is classified as one or the other by deterministic rules
(below). Run any script with `--explain` to see each line's decision and
the rule that made it.

```
#!/usr/bin/env grsh

# commands work like bash
ls -la ~/projs
cat access.log | grep 500 > errs.txt

# logic is Go
for _, f := range glob("*.go") {
    out := $(wc -l {f})
    if len(fields(out)) > 0 {
        fmt.Println(f, fields(out)[0], "lines")
    }
}
```

---

## 1. Line classification

Rules are applied top-to-bottom per logical line; the first match wins.

| # | Rule | Result | Examples |
|---|------|--------|----------|
| 1 | Blank, or starts with `#` or `//` | comment (skipped) | `# note`, `// note` |
| 2 | First word is `sh` | **shell** (prefix stripped) | `sh time ls` |
| 3 | First char is `(` | **Go** (bare expression) | `(x + 1)` |
| 4 | First char is `{` or `}` | **Go** | `}`, `} else {` |
| 5 | First word is a Go keyword¹ | **Go** | `for`, `if x > 1 {`, `var n int`, `return` |
| 6 | Contains `:=` outside quotes/parens | **Go** | `x := 5`, `out := $(date)` |
| 7 | First word is a **declared** identifier followed by `=` `,` `(` `[` `++` `--` `+=` `-=` `*=` `/=` `%=` or a selector-shaped `.`² | **Go** | `x = 1`, `x++`, `myfn(3)`, `r.Stars = 9` |
| 7b | Rule 7 behind one or more `*`: a **dereference** of a declared identifier | **Go** | `*p = 5`, `*p++`, `**pp = 1` |
| 8 | First word is a registered package immediately followed by `.` | **Go** | `fmt.Println("hi")` |
| 9 | Everything else | **shell** | `git status`, `dd if=/dev/zero`, `time ls` |

¹ The keyword set is `if for func var const type return switch select
defer break continue fallthrough case default else struct interface map
chan range`. **`go` is deliberately excluded** — `go build ./...` is a
command. Goroutines are planned for v2 with a narrower rule.

² "Selector-shaped" means `.` followed by a letter or `_`. So `x.field`
is Go, but `cd ..`, `cd ./dir`, and `cd .` stay shell even though `cd` is
a declared builtin.

### Escape hatches

| You want | Write |
|----------|-------|
| Force a line to be shell (e.g. a var shadows a command name) | `sh time ls` |
| Run the real `sh` binary | `command sh -c '...'` or `/bin/sh -c '...'` |
| Evaluate a bare Go expression | wrap it: `(x + 1)` |
| A literal `{` in a command | `\{`, or put it in single quotes |

### Declared identifiers

The classifier tracks declarations as it reads: `x := ...`, `var`/`const`/
`type` names, `func` names and parameters, and range variables. All
top-level `func`/`var`/`const`/`type` names are pre-collected, so forward
references classify correctly. The interpreter's builtins (`glob`,
`status`, `errexit`, ...) are pre-declared.

### Logical lines and continuations

**Shell lines** continue onto the next physical line after a trailing
`\`, `|`, `&&`, or `||`:

```
cat report.txt |
  grep -v noise |
  sort
```

**Go lines** follow Go's own semicolon-insertion rule: a line continues
when it can't end where it is — after a trailing operator or comma, or
with unbalanced `(`/`[`:

```
total := base +
    bonus
fmt.Println(total,
    "points")
```

A trailing `{` behaves two ways, matching Go intuition:

- After a control header or closure header (`for ... {`, `if ... {`,
  `func(...) {`) it **opens a block** — the lines inside are classified
  individually, so shell commands work inside loops.
- After anything else (`m := map[string]int{`, `type T struct {`) it's a
  **multi-line literal/declaration** — lines join until braces balance,
  and nothing inside is treated as shell.

---

## 2. Shell features

### Words and quoting

| Form | Behavior |
|------|----------|
| `'single'` | Literal. No expansion of any kind (`awk '{print $1}'` works unmodified). |
| `"double"` | `$VAR`, `${VAR}`, `$(cmd)`, and `{expr}` expand; glob and tilde do not. |
| `\x` | Escapes any single character (`\*`, `\{`, `\ `). |
| `~`, `~/path` | Home directory (word start, unquoted only). |
| `*` `?` `[...]` | Glob per word. **An unmatched pattern passes through literally** (like bash without nullglob). Quoted glob characters never match. |
| `**` | A whole path segment `**` matches any number of directories, as with bash's globstar: `ls **/*.go`, `a/**/x`, `a/**` (everything under `a`). Hidden names are skipped; symlinked directories are not descended. |
| `a{b,c}d`, `{1..5}`, `{a..e}` | Brace expansion, before any other expansion, as in bash. A `{...}` is a list only when it has a comma at its top level (outside parentheses, brackets, nested braces and quotes) and no blank — the one thing a Go expression never has — or is a range; everything else is `{expr}`. Not inside double quotes. |

### Expansions

| Form | Behavior |
|------|----------|
| `$VAR`, `${VAR}` | Environment variable. **Never field-split** (zsh-like): a path with spaces stays one argument. Empty/unset expansions drop the word unless quoted. |
| `$0` | Script name. |
| `$1`..`$9`, `$#` | Script arguments and count. |
| `$@` | All script arguments, **always one field per argument** (bash `"$@"` semantics, quoted or not). |
| `$(cmd)` in a shell word | Command substitution. Unquoted: trimmed output **is** field-split (`kill $(pgrep myapp)` works). Quoted: one word, whitespace preserved. |
| `{expr}` | Go interpolation — see §4. |

Notes:

- `${VAR}` accepts only a plain name (or `@`, `#`, digits). Parameter
  expansion operators — `${VAR:-default}`, `${VAR%.txt}`, `${#VAR}` —
  are **rejected at parse time** with a hint (bash would compute them;
  silently expanding empty would be worse). For defaults use
  `iff(env("VAR") == "", "fallback", env("VAR"))`.
- `$10` parses as `$1` followed by `0`, exactly as in bash; use `args()`
  on the Go side for arbitrary indexing.

### Per-command environment

`FOO=bar cmd args...` runs `cmd` with `FOO` set in its environment only
(`GOOS=linux go build` works). Multiple prefix assignments stack. A
**bare** `FOO=bar` is an error, with a hint: grsh has one variable
model — Go (`FOO := "bar"`) — plus the environment (`export FOO=bar`);
a third, shell-local namespace would blur it. Prefix assignments before
a shell builtin are accepted but have no effect. If `FOO` is a declared
Go identifier, `FOO=bar cmd` classifies as Go (rule 6a) — rename the
variable or use `env` explicitly.

### Operators and redirection

Pipes `|`, sequencing `;`, short-circuit `&&` / `||`, background `&`, and:

| Redirection | Meaning |
|------------|---------|
| `> f`, `>> f` | stdout truncate / append |
| `< f` | stdin from file |
| `2> f`, `2>> f` | stderr truncate / append |
| `2>&1`, `1>&2` | duplicate one fd onto another |
| `&> f`, `&>> f` | stdout **and** stderr |
| `<<EOF`, `<<-EOF`, `<<'EOF'` | heredoc — see below |

Only fds 0–2 are supported. A `#` at the start of a word begins a
comment; mid-word `#` is literal (`file#1` is one word).

### Heredocs

```
cat <<EOF > cfg.json
{"user": "$USER", "host": "$(hostname)"}
EOF
```

The body is the following lines up to a line that is exactly the
delimiter. Inside it, `$VAR`, `${VAR}` and `$(...)` expand (`\$` and
`\\` escape); **`{expr}` Go interpolation is deliberately NOT live in
heredoc bodies**, so JSON braces pass through untouched — interpolate
via `$(...)` or a variable if you need a computed value. Quote the
delimiter (`<<'EOF'`) for a fully literal body. `<<-EOF` strips leading
tabs from body and delimiter lines. Heredocs feed pipelines
(`cat <<EOF | jq .`), combine with other redirects, and work on
background jobs (the body expands eagerly at launch, like every other
redirect). Two on one line read their bodies in operator order; the
last one owns stdin. Heredocs inside `$(...)` command substitution are
not supported.

In the REPL, an open heredoc keeps the continuation prompt until you
type the delimiter line.

### Builtins

| Builtin | Notes |
|---------|-------|
| `cd [dir]`, `cd -` | Changes the real working directory; sets `PWD`/`OLDPWD`. No arg → home. |
| `export K=V ...` | Sets environment variables (always exported — grsh uses the real process environment). |
| `unset K ...` | Removes variables. |
| `exit [n]` | Ends the script with status n. Works from sourced files too, and from a function called in a command word (`echo {f()}`). |
| `alias k='v'`, `alias`, `unalias k` | Command-position substitution. v1 limitation: alias values are split on whitespace (no nested quoting). |
| `source f.grsh`, `. f.grsh` | Runs another script **in the current session** — its variables, functions, aliases, and exports persist. It reads and writes the streams of the command: `source f.grsh > out` and `x := $(source f.grsh)` get everything it prints, Go's output included. The lines after it can use its names as if they had been written there, when the path is plain from the line (text, `~`, a `$VAR` that is already set). After `source {dir}/lib.grsh` they are not known until it has run: `x := f()` and `echo {f()}` work, but `f()` on a line of its own is taken for a command. Files that source each other without end are an error. |
| `command cmd ...` | Bypasses aliases and builtins. |
| `command -v name ...` | Prints what `name` would run: a program's path, an alias's definition, or just the name of a builtin or Go function. Prints nothing for a name that is none of these, with status 1, so `command -v fzf >/dev/null && ...` tests for a program. `command -V` is `type`. |
| `jobs` | Lists background jobs; finished jobs are reported once and removed. |
| `wait [%N ...]` | No args: collect every job (status 0). With specs: block on those jobs; the status is the last job's. Collected jobs leave the table. |
| `fg [%N]` | Brings a job to the foreground (newest by default): a stopped job gets the terminal back, SIGCONT, and a suspendable wait; a running `&` job is simply waited for (its stdin is `/dev/null`). Echoes the command line, takes the job's status. |
| `bg [%N]` | Resumes a stopped job in the background; it is announced at the prompt when it finishes. |
| `kill [-SIG] %N ...` | Signals the job's whole process group (default TERM; names like `-KILL`/`-9` accepted). `kill` with plain pids stays the external command. |
| `pushd [dir \| +N]`, `popd`, `dirs [-v\|-c]` | The directory stack. Bare `pushd` swaps the top two; `+N` rotates entry N to the top. Each prints the stack, current directory first. |
| `type name` | Says what `name` runs as: an alias, a builtin, a Go function, or its path on `$PATH`. Status 1 if none. `type` followed by exactly one word is the builtin, and so is that word followed by a pipe, redirect, `&&`, `;` or `&` (`type ls \| cat`); `type A B` is a Go type declaration (use `command type a b` to ask about several names). |
| `history [n]` | The session's input units, numbered (the last `n`). Empty in a script. |
| `exec cmd ...` | Replaces grsh with `cmd` (same pid). Refused in an embedded session, and without a command (`exec >log` is not supported). |
| `echo`, `true`, `false`, `pwd`, `:` | Run inside the shell — no fork — as a simple command, in a pipeline and in a background job alike. `echo` takes `-n`, `-e`, `-E` as bash's does, everywhere. `command echo` runs the platform's program. |
| `printf format [args]` | bash's printf, inside the shell like `echo`: `%s %c %b %q %d %i %o %u %x %X %e %E %f %F %g %G %%`, flags `-+ 0#`, width and precision (`*` takes an argument), `\`-escapes in the format, and the format reused for extra arguments. Numbers read as bash reads them (`0x1f`, `010`, `"'A"` is 65); a bad one prints 0, says so, and makes the status 1. Width and precision count bytes, as bash's do. Not supported: `-v var` (use `x := fmt.Sprintf(...)`), `%(fmt)T`, `%a`. |
| `read` | **Not a grsh command.** Reading a line is Go: `line, err := readLine("prompt: ")` (§5), and a command's output is `x := $(cmd)`. `read` is refused with those spellings, status 127, in every position (alone, `cmd \| read x`, `&`), even where a `read` program is on `$PATH`: macOS's `/usr/bin/read` reads the line into a child shell and drops it. `command read` still runs the program. |
| `test expr`, `[ expr ]` | bash's test, inside the shell: the file tests (`-e -f -d -s -r -w -x -L -h -p -S -b -c -u -g -k -O -G -N`, `-nt -ot -ef`), `-t fd`, strings (`-z -n = == != < >`), integers (`-eq -ne -lt -le -gt -ge`), `!`, `-a`, `-o` and `( )` (quoted, as in bash). Status 2 and bash's message for a malformed expression. `-v`, `-R` and `-o option` are refused: variables are Go, and so are the options. Go's `if` does the same job in Go code: `if exists("f") { ... }`. |

#### Builtins in a pipeline

A builtin that only reports — `echo`, `printf`, `test`, `[`, `true`,
`false`, `pwd`, `:`, `jobs`, `history`, `type`, `alias` (listing or
asking, not defining), `dirs` (not `-c`) — can be a pipeline stage or
run in the background:

```
history | grep git
alias | grep ll
jobs | wc -l
echo -e 'a\tb' | cat
printf '%s\n' c a b | sort
```

It runs inside the shell when the pipeline is set up (the moment bash
would fork its subshell), and what it printed is fed to the next stage.
So it starts no process: `echo x | true` forks nothing, and a pipeline's
process group, its Ctrl+Z, `kill %N` and `$!` are its external stages'
(`$!` for `echo x | cat &` is `cat`'s pid). Such a builtin reads no
input: the stage before it writes into a closed pipe and stops, as in
bash (`yes | true` ends). And it is a copy's report, as in bash:
`jobs | wc -l` does not count as the shell having told you about a
finished job, so the prompt still announces it.

Builtins that **change** the shell — `cd`, `export`, `unset`, `exit`,
`source`, `alias k=v`, `unalias`, `pushd`, `popd`, `dirs -c`, `wait`,
`fg`, `bg`, `exec` — are refused in a pipeline and in the background:
there they would change a copy of the shell and nothing else (bash's
result), and grsh says so instead.

### Background jobs (`&`)

A trailing `&` runs the whole and-or chain as a job: `make -j8 &`,
`build && notify done &`. `&` also separates, so `sleep 9 & echo hi`
prints immediately. Job specs are `%N`, `%%`, or `%+` (newest).

```
grsh ~/proj> make -j8 > build.log 2>&1 &
grsh ~/proj> jobs
[1]  Running    make -j8 > build.log 2>&1 &
grsh ~/proj> wait %1        # block; status() reports make's exit
```

Deliberate v1 semantics (each differs from bash — see §8):

- **Expansion is eager.** `$VAR`, `{expr}`, aliases, and redirect targets
  are expanded when the job *launches*, not lazily in a subshell. The
  async part never touches interpreter state.
- **Only reporting builtins can be backgrounded** (`history > h.txt &`
  works; `cd /tmp &` is an error) — a job is a copy of the shell, so a
  builtin that changes the shell would change nothing. A reporting
  builtin runs at launch, with the rest of the expansion, and its output
  is written when the chain reaches it (`false && type x | cat &` prints
  nothing).
- Jobs run in their **own process group**: Ctrl+C at the prompt never
  kills them. Stdin is `/dev/null`, so a background job cannot steal
  interactive input.
- Job stdout/stderr go to the terminal (or wherever redirected). Inside
  a `$(...)` capture, background output is **discarded** — redirect to a
  file to keep it.
- A job is listed as it was written, but after expansion: `cp {f} /tmp &` is
  `cp 'a b.txt' /tmp &`. A heredoc's text is left out.
- The interactive prompt announces finished jobs (`[1]  Done    cmd &`);
  scripts exit without waiting for jobs to finish (use `wait`). A job on the
  last line still runs. In `a && b &`, though, `b` is started by grsh when `a`
  is done, and is lost if the script has ended by then. grsh says so on stderr
  as it leaves, and the exit status stays what it was:

  ```
  grsh: not started, as sleep 60 is still running: && ./deploy &
  ```

  With `||` in front, it is only missed if what is running fails. To have it
  run, end the script with `wait`, or write `command sh -c 'a && b' &`. A signal
  that ends grsh leaves it no time for the message. A run recorded with
  `--journal` knows what was not started, and `grsh resume` can start it.
- `$!` is the pid of the last job started with `&`; `wait %N` + `status()`
  collects one.

### Suspending with Ctrl+Z (interactive only)

At the REPL, foreground commands run in their own process group with the
terminal, so **Ctrl+Z suspends them** into the job table:

```
grsh ~/proj> make -j8
^Z
[1]  Stopped    make -j8
grsh ~/proj [146]> bg %1     # resume in the background…
grsh ~/proj> fg %1           # …or bring it back (Ctrl+Z again works)
```

- `$?` after a suspension is 128+SIGTSTP (like bash).
- `kill %N` on a stopped job also sends SIGCONT so the outcome is
  collected — a terminating signal never sits pending on a frozen job.
- **`wait` skips stopped jobs** with a warning instead of blocking:
  nothing could ever resume them while the shell is stuck waiting. `fg`
  or `bg` the job first. (Deviation from bash, which blocks.)
- Only external commands suspend; builtins and Go code run inside the
  shell itself (bash builtins are not suspendable either). A builtin
  stage (`history | less`) has finished before the pipeline starts, so
  Ctrl+Z suspends the pipeline's processes, which is all there is. Script mode
  has no job control: Ctrl+Z suspends the whole script, as with bash.

### Failure behavior

A failing command prints its own stderr and sets the status; the script
**continues** (like bash without `set -e`):

- command not found → status 127
- permission denied → status 126
- nonzero exit → that status

`errexit(true)` enables `set -e` behavior: any failing statement-position
command silently ends the script with that command's status. As in bash,
a command that `&&` or `||` follows is exempt, because the script is
already looking at its status. Only the last command of such a chain can
end the script:

| Under `errexit(true)` | |
|---|---|
| `grep -q x f && echo found` | goes on when `grep` fails |
| `true && false` | ends the script: the last command failed |
| `make \|\| echo "no build"` | goes on |
| `false; echo x` | ends at `false`; `;` separates statements |

The exemption covers everything the command runs, so a failure inside
`lib.grsh` does not end the script at `source lib.grsh || echo "no lib"`
(bash 5 agrees; the 3.2 that macOS ships does not). A command that fails
in a capture does not end the script either: `out, err := $(cmd)` hands
you the failure instead. The same goes for `sh("cmd")`, and for a file
sourced in either one.

Read the last status from Go with `status()` (int) or `ok()` (bool). In a
shell word, `$?` expands to the same number, `$$` to the shell's pid and
`$!` to the pid of the most recent background job — they used to print
literally, which answered `echo $?` with `$?`.

`status()`, `ok()` and `$?` always read the last **shell command's**
status, even after unrelated Go statements, so a check need not sit
right below the command it tests (bash's `x=1` would reset `$?`; grsh's
`x := 1` does not):

```go
grep -q TODO notes.txt
n := 3
if !ok() { fmt.Println("no TODOs", n) }   // still sees grep's status
```

A script's **exit code**, and the prompt's `[n]`, follow bash instead:
they come from whatever ran *last*. That is a command's own status, or
0 when Go statements ran after it. So the script above exits 0 once its
`if` has run, whether or not grep matched, and a `$()` failure caught
in `if err != nil { ... }` does not leak out as the exit code.

A pipeline's status is its **last** command's status (bash default).
`pipefail(true)` switches to the rightmost *nonzero* status, like
`set -o pipefail`; it applies to foreground pipelines and is captured at
launch for background jobs. Combine with `errexit(true)` for strict
mode.

Statement-position commands inherit the terminal (stdin/stdout/stderr),
so interactive tools — `less`, `vim`, password prompts — work. Only
captures buffer output.

---

## 3. The Go subset

### Supported

- `var`, `const`, `:=`, `=`, multi-assignment, `+=` and friends, `++`/`--`
- Types: `bool`, `int`, `int64`, `float64`, `string`, `byte`, `rune`,
  `any`, `error`; slices `[]T`; maps `map[K]V`; fixed-size arrays
  `[N]T`; pointers `*T`; struct **types** (declaration, literals, field
  get/set — no embedding yet)
- A declared struct type works **in type position** like any other:
  `[]Item`, `map[string]Item`, `[][]Item`, `var it Item`,
  `make([]Item, 3)` (elements are zero structs, not nils), a
  struct-typed **field** (`type Order struct { Head Item }`, whose zero
  is a real `Item`), and `v.(Item)`. Nested literals elide their type
  the same way Go's do: `[]Item{{"nut", 2}}`, `Order{Head: {"crate", 1}}`.
  A struct works as a **map key** too (`map[Coord]string`): keys compare
  and hash by their FIELDS, `range` yields the struct back, and grsh
  sorts struct keys so ranging is deterministic. The same holds for a
  struct key in a `map[any]V` (`seen[p] = true` twice is one entry); a
  struct with a slice, map or func field fails there with Go's runtime
  message, `hash of unhashable type P`. `m[missing]` on a
  struct-valued map yields the **zero struct**, as in Go.
- **A container knows which struct it holds**, at both leaves. `[]Item`
  and `[]Order` are different types to the interpreter, and so are
  `map[Coord]int` and `map[Point]int`, so `v.([]Item)` and
  `v.(map[Coord]int)` are exact even when the container is EMPTY — and so
  is `v.([]map[Coord]int)`, where the map is nested. Storing the wrong
  struct — by `append`, an index assignment, a literal, or as a map key —
  is an error naming both types rather than a silent success or a lookup
  that quietly misses.
- **Struct equality**: `p == q` compares **field-wise**, as Go does, so
  a copy equals its original and two separately built literals with the
  same fields are equal. It recurses into struct-typed fields, works in
  `switch`, and answers `false` across two different struct types (Go
  rejects that at compile time; grsh has no compile time). A struct with
  a slice, map or func field is refused with the offending field named,
  the way Go refuses it — comparing one is an error, not a `false`.
  The same verdict decides map keys: `map[P]V` is refused for exactly
  the P that `==` refuses.
- **Pointers**: `&x`, `*p`, `*p = v`, `new(T)`, `&T{...}`, `p.Field`
  and `p.Method()` through a pointer, `**pp`, `p == q`, `p == nil`, and
  `*T` in any type position (`var p *Node`, `[]*Item`,
  `map[string]*Item`, a parameter, a field). A pointer aliases what it
  points at, as Go's does — a variable (a local that outlives its
  function included), a slice element, a struct field, an array element.
  A struct may point at itself (`type Node struct { V int; Next *Node }`),
  which is what linked lists and trees need; nested literals elide `&T`
  (`[]*Item{{"nut", 2}}`). A `for i := ...` loop gives each iteration its
  own `i`, so `&i` taken in three iterations is three pointers. That
  holds for a struct clause variable too, and for the address a
  pointer-receiver method takes implicitly: in `for c := (C{}); ...;
  c.N++ { kept = append(kept, c.Keep()) }`, each kept `*C` has its own
  iteration's `N`.
  A pointer keys a map by the location it names, as an address does:
  `seen[&nodes[i]]`, `m[&s.F]` and `m[&arr[1]]` find one entry however
  often the `&` is taken, and so does a struct or array key holding
  pointers (`map[Edge]bool` with `Edge{&ns[0], &ns[1]}`).
  `&m[k]` is refused, as in Go. Printing follows Go's `%v`: `&Item{...}`
  for a pointer to a struct (or array, slice, map), an address for any
  other pointer and for a pointer nested inside a printed value — which
  is what keeps a cycle from printing forever.
- **Fixed-size arrays**: `[N]T`, `[...]T{...}`, keyed elements
  (`[5]int{1, 4: 9}`), element writes at any depth (`grid[1][2] = 5`,
  `s.Cells[4] = 1`, `p[i]` through a pointer to an array). Arrays are
  **values**: assignment, a parameter and a range all copy, `==` compares
  element-wise, and an array of comparable elements is a map key
  (`map[[2]int]bool`). `make` refuses an array type, as Go does.
  Slicing an array **aliases** it, as Go's does: `sort.Ints(a[:])` sorts
  `a`, `copy(buf[:], "abc")` fills `buf`, and a write through the slice
  and a write to the array (`a[i] = v`, `a = [N]T{...}`) see each other,
  at any depth (`grid[1][:]`, `s.Cells[:]`, `p[:]` through a pointer).
- **Struct methods**: top-level `func (p Point) Norm() float64 {...}`
  and `func (p *Point) Scale(f float64) {...}`; the receiver may be
  unnamed, as in Go (`func (Point) Kind() string`), and so may the
  method's own parameters (`func (p Point) At(int) float64`). Go semantics: a value
  receiver sees a copy, a pointer receiver gets the instance's address —
  it can mutate it, replace it whole (`*p = Point{}`), or keep it. A
  pointer method called on a nil `*T` runs with a nil receiver when the
  variable, parameter or field holding the nil declares `*T` (the idiom
  a recursive `Len` on a list relies on).
  Methods hoist like functions (declaration order doesn't matter) and
  work in `{expr}` interpolation. Method *values* (`f := p.Norm`) are
  not supported — call them.
- `if`/`else` (with init), all `for` forms, `range` (slices, strings,
  maps, integers), expression `switch` (with init and `default`),
  `break`/`continue` — plain and **labeled** — `defer` (LIFO, args
  evaluated at defer time), `return`. A label goes on a line of its own
  above a `for`, `range` or `switch`, as gofmt writes it, or on the same
  line (`outer: for _, f := range files {`):

  ```
  outer:
  for _, f := range files {
      for _, line := range lines(readFile(f)) {
          if line == "STOP" {
              break outer
          }
      }
  }
  ```

  A label on any other statement, and a `break`/`continue` naming a
  label that is not on an enclosing statement, are errors.
- Functions: `func name(...)` at top level (hoisted — forward references
  and recursion work), closures via `f := func(...)`, variadic parameters,
  multiple returns, and named results (`func f() (n int, err error)`):
  a bare `return` returns them, and a deferred closure can change them
  after a `return` -- so `defer func() { if e := recover(); e != nil {
  err = ... } }()` works as in Go. A multi-value `f()` as the only
  argument, `g(f())`, passes all of f's results, as in Go
  (`add(two())`, `fmt.Println(two())`), unless f's last result is an
  `error` and g does not declare exactly f's results. Then g gets f's
  value, and a non-nil error aborts, as `x := f()` does (below). That
  keeps the `lines(readFile(p))` and `fmt.Println(json.Parse(...))`
  idioms, where Go would refuse the first and print a trailing `<nil>`
  in the second. A g that declares the error, such as `func must(s
  string, err error) string`, gets it: `must(readFile(p))`.
  Anywhere else one value is wanted (an operand, a condition, a builtin's
  argument), a `(T, error)` call gives T or aborts, and any other
  multi-value call is refused with Go's `multiple-value f() (value of
  type (int, int)) in single-value context`. Builtins (`len`, `min`,
  `println`, ...) never spread. Write `a, b := f()` to get every result
  by name.
- Builtin functions: `len`, `cap`, `append`, `make`, `delete`, `copy`
  (including Go's `copy(bytes, "string")`),
  `min`, `max`, `clear`, `print`/`println` (to stderr, as in Go)
- `panic(v)` and `recover()`, with Go's rules: `recover` returns non-nil
  only when called directly by a deferred function while a panic
  unwinds, and the recovered function returns its results' zero values.
  Interpreter runtime errors (division by zero, an index out of range)
  are recoverable too, and `recover` returns them as an `error` reading
  `runtime error: …`. Ctrl+C and `exit` are not recoverable. A nil
  pointer dereference is a runtime error too, reading Go's own
  `invalid memory address or nil pointer dereference`.
- `iff(cond, a, b)` — the missing ternary. Lazy like a real `?:`: only
  the taken branch evaluates, so `iff(len(xs) > 0, xs[0], "none")` is
  safe on an empty slice. Nest it for chains.
- Conversions: `int(x)`, `float64(x)`, `string(r)` (from rune/byte/[]byte),
  `rune(x)`, `byte(x)`, `int64(x)`, the sized types (`int8(x)` …
  `uint64(x)`, `float32(x)`), and `time.Duration(x)`.
  **`string(65)` of an int is refused** (a classic Go footgun) — use
  `strconv.Itoa`.
- Arithmetic and comparison on **named numeric types** such as
  `time.Duration`: `2 * time.Second`, `time.Second / 100`,
  `time.Since(t) < time.Minute`, `d += 500 * time.Millisecond`. The
  result keeps the named type. grsh has no untyped constants, so it is
  more permissive than Go here: a plain int or float variable may stand
  where Go wants a constant (`time.Second * n`), and `1.5 * time.Second`
  is a second and a half rather than a compile error. Two *different*
  named types still do not mix.
- Type assertions `v.(T)` incl. comma-ok; map comma-ok `v, ok := m[k]`
- Type switches, `switch x := v.(type) { case int: ... case nil: ... }`
  — the way to take apart `json.Parse` output. A clause naming one type
  binds `x` as that type; `any(x)` makes an interface value to switch on.
- `fallthrough` as the last statement of an expression switch's clause,
  into the next clause in source order (as in Go)
- Anonymous struct types, `p := struct{ A int }{1}`, in any type
  position. Identical ones are one type, as in Go; a value prints as the
  literal that builds it, `struct{A int}{A: 1}`.
- Indexing, slicing `s[i:j]` up to the slice's capacity and the full
  form `s[i:j:k]`, string concatenation and comparison
- Methods on **registry values** via reflection (e.g.
  `regexp.MustCompile(p).FindString(s)`, `time.Now().Year()`)

### Not supported yet

Goroutines/channels/`select`, struct embedding, method values, interfaces
beyond `any`/`error`, generics, `goto`, spread calls (`xs...`). An array
of structs cannot be a map key yet (refused, not silently wrong).
Unsupported constructs fail with a positioned error naming the
construct.

All compound assignments work, including the bitwise set
(`&= |= ^= <<= >>= &^=`), as do unary `^x` complement and `&^`.

### Semantics notes

- Values are native Go values; ints are `int`, floats `float64`. Mixed
  int/float arithmetic promotes to `float64`.
- **A map entry's value is not a variable**, as in Go. `m[k].F = v`,
  `m[k].F++`, `m[k][i] = v` on a map of arrays, `&m[k].F` and a pointer
  method on `m[k]` are refused with Go's own messages (`cannot assign to
  struct field m["x"].X in map`). Replace the entry whole (`v := m[k];
  v.F = 1; m[k] = v`) or keep pointers in the map (`map[K]*V`), where
  `m[k].F = v` writes the pointee.
- **A variable holds its declared type.** `var x T = v` converts `v` to
  `T` or refuses it (`var x int = "s"` is an error; `var d
  time.Duration = 5` is `5ns`), and every later assignment is held to
  `T` the same way a struct field is. `x := v` gives `x` the type of `v`
  when the expression is self-typed — a literal, an operator, a
  conversion, a struct literal, a registry function with a concrete
  result — so `x := 1; x = "s"` is refused. A call to a script function,
  an index or a field read leaves the variable dynamically typed, because
  its static type may be an interface. Typed scalar and struct
  parameters convert their arguments, and results convert what is
  returned: `func half() float64 { return 1 }` returns 1.0. The conversion is as loose as a
  container slot's: a float stored into an int truncates, and arithmetic
  on a sized integer wraps on store (`var i8 int8 = 127; i8++` is
  `-128`), though a literal that overflows its declared type is refused.
- **Ranging a map iterates in `fmt`'s order** — the same order
  `fmt.Println(m)` prints, so a range and a print of one map agree, and
  a script sees the same order on every run. That covers ints, floats,
  strings, bools, struct keys (field by field), and a `map[any]V` whose
  keys share one type. Scripts are deterministic by default.

  Three key types are the exception, and cannot be otherwise: a map keyed
  by a **pointer, a channel, or an `unsafe.Pointer`** ranges in Go's own
  randomised order, because `fmt` orders those by a machine address that
  changes between runs. A key mixing two dynamic types — `map[any]V`
  holding both an `int` and a `string` — falls back to the order the keys
  RENDER in, which is deterministic but is not `fmt`'s.
- `type` declarations create dynamic struct types; `fmt.Println(v)`
  prints them as `Name{Field: val, ...}`.
- **An array with no location of its own is sliced from a copy.** A
  slice aliases the array it was taken from when that array lives in a
  variable, a field, an element or a pointer's target. Three forms still
  slice a copy, so a write through the slice does not come back: a
  call's result (`f()[:]`, which Go refuses outright); an operand with a
  call in it, such as `get().Arr[:]`, even where `get` returns a pointer
  and Go would alias; and an array of one pointer-shaped element
  (`[1]*T`, `[1]map[K]V`), which an interface holds in its own word with
  no memory behind it.
- **A container of pointers does not check what they point at.** Every
  pointer shares one storage type, so a `[]*Item` accepts a `*Order`, and
  `v.([]*Item)` cannot tell a `[]*Item` from a `[]*Order`. A declared
  `*Item` variable, parameter or field does check.
- **A pointer method on an element or a field gets the struct in hand.**
  In `xs[i].M()` or `s.F.M()` with a pointer receiver, the receiver
  points at the struct `xs[i]` holds rather than at the slot. Everything
  the method does lands exactly as in Go — field writes, `*p = T{...}`,
  a slice of an array field — but a receiver the method KEEPS does not
  follow a later `xs[i] = T{...}`, and it is not `==` to `&xs[i]` (nor
  the same map key). A method called on a variable gets the variable's
  own pointer, which does follow it.
- **A pointer method called on a temporary runs against the temporary.**
  Go refuses `T{}.PtrMethod()` and `f().PtrMethod()`; grsh has always
  run them, and the receiver is a pointer to that temporary.
- **`== nil` unwraps reference values.** A nil map, slice, func, chan or
  pointer compares equal to `nil` (`var m map[string]int; m == nil` is
  true; `re, err := regexp.Compile("(")` leaves `re == nil` true), and so
  does the zero a missing key hands back for a slice-typed element. An
  empty-but-built `[]int{}` or `map[string]int{}` is NOT nil, as in Go.
  Scalars keep their own zeros: `0 == nil` and `"" == nil` are false.
  One exception, which is Go's own rule: a pointer whose type implements
  `error` stays **non-nil** even when the pointer is nil — that value is
  a live failure to the error-return convention below, and calling it
  nil would let `if err != nil` step past an error the one-value form of
  the same call aborts on.
- Two identical `type` declarations of the same name — the same fields
  with the same types and tags, declared twice, e.g. inside a loop or
  again at the prompt — are **one type**: `p == q`, `p.(P)`, a `[]P` and a
  map keyed by `P` all agree across them. Change anything in the
  declaration and it is a different `P`.
- Top-level `return` ends the script (status 0).
- `import "strings"` lines are accepted and validated but optional — all
  registry packages are pre-loaded.

### Error-return convention

Calls returning `(T, error)` follow Go-with-teeth rules:

```
data := os.ReadFile("cfg.json")     // error non-nil → script aborts (with position)
data, err := os.ReadFile("cfg.json") // you own the error
ls := lines(readFile("cfg.json"))   // as an argument too: aborts on error
os.ReadFile("cfg.json")             // and as a statement
```

The convention holds wherever a `(T, error)` call stands for one value:
an argument, an operand, a condition. A function whose parameters take
the error explicitly, `must(readFile(p))` for `func must(s string, err
error)`, receives it instead (see Functions).

A `return` fits its function's declared results by the same rule. In a
`func(s string) int`, `return strconv.Atoi(s)` gives the number or aborts,
and `return $(cmd)` from a `func() string` gives the output. A function
that declares `(string, error)` passes both on. Values the rule cannot fit
are refused at the return: `too many return values: have (int, string),
want (int)`. So is a value of the wrong type, and anything returned as an
`error` that is not one, such as a capture's output. A function that declares no results may still `return g()`,
and the values go nowhere.

Only a result the function *declares* as `error` is dropped. `x :=
pair()` for `func pair() (int, *P)` is refused as Go refuses it,
`assignment mismatch: 1 variable but pair returns 2 values`, even when
the `*P` is nil. Count mismatches use Go's wording throughout.

A `var` declaration binds as `:=` does: `var n, err =
strconv.Atoi(s)` gives the caller the error, `var x = g()` applies the
convention, and a spec's type converts every name it declares (`var a,
b int64 = two()`). The right side is evaluated whole before any name is
bound, so `var x, y = y, x` reads the outer pair. A name or a value too
many is Go's `missing init expr for c` / `extra init expr 3`.

The exception is `$(...)` capture — see next section.

---

## 4. The bridge between worlds

### `$(cmd)` in Go context — capture

```
out := $(git branch --show-current)     // trimmed stdout; never aborts
out, err := $(git branch --show-current) // err non-nil on nonzero exit
```

- stdout is buffered and trailing newlines trimmed (bash semantics);
  stderr passes through to the terminal.
- Single-value form never aborts — check `status()`/`ok()` if you care.
- Nonzero exit yields a serr-wrapped error with the status and position.
- Everything between the parentheses is shell text, read by the shell's
  rules: `$(curl https://example.com/)` and `$(ls notes/*.md)` hold no Go
  comment, and an unquoted `it\'s` or `\(` is an escape.
- The capture has to close on the line it opens on. One that does not is
  an error on that line, `unclosed $(...) capture (must be on one line)`,
  and the prompt reports it rather than waiting for more.

### `{expr}` in shell context — interpolation

Any Go expression can be spliced into a command word:

```
name := "access.log"
grep 500 {name}                     // one argument, even with spaces
files := []string{"a.txt", "b c.txt"}
wc -l {files}                       // splices: three arguments total
echo "built at {time.Now().Year()}" // other types go through fmt.Sprint
```

- A `string` is **exactly one word** — no word-splitting, ever. Safer
  than bash; no quoting dance needed for paths with spaces.
- A `[]string` splices into one word per element.
- `{}` (empty) is literal, so `find . -exec wc {} \;` works.
- Inert inside single quotes; active in double quotes and bare words.

### Dynamic command lines

When you need to *build* a command string at runtime:

```
err := sh("tar -czf backup.tgz " + dir)       // run it
out, err := capture("git log --oneline -" + n) // capture it
```

(`sh()`/`capture()` strings are parsed as shell but do not support
`{expr}` — you're already in Go; concatenate instead.)

---

## 5. Helper builtins

Pre-declared in every script:

| Function | Description |
|----------|-------------|
| `glob(pat) []string` | Filename expansion (with `**`, as on a command line), empty slice when no match |
| `lines(s) []string` | Split on newlines, trailing newline ignored |
| `fields(s) []string` | Split on any whitespace |
| `trim(s) string` | `strings.TrimSpace` |
| `readFile(p) (string, error)` | Whole file as a string |
| `readLine(prompt...) (string, error)` | One line of the script's stdin, without its `\n` or `\r\n` — grsh's `read`. The prompt goes to stderr, and only when stdin is a terminal (bash's `read -p` rule). It takes exactly one line, so a command after it reads the rest: `first, _ := readLine()` then `cat`. A last line with no newline still comes back; after that the result is `""` and an error, `readLine: end of input`. Ctrl+C while it waits stops the script, even with the error discarded (`line, _ := readLine()`). From a pipe it reads a byte per system call, so for bulk input use `lines(readFile(p))` or `lines($(cmd))`. |
| `writeFile(p, s) error` / `appendFile(p, s) error` | Write/append a string |
| `exists(p) bool` | Path exists |
| `env(k) string` / `setenv(k, v)` | Environment access |
| `cd(dir) error` / `pwd() string` | Directory control from Go |
| `args() []string` | Script arguments |
| `status() int` / `ok() bool` | Last pipeline status |
| `errexit(on bool)` | Toggle abort-on-failure (`set -e`) |
| `pipefail(on bool)` | Pipeline status = rightmost nonzero (`set -o pipefail`) |
| `xtrace(on bool)` | Print each command before it runs (`set -x`); see §7 |
| `sh(cmdline) error` / `capture(cmdline) (string, error)` | Dynamic commands |

## 6. Registry packages

Scripts can call a curated surface of these packages directly:

`fmt`¹ · `strings` · `strconv` · `os`² · `filepath` · `time` · `regexp` ·
`json`³ · `sort` · `math` · `errors` · `serr` · `logger`

¹ `fmt.Println`/`Print`/`Printf` write to the session's stdout, so their
output is capturable and redirectable like any command output.

² `os.ReadFile` returns a `string`; `os.WriteFile`/`MkdirAll` default the
permission bits — script-friendly adaptations.

³ Adapted for scripting: `json.Parse(s) (any, error)` replaces
`Unmarshal`; `json.Marshal`/`MarshalIndent` return `string`. A script
struct is written as in Go: its fields in order, a pointer as what it
points at, and a field with a lower-case name left out. `json:"..."` tags
work as in Go too: the name, `-`, `omitempty`, `omitzero` and `string`.

Unknown symbols fail with a positioned error. The surface is deliberately
curated; ask for what you're missing.

## 7. Running scripts & exit codes

```
grsh script.grsh [args...]      # run a script
grsh -c "ls | wc -l"            # run a one-liner
./script.grsh                   # via shebang: #!/usr/bin/env grsh
grsh                            # interactive REPL (stdin is a terminal)
echo 'ls | wc -l' | grsh        # piped stdin runs as a script
grsh --plan script.grsh         # print what the script would do
grsh -x script.grsh             # print each command before it runs
grsh --journal script.grsh      # record what the script does
grsh runs                       # the recorded runs
grsh resume script.grsh         # go on with a recorded run that failed
grsh abandon script.grsh        # run its deferred calls instead, and close it
```

### Seeing what a script would do

```
$ grsh --plan --plan-run=git release.grsh
  release.grsh:2   git describe --tags   # ran
  release.grsh:3   mktemp -d   # not run, so its output is taken to be '$(mktemp -d)'
last release: v1.3
  release.grsh:8   git archive -o '$(mktemp -d)/app.tar' HEAD
  release.grsh:9   git tag v1.4
  release.grsh:11   writeFile("notes.txt", "fixes")
  release.grsh:12   git push origin v1.4
  release.grsh:5    rm -rf '$(mktemp -d)'
grsh: this is a preview. 6 steps were not done, and taken to succeed.
  To run what the script needs the output of: --plan-run=mktemp
```

`grsh --plan` runs the Go code of a script, and prints what would change
something instead of doing it.

| In the script | In a plan |
|---|---|
| a command, a job with `&`, `exec` | printed, and taken to succeed |
| `writeFile`, `os.Remove` ... | printed, and there is no error |
| `echo`, `test`, `[` ... | run, but printed if they write to a file |
| `cd`, `export`, `alias`, `source` | done. The commands in a sourced file are part of the plan |
| `fmt.Println`, `readFile`, `exists` ... | done |
| `time.Sleep` | goes on at once |
| a command in `$(...)` | run if you allow it |

**`$(...)`.** The script needs the output to go on, but `$(docker run -d app)`
does something. So grsh asks at the terminal, once for each program. Without a
terminal it runs only what `--plan-run=git,date` names. That goes by name: with
`git` in it, `$(git push)` runs too. It is only for commands in `$(...)`, and a
`git push` on its own line is never run. If a command doesn't run, its text
stands in for its output, as in `'$(mktemp -d)'` above.

**A plan is a preview, not a promise.** After the first command that was not
run, the script doesn't find what it would have found.

- A command that runs after that is marked `(may differ)`. So may everything be
  that the script reads by itself: `exists`, `test -f`, `*.txt`.
- Every command is taken to succeed, so the plan shows what happens if nothing
  goes wrong. `grep -q x f && echo found` prints `found`.
- `cd` to a directory that a command would have made works, and `pwd` is right.
  The script finds nothing in there.
- `readFile` of a file that a command would have made fails, and that may be the
  end of the script and the plan.
- A loop that waits for something would never end. The plan stops when a line
  has done the same thing 1000 times.

The exit status is the script's, or 2 if the plan was stopped.

### Watching a script run

`xtrace(true)`, or `grsh -x`, prints every command on stderr just before it
runs, with a `+` in front. `xtrace(false)` stops it.

```
f := "my file"
wc -l {f} | tr -d ' ' > count.txt      # + wc -l 'my file' | tr -d ' ' > count.txt
```

The line shows what is about to run: variables, globs, `$(...)` and `{expr}`
are filled in, and aliases replaced. It is quoted so that it can be pasted at a
prompt and do the same. A whole pipeline is one line, and so is a background
job. A command inside `$(...)` or a function called in a word comes before the
command that needed it, and in `a && b` only what runs is shown. A heredoc is
followed by its body. Go statements are not shown. Take care with a log of it:
a password in a command's words is in the trace too.

### Keeping a record of a run

`grsh --journal script.grsh` runs the script as always, with the same output
and exit status, and writes down what it does: each command with its status
and how long it took, what `$(...)` caught, and what the Go code read from the
world (files, globs, the time). If the script fails, you can go on from there;
see the next section. The one thing that a journal changes is that the `defer`s
of a script that fails wait until then.

| | |
|---|---|
| `grsh runs` | list the runs, newest first |
| `grsh runs show [RUN]` | what a run did; without a name, the newest |
| `grsh runs rm RUN...` | delete runs |

A run can be named by its last four letters. Its state is one of these:

| State | Meaning |
|---|---|
| `ok`, `failed (N)` | it ended, with status 0 or N |
| `error` | a Go error or a panic ended it |
| `interrupted` | Ctrl+C, or `kill` |
| `running` | it is still going on |
| `crashed` | grsh was killed with `kill -9`, or the machine went down. A command marked `no end` was running at the time |
| `exec` | its last command was `exec`, which put another program in grsh's place |
| `unknown` | the disk was full, so the record is not complete |

If commands failed and the script went on without looking at their status, they
are listed on stderr at the end. `ok()`, `status()`, `$?`, `&&` and `||` all
count as looking. The journal does not turn `errexit` on.

Runs are kept in `~/.grsh_runs`, which only you can read, because the words and
output of commands can hold passwords. A run that has ended is deleted once
there are 20 newer ones. One that crashed, or has `defer`s waiting, stays until
you remove it.

- Only script files can be recorded: not the prompt, `-c`, or a script on
  stdin.
- What a command prints on the terminal is not kept, only its status.
- Recording takes about 0.15 ms per command, and memory for each. After some
  200,000 commands and values it stops, says so, and the script goes on. A full
  disk has the same effect.
- A script file named `runs`, `resume` or `abandon` has to be run as `./runs`.

### Going on after a failure

```
$ grsh --journal release.grsh v1.4
grsh: release.grsh:31: git push origin v1.4 failed (status 1)
  12 commands done. 1 cleanup is waiting and has NOT run:
    release.grsh:9   rm -rf {tmp}
  grsh resume release.grsh     continue from line 31
  grsh abandon release.grsh    run the cleanup and close the run
$ grsh resume release.grsh
grsh: 12 commands already done, continuing at line 31
```

Fix what was wrong, in the script or outside it, and `grsh resume` goes on
from the command that failed. What was done is not done again.

To get there it runs the script from the top once more. The Go code runs, and
everything it asked of the world gets the answer it got the first time:

| | When the script gets to it again |
|---|---|
| a command that is done | skipped, with the status and `$(...)` output it had |
| `readFile`, `exists`, `time.Now()`, `*.txt`, `$$` ... | the value it had |
| `writeFile`, `os.Remove` ... | skipped, with the error it returned |
| `fmt.Println`, `print`, `logger`, `time.Sleep` | nothing, as it has been said and slept |
| `cd`, `export`, `alias`, `source` | done again, since this is a new process |
| `env`, `os.Getenv`, `$NAME` | read again: a token that has expired can be replaced |

A script can be edited in between. After the failure anything can change.
Before it, the commands have to stay the same. Comments and other lines do not
matter, nor does what a command's words are made from, as long as they come out
the same. If a command does not match, grsh shows what it was and what it is
now, and you can go on from there, or keep the old result. Nothing has run by
then. If you quit, the recorded run is as it was.

`defer`s wait. If the script made a temp directory with
`defer func() { ... }()` to remove it, what is in it is needed again. So when a
recorded script fails, the deferred calls that would run because of the failure
do not, and grsh lists them. They run when the script is resumed and gets to
its end, or with `grsh abandon`, which runs them and nothing else. Until then
they are in `grsh runs`. A function that had returned has run its own, and one
that calls `recover()` works as always.

With `--no-hold` the deferred calls run at once, also after `grsh resume`. The
run cannot be resumed then. That is for a script that nobody is watching.

Where it goes on:

| The run ended by | It goes on |
|---|---|
| `errexit(true)`, or its last line failed | at the command that failed |
| an error that came from a command, `if err != nil { panic(err) }` | at that command |
| `exit N` | at the last command that failed, or if none did, at the `exit` |
| any other Go error | after the last command |
| Ctrl+C, `kill` | at the command that was cut off |
| a crash, `kill -9` | at the command that was running |

grsh asks if this may do harm: when other commands have run after the one that
failed, since they would run a second time, when a command was running at a
crash and may have done its work, and when a background job was still going at
the end. When nobody is at the terminal, it does nothing and says which flag
would answer the question.

| Flag | |
|---|---|
| `--from LINE` | go on from the command at this line, as `grsh runs show` numbers them. `lib.grsh:12` is a line of a sourced file, `12.3` the third command that ran at line 12, and `end` is after the last command |
| `--in-doubt=rerun` | run a command that has no end again |
| `--in-doubt=done` | take it as done |

Of a job like `a && b &`, only the part that was running is in doubt. "Done"
goes on with what comes after it. If the run is then cut off again, with `b`
running, starting the job again starts `b`, and not `a`.

`--from` also works for a run that got to its end. It is refused for a place
that a `defer` has made impossible: one between making a temp directory and
using it, when the directory is gone. grsh then names the nearest line before
that.

- "Done" means that the command ended. Whether what it did is still there, grsh
  does not look at.
- For `a && b &` with `a` still running at the end, "done" is said of `a`, and
  the resumed run starts `b`. With `a || b &` the job is over then. After
  `kill -9` nobody knows how far a job had got, and all of it is taken as done, or
  started again.
- The command that failed or was cut off runs again from its start.
- What had been read from a pipe on stdin (`cat list | grsh --journal ...`) is
  gone. grsh says so when it matters.
- After `kill -9`, what Go code had printed since the last command may come
  once more. So may an `echo` or a `test`, if it was running at that moment.
- A script that has read `$!` gets the same number again, which may be some
  other process by then.
- `grsh resume` takes the name of a script, for its newest run, or of a run. It
  runs in the directory that the run was started in, with the arguments that it
  had.

### Interactive mode

Running `grsh` with no arguments at a terminal starts the REPL. The same
classifier and interpreter run behind the prompt, and state persists
across inputs: variables, functions, structs, aliases, the working
directory, and exported environment all carry forward, exactly as if the
lines were a script evaluated incrementally.

```
grsh ~/projs> x := 40
grsh ~/projs> if x > 1 {
  ... fmt.Println("x is", x+2)
  ... }
x is 42
grsh ~/projs> echo shell sees {x}
shell sees 40
```

- **Startup file** — `~/.grshrc` (or `$GRSH_RC`) is sourced before the
  first prompt; it runs through the same classifier, so it can mix
  shell (aliases, `export`s) and Go (helper funcs). `-norc` skips it.
  `grsh init` generates a starter `~/.grshrc` from your zsh startup
  files: safe lines (aliases, exports, PATH edits, plain commands)
  come across active, zsh-specific lines are preserved as comments,
  and functions get porting TODOs. A line stays active only if grsh
  accepts it as a command; the TODO above one that it does not accept
  says why, and often how to write it. An existing `~/.grshrc` is never
  overwritten (`~/.grshrc.new` is written instead).
- **Prompt** — `grsh <cwd>> `; after a failing command it shows the
  status: `grsh <cwd> [1]> `. Set `$GRSH_PROMPT` to customize: `%d`
  cwd, `%s` status, `%g` git branch (read from `.git/HEAD`, no fork),
  `%t` time, `%j` job count, `%%` literal, plus `{red}`/`{cyan}`/
  `{bold}`/`{reset}`-style color tags (dropped under `NO_COLOR`,
  `TERM=dumb`, or a non-terminal).
- **Continuation** — the `... ` prompt appears while the input unit is
  incomplete: an open `{` block or composite literal, a Go line ending
  mid-expression, a pending heredoc body, or a shell line ending in
  `\`, `|`, `&&`, `||`. Open Go blocks show a **construct breadcrumb**
  (`… func greet ▸ for`) below the input, and **auto-indent** seeds
  each new line with two real spaces per open block; typing `}` as the
  first character of such a line dedents it one level, gofmt-style.
  Heredoc bodies are never auto-indented — their lines are literal.
- **Syntax highlighting** — live, classifier-aware: Go lines color
  keywords, strings, numbers, and comments; shell lines color the
  command word green if it resolves (builtin, `$PATH`, alias, explicit
  path) and red if it doesn't, plus flags, `$variables`, quoted
  strings, and comments. `{go interpolations}` inside shell lines stay
  plain. `?name` is green if the variable exists and red if it doesn't.
  Disabled under `NO_COLOR`, `TERM=dumb`, or a non-terminal.
- **Line editing** — emacs keys by default, as in bash. `set
  editing-mode vi` in the inputrc file switches to vi keys: each line
  starts in insert mode, and the cursor is a bar there and a block in
  command mode. The file is the first that exists of `$INPUTRC`,
  `~/.inputrc` and `/etc/inputrc`, read when grsh starts. It is the one
  GNU readline programs share, bash among them; settings between
  `$if grsh` and `$endif` are for grsh alone. `Ctrl+X Ctrl+E` opens the
  input in `$VISUAL`, or else `$EDITOR` (emacs mode).
- **Ghost text** — fish-style inline autosuggestion: the most recent
  unit in `~/.grsh_units` that starts with what you've typed is shown
  dimmed after the cursor. `→` or `Ctrl+F` (at the end of the line)
  accepts the whole suggestion; a forward-word key (`Alt+F`, `Alt+→`,
  `Ctrl+→`) accepts the next word. Nothing is inserted unless you
  accept it. Multi-line units are never suggested (ghost text has to
  fit on the current row), and the feature follows the same color gate
  as highlighting — the suggestion is only distinguishable from typed
  input by being dim.
- **Hint line** — the dim line under the input, composed left to
  right from whatever applies:
  - **Signature help** for registry symbols: with the cursor on
    `strings.Split`, or anywhere inside its still-open call, the line
    shows `strings.Split(string, string) []string`. Reflected from the
    registry itself, so every symbol has one and nothing can go stale
    — at the cost of parameter *names*, which reflection cannot
    recover (`strings.Split(s, sep string)` reads back as
    `(string, string)`). Non-function symbols show type and value:
    `math.Pi float64 = 3.141592653589793`.
  - **Alias expansion**: typing a command that is an alias shows
    `ll → ls -la`, and it stays up while the arguments are typed. The
    literal definition is shown, not the recursive resolution the
    executor performs.
  - The **construct breadcrumb** described under Continuation.
  - **Classification**, under `--explain` only, last: how the
    classifier is reading the line the cursor is on, in the same
    Kind/rule terms the batch output uses — `shell · rule=default`,
    `go · rule=declared-ident`. A chunk covering more than one
    physical line also shows its span (`shell 1-2 · rule=default`),
    which is how you see that a backslash continuation or an open
    composite literal is being read as ONE line. Start an interactive
    session with `grsh --explain` to turn it on; the batch output
    still prints after each unit runs.

  Everything on this line is display-only — nothing is inserted into
  the buffer, and Enter runs exactly what you typed.
- **History** — per-line recall in `~/.grsh_history` (arrow keys,
  Ctrl+R); complete input units (a whole `func` block is one unit) are
  additionally persisted to `~/.grsh_units`, which backs
  `session save`.
- **`?name`** — inspects a live Go variable: type plus pretty-printed
  value (slices and maps as aligned tables, structs by field, closures
  with their parameter list).
- **`session save [N] file.grsh`** — writes this session's input units
  (or the last N units) as a runnable script, shebang included.
  Interactive work and scripts are the same language, so the
  round-trip is exact.
- **Completion** — Tab completes command names from `$PATH`, shell
  builtins (from the live builtin table), declared identifiers,
  registry package names **and their members** (`fmt.Pr<TAB>` →
  `fmt.Println`), Go keywords, and file paths (path-shaped words
  always complete as files).
- **Ctrl+C** — at the prompt, discards the current line (and any pending
  continuation). While something runs, it cancels the whole input, not
  just the process in front: a Go loop with no command in it (`for {}`),
  the remaining iterations of a loop whose current command it killed,
  the rest of an `a; b; c` list, a `wait`, a `time.Sleep`. Deferred
  functions still run. The prompt then shows `[130]`. A program that
  handles Ctrl+C itself (an editor, a pager, a REPL) is not affected —
  only a command that *died* of the signal cancels what follows it.
- **Ctrl+D** — on an empty line, exits with the last status.
  Mid-continuation, abandons the open block.
- **`exit [n]`** — exits the shell. `errexit(true)` at the prompt sets
  the status on failures but never exits the interactive shell (bash
  behaves the same interactively).
- Single-line eval errors print without a location; multi-line inputs
  keep their line number, and the offending line is echoed with a caret
  under the column:

  ```
  grsh: line 2: undefined: nope
      y := x + nope
               ^
  ```

  An error inside a function you defined in an earlier input names the
  function instead — its line numbers count that input, not this one:

  ```
  grsh: in boom, line 2 of an earlier input: integer division by zero
  ```

| Exit code | Meaning |
|-----------|---------|
| `n` | The script called `exit n` (or errexit tripped on status n) |
| last status | A script that runs to the end exits with the status of **whatever ran last**, like bash: a shell command's own status (`grsh -c 'false'` exits 1), or 0 when Go statements ran after the last command (a failure the script caught and handled in Go does not leak out). A statement that ran a command inside it (`x := $(false)`) counts as that command |
| 1 | Syntax error (shell or Go) |
| 2 | Runtime error |

Errors print as `script.grsh:12: message`. `--debug` (or `GRSH_DEBUG=1`)
prints the full structured error chain, including the script-level
function call trail. `--explain` prints every line's classification; at an interactive
prompt it also puts that verdict in the hint line for the line you are
typing, before you press Enter.

`GRSH_INTERP=walk` runs Go code on grsh's original tree-walking
evaluator instead of the compiled one. They are meant to agree on every
script, output and errors alike. A script that behaves differently under
the two is a grsh bug worth reporting with both outputs.

## 8. Deliberate differences from bash — summary

| bash | grsh | Why |
|------|------|-----|
| `$VAR` word-splits | never splits | eliminates the #1 quoting bug class |
| `"$v"` needed everywhere | quoting rarely needed | strings are values |
| `$?` | `$?` in a shell word; `status()` / `ok()` from Go | one status, two spellings — each leg reads it its own way |
| `set -e` | `errexit(true)` | explicit, greppable |
| `set -o pipefail` | `pipefail(true)` | same |
| `set -x` | `xtrace(true)`, or `grsh -x script.grsh`; a pipeline is one line, with its redirections | the line can be pasted back |
| `` `cmd` `` backticks | rejected with hint (`` \` `` is a literal) | `$(...)` only |
| `$((math))` | rejected with hint: `{1+2}` | a real language is right there |
| `$'a\nb'` | rejected with hint: `{"a\nb"}` | Go string literals have the same escapes |
| `if …; then`, `for … in …; do`, `case … in` | Go's `if`, `for`, `switch`; the parse error names them | one control-flow syntax |
| `local`, `function`, `eval`, `trap`, `set`, `exec` | `command not found` plus the grsh spelling | variables and functions are Go; `defer` is the cleanup |
| `read x`, `cmd \| read x`, `while read l` | `x, err := readLine()`, `x := $(cmd)`, `for _, l := range lines($(cmd))`; `read` is refused with these spellings | variables are Go, and a command cannot set one |
| brace expansion `{a,b}` | supported when the braces hold a top-level comma or a range; otherwise `{...}` is Go | a Go expression never has a top-level comma |
| `FOO=bar` shell variable | rejected with hint | one variable model: Go (`:=`) + environment (`export`) |
| `${VAR:-default}` etc. | rejected with hint | silent empty expansion is the worst outcome; `iff(...)` covers it |
| `cmd &` subshell (lazy expansion, builtins ok) | eager expansion at launch; reporting builtins run then too, shell-changing ones are refused | single-threaded interpreter; no fork |
| a builtin pipeline stage runs in a subshell, concurrently | it runs to completion as the pipeline is set up and its output is fed in; shell-changing builtins are refused there | no fork and no pid, so job control stays the processes' |
| `$!` | `$!` (pid); `wait %N` + `status()` to collect | job specs are the handle; the pid is there for `kill -0 $!` and friends |
| bg job shares tty stdin | stdin is `/dev/null` | jobs can't steal interactive input |
| `a && b &` goes on after the script has ended | `b` does not run, and grsh says so on stderr | there is no subshell to start it |
| `wait` blocks on stopped jobs | warns and skips them | a blocked shell could never resume them |
| heredoc bodies expand `` ` `` and `{`...`}` freely | `$VAR`/`$(...)` only; `{expr}` stays literal | JSON/config bodies survive; quote the delimiter for fully raw |
| heredocs inside `$(...)` | not supported | rarely needed; keeps one-line substitution |
| `<(...)` process substitution | not supported | considered for v2 |
| — | `iff(cond, a, b)` lazy ternary | Go has no `?:`; scripts want one |
