# grsh

**Commands look like commands. Logic is Go. One prompt for both.**

grsh is a shell for the script that outgrew bash but is still mostly commands.
Pipes, globs and redirection work the way your fingers expect. Loops,
functions, maps and errors are real Go. It is a single program, with nothing
to compile between typing a line and seeing it run.

```go
failed := lines($(grep ' 500 ' access.log))      // a command's output, in Go
total := len(lines(readFile("access.log")))

if len(failed)*100/total > 5 {
    echo "{len(failed)} of {total} requests failed"  # a Go value, in a command
    printf '%s\n' {failed} | awk '{print $7}' | sort | uniq -c | sort -rn
}
```
```text
17 of 120 requests failed
   4 /static/app.js
   4 /health
   4 /api/orders
   3 /api/users
   2 /
```

There are two crossings, and that script uses both: **`$(...)`** brings a
command's output into Go, and **`{...}`** puts a Go value into a command.

📖 **[Read the book](docs/book/README.md)** ·
🎓 **[Take the tutorial](#learn-grsh)** ·
📚 **[Language reference](docs/LANGUAGE.md)**

> grsh is **alpha** software, and the language may still change.
> [Is it for you?](#is-it-for-you)

## See it at the prompt

![A grsh session. Commands are coloured green when they exist and red when they don't, Go is highlighted as Go, ?photos lays out what a variable holds, a loop spans three lines, and a half-typed strings.ReplaceAll call shows a grey suggestion after the cursor and its signature on the line below.](docs/images/prompt.svg)

## Get started

You need [Go](https://go.dev/dl/) 1.26.1 or newer to install grsh, and not to
run it.

```
go install github.com/rohanthewiz/grsh/cmd/grsh@latest
```

Then start it, and mix the two languages straight away:

```
$ grsh
grsh ~> name := "Ada"
grsh ~> echo hello, {name}
hello, Ada
```

If `grsh` is not found, add `~/go/bin` to your `PATH`. From there,
**`grsh tutor`** teaches you the rest at a real prompt, in a playground it
cleans up afterwards.

## Why not just bash?

For three lines, do use bash. The trouble starts around the thirtieth, where
everything is still text and the traps are quiet ones:

| In bash | In grsh |
|---|---|
| `$((17 / 120 * 100))` is `0` | Numbers are numbers: `{100 * 17 / 120.0}` is `14.16…` |
| `for f in $(ls photos)` cuts `beach day.JPG` in two | A value stays in one piece, with no quotes to remember |
| A counter in `cmd \| while read` is back at 0 after the loop | A loop is a Go loop, and keeps its counts |
| `local v=$(cat missing)` gets past `set -e` | `v := readFile("missing")` stops the script, with file and line |

The book's first chapter, [The script that grew](docs/book/01-the-script-that-grew.md),
walks through all four.

## A taste

### Filenames with spaces are just filenames

```go
for _, f := range glob("photos/*.JPG") {
    name := strings.ToLower(filepath.Base(f))
    mv {f} photos/{strings.ReplaceAll(name, " ", "-")}
}
ls photos
```
```text
beach-day.jpg
dog.jpg
sunset-at-the-pier.jpg
```

Go does the text work, `mv` does the moving, and nothing needs quoting.
→ [From Go to commands](docs/book/08-from-go-to-commands.md)

### Slow things, side by side

```go
hosts := []string{"alpha", "beta", "gamma"}
started := time.Now()

for _, h := range hosts {
    sleep 1 && echo "{h} is up" > {h}.txt &
}
wait

cat {glob("*.txt")}
if time.Since(started) < 3 * time.Second {
    echo "sooner than one after another"
}
```
```text
alpha is up
beta is up
gamma is up
sooner than one after another
```

Put `ssh {h} uptime` where the `sleep` is and you have a fleet check.
→ [Several things at once](docs/book/15-several-things-at-once.md)

### From `grep` to JSON

```go
type Note struct {
    File  string `json:"file"`
    Todos int    `json:"todos"`
}

notes := []Note{}
for _, f := range glob("notes/*.md") {
    todos := lines($(grep TODO {f}))
    notes = append(notes, Note{filepath.Base(f), len(todos)})
}
fmt.Println(json.Marshal(notes))
```
```text
[{"file":"monday.md","todos":0},{"file":"tuesday.md","todos":1},{"file":"wednesday.md","todos":2}]
```

Structs, maps, regular expressions, dates and JSON are all there, with no
imports.
→ [The toolbox](docs/book/12-the-toolbox.md)

### Errors you can take or leave

```go
branch, err := $(git branch --show-current)
if err != nil {
    branch = "none"
}
echo "branch: {branch}"

config := readFile("settings.toml")
echo "never reached"
```
```text
fatal: not a git repository (or any of the parent directories): .git
branch: none
grsh: example.grsh:7:11: open settings.toml: no such file or directory
```

Take the error and it is yours to handle. Leave it, and a failed Go call stops
the script and says where.
→ [When things go wrong](docs/book/09-when-things-go-wrong.md)

### It never half-understands you

```bash
echo "deleting old files"
echo ${TARGET:-/tmp}
```
```text
grsh: example.grsh:2: parameter expansion ${TARGET:-/tmp} is not supported (only ${NAME}); for defaults use iff(env("TARGET") == "", "fallback", env("TARGET"))
```

The whole script is read before any of it runs, so the first `echo` never
happened. When grsh leaves a piece of bash out, it says so and shows you the
way to write it here.
→ [Leaving bash behind](docs/book/13-leaving-bash-behind.md)

<details>
<summary>Run these yourself</summary>

They use the book's practice directory. This makes it, as `~/grsh-book`, with
a grsh script you can read first:

```
curl -fsSO https://raw.githubusercontent.com/rohanthewiz/grsh/main/docs/book/examples/playground.grsh
grsh playground.grsh
cd ~/grsh-book
```

Save a sample there as `example.grsh`, and run `grsh example.grsh`. The
outputs above were recorded on macOS, and on Linux some commands space their
output differently.

</details>

## A prompt you'll want to live in

| | |
|---|---|
| **Colours as you type** | Commands turn green if they exist and red if they don't, before you press Enter |
| **Suggestions** | The rest of a line you've typed before, in grey. → accepts it |
| **Signature hints** | `strings.Split(` shows what it takes and what it returns |
| **Tab completion** | Commands, files, your own variables, and `fmt.Pr⇥` |
| **`?name`** | Look inside any variable, structs and maps included |
| **Blocks** | Automatic indent, and a trail (`… func greet ▸ for`) showing where you are |
| **Job control** | `&`, `jobs`, `wait`, `fg`, `bg`, and Ctrl+Z |
| **`session save todo.grsh`** | What you worked out at the prompt becomes a script |
| **`grsh init`** | Starts your `~/.grshrc` from the aliases, exports and `PATH` in your `.zshrc` |

Make the prompt your own with `GRSH_PROMPT`.
→ [Living at the prompt](docs/book/14-living-at-the-prompt.md)

## Learn grsh

### 📖 The book: *[One Prompt, Two Languages](docs/book/README.md)*

A gentle introduction that starts at `ls` and ends with a complete backup
tool. You need to know a little shell and no Go at all. Start wherever suits
you:

- **Why does this exist?** [The script that grew](docs/book/01-the-script-that-grew.md)
- **I want to type something.** [Getting started](docs/book/03-getting-started.md)
- **I've written bash for years.** [Leaving bash behind](docs/book/13-leaving-bash-behind.md), with a phrasebook
- **Show me a real program.** [A complete program](docs/book/16-a-complete-program.md)
- **Just the syntax.** [The cheat sheet](docs/book/appendix-cheat-sheet.md)

### 🎓 The tutorial: `grsh tutor`

Eight short chapters at a live prompt. It sets you small tasks, checks what you
did, and remembers where you stopped. `grsh-tour` serves the same lessons in a
browser. It runs shell commands as you, so keep it on your own machine.
→ [About the tutorial](docs/TUTORIAL.md)

### 📚 The reference: [LANGUAGE.md](docs/LANGUAGE.md)

Every rule, builtin and package, and every
[deliberate difference from bash](docs/LANGUAGE.md#8-deliberate-differences-from-bash--summary).

## Is it for you?

| Your script is | Use |
|---|---|
| a line or two, or must run anywhere | bash |
| **mostly commands, with some logic between them** | **grsh** |
| mostly logic, with an occasional command | Go |

**grsh is alpha software.** The language is still settling and may change
without notice. It is not yet recommended as your login shell or for production
automation. It is Go but not all of Go: there are no goroutines or generics,
and the standard library is a chosen part.
[Where the edges are](docs/book/18-where-the-edges-are.md) is the honest list,
and [the next list](ai_docs/todo/next-list.md) is what is being worked on.

If something breaks, please
[open an issue](https://github.com/rohanthewiz/grsh/issues) with a short
script, what you expected, and what you got.

## Put a shell in your Go program

```go
sess := grsh.NewSession(grsh.Options{Stdout: out, Stderr: out})
err := sess.Eval(`ls | wc -l`)
```

A session keeps its variables between calls, streams its output, and can be
interrupted. → [Embedding grsh](docs/EMBEDDING.md)

## How it works

Each line is either shell or Go, decided by a
[short list of fixed rules](docs/LANGUAGE.md#1-line-classification) and never
by guessing. Anything that isn't plainly Go is a command, so `git status` and
`awk '{print $1}'` need no wrapping. `grsh --explain script.grsh` shows the
decision for every line.

```
.grsh source
  → classify    per logical line: SHELL or GO (scope-tracking)
  → shellparse  shell fragments → AST side table
  → transform   line-preserving rewrite → one valid Go file (//line mapped)
  → go/parser   → interp (AST compiled to closures; tree-walker for the rest)
                → shellexec (os/exec)
```

→ [How grsh works](docs/book/17-how-grsh-works.md), including how fast it is

## Development

```
git clone https://github.com/rohanthewiz/grsh
cd grsh
go build -o bin/grsh ./cmd/grsh
go build -o bin/grsh-tour ./cmd/grsh-tour   # the browser tutorial
go test ./...
```

`go test ./...` caches per package, and the pty and tour tests build or
serve things the change may be in — use `-count=1` when a change to
`internal/tutor` or `internal/tour` needs to reach them.
`GRSH_INTERP=walk go test ./...` runs the same tests on the tree walker. It never
answers with what is cached of the usual run, and going from one to the other
runs many of the tests again.

On macOS the tests also replay [the book](docs/book/README.md) and this page:
every recorded output is compared with what grsh prints now
(`go test ./internal/repl -run TestBook`). The header of
`internal/repl/book_test.go` says how a block's fence decides what is run.

grsh was inspired by [goshell](https://github.com/ahmedakef/goshell).

## License

[MIT](LICENSE). The line editor in `internal/readline` is a copy of
[reeflective/readline](https://github.com/reeflective/readline), under
[Apache 2.0](internal/readline/LICENSE).
