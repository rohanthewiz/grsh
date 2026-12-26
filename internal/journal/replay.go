package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/rohanthewiz/bytdb"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// Going over a run again.
//
// A run that is resumed starts at the top of its script, for real. The Go code
// runs, and what it asks of the world is answered from the journal, event by
// event, in the order in which it asked the first time:
//
//	events   1  2  3  4  5  6 │ 7  8          7 failed
//	         ▲                │
//	         next             at               point.at
//	         ──── replay ────▶│──── live ────▶
//	         skip, or give    │ run and record, as in a first run
//	         the old value    │
//
// Each event has to be the one that is recorded, by its fingerprint. If it is
// not, the script has changed in a part that has run, and nothing can be said
// about what comes after. Then the journal ends the process, there and then
// (refuse). It has done nothing yet, and it must do nothing more: an error on
// its way up would run deferred calls, and might be caught.
//
// The run in the journal is left alone until the first new event (goLive). So a
// resume that is refused, or interrupted during the replay, has changed nothing,
// and can be tried again.

// replay is the part of a resumed run that has happened already.
type replay struct {
	run    *Run
	events []Event // the ones to go over again: all those before at
	next   int     // the first of them that has not been asked for
	at     int64   // the number that the first new event gets
	done   int     // how many of events are commands

	// sources are the files of the script as they are now, for keeping if the
	// resume gets as far as doing something.
	sources []sourceText
}

type sourceText struct {
	source *event // the `source`, or nil for the script itself
	path   string
	text   []byte
}

// over reports whether everything that happened has been asked for.
func (re *replay) over() bool { return re.next == len(re.events) }

// stopping reports whether a run that is being abandoned has got to where it
// ended. Callers have the lock.
//
// From there on, only the cleanups are to run. A script that failed by itself
// does so again. But a Ctrl+C or a crash does not come from the script, so it has
// to be interrupted, and that is done as late as possible: at the first thing
// that it did not get to do the last time. Between the last event and that there
// may be more Go code, with a `defer` in it.
//
// A deferred call that was running is not stopped but completed. The function that
// it belongs to had returned, or failed, and this is its cleanup. After it the
// same goes again: whatever is not a deferred call is not run.
//
//	events  1  2  3 │ 4  5
//	                ▲ 3 was the last one, and 4 is a cleanup, from an earlier
//	       unwound = 4  `grsh abandon` that was itself interrupted
func (j *Journal) stopping() bool {
	if !j.abandon || j.unwinding || len(j.begun) > 0 {
		return false
	}
	re := j.re
	return re == nil || re.over() || re.run.unwound != 0 && re.events[re.next].Seq >= re.run.unwound
}

// next returns the recorded event for what is about to happen, or nil if it is
// new. In that case the run is live from here on. Callers have the lock, and
// know that the run is not stopping.
func (j *Journal) next(k kind, at shellexec.Loc, text, full string) *Event {
	re := j.re
	if re.over() {
		j.goLive(at)
		return nil
	}
	old := &re.events[re.next]
	cwd, _ := os.Getwd()
	if old.Fingerprint != fingerprint(k, cwd, full) {
		then, now := old.Text, text
		if then == now {
			then, now = then+"   in "+old.Cwd, now+"   in "+cwd
		}
		if then == now { // `ls` and `x := $(ls)`, or a heredoc
			now += "   used in another way, or with other input"
		}
		j.refuse(at, "has changed since it ran\n  then   %s\n  now    %s", then, now)
	}
	if j.abandon && len(j.begun) > 0 && old.cutOff() {
		// A cleanup that was cut off is run again.
		re.events = re.events[:re.next]
		re.at = old.Seq
		j.goLive(at)
		return nil
	}
	re.next++
	j.seq = old.Seq
	j.size += rowMemory + len(old.Text) + len(old.Out)
	return old
}

// again answers for a step that is recorded.
func (j *Journal) again(step *shellexec.Step, k kind, old *Event) (shellexec.Verdict, error) {
	j.said = 0
	step.Event = old.Seq
	// These two are only gone over again in a run that is abandoned: where
	// Ctrl+C came, or the crash, and the command that errexit ended the script
	// after.
	if old.cutOff() {
		return shellexec.Verdict{}, shellexec.ErrInterrupted
	}
	if r := j.re.run; r.how == howErrexit && r.event == old.Seq {
		return shellexec.Verdict{}, shellexec.ExitErr{Code: old.Status}
	}
	if k == kindJob {
		return shellexec.Verdict{Skip: true, Status: old.Status}, nil // it is over, and has no End
	}
	e := &event{Event: *old, inTable: true, passedBefore: len(j.passed), old: old}
	e.Loc = step.Loc // an edit further up may have moved it
	j.open[step] = e
	v := shellexec.Verdict{Skip: true, Status: old.Status, Output: old.Out}
	switch k {
	case kindSource:
		j.sourcing = e
		if old.unfinishedAt(j.re.at) {
			return shellexec.Verdict{Again: shellexec.AgainOpen}, nil
		}
	case kindShell:
		name := step.Pipes[0][0].Argv[0]
		if old.Status != 0 && slices.Contains([]string{"cd", "pushd", "popd"}, name) {
			// It failed, and changed nothing. By now the directory may be there.
			return v, nil
		}
	default:
		return v, nil
	}
	return shellexec.Verdict{Again: shellexec.AgainQuiet}, nil
}

