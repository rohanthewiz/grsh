# 16. A complete program

This chapter builds one useful tool from beginning to end. Nothing in it is
new. The interest is in how the pieces fit, and in the small decisions that
separate a script you wrote for yourself from one you could give away.

The tool is called `snap`. It keeps dated, compressed copies of a directory,
and throws away the oldest so that they don't pile up.

```
snap.grsh [-keep N] [-to DIR] DIRECTORY
```

The finished program is in [`examples/snap.grsh`](examples/snap.grsh). Copy it
into your practice directory to follow along.

## What should it do?

Before the first line of code, a list:

1. Make an archive with the date in its name.
2. Check that the archive is good. A backup you can't read back is worse than
   none, because you think you have one.
3. Never leave a half-written archive lying about looking like a real one.
4. Delete old archives, but only its own.
5. Fail loudly, with a status that `cron` can see.

It is a fair sample of what shell scripts are asked to do. The commands are
obvious: `tar`, `rm` and `du`. The logic around them is where bash would start
to hurt.

## The options

First, a record of what the user asked for.

```
type Options struct {
    Source string
    Dest   string
    Keep   int
}
```

Then a function that fills it in from the command line. It starts with the
defaults, and walks along the arguments.

```
func parseArgs(argv []string) (Options, error) {
    opts := Options{Dest: env("HOME") + "/snaps", Keep: 5}

    for i := 0; i < len(argv); i++ {
        arg := argv[i]

        if arg == "-keep" || arg == "-to" {
            // Both flags take a value, so the value has to be there.
            if i+1 >= len(argv) {
                return opts, fmt.Errorf("%s needs a value", arg)
            }
            i++
        }
```

This loop uses the third shape of `for`: a start, a condition, and a step. We
need it because a flag like `-keep 3` takes up two arguments, so the loop
sometimes has to move along by two. After the `i++`, `argv[i]` is the flag's
value.

```
        switch {
        case arg == "-keep":
            n, err := strconv.Atoi(argv[i])
            if err != nil || n < 1 {
                return opts, fmt.Errorf("-keep needs a number above 0, not %q", argv[i])
            }
            opts.Keep = n
        case arg == "-to":
            opts.Dest = argv[i]
        case strings.HasPrefix(arg, "-"):
            return opts, fmt.Errorf("unknown flag %s", arg)
        case opts.Source != "":
            return opts, fmt.Errorf("one directory at a time, please")
        default:
            opts.Source = arg
        }
    }
```

`-keep 0` would mean *delete every backup, including the one just made*. That
is never what anybody wants, so it is refused. An unknown flag is refused too.
A tool that deletes things should not have to guess what you meant.

The function returns errors and leaves the printing to its caller. That way
all the messages look alike, and there is one place that decides what happens
next.

## Making the archive

Here is the heart of it.

```
func snapshot(opts Options) (string, error) {
    source := filepath.Abs(opts.Source)
    name := filepath.Base(source)
    stamp := time.Now().Format("20060102-150405")
    final := filepath.Join(opts.Dest, name + "-" + stamp + ".tgz")
    partial := final + ".partial"
```

`filepath.Abs` turns whatever was typed into a full path. This matters for
`snap.grsh .`, where the name we want is the directory's own and not a dot.

The archive is first written under a name ending in `.partial`:

```
    // Runs on every way out of this function. After a successful rename
    // there is nothing left to remove, and rm -f does not mind.
    defer func() {
        rm -f {partial}
    }()

    tar -czf {partial} -C {filepath.Dir(source)} {name}
    if !ok() {
        return "", fmt.Errorf("tar failed with status %d", status())
    }

    tar -tzf {partial} > /dev/null
    if !ok() {
        return "", fmt.Errorf("the archive could not be read back")
    }

    err := os.Rename(partial, final)
    return final, err
}
```

Follow what happens if `tar` fails, or the disk fills up. The function returns
an error, `defer` removes the partial file, and no file ending in `.tgz` ever
appears. Requirement 3 is met by three lines.

Look at the `tar` line, too. Three Go values go into it, and any of them could
contain spaces. It needed no thought.

## Throwing away the old ones

