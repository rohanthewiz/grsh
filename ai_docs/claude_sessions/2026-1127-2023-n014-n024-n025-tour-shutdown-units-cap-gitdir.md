# Session: In-Process Tour Shutdown, a Bounded Unit History, and `.git` Files

Session: 080db88a-f350-4adb-94dc-e0620846b455
Date: 2026-11-27

## Ask

`/work-next-list`, sixth batch.

## What changed

### N-014: in-process tour shutdown (e9ef48a)

- **Most of it was already fixed.** N-001 had done most of the work: Kill
  raises the interrupt request, so a running list is abandoned at the next
  pipeline. The new `TestInProcessShutdownDoesNotWaitForASleepingStudent`
  passes on the old code too. The commit message says so rather than
  claiming the fix.
- **What I added:**
  - `localEngine.Close` repeats Kill while it waits for the lock, which
    covers a Kill that lands before evaluation starts.
  - A startup warning for `-in-process`.

### N-024: bounded `~/.grsh_units` (a93a560)

- The file now skips a unit that repeats the previous one. Memory keeps
  every unit, because `session save` is a script and needs the repeats.
- On open, the file is capped at 10000 units once it is 25% over. The
  rewrite goes through a temp file and rename, keeps mode 0600, and only
  happens when it changes something.

### N-025: `%g` with a `.git` file (a17d8dd)

- When `.git` is a file, `gitBranch` follows its `gitdir:` line, resolving
  a relative path against the file's own directory.
- The first `.git` found now ends the walk. Inside a submodule it used to
  carry on and report the parent repository's branch.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1   # green, gated commits
```

## Next

Closed: N-014, N-024, N-025. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
