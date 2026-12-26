package shellexec

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/serr"
)

// Run executes a command list and returns the status of the last pipeline.
// User-level failures (command not found, bad redirect) print to stderr and
// surface as a nonzero status, like bash; the error return is reserved for
// exit requests (ExitErr) and internal failures.
//
// Run ignores errexit. Its callers ($() captures and the sh() builtin) hand
// the failure to the script as a value, so the script gets to decide.
// Statements go through RunStmt.
//
// The exemption covers everything the list runs, as an && or || after a
// command does. Without that, the statements of a file sourced in here, which
// go through RunStmt, ended the script from inside `x, err := $(source f)`,
// and err was never set (N-084). bash also runs such a file to its end, since
// a command substitution starts with `set -e` off.
func Run(st *State, list *shellparse.CmdList, ev WordEvaluator, stdio Stdio) (int, error) {
	defer st.exemptErrExit()()
	return runList(st, list, ev, stdio)
}

// RunStmt is Run for a command list in statement position, where errexit
// applies: a failure that bash's `set -e` would act on ends the list at once
// and comes back as ExitErr with the failing status.
//
// The test is made here, after each item, and not by the caller on the final
// status. A final status cannot say which command failed, and both answers it
// gave were wrong (N-070):
//
//	list               final status   bash              testing the final status
//	false && echo x    1              goes on: tested   ended the script
//	false; echo x      0              stops at false    went on to echo
//
// See runAndOr for which failures count, and State.errExitOff for how the
// exemption reaches into a sourced file.
func RunStmt(st *State, list *shellparse.CmdList, ev WordEvaluator, stdio Stdio) (int, error) {
	return runList(st, list, ev, stdio)
}

// runList is the loop behind Run and RunStmt. Whether errexit applies is the
// state's to say, since it depends on what is around the list, too.
func runList(st *State, list *shellparse.CmdList, ev WordEvaluator, stdio Stdio) (int, error) {
	status := 0
	for _, ao := range list.Items {
		// An interrupt abandons the rest of the list: `sleep 5; sleep 5`
		// must not start its second sleep after Ctrl+C killed the first.
		// Checked before every item including the first, so a request
		// raised while Go code was running stops a command from starting.
		if st.TakeInterrupt() {
			return 128 + int(syscall.SIGINT), ErrInterrupted
		}
		var err error
		tested := false
		if ao.Background {
			// The status is the launch's, not the job's: a job that fails
			// later never trips errexit (bash agrees), a refused launch does.
			status, err = launchJob(st, ao, ev, stdio)
		} else {
			status, tested, err = runAndOr(st, ao, ev, stdio)
		}
		if err != nil {
			return status, err
		}
		st.SetStatus(status)
		// ErrExit is read after the item has run, not once per list: an
		// item can switch it on (`source strict.grsh; false`).
		if status != 0 && !tested && st.errExitActive() {
			// In an sh() it would be the script's to handle, and no end.
			if w := st.watcher(); w != nil && st.handOvers == 0 {
				w.Tripped(st.failed)
			}
			return status, ExitErr{Code: status}
		}
	}
	return status, nil
}

// Capture runs a command list buffering stdout, with trailing newlines
// trimmed (command substitution semantics). Stdin and stderr are the running
// statement's (State.IO), or the process's in a State that has none.
func Capture(st *State, list *shellparse.CmdList, ev WordEvaluator) (string, int, error) {
	var buf captureBuffer // a step finds its own output in it (recorder.go)
	in, errW := st.IO.In, st.IO.Err
	if in == nil {
		in = os.Stdin
	}
	if errW == nil {
		errW = os.Stderr
	}
	if st.Embedded {
		// The host owns the real stdin (often a raw-mode tty); a $()
		// child reading it would steal the host's input, so embedded
		// substitutions read EOF instead.
		in = eofReader{}
	}
	status, err := Run(st, list, ev, Stdio{In: in, Out: &buf, Err: errW})
	return strings.TrimRight(buf.String(), "\n"), status, err
}