```
func prune(opts Options) []string {
    name := filepath.Base(filepath.Abs(opts.Source))
    snaps := glob(filepath.Join(opts.Dest, name + "-????????-??????.tgz"))
    if len(snaps) <= opts.Keep {
        return []string{}
    }

    old := snaps[:len(snaps)-opts.Keep]
    rm {old}
    return old
}
```

The date is written year first, so alphabetical order is also the order of
age. `glob` returns names in alphabetical order, and the ones to remove are at
the front: everything but the last `Keep`. `rm {old}` hands them all to a
single `rm`.

The pattern deserves a second look. The obvious one is `name + "-*.tgz"`, and
it hides a nasty mistake. Snapshots of a directory called `notes-old` are
named `notes-old-20260812-090000.tgz`, and `notes-*.tgz` matches those as
well. Pruning `notes` would delete another directory's backups. With one `?`
for each digit, only a date fits.

Whenever a script deletes by pattern, ask what else the pattern matches.

## The main part

With the functions in place, the rest reads almost like the list we began
with.

```
opts, err := parseArgs(args())
if err != nil {
    println("snap:", err)
    println("usage: snap.grsh [-keep N] [-to DIR] DIRECTORY")
    exit 2
}

mkdir -p {opts.Dest}
if !ok() {
    exit 1
}

path, err := snapshot(opts)
if err != nil {
    println("snap:", err)
    exit 1
}

size := fields($(du -h {path}))[0]
fmt.Printf("wrote %s (%s)\n", path, size)

for _, old := range prune(opts) {
    fmt.Println("removed", old)
}
```

Status 2 means *you asked for something I don't understand*, and 1 means *I
tried and failed*. That is a common convention, and it lets `cron` or another
script tell the two apart. `mkdir` prints its own complaint if it fails, so
the script adds nothing and leaves.

## Trying it out

```console
$ grsh snap.grsh -keep 2 notes
wrote /Users/ada/snaps/notes-20261222-103135.tgz (4.0K)
$ sleep 1; grsh snap.grsh -keep 2 notes
wrote /Users/ada/snaps/notes-20261222-103137.tgz (4.0K)
$ sleep 1; grsh snap.grsh -keep 2 notes
wrote /Users/ada/snaps/notes-20261222-103138.tgz (4.0K)
removed /Users/ada/snaps/notes-20261222-103135.tgz
$ ls ~/snaps
notes-20261222-103137.tgz
notes-20261222-103138.tgz
```

On the third run the first snapshot goes. The `sleep` is only there because
two snapshots within the same second would get the same name.

And the ways it can go wrong:

```console
$ grsh snap.grsh; echo "status $?"
snap: which directory?
usage: snap.grsh [-keep N] [-to DIR] DIRECTORY
status 2
$ grsh snap.grsh -keep none notes; echo "status $?"
snap: -keep needs a number above 0, not "none"
usage: snap.grsh [-keep N] [-to DIR] DIRECTORY
status 2
$ grsh snap.grsh nosuch; echo "status $?"
snap: nosuch does not exist
usage: snap.grsh [-keep N] [-to DIR] DIRECTORY
status 2
```

Do try the failures when you write a tool like this. They are the part that
nobody tests, and the part you will meet at three in the morning.

## Looking back

The program is about 130 lines long, comments included. Commands do the heavy
work in five or six of them, and look just as they would on the command line.
The rest is ordinary Go: a record, three functions, and errors passed upwards
until somebody deals with them.

None of the lines are there to protect a filename from the language. That was
the promise in chapter 2, and this is what it comes to in practice.

## Try it

1. Add a `-n` flag which says what would be removed, and removes nothing.
2. Two snapshots in the same second overwrite each other. How would you
   prevent that?

<details>
<summary>Answers</summary>

1. Add `DryRun bool` to `Options`, and a case to the `switch`:

   ```
   case arg == "-n":
       opts.DryRun = true
   ```

   It has to come before the case that refuses unknown flags. Then, in
   `prune`:

   ```
   if !opts.DryRun {
       rm {old}
   }
   ```

2. The simplest way is to refuse. In `snapshot`, once `final` is known:

   ```
   if exists(final) {
       return "", fmt.Errorf("%s already exists", final)
   }
   ```

</details>

---

Previous: [Several things at once](15-several-things-at-once.md) ·
Next: [How grsh works](17-how-grsh-works.md)
