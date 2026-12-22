# 10. Your first script

You know enough now to write something you would keep. In this chapter a
few lines typed at the prompt become a proper script, one step at a time.

From here on, a line starting with `$` can be typed at any shell's prompt.

## From the prompt to a file

Begin by working it out interactively.

```console
grsh ~/grsh-book> total := len(lines(readFile("access.log")))
grsh ~/grsh-book> failed := len(lines($(grep ' 500 ' access.log)))
grsh ~/grsh-book> fmt.Printf("%d of %d requests failed\n", failed, total)
17 of 120 requests failed
```

That works, so keep it. `session save` writes what you typed to a file. The
number says how many entries to go back.

```console
grsh ~/grsh-book> session save 3 report.grsh
saved 3 unit(s) to report.grsh
grsh ~/grsh-book> cat report.grsh
#!/usr/bin/env grsh

total := len(lines(readFile("access.log")))

failed := len(lines($(grep ' 500 ' access.log)))

fmt.Printf("%d of %d requests failed\n", failed, total)
```

It is a complete script. The first line tells the system which program should
run the file, and the file is already marked as executable.

```console
$ ./report.grsh
17 of 120 requests failed
```

If you write a script in an editor instead, add that first line yourself, and
run `chmod +x` on the file once.

## Arguments

The script would be more useful if it could read any log. The words after a
script's name arrive in `args()`, a slice of strings. Save this as
`report.grsh`, replacing the old one:

```grsh
#!/usr/bin/env grsh

file := "access.log"
if len(args()) > 0 {
    file = args()[0]
}

total := len(lines(readFile(file)))
failed := len(lines($(grep ' 500 ' {file})))
fmt.Printf("%s: %d of %d requests failed\n", file, failed, total)
```

```console
$ ./report.grsh
access.log: 17 of 120 requests failed
$ ./report.grsh notes/monday.md
notes/monday.md: 0 of 4 requests failed
```

`file` starts out with a sensible value, and an argument replaces it. Look
before you reach for `args()[0]`: if there were no arguments, asking for the
first one is an error.

In command lines, `$1`, `$2`, `$#` and `$@` work as they do in bash.

## Saying no

What if the file doesn't exist? `readFile` would stop the script with a
message, which is acceptable. A script that other people use can do better.

```
if !exists(file) {
    println("report: no such file:", file)
    exit 2
}
```

`println`, with no `fmt.` in front, writes to the error output instead of the
ordinary output. Complaints belong there, because then they don't get mixed
into the results when somebody pipes your script into another program.

`exit` ends the script and sets its exit status. If a script simply reaches
its end, the status is that of whatever ran last: the last command's own
status, or 0 if Go came after it.

## The finished script

Here it is with a function for the percentage, and an exit status that other
programs can act on. You will find it in the book's
[`examples`](examples/report.grsh) directory too. Save it as `report.grsh`:

```grsh
#!/usr/bin/env grsh

# report: say how many requests in a web server log failed.
#
#   report.grsh [FILE]      FILE is access.log unless you name another
#
# Exits 1 when more than 5% failed, so whatever runs it can react.

func percent(part int, whole int) float64 {
    if whole == 0 {
        return 0.0
    }
    return 100 * float64(part) / float64(whole)
}

file := "access.log"
if len(args()) > 0 {
    file = args()[0]
}
if !exists(file) {
    println("report: no such file:", file)
    exit 2
}

total := len(lines(readFile(file)))
failed := len(lines($(grep ' 500 ' {file})))
share := percent(failed, total)

fmt.Printf("%s: %d of %d requests failed (%.1f%%)\n", file, failed, total, share)

if share > 5 {
    exit 1
}
```

```console
$ ./report.grsh; echo "status $?"
access.log: 17 of 120 requests failed (14.2%)
status 1
$ ./report.grsh nosuch.log; echo "status $?"
report: no such file: nosuch.log
status 2
```

Because the status says whether things are all right, the script can now be
part of something larger:

```
$ ./report.grsh || mail -s "web server trouble" ada@example.com < access.log
```

Notice how the functions, the checks and the work each have a place. You can
define a function anywhere in the file, even below the line that uses it. Most
people put them first.

## Asking questions

`readLine` reads one line from whoever is running the script. Give it a
prompt, and it prints that first. Save this as `ask.grsh`:

```grsh
#!/usr/bin/env grsh

answer := readLine("Delete the backups? [y/N] ")
if strings.ToLower(answer) == "y" {
    echo "deleting (not really)"
} else {
    echo "leaving them alone"
}
```

```console
$ echo y | grsh ask.grsh
deleting (not really)
$ echo no thanks | grsh ask.grsh
leaving them alone
```

The prompt appears only when a person is there to see it. Here the answer
came through a pipe, so it was left out.

`readLine` returns an error when there is nothing more to read. That gives you
a way to process input of any length. Save this as `number.grsh`:

```grsh
#!/usr/bin/env grsh

n := 0
for {
    line, err := readLine()
    if err != nil {
        break
    }
    n++
    fmt.Printf("%3d  %s\n", n, line)
}
```

```console
$ grsh number.grsh < notes/monday.md
  1  # Monday
  2  
  3  - ship the parser
  4  - water the plants
```

`for` on its own repeats for ever, until `break` ends it.

## Sharing functions

When two scripts need the same function, put it in a file of its own and
`source` that file. Everything it defines becomes part of your script. Save
this as `lib.grsh`:

```grsh
#!/usr/bin/env grsh

func plural(n int, word string) string {
    return fmt.Sprintf("%d %s", n, iff(n == 1, word, word + "s"))
}
```

```grsh
source lib.grsh

for _, f := range glob("notes/*.md") {
    n := len(lines($(grep TODO {f})))
    echo "{filepath.Base(f)}: {plural(n, "task")}"
}
```
```text
monday.md: 0 tasks
tuesday.md: 1 task
wednesday.md: 2 tasks
```

## A script you can now read

Remember the script that made your practice directory? Open
[`examples/playground.grsh`](examples/playground.grsh) and read it. There is
little in it that you haven't seen. Two details may be new. `i%9` is the
remainder after dividing `i` by 9, a handy way to go round in circles. And in
`<<'JSON'`, the quotes around the heredoc's end marker mean that nothing
inside is filled in, not even `$NAME`.

## Try it

1. Teach `report.grsh` to accept several files, and print a line for each.
2. Write `todo.grsh`, which lists every line containing `TODO` in the files
   under a given directory, and says how many there are.

<details>
<summary>Answers</summary>

For the first, loop over `args()` where the script now takes one. A starting
point:

```
files := args()
if len(files) == 0 {
    files = []string{"access.log"}
}
for _, file := range files {
    // everything that used to deal with one file goes here
}
```

For the second, save this as `todo.grsh`:

```grsh
#!/usr/bin/env grsh

dir := iff(len(args()) > 0, args()[0], ".")
found := lines($(grep -r TODO {dir} | sort))
for _, line := range found {
    echo {line}
}
echo "{len(found)} in all"
```

```console
$ grsh todo.grsh notes
notes/tuesday.md:- TODO write the tests
notes/wednesday.md:- TODO book the train
notes/wednesday.md:- TODO call the bank
3 in all
```

</details>

---

Previous: [When things go wrong](09-when-things-go-wrong.md) ·
Next: [Giving data a shape](11-giving-data-a-shape.md)