// sameAgain checks a step that ran again, because it changes the shell. If `cd
// {tmp}` worked then and fails now, the rest of the script is about to run in
// the wrong directory.
func (j *Journal) sameAgain(e *event, res shellexec.Result) {
	if res.Skipped || res.Unwound || e.old == nil || e.old.Status == res.Status || e.old.unfinishedAt(j.re.at) {
		return
	}
	j.refuse(e.Loc, "does not do again what it did\n  %s\n  had status %d, and has status %d now", e.Text, e.old.Status, res.Status)
}

// cutOff reports whether the event is a command that has no end. A `source` is
// not one, since what counts are the commands in the file. Neither is a job,
// which may simply have outlived the script.
func (e *Event) cutOff() bool {
	return e.Ended.IsZero() && e.Kind != string(kindSource) && e.Kind != string(kindJob)
}

// unfinishedAt reports whether the event is a `source` that is still in its file
// when event number at begins.
func (e *Event) unfinishedAt(at int64) bool {
	return e.Kind == string(kindSource) && (e.Until == 0 || e.Until >= at)
}

// recorded is what the event returned, for a function of type t. Callers have
// the lock.
func (j *Journal) recorded(t reflect.Type, old *Event) []reflect.Value {
	outs, err := decodeValues(t, old.Out)
	if err != nil {
		j.refuse(old.Loc, "cannot be gone over again: %s", serr.WrapAsSErr(err).GetError())
	}
	for _, o := range outs {
		if o.Type() == errorType && !o.IsNil() {
			j.blame(o.Interface().(error), old.Seq)
		}
	}
	return outs
}

// refuse ends the process before anything has been done, with the run as it was.
// It does not return.
func (j *Journal) refuse(at shellexec.Loc, format string, args ...any) {
	fmt.Fprintf(j.warn, "grsh: %s "+format+"\n", append([]any{locText(at)}, args...)...)
	fmt.Fprintln(j.warn, "Nothing was run, and the run is as it was.")
	j.release()
	j.exit(2)
}

// endedEarly is Finish for a script that ended during the replay.
func (j *Journal) endedEarly() Ending {
	old := j.re.events[j.re.next]
	j.release()
	return Ending{Status: 2, Note: fmt.Sprintf("grsh: the script ended before it got to where the run is. This would have been next:\n"+
		"  %s  %s\nNothing was run, and the run is as it was.\n", locText(old.Loc), old.Text)}
}

// goLive ends the replay. From here on commands run, and are recorded. at is
// where the script is, if that is known. Callers have the lock.
func (j *Journal) goLive(at shellexec.Loc) {
	re := j.re
	j.re = nil
	j.seq = re.at - 1
	attempt := j.attempt - 1 // the one whose rows are superseded
	err := j.db.WriteTxn(func(tx *bytdb.Txn) error {
		for i := range re.run.Events {
			e := &re.run.Events[i]
			if e.Seq < re.at {
				continue
			}
			if err := tx.Insert(supersededTable, append([]any{attempt}, e.row()...)...); err != nil {
				return err
			}
			if _, err := tx.Delete(eventsTable, e.Seq); err != nil {
				return err
			}
		}
		if err := putHeld(tx, nil); err != nil {
			return err
		}
		unwound := re.run.unwound
		if j.abandon && unwound == 0 {
			unwound = re.at
		}
		// Without an outcome the run is going on, or has crashed.
		return putFacts(tx, map[string]string{"unwound": strconv.FormatInt(unwound, 10),
			"attempt": strconv.FormatInt(j.attempt, 10), "pid": strconv.Itoa(os.Getpid()),
			"resumed": strconv.FormatInt(time.Now().UnixMicro(), 10),
			"outcome": "", "status": "", "error": "", "how": "", "event": "", "said": "", "ended": "", "cleaned": ""})
	})
	for _, src := range re.sources {
		if err != nil {
			break
		}
		if src.source != nil {
			was, rerr := os.ReadFile(filepath.Join(j.dir, string(src.source.old.Out)))
			if rerr == nil && string(was) == string(src.text) {
				continue
			}
		}
		err = j.saveSource(src.source, src.path, src.text)
	}
	if err != nil {
		j.stop(err)
	}
	if j.abandon {
		// What failed before is in the past. What counts now are the cleanups.
		j.passed, j.hush, j.tripped = nil, 0, false
		if len(j.defers) == 0 {
			fmt.Fprintln(j.warn, "grsh: there are no cleanups to run")
			return
		}
		fmt.Fprintf(j.warn, "grsh: %s to run:\n%s", plural(len(j.defers), "cleanup"), heldList(j.defers))
		return
	}
	switch {
	case at.Line == 0:
	case re.done == 0:
		fmt.Fprintf(j.warn, "grsh: starting again at %s\n", re.run.place(at))
	default:
		fmt.Fprintf(j.warn, "grsh: %s already done, continuing at %s\n", plural(re.done, "command"), re.run.place(at))
	}
}

// plural is "1 command", "2 commands".
func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