// runAndOr runs a chain of pipelines joined by && and ||. Its status is that
// of the last pipeline that ran.
//
// tested reports that this was not the chain's final pipeline, which is
// bash's rule for what errexit ignores. An && or || after a command means the
// script is looking at its status, so a failure there is an answer, not an
// accident. Only the final pipeline has nobody looking:
//
//	a && b          a fails: tested       b fails: trips errexit
//	a || b          a fails: b runs       b fails: trips errexit
//	a && b || c     a or b fails: c runs  c fails: trips errexit
//	a || b && c     b fails: tested       c fails: trips errexit
//
// It is about position and not about && itself: `true && false` still trips.
func runAndOr(st *State, ao *shellparse.AndOr, ev WordEvaluator, stdio Stdio) (status int, tested bool, err error) {
	// ran is the index of the last pipeline that ran, the one status is from.
	ran, final := 0, len(ao.Pipes)-1
	run := func(i int) (int, error) {
		if i < final {
			return runTested(st, ao.Pipes[i], ev, stdio)
		}
		return runPipeline(st, ao.Pipes[i], ev, stdio)
	}

	status, err = run(0)
	if err != nil {
		return status, false, err
	}
	for i, op := range ao.Ops {
		st.SetStatus(status)
		// Same rule inside a chain: after Ctrl+C, `a || b` must not run b
		// as the "fallback" for a command the user cancelled.
		if st.TakeInterrupt() {
			return 128 + int(syscall.SIGINT), false, ErrInterrupted
		}
		if op == shellparse.AndOp && status != 0 {
			continue
		}
		if op == shellparse.OrOp && status == 0 {
			continue
		}
		ran = i + 1
		status, err = run(ran)
		if err != nil {
			return status, false, err
		}
	}
	return status, ran < final, nil
}

// runTested runs a pipeline whose status an && or || is about to look at, with
// errexit off for everything inside it.
func runTested(st *State, pl *shellparse.Pipeline, ev WordEvaluator, stdio Stdio) (int, error) {
	defer st.exemptErrExit()()
	return runPipeline(st, pl, ev, stdio)
}

func runPipeline(st *State, pl *shellparse.Pipeline, ev WordEvaluator, stdio Stdio) (int, error) {
	if len(pl.Cmds) == 1 {
		return runSimple(st, pl.Cmds[0], ev, stdio)
	}
	return runPipes(st, pl.Cmds, ev, stdio)
}

// runSimple runs a single (non-piped) command: builtin or external.
//
// It is in two halves, for the recorder between them (recorder.go). This one
// works out what the command is and touches nothing: runResolved opens the
// redirections and runs it.
func runSimple(st *State, cmd *shellparse.Command, ev WordEvaluator, stdio Stdio) (int, error) {
	words, err := ExpandWords(st, cmd.Words, ev)
	if err != nil {
		return st.wordErr(stdio, err)
	}
	redirs, err := resolveRedirs(st, cmd.Redirs, ev)
	if err != nil {
		return st.wordErr(stdio, err)
	}
	if len(words) == 0 && len(redirs) == 0 {
		return 0, nil // `$UNSET` on its own: no command, and nothing to record
	}
	assigns, rest := splitAssignPrefix(words)
	argv := expandAlias(st, rest)
	if !st.recording() {
		return runResolved(st, assigns, argv, redirs, stdio)
	}
	step := &Step{Pipes: [][]Stage{{{Assigns: assigns, Argv: argv, redirs: redirs}}}, Loc: st.locOf(ev)}
	return st.record(step, stdio, func(v Verdict) (int, error) {
		redirs, stdio := v.rewire(redirs, stdio)
		return runResolved(st, assigns, argv, redirs, stdio)
	})
}

