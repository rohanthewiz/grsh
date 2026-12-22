# Plan: a README that makes people want to try grsh

*Drafted and carried out 2026-12-22. The text below is the plan as made; what
turned out differently:*

- *The JSON sample builds structs and writes them out. Tagged structs work
  since N-075, so the type assertions are gone.*
- *Samples are fenced as `go`, which GitHub colours well. `bash` reads an
  apostrophe in a comment as an open quote. A `go` fence is not replayed by
  `internal/repl/book_test.go`, so nothing re-runs the README's samples yet.*
- *The parallel sample no longer prints a rounded time. On a busy machine it
  said 2 seconds, not 1.*
- *`docs/TUTORIAL.md` corrects the old README: tabs of the tour no longer take
  turns, each has a process of its own.*
- *The README is about 315 lines, half of them samples and their output.*

## Goal

Someone who lands on the repo should, in this order: see what grsh is, want
it, have it installed, and know where to learn more. Today's README is a
good inventory for somebody who already uses grsh. It has to become a front
door, and the inventory has to live where people look things up.

It should lead readers to the book, *One Prompt, Two Languages*
(`docs/book/`, session `2026-1222-1037-the-grsh-book`).

## What is wrong today

- **One sample, no output.** The bridge, errors, jobs and the prompt are
  described in prose and never shown.
- **Status comes before value.** Line 22 opens an alpha warning, followed by
  about 70 lines of dense feature bullets.
- **Install is near the bottom**, as a `go build` from a clone.
- **The book is one line** in the middle, after the feature list.
- **It repeats LANGUAGE.md**: the classification rules (§1) and the bash
  differences (§8).
- **Two numbers are stale.** It says 40 golden scripts and 47 tutorial
  steps. The tree has 54 and 51.
- **The last paragraph is stale.** It lists the REPL, jobs, heredocs and
  struct methods as v2 targets, and all of them have shipped.

## New outline

| # | Section | Content |
|---|---|---|
| 1 | Title, pitch, hero | One sentence, the hero script, its real output |
| 2 | Picture of the prompt | Colours, ghost text, hint line (see below) |
| 3 | Install | `go install`, then three lines to type |
| 4 | Why grsh | Four bash traps from chapter 1 and what grsh does instead, linked to the chapter |
| 5 | A taste | Five short samples, each with output |
| 6 | At the prompt | A scannable table of conveniences |
| 7 | Learn grsh | The book first, then `grsh tutor`, `grsh-tour`, the reference |
| 8 | Is it for you? | The bash / grsh / Go table from chapter 2, and the alpha status |
| 9 | Embedding | The present snippet and link |
| 10 | How it works, development | The pipeline diagram, build, test, the `-count=1` note |
| 11 | License | One line: MIT, linked to `LICENSE` |

Aim for 200 to 250 lines, about today's length, with far more of it code.

Pitch: **Commands look like commands. Logic is Go. One prompt for both.**

The alpha notice stays, and stays honest: one line near the top linking to
section 8, which keeps today's advice against login-shell and production use.

### The book

It gets its own block in section 7, with the title, who it is for (you know
a little shell, no Go needed), and links to good entry points: chapter 1 for
the why, 3 to get going, 13 for bash users, 16 for a complete program, and
the cheat sheet. Samples in section 5 each link to the chapter that explains
them. The README links to `docs/book/README.md`, not to the session doc,
which is a working record and not reader material.

## Samples

All of these were run on 2026-12-22 (macOS, a build of f58e825) in the
book's playground, `docs/book/examples/playground.grsh`. Outputs are real.

**Hero: both languages, both crossings**

```grsh
failed := lines($(grep ' 500 ' access.log))      // a command's output, in Go
total := len(lines(readFile("access.log")))

if len(failed)*100/total > 5 {
    echo "{len(failed)} of {total} requests failed"  # a Go value, in a command
    printf '%s\n' {failed} | awk '{print $7}' | sort | uniq -c | sort -rn
}
```
```text
17 of 120 requests failed
   4 /static/app.js
   4 /health
   4 /api/orders
   3 /api/users
   2 /
```

**Names with spaces are not a problem** (chapter 8)

```grsh
for _, f := range glob("photos/*.JPG") {
    name := strings.ToLower(filepath.Base(f))
    mv {f} photos/{strings.ReplaceAll(name, " ", "-")}
}
ls photos
```
```text
beach-day.jpg
dog.jpg
sunset-at-the-pier.jpg
```

**Parallel work** (chapter 15)

```grsh
hosts := []string{"alpha", "beta", "gamma"}
started := time.Now()

for _, h := range hosts {
    sleep 1 && echo "{h} is up" > {h}.txt &
}
wait

cat {glob("*.txt")}
fmt.Printf("%d checks in %.0f second\n", len(hosts), time.Since(started).Seconds())
```
```text
alpha is up
beta is up
gamma is up
3 checks in 1 second
```

