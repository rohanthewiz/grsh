# 9. When things go wrong

Files go missing. Disks fill up. A good script notices, and this chapter is
about how. There are two halves to it, because commands and Go have different
ways of failing.

## Commands leave a number

Every command finishes with an exit status, 0 for success and anything else
for failure. A failed command prints its complaint, sets the status, and
**the script carries on**.

```grsh
ls nosuch
echo still here
```
```text
ls: nosuch: No such file or directory
still here
```

To find out how the last command did, ask `ok()`, which answers yes or no, or
`status()`, which gives the number.

```grsh
grep -q TODO notes/monday.md
if ok() {
    echo "monday still has work in it"
} else {
    fmt.Println("nothing to do on monday, status", status())
}
```
```text
nothing to do on monday, status 1
```

Both always refer to the last *command*. Go lines in between don't disturb
them, so there is no hurry to ask. In a command line, `$?` gives you the same
number.

For short cases, `&&` and `||` are still the quickest way to say it.

```grsh
mkdir -p backups || exit 1
cp access.log backups/ && echo "copied"
```
```text
copied
```

## Go returns an error

A Go function that can fail returns an extra value, the error. You can take
it, or leave it. The choice makes a difference.

**Leave it, and a failure stops the script.**

```grsh
text := readFile("settings.txt")
echo "this line is never reached"
```
```text
grsh: example.grsh:1:9: open settings.txt: no such file or directory
```

The message gives the file, the line and the column, and says what happened.
For many scripts this is just right. If the settings can't be read, there is
no sense in going on.

**Take it, and it is yours to deal with.**

```grsh
text, err := readFile("settings.txt")
if err != nil {
    fmt.Println("using the defaults, because:", err)
    text = "colour = blue"
}
echo {text}
```
```text
using the defaults, because: open settings.txt: no such file or directory
colour = blue
```

If you really don't care, say so with `_`, and the script moves on:

```grsh
_ = writeFile("nosuchdir/log.txt", "hello")
echo carried on
```
```text
carried on
```

The same goes for your own functions. Return an error as the last value, and
whoever calls the function gets the same choice.

```grsh
func port(text string) (int, error) {
    n, err := strconv.Atoi(text)
    if err != nil {
        return 0, fmt.Errorf("%q is not a port number", text)
    }
    return n, nil
}

n, err := port("http")
fmt.Println(err)
n = port("8080")
echo listening on {n}
n = port("https")
echo never reached
```
```text
"http" is not a port number
listening on 8080
grsh: example.grsh:13:5: "https" is not a port number
```

## Where the two meet

`$(...)` is a command inside a Go line, so which way does it go? It behaves
like a command: a failure is not fatal. `grep` reports failure when it merely
finds nothing, and you wouldn't want that to stop your script.

| Written as | If it fails |
|---|---|
| `cmd` | prints, sets the status, carries on |
| `out := $(cmd)` | the same |
| `out, err := $(cmd)` | the same, and `err` tells you |
| `x := goFunc()` | stops the script |
| `x, err := goFunc()` | carries on, and `err` tells you |

## Making commands strict

For a script where every command matters, switch on `errexit`. From then on,
a failing command ends the script with that command's status.

```grsh
errexit(true)

echo "step one"
ls nosuch
echo "step two"
```
```text
step one
ls: nosuch: No such file or directory
```

This is bash's `set -e`. There is a companion for pipelines. Normally only
the last command in a pipeline counts, so a failure further up goes unseen.
`pipefail` makes all of them count.

```grsh
cat nosuch.log | wc -l
fmt.Println("without pipefail:", status())

pipefail(true)
cat nosuch.log | wc -l
fmt.Println("with pipefail:", status())
```
```text
cat: nosuch.log: No such file or directory
       0
without pipefail: 0
cat: nosuch.log: No such file or directory
       0
with pipefail: 1
```

Many careful scripts begin with both lines:

```
errexit(true)
pipefail(true)
```

A command whose failure you *expect* needs a way out of the strictness. An
`||` provides one, and so does capturing it.

```grsh
errexit(true)

grep -q teapot access.log || echo "no teapots"
found, err := $(grep teapot access.log)
echo "and still running"
```
```text
no teapots
and still running
```

The left side of an `&&` is safe too. In `a && b` you are asking whether `a`
worked, and "no" is a fair answer. Only the last command in such a chain can
end the script.

```grsh
errexit(true)

grep -q teapot access.log && echo "found a teapot"
echo "still running"
true && false
echo "never reached"
```
```text
still running
```

Bash's `set -e` follows the same rule.

## Cleaning up

`defer` puts something off until the function it is in has finished. It
doesn't matter how the function finishes, and that is what makes it useful
for tidying up.

```grsh
func build() {
    tmp := $(mktemp -d)
    defer func() {
        rm -r {tmp}
        echo "tidied up"
    }()

    echo "working"
    readFile("missing.txt")
    echo "never reached"
}

build()
```
```text
working
tidied up
grsh: example.grsh:9:5: open missing.txt: no such file or directory
```

The error stopped the script, and the temporary directory was removed all the
same. The empty parentheses at the end of `}()` belong there: `defer` wants a
function *call*, and they are what makes it one.

In bash this would be a `trap`. Outside any function, `defer` waits for the
end of the script.

## Looking before you leap

A script that moves or deletes files is worth a look before its first run.
`grsh --plan` shows the commands without running them:

```
$ grsh --plan tidy.grsh
  tidy.grsh:3   mkdir -p 'old notes'
  tidy.grsh:4   mv a.txt 'old notes'
  tidy.grsh:3   mkdir -p 'old notes'
  tidy.grsh:4   mv b.txt 'old notes'
  tidy.grsh:6   os.Remove("todo.md")
All tidy.
grsh: this is a preview. 5 steps were not done, and taken to succeed.
```

