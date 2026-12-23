# Session: N-081, N-088 — `?name` in the Picture, and All of Chrome Ended

Session: e5dd5f16-94d5-4707-89e4-9cccd5f137d1
Date: 2026-12-23

Second and last batch of the `/work-next-list` run that began in
`2026-1223-1458-n083-n084-n087-readme-replay-and-sourced-files`.

## N-081: the README's picture shows `?name` (e72021e)

docs/images/prompt.svg gained `photos := glob("photos/*")` and `?photos` with
its output. The loop below them ranges over `photos`. The picture is seven lines
(140 px) taller, and its title and alt text name the new part.

- `?failed` would have needed no new variable, but it prints 17 log lines.
- The SVG is edited by hand: 8.4 px a character, 20 px a line. Its spaces are
  U+00A0, so that indents survive in every renderer. New lines need them too.
- Every row was compared, text and colours, with a session recorded on a pty.
  The two continuation rows could not be: the editor places them with cursor
  moves. They were not changed. The picture was looked at in headless Chrome.

## N-088: the browser test waits for all of Chrome to end (8523b6b)

TestTourInABrowser passed and then failed to remove Chrome's profile. The cleanup
killed the main process only. How long the helpers lasted after that:

| Killed | Helpers gone after |
|---|---|
| the main process | 5 ms, 288 ms, 815 ms, and once not within 10 s |
| its process group | 14 to 98 ms |

Chrome now has a process group of its own. The cleanup kills it and waits until
nobody is left in it. The failure had been seen once and could not be repeated,
so the evidence is this measurement and 12 clean runs.

## Checks

`go vet` on everything, all of `internal/tour`, and the book and README replay.
The full suite last ran for N-087. Only the tour's test, the README and its
picture have changed since.

## Left open

N-085 and N-086 are faults in the line editor, `reeflective/readline`. They wait
for the user to say where the fix goes: a pull request upstream (suggested), a
public fork, or a copy in this repo. N-085 has the question.

## Next

Closed: N-081, N-088. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: None.
Full list: `ai_docs/todo/next-list.md`.
