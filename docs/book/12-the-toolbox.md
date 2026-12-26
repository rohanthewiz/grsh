# 12. The toolbox

grsh comes with two sets of tools for its Go half: a few short helpers made
for scripts, and a selection from Go's standard library. Everything is ready
to use without importing anything. This chapter is a tour. Skim it now, and
come back when you need something.

## The helpers

You have met most of these.

| Helper | What it does |
|---|---|
| `lines(s)`, `fields(s)`, `trim(s)` | cut text into lines, into words, or trim its ends |
| `glob(pattern)` | filenames that match, as a slice |
| `exists(path)` | is there such a file or directory? |
| `readFile(path)` | a whole file, as a string |
| `writeFile(path, s)`, `appendFile(path, s)` | write a file, or add to its end |
| `readLine(prompt)` | one line of input |
| `args()` | the script's arguments |
| `env(name)`, `setenv(name, value)` | read or set an environment variable |
| `cd(dir)`, `pwd()` | change directory, or ask which one it is |
| `ok()`, `status()` | how the last command did |
| `errexit(true)`, `pipefail(true)` | be strict about failures |
| `xtrace(true)` | print each command before it runs |
| `sh(line)`, `capture(line)` | run a command line held in a string |
| `iff(condition, a, b)` | choose between two values |

One thing to know about paths: `~` means your home directory in a *command*,
and nothing special in a Go string. In Go, write `env("HOME") + "/notes"`.

## The packages

| Package | For |
|---|---|
| `fmt` | printing and formatting |
| `strings` | searching, splitting, replacing |
| `strconv` | turning text into numbers and back |
| `filepath` | taking paths apart and joining them |
| `time` | dates, durations, sleeping |
| `regexp` | regular expressions |
| `json` | reading and writing JSON |
| `sort`, `math` | sorting slices, arithmetic |
| `os` | files, directories, the process |
| `errors`, `serr` | making and wrapping errors |
| `logger` | log messages with details attached |

