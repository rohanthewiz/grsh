# 3. Getting started

By the end of this chapter you will have grsh installed, a directory to
practise in, and your first lines typed.

## Installing

grsh is a single program, built from source. You need
[Go](https://go.dev/dl/) 1.26.1 or newer to build it. You won't need Go to
run it afterwards.

```
$ git clone https://github.com/rohanthewiz/grsh
$ cd grsh
$ go install ./cmd/grsh
$ grsh --version
grsh 0.2.0-dev
```

If the last line says `command not found`, the program was installed but your
shell doesn't look where Go put it. That place is usually `~/go/bin`. Add it
to your `PATH` and try again.

## A place to practise

The book uses one small directory for all its examples, and a script that
comes with the book will make it for you. You are still in the `grsh`
directory, so:

```
$ grsh docs/book/examples/playground.grsh
ready: /Users/ada/grsh-book
```

That is a grsh script, by the way, and you have just run it. You will be able
to read it by chapter 10.

It made a directory called `grsh-book` in your home directory, and nothing
else. You can break anything in there.

Some chapters rename files or move them about, and each chapter in the book
begins with a fresh directory. If your results stop matching the ones printed
here, make yourself a fresh one too. Go back to where you cloned grsh, and:

```
$ rm -r ~/grsh-book
$ grsh docs/book/examples/playground.grsh
```

## The prompt

Now start grsh itself, with no arguments.

```
$ grsh
grsh 0.2.0-dev — type exit or Ctrl+D to quit
grsh ~> cd ~/grsh-book
grsh ~/grsh-book>
```

The prompt shows where you are. Look around, as you would anywhere.

```console
grsh ~/grsh-book> ls
access.log      notes           photos          services.json
grsh ~/grsh-book> wc -l access.log
     120 access.log
```

These are ordinary commands, and grsh has simply run them. Now try something
that no other shell would understand.

```console
grsh ~/grsh-book> fmt.Println("hello from Go")
hello from Go
grsh ~/grsh-book> name := "Ada"
grsh ~/grsh-book> echo hello, {name}
hello, Ada
```

The first line is a Go function call. The second makes a Go variable, and
says nothing because it had nothing to say. The third is a command with that
variable in it. There was no switch to throw between them.

## When something goes wrong

Mistype a command, and two things happen.

```console
grsh ~/grsh-book> sl
grsh: sl: command not found
grsh ~/grsh-book [127]> pwd
/Users/ada/grsh-book
```

You get a message, and the next prompt carries the number `[127]`. That is
the command's *exit status*: a small number that every program leaves behind,
where 0 means success. grsh shows it only when it isn't 0, and it goes away
after the next command that works. Chapter 9 makes good use of it.

If the prompt turns into `...`, grsh thinks you are not finished. Usually a
bracket is still open. Finish the thought, or press Ctrl+C to throw it away.

To leave, type `exit` or press Ctrl+D.

## Four ways to run it

You have now met two of them.

| You type | What happens |
|---|---|
| `grsh` | the interactive prompt |
| `grsh file.grsh` | runs a script |
| `grsh -c 'ls \| wc -l'` | runs one line |
| `some-command \| grsh` | runs whatever is piped in, as a script |

Script files end in `.grsh`.

## If you prefer to be taught

There is an interactive tutorial inside the program. `grsh tutor` starts it.
It sets small tasks at a real prompt, checks what you did, and remembers
where you stopped. It covers much of the same ground as this book in a
different order, and the two go well together.

---

Previous: [Two languages in one file](02-two-languages-in-one-file.md) ·
Next: [It is just a shell](04-it-is-just-a-shell.md)
