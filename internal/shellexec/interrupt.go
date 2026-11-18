package shellexec

import (
	"errors"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Interruption: how Ctrl+C stops work that is not a single child process.
//
// A terminal's SIGINT only ever kills the process in front of it. That
// was enough while "the thing running" was always one command. It is not
// enough for a language:
//
//	for {}                                  no child at all -- nothing dies
//	for i := 0; i < 100; i++ { sleep 1 }    the sleep dies, the loop
//	                                        starts the next one: one ^C
//	                                        per iteration to get out
//	sleep 5; sleep 5; sleep 5               same, three times
//	sleep 300 &
//	wait                                    blocked on a channel; the
//	                                        signal reaches nobody
//
// bash handles all of these with one rule: an interrupt abandons the whole
// command list, not just the process that happened to be running. This is
// that rule.
//
// The mechanism is a pending-interrupt request on the State, raised from
// outside the evaluator and converted into ErrInterrupted by the
// evaluator at its next safe point:
//
//	   raisers (any goroutine)             takers (the evaluator)
//	┌──────────────────────────────┐    ┌───────────────────────────────┐
//	│ REPL SIGINT goroutine        │    │ interp: every statement, and  │
//	│ foreground child died of     │───▶│   every for-loop iteration    │
//	│   SIGINT (interactive)       │    │ Run / runAndOr: before each   │
//	│ embedding host's Interrupt() │    │   further pipeline            │
//	└──────────────────────────────┘    │ wait / fg / time.Sleep: wake  │
//	                                    │   on the channel              │
//	                                    └───────────────────────────────┘
//
// Two properties are deliberate.
//
// TAKING CONSUMES. The request becomes an error exactly once, and from
// there it travels as an ordinary error return. That is what lets deferred
// functions still run on the way out -- a `defer cleanup()` whose body is
// script code would otherwise hit the same raised flag at its first
// statement and be skipped, which is the opposite of what defer is for. A
// second Ctrl+C during the cleanup raises a second request and interrupts
// that too.
//
// RAISING IS NOT ABORTING. A lone `sleep 10` killed by Ctrl+C raises the
// request and then finishes normally with status 130; nothing takes it,
// so nothing is reported, and the runner clears the stale request before
// the next unit. Behaviour for the single-command case is exactly what it
// was.
type interruptState struct {
	// pending is the hot-path view: one atomic load per statement.
	pending atomic.Bool
	// ch is closed while a request is pending, so blocking waits can
	// select on it. It is replaced (not reopened) when the request is
	// taken; mu guards the pointer.
	mu sync.Mutex
	ch chan struct{}
}

// ErrInterrupted is what an interrupt request turns into. It carries no
// position and no message worth showing: the user pressed the key and
// knows why the work stopped. Callers recognise it with errors.Is and
// report status 130 (128+SIGINT), the conventional answer.
var ErrInterrupted = errors.New("interrupted")

// Interrupt raises an interrupt request. Safe from any goroutine, and
// idempotent while a request is already pending.
func (st *State) Interrupt() {
	st.intr.mu.Lock()
	defer st.intr.mu.Unlock()
	if st.intr.pending.Load() {
		return
	}
	if st.intr.ch == nil {
		st.intr.ch = make(chan struct{})
	}
	close(st.intr.ch)
	st.intr.pending.Store(true)
}

// Interrupted reports whether a request is pending, without taking it.
// This is the check on the evaluator's per-statement path; it is one
// atomic load and inlines.
func (st *State) Interrupted() bool { return st.intr.pending.Load() }

// TakeInterrupt consumes a pending request, reporting whether there was
// one. The caller that gets true owns turning it into ErrInterrupted.
func (st *State) TakeInterrupt() bool {
	if !st.intr.pending.Load() {
		return false // the common case stays lock-free
	}
	st.intr.mu.Lock()
	defer st.intr.mu.Unlock()
	if !st.intr.pending.Load() {
		return false
	}
	st.intr.ch = make(chan struct{}) // a closed channel cannot be reopened
	st.intr.pending.Store(false)
	return true
}

// interruptCh returns the channel that closes when a request is raised.
// A blocking wait selects on it alongside whatever it is waiting for.
func (st *State) interruptCh() <-chan struct{} {
	st.intr.mu.Lock()
	defer st.intr.mu.Unlock()
	if st.intr.ch == nil {
		st.intr.ch = make(chan struct{})
	}
	return st.intr.ch
}

// Sleep is time.Sleep that an interrupt can cut short. The interpreter
// binds script-level time.Sleep to it: a tree-walker can only notice a
// request between statements, and `time.Sleep(time.Minute)` is one
// statement -- sixty seconds during which Ctrl+C would do nothing.
func (st *State) Sleep(d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-st.interruptCh():
		st.TakeInterrupt()
		return ErrInterrupted
	}
}

// waitJob is JobTable.Wait that an interrupt can abandon. interrupted=true
// means the job is still running and still in the table -- the caller
// stopped waiting, nothing was done to the job.
//
// Without this, `wait` on a long background job held the shell until the
// job finished: the job runs in its own process group with no terminal,
// so Ctrl+C reached neither it nor the goroutine blocked here.
func (st *State) waitJob(j *Job) (status int, interrupted bool) {
	select {
	case <-j.Done:
		return st.Jobs.Wait(j), false // Done is closed: returns at once
	case <-st.interruptCh():
		st.TakeInterrupt()
		return 128 + int(syscall.SIGINT), true
	}
}

// noteChildDeath raises a request when a foreground child was killed by
// SIGINT in an interactive session -- "the user pressed Ctrl+C", observed
// from the one place that always sees it.
//
// The REPL's signal goroutine cannot be the only raiser. A job-controlled
// child owns the terminal's foreground process group, so the SIGINT goes
// to it alone and the shell is never signalled at all. And where the
// shell IS signalled too (a $() capture shares its group), the goroutine
// races the child's exit: the evaluator could start one more command
// before the request lands. Reading it off the wait status is
// deterministic in both cases.
//
// Only a child that DIED of the signal counts. One that caught it and
// carried on, or exited on its own afterwards (an editor, a pager, a
// REPL), was told something by its user and handled it; that keystroke
// was not addressed to the shell.
//
// Interactive only: a script has no keyboard, and there a child dying of
// SIGINT is just a command that failed with 130.
func (st *State) noteChildDeath(ws syscall.WaitStatus) {
	if st.Interactive && ws.Signaled() && ws.Signal() == syscall.SIGINT {
		st.Interrupt()
	}
}

// noteExecErr is noteChildDeath for the paths that wait through os/exec
// and so hold an error rather than a wait status.
func (st *State) noteExecErr(err error) {
	if xe, ok := errors.AsType[*exec.ExitError](err); ok {
		if ws, ok := xe.Sys().(syscall.WaitStatus); ok {
			st.noteChildDeath(ws)
		}
	}
}
