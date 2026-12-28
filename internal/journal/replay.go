package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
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
// not, the script has changed in a part that has run. There is no looking ahead
// for a later event that matches: a wrong guess would skip a command that never
// ran. The user can say what to do (differs), and if nobody is there, the journal
// ends the process, there and then (refuse). It has done nothing yet, and it must
// do nothing more: an error on its way up would run deferred calls, and might be
// caught.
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

	// live is closed when the replay is over. The jobs that are started again
	// wait for it (Verdict.After), so that a resume that is refused later on has
	// not started any.
	live chan struct{}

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
	if fp := fingerprint(k, cwd, full); old.Fingerprint != fp {
		if !j.differs(old, k, at, text, cwd, fp) {
			re.events = re.events[:re.next]
			re.at = old.Seq
			j.goLive(at)
			return nil
		}
		if old.goOn && !old.lost.startsLike(text) {
			// Another job, which cannot go on where the old one was.
			old.goOn = false
			_ = old.assume()
		}
		old.Text, old.Fingerprint, old.Cwd, old.changed = text, fp, cwd, true
	}
	if old.Loc != at {
		// An edit further up has moved it. The row gets the new line, or the
		// lines of this run would be of two versions of the script, and --from
		// could not tell them apart.
		old.Loc, old.changed = at, true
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

// differs is called when the script does something else than it did. It asks what
// to do, and returns true if the old event is to stand for the new one, and false
// if the run is to go on from here. Callers have the lock.
func (j *Journal) differs(old *Event, k kind, at shellexec.Loc, text, cwd, fp string) (keep bool) {
	then, now := old.Text, text
	if then == now {
		then, now = then+"   in "+old.Cwd, now+"   in "+cwd
	}
	if then == now { // `ls` and `x := $(ls)`, or a heredoc
		now += "   used in another way, or with other input"
	}
	msg := fmt.Sprintf("%s has changed since it ran\n  then   %s\n  now    %s", locText(at), then, now)
	if j.abandon { // it runs the script as it was, so it is one that never does the same twice
		j.refuse("%s", msg)
	}
	var q question
	err := j.re.run.safe(old.Seq)
	if err == nil {
		q.answers = append(q.answers, answer{"run from here", "--from " + j.re.run.spec(old)})
	} else {
		msg += "\n  As for running the new one, " + err.Error()
	}
	keepText := "keep the old result"
	if old.rerun {
		keepText = "start the new one" // it has no result, and is to be started in any case
	}
	if old.goOn {
		msg += "\n  Not started of the old one:  " + old.lost.Rest
		if old.lost.startsLike(text) {
			keepText = "start the rest of the new one"
		}
	}
	if old.rerun && old.began.At > 0 {
		msg += "\n  Done before of the old one:  " + old.began.Front
		if _, ok := old.began.after(text); ok {
			keepText = "start the rest of the new one" // what was done is the same in both
		}
	}
	// The old result will do for the same sort of thing only. `cd` and `source`
	// have none: the script needs what they do to the shell.
	callee := func(s string) string { return s[:strings.IndexAny(s+"(", "( ")] }
	switch {
	case old.Kind != string(k), k == kindShell, k == kindSource:
	case strings.HasPrefix(fp, captureMark) != old.captured():
	case (k == kindObserve || k == kindAct) && callee(old.Text) != callee(text):
	default:
		q.answers = append(q.answers, answer{keepText, ""})
	}
	if j.ask == nil || len(q.answers) == 0 {
		j.refuse("%s\n%s", msg, strings.TrimSuffix(q.flags(), "\n"))
	}
	texts := make([]string, 0, 3)
	for _, a := range q.answers {
		texts = append(texts, a.text)
	}
	j.mu.Unlock() // for Ctrl+C, which has to get at the run to let go of it
	n := j.ask(msg, append(texts, "quit"))
	j.mu.Lock()
	if n == len(q.answers) {
		j.refuse("")
	}
	return q.answers[n].flag == ""
}

// again answers for a step that is recorded.
func (j *Journal) again(step *shellexec.Step, k kind, old *Event) (shellexec.Verdict, error) {
	j.said = 0
	step.Event = old.Seq
	if old.cutOff() {
		// Only in a run that is abandoned: Ctrl+C was here, or the crash.
		return shellexec.Verdict{}, shellexec.ErrInterrupted
	}
	if r := j.re.run; j.abandon && r.how == howErrexit && r.event == old.Seq {
		return shellexec.Verdict{}, shellexec.ExitErr{Code: old.Status}
	}
	if k == kindJob {
		from := 0
		if old.goOn {
			// Asked of the step, which may not be the one that is recorded: with
			// `a || b &` for `a && b &` there is nothing left to do.
			from = shellexec.Lost{Job: step, At: old.lost.At, Running: old.lost.Running}.Due()
			if from < 0 {
				_ = old.assume()
			}
		} else if _, ok := old.began.after(step.Line()); ok && old.rerun {
			// It begins where it did the last time, as what is in front of that is
			// done. A job that has been edited there is another one, and all new.
			from = old.began.At
		}
		if from >= 0 && (old.rerun || old.goOn) {
			// Written down by goLive, which is what the job waits for. Until then
			// the run is to stay as it was.
			old.began = began{At: from, Front: step.Front(from)}
			e := &event{Event: *old, inTable: true} // its End is still to come
			e.lost = lost{}                         // see goLive
			j.open[step] = e
			return shellexec.Verdict{After: j.re.live, From: from}, nil
		}
		return shellexec.Verdict{Skip: true, Status: old.Status}, nil // it is over, and has no End
	}
	e := &event{Event: *old, inTable: true, passedBefore: len(j.passed), old: old}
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
	j.refuse("%s does not do again what it did\n  %s\n  had status %d, and has status %d now", locText(e.Loc), e.Text, e.old.Status, res.Status)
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
	if old.assumed {
		return zeros(t) // it is taken as done, and that is: no error
	}
	outs, err := decodeValues(t, old.Out)
	if err != nil {
		j.refuse("%s cannot be gone over again: %s", locText(old.Loc), serr.WrapAsSErr(err).GetError())
	}
	for _, o := range outs {
		if o.Type() == errorType && !o.IsNil() {
			j.blame(o.Interface().(error), old.Seq)
		}
	}
	return outs
}

// refuse ends the process before anything has been done, with the run as it was.
// format is why, or empty if the user knows. It does not return.
func (j *Journal) refuse(format string, args ...any) {
	if format != "" {
		fmt.Fprintf(j.warn, "grsh: %s\n", strings.TrimSuffix(fmt.Sprintf(format, args...), "\n"))
	}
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
	defer close(re.live)
	done := 0
	for i := range re.events {
		if e := &re.events[i]; e.Command() && !e.unfinishedAt(re.at) {
			done++
		}
	}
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
		for i := range re.events {
			e := &re.events[i]
			if !e.changed {
				continue
			}
			row, set := e.row(), map[string]any{}
			for i, c := range eventColumns {
				switch c.Name {
				case "file", "line", "text", "fingerprint", "cwd", "ended", "status":
					set[c.Name] = row[i]
				}
			}
			if _, err := tx.Update(eventsTable, []any{e.Seq}, set); err != nil {
				return err
			}
		}
		unwound := int64(0)
		if j.abandon {
			if unwound = re.run.unwound; unwound == 0 {
				unwound = re.at
			}
		}
		// What jobs had lost is being started, or their numbers are going to be those
		// of other events. If this attempt is cut short as well, all that has been
		// started is in doubt again, and it must not say of any of it that it was
		// not. Abandoning a run starts no jobs, so there it stays true.
		facts := map[string]string{}
		for seq := range re.run.lost {
			if !j.abandon || seq >= re.at {
				facts[lostKey(seq)] = ""
			}
		}
		// Where a job began stays true, but for the numbers that other events get.
		for seq := range re.run.began {
			if seq >= re.at {
				facts[beganKey(seq)] = ""
			}
		}
		for i := range re.events {
			// The jobs that are being started, as again has settled it. One that begins
			// at its beginning is written too, over what there may be from before.
			if e := &re.events[i]; e.rerun || e.goOn {
				v, err := e.began.value()
				if err != nil {
					return err
				}
				facts[beganKey(e.Seq)] = v
			}
		}
		if err := putFacts(tx, facts); err != nil {
			return err
		}
		// Without an outcome the run is going on, or has crashed.
		return putFacts(tx, map[string]string{"unwound": strconv.FormatInt(unwound, 10), "boot": bootID(),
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
	case done == 0:
		fmt.Fprintf(j.warn, "grsh: starting again at %s\n", re.run.place(at))
	default:
		fmt.Fprintf(j.warn, "grsh: %s already done, continuing at %s\n", plural(done, "command"), re.run.place(at))
	}
}

// plural is "1 command", "2 commands".
func plural(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return fmt.Sprintf("%d %s", n, noun)
}
