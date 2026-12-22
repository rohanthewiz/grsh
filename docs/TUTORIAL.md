# The interactive tutorial

grsh teaches itself. The same eight chapters come in two forms: `grsh tutor`
at your terminal, and `grsh-tour` in a browser.

If you would rather read, there is [the book](book/README.md). It covers much
of the same ground in a different order, and the two go well together.

## At the prompt: `grsh tutor`

```
grsh tutor        # start, or pick up where you left off
grsh tutor 4      # jump straight to a chapter
```

The tutorial runs **inside the real prompt** rather than simulating one. You
type at an actual grsh prompt with every convenience live (highlighting,
suggestions, the breadcrumb, `?name`) while a lesson engine prints a panel
above it, watches what you run, and grades it. Grading looks at what a step is
actually about: a live variable's type and value, a file on disk, the exit
status, or how the line was *classified*, and not only what it printed.

1. It's just a shell
2. Two languages, one prompt
3. Go at the prompt
4. The bridge
5. Helpers and the registry
6. Where bash habits break
7. Jobs
8. Capstone: session to script

Each chapter runs in a throwaway playground seeded with fixtures (a 120-line
`access.log`, three `.go` files, a directory with a space in its name), which
is deleted when you leave, so experiment freely. Chapter 2 turns `--explain`
on for itself, so you watch each classification rule fire as you type. The
capstone builds a report, saves the session as a runnable script with
`session save`, and sources it back. `:keep` copies that script out before the
playground goes.

Your place is saved per chapter in `~/.grsh_tutor.db`, so a bare `grsh tutor`
carries on where you stopped.

### Tutor commands

They take a colon prefix. Nothing in shell or Go starts with one, so they can
never shadow something you meant to run.

| Command | |
|---|---|
| `:hint` | reveal the next hint |
| `:sol` | show the answer for this step |
| `:skip` | move on without solving this one |
| `:back` | return to the previous step |
| `:next` | start the next chapter |
| `:menu` | list the chapters (`:menu 4` jumps to one) |
| `:keep` | save this chapter's file out of the playground |
| `:progress` | where you are in this chapter |
| `:help` | this list |
| `:quit` | leave the tutor; your place is saved |

## In a browser: `grsh-tour`

```
go install github.com/rohanthewiz/grsh/cmd/grsh-tour@latest
grsh-tour              # http://127.0.0.1:7654, opens a browser
grsh-tour -progress    # remember where you got to
```

The same chapters, the same grading, the same real shell, with the terminal
replaced by a page: a transcript on the left, the lesson on the right. The
commands are real and the playground is a real directory. Every tutor command
still works by typing it, and the sidebar has buttons for the common ones.
Chapter 2's classifier verdict, which the terminal shows in the prompt's hint
line, appears under the input as you type.

### It is a local tool

**The server runs shell commands as you. Do not put it on a network.** It
binds to loopback and refuses anything else without `-allow-remote`. That flag
is a reminder and not a security boundary.

Each tab gets a playground and a shell process of its own, so a slow command
in one does not hold up another. A playground is reclaimed after 30 minutes
without a request, and Ctrl+C removes them all.

### Flags

| Flag | |
|---|---|
| `-addr HOST:PORT` | listen somewhere else (default `127.0.0.1:7654`) |
| `-open=false` | don't open a browser |
| `-progress` | remember your place in `~/.grsh_tutor.db`. It holds the file open, so `grsh tutor` can't use it meanwhile |
| `-idle 1h` | keep an unused playground for longer |
| `-in-process` | run every tab in one process, where they take turns |
| `-allow-remote` | permit an address other than loopback; see the warning above |
| `-v` | log requests |

It is a separate program on purpose. The tour needs an HTTP server and an HTML
page, the shell needs neither, and `grsh` stays free of a web framework it
would never load.
