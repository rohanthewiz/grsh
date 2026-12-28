# grsh — Next list

The one living list of grsh's open follow-ups. Sessions edit it in place
(`/sess-save` records what changed as `Closed: … Raised: … Moved: …`), so
nothing is copied forward from doc to doc and an item that leaves is a
visible deletion in git history.

Seeded 2026-11-18 from two sources: the open items the session docs were
still carrying, and a reliability / performance / usability audit of the
whole tree (`2026-1118-1515-audit-reliability-performance-usability`).
Earlier closures live in the session docs.

## Conventions

- **IDs are permanent** and never reused. Never renumber.
- **`raised`** is the stem of the session doc an item first appeared in.
  An audit finding that re-raises an older roadmap line keeps the older
  stem and says so.
- **Age is computed, never stored** (session docs between `raised` and
  the newest doc).
- **Value** is the payoff of doing it, not the effort:
  `high` — something is being worked around today, or it silently does
  the wrong thing; `medium` — a visible defect nobody has to route around
  yet, or it blocks one named thing; `low` — a gap nobody has bumped into.
- **Open** is the next build work. **Validate** is the next testing (run,
  measure, or write/repair a test; no product change planned).
  **Roadmap** is wanted but later. **Non-goals** is likely never, kept so
  it stays visibly declined.
- Nothing leaves Open, Validate or Roadmap without a line in another
  section. Open, Validate and Roadmap stay in ID order.
- Each Open item carries a track tag — **[rel]** reliability, **[perf]**
  performance, **[ux]** usability — so the list reads by concern as well
  as by ID.

**Next ID: N-112**

## Open

- **N-109** · raised `2026-1228-1202-n107-where-a-resumed-job-began` · value low
  **[rel] A `$!` from an earlier attempt keeps a job from being started again.** If
  the script has read `$!` after `a && b &`, `--in-doubt=rerun` is refused, since the
  script has the number of the old process and may `kill` it. But when a resume has
  begun the job at `b`, that number is `a`'s, which has been over since an earlier
  attempt. Starting `b` again would be no worse than "done, so start the rest" was.
  Only "done" is left, or `--from` the job, which runs `a` again. `pidRead`
  (journal/resume.go) would have to know in which attempt `$!` was read: one that was
  read after the resume point is `b`'s, and has to be refused as now.

## Validate

Items whose remaining work is purely testing — run, measure, or write or
repair a test. No product change is planned unless the check finds one.

- **N-110** · raised `2026-1228-1319-n108-walk-and-the-test-cache` · value medium
  **Tests of `cmd/grsh` with a time limit fail on a busy machine.**
  `TestChainAtTheEnd` wants grsh to be gone within 1.5 s, also in the cases that
  have to wait for something (`over in time` sleeps for 0.7 s, `wait` for 0.1 s).
  When it took 28 ms to start a process, and not 1 or 2, it failed in 3 of 6 runs of
  the package, and in none of 8 by itself. `TestResume/ctrl+c in for {}` failed
  once, with nothing in its log. Have the limit only where grsh must not stay, with
  a longer sleep behind it, and find out what the Ctrl+C came too early for.

- **N-111** · raised `2026-1228-1319-n108-walk-and-the-test-cache` · value low
  **The shards of TestCrash outlive a `go test` that times out.** They are processes
  of their own, started without a time limit, so after the panic of the parent all
  eight go on for minutes, and slow down whatever is run next. Give them the
  parent's deadline (`t.Deadline`) as their `-test.timeout`.

## Roadmap

Wanted, but not next.

- **N-033** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · value medium
  Registry additions: a `net/http` client subset, `bufio.Scanner`,
  `io.ReadAll`. The audit adds `os.Args`, `os.Exit`, `os.Open`/`Stat`,
  and `sync`, each of which a script reached for and got `not in the grsh
  registry`.

- **N-034** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · value medium
  Typed pipeline stages — `ls -l | each { line -> ... }`. The payoff
  feature of the hybrid design; design doc first.

