# 7. From commands to Go

You now have a shell and a programming language at the same prompt. The next
two chapters connect them. This one is about getting information *out* of a
command, and chapter 8 is about putting it *in*.

## Catching the output

In a Go line, `$(...)` runs a command and gives you what it printed.

```console
grsh ~/grsh-book> first := $(head -1 access.log)
grsh ~/grsh-book> ?first
first: string (len 66) = "10.0.0.1 - - [12/Aug/2026:08:00:00 +0000] \"GET / HTTP/1.1\" 200 120"
```

The result is a string. The line ending has been removed from the end of it,
which is nearly always what you want. Whatever fits on a command line fits
between the parentheses, pipes included.

```console
grsh ~/grsh-book> busiest := $(awk '{print $1}' access.log | sort | uniq -c | sort -rn | head -1)
grsh ~/grsh-book> ?busiest
busiest: string (len 13) = "  14 10.0.0.3"
```

The whole `$(...)` has to be on one line.

## It is text, even when it looks like a number

Commands print text, so text is what you get. This matters as soon as you try
to count with it.

```console
grsh ~/grsh-book> missing := $(grep -c ' 404 ' access.log)
grsh ~/grsh-book> fmt.Println(missing + missing)
99
```

Nine and nine is 99, if they are strings. To get a number, convert it. The
function has an odd name with a long history: `Atoi`, for *ASCII to integer*.

```console
grsh ~/grsh-book> n := strconv.Atoi(missing)
grsh ~/grsh-book> fmt.Println(n + n)
18
```

## Taking text apart

Two small functions do most of the work. `lines` cuts text into lines, and
`fields` cuts it at the spaces. Both give you a slice, and `len` tells you how
long a slice is.

```console
grsh ~/grsh-book> notes := lines($(ls notes))
grsh ~/grsh-book> ?notes
notes: []string (len 4) [
    0: "archive"
    1: "monday.md"
    2: "tuesday.md"
    3: "wednesday.md"
]
grsh ~/grsh-book> fmt.Println(len(notes))
4
```

Square brackets pick out one item. Counting starts at 0.

```console
grsh ~/grsh-book> parts := fields(first)
grsh ~/grsh-book> fmt.Println(parts[0], "asked for", parts[6], "and got", parts[8])
10.0.0.1 asked for / and got 200
```

This is what `awk '{print $1}'` does, except that `awk` counts from 1 and Go
from 0.

A nice consequence is that counting lines needs no `wc` and no conversion.

```console
grsh ~/grsh-book> errs := len(lines($(grep ' 500 ' access.log)))
grsh ~/grsh-book> ?errs
errs: int = 17
```

`errs` is an `int` from the start. When `grep` finds nothing, `lines` gives
an empty slice, and the answer is 0.

## Files without `cat`

If the text you want is already in a file, you don't need a command to read
it. `readFile` returns the whole file as a string.

```console
grsh ~/grsh-book> total := len(lines(readFile("access.log")))
grsh ~/grsh-book> fmt.Printf("%d of %d\n", errs, total)
17 of 120
```

## Going through it line by line

In chapter 1, bash lost count because its loop ran in a copy of the shell.
There is no copy here, so there is nothing to lose.

```console
grsh ~/grsh-book> failed := 0
grsh ~/grsh-book> for _, line := range lines($(grep ' 500 ' access.log)) {
              ...   if strings.Contains(line, "/api/") {
              ...     failed++
              ...   }
              ... }
grsh ~/grsh-book> fmt.Println("failed API requests:", failed)
failed API requests: 7
```

With a **map** you can count many things at once. A map is a table that you
look things up in: this one goes from a string, the status code, to an int,
how often it occurred.

```console
grsh ~/grsh-book> counts := map[string]int{}
grsh ~/grsh-book> for _, line := range lines(readFile("access.log")) {
              ...   code := fields(line)[8]
              ...   counts[code]++
              ... }
grsh ~/grsh-book> ?counts
counts: map[string]int (len 5) {
  "200": 77
  "301": 8
  "304": 9
  "404": 9
  "500": 17
}
```

A key that isn't in the map yet counts as 0, so `counts[code]++` needs no
preparation. Compare this with the `awk | sort | uniq -c` from chapter 4. For
a quick look, the pipeline is shorter. When you want to *do* something with
the numbers, the map has them ready.

```console
grsh ~/grsh-book> fmt.Println(counts["404"] + counts["500"], "requests went wrong")
26 requests went wrong
```

## Did it work?

A command can fail, and `$(...)` doesn't make a fuss when it does. You simply
get whatever was printed, which may be nothing. If you want to know, ask for
a second value.

```console
grsh ~/grsh-book> out, err := $(grep teapot access.log)
grsh ~/grsh-book [1]> if err != nil {
                  ...   fmt.Println("no teapots:", err)
                  ... }
no teapots: command failed
```

`err` is `nil`, Go's word for *nothing*, when the command succeeded. This
two-value pattern runs all through Go, and chapter 9 is devoted to it.

Only the ordinary output is caught. Error messages still go to the screen,
where you can see them. If you want them in the string as well, send them
there with `2>&1`, as you would in bash.

## Quote your slashes

There is one trap to know about. A line with `:=` in it is Go, and in Go the
characters `//` and `/*` begin a comment. At present grsh sees them that way
even inside `$(...)`, so half of your command disappears.

```grsh
page := $(echo https://example.com/)
```
```text
grsh: example.grsh:1: incomplete Go statement at end of script
```

At the prompt you would see `...` instead, because grsh is waiting for the
closing parenthesis. Quotes put it right:

```grsh
page := $(echo "https://example.com/")
fmt.Println(page)
```
```text
https://example.com/
```

A pattern like `notes/*.md` has the same trouble, and quotes would stop it
from being a pattern. Use `glob("notes/*.md")` there, which you will meet in
the next chapter. None of this applies to ordinary command lines, only to
`$(...)` in Go.

## In a function

When a function's job is to return some command's output, catch it in a
variable first and return the variable.

```console
grsh ~/grsh-book> func newest(dir string) string {
              ...   name := $(ls -t {dir} | head -1)
              ...   return name
              ... }
```

The `{dir}` puts a Go value into the command. It is the other half of the
bridge, and it comes next.

## Try it

1. How many *different* addresses appear in the log? Use a map.
2. Print the paths of all the requests that got a 404.

<details>
<summary>Answers</summary>

```console
grsh ~/grsh-book> seen := map[string]bool{}
grsh ~/grsh-book> for _, line := range lines(readFile("access.log")) {
              ...   seen[fields(line)[0]] = true
              ... }
grsh ~/grsh-book> fmt.Println(len(seen))
9
grsh ~/grsh-book> for _, line := range lines($(grep ' 404 ' access.log)) {
              ...   fmt.Println(fields(line)[6])
              ... }
/api/users
/
/static/app.js
/health
/api/orders
/api/users
/
/static/app.js
/health
```

</details>

---

Previous: [Which language is this line?](06-which-language-is-this-line.md) ·
Next: [From Go to commands](08-from-go-to-commands.md)
