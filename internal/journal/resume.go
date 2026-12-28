package journal

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// Which run to resume, and from where.
//
//	the run ended by              resume at                     asks
//	errexit                       the command that tripped it
//	its last line, which failed   that command
//	a Go error that came from     that command                  if other commands
//	  a command (panic(err))                                    have run since
//	`exit N`                      the last command that failed  the same
//	another Go error              after the last command
//	Ctrl+C, kill                  the command it cut off
//	a crash                       the command with no end       always
//
// "After the last command", and not after the last event: what the script has
// read since then goes nowhere before the next command. So it can be read again,
// and has to be. The script may have failed because of a file that was not there,
// and is now.
//
// Whoever resumes can name another point, with --from. Wherever it comes from, it
// has to pass one test (safe), and what ran before it must have an end. A
// question that nobody is there to answer is a refusal that names the flags.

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

// propose finds where to go on, as far as that can be told from the journal: at
// the event with number at, or for 0 after the last command. If there is
// something in since, it is a guess. These are commands that have run after it,
// and would run a second time.
//
// The error says why there is no such point. --from may still name one.
func (r *Run) propose() (at int64, since []*Event, err error) {
	if err := r.closed(); err != nil {
		return 0, nil, err
	}
	switch {
	case r.unwound != 0:
		return 0, nil, serr.New("some of its cleanups have run, since it was being abandoned")
	case r.noHold:
		return 0, nil, serr.New("it was run with --no-hold, so its cleanups have run")
	case r.cleaned:
		return 0, nil, serr.New("its cleanups have run, since one of them might have recovered from the error")
	}
	switch r.how {
	case howErrexit, howEnd:
		return r.event, nil, nil // 0 if errexit was for no command: `rm {f()}`
	case howError:
		at = r.event
	case howExit:
		for i := range r.Events {
			// Not the `exit` itself, unless there is nothing else.
			if e := &r.Events[i]; e.Command() && e.Status != 0 && e.Kind != string(kindJob) && (!e.exits() || at == 0) {
				at = e.Seq
			}
		}
	default: // a signal or a crash
		if e := r.cutOff(); e != nil {
			at = e.Seq
		}
		return at, nil, nil
	}
	for i := range r.Events {
		// x, err := $(build)
		// rm -rf old                      has been done, and would be a second time
		// if err != nil { panic(err) }
		if e := &r.Events[i]; at != 0 && e.Seq > at && e.weighty() {
			since = append(since, e)
		}
	}
	return at, since, nil
}

// exits reports whether the event is an `exit`. It is no step on the way to
// anything, so a run that ended by one goes on in front of it: by then the script
// may have been edited, and not have it any more.
func (e *Event) exits() bool {
	return e.Kind == string(kindShell) && (e.Text == "exit" || strings.HasPrefix(e.Text, "exit "))
}

// weighty reports whether doing the event a second time may matter. A print or a
// test is nothing, and `cd` and `source` are done again in any case.
func (e *Event) weighty() bool {
	return slices.Contains([]string{string(kindRun), string(kindJob), string(kindExec), string(kindAct)}, e.Kind)
}

// did reports whether the run has done anything that matters.
func (r *Run) did() bool {
	return slices.ContainsFunc(r.Events, func(e Event) bool { return e.weighty() })
}

// cutOff is the command with no end, or nil. There can be only one, as grsh waits
// for each.
func (r *Run) cutOff() *Event {
	for i := range r.Events {
		if e := &r.Events[i]; e.cutOff() && !e.assumed {
			return e
		}
	}
	return nil
}

// choose settles where to go on, and what became of the commands before that have
// no end. It asks what it has to. Nothing has been written when it returns.
func (r *Run) choose(opt Options) (point, error) {
	at, err := r.where(opt)
	if err != nil {
		return point{}, err
	}
	p := r.pointAt(at)
	if e := r.cutOff(); e != nil && e.Seq <= p.at {
		again, err := true, error(nil)
		switch {
		case opt.InDoubt != "":
			again = opt.InDoubt == Rerun
		case opt.From != "":
			again = e.Seq == p.at // `--from end` is after it, so it is done
		case r.State == stateCrashed:
			again, err = r.inDoubt(opt, e)
		}
		if err == nil && !again {
			err = e.assume()
		}
		if err != nil {
			return point{}, err
		}
		at = e.Seq
		if !again {
			at++
		}
		p = r.pointAt(at)
	}
	for i := range r.Events {
		e := &r.Events[i]
		if e.Kind != string(kindJob) || !e.Ended.IsZero() || e.Seq >= p.at {
			continue
		}
		if e.lost.certain() {
			e.goOn = true // there is nothing to ask
			continue
		}
		again := opt.InDoubt == Rerun
		if opt.InDoubt == "" {
			var err error
			if again, err = r.jobInDoubt(opt, e); err != nil {
				return point{}, err
			}
		}
		if !again && e.lost.Due {
			// Done is what was running, and it is the turn of the next one. That the
			// script may have read $! does not matter here: it has the number of a
			// process that is over, as it would have had if grsh had stayed.
			e.goOn = true
		} else if !again {
			_ = e.assume() // a job is not in a capture
		} else if r.pidRead(e) {
			// The script would go on with the number of the old process, and
			// may well `kill` it.
			return point{}, serr.New(fmt.Sprintf("the script has read $! after %s, so that job cannot be started again: --in-doubt=done takes it as finished", e.Text))
		} else {
			e.rerun = true
		}
	}
	if r.unwound != 0 && p.at >= r.unwound {
		return point{}, serr.New("what ran there is a cleanup of an earlier `grsh abandon`")
	}
	return p, r.safe(p.at)
}

