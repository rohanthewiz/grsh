# 13. Leaving bash behind

If you have written bash for years, your fingers will sometimes type it when
you aren't looking. That is fine. grsh recognises most of what they come up
with, and answers with the way to say it here.

```console
grsh ~/grsh-book> echo $((24 * 60))
grsh: arithmetic expansion $((24 * 60)) is not supported; use a Go expression: {24 * 60}
grsh ~/grsh-book [1]> local x=1
grsh: local x=1: command not found — variables are Go: x := 1 declares one in the current block
grsh ~/grsh-book [127]> while read line; do
grsh: while read line: command not found — loops are Go's: for cond { ... }
grsh: do: command not found — loops are Go's: for _, x := range xs { ... } (no "do" or "done")
grsh ~/grsh-book [127]> read name
grsh: read: not a grsh command — reading a line is Go: line, err := readLine("prompt: "); a command's output is x := $(cmd)
grsh ~/grsh-book [127]> [[ -f access.log ]]
grsh: [[ -f access.log ]]: command not found — use test or [ for file and string checks, or a Go condition: if exists("f") { ... }
```

You never have to guess whether something half-worked. It either does what it
does in bash, or it tells you.

This chapter collects the translations in one place, and then uses them on a
real script.

## Phrasebook

**Variables**

| bash | grsh |
|---|---|
| `x=5` | `x := 5` |
| `x=6`, later on | `x = 6` |
| `export X=5` | `export X=5` |
| `x=$(cmd)` | `x := $(cmd)` |
| `"$x"` in a command | `{x}` |
| `$((x + 1))` | `{x + 1}` |
| `${X:-default}` | `iff(env("X") == "", "default", env("X"))` |
| `${#x}` | `len(x)` |
| `${file%.txt}` | `strings.TrimSuffix(file, ".txt")` |
| `${file##*/}` | `filepath.Base(file)` |
| `${x//a/b}` | `strings.ReplaceAll(x, "a", "b")` |

**Decisions and loops**

| bash | grsh |
|---|---|
| `if [[ -f "$f" ]]; then … fi` | `if exists(f) { … }` |
| `if [[ "$a" == "$b" ]]` | `if a == b {` |
| `if (( n > 5 ))` | `if n > 5 {` |
| `if grep -q x f; then` | `grep -q x f`, then `if ok() {` |
| `case "$x" in a) … esac` | `switch x { case "a": … }` |
| `for f in *.md; do … done` | `for _, f := range glob("*.md") { … }` |
| `for i in {1..5}` | `for i := 1; i <= 5; i++ {` |
| `cmd \| while read -r l; do` | `for _, l := range lines($(cmd)) {` |
| `while true; do` | `for {` |

**Lists and tables**

| bash | grsh |
|---|---|
| `a=(x y z)` | `a := []string{"x", "y", "z"}` |
| `a+=(w)` | `a = append(a, "w")` |
| `"${a[@]}"` | `{a}` |
| `${#a[@]}` | `len(a)` |
| `declare -A m` | `m := map[string]string{}` |

**Scripts and functions**

| bash | grsh |
|---|---|
| `f() { local x=$1; … }` | `func f(x string) { … }` |
| `echo "oops" >&2` | `println("oops")`, or the same |
| `set -e` | `errexit(true)` |
| `set -o pipefail` | `pipefail(true)` |
| `set -x` | `xtrace(true)`, or `grsh -x` |
| `trap 'cleanup' EXIT` | `defer cleanup()` |
| `read -p "name? " x` | `x := readLine("name? ")` |
| `eval "$line"` | `sh(line)` |

Some things have no translation, because they aren't there yet: `<<<` and
`<(...)`. A pipe or a temporary file will do for both.

Most of the rest is unchanged. `test` and `[ ... ]` work as they always have,
as do `&&`, `||`, redirection, heredocs, and every program on your system.

## `switch`

One entry in the phrasebook deserves an example, since it is the only piece of
everyday Go that you haven't seen.

```grsh
for _, f := range glob("**/*") {
    switch filepath.Ext(f) {
    case ".md":
        fmt.Println(f, "is a note")
    case ".JPG", ".jpg":
        fmt.Println(f, "is a photo")
    }
}
```
```text
notes/archive/2025.md is a note
notes/monday.md is a note
notes/tuesday.md is a note
notes/wednesday.md is a note
photos/beach day.JPG is a photo
photos/dog.JPG is a photo
photos/sunset at the pier.JPG is a photo
```

There is no `;;` to end a case. Each one stops by itself. With no value after
`switch`, the cases hold conditions, which reads better than a long chain of
`else if`:

```grsh
n := 404
switch {
case n >= 500:
    echo "the server's fault"
case n >= 400:
    echo "the visitor's fault"
default:
    echo "fine"
}
```
```text
the visitor's fault
```

## Moving a script across

Here is a bash script of the careful kind. It moves the notes with nothing
left to do into the archive.

```bash
#!/bin/bash
set -euo pipefail

dir="${1:-notes}"
if [[ ! -d "$dir" ]]; then
  echo "no such directory: $dir" >&2
  exit 1
fi

moved=0
while IFS= read -r -d '' file; do
  if ! grep -q TODO "$file"; then
    mv "$file" "$dir/archive/"
    moved=$((moved + 1))
  fi
done < <(find "$dir" -maxdepth 1 -name '*.md' -print0)

echo "moved $moved"
```

A good part of it is armour. `IFS=`, `-r`, `-d ''`, `-print0` and `< <(...)`
are all there to get filenames through the loop unharmed, and to keep `moved`
from getting lost in a copy of the shell.

In grsh there is nothing to guard against, so the armour comes off.

```grsh
dir := iff(len(args()) > 0, args()[0], "notes")
if !exists(dir) {
    println("no such directory:", dir)
    exit 1
}

moved := 0
for _, file := range glob(dir + "/*.md") {
    grep -q TODO {file}
    if !ok() {
        mv {file} {dir}/archive/
        moved++
    }
}

echo "moved {moved}"
```
```text
moved 1
```

When you move a script of your own across, this order works well:

1. Copy it, and leave the commands alone. They will run as they are.
2. Turn assignments into `:=`, and take the quotes off variables in commands,
   writing `{x}` where it said `"$x"`.
3. Rewrite the `if`s and loops.
4. Look for places where text is being protected or taken apart, and use a
   slice or a function from `strings` instead.
5. Run it. The messages will show you what you missed.

There is no hurry to do any of this. A bash script that works can stay a bash
script, and grsh will run it like any other command. The ones to move are
those you are afraid to touch.

## Try it

Translate this into grsh:

```
count=0
for f in photos/*; do
  name="${f##*/}"
  if [[ "$name" == *" "* ]]; then
    count=$((count + 1))
  fi
done
echo "$count names with spaces"
```

<details>
<summary>Answer</summary>

```grsh
count := 0
for _, f := range glob("photos/*") {
    if strings.Contains(filepath.Base(f), " ") {
        count++
    }
}
echo "{count} names with spaces"
```
```text
2 names with spaces
```

</details>

---

Previous: [The toolbox](12-the-toolbox.md) ·
Next: [Living at the prompt](14-living-at-the-prompt.md)