// runResolved is the second half of runSimple. argv is after aliases.
func runResolved(st *State, assigns, argv []string, redirs []resolvedRedir, stdio Stdio) (int, error) {
	sio, closers, err := applyResolved(redirs, stdio)
	defer closeAll(closers)
	if err != nil {
		return userErr(stdio, err)
	}
	if len(argv) == 0 {
		if len(assigns) > 0 {
			// Bare FOO=bar would create a shell variable namespace parallel to
			// Go's — grsh's model is "variables are Go", so reject with the
			// two supported spellings.
			return userErr(stdio, serr.New("shell assignment is not supported",
				"hint", `use FOO := "bar" (Go) or export FOO=bar (environment)`))
		}
		// Redirections only (`> file` truncates), or an alias for nothing.
		// The second used to index argv[0] and fail as an internal error.
		return 0, nil
	}

	written := argv // with the `command` that is stripped below
	force := false
	if commandOption(argv) {
		return runBuiltin(st, argv[0], argv[1:], sio)
	}
	if argv[0] == "command" && len(argv) > 1 {
		argv, force = argv[1:], true
	}
	if !force && isBuiltin(argv[0]) {
		return runBuiltin(st, argv[0], argv[1:], sio)
	}
	// kill with a %job spec is ours; plain-pid kill stays external.
	if !force && argv[0] == "kill" && hasJobSpec(argv[1:]) {
		return builtinKillJob(st, argv[1:], sio)
	}
	// echo, true, false, pwd and `:` without the fork (see inProcess; in
	// a pipeline the same functions run as a recorded stage, stage.go).
	if fn := inProcess[argv[0]]; !force && fn != nil {
		return fn(argv[1:], sio)
	}
	// `read` and any other name that must not reach $PATH (bashhint.go).
	if !force && isRefused(argv[0]) {
		return refuseCommand(sio, argv[0])
	}

	c := exec.Command(argv[0], argv[1:]...)
	c.Stdin, c.Stdout, c.Stderr = sio.In, sio.Out, sio.Err
	if len(assigns) > 0 {
		c.Env = append(os.Environ(), assigns...)
	}
	if tty, ok := interactiveTTY(st, stdio); ok {
		stages := []Stage{{Assigns: assigns, Argv: written, redirs: redirs}}
		return runForegroundJobControl(st, []*exec.Cmd{c}, stages, []string{strings.Join(argv, " ")}, nil, tty, stdio, nil)
	}
	if embeddedPgroup(st) {
		return runForegroundEmbedded(st, []*exec.Cmd{c}, []string{strings.Join(argv, " ")}, nil, sio, nil)
	}
	if err := c.Run(); err != nil {
		st.noteExecErr(err)
		return externalStatus(sio, argv[0], err)
	}
	return 0, nil
}