- **N-035** · raised `2026-0824-1716-round2-reeflective-editor-swap` · value low
  One blocking `ESC[6n` cursor probe per keystroke: interactive latency
  over ssh has a floor of one round trip per character. Upstream has a pull
  request open that probes only when the prompt may have moved
  (reeflective/readline #127). The editor is a copy in `internal/readline`
  since N-085, so it would have to be ported; the README there says how.

- **N-037** · raised `2026-1118-1515-audit-reliability-performance-usability` · value low
  Process substitution `<(...)` and here-strings `<<<`. Both fail with
  clear errors today (`missing redirection target`, `missing heredoc
  delimiter`); LANGUAGE.md §8 lists `<(...)` as not supported.

- **N-061** · raised `2026-1202-1913-n049-split-to-roadmap-and-non-goals` · value low
  **A container of pointers checks what they point at.** Split from
  N-049 (2). Every pointer is stored as `*Pointer`, so `[]*P` is
  `[]*Pointer`: it takes a `*Q`, and `v.([]*P)` cannot tell it from a
  `[]*Q`. A declared `*P` variable, parameter or field does check
  (`coercePointer`). The fix is the one struct elements got (store.go):
  a storage type minted per pointer target, built where `storeRT` builds
  every slice, array and map element type, wrapped by `convertTo` and
  unwrapped by `fromStore`. It touches every pointer container. In
  LANGUAGE.md's semantics notes.

- **N-062** · raised `2026-1202-1913-n049-split-to-roadmap-and-non-goals` · value low
  **An array of structs is a map key.** Split from N-049 (3).
  `map[[2]P]int` is refused today (`an array of structs cannot be a map
  key yet`, typeOf in call.go), because the array holds its structs by
  pointer and a map would hash their identities. It needs an
  `[N]keyOf(P)` storage type, plus a decode everywhere a key comes back
  out (expr.go's `decodeMintedKey` callers: range ordering and
  `decodeIfaceKeys`). A struct with an array-of-structs field is refused
  as a key for the same reason (structs.go, `cannot be part of a map key
  yet`).

- **N-065** · raised `2026-1220-2354-n036-compile-ast-to-closures` · value low
  **Compile the node kinds still walked inside compiled code.** switch
  and type switch, `pkg.F(x)` and `v.M(x)`, element and field stores
  (setLValue), composite literals, slice expressions, comma-ok, defer.
  Each runs correctly at walker speed today. A loop inside a walked
  switch clause is still compiled (loopCode). Each kind mirrors its
  walker case and joins TestCompiledMatchesWalker's corpus.

- **N-102** · raised `2026-1226-0018-journal-and-resume-design` · value low
  **`bracket(up, down)`, a cleanup that must not wait.** Phase 4 of the
  journal, needs N-099. A held `defer` suits a temp directory but not a lock
  or a cordoned node. `down` runs at a failure even under `--journal`, and on
  resume `up` runs again for real. See "What holding gets wrong" in
  `ai_docs/plans/journal-and-resume-plan.md`.

## Non-goals

- **N-038** · declined `2026-0826-1558-round6-every-pin-closed` — `absorb`
  allocates two fresh slices per accepted command. Removing it means
  double-buffering the ghost index, doubling resident memory to save an
  allocation that happens once per command in the shadow of a process
  spawn.

- **N-039** · declined `2026-0830-0445-per-map-allocations-in-the-render` —
  the struct-keyed-map ordering residue, each priced and left: a string
  first field trails the abandoned text order by 23% at 1k keys (not
  fixable without giving up fmt's order); the projection reads field 0
  only; few-but-not-one distinct values get partial benefit; pointer,
  channel and `unsafe.Pointer` keys stay unordered (irreducible — fmt
  orders by address); a composite or interface key declines to a
  deterministic text order that is not fmt's, with ties resolved
  arbitrarily; a scalar-keyed map field and a nested `[][]T` still render
  through fmt (measured, the render lost twice); `valBlockFanout` 16 /
  `keyArrFanout` 8 stay as tuned.

- **N-040** · declined `2026-0828-0436-struct-equality-field-wise` — an
  `Equal` method is not consulted by `==`. Go does not either.

- **N-063** · declined `2026-1202-1913-n049-split-to-roadmap-and-non-goals` —
  split from N-049 (6). A pointer method called on an element or field
  (`xs[i].M()`) gets the struct the slot holds (`plStruct`), not the
  slot. A receiver the method KEEPS is not `==` `&xs[i]`, keys a map
  apart from it, and does not follow a later `xs[i] = P{}`. Everything
  the method does inside itself lands as in Go. Only a method that keeps
  its receiver can see the difference. Closing it means a slot place
  per element receiver, read back through reflect on every field
  access. That is N-005's +69% to +24% trade undone on every element
  method call. Documented in LANGUAGE.md and pinned by
  `TestAnElementReceiverIsTheStructInHand`.

## Closed

Newest first. Earlier closures live in the session docs.

- **N-108** · raised `2026-1226-0833-n105-n106-job-names-and-the-lost-rest` · closed 2026-12-28, `2026-1228-1319-n108-walk-and-the-test-cache`
  **`GRSH_INTERP=walk go test` runs with `walk`.** The first `interp.New` reads the
  variable now, and that is inside a test, where `go test` notes it. A TestMain, as
  this item proposed, is too early: noting begins in `m.Run`. Tests that only start
  other processes read it themselves (cmd/grsh, both tour packages, TestCrash). The
  pty tests of `repl` made up an environment without it, so they had always run
  compiled, and pass it on now. Checked by TestEvaluatorIsNoted, which fails with
  either of the early reads, and by going from one evaluator to the other: nothing
  that runs Go code is `(cached)`. All of `walk` ran, TestCrash and the pty tests
  included, and found no difference.

- **N-107** · raised `2026-1226-0833-n105-n106-job-names-and-the-lost-rest` · closed 2026-12-28, `2026-1228-1202-n107-where-a-resumed-job-began`
  **A job that a resume began in the middle is started again from there.** goLive
  writes where it began as a fact of the run, `began N`, before the job starts
  anything, so it is known after a `kill -9` too. The question names what was done
  before apart from what is in doubt, and "start it again" leaves the first out. If
  the job was edited in what was done, or in the operator after it, it is another job
  and all of it runs. "Done" is as it was. Checked by TestResumeBegan (12 cases),
  TestResumeLostTwice, TestLost, TestLostBeforeItBegins, and the binary with a real
  `kill -9`; 10 faults put in on purpose, one of which took a new test to find.

- **N-106** · raised `2026-1226-0814-n104-say-what-is-not-started` · closed 2026-12-26, `2026-1226-0833-n105-n106-job-names-and-the-lost-rest`
  **`grsh resume` starts what a job had still to start.** Settle tells the Recorder
  what is lost of a job (`JobWatcher`), and the journal keeps it as a fact of the
  run, so the format is the same and older runs can still be resumed. The question
  names the part that may be running and the part that was not started. "Done" is
  said of the first, and the job goes on with the second (`Verdict.From`); before,
  `b` of `a && b &` was dropped. Ctrl+C and `exec` leave the record too, `kill -9`
  does not. A job stuck in opening a file has started nothing, so there is no
  question. `grsh runs show` lists what was not started. Checked by TestLost,
  TestHalt, TestJobFrom, six tests in `journal/lost_test.go`, and the binary with a
  real Ctrl+C, an `exec` and one that fails; 20 faults put in on purpose were found.

- **N-105** · raised `2026-1226-0814-n104-say-what-is-not-started` · closed 2026-12-26, `2026-1226-0833-n105-n106-job-names-and-the-lost-rest`
  **A job is named as it was written.** `jobs`, `fg`, `bg` and the notices at the
  prompt show `sleep 5 && echo hi &`, and not `sleep 5 | echo hi &`: `Job.Cmdline`
  is `Step.Line`, with quotes, redirections and assignments, like Settle's messages
  and xtrace. A command suspended by Ctrl+Z has its name from there too, or
  `cat < f` would have been `cat` in one case and not in the other. One transcript
  in LANGUAGE.md had to change, and none in the book. Checked by
  TestJobIsNamedAsWritten (seven shapes, `jobs` and the notice) and at a pty with a
  Ctrl+Z on one command and on a pipeline.

- **N-104** · raised `2026-1226-0215-n099-n100-n103-resume-abandon-last-job` · closed 2026-12-26, `2026-1226-0814-n104-say-what-is-not-started`
  **grsh says what it did not start of `a && b &`.** The user chose the third way:
  grsh leaves as before, with the same exit status, and prints `grsh: not started,
  as sleep 60 is still running: && ./deploy &`. After that the job starts nothing
  more (`JobTable.advance`), so the message stays true; an `exec` that fails lets it
  go on (`Unsettle`). Settle now follows a job from pipeline to pipeline, so b
  of `echo x && b &` is started like a job of its own. Checked by
  TestChainAtTheEnd, two more cases in TestJobAtTheEnd, and five tests in
  jobcontrol_test.go; 10 faults put in on purpose were found.

- **N-101** · raised `2026-1226-0018-journal-and-resume-design` · closed 2026-12-26, `2026-1226-0226-n101-plan`
  **`grsh --plan script` shows what a script would do.** Commands and writes are
  printed and taken to succeed, and the Go code runs. A capture runs if
  `--plan-run=git,date` names it or the user says so, once for each program, and
  is marked `(may differ)` after the first skipped command. One that does not run
  gives its own text as its output. `cd` to a directory that is not there yet works
  (`State.Dir`), and a waiting loop ends the plan. Checked by TestPlanDoesNothing
  (no golden script starts a program or changes a file), TestPlan and
  TestPlanAsks, and TestPlanFlag with a pty; 15 faults put in on purpose were
  found. Of `ai_docs/plans/journal-and-resume-plan.md` only phase 4 is
  left (N-102, in Roadmap).

- **N-103** · raised `2026-1226-0215-n099-n100-n103-resume-abandon-last-job` · closed 2026-12-26, `2026-1226-0215-n099-n100-n103-resume-abandon-last-job`
  **A background job at the end of a script runs.** Before grsh exits or does an
  `exec`, `JobTable.Settle` waits until each job is on its way: every stage of its
  first pipeline is started and fed. The wait is not in `launchJob`, since
  `cat < fifo &` is stuck in opening the fifo until the script's next line. After
  a second it gives up and says so. Checked by TestJobAtTheEnd (nine shapes, a
  resumed run and a fifo nobody writes to; the six shapes tried on the old build
  lost the job in 10 of 10 runs) and TestSettlePassesOver; six faults put in on purpose were found.

- **N-100** · raised `2026-1226-0018-journal-and-resume-design` · closed 2026-12-26, `2026-1226-0215-n099-n100-n103-resume-abandon-last-job`
  **`grsh resume` where it has to ask.** After `exit N`, a crash, a Go error with
  other commands since, a job that was still running, and when a command no
  longer matches. At a terminal it asks, and without one it stops and names the
  flags: `--from LINE`, `--in-doubt=rerun|done`. `--from` also takes a run that
  got to its end, and is refused where a cleanup has run since (`Run.safe`), with
  the nearest line that is not. Checked by TestCrash, which now also stops each
  command by `kill -9` before it, after it, and once its end is written (1198
  cases, both evaluators), by TestResumeAsks, TestResumeFrom, TestResumeDiffers
  and TestResumeMoved, and at a pty with a Ctrl+C at the question. Six more
  faults put in on purpose were found, one of them only by a test added for it.
  That one showed that a job was started at once, and not after the replay:
  `begin` lost the verdict of a step that runs.

- **N-099** · raised `2026-1226-0018-journal-and-resume-design` · closed 2026-12-26, `2026-1226-0215-n099-n100-n103-resume-abandon-last-job`
  **`grsh resume` and `grsh abandon`, where the point is certain.** A recorded
  run that failed goes on from the command that did: the script runs again from
  the top and is answered from the journal until it gets there
  (`journal/replay.go`). Its deferred calls are held at a final failure
  (`interp/cleanups.go`), and run at the end of a resume or by `abandon`.
  `--no-hold` is the way out. Checked by TestCrash: each of the golden scripts,
  and 7 new ones in `testdata/resume`, is stopped at every one of its commands,
  by a failure and by Ctrl+C, then resumed and compared with a plain run in
  output, files, status and the processes started, and abandoned and compared
  with a run that did not hold. 539 cases, both evaluators, and the race
  detector. Twelve faults put in on purpose were all found, by it or by the
  directed tests (TestResumeEdited, TestResumePoint, TestAbandonInterrupted ...).
  TestResume has the binary, with real Ctrl+C. The crash test found that
  `abandon` lost a `defer` registered after the last command, and the binary's
  that a run in a symlinked directory could not be resumed from elsewhere.

- **N-098** · raised `2026-1226-0018-journal-and-resume-design` · closed 2026-12-26, `2026-1226-0036-n097-n032-n098-exit-xtrace-journal`
  **`grsh --journal script` records a run, and `grsh runs` lists, shows and
  removes them.** `internal/journal`: a directory per run with a `flock` and a
  bytdb, every function and builtin classified in `effects.go`, and the
  failures nobody looked at listed at the end. `SyncEverySecond` stays: 0.03 ms
  for a row, as fast as no sync, against 3 ms for always. The cost is 0.14 ms
  for a command, and nothing measurable without `--journal`. Checked by
  TestGoldenJournaled (all golden scripts, both evaluators),
  TestEveryFunctionHasAnEffect (also fails for a stale entry), TestEvents,
  TestPassedOver (21 cases), TestJournal (the binary: `kill -9`, SIGINT,
  SIGTERM, `exec`, modes, refusals), the race detector, and by hand a volume
  that ran full. That trial is why a run has a `whole` file. Catching SIGINT to
  record it had a race: 9 of 300 scripts on a busy machine ran one more command
  after Ctrl+C. `afterSignal` closes it (0 of 900).

- **N-032** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · closed 2026-12-26, `2026-1226-0036-n097-n032-n098-exit-xtrace-journal`
  **`xtrace(true)` and `grsh -x`.** Each pipeline or job is a line on stderr,
  after expansion and before it runs, quoted so that it pastes back. It is the
  first `Recorder` (shellexec/recorder.go): `runSimple`, `runPipes` and
  `launchJob` resolve their redirections, ask, and only then open anything.
  With no recorder the cost is unchanged. Checked by TestGoldenTraced (all 56
  scripts), TestStepReadsBack (3000 random steps read back by the parser),
  TestTracePastesBack, and TestSkippedStepTouchesNothing, which the journal's
  replay will rest on. Fixed on the way: `alias x=''` and then `x` was an
  internal error.

- **N-097** · raised `2026-1226-0018-journal-and-resume-design` · closed 2026-12-26, `2026-1226-0036-n097-n032-n098-exit-xtrace-journal`
  **`exit` in a function called from a command word exits.** `userErr` lets
  an `ExitErr` through as it does `ErrInterrupted`, and returns it bare,
  since two callers test for it by type. That covers a word, a capture, a
  heredoc, a redirection target, a pipeline and a `&` launch, and an errexit
  inside the function now ends the script with the failed command's status.
  Checked by TestExitFromACommandWord (21 cases, all fail on the old code)
  and TestOtherErrorsInAWordStillFailTheCommand, on both evaluators.

- **N-095** · raised `2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert` · closed 2026-12-24, `2026-1224-1134-n096-n095-delete-home-end-and-vi-repeat-find`
  **vi: `;` and `,` repeat the last find.** `viFindChar` keeps the search
  in `Shell.lastFind`, and `viCharSearch` sends `;` and `,` to
  `viRepeatFind`, which replays it in the same or the other direction
  without reading a key. A repeated `t` or `T` starts one place further
  on, so it moves past the character it stopped beside (Vim's way; GNU
  readline stays put). Checked by TestViRepeatFind (seven sequences, all
  fail on the old code) and TestReefViRepeatFindEndToEnd (`Bfb;;,x` on
  `abcabcabc` gives `abcacabc`, fails on the old code).

- **N-096** · raised `2026-1224-0857-n090-n093-n094-control-chars-macros-function-keys` · closed 2026-12-24, `2026-1224-1134-n096-n095-delete-home-end-and-vi-repeat-find`
  **emacs: Delete, Home and End work.** The emacs overlay binds `ESC[3~`
  to `delete-char`, and `ESC[1~` / `ESC[7~` and `ESC[4~` / `ESC[8~` to
  beginning- and end-of-line. vi-insert and vi-command, which lacked the
  same `~` forms of Home and End, get them too. Checked by
  TestDeleteHomeAndEndAreBound (seven sequences in three modes; 13 of 21
  fail on the old code) and TestReefDeleteHomeAndEndEndToEnd (Home, End
  and Delete at grsh's default prompt, fails on the old code).

- **N-094** · raised `2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert` · closed 2026-12-23, `2026-1224-0857-n090-n093-n094-control-chars-macros-function-keys`
  **An unbound function key is dropped whole.** `MatchMain` asks
  `unboundCSI` whether the keys read are the start of a CSI sequence that
  no bind has. If so, it reads the rest of the sequence to its final byte,
  from keys already in the stack, and drops all of it with no command, so
  the Esc's own bind no longer runs in vi insert mode. Local keymaps still
  hand unmatched keys on to the main one. Checked by
  TestUnboundFunctionKeyIsDroppedWhole (seven unbound keys in emacs and
  vi-insert, three bound ones) and TestReefUnboundFunctionKeyEndToEnd (F5,
  F12, Shift+F3 in emacs and vi). The pty test fails on the old code.
  Found N-096.

- **N-093** · raised `2026-1223-1654-n086-the-keys-behind-the-key` · closed 2026-12-23, `2026-1224-0857-n090-n093-n094-control-chars-macros-function-keys`
  **Macro keys go before the keys typed behind them.** Every function that
  takes a key from the stack reads the macro queue first. The macro
  commands (a macro bind, Ctrl+X e, vi `@`, do-lowercase-version) feed in
  front of what is left, so a macro run by another one goes before the
  rest of it. Keys a local keymap hands back go to the front of the queue
  read first (`putBack`). Checked by TestMacroKeysGoFirst,
  TestPutBackKeepsTheOrder and TestReefMacroKeysGoFirstEndToEnd (Ctrl+X m z
  gives `helloz`, a nested macro gives `ahellobz`, Ctrl+X e z gives
  `ababz`). All three fail on the old code.

- **N-090** · raised `2026-1223-1654-n086-the-keys-behind-the-key` · closed 2026-12-23, `2026-1224-0857-n090-n093-n094-control-chars-macros-function-keys`
  **Ctrl+V inserts the key itself.** `quotedInsert` puts the key in the
  line, so the command gets 0x01 for Ctrl+V Ctrl+A, and é for Ctrl+V é.
  The display had never drawn a control character, so `displayLine` now
  draws each one in caret notation once the colors are in
  (`strutil.QuoteControls`, which keeps the highlighter's SGR sequences as
  escapes), and `LineSpan` counts it as two columns. Checked by
  TestQuoteControls, TestLineSpanCountsAControlCharacterAsTwoColumns,
  TestQuotedInsertDrawsAControlCharacter (screen and cursor column in a
  vt10x emulator) and TestReefQuotedInsertPutsTheCharacterEndToEnd (od
  shows `58 01 59`). Both pty tests fail on the old code.

- **N-092** · raised `2026-1223-1654-n086-the-keys-behind-the-key` · closed 2026-12-23, `2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert`
  **vi: each line starts in insert mode.** `Readline` calls
  `viStartInsert` before it draws the prompt (show-mode-in-prompt draws
  the mode as part of it). It moves vi-command, vi-move and vi to
  vi-insert and clears a local keymap left over. Emacs keymaps are not
  touched. TestViLineStartsInInsertMode covers the keymaps, and
  TestReefViLineStartsInInsertModeEndToEnd does Esc, Enter, and a line at
  the next prompt. The end-to-end test fails on the old code.

- **N-091** · raised `2026-1223-1654-n086-the-keys-behind-the-key` · closed 2026-12-23, `2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert`
  **vi: a counted find reads its character once.** The four commands and
  `viCharSearch` call `viFindChar` once, and it alone applies the count.
  The search now steps from one occurrence to the next, not from the
  cursor, because `2tb` also stopped at the first `b`. With fewer
  occurrences than the count, the cursor ends at the last one, as in GNU
  readline. TestViFindReadsItsCharacterOnce (f, t, F, T with counts 1 to 3)
  and TestViCharSearchReadsItsCharacterOnce fail on the old code. Found
  N-095.

- **N-089** · raised `2026-1223-1654-n086-the-keys-behind-the-key` · closed 2026-12-23, `2026-1223-2236-n089-n091-n092-f3-vi-find-and-insert`
  **Shift+F3 no longer freezes the prompt.** The key reader took a cursor
  answer out of every read, and sent it on a channel that only a waiting
  probe reads. Now it does that only while a probe waits for an answer
  (`cursorAnswer`, counted by `cursorDue`). Otherwise `ESC[1;2R` and
  `ESC[1;5R` are keys. On Windows the probe asks the console and never
  waits, so there they are always keys. Checked by
  TestAKeyThatLooksLikeACursorAnswer and
  TestReefFunctionKeyLikeAProbeAnswerEndToEnd, with the probe off and on.
  Both fail on the old code. Found N-094.

- **N-086** · raised `2026-1223-1435-n082-the-prompt-keeps-typed-keys` · closed 2026-12-23, `2026-1223-1654-n086-the-keys-behind-the-key`
  **Commands that read one more key keep the keys behind it.** `ReadKey`
  takes the next key from the queue, reads only when that is empty, and
  queues the rest of the read. Ctrl+V and vi's `f`, `r` and `R` were seen to
  lose keys; `t` reads through the same function as `f`. An arrow key given
  to one of the vi commands cancels it and is then run whole. TestReefKeyArgumentKeepsKeysEndToEnd does both at a real prompt.
  Found N-089 to N-093.

- **N-085** · raised `2026-1223-1435-n082-the-prompt-keeps-typed-keys` · closed 2026-12-23, `2026-1223-1644-n085-the-editor-moves-in-and-split-answers`
  **A cursor answer split over two reads no longer stops the prompt.**
  `GetCursorPos` holds back the end of a read that could be the start of an
  answer and matches it with the next one. Where the fix goes, for N-086 too,
  was decided by the user: a copy of the editor in this repo, not a pull
  request or a public fork. `internal/readline` is upstream at `60a4fa9` with
  its tests, and its README lists what differs.
  TestGetCursorPosAnswerSplitAcrossReads cuts the answer at every place, and
  TestReefSplitProbeAnswerEndToEnd does it at a real prompt.

- **N-088** · raised `2026-1223-1458-n083-n084-n087-readme-replay-and-sourced-files` · closed 2026-12-23, `2026-1223-1502-n081-n088-picture-and-chrome-cleanup`
  **TestTourInABrowser waits for all of Chrome to end.** Its cleanup killed
  the main process only. The helpers write to the profile too, and measured
  here they outlived it by up to 0.8 s, once by more than 10 s, so removing
  the profile could fail. Chrome now runs in a process group, which the
  cleanup kills and waits for (0.1 s at most when measured). The failure was
  seen once and never repeated on demand, so the evidence is the
  measurement and 12 clean runs, not a failure made to go away.

- **N-081** · raised `2026-1222-1505-the-readme-as-a-front-door` · closed 2026-12-23, `2026-1223-1502-n081-n088-picture-and-chrome-cleanup`
  **The README's picture shows `?name`.** docs/images/prompt.svg gained
  `photos := glob("photos/*")` and `?photos`, in green, with its output, and
  the loop after it ranges over `photos`. It is seven lines taller. The text
  and colours were compared with a session recorded on a pty, and the
  picture was looked at in a headless browser. The highlighter's part was
  fixed in 19b997f.

- **N-087** · raised `2026-1223-1458-n083-n084-n087-readme-replay-and-sourced-files` · closed 2026-12-23, `2026-1223-1458-n083-n084-n087-readme-replay-and-sourced-files`
  **A sourced file prints where its `source` does.** `source f > out.txt`
  made an empty file and `x := $(source f)` an empty string, with f's
  output on the terminal. The session's streams had three copies
  (interpreter, builtins, captures); now there is one, `State.IO`, asked at
  the time of use, and `source` swaps it for as long as the file runs. This
  covers commands, `fmt.Println`, `println`, `sh()`, `readLine` and captures,
  so `source f < in.txt` works as well. A function value the file leaves
  behind (`say := fmt.Println`) follows its caller's streams afterwards.
  LANGUAGE.md had promised all this for Go's output. Checked by
  TestSourcedFileStreams and against bash. An embedded session's captures
  still read EOF, even under `source f < in.txt`, to keep off the host's stdin.

- **N-084** · raised `2026-1223-1058-n070-errexit-follows-bash` · closed 2026-12-23, `2026-1223-1458-n083-n084-n087-readme-replay-and-sourced-files`
  **A file sourced in a capture no longer ends the script.** `Run`, which
  captures and `sh()` go through, holds errexit off for everything inside
  it, as `runTested` does for `&&` and `||`. So `x, err := $(source f)`
  runs f to its end and err is its last status, as in bash. A capture in a
  word (`echo "$(source f)"`), `sh()` and a function called inside a
  capture had the same fault. Checked by nine cases in TestErrexitNested,
  one of them that errexit is back on after the capture. The exception is
  out of LANGUAGE.md. Found N-087.

- **N-083** · raised `2026-1222-1505-the-readme-as-a-front-door` · closed 2026-12-23, `2026-1223-1458-n083-n084-n087-readme-replay-and-sourced-files`
  **The README's samples are replayed.** TestBookExamples runs README.md as
  well: the six samples, each in a fresh playground, the first prompt
  session, and the embedding sample as a real Go program. A labelled block
  that nothing says how to replay is an error, as in the book. The new
  TestBookLinks follows the links of the README, the book and `docs/*.md`
  inside the repo, headings included. Nothing was wrong. Checked by
  planting nine mistakes in the README, all caught, and on the walker.

- **N-082** · raised `2026-1222-1505-the-readme-as-a-front-door` · closed 2026-12-23, `2026-1223-1435-n082-the-prompt-keeps-typed-keys`
  **A key typed during a cursor probe is kept.** Upstream had fixed it on master
  (reeflective/readline #118) without a release, so go.mod pins that commit;
  a `replace` or a private fork would have broken or complicated `go install
  ...@latest`. TestReefProbeKeepsTypedKeysEndToEnd sends each key in one
  write with a cursor answer, and on v1.3.0 only the first key survives.
  Typed by a script at 4 ms a key, with answers after 4 ms, 0 of 40 lines
  arrived whole before and 40 of 40 do now. Turning the probe off
  (`cursor-position-probe`) was not the fix: without it, v1.3.0 erases a
  prompt on the window's last row (upstream #121). Other ways to lose a key
  are N-085 and N-086.

- **N-070** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-23, `2026-1223-1058-n070-errexit-follows-bash`
  **`errexit` follows bash's rule for lists.** Decided by the user: match
  bash. A command that `&&` or `||` follows no longer ends the script, so
  `grep -q x f && echo found` is safe. The test on the list's final status
  was wrong the other way too: `false; echo x` on one line ran on. The
  decision moved from call.go to `shellexec.RunStmt`, which knows which
  command failed and can stop there. The exemption reaches into a file
  sourced by an exempt command (`State.errExitOff`), as in bash 5, zsh and
  ksh; bash 3.2 and dash drop it there. TestErrExitLists was checked row
  by row against bash 5.2. The warnings in chapters 9 and 18 are gone.

- **N-080** · raised `2026-1222-1530-n072-n073-the-book-replayed` · closed 2026-12-22, `2026-1222-1530-n072-n073-the-book-replayed`
  **`command -v name` answers.** `command` was only a prefix, so
  `command -v fzf` looked for a program named `-v`. It prints a program's
  path, an alias's definition, or a builtin's or Go function's name, and
  gives status 1 for a name that is none of these; `-V` is `type`. It
  works alone, in a pipeline and in the background (TestCommandV). With
  it, `command echo x &` runs the program, as `command echo` does
  everywhere else.

- **N-079** · raised `2026-1222-1530-n072-n073-the-book-replayed` · closed 2026-12-22, `2026-1222-1530-n072-n073-the-book-replayed`
  **A file that sources itself is an error.** It ran until the Go stack
  overflowed, which nothing can recover, so it ended the process, an
  embedding host's too. `source` now stops at 200 files deep and names the
  likely cause, as runaway function calls already did. The session goes on
  afterwards (TestSourceOfItself).

- **N-077** · raised `2026-1222-1530-n072-n073-the-book-replayed` · closed 2026-12-22, `2026-1222-1530-n072-n073-the-book-replayed`
  **A sourced file's names are known to the lines after it.** When the
  classifier meets a `source` or `.` whose path is plain from the line
  (text, `~`, a `$VAR` already set), it classifies that file too, for the
  names it leaves at top level, and declares them from there on. So
  `hello("Ada")` and `limit = 4` after `source lib.grsh` are Go. The
  session finds and reads the files (`internal/runner/sourced.go`),
  regular ones only, each once per unit, and only when a unit is run: the
  editor's per-keystroke classify does not look. A path computed in Go
  stays unknown, and LANGUAGE.md says what works then. Done without
  asking because the reference and the book already promised it.

- **N-078** · raised `2026-1222-1530-n072-n073-the-book-replayed` · closed 2026-12-22, `2026-1222-1530-n072-n073-the-book-replayed`
  **`grsh init` keeps only lines that grsh accepts.** `refusal`
  (accept.go) puts each line through the classifier and the transform,
  and looks in the resulting tree for what parses but means something
  else: `[[`, `source` of a zsh script, `{x}` in double quotes, options to
  `export` and `command`. A refused line becomes a comment under a TODO
  with grsh's own message, which often gives the grsh spelling. Lines are
  judged whole: an array or a string over several lines used to leave its
  middle active, so the usual `plugins=( git ... )` ran `git` at every
  start. TestTranslatedFileRuns runs the result in a session: no output,
  and the good lines take effect.

- **N-073** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-22, `2026-1222-1530-n072-n073-the-book-replayed`
  **The parts of the book that had not been run, run.** Chapter 3's
  clone, `go install`, `--version` and playground, from a new HOME on
  macOS and in a fresh `golang:1.26` container on Linux. The `curl`
  snippet against the live address. Chapter 10's `mail` line and chapter
  15's `ssh` line, with stand-in commands that print what they were
  given. Chapter 14's startup file and its `mkcd` at a real prompt, and
  `grsh init` in a scratch HOME. The whole book on Linux, by N-072's test
  with a Linux pty: only external commands differ (`ls` columns and
  errors, `wc` and `uniq -c` padding, 148 for Ctrl+Z), and the book's
  README says so now. Found N-077 and N-078. Not run: chapter 3's
  `rm -r ~/grsh-book`, and real mail or ssh.

- **N-072** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-22, `2026-1222-1530-n072-n073-the-book-replayed`
  **The book is replayed by a test.** `internal/repl/book_test.go` runs
  all 134 recorded outputs, a fresh HOME and playground per chapter, in
  about 8 s: scripts and `$ ` commands by grsh, prompt sessions in the
  real loop on a pty. The shell there is the test binary started again,
  with a reader in place of the line editor, so no terminal emulator is
  needed and Ctrl+Z and `ls` columns are real. TestBookListings checks
  the programs shown against docs/book/examples, chapter 17's transform
  output and the links. A block that nothing says how to replay is an
  error. Checked by planting seven mistakes in a copy of the book, all
  caught, and by replaying on the walker. It found one real mistake: a
  chapter 12 example, new with N-069, used a function it did not define.
  Chapter 15's timing example also had a tighter limit than its point
  needs, and is now safe on a busy machine. macOS only, as the outputs
  are.

- **N-066** · raised `2026-1221-0012-n064-one-allocation-per-call` · closed 2026-12-22, `2026-1222-1500-n076-n066-n071-n075-results-and-tags`
  **A two-value return allocates nothing.** newCallScope spells out a slot
  of two beside the slot of one, so a call of `func(...) (T, error)` with
  up to four parameters is one allocation, down from two. Named results
  use the slot as well, in `namedResults.read`, and so does the walker,
  whose `return a, b` grew its slice by append: 4 allocations to 2. The
  return statement takes the slot in one place now (`takeRet`). Three
  results still build a slice. A loop over a `(int, error)` function is
  about 3% faster, and fib(29) is within noise. TestCallAllocations has a
  row per layout, and TestReturnSlotOfTwoIsPerCall checks that no two
  calls share a slot.

- **N-071** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-22, `2026-1222-1500-n076-n066-n071-n075-results-and-tags`
  **LANGUAGE.md no longer says `%T` prints storage.** Checked first: `%T`
  of a P, a `[]P`, a `*P` and a `map[P]int` all name P. The bullet below
  it was stale as well, saying that two identical `type` declarations are
  told apart by `==`, `p.(P)` and map keys. N-008 made them one type, and
  running them says so. It is rewritten.

- **N-075** · raised `2026-1222-1409-n069-n068-n074-json-returns-captures` · closed 2026-12-22, `2026-1222-1500-n076-n066-n071-n075-results-and-tags`
  **Struct tags are read.** buildStructType keeps each field's tag, and
  `jsonFieldsOf` (json.go) works out once per type what json.Marshal
  writes, by encoding/json's rules: the name, `-`, `omitempty`,
  `omitzero`, `string`, a name it cannot use, and two fields under one
  name. All of them, not the three the item named, since an option that is
  silently ignored was the defect. A tag is part of the signature, so P
  declared again with other tags is another P, and part of an anonymous
  struct's type, as in Go. Checked against encoding/json with the test's
  own Go declaration run as the script's, tags with mistakes in them
  included, and in the `json_structs` golden. In the book, chapter 12. A
  script's own `IsZero` method is not consulted by `omitzero`.

- **N-076** · raised `2026-1222-1409-n069-n068-n074-json-returns-captures` · closed 2026-12-22, `2026-1222-1500-n076-n066-n071-n075-results-and-tags`
  **A result is held to its declared type.** `fitReturn` converts each
  unnamed result as a parameter converts its argument, so
  `func half() float64 { return 1 }` returns 1.0 and `half()/2` is 0.5, not
  0. A wrong type and too few values are refused at the return, in Go's
  words, before the defers run. Containers and `any` stay dynamically
  typed, as they are for parameters, with one addition: a result declared
  `error`, named or not, takes only an error, so `return $(make)` from a
  `func() error` no longer hands back make's output as one. A script type
  with an `Error` method passes. The types are resolved once per closure
  and kept behind its parameters in the same slice, because Closure is at
  the top of its size class. A call allocates what it did
  (TestCallAllocations); a closure built and called in a loop body
  allocates one more (`closure-in-body`, 8 to 9). fib(29) user CPU went up
  about 4%, some 7 ns a call. Checked by multivalue_test.go and a
  differential case.

- **N-074** · raised `2026-1222-1116-n067-captures-are-shell-to-the-classifier` · closed 2026-12-22, `2026-1222-1409-n069-n068-n074-json-returns-captures`
  **An unclosed `$(...)` in Go is an error on its own line.** consumeGo
  returns ScanCapture's message as `openCaptureErr`, which is not
  ErrIncomplete, so the prompt reports it at once and a script names the
  capture's line, not the end of the file. The item suggested ending the
  line there and leaving the report to the transform. That would have
  missed `f := func() string { return $(echo hi }`, whose open brace still
  asks for more, and any later incomplete line would have hidden the
  message. BlankCapture now returns the error rather than false. The
  reference oracle changed with it, and the differential tests compare
  which error and which line, not only that there was one. Checked by
  TestUnclosedCaptureIsRefused, a TestErrorPositions case and 405k fuzz
  runs.

- **N-068** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-22, `2026-1222-1409-n069-n068-n074-json-returns-captures`
  **`return g()` fits the declared results.** `fitReturn` (multivalue.go)
  applies the `:=` rule in callClosure, once for the walker and the
  compiler, before the defers run. A capture gives its output and leaves
  the status to `status()`; a `(T, error)` call gives T or aborts. The
  item's worry, that this drops a capture's error, is what `x := $(cmd)`
  already does. It was wider than reported: `return v.(string)` from a
  `func(any) string` failed the same way, passing on the ok value. What
  the rule cannot fit is refused at the return (`too many return values:
  have (int, string), want (int)`); a function that declares no results
  may still `return g()`. `x := ($(cmd))`, refused for its parentheses, is
  fixed too. Checked by multivalue_test.go, two differential cases and a
  golden (`return_capture`). The workaround is out of the book (chapters
  7, 18).

- **N-069** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-22, `2026-1222-1409-n069-n068-n074-json-returns-captures`
  **`json.Marshal` writes a script struct as its fields.** The registry's
  Marshal and MarshalIndent go through interp/json.go, which walks the
  parts of a value that can hold something of grsh's own (structs,
  pointers, funcs, and containers of them or of `any`) and leaves the rest
  to encoding/json. Fields come in order and lower-case ones are left out,
  as in Go. `json.Marshal(&p)` used to write `{}` and a func its syntax
  tree; a pointer is now what it points at, and a func is `json:
  unsupported type: func`. Not a MarshalJSON method, as the item asked:
  that would call json.Marshal per field, with no shared state, and
  `n.Next = &n` would overflow the stack and kill the shell. It is
  json's own cycle error now. Checked by json_test.go, whose expectations
  are encoding/json's output for the equivalent Go values, and a golden
  (`json_structs`). The workaround is out of the book (chapters 12, 18).
  Struct tags are still ignored: N-075.

- **N-067** · raised `2026-1222-1037-the-grsh-book` · closed 2026-12-22, `2026-1222-1116-n067-captures-are-shell-to-the-classifier`
  **A capture's interior is shell to the classifier too.** The transform's
  scanShellParen moved to classify/capture.go as `ScanCapture`, the one
  definition of where a `$(...)` ends. `BlankCapture` uses it to
  overwrite the interior with spaces when go/scanner returns the `$`, in
  consumeGo and in tokensOf. The second matters as much: trackGoLine
  acted on the interior, so `p := $(type ls)` declared a Go variable ls
  and an unquoted brace moved the block depth. `$(echo \()` and
  `$(echo [)` failed the same way as `//`. The highlighter had the same
  flaw and now paints a capture as shell, closed or not. The workaround is
  out of the book (chapters 7, 12, 18). Checked by capture_test.go, a
  golden (`capture_slashes`), and five mutations, all caught.

- **N-064** · raised `2026-1220-2354-n036-compile-ast-to-closures` · closed 2026-12-21, `2026-1221-0012-n064-one-allocation-per-call`
  **A script function call allocates once.** The frame is a value in a
  reused `[]frame`, not a pool: a call that defers nothing pays an
  append, and popFrame copies the frame out and clears its slot before
  the defers run. The parameter scope, its bindings and a one-value
  return slot are one block (`newCallScope`, spelled out for 0-4
  bindings, with and without the slot). The compiled `return x` TAKES
  the call's slot through `Interp.retBuf`, which callClosure sets and
  restores around the body. Taken means read, then cleared, so each slot
  is written once and a caller may hold the returned slice. The
  closure-call shape went from 6 to 3 allocations per iteration (walked:
  9 to 7) and from 174 to 136 ns/iter (−22%). fib(27) user CPU went from
  0.09s to 0.07s. `TestCallAllocations` pins each layout in both modes.
  `TestReturnSlotIsPerCall`, the frame-reuse tests and six new
  differential cases are each confirmed to fail when their rule is
  broken.

- **N-036** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-12-20, `2026-1220-2354-n036-compile-ast-to-closures`
  **The AST compiles to closures (internal/interp/compile.go).** Tiered,
  not a rewrite: every statement of a unit, every function body and
  every loop the walker reaches is built once into Go closures that
  mirror the walker's cases one for one and call the same helpers, so
  the rules cannot drift. A node kind the compiler does not cover goes
  back to the walker, which stays the definition of the language. That
  answers "not before the surface settles": new surface lands in the
  walker and is compiled when it is worth it (N-065). Three wins:
  dispatch paid once; names resolved through a slot that scans the
  small inner scopes and caches the global position (exact, because
  scopes are append-only; a nearer shadow is always seen); `int op int`
  inline. A block that declares nothing runs in its parent's scope.
  `Closure.src` moved into a shared per-literal holder, so a Closure is
  still 80 bytes. **Measured 1.8-1.9x, not the 5-10x estimated.**
  User CPU: fib(27) 0.16s → 0.09s, a 2M-iteration loop 0.25s → 0.13s.
  Per-iteration allocations 3/4/5/9/11 → 2/2/4/6/10. The rest of the
  cost is not dispatch: two boxed ints per iteration of the plain loop
  (`Value = any`, ~17% of its profile) and a call's four allocations
  (N-064). 5-10x needs unboxed, statically resolved slots, which is a
  change of value representation, not of evaluator. `GRSH_INTERP=walk`
  runs the walker alone; the whole suite passes both ways.
  `TestCompiledMatchesWalker` (40 scripts, output and errors identical),
  `TestCompiledCodeIsWhatRuns`, the slot tests and
  `TestLoopAllocationShape` (per mode) check it.

- **N-059** · raised `2026-1202-1435-n047-builtins-as-pipeline-stages` · closed 2026-12-02, `2026-1202-1927-n059-readline-and-read-refused`
  **`read` is Go: `readLine()`, and `read` is refused with its
  spellings.** The user chose (c). `readLine(prompt...) (string,
  error)` returns one line of the session's stdin
  (shellexec/linein.go). It takes exactly one line, so a later `cat`
  gets the rest: a regular file is read a chunk at a time and seeked
  back, and a pipe or tty a byte per read. A fd waits in select(2)
  (macOS poll does not take devices). Ctrl+C ends the wait and is left
  pending, so even `line, _ := readLine()` abandons the unit. The prompt
  goes to stderr on a tty only, and the end follows bufio.Scanner.
  `read` is refused before the `$PATH` lookup (macOS `/usr/bin/read`
  dropped the line), alone, in a pipeline and with `&`, status 127, and
  `type read` says so. `command read` still runs the program. Checked
  by `linein_test.go` (three stdin kinds), a runner test with a real
  `cat` on a file and a pipe, `TestReadLineEndToEnd` on a pty (prompt,
  typed line, Ctrl+C → `[130]`), and 13 mutations, all caught.

- **N-049** · raised `2026-1202-1054-n005-pointers-and-arrays` · closed 2026-12-02, `2026-1202-1913-n049-split-to-roadmap-and-non-goals`
  **What pointers and arrays (N-005) left behind: three parts done,
  three split off.** Done: (5) a struct clause variable is
  per-iteration, implicit `&` included
  (`2026-1202-1114-n049-struct-clause-vars-per-iteration`). (1) a slice
  of an array aliases it, through owned boxes (array.go), so
  `sort.Ints(a[:])` sorts `a`, with `copy(buf[:], "s")` alongside. (4) a
  pointer keys a map by its location (pointer.go, `keyFor`). Both are in
  `2026-1202-1158-n049-array-aliasing-pointer-keys`. (1)'s residue (a
  call's result, `get().Arr[:]`, `[1]*T`) is documented and pinned. The
  user took the item's recommendation for the rest: (2) pointer
  containers check targets → Roadmap as N-061; (3) an array of structs
  as a map key → Roadmap as N-062; (6) an element receiver is the
  struct in hand → Non-goals as N-063.

- **N-060** · raised `2026-1202-1453-n057-unnamed-method-receiver` · closed 2026-12-02, `2026-1202-1858-n060-unnamed-method-params`
  **A method's unnamed parameters are named `_`.** The all-named form,
  for both receiver spellings: `func (t T) f(int)` emits `func(t T, _
  int)`. go/scanner finds the list's closing paren across lines, past
  strings and comments. go/parser decides named versus unnamed, so
  `(P, P)` counts as two types. Each `_ ` is its own ColEdit
  (transform/params.go).

- **N-058** · raised `2026-1202-1435-n047-builtins-as-pipeline-stages` · closed 2026-12-02, `2026-1202-1840-n058-printf-test-builtins`
  **`printf`, `test` and `[` run inside the shell.** Three `inProcess`
  entries, so no fork in any position. `printf` (printf.go) follows
  bash 5's printf.def: every conversion the item listed plus `%u` and
  the float ones, `-+ 0#` flags, `*` width/precision, C's number
  parsing (`0x`, `010`, `'A`), bytes-counted width, POSIX's carry-on
  on a bad number. `test`/`[` (testcmd.go) ports test.c, argument-count
  rules and grammar both, with bash's status-2 messages. `-v`, `%(fmt)T`,
  `%a`, and test's `-v`/`-R`/`-o OPT` are refused by name. Matches
  `/bin/bash` over ~190 differential cases; 600 `[ ] && printf` lines
  go from 1.29 s to 0.03 s.

- **N-057** · raised `2026-1202-1415-n055-declared-error-in-assignment` · closed 2026-12-02, `2026-1202-1453-n057-unnamed-method-receiver`
  **`func (T) f()` parses: the method hoist takes an unnamed
  receiver.** methodRe's receiver-name group is optional, and a
  missing name is emitted as `_`, so `func (T) Get(k int)` hoists to
  `__m_T_Get := func(_ T, k int)`. A bare `T` would be wrong:
  `func(T, k int)` parses as two ints named T and k. The ColEdit is
  unchanged. Pinned by the emitted head of every receiver spelling, two
  position cases, and a `Unit` type in the struct_methods golden.
  Raised N-060 (a method's own unnamed parameters).

- **N-056** · raised `2026-1202-1415-n055-declared-error-in-assignment` · closed 2026-12-02, `2026-1202-1448-n056-var-spec-multi-value`
  **`var a, b = g()` binds every result, by `:=`'s rules.** evalDecl
  sends a spec with values to the new declareValues. It first runs
  Go's arity check (`missing init expr for c`, `extra init expr 3`).
  One name keeps eval1's single-value rule. Many names go through
  assignRHS, which now takes the target count and the right side, so
  the count check, the declared-error drop, `$(...)` and comma-ok
  apply as they do for `a, b := g()`. The spec's type converts every
  name. Every value is evaluated, converted and typed before any name
  is bound, which is Go's VarSpec scope, so `var x, y = y, x` swaps
  from the outer pair. `var a, b, c int = 1, 2` and `var a, b = 1, 2,
  3` were silently accepted before and are now refused. A one-name var
  costs what `:=` costs per iteration.

- **N-047** · raised `2026-1127-2004-n026-n023-n003-globstar-braces-completion-builtins` · closed 2026-12-02, `2026-1202-1435-n047-builtins-as-pipeline-stages`
  **Builtins are pipeline stages and background jobs, as recorded
  stages.** Neither of the item's options was taken. A builtin that only
  reports (the `inProcess` five, `jobs`, `history`, `type`, a listing
  `alias`, `dirs` without `-c`) reads no stdin, so it runs to completion
  as the pipeline is set up (at launch for `&`). Its fd1/fd2 writes are
  recorded and then played into its stdio, through a feeder goroutine
  when the destination is the pipe. It is never running while job
  control is, so the first external stage leads the group and takes the
  terminal, ^Z / `kill %1` / `SignalForeground` reach the processes,
  and `$!` for `echo x | cat &` is cat's pid. Fixes `echo -e ... | cat`
  printing "-e" on macOS. 300× `echo | true` drops from 0.51 s to ~0.
  Builtins that change the shell are still refused, now with the reason.
  Classifier rule 4a takes `type NAME | ...`. The design is in
  stage.go's file comment. Raised N-058 (`printf`, `test`) and N-059
  (`read`).

- **N-055** · raised `2026-1202-1403-n054-spread-and-loud-errors` · closed 2026-12-02, `2026-1202-1415-n055-declared-error-in-assignment`
  **`x := g()` drops g's last result only when g declares it `error`.**
  assignRHS now asks `in.lastSig.errLast()`, as N-054's singleOf does,
  instead of judging the trailing value. A nil `*P` and a nil error are
  the same untyped nil, so `x := pair()` for `func pair() (int, *P)`
  used to bind 7. It is now refused as Go refuses it. The new check has
  no value-based fall-back, so `x := g()` and `upper(g())` cannot
  disagree about the same g. Count mismatches now use Go's wording
  (assignMismatch): `1 variable but pair returns 2 values`, `2
  variables but 3 values`, `f() (no value) used as value`, with
  `$(...)` and `func literal` named as written, at the right side's
  column. Also fixed: `x := (v.(int))` no longer counts the assertion's
  ok value. Raised N-056 (`var a, b = g()`) and N-057 (unnamed method
  receiver).

- **N-054** · raised `2026-1202-1329-n051-n052-named-results-map-entry-stores` · closed 2026-12-02, `2026-1202-1403-n054-spread-and-loud-errors`
  **A multi-value call as an argument: Go's spread, the taught idiom
  kept, and no error silently dropped.** The user chose (c) plus an
  exact-arity rule. `f(g())` with g the only argument spreads as Go
  does when g has no trailing error (`add(two())`, `fmt.Println(two())`,
  methods, `defer`), with a count mismatch worded as Go's `too many` /
  `not enough arguments in call to f: have (...), want (...)`. When g's
  last result is `error`, it spreads only into an f that declares
  exactly g's results (`must(readFile(p))`); otherwise f gets g's value
  and a non-nil error aborts, as `x := g()` does, so `lines(readFile(p))`
  and `fmt.Println(json.Parse(...))` keep working and
  `lines(readFile("nope"))` no longer runs on `""`. The same rule covers
  every other single-value context (operands, conditions, builtins'
  arguments), where any other multi-value call is refused with Go's
  `multiple-value g() (value of type (...)) in single-value context`.
  `$(...)` stays exempt. Builtins never spread. "Trailing error" is read
  from g's DECLARED results (`Interp.lastSig`, recorded by callClosure
  and callReflect), so `(int, *P)` returning nil spreads and prints
  `<nil>`, as in Go. multivalue.go.

- **N-053** · raised `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros` · closed 2026-12-02, `2026-1202-1342-n054-n031-n053-spread-question-browser-ci-reslice`
  **A slice expression is bounded by capacity, and `s[i:j:k]` works.**
  `evalSlice` checked the high index against the length, so `xs[:2]` on
  a `make([]int, 0, 4)` was refused; `sliceBoundsErr` now bounds a slice
  by `cap` and words every refusal as Go's runtime does. Found on the
  way: the full slice expression was parsed and its third index ignored
  -- `ys[0:1:2]` kept all of ys's capacity, so an append wrote into ys
  where Go reallocates -- now `Slice3`. And as the item foresaw, slots a
  reslice brings into view are filled with zero structs if they are nil
  (`make`'s length-only fill and append's growth leave nil storage), so
  `make([]P, 0, 3)[:3][2] == P{}`; a slot that held a struct keeps it.
  Checked by 9 lines and 5 messages against `go run`; three mutations
  fail them; slicing benchmarks within noise.

- **N-031** · raised `2026-0830-2003-a-process-per-visitor` · closed 2026-12-02, `2026-1202-1342-n054-n031-n053-spread-question-browser-ci-reslice`
  **The tour's browser test runs on a Linux CI image.** Checked in a
  Debian 13 container (`golang:1.26.1`, arm64) with no system Chrome and
  a Playwright 1.65 Chromium in `~/.cache/ms-playwright`: discovery found
  it (`chrome-linux-arm64/chrome`), and the check found two harness bugs
  a macOS run never hit, both fixed in `browser_test.go`. (1) Chromium's
  sandbox does not start in a container -- as root it refuses, as an
  ordinary user Docker's seccomp blocks its user namespaces -- so the
  browser exited at once (`read after Target.createTarget: EOF`); Linux
  now launches with `--no-sandbox`, as Playwright does by default. (2)
  `navigate` returned before the page loaded, so the first check ran in
  `about:blank` and threw; it now waits for the page. After both,
  `GRSH_TOUR_REQUIRE_BROWSER=1` runs all five subtests green as root
  and as a normal user, fails (not skips) with no browser, and still
  runs on macOS. *Not checked:* a Puppeteer cache -- Chrome for Testing
  has no linux-arm64 build to install on this machine.

- **N-052** · raised `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros` · closed 2026-12-02, `2026-1202-1329-n051-n052-named-results-map-entry-stores`
  **What lies inside a map entry's value is not assignable.** The item's
  premise was half right: on a MISS the write went to a dropped zero, but
  on a HIT `m[k].X = 5` wrote into the map's own struct (a map read hands
  back the stored pointer), as did `m[k].Inc()` and `m[k][0] = 9` on a
  map of arrays. Go refuses all of them; grsh now does, with the
  compiler's exact messages. `place.inMap` marks a field or array element
  reached through a map entry with no pointer between (a byte in the
  place's padding); `store` and `&` refuse it. A field store or pointer
  method whose chain may lie in a map (`mayLieInMap`: the root index's
  container is a map, or an array in one) is resolved as a place; every
  other one keeps the value path, with the filter's read reused
  (`fieldReceiver`), so element stores stay within noise (new
  `BenchmarkElementStore`; resolving them all as places cost ~30%).
  Checked by 12 refusals worded as `go build` words them and 6 legal
  shapes against `go run`; three mutations fail them. *Residue:* a store
  into a call's struct result (`f().X = 1`) still writes a temporary
  that is dropped, where Go refuses it.

- **N-051** · raised `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros` · closed 2026-12-02, `2026-1202-1329-n051-n052-named-results-map-entry-stores`
  **Named results work.** The classifier now records every ident in a
  func header's parenthesised groups up to the body (receiver,
  parameters, results) -- which also fixes a METHOD's parameters, whose
  assignments (`f = f * 2`) ran as shell commands. `callClosure` binds
  named results at fresh typed zeros (`bindResults`, parameters' typing
  rule via `bindingType`), assigns a `return`'s values before the
  deferred calls run, and returns what the results hold afterwards, so
  a deferred `err = ...` after `recover()` reaches the caller. A wrong
  type or count is positioned at the return. Checked by 13 programs
  against `go run`, 3 error cases and 10 classifier cases (5 fail on
  the old rule); two mutations fail them; FuzzClassifyFile and
  FuzzSessionEvalGoOnly 30 s clean; call benchmarks within noise, bytes
  and allocations unchanged.

- **N-050** · raised `2026-1202-1158-n049-array-aliasing-pointer-keys` · closed 2026-12-02, `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros`
  **A second interpreter builds container zeros as its own struct.**
  Storage owners stay process-wide; the zero is resolved where it is
  built. A StructType records its interpreter's id (`home`, a number so
  the global owner table cannot keep an interpreter alive), and
  `Interp.structIn` maps a foreign owner to this interpreter's type by
  signature, behind a one-entry cache. `zeroStore` takes the struct to
  build (a TypeDesc's ST for make, `var`, array literals and field
  zeros; `slotStruct` for a map miss, comma-ok and `clear`). `clear` on
  a `[][N]P` now refills zero structs too (it left nil ones). Checked by
  `TestASecondSessionBuildsItsOwnZeroStructs` (7 shapes, each run in a
  session after one that minted the types) and a `clear` case; three
  mutations each fail them; `map-miss-struct` and loop benchmarks within
  noise.

- **N-048** · raised `2026-1127-2051-n008-one-struct-type-per-shape` · closed 2026-12-02, `2026-1202-1311-n048-n050-iface-struct-keys-second-session-zeros`
  **A struct in a `map[any]` key is one key per value.** `keyFor` now
  takes the map's key type; when it is an interface, `keyIn` encodes a
  struct into the same minted key a `map[P]` holds, boxed in the
  interface, so Go's map compares it field by field. `range` decodes
  those keys back to the script's struct before ordering
  (`decodeIfaceKeys`), so `k.(P)`, `k == P{1}` and the field-wise order
  hold. An incomparable struct fails with Go's `hash of unhashable type
  P` (recoverable), and an array of structs gets the typed map's refusal,
  where both used to key by address. Checked by 9 programs against `go
  run` (`TestStructKeysInAnInterfaceMapMatchGo`) and 4 grsh-specific
  tests; disabling either half fails them; map and loop benchmarks
  within ±1%.

- **N-027** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-12-02, `2026-1202-1241-n027-exit-status-whatever-ran-last`
  **A unit's status is whatever ran last.** User's call: bash's rule,
  not "a bound-err `$()` doesn't count" (that fixed one of four leaking
  shapes). The interpreter stamps `State.GoStmtSeq` with `StatusSeq` at
  the start of every statement; `RunSource` reads equal as "Go ran
  after the last command" and sets 0. A statement that ran shell inside
  it (`x := $(false)`) counts as shell; a loop's post statement doesn't
  count; a unit ending in a Go error is 1. Only the final status (exit
  code, prompt `[n]`) changed: `status()`/`ok()`/`$?` inside a unit
  still read the last pipeline. Loop benchmarks within noise.

- **N-005** · raised `2026-0828-0113-script-struct-types-in-type-position` · closed 2026-12-02, `2026-1202-1054-n005-pointers-and-arrays`
  **Pointers and fixed-size arrays.** A pointer is a *place* -- a
  variable's binding, a slice or array element, a struct field, a heap
  cell -- that `&x` hands out and `*p` reads and writes (`pointer.go`);
  `&x` is interned per scope, and pointer receivers get a real pointer.
  An array is a native `[N]T` in an interface: `a[i] = v` copies, writes
  and stores back through the array's own place, and `copyOnStore` copies
  an array of structs. `Next *Node` may name the struct being declared. A
  line starting `*p = ...` classifies as Go (rule 7b). Checked against
  `go run` on 46 programs; residue is N-049.

- **N-008** · raised `2026-0828-1145-minted-struct-map-keys` · closed 2026-11-27, `2026-1127-2051-n008-one-struct-type-per-shape`
  **An identical re-declaration is one type.** User's call: one key type,
  not identity-per-declaration. `buildStructType` interns each
  `*StructType` per interpreter by its signature (`Interp.structBySig`,
  guarded by `sameDeclaration`), so a re-declared `P` *is* the first P —
  `m[P{1}]` finds the old key, and `==`, `x.(P)` and type switches agree.
  A type declared in a loop is one type, as in Go. The three tests that
  pinned two StructTypes in one map still hold — `declare` uses a fresh
  interpreter per call, and minted types are process-wide — so they were
  re-commented, not re-baselined.

- **N-046** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2033-n045-n030-n046-n031-loop-cap-option-test-hardening`
  **`TestConsumeGoLinear` counts tokens, not time.** `goSrc.scanned`
  counts what consumeGo lexes (one increment per token); the test now
  asserts 8x the lines lex at most 9x the tokens — deterministic, so the
  bound is tight where the timing version needed 16x and still flaked.

- **N-030** · raised `2026-0829-0926-ordering-a-map-costs-more-than-decoding-it` · closed 2026-11-27, `2026-1127-2033-n045-n030-n046-n031-loop-cap-option-test-hardening`
  **`growForRest`'s estimate is pinned.** `TestGrowForRestHoldsTheRest`:
  after the first entry, n−1 more of the same width fit without a
  reallocation and the written content survives, including an empty or
  a 4 KiB first entry. A caller-level allocation comparison was tried
  and dropped — a render allocates per entry for other reasons, so it
  cannot isolate the slab — which the test file records.

- **N-045** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2033-n045-n030-n046-n031-loop-cap-option-test-hardening`
  **The loop cap is a session option, off by default.** The constant
  100M in `evalFor` predated Ctrl+C reaching loop heads and mostly
  failed legitimate long loops (~11 s). It is now
  `Interp.SetLoopLimit`, set from `runner.Options.MaxLoopIterations`
  and the public `grsh.Options.MaxLoopIterations` (EMBEDDING.md); 0, the
  default, is no cap — a runaway loop runs until Ctrl+C / Interrupt, as
  in Go and bash. `TestMaxLoopIterations`.

- **N-044** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2028-n042-n043-n044-same-line-labels-fragment-columns-positions`
  **End-of-input errors are positioned.** The classifier attaches the
  1-based line an unfinished statement starts on (`lineno`) and the
  runner turns it into `name:line`: `s.grsh:2: incomplete Go statement
  at end of script`. A trailing label has its own message, `label outer
  has no statement after it`, and still matches `ErrIncomplete` so the
  REPL keeps reading. `TestIncompleteInputIsPositioned`.

- **N-043** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2028-n042-n043-n044-same-line-labels-fragment-columns-positions`
  **`{expr}` errors carry the script's column.** The interpreter now
  receives the unit's text (`RunUnitSource`), and `parseFragment`
  anchors a fragment where `{src}` is written — on the statement's line
  or, for a backslash-continued shell line, the line it is actually on,
  which fixes the LINE there too — via `AddLineColumnInfo`. `echo hi
  {nope}` reports `1:10` (was `1:1`). Falls back to line-only placement
  when the text is not found. `TestFragmentErrorsAreAtTheirScriptColumn`.

- **N-042** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2028-n042-n043-n044-same-line-labels-fragment-columns-positions`
  **A same-line label works with shell lines in the loop.**
  `classify.stripLabel` looks through `label:` when a `for`/`switch`/
  `select` follows; it is applied to the classifier's keyword rule, to
  `consumeGo`'s head token, to the reference oracle's `opensBlock` (so
  the two stay equivalent — `FuzzConsumeGoMatchesRef` ran 45 s clean) and
  to the breadcrumb. `TestSameLineLabelOpensABlock`; LANGUAGE.md shows
  both forms.

- **N-025** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2023-n014-n024-n025-tour-shutdown-units-cap-gitdir`
  **`%g` follows a `.git` file.** In a worktree or submodule `.git` is a
  file holding `gitdir:`; `gitBranch` now reads HEAD from there
  (relative paths against the file's directory), and the first `.git`
  found ends the walk — inside a submodule it used to walk on up and
  print the parent repository's branch. `TestGitBranchFollowsAGitdirFile`.

- **N-024** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2023-n014-n024-n025-tour-shutdown-units-cap-gitdir`
  **`~/.grsh_units` is bounded.** The file skips a unit identical to the
  one before it (the in-memory session keeps every unit, since `session
  save` is a script); on open, consecutive repeats collapse and the file
  is capped at the newest 10000 units once it is 25% over, rewritten
  atomically (temp + rename, 0600) and only when that changed something.
  `TestUnitHistoryIsBounded`.

- **N-014** · raised `2026-0830-2003-a-process-per-visitor` · closed 2026-11-27, `2026-1127-2023-n014-n024-n025-tour-shutdown-units-cap-gitdir`
  **Mostly already fixed by N-001, finished here.** The in-process
  shutdown no longer waits out a running command — checked by the new
  `TestInProcessShutdownDoesNotWaitForASleepingStudent`, which passes on
  the old code too, because Kill now raises the interrupt request and the
  list is abandoned at the next pipeline. Added the rest:
  `localEngine.Close` repeats Kill until it gets the lock (the remote
  engine's answer, for a Kill that lands before evaluation starts), and
  `-in-process` now warns at startup that one student's command makes
  the others wait.

- **N-012** · raised `2026-0830-0920-phase-4-polish` · closed 2026-11-27, `2026-1127-2019-n008-n010-n011-n012-key-identity-question-tutor-polish`
  **The panel fits the terminal.** `wrapProse` prints a paragraph as
  authored when every line fits (width−2) and otherwise reflows it at
  word boundaries, keeping `code`/**bold** spans whole and never
  touching indented lines; FORMAT.md now tells authors that line length
  is theirs up to 72 columns and what happens past it. The chapter-1
  golden was re-baselined (9 lines, each now under the 64-column rule).
  `TestWrapProse`.

- **N-011** · raised `2026-0830-0920-phase-4-polish` · closed 2026-11-27, `2026-1127-2019-n008-n010-n011-n012-key-identity-question-tutor-polish`
  **Skips survive a resume.** `Record.Skipped` is saved with the place
  and restored with the hint state; a finished chapter saves 0. The
  progress table gains a `skipped` column, added by `AddColumn` when an
  older database lacks it (old rows read 0). `TestSkipsSurviveAResume`,
  `TestProgressStoreMigratesTheSkippedColumn`.

- **N-010** · raised `2026-0830-0920-phase-4-polish` · closed 2026-11-27, `2026-1127-2019-n008-n010-n011-n012-key-identity-question-tutor-polish`
  **`:back` crosses a chapter boundary.** On a chapter's first step it
  switches to the previous chapter opened at its last step
  (`engine.jumpBack` → `chapterOpts.AtLastStep`, in both hosts), in a
  fresh playground; on the curriculum's first step it still says so.
  `TestBackCrossesAChapterBoundary`.

- **N-007** · raised `2026-0828-1110-struct-container-storage-types` · closed 2026-11-27, `2026-1127-2014-n005-n006-n007-type-switches-nested-keys-percent-t`
  **`%T` names the script's types.** fmt answers `%T` from
  `reflect.TypeOf` before any Formatter, so a struct printed
  `*interp.StructVal` and a `[]P` the minted carrier with its tag. The fmt
  formatting functions now go through `stdlibreg.withTypeNames`, which
  appends each `%T`'s name (from `interp.valTypeName`, the same spelling
  error messages use: `P`, `[]P`, `map[string][]P`, `func`) as an extra
  argument and rewrites the format with explicit indexes, so `%T %[1]v`
  still prints the value. Checked by `TestWithTypeNames` (13 formats)
  and `TestPercentTNamesScriptTypes`.

- **N-006** · raised `2026-0828-0937-struct-map-keys` · closed 2026-11-27, `2026-1127-2014-n005-n006-n007-type-switches-nested-keys-percent-t`
  **A struct map key nested in a container may elide its type.**
  `TypeDesc` now carries the element's full descriptor (`el`, set by
  `typeOf` for slices and maps, read by `Elem`), so `[]map[P]int{{{1}:
  2}}`, `map[string]map[P]int` and `map[Q]map[P]int` all know their
  inner key is the declared P — still never a guess from the shape
  registry; a same-shaped Q is refused. The pinned-divergence test
  became `TestStructMapKeyElisionWhenNested`.

- **N-004** · raised `2026-0825-2126-round2-smoke-pass-status-fix` · closed 2026-11-27, `2026-1127-2014-n005-n006-n007-type-switches-nested-keys-percent-t`
  **Already done** — stale when this run reached it: commit 650f70d
  ("Round 2: ^E / End accept ghost text", 2026-08-25) overrides the
  `end-of-line` command to accept the suggestion, covered by
  `TestReefEndOfLineAcceptsGhost`.

- **N-003** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · closed 2026-11-27, `2026-1127-2004-n026-n023-n003-globstar-braces-completion-builtins`
  **The everyday builtins exist.** `pushd`/`popd`/`dirs`, `type` (alias,
  builtin, Go function via `Interp.IsFunc`, `$PATH`), `history` (the
  REPL's units through `Session.SetHistory`) and `exec` (refused when
  embedded or with no command) are builtins; `echo` (bash's `-n -e -E`),
  `true`, `false`, `pwd` and `:` run in-process as a simple command —
  300 `true`s 0.38 s → ~0 — and as the external program in a pipeline,
  so nothing that worked stopped working. `type NAME` with one word
  classifies as the builtin (Go's `type` always has a type after the
  name). Checked by `TestInProcessEcho`, `TestInProcessTrueFalsePwd`,
  `TestDirStack`, `TestTypeBuiltin`, `TestHistoryBuiltin`,
  `TestExecRefusals`, `TestTypeBuiltinVersusDeclaration`. **Split off as
  N-047:** builtins as pipeline stages, and with them `read`, `test`/`[`
  and `printf` in-process.

- **N-023** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2004-n026-n023-n003-globstar-braces-completion-builtins`
  **Completion inserts shell words, and Tab no longer doubles the typed
  word.** (a) File candidates are backslash-escaped (`my\ file.txt`,
  `a\{b\}.go`) and `currentWord` understands `\ `; (b) the `$PATH`
  cache is rebuilt when `$PATH` changes or a PATH directory's mtime
  moves, checked at most once a second; (c) `$HO`/`${HO` complete from
  the environment; (d) `cd`/`pushd` offer directories only, including
  for an empty word. **Found on the way, worse than any of the four:**
  in the default (reeflective) editor every Tab completion inserted the
  typed word twice (`cat plai` → `plaiplainname.txt`) — `completeReef`
  called `.Prefix(word)`, which prepends to values, where it meant to set
  `PREFIX`, the text to replace. Checked by `TestCompletionShellWords` (4
  subtests) and, through the real editor on a pty,
  `TestReefCompletesAFilenameWithASpace`, which fails on the old code.

- **N-026** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-2004-n026-n023-n003-globstar-braces-completion-builtins`
  **`**` globs and brace lists work.** `shellexec.glob` walks a `**`
  segment with bash-globstar rules (hidden names skipped, symlinked
  directories not descended), and the `glob()` builtin shares it.
  Brace lists use the rule the item proposed: a `{...}` with a comma at
  Go nesting depth 0 and no blank — or an integer/letter range — is a
  list; everything else stays `{expr}`, and inside double quotes nothing
  is a list. Expanded at parse time (bash's order), capped at 10000
  words, and a redirect target that expands to several is "ambiguous".
  Checked by `TestBraceExpansion` (including the forms that must stay
  Go) and `TestGlobStar`; `FuzzShellparseParse` ran 45 s clean over it.

- **N-002** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · closed 2026-11-27, `2026-1127-1951-n028-n029-n002-transform-tests-fuzzing-bash-hints`
  **Bash habits fail with the grsh spelling in the message.** shellparse
  refuses `$((…))` (naming `{…}`), backticks (naming `$(...)`; `` \` ``
  stays literal), `$'…'` (naming a Go string) and adds a hint to a failed
  `function f()` line; `command not found` for `local`, `declare`,
  `function`, `set`, `eval`, `trap`, `exec`, `let`, `then`/`fi`/`do`/
  `done`/`while`/`until`/`esac`/`[[` appends the grsh way
  (`shellexec/bashhint.go`); a Go parse error on a bash-shaped `if …;
  then`, `for … in …; do` or `case … in` line names Go's form
  (`runner.bashSyntaxHint`), and a genuine Go typo on such a line does
  not. Checked by `TestBashHabitsNameTheGrshSpelling`,
  `TestNotFoundNamesTheGrshSpelling`, `TestBashControlFormsGetAHint`,
  `TestBashSyntaxHintShapes`. *Left to N-026:* `echo {1,2,3}` — the fix
  there is to make brace lists work, not to hint at them.

- **N-029** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · closed 2026-11-27, `2026-1127-1951-n028-n029-n002-transform-tests-fuzzing-bash-hints`
  **The four planned fuzz targets exist and found five bugs.**
  `FuzzShellparseParse` (no panic, deterministic), `FuzzClassifyFile`
  (chunks tile the source), `FuzzHeredocAgreement` (classify's
  `scanHeredocs` against shellparse, the documented sync hazard) and
  `FuzzSessionEvalGoOnly` (pure Go through a whole session, never
  "grsh internal error"; refuses any input naming a process- or
  file-touching identifier, runs in a temp dir under an interrupt).
  Fixed: the shell crashed outright on `x := "a\` (transform's string
  scan ran past the line; the session's panic backstop now covers the
  front end too); and four heredoc-scanner divergences, each of which
  made the classifier swallow the next lines as a body the parser never
  reads — `#` after `;`/`&`/`|` is a comment, `#` after a `>&N` dup is a
  comment, a `<<` inside `$(...)` owns no body, and `"…{expr}…"` /
  `"…$(…)…"` hold their own quotes. Each target ran clean afterwards
  (heredoc 3 min / 24M execs, session 2 min, classify and shellparse
  40 s+).

- **N-028** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · closed 2026-11-27, `2026-1127-1951-n028-n029-n002-transform-tests-fuzzing-bash-hints`
  **`internal/transform` has tests.** The main one is a property over all
  51 golden scripts: parse the emitted Go and require every identifier
  and literal the script spelled to map back (via `//line` and
  `OrigCol`) to that same text in the script; plus the line-count
  promise, each rewrite in isolation, capture skipping inside
  strings/comments, `baseTab`, `OrigCol`'s three regions, and error
  positions. Breaking `OrigCol` makes 47 tokens fail. It found one real
  defect, fixed here: a grouped `import (...)` was collapsed onto its
  first line, so `"nope"` on line 3 reported `1:22`; each `__import` now
  sits on its own path's line with column edits, and the error is at the
  path (`3:2`), checked by `TestImportErrorIsAtTheFailingPath`.

- **N-013** · raised `2026-0830-2003-a-process-per-visitor` · closed 2026-11-27, `2026-1127-1925-n017-n009-n013-panic-typed-vars-tour-jobs`
  **A background job ends with its chapter.** Every pipeline has its own
  process group, so only the shell knows the job pgids, and it now ends
  them: `JobTable.KillAll` (SIGKILL, plus SIGCONT for a stopped job),
  exposed as `runner.Session.KillJobs`, called from
  `tutor.chapterRun.teardown` — the one teardown every host's exit takes
  (Driver.Close, chapter switch, the terminal tutor). Checked by
  `TestChapterTeardownEndsBackgroundJobs` (both exits; confirmed to fail
  with the kill removed) and, through the real worker process,
  `TestABackgroundJobEndsWithItsWorker`. *Still open:* a worker the
  parent has to SIGKILL (`forceStop`, after an unanswered close) gets no
  chance to run the teardown, so its jobs survive that path.

- **N-009** · raised `2026-0829-1837-nan-key-range-crash` · closed 2026-11-27, `2026-1127-1925-n017-n009-n013-panic-typed-vars-tour-jobs`
  **A variable holds its declared type.** A binding carries an optional
  `*TypeDesc` and `Env.Assign` applies it through `coerceField`, the
  struct field's rule, so declaration, assignment and field store agree.
  `var x T` always types x; `:=` infers only from a self-typed expression
  (literal, operator, conversion, struct literal, registry call with a
  concrete result), never from a call, index or field read whose static
  type may be an interface. Scalar and struct parameters convert their
  arguments; containers do not, so they still alias. Also added: the
  sized numeric types and `pkg.Type` in type position, sized conversions,
  and a refusal for an overflowing literal. Cost: ~5% on a script
  function call, within noise on plain loops, after shrinking a scope's
  default capacity to keep it in its old size class. Checked by
  `TestAVariableHoldsItsDeclaredType` (22 cases, including the ones that
  must stay dynamic). *Not done:* arithmetic on a sized type still
  computes in `int` (`%T` of `i8+1` is `int`); only the store converts.

- **N-017** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-27, `2026-1127-1925-n017-n009-n013-panic-typed-vars-tour-jobs`
  **`panic`, `recover`, `print`, `println`, `clear`, `new` are
  predeclared** and implemented (`interp/panic.go`). A panic is an error
  that unwinds like any other; `popFrame` parks a recoverable one on the
  frame while its defers run, and `recover()` takes it only from a frame
  pushed as a deferred call (`frame.deferOf`), which is Go's "called
  directly" rule. Runtime errors recover as `runtime error: …`; Ctrl+C
  and `exit` do not. A recovered function returns its results' zero
  values. `new(T)` is refused with a reason until there are pointers.
  Checked by `TestPanicRecover` (10 rules), `TestPanicUnrecovered`,
  `TestRecoverDoesNotStopInterruptOrExit`, `TestPrintClearNew` and, for
  the classification itself, `TestGoBuiltinsClassifyAsGo`.

- **N-041** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  **Errors inside a function defined in an earlier input printed
  `:0:0:`.** Found while fixing N-020. Every Run has its own fileset and a
  closure's body was resolved against the *caller's*; at a prompt that is
  every function. Each `Closure` now carries the parse it came from and
  `callClosure` installs it for the body. The REPL renders such an error
  as `in boom, line 2 of an earlier input: …`. Checked by
  `TestErrorInEarlierUnitHasAPosition` and
  `TestLoopNamesFunctionForEarlierInputError`.

- **N-022** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  Scope lookups hashed the name at every level. `Env` now holds its
  bindings in a slice with the values inline (an index only past 8 names,
  i.e. the globals). `fib(27)` 0.26s → 0.15s; a call's allocations 11 → 9;
  `TestLoopAllocationShape` re-baselined to 3 / 4 / 5 / 9 / 11.

- **N-021** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  Every expression allocated a slice to return one value. `eval1` now
  answers single-valued kinds directly, literals are parsed once per unit,
  single-target assignments skip `assignRHS`, and a `Closure` keeps its
  flattened parameters. Plain loop 240 → 111 ns/iter and 11 → 3
  allocations per iteration; a 2M-iteration script 0.57s → 0.26s.

- **N-020** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  Error columns. The directive is `//line name:1:1` now, and
  `transform.Result.OrigCol` maps emitted columns back on the lines the
  transform rewrites (func/method hoist, `$()` captures). The REPL caret
  had never fired outside its own unit test; `TestLoopShowsCaretForRuntimeError`
  drives it for real, and `TestErrorColumnsAreScriptColumns` derives each
  expected column from the source text. *Still open:* `incomplete Go
  statement at end of script` carries no position (see N-044).

- **N-019** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  `$?`, `$$`, `$!` (and the braced forms) expand. `$!` waits out the
  launch so `cmd & echo $!` works on one line, and survives the job being
  reaped. **This reverses a documented stance** — LANGUAGE.md said "There
  is no `$?`"; it now says both spellings read one status. If the old
  stance was the point, the alternative is to reject `$?` with a hint
  rather than print it literally, which was the actual bug.

- **N-018** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  Shell-side errors no longer print serr's frame context.
  `shellexec.userText` renders `[loc: ]message[ (facts)][ — hint]`;
  `TestUserTextHidesInternals`, `TestPipelineErrorIsClean`.

- **N-016** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  Labeled `break`/`continue` are implemented, on `for`, `range` and
  `switch`. A label line is its own Go chunk (it must not reach
  `consumeGo`); a stray or unknown label is a positioned error. Checked by
  `TestLabeledBranches`, `TestLabelErrors`, `TestLabelLineIsItsOwnChunk`
  and the golden `labels.grsh`. *Left open as N-042:* the same-line form.

- **N-015** · raised `2026-1118-1515-audit-reliability-performance-usability` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  Named numeric types have arithmetic, comparison and bit operations
  (`2 * time.Second`, `time.Since(t) < time.Minute`, `d == 0`), unary
  minus, and `time.Duration(n)` as a conversion. More permissive than Go
  where grsh cannot tell a constant from a variable; documented in
  LANGUAGE.md §Go subset. `TestNamedNumericArithmetic`.

- **N-001** · raised `2026-0824-1627-round1-bugfixes-and-interactive-ux` · closed 2026-11-18, `2026-1118-1515-audit-reliability-performance-usability`
  **Ctrl+C stops evaluation.** A pending-interrupt request on the shell
  state (`shellexec/interrupt.go`), raised by the REPL's SIGINT goroutine,
  by a foreground child that died of SIGINT, and by the embedding API's
  `Interrupt()`/`Kill()`; taken at every statement, every `for` head,
  between pipelines of a list or chain, and by `wait`, `fg` and
  `time.Sleep`. Deferred functions still run. Status 130. Along the way:
  `wait` (and `fg` on a running background job) could not be interrupted
  at all — the shell was held until the job ended. Checked by
  `TestInterruptStopsEvaluation` (8 shapes), `TestInterruptRunsDefers`,
  `TestInterruptAbandonsWait`, `TestChildKilledBySIGINTAbandonsTheList`,
  and on a real terminal by `TestCtrlCStopsEvaluationEndToEnd`, which was
  confirmed to fail with either delivery route disabled. *Not covered:* a
  blocking registry call other than `time.Sleep` still runs to completion
  before the request is seen.
