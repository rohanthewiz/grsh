# 11. Giving data a shape

In chapter 1 the trouble started when data stopped being one word on one
line. This chapter is about data with a shape: lists, tables and records. It
is the part of grsh that is most unlike a shell.

If you know Go, read the last section and move on.

## Lists

You have met slices already. Here are the rest of the moves.

```grsh
services := []string{"web", "api", "worker", "db"}

fmt.Println(services[0], "is first")
fmt.Println(services[len(services)-1], "is last")
fmt.Println(services[1:3], "are in the middle")
fmt.Println(services[:2], "are the first two")

services = append(services, "cache")
sort.Strings(services)
fmt.Println(strings.Join(services, ", "))
```
```text
web is first
db is last
[api worker] are in the middle
[web api] are the first two
api, cache, db, web, worker
```

`services[1:3]` starts at position 1 and stops *before* position 3. Leaving
out a number means *from the beginning* or *to the end*.

## Tables

A map connects keys to values.

```grsh
ports := map[string]int{
    "web": 3000,
    "api": 8080,
}
ports["db"] = 5432

fmt.Println("api listens on", ports["api"])

port, found := ports["cache"]
fmt.Println(port, found)

delete(ports, "web")
for name, port := range ports {
    fmt.Println(name, port)
}
```
```text
api listens on 8080
0 false
api 8080
db 5432
```

Asking for a key that isn't there gives the zero value: 0 for a number, `""`
for a string. When you need to tell *zero* from *absent*, take the second
value.

If you know Go, you may be surprised that the loop came out in alphabetical
order. In Go the order is random. In grsh it is sorted, so that a script
prints the same thing each time you run it.

## Records

A **struct** holds several values that belong together, each with a name.

```grsh
type Service struct {
    Name string
    Port int
}

api := Service{Name: "api", Port: 8080}
api.Port = 9090
echo "{api.Name} is on port {api.Port}"

all := []Service{
    {"web", 3000},
    {"worker", 9100},
}
all = append(all, api)
for _, s := range all {
    fmt.Printf("%-8s %d\n", s.Name, s.Port)
}
```
```text
api is on port 9090
web      3000
worker   9100
api      9090
```

`type` describes the shape once, and from then on `Service` is a type like
`string` or `int`. You can have slices of them, maps of them, and functions
that accept and return them. In `Printf`, `%-8s` means *text, padded to eight
columns*.

A misspelled field is caught, and not quietly created:

```grsh
type Service struct {
    Name string
    Port int
}

api := Service{Name: "api", Port: 8080}
fmt.Println(api.Prot)
```
```text
grsh: example.grsh:7:13: unknown field Prot in Service
```

## Records that can do things

A function can belong to a type. It is then called a **method**, and you call
it with a dot.

```grsh
type Service struct {
    Name string
    Port int
}

func (s Service) URL() string {
    return fmt.Sprintf("http://localhost:%d/", s.Port)
}

api := Service{"api", 8080}
echo "opening {api.URL()}"
```
```text
opening http://localhost:8080/
```

The `(s Service)` in front of the name says whose method it is, and gives the
service a name to use inside.

## Copies and originals

When you assign a struct, or pass it to a function, you get a copy. Often
that is what you want. When you mean *that very one*, you want a **pointer**.

```grsh
type Counter struct {
    Count int
}

func (c *Counter) Add(n int) {
    c.Count += n
}

original := Counter{}
copied := original
shared := &original

original.Add(5)
fmt.Println(original.Count, copied.Count, shared.Count)
```
```text
5 0 5
```

`&original` makes a pointer to `original`, and the type of such a pointer is
written `*Counter`. `copied` went its own way. `shared` is another way of
reaching the same counter, so it sees the change.

`Add` is declared on `*Counter`, with the star, because it has to change the
counter it is called on. Without the star it would add 5 to a copy and throw
the copy away.

That is as much about pointers as most scripts ever need.

## Putting it together

`report.grsh` told us that 14.2% of requests failed. The obvious next
question is *which ones*. This script answers it by keeping one record for
each path. Save it as `paths.grsh`, or take it from
[`examples`](examples/paths.grsh):

```grsh
#!/usr/bin/env grsh

# paths: which paths in a web server log fail most often?
#
#   paths.grsh [FILE]       FILE is access.log unless you name another

type Stats struct {
    Path   string
    Hits   int
    Failed int
}

func (s Stats) Rate() float64 {
    return 100 * float64(s.Failed) / float64(s.Hits)
}

// tally reads a log and returns one Stats per path. The map holds pointers
// so that a count can be raised in place: byPath[path].Hits++ changes the
// one Stats that belongs to that path.
func tally(file string) map[string]*Stats {
    byPath := map[string]*Stats{}
    for _, line := range lines(readFile(file)) {
        parts := fields(line)
        path, code := parts[6], parts[8]

        if byPath[path] == nil {
            byPath[path] = &Stats{Path: path}
        }
        byPath[path].Hits++
        if code == "500" {
            byPath[path].Failed++
        }
    }
    return byPath
}

file := "access.log"
if len(args()) > 0 {
    file = args()[0]
}

rows := []string{}
for _, s := range tally(file) {
    rows = append(rows, fmt.Sprintf("%5.1f%%  %2d of %2d  %s", s.Rate(), s.Failed, s.Hits, s.Path))
}

# Worst first. The rows start with a number, so sort already knows how.
printf '%s\n' {rows} | sort -rn
```

```console
$ grsh paths.grsh
 16.7%   4 of 24  /static/app.js
 16.7%   4 of 24  /health
 16.7%   4 of 24  /api/orders
 12.5%   3 of 24  /api/users
  8.3%   2 of 24  /
```

Take a moment over three things.

**The map holds pointers.** What you look up in a map is a copy, so
`byPath[path].Hits++` on a plain `Stats` would change something you are about
to lose. Go refuses to do it, and so does grsh:

```grsh
type Stats struct {
    Hits int
}

byPath := map[string]Stats{"/": {Hits: 1}}
byPath["/"].Hits++
```
```text
grsh: example.grsh:6:1: cannot assign to struct field byPath["/"].Hits in map
```

With a map of `*Stats`, the lookup leads to the one real record.

**Records are created when first needed.** A path that isn't in the map gives
`nil`, meaning no record yet, and that is the signal to make one.

**`sort` does the sorting.** Go has ways of sorting records, but none of them
is as short as a pipe. You have a whole shell at your disposal, so use it.
Each row starts with the number that matters, and `sort -rn` does the rest.

That last one is a habit worth having. Whenever you find yourself writing
something that a command already does well, hand the work over.

## Try it

1. Change `paths.grsh` to count failures by address instead of by path.
2. Add a method `Worrying` to `Stats` that says whether more than 10% of a
   path's requests failed, and show only the paths for which it is true.

<details>
<summary>Answers</summary>

1. The address is the first field, so use `parts[0]` where the script has
   `parts[6]`.
2. The method:

   ```
   func (s Stats) Worrying() bool {
       return s.Rate() > 10
   }
   ```

   Then, at the top of the loop that builds the rows:

   ```
   if !s.Worrying() {
       continue
   }
   ```

   `continue` skips the rest of this turn of the loop, so `/`, at 8.3%, drops
   off the list.

</details>

---

Previous: [Your first script](10-your-first-script.md) ·
Next: [The toolbox](12-the-toolbox.md)