// syncWriter serializes writes to a shared non-file writer. Pipeline
// commands each get an exec copy goroutine for buffer-backed stderr;
// without this they race on the same bytes.Buffer.
type syncWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// runPipes runs cmd1 | cmd2 | ... with real OS pipes.
// The pipeline status is the last command's status (bash default).
func runPipes(st *State, cmds []*shellparse.Command, ev WordEvaluator, stdio Stdio) (int, error) {
	n := len(cmds)

	// Wrap shared non-file writers once per distinct writer (identity is
	// preserved so exec's Stdout==Stderr fd dedup still applies).
	mu := &sync.Mutex{}
	wrapped := map[io.Writer]io.Writer{}
	wrap := func(w io.Writer) io.Writer {
		if w == nil {
			return nil
		}
		if _, ok := w.(*os.File); ok {
			return w
		}
		if sw, ok := wrapped[w]; ok {
			return sw
		}
		sw := &syncWriter{mu: mu, w: w}
		wrapped[w] = sw
		return sw
	}
	stdio.Out = wrap(stdio.Out)
	stdio.Err = wrap(stdio.Err)
	// execs[i] stays nil for a builtin stage (argvs[i] is what it runs);
	// every runner below skips nil entries. See stage.go.
	execs := make([]*exec.Cmd, n)
	argvs := make([][]string, n)
	builtin := make([]bool, n)
	names := make([]string, n)
	// stages is the pipeline as a recorder is shown it, and as the job table names
	// it after a ^Z: before `command` is stripped from the argv that runs.
	stages := make([]Stage, n)

	// Build all commands first so expansion errors abort before anything runs.
	for i, cmd := range cmds {
		argv, err := ExpandWords(st, cmd.Words, ev)
		if err != nil {
			return st.wordErr(stdio, err)
		}
		assigns, argv := splitAssignPrefix(argv)
		argv = expandAlias(st, argv)
		if len(argv) == 0 {
			return st.wordErr(stdio, serr.New("empty command in pipeline"))
		}
		stages[i] = Stage{Assigns: assigns, Argv: argv}
		switch {
		case argv[0] == "command" && len(argv) > 1 && !commandOption(argv):
			argv = argv[1:]
		case isRefused(argv[0]):
			// `cmd | read x` is the commonest form of the habit. Refused
			// here, before any stage starts, so nothing runs half-wired.
			return st.refuseWord(stdio, argv[0])
		case stageBuiltin(argv[0], argv[1:]):
			// Prefix assignments are dropped, as for a simple builtin
			// (see splitAssignPrefix).
			builtin[i], argvs[i] = true, argv
		case isBuiltin(argv[0]):
			return st.wordErr(stdio, refusedStage(argv[0], false))
		}
		names[i] = strings.Join(argv, " ")
		if builtin[i] {
			continue
		}
		execs[i] = exec.Command(argv[0], argv[1:]...)
		if len(assigns) > 0 {
			execs[i].Env = append(os.Environ(), assigns...)
		}
	}

	// Targets and heredoc bodies are expanded here, with the words, and opened
	// in runExpandedPipes: the recorder is asked in between.
	redirs := make([][]resolvedRedir, n)
	for i, cmd := range cmds {
		var err error
		if redirs[i], err = resolveRedirs(st, cmd.Redirs, ev); err != nil {
			return st.wordErr(stdio, err)
		}
		stages[i].redirs = redirs[i]
	}
	p := &expandedPipes{execs: execs, argvs: argvs, builtin: builtin, stages: stages, names: names, redirs: redirs}
	if !st.recording() {
		return runExpandedPipes(st, p, stdio)
	}
	return st.record(&Step{Pipes: [][]Stage{stages}, Loc: st.locOf(ev)}, stdio, func(Verdict) (int, error) {
		// Never again: a builtin that changes the shell cannot be a stage.
		return runExpandedPipes(st, p, stdio)
	})
}

// expandedPipes is a pipeline that is ready to run, with nothing opened yet.
// The slices are parallel, one entry for each stage.
type expandedPipes struct {
	execs   []*exec.Cmd // nil for a builtin stage
	argvs   [][]string  // what a builtin stage runs
	builtin []bool
	stages  []Stage // as written
	names   []string
	redirs  [][]resolvedRedir
}