// where is the event to go on from, or 0 for after the last command.
func (r *Run) where(opt Options) (int64, error) {
	if err := r.gone(); err != nil {
		return 0, err
	}
	if opt.From != "" {
		return r.find(opt.From)
	}
	at, since, err := r.propose()
	if err != nil {
		return 0, serr.New(err.Error() + ". --from LINE names a place to go on from")
	}
	last := r.pointAt(0)
	switch {
	case len(since) > 0:
		e := r.eventAt(at)
		why := "a Go error that came from"
		if r.how == howExit {
			why = fmt.Sprintf("`exit %d`. The last command that failed is", r.Status)
		}
		n, err := opt.put(question{
			text: fmt.Sprintf("the script ended by %s\n%s  and since then it has run\n%s", why, eventList(r, e), eventList(r, since...)),
			answers: []answer{
				{"run all that again, from " + r.place(e.Loc), "--from " + r.spec(e)},
				{r.pointText(last), "--from end"},
			},
		})
		if n == 1 {
			at = 0
		}
		return at, err
	case r.State == stateCrashed && r.rebooted() && at == 0 && last.done > 0 && opt.InDoubt != Done:
		var e *Event
		for i := range r.Events {
			if r.Events[i].Command() {
				e = &r.Events[i]
			}
		}
		if opt.InDoubt == Rerun {
			return e.Seq, nil
		}
		n, err := opt.put(question{
			text: "the machine has been started again since. If the power failed, what the script did in the last second before that\n" +
				"  is not in the journal, and a temp directory may be gone. The last command that is known of is\n" + eventList(r, e),
			answers: []answer{
				{"continue after it", "--from end"},
				{"run it again", "--from " + r.spec(e)},
			},
		})
		if n == 1 {
			at = e.Seq
		}
		return at, err
	}
	return at, nil
}

// rebooted reports whether the machine has been started again since the run was
// last going on.
func (r *Run) rebooted() bool { return r.boot != "" && r.boot != bootID() }

// bootID is a variable for a test.
var bootID = readBootID

// eventAt is the event with that number.
func (r *Run) eventAt(seq int64) *Event {
	for i := range r.Events {
		if r.Events[i].Seq == seq {
			return &r.Events[i]
		}
	}
	return nil
}

// inDoubt asks about the command that was running at a crash.
func (r *Run) inDoubt(opt Options, e *Event) (again bool, err error) {
	why := "when grsh was killed"
	if r.rebooted() {
		why = "when the machine went down"
	}
	q := question{
		text:    "this was running " + why + ", and may have done its work, or a part of it\n" + eventList(r, e),
		answers: []answer{{"run it again", "--in-doubt=" + Rerun}},
	}
	if !e.captured() {
		q.answers = append(q.answers, answer{"done, so go on after it", "--in-doubt=" + Done})
	}
	n, err := opt.put(q)
	return n == 0, err
}

