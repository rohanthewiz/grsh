# 6. Which language is this line?

So far grsh has always guessed right, and you may have begun to wonder how.
It doesn't guess. It follows a short list of rules, in order, and the first
one that fits decides. Once you know the list, you will never be surprised by
it again.

## The rules

For each line, grsh asks:

1. **Is it empty, or a comment?** Then skip it. Comments start with `#` or
   `//`.
2. **Does it start with `sh `?** Then it is a command, whatever the rest
   looks like.
3. **Does it start with a Go word or bracket?** `if`, `for`, `func`, `var`,
   `type`, `return`, `switch`, `defer` and their relatives, or one of
   `(` `{` `}`. Then it is Go.
4. **Does it contain `:=`**, outside of quotes? Then it is Go.
5. **Does it start with a name grsh knows, used the way Go would use it?**
   That means a variable or function followed by `=`, `(`, `[`, `++`, `.name`
   and so on, or a package followed by a dot. Then it is Go.
6. **Otherwise**, it is a command.

That's all of it. Notice where the list ends up: anything that isn't clearly
Go is a command. This is why chapter 4 worked without a single special case.

## Watching it decide

You can ask grsh to show its reasoning. Save this as `mixed.grsh`:

```grsh
#!/usr/bin/env grsh
# a bit of both
name := "Ada"
echo hello, {name}
name = "Grace"
fmt.Println("goodbye,", name)
go version | cut -d' ' -f1
```

Then run it with `--explain`:

```console
$ grsh --explain mixed.grsh
mixed.grsh:3-3	go   	rule=define	name := "Ada"
mixed.grsh:4-4	shell	rule=default	echo hello, {name}
mixed.grsh:5-5	go   	rule=declared-ident	name = "Grace"
mixed.grsh:6-6	go   	rule=package-selector	fmt.Println("goodbye,", name)
mixed.grsh:7-7	shell	rule=default	go version | cut -d' ' -f1
hello, Ada
goodbye, Grace
go
```

First comes the verdict for every line, with the rule that decided it, and
after that the script runs as usual. `define` is rule 4, `declared-ident` and
`package-selector` are both rule 5, and `default` is rule 6.

The seventh line is worth a look. `go` is a Go word, but it is the one word
left off the list on purpose, because people type `go build` and `go test`
all day long.

You can start the prompt with `grsh --explain` too. The verdict then appears
under the line while you are still typing it.

## Where people trip

Four things catch almost everybody once. Here they are, so that you can get
them over with.

**Using `=` for a new variable.** Rule 5 wants a name grsh already knows. If
it doesn't know the name, the line falls through to rule 6.

```console
grsh ~/grsh-book> total = 5
grsh: total = 5: command not found
grsh ~/grsh-book [127]> total := 5
grsh ~/grsh-book> total = 6
```

When you see `command not found` for something that was never meant to be a
command, look for a missing `:` or a misspelled name.

**Squeezing a command into a one-line block.** The rules work on whole lines.
A line that starts with `if` is Go from end to end.

```console
grsh ~/grsh-book> if total > 5 { echo big }
grsh: expected ';', found big
    if total > 5 { echo big }
                        ^
grsh ~/grsh-book [1]> if total > 5 {
                  ...   echo big
                  ... }
big
```

A command needs a line of its own. One-line blocks are fine when everything
in them is Go.

**The wrong comment sign.** At the start of a line, both `#` and `//` work.
At the *end* of a line, use the sign that belongs to its language: `#` after
a command and `//` after Go.

```console
grsh ~/grsh-book> echo five  # a command's comment
five
grsh ~/grsh-book> total = 5  // a Go comment
```

**A variable named after a command.** Suppose you call a variable `date`.
Both meanings go on working, because the rules look at what comes after the
name.

```console
grsh ~/grsh-book> date := "tomorrow"
grsh ~/grsh-book> date = "yesterday"
grsh ~/grsh-book> date +%Y
2026
```

`date =` is Go, and `date +%Y` isn't. In the rare case where the rules pick
the wrong one, put `sh` in front of the line. That is rule 2, and it settles
the matter.

One warning about rule 2. The `sh` is removed, not run, so `sh -c '...'` does
not do what it does elsewhere. If you want the actual `sh` program, write
`command sh -c '...'`.

## Lines that continue

A command carries on to the next line after a `|`, `&&`, `||` or `\`. A Go
line carries on when it obviously can't end yet: after an operator, after a
comma, or inside an open bracket.

```console
grsh ~/grsh-book> total = 1 +
              ... 2 +
              ... 3
grsh ~/grsh-book> fmt.Println(total)
6
```

## Try it

Which language is each of these? Decide first, then check: start
`grsh --explain`, type `n := 1`, and try them one after another.

1. `n++`
2. `n ++`
3. `make -j4`
4. `strings.ToUpper("hi")`
5. `for host in alpha beta`

<details>
<summary>Answers</summary>

1. Go. `n` is known, and `++` follows it.
2. Go as well. A space makes no difference.
3. A command. There is no variable called `make`.
4. Go. `strings` is a package.
5. Go, because it starts with `for`. It isn't *correct* Go, so grsh reports a
   mistake and shows you how the loop is written here.

</details>

---

Previous: [A little Go](05-a-little-go.md) ·
Next: [From commands to Go](07-from-commands-to-go.md)
