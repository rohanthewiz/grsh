package journal

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// CatchSignals writes down that the run was interrupted before the signal ends
// the process. Without it, Ctrl+C would leave a run that looks like a crash,
// and the two are not alike: after Ctrl+C it is certain which command was cut
// off.
//
// The process then dies of the signal, as it would have without a journal, so
// that whoever started it sees the same thing. Nothing more of the script runs
// either way, and that goes for its defers. See afterSignal for what it takes.
func (j *Journal) CatchSignals() {
	c := make(chan os.Signal, 1)
	seen := make(chan os.Signal, 1)
	var caught []os.Signal
	for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		// Under nohup, or in the background of a script, some of these are
		// ignored. Asking for one would end that, and it would kill the run.
		if !signal.Ignored(sig) {
			signal.Notify(c, sig)
			signal.Notify(seen, sig)
			caught = append(caught, sig)
		}
	}
	if len(caught) == 0 {
		return
	}
	j.seen, j.caught = seen, caught
	go func() {
		sig := (<-c).(syscall.Signal)
		for !j.interrupted(sig) {
			sig = (<-c).(syscall.Signal)
		}
		signal.Reset(sig)
		_ = syscall.Kill(os.Getpid(), sig)
		// Not reached, or not for long. But the evaluator may be waiting in
		// afterSignal, and it must not wait for a death that does not come.
		time.Sleep(time.Second)
		os.Exit(128 + int(sig))
	}()
}

// interrupted writes the end of the run, and reports whether the process is to
// die.
func (j *Journal) interrupted(sig syscall.Signal) (die bool) {
	// Locked for good, so that nothing is recorded after the end.
	j.mu.Lock()
	switch {
	case j.db == nil:
		return true // the run was over already
	case j.re != nil && j.stopping():
		// `for {}` was interrupted, and abandoning the run has got to it again.
		// Nothing in it comes by here, so once more it takes a Ctrl+C.
		j.st.Interrupt()
		j.mu.Unlock()
		return false
	case j.re != nil:
		// It has only gone over what had happened. The run is as it was.
		j.release()
		return true
	}
	for _, l := range j.st.Jobs.Halt() {
		j.noteLost(l)
	}
	msg := "" // Ctrl+C needs no explaining
	if sig != syscall.SIGINT {
		msg = fmt.Sprintf("%s (signal %d)", sig, int(sig))
	}
	j.close(outcomeInterrupted, 128+int(sig), msg, howSignal, 0)
	fmt.Fprint(j.warn, j.note)
	return true
}

// signalGrace is how long a command that died of a signal is given the benefit
// of the doubt that grsh was sent it too.
const signalGrace = 100 * time.Millisecond

// afterSignal is called when a command has ended, and does not return if grsh
// has been sent a signal that is about to end it.
//
// Ctrl+C goes to every process of the group at once:
//
//	            ┌─▶ sleep 5   dies ──▶ grsh sees the end ──▶ next command
//	Ctrl+C ─────┤                                                 ▲ too early
//	            └─▶ grsh      handler ──▶ goroutine ──▶ dies ─────┘
//
// With no journal the kernel ends grsh there and then. Catching the signal puts
// two switches between goroutines in the way, and on a busy machine the
// evaluator wins the race. A script with `make` on one line and `./deploy` on
// the next would deploy after a Ctrl+C in the make. So the signal has to be
// looked for before going on.
//
// Only a command's end needs this. At any other time nothing ties what the
// script does next to the signal, and it might as well have come a little later.
func (j *Journal) afterSignal(step *shellexec.Step, status int) {
	if j.seen == nil || kindOf(step) == kindQuick {
		return // no signals are caught, or there was no process to get one
	}
	j.dieIfSignalled(0)
	// Stop does not return before every signal that has reached this process is
	// in the channels it goes to, which is what it is called for: the channel
	// it stops is of no interest. This finds a command that caught the signal
	// and tidied up, whatever it exited with.
	barrier := make(chan os.Signal, 1)
	signal.Notify(barrier, j.caught[0])
	signal.Stop(barrier)
	j.dieIfSignalled(0)
	// A command that the signal killed is so quick to end that the kernel may
	// not have got round to grsh. If nothing comes, only the command was sent
	// it, by `kill` from somewhere, and the script goes on.
	for _, sig := range j.caught {
		if status == 128+int(sig.(syscall.Signal)) {
			j.dieIfSignalled(signalGrace)
		}
	}
}

// dieIfSignalled waits for a signal to grsh for as long as it is told to, and
// if there is one, for the end of the process, which the goroutine in
// CatchSignals brings about.
func (j *Journal) dieIfSignalled(wait time.Duration) {
	var sig os.Signal
	select {
	case sig = <-j.seen:
	default:
		if wait == 0 {
			return
		}
		select {
		case sig = <-j.seen:
		case <-time.After(wait):
			return
		}
	}
	// Back it goes, for the others: Ctrl+C ends the background jobs as well,
	// and each of them comes by here on a goroutine of its own.
	j.seen <- sig
	select {}
}