// jobInDoubt asks about a job that outlived the script, as far as is known.
func (r *Run) jobInDoubt(opt Options, e *Event) (again bool, err error) {
	text, done, redo := "this background job was still running when the script ended. It may be running now\n"+eventList(r, e),
		"done, take it as finished", "start it again"
	// running is the part that is in doubt. What an earlier attempt has done is not
	// in it, and is named by itself: it is not going to be started again.
	running, before := strings.TrimSuffix(e.Text, " &"), ""
	if e.lost.Rest != "" {
		running = e.lost.Before
	}
	if rest, ok := e.began.after(running); ok && e.began.At > 0 {
		running, before = rest, fmt.Sprintf("  This was done before:     %s\n", e.began.Front)
	}
	if l := e.lost; l.Rest != "" {
		text = "this background job was still running when the script ended, and the rest of it was not started\n" + eventList(r, e) + before +
			fmt.Sprintf("  This may be running now:  %s\n  This was not started:     %s\n", running, l.Rest)
		redo = "start all of it again"
		if l.Due {
			done = "done, so start the rest"
		}
	} else if before != "" {
		text = "this background job was still running when the script ended\n" + eventList(r, e) + before +
			fmt.Sprintf("  This may be running now:  %s\n", running)
	}
	if before != "" {
		redo = "start it again, without what was done"
	}
	q := question{text: text, answers: []answer{{done, "--in-doubt=" + Done}}}
	if !r.pidRead(e) {
		q.answers = append(q.answers, answer{redo, "--in-doubt=" + Rerun})
	}
	n, err := opt.put(q)
	return n == 1, err
}

// pidRead reports whether the script has read $! as the number of the job.
func (r *Run) pidRead(job *Event) bool {
	for i := range r.Events {
		e := &r.Events[i]
		if e.Seq <= job.Seq {
			continue
		}
		if e.Kind == string(kindJob) {
			break // from here on, $! is that one
		}
		if e.Kind == string(kindObserve) && e.Text == "$!" {
			return true
		}
	}
	return false
}

// captured reports whether the event is a command in a $(...).
func (e *Event) captured() bool { return strings.HasPrefix(e.Fingerprint, captureMark) }

// assume takes an event with no end as done, and well done.
func (e *Event) assume() error {
	if e.captured() {
		return serr.New("what " + e.Text + " printed is not known, and the script needs it, so it has to run again: --in-doubt=" + Rerun)
	}
	e.Ended, e.Status = e.Started, 0
	e.assumed, e.changed = true, true
	return nil
}

// safe is an error if the run must not go on from event number at.
//
//	1  tmp := $(mktemp -d)
//	   defer func() { rm -rf {tmp} }()     registered: DeferReg is 2
//	2  go build -o {tmp}/app               ◀── at
//	3  tar czf app.tgz {tmp}/app
//	4  rm -rf {tmp}                        the function has returned: DeferAt is 4
//	5  scp app.tgz host:
//
// Going on from 2 would skip 1, and the directory is gone. So a deferred call
// that was registered before that point must not have begun after it. From 1 all
// is well, since the directory is made again.
//
// A failure leaves its cleanups undone (Journal.Hold), so where a run ended is a
// safe point. This is for the ones further back.
func (r *Run) safe(at int64) error {
	bad := r.cleanedAfter(at)
	if bad == nil {
		return nil
	}
	msg := fmt.Sprintf("it cannot go on from there. This cleanup has run since, and what it cleaned up is not going to be made again:\n%s", eventList(r, bad))
	for bad != nil {
		// Before it was registered, and there it may be the turn of another one,
		// of a function further out.
		var before *Event
		for i := range r.Events {
			if e := &r.Events[i]; e.Command() && e.Seq < bad.DeferReg {
				before = e
			}
		}
		if before == nil {
			return serr.New(msg + "  It can only be started again, with grsh --journal")
		}
		if bad = r.cleanedAfter(before.Seq); bad == nil {
			return serr.New(msg + "  The nearest point before that is --from " + r.spec(before))
		}
	}
	return nil // not reached
}

// cleanedAfter is a command of a deferred call that was registered before event
// number at and began after it, or nil.
func (r *Run) cleanedAfter(at int64) *Event {
	var bad *Event
	skips := false
	for i := range r.Events {
		e := &r.Events[i]
		if !e.Command() {
			continue
		}
		skips = skips || e.Seq < at
		if bad == nil && e.DeferReg != 0 && e.DeferReg <= at && e.DeferAt > at {
			bad = e
		}
	}
	if !skips {
		return nil // all of it is going to run again, whatever was cleaned up
	}
	return bad
}

// ---- --from ----

var specRE = regexp.MustCompile(`^(?:(.+):)?(\d+)(?:\.(\d+))?$`)