The loops and variables work as always, so you see the real file names. `echo`
does no harm, and runs.

Sometimes a script can't go on without a command's output, as in
`branch := $(git branch --show-current)`. grsh asks you whether it may run that
one.

It's a preview, not a promise. grsh acts as if every command had worked, and a
file that `tidy.grsh` would make isn't there when a later line looks for it.

## Watching a script run

When a script does something you didn't expect, it helps to see the commands
it really runs. `xtrace(true)` prints each one just before it starts.

```grsh
xtrace(true)

dir := "old notes"
mkdir -p {dir}
for _, name := range []string{"a", "b"} {
    echo "note {name}" > "{dir}/{name}.txt"
}
cat {dir}/a.txt | tr a-z A-Z
xtrace(false)
rm -r {dir}
```
```text
+ mkdir -p 'old notes'
+ echo 'note a' > 'old notes/a.txt'
+ echo 'note b' > 'old notes/b.txt'
+ cat 'old notes/a.txt' | tr a-z A-Z
NOTE A
```

The variables are filled in, and the quotes are where a shell needs them, so
you can copy a line to the prompt and try it there. To watch a whole script
without editing it, run it with `grsh -x`. In bash this is `set -x`.

A trace is gone when the window is. To keep a record instead, run the script
with `grsh --journal`. Say `backup.grsh` copies two files, one of which isn't
there, and hides the complaint:

```
$ grsh --journal backup.grsh
Everything is backed up.
grsh: 1 command failed, and the script went on:
  backup.grsh:3  status 1  cp recipes.txt backup 2> /dev/null
  All of it:               grsh runs show oglb
  Again from one of them:  grsh resume oglb --from LINE
```

The script behaves as it always does, and at the end grsh lists the failures
that nothing in it looked at. The line after them is how to see the whole run:
every command, with its status and the time it took. `grsh runs` lists the runs
there are. They are kept in `~/.grsh_runs`, where only you can read them.

The last line is for when you have put the recipe where it belongs.
`grsh resume oglb --from 3` runs the script again from line 3, and leaves alone
what came before.

A recorded script that stops halfway can also go on from there. Say
`publish.grsh` takes ten minutes to build something, and then the upload fails
because the network is down:

```
$ grsh --journal publish.grsh
grsh: publish.grsh:12: curl -fT site.tgz https://example.com/up failed (status 6)
  4 commands done. 1 cleanup is waiting and has NOT run:
    publish.grsh:3   rm -rf {tmp}
  grsh resume publish.grsh     continue from line 12
  grsh abandon publish.grsh    run the cleanup and close the run
```

Get the network back and type the first of the two:

```
$ grsh resume publish.grsh
grsh: 4 commands already done, continuing at line 12
```

The build isn't done again. If the mistake was in line 12, you can correct the
script first. Only the part that has already run must stay as it was.

The *cleanup* is the script's `defer`, which deletes a temporary folder. It
would normally run even when the script fails, but the upload still needs that
folder, so a recorded script leaves it until the end. If you give up instead,
`grsh abandon` does the cleaning.

This needs `errexit(true)` at the top of the script, or it doesn't stop when a
command fails.

Sometimes grsh can't know where to go on. If the power went while `make` was
running, only you can say whether it had finished. Then it asks:

```
grsh: this was running when the machine went down, and may have done its work, or a part of it
    publish.grsh:7   no end   make site
  [r]un it again  [d]one, so go on after it  [q]uit:
```

## Two kinds of mistake

Some mistakes can be seen without running anything: a missing bracket, or a
piece of bash that grsh doesn't have. grsh reads the *whole* script before it
starts, so these are caught while nothing has happened yet.

```grsh
echo "deleting old files"
echo ${TARGET:-/tmp}
```
```text
grsh: example.grsh:2: parameter expansion ${TARGET:-/tmp} is not supported (only ${NAME}); for defaults use iff(env("TARGET") == "", "fallback", env("TARGET"))
```

The first `echo` never ran. Bash reads a script as it goes, and would have
done the first half before stumbling over the second.

Others only show themselves when the line is reached. A misspelled variable
is one of those.

```grsh
target := "/tmp"
echo "checking"
fmt.Println(tarjet)
```
```text
checking
grsh: example.grsh:3:13: undefined: tarjet
```

So a script that starts is well-formed, though it may still be wrong. For
anything important, try it on something unimportant first.

## Try it

1. Write a function `firstLine` that returns the first line of a file, and an
   error if the file is missing or empty.
2. Write a script that runs `grep -q` for `TODO` on every note, and ends with
   status 1 if it found any.

<details>
<summary>Answers</summary>

```grsh
func firstLine(path string) (string, error) {
    text, err := readFile(path)
    if err != nil {
        return "", err
    }
    all := lines(text)
    if len(all) == 0 {
        return "", fmt.Errorf("%s is empty", path)
    }
    return all[0], nil
}

fmt.Println(firstLine("notes/monday.md"))
first, err := firstLine("notes/sunday.md")
fmt.Println(err)
```
```text
# Monday
open notes/sunday.md: no such file or directory
```

```grsh
found := false
for _, f := range glob("notes/*.md") {
    grep -q TODO {f}
    if ok() {
        echo "{f} has something to do"
        found = true
    }
}
if found {
    exit 1
}
```
```text
notes/tuesday.md has something to do
notes/wednesday.md has something to do
```

</details>

---

Previous: [From Go to commands](08-from-go-to-commands.md) ·
Next: [Your first script](10-your-first-script.md)
