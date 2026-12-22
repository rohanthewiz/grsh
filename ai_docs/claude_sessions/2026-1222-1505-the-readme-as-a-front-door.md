# Session: The README as a front door

Session: 11086ab7-28e2-4415-817c-33a3d3479c49
Date: 2026-12-22

## Ask

"The README.md needs massive improvement in terms of user appeal,
user-friendliness. Show some inviting samples of grsh's power and
convenience." It should also refer to the grsh book. Partway through the ask
became a plan first, then the work.

Another session was working in the same tree throughout (N-066 to N-080).

## What was done

| commit | |
|---|---|
| a7f1e8f | MIT `LICENSE`, `.ced/` ignored, `ai_docs/plans/readme-improvement-plan.md` |
| 8b0d1f0 | The README, `docs/TUTORIAL.md`, `docs/images/prompt.svg` |

The README was an inventory for people who already use grsh. It now runs:
pitch and hero sample, a picture of the prompt, install, four bash traps, five
more samples, the prompt's conveniences, where to learn, who it is for,
embedding, how it works, development.

## Decisions

- **The book leads "Learn grsh"**, with entry points for different readers,
  and each sample links to its chapter. The link goes to `docs/book/README.md`
  and not to the session doc.
- **MIT**, worded as in the sibling repos. The repo was public with no licence.
- **Tutorial detail moved to `docs/TUTORIAL.md`.** The browser tour, the `:`
  commands and the network warning were documented only in the README.
- **Classification, features and bash differences were cut**, after a
  comparison with LANGUAGE.md, which already had all of them.
- **Samples are fenced as `go`.** GitHub does not know `grsh`, and `bash` reads
  the apostrophe in a comment as an open quote. The price is N-083.
- **The alpha notice stays**: a line near the top and a section further down.
- **Counts were left out.** The old README said 40 golden scripts and 47
  tutorial steps when there were 54 and 51.

## How it was checked

- Every sample ran from the finished README text, in a fresh playground, and
  matched its printed output, six times over. Local links and anchors resolve.
- `go install ...@latest` for both programs, and the practice script's
  download, were run as a reader would run them, on macOS.
- The whole page was looked at in a local render (light theme), and on GitHub
  after the push from the top to the JSON sample (dark theme).
- No Go code changed, so the Go tests were not run.

The picture is a real session. A Python script drove grsh on a pty, read the
screen through a terminal emulator (pyte) and wrote the cells out as SVG. The
script was not kept. To make another:

- Wait for each key to appear before sending the next (N-082), and for a
  painted prompt before each line. Fixed pauses gave wrong screens.
- pyte ignores dim (SGR 2). Map it to bright black, or the hint line loses it.
- Write spaces as no-break spaces, or runs of them collapse in the SVG.

## What the checking caught

- The parallel sample printed a rounded time, and said 2 seconds, not 1, on a
  busy machine. It now makes the comparison chapter 15 makes.
- The old README said the tour's tabs take turns. Each has had a process of
  its own since `2026-0830-2003-a-process-per-visitor`. TUTORIAL.md says so.
- These do not work, so no sample uses them: a `$(...)` inside `{...}`, and
  `defer func() { rm -r {tmp} }()` on one line, where `rm` is read as Go.
- `?name` is coloured as an unknown command (N-081), and the prompt can drop a
  key (N-082).

## Next

Closed: None. Declined: None. Raised: N-081, N-082, N-083.
Deferred: None. Promoted: None. Moved: None.
Updated: N-037. Full list: `ai_docs/todo/next-list.md`.
