# 15. Several things at once

Some commands take a while. You can wait, or you can put them in the
background and do something else.

## Into the background

An `&` at the end of a line starts a command and gives you the prompt back at
once.

```console
grsh ~/grsh-book> sleep 30 &
grsh ~/grsh-book> jobs
[1]  Running    sleep 30 &
```

grsh calls this a *job*, and numbers it. You refer to a job with `%` and its
number, or with `%%` for the newest.

```console
grsh ~/grsh-book> kill %1
grsh ~/grsh-book> wait %1
grsh ~/grsh-book [143]> jobs
```

`kill` asks a job to stop. `wait` pauses until it has finished, and takes over
its exit status. The 143 is what a program leaves behind when it was told to
stop.

When a job finishes by itself, grsh tells you just before the next prompt.

## Changing your mind

If you have started something in the foreground and wish you hadn't, press
Ctrl+Z. It is suspended, and you get your prompt.

```console
grsh ~/grsh-book> sleep 60
^Z
[1]  Stopped    sleep 60
grsh ~/grsh-book [146]> bg %1
[1]  sleep 60
grsh ~/grsh-book> jobs
[1]  Running    sleep 60
```

`bg` lets it continue in the background. `fg` brings it back to the front, as
though nothing had happened. A common use is to suspend your editor, run a
command or two, and return to it with `fg`.

```console
grsh ~/grsh-book> kill %1
grsh ~/grsh-book> wait %1
```

## Side by side in a script

Jobs come into their own in scripts, when there are several slow things to do
that don't depend on each other. The pattern has three steps: start them all,
sending each one's output to its own file; wait; then read the files.

```grsh
hosts := []string{"alpha", "beta", "gamma"}
started := time.Now()

for _, h := range hosts {
    sleep 1 && echo "{h} is up" > {h}.txt &
}
wait

for _, h := range hosts {
    cat {h}.txt
}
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

Here `sleep 1` plays the part of something slow. One after another, the three
would take at least three seconds. Together they take little more than one. In
real life that line might read `ssh {h} uptime > {h}.txt 2>&1 &`.

Why the files? Jobs that run together also print together, and their lines
would arrive in any order. With a file each, you decide the order afterwards.

`wait` without a number waits for all of them, and doesn't tell you how each
one did. When you need to know, ask for them one at a time. In a script that
has started no other jobs, the first is `%1`, the second `%2`, and so on.

```grsh
files := glob("notes/*.md")
for _, f := range files {
    grep -q TODO {f} &
}
for i, f := range files {
    wait %{i+1}
    fmt.Println(f, iff(ok(), "has tasks", "is clear"))
}
```
```text
notes/monday.md is clear
notes/tuesday.md has tasks
notes/wednesday.md has tasks
```

`range` counts from 0 and jobs count from 1, hence `{i+1}`.

## What is different here

If you have used jobs in bash, four differences are worth knowing.

**Values are filled in when the job starts.** A job doesn't see later
changes to your variables.

```grsh
colour := "red"
sleep 1 && echo {colour} &
colour = "blue"
wait
```
```text
red
```

**A job can't change your shell.** `cd somewhere &` would move a copy of the
shell and leave yours where it was. bash lets you, and nothing happens. grsh
refuses, and explains why.

**Only commands can be jobs.** `myfunction() &` is not possible. If some Go
logic has to run in the background, put it in a script and start that:
`grsh check.grsh &`.

**A script doesn't wait on its way out.** When it reaches the end, it ends,
whether its jobs have finished or not. If their work matters, end with
`wait`. A job like `make && ./deploy &` needs it most: with the script gone,
nobody is left to start `./deploy` when `make` is done. grsh tells you what it
did not start.

## Try it

Write a script that makes a compressed copy (`gzip -k`) of every note under
`notes`, all at the same time, and then lists the results.

<details>
<summary>Answer</summary>

```grsh
for _, f := range glob("notes/**/*.md") {
    gzip -k {f} &
}
wait
ls notes/**/*.gz
```
```text
notes/archive/2025.md.gz
notes/monday.md.gz
notes/tuesday.md.gz
notes/wednesday.md.gz
```

Nothing is printed by the jobs themselves, so no output files are needed.

</details>

---

Previous: [Living at the prompt](14-living-at-the-prompt.md) ·
Next: [A complete program](16-a-complete-program.md)
