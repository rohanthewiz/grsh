# 2. Two languages in one file

The idea behind grsh fits in one sentence:

> Write commands the way a shell writes them, and write logic in Go.

Here is the script from the last chapter, with its percentage, in grsh.

```grsh
errs := len(lines($(grep ' 500 ' access.log)))
total := len(lines(readFile("access.log")))

if errs*100/total > 5 {
    echo "{errs} of {total} requests failed"
}
```
```text
17 of 120 requests failed
```

You can probably read it already. `grep` and `echo` are the commands you
know, spelled the way you know them. The `if`, the arithmetic and the
variables are Go. Nothing marks a border between the two, because each line
is plainly one or the other.

## What grsh promises

A handful of decisions run through the whole language. They explain most of
what you will meet later, so they are worth a few minutes now.

**A command looks like a command.** When grsh cannot tell that a line is Go,
it runs it as a command, not the other way about. `git status`,
`tar -czf backup.tgz notes` and `awk '{print $7}' access.log` need no
quoting, no wrapping and no function call. You can use grsh for a whole
afternoon as a plain shell and not notice anything unusual.

**Logic is Go, not something resembling it.** `if`, `for`, functions, maps
and structs are Go's own, read by Go's own parser. If you know Go, there is
nothing to learn. If you don't, whatever you learn here is useful elsewhere,
and any Go tutorial will help you with grsh.

**There are two crossings, and you can see them both.** `$(...)` brings a
command's output into Go. `{...}` puts a Go value into a command. The line
that computes `errs` uses the first, and the `echo` uses the second. Data
crosses in no other way that you need to know about yet.

**A value stays in one piece.** In grsh, a filename with a space in it is
one filename.

```grsh
photo := "photos/beach day.JPG"
ls {photo}
```
```text
photos/beach day.JPG
```

There are no quotes to remember, because there is nothing for them to
prevent.

**If grsh won't do something, it says so.** Some of bash was left out on
purpose. Leaving things out quietly would be cruel, so grsh recognises what
you meant and tells you how to say it here.

```grsh
echo ${EDITOR:-vim}
```
```text
grsh: example.grsh:1: parameter expansion ${EDITOR:-vim} is not supported (only ${NAME}); for defaults use iff(env("EDITOR") == "", "fallback", env("EDITOR"))
```

**What you type is what you save.** The prompt and a script file speak
exactly the same language. You can work something out interactively, save it,
and run it again tomorrow, without translating a word.

## Why Go?

A new shell could come with a new language of its own. grsh takes one that
was already finished.

Go happens to suit. It is small enough to hold in your head. It has one kind
of loop and one kind of `if`. Its functions report errors as ordinary values,
which turns out to be a good match for commands that succeed or fail. And it
is precisely specified, so when you wonder what some expression ought to do,
there is an answer, and it isn't up to grsh.

One thing about Go does not suit, and that is compiling. Nobody wants to wait
for a compiler between typing a line and seeing the result, or to install one
on every machine that runs a script. So grsh carries its own interpreter.
The Go in your script is read and run on the spot, by the same single program
that starts your commands. In a quick measurement on a laptop, grsh ran a
one-word script in 33 milliseconds and bash took 28.

## What it costs

You should know what you are giving up, too.

- **You have to install it.** Bash is everywhere already. In a Dockerfile, a
  build service you don't control, or a script you hand to strangers, that
  settles the matter in favour of bash.
- **It is Go, but not all of Go.** There are no goroutines or generics, and
  only a chosen part of the standard library is available. Chapter 18 has the
  list.
- **It is young.** grsh describes itself as alpha software, and advises
  against using it as your login shell or for production automation. Take it
  at its word.
- **It is not a compiled language.** It runs loops far faster than bash does,
  and far slower than a real Go program. If a script spends its time
  computing rather than waiting for commands, write the Go program.

Which gives a simple rule for choosing:

| Your script is | Use |
|---|---|
| a line or two, or must run anywhere | bash |
| mostly commands, with some logic between them | grsh |
| mostly logic, with an occasional command | Go |

The middle row is wide, and the rest of the book is about it. Let's get you a
prompt.

---

Previous: [The script that grew](01-the-script-that-grew.md) ·
Next: [Getting started](03-getting-started.md)