**JSON without another tool** (chapter 12)

```grsh
for _, item := range json.Parse(readFile("services.json")).([]any) {
    svc := item.(map[string]any)
    fmt.Printf("%-7s port %v, %v errors\n", svc["name"], svc["port"], svc["errors"])
}
```
```text
api     port 8080, 3 errors
web     port 3000, 0 errors
worker  port 9100, 7 errors
```

**Errors you can take or leave** (chapter 9; run outside a git repository)

```grsh
branch, err := $(git branch --show-current)
if err != nil {
    branch = "none"
}
echo "branch: {branch}"

config := readFile("settings.toml")
echo "never reached"
```
```text
fatal: not a git repository (or any of the parent directories): .git
branch: none
grsh: example.grsh:7:11: open settings.toml: no such file or directory
```

**It refuses out loud** (chapter 13): nothing runs, not even line 1

```grsh
echo "deleting old files"
echo ${TARGET:-/tmp}
```
```text
grsh: example.grsh:2: parameter expansion ${TARGET:-/tmp} is not supported (only ${NAME}); for defaults use iff(env("TARGET") == "", "fallback", env("TARGET"))
```

That is six with the hero. If one has to go, drop JSON: the type assertions
are the least inviting lines here.

### Do not put these in a sample

- `{len(lines($(cmd)))}`: a capture inside an interpolation is a parse error
  (tried). Assign the capture first.
- `defer func() { rm -r {tmp} }()` on one line: `rm` is read as Go (tried).
  The body needs its own lines.
- `return $(cmd)`: N-068.
- `json.Marshal` of a struct with field tags: the tags are ignored (N-075).
  Plain structs are fine since 401bcf5.
- `errexit(true)` together with `a && b`: N-070.
- `append(a, b...)`, goroutines, generics: not supported (chapter 18).

## Install

```
go install github.com/rohanthewiz/grsh/cmd/grsh@latest
```

Tried on macOS with Go 1.26.1, the minimum in go.mod: it builds and reports
`grsh 0.2.0-dev`. Mention `~/go/bin` and `PATH`, as chapter 3 does. Linux and
a clean machine are untested (N-073), so make no claim about them.

## Picture of the prompt

A code fence cannot show live colours, ghost text or the hint line, and they
are among the best reasons to try grsh. Add one SVG,
`docs/images/prompt.svg`, drawn from a real session: run grsh on a pty, read
the screen through a terminal emulator (pyte, as the book's checker did), and
write the cells out as SVG. No mock-ups. Give it alt text, and keep its
background opaque so it reads in GitHub's light and dark themes.

This is the only part with real uncertainty. The rest does not depend on it,
so do it last, and ship without it if it does not come out well.

## Where the removed detail goes

Nothing is dropped until its new home has it.

| In README today | Goes to |
|---|---|
| Classification rules, bash differences | Already in LANGUAGE.md §1 and §8. Keep a two-sentence summary and links |
| v1/v2 feature bullets | LANGUAGE.md §2 to §7. Compare bullet by bullet before cutting |
| `grsh tutor` and `grsh-tour` in full | **New `docs/TUTORIAL.md`.** The tour, `:` commands, `~/.grsh_tutor.db` and `-allow-remote` are documented nowhere else |
| "v2 targets" paragraph | Delete: shipped. Link to the roadmap in `ai_docs/todo/next-list.md` |

The README keeps one sentence of the tour's warning: it runs shell commands
as you, so do not put it on a network.

`internal/tutor/sandbox.go` says its fixtures reuse the README's example of
grepping 500s out of `access.log`. The hero keeps that true.

## Steps

1. Create `docs/TUTORIAL.md` from the README's tutorial section, with 51
   steps, not 47.
2. Compare the feature bullets with LANGUAGE.md and move over anything
   missing.
3. Write the new README to the outline.
4. Check it (below).
5. Make the picture and add it.

## Checks

- Run every sample again from the finished README text, each in its own
  fresh playground, in parallel, and compare the outputs. This takes seconds.
- Every relative link and anchor resolves.
- Look at the rendered page on a branch before merging. In particular choose
  the fence language there: GitHub does not know `grsh`, so try `go` and
  `bash` and keep whichever colours mixed lines without marking errors.
- Numbers: 54 golden scripts, 51 steps, 8 chapters, 18 book chapters. Better
  still, leave out the counts that go stale.
- If speed is mentioned, quote chapter 17 (a loop to a million: 0.12 s
  against 2.9 s for macOS bash 3.2) and say what was measured. Those figures
  came from a loaded machine, so measure again first.

No Go code changes, so the Go tests are not affected.

## Decisions

Made by Rohan, 2026-12-22.

1. **The picture: yes**, one SVG drawn from a real session.
2. **`docs/TUTORIAL.md`: yes.** The tutorial and tour detail moves there.
3. **Licence: MIT.** `LICENSE` is added, worded as in the sibling repos. The
   README names it in section 11.