// find returns the number of the event that spec stands for:
//
//	12           line 12 of the script
//	lib.grsh:12  line 12 of a file that it sources
//	12.3         the third command that ran there, in a loop or in `a; b; c`
//	end          0: after the last command
//
// The lines are those of the script as it was when they ran, which is how `grsh
// runs show` has them. A line where several commands ran is not enough. The first
// and the last are both good guesses, for different people.
func (r *Run) find(spec string) (int64, error) {
	if spec == "end" {
		return 0, nil
	}
	m := specRE.FindStringSubmatch(spec)
	if m == nil {
		return 0, serr.New("--from takes a line, as in 12, lib.grsh:12 or 12.3, or `end`, and not " + shellexec.QuoteWord(spec))
	}
	file := m[1]
	line, _ := strconv.Atoi(m[2])
	nth, _ := strconv.Atoi(m[3])
	var there []*Event
	for i := range r.Events {
		e := &r.Events[i]
		if e.Command() && e.Loc.Line == line && (file == "" && e.Loc.File == r.Name || file != "" && (file == e.Loc.File || file == filepath.Base(e.Loc.File))) {
			there = append(there, e)
		}
	}
	switch {
	case len(there) == 0:
		return 0, serr.New(fmt.Sprintf("no command has run at %s. grsh runs show %s lists those that have", spec, r.short()))
	case nth > len(there) || m[3] != "" && nth == 0:
		return 0, serr.New(fmt.Sprintf("there is no %s: %s ran there", spec, plural(len(there), "command")))
	case nth > 0:
		return there[nth-1].Seq, nil
	case len(there) > 1:
		return 0, serr.New(fmt.Sprintf("%s ran at %s, so --from needs one of these:\n%s", plural(len(there), "command"), spec, eventList(r, there...)))
	}
	return there[0].Seq, nil
}

// spec is what --from takes for the event.
func (r *Run) spec(e *Event) string {
	s := strconv.Itoa(e.Loc.Line)
	if e.Loc.File != r.Name {
		s = locText(e.Loc)
	}
	n, nth := 0, 0
	for i := range r.Events {
		if o := &r.Events[i]; o.Command() && o.Loc == e.Loc {
			n++
			if o.Seq == e.Seq {
				nth = n
			}
		}
	}
	if n > 1 {
		s += "." + strconv.Itoa(nth)
	}
	return s
}

// ---- asking ----

// question is something that only the user can decide.
type question struct {
	text    string // begins in the middle of a line, and may be several
	answers []answer
}

type answer struct {
	text string // the first letter is for typing
	flag string // what says the same on the command line, if anything does
}

// ErrQuit is what Resume returns if the user would rather not.
var ErrQuit = errors.New("nothing was run, and the run is as it was")

// put asks q, and returns the index of the answer. If nobody is there to answer,
// the error is the question, with the flags.
func (opt Options) put(q question) (int, error) {
	if opt.Ask == nil {
		return 0, serr.New(strings.TrimSuffix(q.text, "\n") + "\n  There is no terminal to ask what to do. It can be one of\n" + strings.TrimSuffix(q.flags(), "\n"))
	}
	texts := make([]string, 0, len(q.answers)+1)
	for _, a := range q.answers {
		texts = append(texts, a.text)
	}
	n := opt.Ask(strings.TrimSuffix(q.text, "\n"), append(texts, "quit"))
	if n == len(q.answers) {
		return n, ErrQuit
	}
	return n, nil
}

// flags is a line for each answer that has one.
func (q question) flags() string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	for _, a := range q.answers {
		if a.flag != "" {
			fmt.Fprintf(w, "    %s\t%s\n", a.flag, a.text)
		}
	}
	_ = w.Flush()
	return b.String()
}

// pointAt describes the point at event number at, or for 0 the one after the
// last command.
func (r *Run) pointAt(at int64) point {
	p := point{at: 1, said: r.said}
	for i := range r.Events {
		e := &r.Events[i]
		if at != 0 && e.Seq >= at || r.how == howExit && i == len(r.Events)-1 && e.exits() {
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

// gone is an error for a run that nothing can be done with, whatever the user
// says.
func (r *Run) gone() error {
	switch {
	case r.State == stateRunning:
		return serr.New("it is still going on")
	case r.Script == "":
		return serr.New("it was gone before it began")
	case r.format != format:
		return serr.New("it was recorded by another version of grsh")
	case r.Stopped != "":
		return serr.New("its recording stopped before the script did, and what ran after that is not known", "reason", r.Stopped)
	}
	return nil
}

// closed is an error for a run that did not fail, or that nothing is left to do
// for.
func (r *Run) closed() error {
	if err := r.gone(); err != nil {
		return err
	}
	switch r.State {
	case outcomeOK:
		return serr.New("it got to its end")
	case outcomeAbandoned:
		return serr.New("it was abandoned, and its cleanups have run")
	case stateExec:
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
	re := &replay{run: r, live: make(chan struct{})}
	if err == nil {
		if opt.Abandon {
			err = r.closed()
			if err == nil && (r.noHold || r.cleaned) {
				err = serr.New("its cleanups have run")
			}
			if n := len(r.Events); n > 0 {
				re.at = r.Events[n-1].Seq
			}
			re.at++
		} else {
			var p point
			p, err = r.choose(opt)
			re.at, j.hush = p.at, p.said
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