// runExpandedPipes is the second half of runPipes: it opens the pipes and the
// redirections, starts the stages and waits for them.
func runExpandedPipes(st *State, p *expandedPipes, stdio Stdio) (int, error) {
	n := len(p.execs)
	execs, argvs, builtin, names := p.execs, p.argvs, p.builtin, p.names
	statuses := make([]int, n)

	wiring, err := wireStages(n, builtin, stdio)
	if err != nil {
		return 0, err
	}

	// Per-command redirections override pipe wiring, as in bash. They are
	// all applied before any stage runs, builtin or not, so a failed one
	// leaves nothing half-started.
	var allClosers []io.Closer
	for i := range execs {
		if len(p.redirs[i]) == 0 {
			continue
		}
		sio, closers, err := applyResolved(p.redirs[i], wiring.sios[i])
		allClosers = append(allClosers, closers...)
		if err != nil {
			wiring.abort()
			closeAll(allClosers)
			return userErr(stdio, err)
		}
		wiring.sios[i] = sio
	}
	defer closeAll(allClosers)

	// Builtin stages run now, while nothing else does: recorded, then
	// played into their stdio (pipe-bound output through a feeder).
	for i := range execs {
		if !builtin[i] {
			continue
		}
		rec, err := recordStage(st, argvs[i])
		if err != nil {
			wiring.abort()
			return userErr(stdio, err)
		}
		statuses[i] = rec.play(wiring.sios[i], wiring.pipeOut[i], &wiring.feeding)
		wiring.pipeOut[i] = nil // its feeder owns it now
	}
	for i, c := range execs {
		if c != nil {
			c.Stdin, c.Stdout, c.Stderr = wiring.sios[i].In, wiring.sios[i].Out, wiring.sios[i].Err
		}
	}
	parentFiles := wiring.parentFiles

	// Nothing to start (every stage was a builtin): no process group, no
	// terminal handoff, nothing to wait for.
	if !slices.ContainsFunc(execs, func(c *exec.Cmd) bool { return c != nil }) {
		closeAll(parentFiles)
		return pipelineStatus(statuses, st.PipeFail), nil
	}

	// Interactive terminal: run as a foreground job (own pgroup, ^Z
	// suspends into the job table). parentFiles close after Start there.
	if tty, ok := interactiveTTY(st, stdio); ok {
		return runForegroundJobControl(st, execs, p.stages, names, statuses, tty, stdio, parentFiles)
	}
	// Embedded host: own pgroup so the host can cancel, no tty handoff.
	if embeddedPgroup(st) {
		return runForegroundEmbedded(st, execs, names, statuses, stdio, parentFiles)
	}

	started := make([]bool, n)
	for i, c := range execs {
		if c == nil {
			continue // a builtin stage; its status is already in
		}
		if err := c.Start(); err != nil {
			statuses[i], _ = externalStatus(stdio, c.Path, err)
			continue
		}
		started[i] = true
	}
	// Close the parent's copies so readers see EOF when writers exit.
	closeAll(parentFiles)

	for i, c := range execs {
		if !started[i] {
			continue
		}
		if err := c.Wait(); err != nil {
			// Last command only, as in runForegroundJobControl: a
			// pipeline is interrupted when the stage that decides its
			// status died of the signal, not when any stage did.
			if i == n-1 {
				st.noteExecErr(err)
			}
			statuses[i], _ = externalStatus(stdio, c.Path, err)
		}
	}
	return pipelineStatus(statuses, st.PipeFail), nil
}

// pipelineStatus is the last command's status, or with pipefail the
// rightmost nonzero one (bash `set -o pipefail`).
func pipelineStatus(statuses []int, pipefail bool) int {
	if pipefail {
		for i := len(statuses) - 1; i >= 0; i-- {
			if statuses[i] != 0 {
				return statuses[i]
			}
		}
	}
	return statuses[len(statuses)-1]
}

// resolvedRedir is a redirection with its target already expanded to a
// path (or heredoc body) — safe to apply from a background goroutine
// (no State/ev access).
type resolvedRedir struct {
	shellparse.Redir
	path     string // "" for RedirDup and RedirHeredoc
	hereBody string // expanded body for RedirHeredoc
}

// resolveRedirs expands redirection targets and heredoc bodies (the
// State/ev-touching half).
func resolveRedirs(st *State, redirs []shellparse.Redir, ev WordEvaluator) ([]resolvedRedir, error) {
	var out []resolvedRedir
	for _, r := range redirs {
		if r.FD > 2 || r.DupTo > 2 {
			return nil, serr.New("only file descriptors 0, 1, 2 are supported")
		}
		rr := resolvedRedir{Redir: r}
		if r.Op == shellparse.RedirHeredoc {
			body, err := expandHeredoc(st, r.Here, ev)
			if err != nil {
				return nil, serr.Wrap(err, "in", "heredoc <<"+r.Here.Delim)
			}
			rr.hereBody = body
		} else if r.Target != nil {
			fields, err := ExpandWords(st, []*shellparse.Word{r.Target}, ev)
			if err != nil {
				return nil, err
			}
			if len(fields) != 1 {
				return nil, serr.New("ambiguous redirect", "fields", fmt.Sprint(fields))
			}
			rr.path = fields[0]
		}
		out = append(out, rr)
	}
	return out, nil
}

