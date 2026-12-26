// Package shellexec executes shell ASTs from shellparse: word expansion,
// pipelines, redirections, and builtins.
//
// Environment variables use the real process environment (os.Setenv et al)
// and cd changes the real working directory — grsh is single-threaded per
// script, and this keeps globbing, child processes, and relative paths
// consistent for free.
package shellexec

import (
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"
)

// State is the mutable shell state threaded through execution.
type State struct {
	LastStatus int
	// StatusSeq counts writes to LastStatus. It exists so a caller that
	// spans both legs of the language can ask "did a shell command actually
	// run in this unit?" without inspecting the AST: snapshot the counter
	// before evaluating and compare after. An unchanged counter means
	// LastStatus is left over from some earlier unit and the caller owns
	// what the status should be. See Session.RunSource, which uses it to
	// give a Go-only unit a status of its own instead of letting a stale
	// shell failure stand.
	//
	// A counter rather than a bool because there is no natural place to
	// clear a flag: the shell leg has many entry points (pipelines, $()
	// capture, && / || chaining) and no single "unit finished" hook.
	StatusSeq uint64
	// GoStmtSeq is the value StatusSeq had when the interpreter last
	// started a statement. interp.evalStmt writes it at the top of every
	// statement. Session.RunSource compares it with StatusSeq to tell which
	// leg ran LAST in a unit: equal means a statement started after the
	// last shell status write and no shell has run since, so Go had the
	// final word and the unit's status is 0, as bash's would be after a
	// trailing `echo` or assignment (N-027).
	//
	//	ls /nope            GoStmtSeq = 7, then StatusSeq 7 -> 8 (status 1)
	//	fmt.Println("x")    GoStmtSeq = 8    -> equal: Go ran last, status 0
	//	ls /nope            GoStmtSeq = 8, StatusSeq 8 -> 9: shell last, 1
	//
	// A statement that runs shell inside it (a $() capture, a {expr}
	// interpolation, a call into a func that runs a command) moves
	// StatusSeq past its own stamp, so it counts as shell, like bash's
	// `x=$(false)`, which leaves 1. Stamping at the start rather than the
	// finish gives the same answer for that reason, and avoids a wrapper
	// frame on the interpreter's hottest path.
	//
	// The zero value is not ambiguous where it is read. RunSource consults
	// it only after the shell spoke in the unit, and then StatusSeq is at
	// least 1, so an untouched 0 cannot match it.
	//
	// It does not change LastStatus during a unit. status(), ok() and $?
	// still read the last shell pipeline's status, so
	// `ls x; n := 1; if !ok() {...}` keeps seeing the failure; only the
	// unit's FINAL status (a script's exit code, the prompt's [n]) is
	// decided by which leg ran last.
	GoStmtSeq   uint64
	ErrExit     bool // abort script when a statement-position command fails
	PipeFail    bool // pipeline status = rightmost nonzero, not just the last
	Interactive bool // REPL session: enables job control (own pgroups, ^Z)
	Embedded    bool // host-embedded session: own fg pgroups (cancelable), no tty ownership
	Aliases     map[string]string
	ScriptName  string   // $0
	ScriptArgs  []string // $1.. / $@ / $#

	// The embedded foreground process group. Guarded by its own mutex
	// because SignalForeground is the one State entry point that runs on
	// a different goroutine than the (single-threaded) evaluator: the
	// host's cancel button fires while Eval is blocked in Wait.
	fgMu   sync.Mutex
	fgPgid int

	// SourceFn runs another script in the current session (the `source`
	// builtin). Wired up by the runner to avoid an import cycle.
	SourceFn func(path string) error
	// sourceDepth is how many `source`s are running, one inside another.
	sourceDepth int

	// errExitOff is above zero while a command runs whose failure the script
	// is going to look at: an && or || follows it (runTested), or it is in a
	// capture or sh(), which hand the failure over (Run). Such a command can
	// hold statements of its own, in a sourced file or in a func called from
	// {expr}, and errexit must leave those alone too, or
	// `source lib.grsh || echo "no lib"` would end the script before its
	// fallback ran. A count and not a flag, since a sourced file can have
	// chains and captures of its own. bash 5, zsh and ksh do the same for
	// chains; bash 3.2 and dash forget the exemption inside `source`.
	errExitOff int

	// failed is the step that failed last, by its number (Step.Event), or 0 if
	// what failed last was no step. Kept while there is a Recorder, and to be
	// asked right after a nonzero status, when it says what that came from. For
	// a `source` it is the command in the file.
	failed int64

	// unwind is about an error on its way up; see cleanups.go.
	unwind

	// IO is where the statement running now reads and writes: its commands,
	// fmt.Println, sh(), readLine, and the stderr of its captures. The
	// runner sets it to the session's streams, so an embedded host never
	// gets stray writes to the real terminal it owns.
	//
	// It is one value that everybody asks, at the time of use, because
	// `source` swaps it for as long as the file runs. That is how
	// `source f > out` and `$(source f)` get what f prints. When each of the
	// readers above had a copy from the start of the session, f's output
	// went to the terminal, past both (N-087).
	IO Stdio

	// Recorder and Trace see every pipeline and job after expansion and before
	// it runs; see recorder.go. nil, the usual case, is off.
	//
	// They are two fields and not a list because they are not alike. The
	// Recorder decides whether a step runs, and there can be only one that
	// does. The Trace is told about what is going to run, and xtrace(true) can
	// put it there at any time, in a run that is being recorded as in any other.
	Recorder Recorder
	Trace    Recorder

	// WrapGo, when set, stands between the script and the Go functions it can
	// call: it is given each one where it is looked up, by the name a script
	// uses ("time.Now", "readFile"), and returns what is called in its place.
	// It is how the Recorder sees what the script does without a command.
	WrapGo func(name string, fn any) any
	// At is where the Go function that is running was called. Kept only while
	// there is a Recorder.
	At Loc

	// Dir, when set, has the current directory instead of the operating system.
	// It is for a script that must not notice that it is somewhere else
	// (journal.Plan). Everything of the shell that asks where it is or goes
	// elsewhere does so through Getwd and Chdir.
	Dir Dir

	// Jobs tracks background (&) jobs for this session.
	Jobs *JobTable

	// DirStack is pushd's stack, oldest first (the current directory is
	// not on it; dirs prints it first).
	DirStack []string

	// History returns the session's input units, oldest first, for the
	// history builtin; nil outside the REPL. GoName reports whether a
	// name is a Go function the session can call, for the type builtin.
	// Both are set by the layers above, to avoid an import cycle.
	History func() []string
	GoName  func(name string) bool

	// intr is the pending Ctrl+C request; see interrupt.go.
	intr interruptState
}

