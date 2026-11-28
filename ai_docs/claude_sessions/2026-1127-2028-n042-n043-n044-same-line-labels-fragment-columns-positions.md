# Session: Same-Line Labels, Fragment Columns, Positioned End-of-Input Errors

Session: 080db88a-f350-4adb-94dc-e0620846b455
Date: 2026-11-27

## Ask

`/work-next-list`, seventh batch.

## What changed

### N-042: same-line labels (a7df98d)

- A label written on the same line as its loop (`outer: for … {`) broke
  every check that reads a Go line's first token. `classify.stripLabel`
  now looks through the label, but only when `for`, `switch` or `select`
  follows it.
- `stripLabel` is applied in four places:
  - the classifier (as rule 4b, `labeled-stmt`);
  - `consumeGo`'s head token;
  - the reference oracle's `opensBlock`, so the oracle and `consumeGo`
    still agree (`FuzzConsumeGoMatchesRef` ran 45 s clean);
  - `constructLabel`, the REPL breadcrumb.

### N-043: `{expr}` fragment columns (b09a3c6)

- The interpreter now receives the unit's script text through
  `RunUnitSource`, stored as `source.text`. `fragmentAt` looks up where
  `{src}` actually sits and anchors the fragment there with
  `AddLineColumnInfo`.
- For a backslash-continued shell line this also corrects the line
  number. `echo hi {nope}` now reports `1:10`.

### N-044: positioned end-of-input errors (790b835)

- The classifier now attaches `lineno` to the error, and the runner turns
  it into `loc` as `name:line`.
- `labelOpenErr` gives a trailing label its own message while still
  matching `ErrIncomplete` through `Is`.

## Verification

```
gofmt -l .; go vet ./...; go test ./... -count=1   # green, gated commits
go test -fuzz FuzzConsumeGoMatchesRef -fuzztime 45s
```

## Next

Closed: N-042, N-043, N-044. Declined: None. Raised: None.
Deferred: None. Promoted: None. Moved: None.
Updated: None. Full list: `ai_docs/todo/next-list.md`.