// applyResolved opens resolved targets in order and layers them over base
// (the fd-only half; goroutine-safe).
func applyResolved(redirs []resolvedRedir, base Stdio) (Stdio, []io.Closer, error) {
	var closers []io.Closer
	fds := map[int]any{0: base.In, 1: base.Out, 2: base.Err}

	open := func(path string, flags int) (*os.File, error) {
		f, err := os.OpenFile(path, flags, 0644)
		if err != nil {
			return nil, serr.Wrap(err, "op", "redirect")
		}
		closers = append(closers, f)
		return f, nil
	}

	for _, r := range redirs {
		switch r.Op {
		case shellparse.RedirOut:
			f, err := open(r.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY)
			if err != nil {
				return base, closers, err
			}
			fds[r.FD] = f
		case shellparse.RedirAppend:
			f, err := open(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY)
			if err != nil {
				return base, closers, err
			}
			fds[r.FD] = f
		case shellparse.RedirIn:
			f, err := open(r.path, os.O_RDONLY)
			if err != nil {
				return base, closers, err
			}
			fds[0] = f
		case shellparse.RedirDup:
			fds[r.FD] = fds[r.DupTo]
		case shellparse.RedirHeredoc:
			// The body goes through a real pipe so the child gets an
			// actual fd (job-control safe; no exec copy goroutines). If
			// the reader exits early, the write fails with EPIPE once the
			// read end is closed by our closers, ending the goroutine.
			pr, pw, err := os.Pipe()
			if err != nil {
				return base, closers, serr.Wrap(err, "op", "heredoc")
			}
			closers = append(closers, pr)
			body := r.hereBody
			go func() {
				pw.WriteString(body)
				pw.Close()
			}()
			fds[r.FD] = pr
		case shellparse.RedirOutErr, shellparse.RedirOutErrApp:
			flags := os.O_CREATE | os.O_TRUNC | os.O_WRONLY
			if r.Op == shellparse.RedirOutErrApp {
				flags = os.O_CREATE | os.O_APPEND | os.O_WRONLY
			}
			f, err := open(r.path, flags)
			if err != nil {
				return base, closers, err
			}
			fds[1], fds[2] = f, f
		}
	}

	out := Stdio{}
	if v, ok := fds[0].(io.Reader); ok {
		out.In = v
	}
	if v, ok := fds[1].(io.Writer); ok {
		out.Out = v
	}
	if v, ok := fds[2].(io.Writer); ok {
		out.Err = v
	}
	return out, closers, nil
}

// splitAssignPrefix strips leading NAME=value words (per-command
// environment, `GOOS=linux go build` style) from argv. Only the prefix is
// inspected, so `dd if=/dev/null` is untouched. Prefix assignments before
// a builtin are stripped but have no effect (builtins run in-process and
// grsh has no temporary-environment mechanism).
func splitAssignPrefix(argv []string) (assigns, rest []string) {
	for i, w := range argv {
		if !isAssignWord(w) {
			return argv[:i], argv[i:]
		}
	}
	return argv, nil
}

// isAssignWord reports whether w is IDENT=... with a valid environment
// variable name.
func isAssignWord(w string) bool {
	eq := strings.IndexByte(w, '=')
	if eq <= 0 {
		return false
	}
	for i := 0; i < eq; i++ {
		c := w[i]
		ok := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}

func expandAlias(st *State, argv []string) []string {
	seen := map[string]bool{}
	for len(argv) > 0 {
		val, ok := st.Aliases[argv[0]]
		if !ok || seen[argv[0]] {
			break
		}
		seen[argv[0]] = true
		argv = append(splitQuoted(val), argv[1:]...)
	}
	return argv
}

// splitQuoted splits an alias value into words, honoring single/double
// quotes and backslash escapes (no expansion — aliases are literal).
func splitQuoted(s string) []string {
	var out []string
	var w strings.Builder
	inWord := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case ' ', '\t':
			if inWord {
				out = append(out, w.String())
				w.Reset()
				inWord = false
			}
		case '\'', '"':
			inWord = true
			q := c
			for i++; i < len(s) && s[i] != q; i++ {
				// Inside double quotes, backslash escapes only \ and ";
				// otherwise it is literal (so "%s!\n" keeps its \n).
				if q == '"' && s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\\' || s[i+1] == '"') {
					i++
				}
				w.WriteByte(s[i])
			}
		case '\\':
			inWord = true
			if i+1 < len(s) {
				i++
				w.WriteByte(s[i])
			}
		default:
			inWord = true
			w.WriteByte(c)
		}
	}
	if inWord {
		out = append(out, w.String())
	}
	return out
}

