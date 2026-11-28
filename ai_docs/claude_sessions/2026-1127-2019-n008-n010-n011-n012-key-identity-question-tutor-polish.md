# Session: A Key-Identity Question, and Tutor Polish

Session: 080db88a-f350-4adb-94dc-e0620846b455
Date: 2026-11-27

## Ask

`/work-next-list`, fifth batch.

## What changed

### N-008: left Open, with a question in its text (a4f19eb)

- **Cause.** `StructKey` encodes its declaration (`T *StructType`), but
  storage interns struct types by shape. So after an identical
  re-declaration of `P`, `m[P{1}]` misses the old key.
- **What I tried.** Encoding the shape's first declaration instead
  (`keyOwnerOf(keyT)`, cached on the `StructType`) fixed the lookup. It
  also broke three tests that pin same-shaped declarations as distinct
  keys within one map:
  - `TestAStructKeyedMapDeclinesWhereFmtUsesAnAddress`
  - `TestADeclinedMapRangesInRenderedTextOrder`
  - `TestOneArenaServesAWholeMapsKeys`
- **Outcome.** I reverted the change. Which behaviour is right is a call
  about type identity, and the question is now in the item.

### N-010, N-011, N-012: tutor polish (a74c8da)

- **N-010:** `:back` on a chapter's first step now opens the previous
  chapter at its last step. It is wired through `engine.jumpBack` and
  `chapterOpts.AtLastStep`, in both hosts.
- **N-011:** `Record.Skipped` is now saved and restored. The new
  `skipped` column is added with bytdb's `AddColumn` when an older
  database lacks it, and older rows read as 0.
- **N-012:** `wrapProse` reflows a paragraph only when one of its lines
  doesn't fit the panel. `code` and `**bold**` spans are never split, and
  indented lines are never reflowed.
  - FORMAT.md now gives authors the rules.
  - The chapter-1 golden was re-baselined. I reviewed the diff: 9 lines
    now fit under the 64-column rule.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1   # green, gated commits
```

## Next

Closed: N-010, N-011, N-012. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: N-008 (needs a decision; question written into it).
Full list: `ai_docs/todo/next-list.md`.