These are Go's own packages, apart from the last two, so
[Go's documentation](https://pkg.go.dev/std) describes them. grsh offers a
selection from each, not the whole thing. You will find out quickly if
something is missing:

```grsh
sort.Slice([]int{3, 1, 2}, nil)
```
```text
grsh: example.grsh:1:1: sort.Slice is not in the grsh registry
```

At the prompt, type a package's name and a dot, then press Tab to see what is
there. The rest of this chapter looks at the tools you are most likely to
want.

## Paths

```grsh
photo := "photos/beach day.JPG"

fmt.Println(filepath.Dir(photo))
fmt.Println(filepath.Base(photo))
fmt.Println(filepath.Ext(photo))
fmt.Println(strings.TrimSuffix(filepath.Base(photo), filepath.Ext(photo)))
fmt.Println(filepath.Join("backups", "2026", filepath.Base(photo)))
```
```text
photos
beach day.JPG
.JPG
beach day
backups/2026/beach day.JPG
```

These do the work of bash's `${path##*/}` and `${path%.*}`, and you can still
read them a month later.

## Text

```grsh
setting := "port = 8080  # the default"

setting, _, _ = strings.Cut(setting, "#")
key, value, found := strings.Cut(setting, "=")
fmt.Println(found, trim(key), trim(value))

fmt.Println(strings.HasPrefix("notes/monday.md", "notes/"))
fmt.Println(strings.Split("a,b,c", ","))
fmt.Println(strings.Repeat("-", 20))
```
```text
true port 8080
true
[a b c]
--------------------
```

`strings.Cut` splits text at the first place a separator occurs. It returns
the part before, the part after, and whether it found the separator at all.

For anything more intricate there are regular expressions. Write them between
backquotes, where a backslash is only a backslash.

```grsh
task := regexp.MustCompile(`TODO (\w+) (.*)`)

for _, f := range glob("notes/*.md") {
    for _, line := range lines(readFile(f)) {
        m := task.FindStringSubmatch(line)
        if m == nil {
            continue
        }
        fmt.Printf("%s: %s, namely %s\n", filepath.Base(f), m[1], m[2])
    }
}
```
```text
tuesday.md: write, namely the tests
wednesday.md: call, namely the bank
wednesday.md: book, namely the train
```

The result is `nil` if the line doesn't match. Otherwise `m[0]` is the whole
match and `m[1]`, `m[2]` and so on are the parts in parentheses.

## Dates and times

```grsh
day := time.Parse("2006-01-02", "2026-08-12")

fmt.Println(day.Weekday())
fmt.Println(day.Format("2 January 2006"))

nextWeek := day.Add(7 * 24 * time.Hour)
fmt.Println(nextWeek.Format(time.DateOnly))

started := time.Now()
sleep 1
if time.Since(started) > 500 * time.Millisecond {
    echo "that took a while"
}
```
```text
Wednesday
12 August 2026
2026-08-19
that took a while
```

Go describes date formats by example. Instead of codes like `%Y-%m-%d`, you
show how one particular moment should look: 2 January 2006, at 15:04:05. It
seems odd for a day, and then it is easier to remember.

For today's date in a filename, use `time.Now().Format("2006-01-02")`.

## JSON

`json.Parse` turns JSON text into Go values. It can't know in advance what
shape they will have, so you have to say what you expect at each step.
`services.json` holds a list of objects:

```grsh
type Service struct {
    Name   string
    Port   int
    Errors int
}

func load(path string) []Service {
    all := []Service{}
    for _, item := range json.Parse(readFile(path)).([]any) {
        m := item.(map[string]any)
        all = append(all, Service{
            Name:   m["name"].(string),
            Port:   int(m["port"].(float64)),
            Errors: int(m["errors"].(float64)),
        })
    }
    return all
}

for _, s := range load("services.json") {
    if s.Errors > 0 {
        fmt.Printf("%s on port %d: %d errors\n", s.Name, s.Port, s.Errors)
    }
}
```
```text
api on port 8080: 3 errors
worker on port 9100: 7 errors
```

`any` is Go's word for *a value of whatever type*, and `x.(string)` says *I
expect this to be a string*. If you are wrong, the script stops there. JSON
has only one kind of number, which arrives as a `float64`, hence the
conversions.

It pays to do this once, at the edge, in a function like `load`. The rest of
the script then works with plain records.

Going the other way, build a map and hand it over.

```grsh
summary := map[string]any{
    "file":   "access.log",
    "failed": 17,
    "codes":  []int{404, 500},
}
fmt.Println(json.Marshal(summary))
```
```text
{"codes":[404,500],"failed":17,"file":"access.log"}
```

Your own structs work as well, alone or in a slice.

```grsh
type Service struct {
    Name   string
    Port   int
    Errors int
}
fmt.Println(json.Marshal(Service{"api", 8080, 3}))
```
```text
{"Name":"api","Port":8080,"Errors":3}
```

Each field keeps the name you gave it, and one that starts with a small letter
is left out, as in Go. When the JSON needs other names, say so in the type,
with a *tag* after the field:

```grsh
type Alert struct {
    Name  string `json:"name"`
    Count int    `json:"count"`
    Note  string `json:"note,omitempty"`
}
fmt.Println(json.Marshal(Alert{Name: "api", Count: 3}))
```
```text
{"name":"api","count":3}
```

`omitempty` leaves a field out when there is nothing in it.

`json.MarshalIndent` does the same with line breaks and indentation.

And don't forget that you are in a shell. If you have
[`jq`](https://jqlang.org), then `$(jq -r '.[].name' services.json)` is hard
to beat.

## When the tool isn't there

There is no HTTP package, no database driver, no image library. You will
rarely miss them, since the shell half has a command for nearly everything:
`curl`, `sqlite3`, `magick`. Let the command do its job, catch what it
prints, and take it from there in Go.

```
code := $(curl -s -o /dev/null -w '%{http_code}' "https://example.com/")
if code != "200" {
    echo "the site answered {code}"
}
```

Mind the two kinds of quote. Either will do for the address, but
`%{http_code}` needs *single* quotes, because inside double quotes grsh would
take `{http_code}` for a Go variable.

## Try it

1. Print the name of each photo in `photos` without its directory or
   extension.
2. The log's timestamps look like `12/Aug/2026:08:00:00`. Which hour had the
   most requests?
3. From `services.json`, print how many services each owner has.

<details>
<summary>Answers</summary>

```grsh
for _, f := range glob("photos/*") {
    fmt.Println(strings.TrimSuffix(filepath.Base(f), filepath.Ext(f)))
}
```
```text
beach day
dog
sunset at the pier
```

```grsh
perHour := map[string]int{}
for _, line := range lines(readFile("access.log")) {
    stamp := fields(line)[3]
    perHour[strings.Split(stamp, ":")[1]]++
}
fmt.Println(perHour)
```
```text
map[08:30 09:30 10:30 11:30]
```

Splitting the timestamp at the colons is enough, with no need to parse the
date. As it turns out, the hours are all the same.

```grsh
perOwner := map[string]int{}
for _, item := range json.Parse(readFile("services.json")).([]any) {
    m := item.(map[string]any)
    perOwner[m["owner"].(string)]++
}
for owner, n := range perOwner {
    fmt.Println(owner, n)
}
```
```text
ada 2
grace 1
```

</details>

---

Previous: [Giving data a shape](11-giving-data-a-shape.md) ·
Next: [Leaving bash behind](13-leaving-bash-behind.md)
