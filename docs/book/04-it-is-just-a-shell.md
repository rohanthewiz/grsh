# 4. It is just a shell

This chapter is a short one, because you know most of it. Its purpose is to
let you check that the habits in your fingers still work, and to point out
the one or two places where grsh is a little kinder than you expect.

Start grsh and go to the practice directory.

## Running and joining

Pipes, redirection and conditions are what they always were.

```console
grsh ~/grsh-book> grep -c ' 500 ' access.log
17
grsh ~/grsh-book> awk '{print $9}' access.log | sort | uniq -c
  77 200
   8 301
   9 304
   9 404
  17 500
grsh ~/grsh-book> grep ' 500 ' access.log > errors.txt
grsh ~/grsh-book> wc -l < errors.txt
      17
grsh ~/grsh-book> test -f errors.txt && echo saved
saved
grsh ~/grsh-book> grep -q teapot access.log || echo no teapots today
no teapots today
```

So are the finer points: `>>` appends, `2>` redirects errors, `2>&1` sends
errors wherever the output is going, and `&>` sends both to a file.

A long pipeline can be broken after a `|`, and grsh waits for the rest.

```console
grsh ~/grsh-book> cat access.log |
              ... grep ' 404 ' |
              ... wc -l
       9
```

## Patterns and lists

`*` and `?` match filenames. `**` matches through any number of directories.

```console
grsh ~/grsh-book> ls notes/*.md
notes/monday.md         notes/tuesday.md        notes/wednesday.md
grsh ~/grsh-book> ls notes/**/*.md
notes/archive/2025.md   notes/monday.md         notes/tuesday.md        notes/wednesday.md
```

Braces make lists, which saves typing a long name twice.

```console
grsh ~/grsh-book> echo {1..5}
1 2 3 4 5
grsh ~/grsh-book> cp access.log{,.bak}
grsh ~/grsh-book> ls access*
access.log      access.log.bak
```

The second line is short for `cp access.log access.log.bak`.

## Quotes

Single quotes mean *exactly this*. Nothing inside them is changed, and that
is why the `awk` program above arrived in one piece. Double quotes keep a
phrase together while still filling in variables.

```console
grsh ~/grsh-book> echo '$HOME is where the heart is'
$HOME is where the heart is
grsh ~/grsh-book> echo "you are $USER"
you are ada
```

## Environment variables

`export` sets a variable in the environment, for this session and for every
program it starts. `$NAME` reads it.

```console
grsh ~/grsh-book> export PHOTO="photos/beach day.JPG"
grsh ~/grsh-book> ls $PHOTO
photos/beach day.JPG
```

Look at that last line again. In bash, `$PHOTO` without quotes would have
become two words, and `ls` would have complained about two missing files. In
grsh a variable is never split. `"$PHOTO"` still works, and it means the same
thing.

You can also set a variable for a single command by writing it in front.

```console
grsh ~/grsh-book> GREETING=hello env | grep GREETING
GREETING=hello
```

What you can't do is write `GREETING=hello` on a line by itself.

```console
grsh ~/grsh-book> GREETING=hello
grsh: shell assignment is not supported — use FOO := "bar" (Go) or export FOO=bar (environment)
```

Bash has a second kind of variable there, one that the shell can see and
other programs can't. In grsh, that job belongs to Go variables, and the next
chapter is about them.

## Getting about

`cd` works as you'd expect, and `cd -` takes you back where you came from.
Aliases work too, and `type` tells you what a name stands for.

```console
grsh ~/grsh-book [1]> cd notes
grsh ~/grsh-book/notes> cd -
/Users/ada/grsh-book
grsh ~/grsh-book> alias ll='ls -l'
grsh ~/grsh-book> type ll
ll is aliased to `ls -l'
grsh ~/grsh-book> type grep
grep is /usr/bin/grep
```

Programs that take over the screen, such as `vim`, `less` and `ssh`, work as
they do in any shell.

## Try it

1. How many requests in `access.log` came from the address `10.0.0.7`?
2. Save the names of all the Markdown files under `notes`, at any depth, in a
   file called `index.txt`.
3. Make a copy of `services.json` called `services.json.old`, typing the name
   only once.

<details>
<summary>Answers</summary>

```console
grsh ~/grsh-book> grep -c '^10.0.0.7 ' access.log
13
grsh ~/grsh-book> ls notes/**/*.md > index.txt
grsh ~/grsh-book> cp services.json{,.old}
```

</details>

---

Previous: [Getting started](03-getting-started.md) ·
Next: [A little Go](05-a-little-go.md)