func NewState() *State {
	return &State{Aliases: map[string]string{}, Jobs: NewJobTable()}
}

// errExitActive reports whether a failing statement should end the script
// now. Never at an interactive prompt, where one failed command would close
// the whole shell.
func (st *State) errExitActive() bool {
	return st.ErrExit && !st.Interactive && st.errExitOff == 0
}

// exemptErrExit turns errexit off until the function it returns is called:
//
//	defer st.exemptErrExit()()
//
// The restore has to be deferred. A panic in Go code called from a command is
// recovered further up, in a session that may live on, and a count left raised
// would disable errexit for good.
func (st *State) exemptErrExit() (restore func()) {
	st.errExitOff++
	return func() { st.errExitOff-- }
}

// setForegroundPgid records (or with 0, clears) the process group of
// the embedded foreground pipeline currently running.
func (st *State) setForegroundPgid(pgid int) {
	st.fgMu.Lock()
	st.fgPgid = pgid
	st.fgMu.Unlock()
}

// SignalForeground delivers sig to the whole foreground process group
// of an embedded session. Returns false when no external pipeline is
// running (builtins and pure-Go evaluation are not signalable).
func (st *State) SignalForeground(sig syscall.Signal) bool {
	st.fgMu.Lock()
	pgid := st.fgPgid
	st.fgMu.Unlock()
	if pgid == 0 {
		return false
	}
	return syscall.Kill(-pgid, sig) == nil
}

// Stdio is the trio of streams a command runs with.
type Stdio struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// currentOut and currentErr write to whatever stream IO has at the time of
// the write. They are for what can outlive a `source`: a file run with its
// output redirected may leave `say := fmt.Println` behind, and that has to
// follow the caller's streams afterwards, not a file that has been closed. A
// bash function does the same.
type (
	currentOut struct{ st *State }
	currentErr struct{ st *State }
)

func (w currentOut) Write(p []byte) (int, error) { return w.st.print(w.st.IO.Out, p) }
func (w currentErr) Write(p []byte) (int, error) { return w.st.print(w.st.IO.Err, p) }

// print writes p to out, if the Recorder has no objection.
func (st *State) print(out io.Writer, p []byte) (int, error) {
	if !st.mayPrint(out) {
		return len(p), nil
	}
	return out.Write(p)
}

// TraceErr is Err for a Trace, whose lines are not the script's: they are not
// what a Watcher is asked about in Print.
func (st *State) TraceErr() io.Writer { return traceErr{st} }

type traceErr struct{ st *State }

func (w traceErr) Write(p []byte) (int, error) { return w.st.IO.Err.Write(p) }

// Out and Err are the streams of IO, for Go code to keep.
func (st *State) Out() io.Writer { return currentOut{st} }
func (st *State) Err() io.Writer { return currentErr{st} }

// OSStdio inherits the process's own streams (interactive tools work).
func OSStdio() Stdio {
	return Stdio{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
}

// ExitErr is returned by the exit builtin; it propagates up to main.
type ExitErr struct{ Code int }

// Dir is where a session is, as far as the script can tell.
type Dir interface {
	Getwd() (string, error)
	Chdir(dir string) error
}

// Getwd is os.Getwd for the script.
func (st *State) Getwd() (string, error) {
	if st.Dir != nil {
		return st.Dir.Getwd()
	}
	return os.Getwd()
}

// Chdir is os.Chdir for the script.
func (st *State) Chdir(dir string) error {
	if st.Dir != nil {
		return st.Dir.Chdir(dir)
	}
	return os.Chdir(dir)
}

func (e ExitErr) Error() string { return fmt.Sprintf("exit %d", e.Code) }

// WordEvaluator evaluates {expr} Go interpolations found in shell words.
// A string result is one field; a []string result splices into several.
// It is nil until the Go engine milestone wires the interpreter in.
type WordEvaluator interface {
	EvalGoExpr(src string) (fields []string, err error)
}

// SetStatus records the status of an executed pipeline. Every write to
// LastStatus goes through here so StatusSeq cannot drift from it — the
// counter's whole value is the guarantee that it ticks exactly when the
// shell leg has spoken.
func (s *State) SetStatus(status int) {
	s.LastStatus = status
	s.StatusSeq++
}
