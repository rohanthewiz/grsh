# Session: N-054 Question, N-031 Linux Browser Check, N-053 Reslicing

Session: fe4896f0-5e74-4bbb-9041-c73c6c05cae5
Date: 2026-12-02

## Ask

This is the third and last batch of the `/work-next-list` run. The
earlier batches are `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros`
and `2026-1202-1329-n051-n052-named-results-map-entry-stores`.

This batch took the remaining doable items: N-054, N-031 (Validate) and
N-053. After it, Open holds only items the user has to decide (N-047,
N-049, N-054), and Validate is empty.

## What changed

### N-054: built, reverted, and turned into a question

The goal was Go's `f(g())` spread: all of g's results go to f when
`g()` is the only argument.

- **Built.** `evalCallArgs` covered `callValue`, `defer` and
  `callStructMethod`; builtins were left out. It matched `go run` on 11
  lines.
- **What it broke.** The tour (`TestDriverRunsTheCurriculum`,
  `TestContentSolutionsPass`, the capstone) and two goldens
  (`pipes_go`, `text_processing`). They TEACH first-value as an idiom:
  - `len(lines(readFile(p)))`
  - `lines($(grep 500 access.log))`
  - `json.Parse(readFile(p))`
  
  With spreading, each failed `lines expects 1 argument(s), got 2`.
- **Reverted.** The change cut against a documented convention, so the
  skill's rule applied: stop, write the question in, leave the item
  Open. The patch was kept in the run's scratchpad only.
- **The sharper finding.** In argument position, a trailing error is
  silently DROPPED.
  - `x := readFile("nope")` aborts, as LANGUAGE.md's error-return
    convention promises.
  - `lines(readFile("nope"))` runs on `""`.
  - `fmt.Println(strconv.Atoi("x"))` prints `0`.
- **The item now.** N-054 is raised to value high, with three options
  and a recommendation:
  - (a) Go's spread;
  - (b) first value, with the error convention applied in argument
    position and extra non-error results refused;
  - (c) (b), plus spreading when g has no trailing error and f's
    parameters take g's results. **Recommended.**
- **LANGUAGE.md.** The Functions bullet now describes the current
  behaviour instead of promising a spread.

### N-031 (Validate): the tour's browser test on a Linux CI image

- **Setup.** `golang:1.26.1` is Debian 13 on arm64 and has no system
  Chrome. Node 20 came from apt, and `npx playwright@latest install
  --with-deps chromium` put Playwright 1.65's Chromium in
  `~/.cache/ms-playwright`. The tour test was cross-compiled for
  linux/arm64. It re-executes itself as the worker, so it needs no
  toolchain in the container.
- **Discovery** found the browser at `chrome-linux-arm64/chrome`, which
  the existing `chrome-linux*` glob matches.
- **Two harness bugs**, both fixed in `browser_test.go`:
  1. **The browser exited at once:** `read after Target.createTarget:
     EOF`. Chromium's sandbox does not start in a container. As root it
     refuses ("Running as root without --no-sandbox is not supported").
     As an ordinary user, Docker's seccomp profile blocks the user
     namespaces it needs. Linux now launches with `--no-sandbox`, as
     Playwright does by default. macOS keeps the sandbox.
  2. **`navigate` returned when navigation started,** so the first
     `waitFor` evaluated in `about:blank` and threw on a null element.
     It now polls `location.href === url && document.readyState ===
     "complete"`.
- **Results after both fixes,** with `GRSH_TOUR_REQUIRE_BROWSER=1`:
  - all 5 subtests pass as root and as a normal user;
  - with no browser the test FAILS rather than skips (without the
    variable it skips);
  - on macOS it still runs and passes.
- **Not checked:** a Puppeteer cache. Chrome for Testing has no
  linux-arm64 build.
- **Cleanup.** The throwaway image `grsh-n031-playwright:local` was
  removed.

### N-053: reslicing to capacity, and `s[i:j:k]`

- **Capacity bound.** `evalSlice` checked `hi` against the length.
  `sliceBoundsErr` now bounds a slice by its capacity (a string or
  array by its length). Every refusal is worded as Go's runtime words
  it: `[:5] with capacity 4`, `[::5] …`, `[:3:2]`, `[3:2]`,
  `[:5] with length 4`.
- **Found:** the third index was parsed and ignored. `ys[0:1:2]` kept
  all of ys's capacity, so an `append` wrote into ys where Go
  reallocates. It now uses reflect's `Slice3`, and a 3-index slice of a
  string is refused.
- **Zero structs in exposed slots.** As the item foresaw, slots a
  reslice brings into view get zero structs when they are nil: `make`
  fills only the length, and `append`'s growth leaves reflect zeros.
  They are built with this interpreter's struct, via `slotStruct`. A
  slot that held a struct keeps it.

## Verification

- **N-031.** The container runs described above.
- **N-053.**
  - 9 output lines and 5 messages against `go run`.
  - Three mutations each fail the tests: no zero-fill, the third index
    ignored, and the bound by length.
  - `BenchmarkArray/slice` and `Loop/range` are within noise.
- **Final runs.** `gofmt -l` is empty, `go vet ./...` is clean, and
  `go test ./...` passes.

Commits:
- `dd186fb` Next list: N-054 needs a decision (spread vs first value)
- `4bc4818` Run the tour's browser test in a Linux container (N-031)
- `49149ea` Bound slices by capacity; support s[i:j:k] (N-053)

## Next

Closed: N-031, N-053. Declined: None. Raised: None. Deferred: None.
Promoted: None. Moved: None. Updated: N-054 (premise corrected: the
spread was tried and reverted because it breaks the taught first-value
idiom; the silently dropped argument-position error was found; options
and a recommendation added; value medium → high, the user's call).
Full list: `ai_docs/todo/next-list.md`.
