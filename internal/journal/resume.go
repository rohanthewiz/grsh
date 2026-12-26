package journal

import (
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// Which run to resume, and from where.
//
//	the run ended by              resume at
//	errexit                       the command that tripped it
//	a Go error that came from     that command
//	  a command (panic(err))
//	another Go error              after the last command
//	Ctrl+C, kill                  the command it cut off
//
// These are certain. For the other ways a run can end, there is a guess at best,
// and the run is refused with the reason.
//
// "After the last command", and not after the last event: what the script has
// read since then goes nowhere before the next command. So it can be read again,
// and has to be. The script may have failed because of a file that was not there,
// and is now.

// Find returns the run that name stands for: the newest one of a script file, or
// the run with that name (findRun).
func Find(name string) (*Run, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	ids, err := runIDs(root)
	if err != nil {
		return nil, err
	}
	if script, err := filepath.Abs(name); err == nil {
		for _, id := range ids {
			if !strings.Contains(id, "-"+idName(name)+"-") {
				continue // reading a run takes a while
			}
			if r, err := readRun(root, id); err == nil && r.Script == script {
				return r, nil
			}
		}
	}
	id, err := findRun(root, name)
	if err != nil {
		return nil, serr.New("there is no run of a script or with the name "+name, "hint", "grsh runs lists them")
	}
	return readRun(root, id)
}

// point is where a resumed run stops going over what has happened.
type point struct {
	at   int64 // the number that the first new event gets
	said int64 // what the script had printed since the last command before it
	done int   // the commands before it
	// loc and text are the command that is run again. If it is none, loc is the
	// last one that is not, and text is empty.
	loc  shellexec.Loc
	text string
	in   bool // loc is a `source`, whose file the script is still in
}

// point finds the resume point of the run. The error says why there is none.
func (r *Run) point() (point, error) {
	if err := r.unfinished(); err != nil {
		return point{}, err
	}
	switch {
	case r.unwound != 0:
		return point{}, serr.New("some of its cleanups have run, since it was being abandoned")
	case r.noHold:
		return point{}, serr.New("it was run with --no-hold, so its cleanups have run")
	case r.cleaned:
		return point{}, serr.New("its cleanups have run, since one of them might have recovered from the error")
	case r.State == stateCrashed:
		return point{}, serr.New("it crashed, and it is not certain what was done")
	case r.how == howExit:
		return point{}, serr.New(fmt.Sprintf("the script ended by `exit %d`, and it is not certain which command to go back to", r.Status))
	case r.how == howEnd:
		return point{}, serr.New("the script got to its end, where the last command failed")
	}
	at := r.event // 0 if the failure was no command's
	if r.how == howSignal {
		for i := range r.Events {
			if e := &r.Events[i]; e.cutOff() {
				at = e.Seq
			}
		}
	}
	p := r.pointAt(at)
	for i := range r.Events {
		e := &r.Events[i]
		if r.how == howError && at != 0 && e.Seq > at && e.Command() && e.Kind != string(kindQuick) {
			// x, err := $(build)
			// rm -rf old            has been done, and would be a second time
			// if err != nil { panic(err) }
			return point{}, serr.New(fmt.Sprintf("the error came from %s, and other commands have run since", locText(p.loc)))
		}
		if e.Kind == string(kindJob) && e.Ended.IsZero() && e.Seq < p.at {
			return point{}, serr.New(fmt.Sprintf("a background job was still running when it ended: %s", e.Text))
		}
	}
	return p, nil
}

// pointAt describes the point at event number at, or for 0 the one after the
// last command.
func (r *Run) pointAt(at int64) point {
	p := point{at: 1, said: r.said}
	for i := range r.Events {
		e := &r.Events[i]
		if at != 0 && e.Seq >= at {
			p.at, p.said, p.loc, p.text = e.Seq, e.Said, e.Loc, e.Text
			break
		}
		if e.Command() {
			p.at, p.loc, p.in = e.Seq+1, e.Loc, e.unfinishedAt(math.MaxInt64)
			if !p.in {
				p.done++
			}
		}
	}
	return p
}

// unfinished is an error for a run that there is nothing to go on with, resuming
// or abandoning.
func (r *Run) unfinished() error {
	switch {
	case r.State == stateRunning:
		return serr.New("it is still going on")
	case r.Script == "":
		return serr.New("it was gone before it began")
	case r.format != format:
		return serr.New("it was recorded by another version of grsh")
	case r.Stopped != "":
		return serr.New("its recording stopped before the script did, and what ran after that is not known", "reason", r.Stopped)
	case r.State == outcomeOK:
		return serr.New("it got to its end")
	case r.State == outcomeAbandoned:
		return serr.New("it was abandoned, and its cleanups have run")
	case r.State == stateExec:
		return serr.New("its last command was exec, which took over from grsh")
	}
	return nil
}

// Resume opens a run to go on with it, from where it stopped or, with
// opt.Abandon, to have its cleanups run. The caller then runs the script, r.Name
// in r.Cwd, in the session of st.
//
// An error means that the run is as it was, and says why.
func Resume(st *shellexec.State, r *Run, opt Options) (*Journal, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	j := newJournal(st, opt)
	j.dir, j.abandon = filepath.Join(root, r.ID), opt.Abandon
	if j.lock, err = lockRun(j.dir, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, serr.New("it is still going on")
	}
	// Read once more, now that nobody else can have it.
	if j.db, err = openDB(j.dir); err == nil {
		r = &Run{ID: r.ID, State: stateCrashed}
		err = r.load(j.db, j.dir)
	}
	re := &replay{run: r}
	if err == nil {
		if opt.Abandon {
			err = r.unfinished()
			if err == nil && (r.noHold || r.cleaned) {
				err = serr.New("its cleanups have run")
			}
			if n := len(r.Events); n > 0 {
				re.at = r.Events[n-1].Seq
			}
			re.at++
		} else {
			var p point
			p, err = r.point()
			re.at, re.done, j.hush = p.at, p.done, p.said
		}
		if opt.Abandon {
			j.hush = r.said // see Print
		}
	}
	if err != nil {
		j.release()
		return nil, err
	}
	for _, e := range r.Events {
		if e.Seq < re.at {
			re.events = append(re.events, e)
		}
	}
	j.re, j.attempt = re, r.Attempt+1
	j.attach()
	return j, nil
}

// ---- telling people ----

// note is what is said on stderr when a run fails: what is waiting, and how to go
// on.
func (r *Run) note() string {
	if r.State == outcomeOK || r.State == outcomeAbandoned || r.Stopped != "" || r.noHold {
		return ""
	}
	p, perr := r.point()
	if perr != nil && len(r.Held) == 0 && !r.cleaned {
		return "" // `exit 3` with nothing to clean up is no news
	}
	var b strings.Builder
	switch at := locText(p.loc); {
	case r.how == howErrexit && r.event != 0:
		fmt.Fprintf(&b, "grsh: %s: %s failed (status %d)\n", at, p.text, r.Status)
	case r.how == howSignal && p.text != "":
		fmt.Fprintf(&b, "\ngrsh: %s: %s was interrupted\n", at, p.text) // after the ^C
	case r.how == howSignal:
		fmt.Fprint(&b, "\ngrsh: interrupted\n")
	case r.how == howExit, r.how == howEnd:
		fmt.Fprintf(&b, "grsh: the script ended with status %d\n", r.Status)
	}
	if perr != nil {
		p = r.pointAt(0)
	}
	them := "the cleanup"
	fmt.Fprintf(&b, "  %s done.", plural(p.done, "command"))
	if n := len(r.Held); n > 0 {
		is, has := "is", "has"
		if n > 1 {
			is, has, them = "are", "have", "the cleanups"
		}
		fmt.Fprintf(&b, " %s %s waiting and %s NOT run:\n%s", plural(n, "cleanup"), is, has, heldList(r.Held))
	} else {
		b.WriteString("\n")
	}
	if perr != nil {
		fmt.Fprintf(&b, "  It cannot be resumed: %s.\n", perr)
	} else if r.input != "" && (p.done > 0 || p.text != "") {
		b.WriteString("  It had piped input. A resumed run does not get again what was read of that.\n")
	}
	w := tabwriter.NewWriter(&b, 0, 0, 4, ' ', 0)
	name := shellexec.QuoteWord(r.Name)
	if perr == nil {
		fmt.Fprintf(w, "  grsh resume %s\t%s\n", name, r.goesOn(p))
	}
	if len(r.Held) > 0 {
		fmt.Fprintf(w, "  grsh abandon %s\trun %s and close the run\n", name, them)
	}
	_ = w.Flush()
	return b.String()
}

// goesOn says where a resume goes on: "continue from line 31".
func (r *Run) goesOn(p point) string {
	switch {
	case p.text != "":
		return "continue from " + r.place(p.loc)
	case p.in:
		return "continue in the file of " + r.place(p.loc)
	case p.done == 0:
		return "start again"
	}
	return "continue after " + r.place(p.loc)
}

// place is a line of the script, or of a file that it sources.
func (r *Run) place(l shellexec.Loc) string {
	if l.File == r.Name {
		return fmt.Sprintf("line %d", l.Line)
	}
	return locText(l)
}

// heldList has a line for each deferred call, the next one to run first.
func heldList(held []deferral) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	for i := range held {
		d := held[len(held)-1-i]
		fmt.Fprintf(w, "    %s\t%s\n", locText(d.loc), d.text)
	}
	_ = w.Flush()
	return b.String()
}
