# 18. Where the edges are

An honest introduction ends with what doesn't work. grsh is young, and you
will be happier with it if you know where it stops. Everything here was true
of version 0.2.0-dev.

## Go that isn't there

| Missing | What to do |
|---|---|
| goroutines, channels, `select` | background jobs with `&` and `wait` (chapter 15) |
| generics | write the function for the type you need |
| interfaces of your own | `any`, `error` and type switches |
| structs embedded in structs | a named field |
| methods as values (`f := x.Get`) | call the method, or wrap it in a function |
| passing a slice with `xs...` | a loop, as below |
| `goto` | nothing; you won't miss it |

The one you are most likely to run into is `append(a, b...)`. To join two
slices, append one item at a time:

```grsh
some := []string{"x"}
more := []string{"y", "z"}
for _, item := range more {
    some = append(some, item)
}
echo {some}
```
```text
x y z
```

The library is a selection too. If you need something from Go that grsh
doesn't offer, there is often a command that does the job.

## Shell that isn't there

- Process substitution, `<(...)`, and here-strings, `<<<`.
- `set -x`, for watching a script run. Meanwhile, `--explain` and an `echo`
  or two will have to do.
- `${VAR:-default}` and its many relatives. This one is deliberate, and Go
  does the work (chapter 13).

## Sharp corners

These work differently from what you might expect. Each has come up before, or
is easy to walk into.

**`$(...)` in Go has to fit on one line,** and anything in it containing `//`
or `/*` has to be in quotes. Chapter 7 has the details.

**Don't return `$(...)` directly.** It carries two values, the output and the
error, so `return $(date)` returns both. Catch it in a variable, and return
that.

**A function can't be part of a pipeline.** `report() | sort` doesn't work.
Collect the lines in a slice and use `printf '%s\n' {rows} | sort`, or put the
function in a script of its own and pipe that.

**`json.Marshal` wants maps, not your own structs.** Given a struct, it writes
out grsh's private notes about it.

**Under `errexit`, `a && b` ends the script when `a` fails.** In bash it
doesn't.

## Using grsh from a Go program

Now and then you will want this the other way round, with a shell inside a Go
program: in an editor, say, or a bot, or a tool that runs other people's
scripts. grsh can be imported like any package.

```go
package main

import (
	"fmt"
	"os"

	"github.com/rohanthewiz/grsh"
)

func main() {
	sess := grsh.NewSession(grsh.Options{Stdout: os.Stdout, Stderr: os.Stderr})

	script := []string{
		`notes := glob("notes/*.md")`,
		`grep -c TODO {notes}`,
	}
	for _, input := range script {
		if err := sess.Eval(input); err != nil {
			fmt.Fprintln(os.Stderr, grsh.UserMessage(err))
			os.Exit(1)
		}
	}
}
```

A session remembers its variables from one `Eval` to the next, just as the
prompt does. Bear in mind that a session shares its current directory and
environment with the program around it. The
[embedding guide](../EMBEDDING.md) covers that, along with stopping a session
that has run away.

## What may come

The project keeps a public list of what it would like to do next. At the time
of writing it includes a way to trace scripts, a larger library with an HTTP
client in it, process substitution and here-strings. The most ambitious idea
is a pipeline in which Go blocks stand between the commands and see each line
as it passes. None of this has a date, and some of it may never happen. The
[list](../../ai_docs/todo/next-list.md) is the place to look.

## Where to go from here

- **Use it.** Pick a script of yours that annoys you, and move it across. You
  will learn more from that than from another book.
- **Take the tutorial.** `grsh tutor` goes over much of this ground with
  exercises that it checks for you.
- **Keep the reference at hand.** [LANGUAGE.md](../LANGUAGE.md) describes the
  whole language precisely, including the corners this book has left out.
- **Learn more Go.** [A Tour of Go](https://go.dev/tour/) takes an afternoon,
  and nearly all of what it teaches in its first half works at grsh's prompt.
- **Report what breaks.** With alpha software that is a real contribution. A
  short script, what you expected, and what you got is all it takes.

The book started with a one-line command that grew until it became a burden.
Scripts will always grow. The hope behind grsh is that the thirtieth line can
be as easy to write, and to read, as the first.

---

Previous: [How grsh works](17-how-grsh-works.md) ·
Next: [The cheat sheet](appendix-cheat-sheet.md)
