# 1. The script that grew

Most shell scripts begin as a command that was too useful to type twice.

Suppose you look after a small web server. It writes a line to `access.log`
for every request, and one morning you want to know how many of them failed.
A failed request has the status code 500, so you type this:

```bash
grep -c ' 500 ' access.log
```
```text
17
```

It is hard to imagine a better tool for the job. One line, no setup, and the
answer is there before you have lifted your finger. This is what the shell is
for: starting programs, and joining them together.

The next morning you want the total as well, so you save three lines in a
file.

```bash
errs=$(grep -c ' 500 ' access.log)
total=$(grep -c . access.log)
echo "$errs of $total requests failed"
```
```text
17 of 120 requests failed
```

Still good. Now watch it grow.

## A percentage

Seventeen of 120 is hard to judge at a glance. A percentage would be kinder.

```bash
errs=17
total=120
echo "$((errs / total * 100))%"
```
```text
0%
```

Bash only has whole numbers. 17 / 120 is 0, and 0 times 100 is still 0. You
can multiply first and get 14, or start another program to do the division
and get 14.2. Either works, once you have noticed.

## A list of files

Then somebody asks for a script that walks a folder of photos.

```bash
for photo in $(ls photos); do
  echo "found: $photo"
done
```
```text
found: beach
found: day.JPG
found: dog.JPG
found: sunset
found: at
found: the
found: pier.JPG
```

There are three photos in that folder. One is called `beach day.JPG`, and
bash has cut it in two, because bash splits text at spaces unless you tell it
not to. You learn to write `for photo in photos/*` instead, and to put double
quotes around `"$photo"` everywhere you use it. Forget them once and the
script works for months, until the first file with a space in its name.

## A counter

You would like to do something with each failing line, and count as you go.

```bash
failed=0
grep ' 500 ' access.log | while read -r line; do
  failed=$((failed + 1))
done
echo "failed: $failed"
```
```text
failed: 0
```

The loop ran 17 times and counted correctly. But the right-hand side of a
pipe runs in a copy of the shell, and when the copy finished, its `failed`
went with it. The one you print was never touched.

## Some safety

By now the script matters to somebody, so you add `set -e`, which is supposed
to stop it at the first error.

```bash
set -e

deploy() {
  local version=$(cat version.txt)
  echo "deploying version '$version'"
}

deploy
```
```text
cat: version.txt: No such file or directory
deploying version ''
```

There is no `version.txt`. `cat` failed, and the script deployed anyway. The
status that `set -e` looked at was the status of `local`, which succeeded in
making a variable.

## What went wrong here

None of these are bugs in bash. Each one is documented, and an experienced
hand avoids all four without thinking. That is rather the point: what the
experienced hand has learned is not how to count or divide, but where the
ground is soft.

The four have something in common. In bash, everything is text. A number is
text that arithmetic happens to accept. A list is text with spaces in it. A
filename is text that may be cut up, depending on the quotes around it. When
your data is one word on one line, that is a wonderful simplification. When
it has any shape at all, you spend your effort protecting the shape from the
language.

## So use a real language?

That is the usual advice, and it is sound: once a script has loops and
arithmetic, rewrite it in a proper programming language. Go, say. Lists are
lists, numbers are numbers, and errors are values you can see.

Here is the Go for `grep ' 500 ' access.log | wc -l`:

```go
grep := exec.Command("grep", " 500 ", "access.log")
wc := exec.Command("wc", "-l")

pipe, err := grep.StdoutPipe()
if err != nil {
	log.Fatal(err)
}
wc.Stdin = pipe

var out bytes.Buffer
wc.Stdout = &out

if err := wc.Start(); err != nil {
	log.Fatal(err)
}
if err := grep.Run(); err != nil {
	log.Fatal(err)
}
if err := wc.Wait(); err != nil {
	log.Fatal(err)
}
fmt.Println(strings.TrimSpace(out.String()))
```

Nothing here is wrong either. But the thing you wanted to say, *grep this and
count it*, was one line, and now you have to look for it. Most languages have
some shorter way than this, a helper or a library. In all of them, though, a
command is a guest: a list of strings handed to a function.

And real scripts are mostly commands. They call `git` and `tar` and `ssh` and
`docker`, with a little logic in between.

## The gap

So there are two good tools with a gap between them.

| | starting programs | working with data |
|---|---|---|
| bash | effortless | treacherous |
| Go | laborious | effortless |

A three-line script belongs firmly to bash, and a three-thousand-line program
to Go. The trouble is the script of thirty lines, or of three hundred. It is
too tangled for one and too full of commands for the other, and most of the
scripts that people actually maintain live right there.

grsh is an attempt to fill that gap. It does so without inventing a new
language, because both halves of the answer already exist.

---

Next: [Two languages in one file](02-two-languages-in-one-file.md)
