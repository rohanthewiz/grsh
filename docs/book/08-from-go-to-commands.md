# 8. From Go to commands

`$(...)` carries a command's output into Go. Curly braces go the other way:
`{...}` in a command puts a Go value there.

```console
grsh ~/grsh-book> who := "Ada"
grsh ~/grsh-book> echo hello, {who}
hello, Ada
```

Anything that has a value can go between the braces: a variable, a sum, a
function call.

```console
grsh ~/grsh-book> echo there are {24 * 60 * 60} seconds in a day
there are 86400 seconds in a day
grsh ~/grsh-book> echo {strings.ToUpper(who)} has {len(who)} letters
ADA has 3 letters
```

It works inside double quotes and in the middle of a word. Inside single
quotes, as always, nothing is touched.

```console
grsh ~/grsh-book> echo "backup-{who}.tgz" 'backup-{who}.tgz' backup-{who}.tgz
backup-Ada.tgz backup-{who}.tgz backup-Ada.tgz
```

## One value, one word

Here is the rule to remember: **a string between braces becomes exactly one
argument.** It doesn't matter what is in it.

```console
grsh ~/grsh-book> odd := "two words; and a $HOME and a *"
grsh ~/grsh-book> printf '[%s]\n' {odd}
[two words; and a $HOME and a *]
```

One pair of brackets, so it was one argument. The spaces didn't split it, the
semicolon didn't end the command, and the `$` and `*` meant nothing. In bash
you get this by quoting carefully. Here it is what happens anyway.

So the photos from chapter 1, with spaces in their names, are no trouble. Say
you would like their names in lower case, with dashes.

```console
grsh ~/grsh-book> for _, f := range glob("photos/*.JPG") {
              ...   name := strings.ToLower(filepath.Base(f))
              ...   name = strings.ReplaceAll(name, " ", "-")
              ...   mv {f} photos/{name}
              ... }
grsh ~/grsh-book> ls photos
beach-day.jpg           dog.jpg                 sunset-at-the-pier.jpg
```

`glob` expands a pattern the way the command line does, and returns the names
as a slice. `filepath.Base` takes the directory off the front.

This little loop shows what grsh is for. The text work is done in Go, where
it is easy. The `mv` is done by `mv`. Neither gets in the other's way.

## A slice becomes several words

If a string is one argument, how do you pass several? With a slice. Each
item becomes one argument of its own.

```console
grsh ~/grsh-book> todo := []string{"notes/tuesday.md", "notes/wednesday.md"}
grsh ~/grsh-book> grep TODO {todo}
notes/tuesday.md:- TODO write the tests
notes/wednesday.md:- TODO call the bank
notes/wednesday.md:- TODO book the train
```

This makes it easy to build up a command from pieces. Start with a slice of
options, add to it as needed, and hand it over.

```console
grsh ~/grsh-book> flags := []string{"-c"}
grsh ~/grsh-book> ignoreCase := true
grsh ~/grsh-book> if ignoreCase {
              ...   flags = append(flags, "-i")
              ... }
grsh ~/grsh-book> grep {flags} todo {todo}
notes/tuesday.md:1
notes/wednesday.md:2
```

`append` returns a longer slice, which is why its result is assigned back to
`flags`. An empty slice becomes no arguments at all, so an option that isn't
needed leaves nothing behind.

## Feeding a command

Sometimes the data should go to a command's input and not into its arguments.
`printf` and a pipe will do that. Here Go chooses the lines and `sort` sorts
them.

```console
grsh ~/grsh-book> sizes := []string{}
grsh ~/grsh-book> for _, f := range glob("notes/**/*.md") {
              ...   sizes = append(sizes, fmt.Sprintf("%d %s", len(readFile(f)), f))
              ... }
grsh ~/grsh-book> printf '%s\n' {sizes} | sort -rn
63 notes/wednesday.md
47 notes/monday.md
34 notes/tuesday.md
31 notes/archive/2025.md
```

`printf` repeats its pattern for every argument, so each item lands on a line
of its own. `fmt.Sprintf` is `fmt.Printf`'s quiet sibling. It returns the
text where the other prints it.

## When you want a real brace

Most of the braces you meet in commands need no attention. `{}` is left
alone, so `find -exec` works. A list such as `{jpg,png}` is a list, as in
chapter 4. And single quotes protect everything.

```console
grsh ~/grsh-book> find notes -name 'monday*' -exec wc -l {} \;
       4 notes/monday.md
grsh ~/grsh-book> echo '{"name": "Ada"}'
{"name": "Ada"}
```

For the rest there is a backslash: `\{` is a plain brace.

A larger piece of text can be written as a **heredoc**, which runs from
`<<EOF` to a line that says `EOF`. Braces inside it are plain text, so that
you can paste JSON without a thought. `$NAME` and `$(...)` are still filled
in.

```console
grsh ~/grsh-book> cat <<EOF > config.json
              ... {"user": "$USER", "todos": $(grep -c TODO notes/wednesday.md)}
              ... EOF
grsh ~/grsh-book> cat config.json
{"user": "ada", "todos": 2}
```

If you need Go values in a longer text, build it with `fmt.Sprintf` and save
it with `writeFile`.

## When the command itself is a value

Once in a while you won't know which command to run until the script is
running. `sh` takes a whole command line as a string and runs it. `capture`
does the same, and gives you the output.

```console
grsh ~/grsh-book> tool := iff(len(todo) > 1, "wc -l", "cat")
grsh ~/grsh-book> err := sh(tool + " services.json")
       5 services.json
grsh ~/grsh-book> out, err := capture(tool + " services.json")
grsh ~/grsh-book> ?out
out: string (len 22) = "       5 services.json"
```

Use these sparingly. The string is read as a command line, so spaces and
special characters in it count again, and the protection you had from `{...}`
is gone. If only the *arguments* change, a slice is the better way.

## The bridge in one table

| You have | You want | Write |
|---|---|---|
| a command | its output, in Go | `out := $(cmd)` |
| a command | its output, and whether it worked | `out, err := $(cmd)` |
| a string | one argument | `cmd {s}` |
| a slice of strings | several arguments | `cmd {list}` |
| a slice of strings | a command's input | `printf '%s\n' {list} \| cmd` |
| a whole command line in a string | to run it | `sh(line)` |

## Try it

1. Copy each Markdown file in `notes` to a file of the same name with
   `draft-` in front, in the same directory.
2. Make a slice with the names of all the notes that contain `TODO`, then
   show how many lines each has, using a single `wc`.

<details>
<summary>Answers</summary>

```console
grsh ~/grsh-book> for _, f := range glob("notes/*.md") {
              ...   cp {f} notes/draft-{filepath.Base(f)}
              ... }
grsh ~/grsh-book> ls notes
archive                 draft-monday.md         draft-tuesday.md        draft-wednesday.md      monday.md               tuesday.md              wednesday.md
grsh ~/grsh-book> unfinished := lines($(grep -l TODO notes/monday.md notes/tuesday.md notes/wednesday.md))
grsh ~/grsh-book> wc -l {unfinished}
       3 notes/tuesday.md
       5 notes/wednesday.md
       8 total
```

`grep -l` prints the names of the files that match, and leaves out the lines.

</details>

---

Previous: [From commands to Go](07-from-commands-to-go.md) ·
Next: [When things go wrong](09-when-things-go-wrong.md)
