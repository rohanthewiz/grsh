# Appendix: the cheat sheet

## Running

| | |
|---|---|
| `grsh` | the prompt |
| `grsh file.grsh a b` | run a script with arguments |
| `grsh -c '...'` | run one line |
| `grsh --plan file.grsh` | print what it would do, and do nothing |
| `grsh -x file.grsh` | print each command before it runs |
| `grsh --journal file.grsh` | record what it does |
| `grsh runs`, `grsh runs show` | the recorded runs, and what the last one did |
| `grsh resume file.grsh` | go on with it after a failure, from the command that failed |
| `grsh abandon file.grsh` | run its waiting `defer`s instead |
| `grsh --explain file.grsh` | show which language each line is |
| `grsh --debug file.grsh` | show errors in full |
| `grsh tutor` | the interactive tutorial |

## Which language is this line?

The first rule that fits decides.

1. Empty, or starts with `#` or `//`: a comment.
2. Starts with `sh `: a command.
3. Starts with a Go word (`if`, `for`, `func`, `var`, …) or with `(` `{` `}`:
   Go.
4. Contains `:=` outside quotes: Go.
5. Starts with a known name used as Go uses it (`x =`, `x++`, `f(`, `x.y`,
   `fmt.`): Go.
6. Anything else: a command.

## The bridge

| | |
|---|---|
| `out := $(cmd)` | output of a command, as a string |
| `out, err := $(cmd)` | the same, and whether it worked |
| `cmd {x}` | a value as one argument |
| `cmd {list}` | a slice as several arguments |
| `printf '%s\n' {list} \| cmd` | a slice as input |
| `sh(line)`, `capture(line)` | run a command held in a string |

## Go in brief

```grsh
name := "Ada"                       // a new variable
name = "Grace"                      // changing it
langs := []string{"go", "bash"}     // a slice
langs = append(langs, "awk")
age := map[string]int{"go": 17}     // a map
age["bash"] = 37

type Point struct {                 // a struct
    X int
    Y int
}

func (p Point) Sum() int {          // a method
    return p.X + p.Y
}

func half(n int) (int, error) {     // a function that can fail
    if n%2 != 0 {
        return 0, fmt.Errorf("%d is odd", n)
    }
    return n / 2, nil
}

for i, lang := range langs {        // over a slice, or a map
    fmt.Println(i, lang)
}
for i := range 2 {                  // a number of times
    fmt.Println("again", i)
}

p := Point{X: 1, Y: 2}
fmt.Println(name, p.Sum(), iff(p.X > p.Y, "wide", "tall"))

n, err := half(7)
if err != nil {
    fmt.Println("no luck:", err)
}
```
```text
0 go
1 bash
2 awk
again 0
again 1
Grace 3 tall
no luck: 7 is odd
```

## When things fail

| | |
|---|---|
| `ok()`, `status()`, `$?` | how the last command did |
| `x := f()` | stops the script on an error |
| `x, err := f()` | hands you the error |
| `_ = f()` | ignores it |
| `errexit(true)`, `pipefail(true)` | make commands strict |
| `xtrace(true)` | print each command before it runs |
| `defer func() { … }()` | tidy up, whatever happens |
| `exit 2` | leave, with a status |

## At the prompt

| | |
|---|---|
| `?name` | look at a variable |
| `type name` | what would this run? |
| Tab | complete |
| → | accept the grey suggestion |
| ↑, Ctrl+R | earlier lines, and searching them |
| Ctrl+C | stop everything, or drop this line |
| Ctrl+Z, `bg`, `fg` | suspend, continue behind, bring back |
| `cmd &`, `jobs`, `wait %1`, `kill %1` | background jobs |
| `session save 5 file.grsh` | keep the last 5 entries as a script |

---

Back to the [contents](README.md)