// userErr reports a user-level failure bash-style: message on stderr,
// status 1, script continues (unless errexit).
//
// An interrupt is the exception. It reaches here when Ctrl+C lands during
// an expansion -- `echo $(sleep 5) $(sleep 5)` -- and it is not a failure
// of this command to report and move past: it is a request to stop, so it
// goes back up the error return with nothing printed.
//
// An exit is the other one. `echo a{f()}b`, where f runs `exit 7` or fails a
// command under errexit, arrives here as an ExitErr from the expansion. It
// used to be printed ("grsh: exit 7") and turned into status 1, and the script
// went on (N-097). Every place that expands words reports through userErr --
// a plain command, a pipeline, a redirection target, a heredoc body, a job's
// launch -- so letting it through here covers them all.
//
// The ExitErr is returned bare, without the "in {f()}" that expandWord wrapped
// around it: builtinSource and the interpreter's callClosure recognise an exit
// by its type and not with errors.As, and it has no message to give context to.
func userErr(stdio Stdio, err error) (int, error) {
	if errors.Is(err, ErrInterrupted) {
		return 128 + int(syscall.SIGINT), err
	}
	if xe, ok := errors.AsType[ExitErr](err); ok {
		return xe.Code, xe
	}
	fmt.Fprintf(stdio.Err, "grsh: %s\n", userText(err))
	return 1, nil
}

// wordErr is userErr for a command that did not get as far as being a step: a
// word of it could not be expanded, or there is no such thing as a pipeline with
// `cd` in it. The Recorder has not heard of it, so the message is not hidden by
// skipping the step, and has to be asked about.
func (st *State) wordErr(stdio Stdio, err error) (int, error) {
	st.failed = 0 // no step to go back to
	if _, isExit := errors.AsType[ExitErr](err); isExit || errors.Is(err, ErrInterrupted) || !st.mayPrint(stdio.Err) {
		stdio.Err = io.Discard // the first two print nothing, and must not count
	}
	return userErr(stdio, err)
}

// refuseWord is the same for refuseCommand.
func (st *State) refuseWord(stdio Stdio, name string) (int, error) {
	st.failed = 0
	if !st.mayPrint(stdio.Err) {
		stdio.Err = io.Discard
	}
	return refuseCommand(stdio, name)
}

// externalStatus converts an exec error into a shell status.
func externalStatus(stdio Stdio, name string, err error) (int, error) {
	if xe, ok := errors.AsType[*exec.ExitError](err); ok {
		// A signaled process reports 128+signal (bash convention), not
		// Go's -1 (kill %1 → wait %1 must yield 143, not [-1] prompts).
		if ws, ok := xe.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return xe.ExitCode(), nil
	}
	if errors.Is(err, exec.ErrNotFound) {
		fmt.Fprintf(stdio.Err, "grsh: %s\n", notFoundText(name))
		return 127, nil
	}
	if errors.Is(err, os.ErrPermission) {
		fmt.Fprintf(stdio.Err, "grsh: %s: permission denied\n", name)
		return 126, nil
	}
	fmt.Fprintf(stdio.Err, "grsh: %s: %v\n", name, err)
	return 126, nil
}

func closeAll(cs []io.Closer) {
	for _, c := range cs {
		if c != nil {
			_ = c.Close()
		}
	}
}
