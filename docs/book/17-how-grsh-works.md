# 17. How grsh works

You can use grsh happily without knowing what goes on inside. But the inside
is simpler than you might think, and knowing it explains a few things that
otherwise have to be remembered.

## The problem

Go already has a good parser, and it comes with the language. The obstacle is
that a grsh script isn't Go. Hand a line like `echo "{errs} failed"` to Go's
parser and it gives up at once.

grsh's answer is to turn the script *into* Go, just enough for the parser to
accept it, while keeping the commands to one side.

## The journey of a script

```
   script.grsh
        │
        ▼
   classify      each line: command or Go?
        │
        ▼
   shellparse    commands are parsed, and put in a numbered table
        │
        ▼
   transform     one valid Go file, with calls where the commands were
        │
        ▼
   go/parser     Go's own parser reads it
        │
        ▼
   interp ─────▶ shellexec
   runs the Go   runs the commands
```

Let's follow a small script along it.

```grsh
#!/usr/bin/env grsh
# complain when too many requests failed
errs := len(lines($(grep ' 500 ' access.log)))
if errs > 10 {
    echo "{errs} requests failed"
}
```
```text
17 requests failed
```

**Classify** applies the rules from chapter 6. Line 3 has `:=`, line 4 begins
with `if`, and line 6 with a brace, so they are Go. Line 5 fits none of the
rules, so it is a command.

**Shellparse** takes the two commands, the `grep` inside `$(...)` and the
`echo`, and works out their words, quotes and pipes. Each goes into a table.
The `grep` is number 0, and the `echo` is number 1.

**Transform** then writes this:

```go
package main
func __main() {
//line count.grsh:1:1


errs := len(lines(__capture(0)))
if errs > 10 {
__shell(1)
}

}
```

That is a perfectly ordinary Go file. The commands have become function
calls, `__capture(0)` and `__shell(1)`, which say *run number 0 and give me
its output* and *run number 1*.

Two details are worth noticing. The comments have become empty lines, so that
every line of the Go is on the same line as in your script. And the `//line`
comment is an instruction Go's parser understands: *count from here, and call
the file `count.grsh`*. Those two together are how an error message can name
the right line of your script, though the parser never saw your script at all.

**Go's parser** reads the result, which is why the Go in grsh is Go to the
letter. grsh doesn't imitate the syntax. It borrows the real thing.

**Interp** runs it. When it comes to a `__shell` or a `__capture`, it asks
**shellexec** to start the processes, connect the pipes and wait.

## What this explains

Several things from earlier chapters follow from this design.

- *Mistakes in syntax are found before anything runs* (chapter 9), because the
  whole script goes through the first four stages before the fifth begins.
- *A command in a block needs its own line* (chapter 6), because `classify`
  looks at whole lines.
- *`{expr}` is one argument, whatever is in it* (chapter 8). The command was
  divided into words when the script was read. By the time the value arrives,
  there is nothing left to divide.
- *A loop keeps its counts* (chapter 7), because loops run inside the grsh
  process, not in a copy of it.
- *`cd` in a function moves you* (chapter 14), for the same reason. There is
  only one process, and it has only one current directory.

## Running the Go

Go is normally compiled to machine code. That would mean needing a Go compiler
wherever a script runs, and waiting for it each time, so grsh interprets
instead.

The first version walked over the parsed program and did what each part said.
That is simple, and easy to get right, but a loop that runs a million times
asks the same questions a million times: what kind of statement is this? What
does this name refer to? So now, code that repeats, meaning loops and the
bodies of functions, is first turned into a chain of small Go functions in
which those questions have already been answered.

The simple version is still there. It handles whatever the faster one doesn't
cover, and it serves as the reference for what is correct. You can ask for it
alone by setting `GRSH_INTERP=walk`. The two should always agree, and if you
ever find a script where they don't, you have found a bug.

The packages such as `strings` and `regexp` are not interpreted at all. They
are the real, compiled Go packages, built into the program, so the work they
do runs at full speed.

## How fast is it?

These figures come from one laptop, an Apple M3, with other work going on, so
take them as a rough guide:

| | grsh | macOS's bash 3.2 |
|---|---|---|
| start up and run `true` | 33 ms | 28 ms |
| add up the numbers to a million, in a loop | 0.12 s | 2.9 s |

In most scripts neither figure matters, because the time goes to the commands.
A compiled Go program would leave both far behind on the loop. If you find
yourself waiting for a script's arithmetic, that is a sign it wants to be a
program.

## Looking inside for yourself

- `grsh --explain script.grsh` shows what `classify` decided.
- `grsh --debug script.grsh` prints errors with everything grsh knows about
  them, including which function called which.
- `internal/classify`, `internal/shellparse`, `internal/transform`,
  `internal/interp` and `internal/shellexec` in the source match the stages
  above, one for one. The comments are generous, and explain why as well as
  what.

---

Previous: [A complete program](16-a-complete-program.md) ·
Next: [Where the edges are](18-where-the-edges-are.md)
