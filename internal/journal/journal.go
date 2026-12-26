package journal

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rohanthewiz/bytdb"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// Journal records a run of a script: its commands, and the values its Go code
// got from the world. It is what `grsh --journal` puts in the session.
//
// One rule comes before the rest: until it fails, a run that is recorded is the
// same run. It has the same commands, output and status as without the journal.
// So a journal that cannot go on, because the disk is full, says so once on
// stderr and stops recording, and the script never hears of it.
//
// When a recorded run fails there is one difference, which is that its cleanups
// wait (Hold). And in a run that is being resumed the journal does more than
// watch: it answers for everything that has happened already (replay.go).
//
// The lock is for background jobs, which end on goroutines of their own, and
// for the signal handler. Everything else comes from the evaluator.
type Journal struct {
	st      *shellexec.State
	warn    io.Writer
	ask     func(question string, answers []string) int // Options.Ask
	dir     string
	lock    *os.File
	noHold  bool
	attempt int64     // 1, and one more each time the run is resumed
	exit    func(int) // os.Exit, but for a test

	mu  sync.Mutex
	db  *bytdb.Engine // nil once the run is over
	off bool          // recording has stopped; see stop
	seq int64         // the last event's number

	// re is what has happened already, while a resumed run goes over it again.
	// nil in a first run, and from the resume point on.
	re *replay
	// abandon is set in a run that is only going to have its cleanups run, and
	// unwinding once the script has failed. See stopping.
	abandon, unwinding bool

	// open has the steps that have begun and not ended.
	open map[*shellexec.Step]*event
	// pending are the values read since the last command began. They are
	// written with the next command, in one transaction. Before that, nothing
	// outside this process can depend on them, so losing them to a crash loses
	// nothing, and a loop full of time.Now() costs no writes.
	pending []*event
	// size is about what all the events take in memory, and limit is
	// maxMemory, but for a test.
	size, limit int

	// passed are the failures the script went on after, and lastEnded the
	// step whose status is the script's current one.
	passed     []Failure
	lastEnded  int64
	lastFailed Failure

	// said is how many things the Go code has printed since the last command,
	// and hush how many of those not to print: they were said before the
	// resume point.
	said, hush int64

	// defers are the deferred calls that have been registered and are not over,
	// the next one to run last. begun are the indexes in it of those that are
	// running, one inside another. deferReg is the mark of the outermost of
	// these, or 0, and deferAt the number of its first event.
	defers   []deferral
	begun    []int
	deferReg int64
	deferAt  int64
	cleaned  bool // some have run because of the error that ended the script

	note string // what to say about the end; see Run.note

	// tripped and trippedAt are what Tripped was told, and causes what Failed
	// was: the event that each error handed to the script came from.
	tripped   bool
	trippedAt int64
	causes    map[error]int64

	// sourcing is the `source` that has just begun, until Source is told about
	// its file. sourced has the copies there are, by path and text.
	sourcing *event
	sourced  map[string]string

	// The signals that CatchSignals catches, and a channel that gets them for
	// afterSignal. Set before the script starts, and not changed.
	seen   chan os.Signal
	caught []os.Signal

	wrapped map[string]any // WrapGo's results
}

// deferral is a deferred call that has not run, or not to its end.
type deferral struct {
	loc  shellexec.Loc
	text string
}

// event is an event that this process has seen begin.
type event struct {
	Event
	inTable      bool   // it has a row, which may be without its end
	passedBefore int    // len(passed) when it began
	old          *Event // the recorded one, if this is it again
}

// Failure is a command that failed, with nothing in the script to notice.
type Failure struct {
	Loc    shellexec.Loc
	Status int
	Text   string
	seq    int64
}

// Options are the choices of whoever starts a run or resumes one.
type Options struct {
	Warn   io.Writer // for what the journal has to say while the script runs
	NoHold bool      // run the cleanups at a failure, which closes the run

	// The rest is for Resume.
	Abandon bool   // run the cleanups, and nothing else
	From    string // where to go on, if it is not to be where the run ended; see Run.find
	InDoubt string // Rerun or Done: what to do about commands with no end
	// Ask puts a question to whoever is at the terminal, and returns the index
	// of the answer. The first letters of the answers differ. nil if nobody is
	// there. Then what would be a question is an error that names the flag.
	Ask func(question string, answers []string) int
}

// The answers to what became of a command that has no end.
const (
	Rerun = "rerun" // run it again
	Done  = "done"  // it got to its end, and all was well
)

func newJournal(st *shellexec.State, opt Options) *Journal {
	return &Journal{st: st, warn: opt.Warn, ask: opt.Ask, noHold: opt.NoHold, attempt: 1, exit: os.Exit, limit: maxMemory,
		open: map[*shellexec.Step]*event{}, wrapped: map[string]any{}, sourced: map[string]string{}, causes: map[error]int64{}}
}

// attach puts the journal in the session. The builtins are the caller's to
// wrap, with WrapGo.
func (j *Journal) attach() {
	j.st.Recorder = j
	j.st.WrapGo = j.WrapGo
}

// Start makes a new run, for script with its arguments, and records st's
// session in it from here on. An error means that nothing is being recorded.
func Start(st *shellexec.State, script string, args []string, opt Options) (*Journal, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	j := newJournal(st, opt)
	if j.dir, j.lock, err = newRunDir(root, script, now); err != nil {
		return nil, err
	}
	if j.db, err = newDB(j.dir); err == nil {
		err = j.facts(now, script, args)
	}
	if err != nil {
		j.Discard()
		return nil, err
	}
	j.attach()
	return j, nil
}

func (j *Journal) facts(now time.Time, script string, args []string) error {
	cwd, _ := os.Getwd()
	abs, err := filepath.Abs(script)
	if err != nil {
		abs = script
	}
	argv, err := json.Marshal(args)
	if err != nil {
		return err
	}
	input := ""
	if pipedInput(j.st.IO.In) {
		input = "piped"
	}
	return j.setFacts(map[string]string{
		"format": strconv.Itoa(format), "script": abs, "name": script, "args": string(argv), "cwd": cwd, "input": input, "boot": bootID(),
		"pid": strconv.Itoa(os.Getpid()), "started": strconv.FormatInt(now.UnixMicro(), 10),
	})
}

// pipedInput reports whether in is a pipe or a file, with something in it that
// cannot be had a second time from where the script left off. /dev/null, which
// is what a script started by cron has, is neither.
func pipedInput(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && (fi.Mode().IsRegular() || fi.Mode()&(os.ModeNamedPipe|os.ModeSocket) != 0)
}

// setFacts writes rows of the run table, over any there are.
func (j *Journal) setFacts(facts map[string]string) error {
	return j.db.WriteTxn(func(tx *bytdb.Txn) error { return putFacts(tx, facts) })
}

func putFacts(tx *bytdb.Txn, facts map[string]string) error {
	for k, v := range facts {
		ok, err := tx.Update(runTable, []any{k}, map[string]any{"value": v})
		if err == nil && !ok {
			err = tx.Insert(runTable, k, v)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Empty reports whether the script has done nothing so far that would be worth
// keeping: it has a syntax error, say.
//
// Never for a run that is being resumed. That one has a history, whatever its
// script looks like now.
func (j *Journal) Empty() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.seq == 0 && j.re == nil && j.attempt == 1
}

// ID is the run's name, as `grsh runs` shows it.
func (j *Journal) ID() string { return filepath.Base(j.dir) }

// recording reports whether events are being kept. Callers have the lock.
func (j *Journal) recording() bool { return j.db != nil && !j.off }

// stop ends the recording and not the script. What is there stays, with the
// reason: a run with a hole in it must not be taken for a whole one.
func (j *Journal) stop(err error) {
	j.off = true
	j.pending = nil
	msg := serr.WrapAsSErr(err).GetError().Error()
	fmt.Fprintf(j.warn, "grsh: the journal has stopped recording, and the script goes on: %s\n", msg)
	_ = os.Remove(filepath.Join(j.dir, wholeFile))
	_ = j.setFacts(map[string]string{"stopped": msg}) // on a full disk this fails, see wholeFile
}

// ---- steps ----

// Begin implements shellexec.Recorder.
func (j *Journal) Begin(step *shellexec.Step) (shellexec.Verdict, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	k, full := kindOf(step), step.String()
	if step.Capture {
		// The same command, but its output counts. If an edit puts `ls` in a
		// capture, the recorded one has no output to give it.
		full = captured + full
	}
	if j.stopping() {
		return shellexec.Verdict{}, shellexec.ErrInterrupted
	}
	if j.re != nil {
		if old := j.next(k, step.Loc, step.Line(), full); old != nil {
			return j.again(step, k, old)
		}
	}
	if !j.recording() {
		return shellexec.Verdict{}, nil
	}
	e := j.newEvent(k, step.Loc, step.Line(), full)
	j.said, j.hush = 0, 0
	step.Event = e.Seq
	e.passedBefore = len(j.passed)
	j.open[step] = e
	if k == kindSource {
		j.sourcing = e
	}
	// Only what can be cut off halfway needs a row before it starts. That goes
	// for a `source` too, which other events come in the middle of: without
	// its row there would be a hole in front of them.
	if k == kindRun || k == kindJob || k == kindExec || k == kindSource {
		if err := j.write(e); err != nil {
			j.stop(err)
		}
	}
	return shellexec.Verdict{}, nil // it is new, so the journal only watches
}

// End implements shellexec.Recorder.
func (j *Journal) End(step *shellexec.Step, res shellexec.Result) {
	if !res.Skipped {
		j.afterSignal(step, res.Status) // before the lock, which the signal needs
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	e := j.open[step]
	delete(j.open, step)
	if e == nil {
		return // it began before the recording did, or the run is over
	}
	e.Ended, e.Status = time.Now(), res.Status
	if res.Status != 0 {
		j.lastFailed = Failure{Loc: e.Loc, Status: res.Status, Text: e.Text, seq: e.Seq}
	}
	j.notePassed(e, res)
	if j.re != nil {
		j.sameAgain(e, res)
		return // its row is there, from the first time
	}
	if !j.recording() {
		j.lateEnd(e)
		return
	}
	isSource := e.Kind == string(kindSource)
	if isSource && !res.Unwound {
		e.Until = j.seq
	}
	// What a `source` printed into a capture is what the commands in the file
	// did, and theirs is recorded. It runs again on resume, and so do they.
	if step.Capture && !isSource && e.Kind != string(kindShell) {
		if err := j.keep(e, res.Output); err != nil {
			j.stop(err)
			return
		}
	}
	if err := j.write(e); err != nil {
		j.stop(err)
	}
}

// notePassed keeps account of the failures nobody looked at. It goes on when
// the recording has stopped, since it needs no disk.
func (j *Journal) notePassed(e *event, res shellexec.Result) {
	if e.Kind == string(kindJob) {
		return // over at any time, and no statement's status
	}
	j.lastEnded = e.Seq
	if res.Status == 0 {
		return
	}
	if e.Kind == string(kindSource) && len(j.passed) > e.passedBefore {
		// A `source` has the status of the file's last command. That failure
		// is in the list, and looking at the status of the `source` is looking
		// at it.
		j.lastEnded = j.passed[len(j.passed)-1].seq
		return
	}
	if res.Unchecked {
		j.passed = append(j.passed, Failure{Loc: e.Loc, Status: res.Status, Text: e.Text, seq: e.Seq})
	}
}

// StatusRead implements shellexec.Watcher: the script asked for the status, so
// if it was a failure, it knows.
func (j *Journal) StatusRead() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if n := len(j.passed); n > 0 && j.passed[n-1].seq == j.lastEnded {
		j.passed = j.passed[:n-1]
	}
}

// Print implements shellexec.Watcher. What was printed before the resume point is
// not printed again.
//
// No event stands for a print, so they are counted. The row of each command has
// how many there were since the one before, and that many are swallowed after
// the last command that is skipped. One more than that is new: the script has
// been fixed, and has got further.
//
// A time.Sleep is asked about and counted as well (WrapGo). It is like a print:
// it had its effect, and nobody wants to have it again.
func (j *Journal) Print() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.said++
	if j.stopping() {
		if j.said > j.hush && j.re != nil && j.re.run.State != stateCrashed {
			j.st.Interrupt() // it had not got this far
		}
		return false
	}
	if j.re != nil && !j.re.over() || j.said <= j.hush {
		return false
	}
	if j.re != nil {
		j.goLive(j.st.At)
	}
	return true
}

// Tripped implements shellexec.Watcher.
func (j *Journal) Tripped(event int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.tripped { // a cleanup may trip it once more, and is not why the script ended
		j.tripped, j.trippedAt = true, event
	}
	if j.abandon && j.re == nil {
		j.passed = append(j.passed, j.lastFailed) // a cleanup that failed
	}
}

// Failed implements shellexec.Watcher.
func (j *Journal) Failed(err error, event int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.blame(err, event)
}

// blame notes that err came from event. It goes by the error at the bottom of
// the chain, which stays the same one however often the script wraps it.
func (j *Journal) blame(err error, event int64) {
	if root := serr.WrapAsSErr(err).GetError(); reflect.ValueOf(root).Comparable() {
		j.causes[root] = event
	}
}

// cause is the event that err came from, or 0.
func (j *Journal) cause(err error) int64 {
	for err != nil {
		if reflect.ValueOf(err).Comparable() {
			if e, ok := j.causes[err]; ok {
				return e
			}
		}
		switch x := err.(type) {
		case interface{ Panicked() any }: // panic(err)
			err, _ = x.Panicked().(error)
		case interface{ Unwrap() []error }: // errors.Join(err, err2)
			for _, one := range x.Unwrap() {
				if e := j.cause(one); e != 0 {
					return e
				}
			}
			return 0
		default:
			err = errors.Unwrap(err)
		}
	}
	return 0
}

// ---- values ----

// Observe implements shellexec.Watcher.
func (j *Journal) Observe(at shellexec.Loc, name, arg string, read func() []string) []string {
	text := name
	if arg != "" {
		text += " " + shellexec.QuoteWord(arg)
	}
	outs := j.observe(at, text, text, reflect.TypeFor[func() []string](), func() []reflect.Value {
		return []reflect.Value{reflect.ValueOf(read())}
	})
	return outs[0].Interface().([]string)
}

// observe returns the values that call returned the last time, or calls it and
// records what it returns. t is the type of the function, for reading them back.
func (j *Journal) observe(at shellexec.Loc, text, full string, t reflect.Type, call func() []reflect.Value) []reflect.Value {
	j.mu.Lock()
	switch {
	case !j.stopping():
		if j.re != nil {
			if old := j.next(kindObserve, at, text, full); old != nil {
				defer j.mu.Unlock()
				return j.recorded(t, old)
			}
		}
	case j.re == nil || j.re.run.State != stateCrashed:
		defer j.mu.Unlock()
		j.st.Interrupt() // the run had not got this far
		return zeros(t)
	default:
		// A crash loses what was read since the last command. There may be
		// deferred calls after this, so on it goes, with what is there now.
	}
	j.mu.Unlock() // not held while it runs: readLine can wait for a long time
	outs := call()
	for i, o := range outs {
		if now, ok := o.Interface().(time.Time); ok {
			// Without the monotonic clock's reading, which cannot be recorded.
			// With it, `time.Now().Sub(start)` would be one number now, and
			// another by a few microseconds on resume.
			outs[i] = reflect.ValueOf(now.Round(0))
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.recording() && j.re == nil {
		e := j.newEvent(kindObserve, at, text, full)
		e.Ended = e.Started
		j.keepValues(e, outs)
		if err := j.full(); err != nil {
			j.stop(err)
		} else if !j.off {
			j.pending = append(j.pending, e) // it waits for the next command
		}
	}
	return outs
}

// keepValues puts what a Go function returned in its event, and notes the errors
// in it as coming from there.
func (j *Journal) keepValues(e *event, outs []reflect.Value) {
	for _, o := range outs {
		if o.Type() == errorType && !o.IsNil() {
			j.blame(o.Interface().(error), e.Seq)
		}
	}
	b, err := encodeValues(outs)
	if err == nil {
		err = j.keep(e, b)
	}
	if err != nil {
		j.stop(err)
	}
}

// WrapGo is shellexec.State.WrapGo. It returns a function that is recorded
// when it is called, for one that reads the world or changes it, and fn for
// the rest.
//
// reflect.MakeFunc gives a function of exactly fn's type, so that nothing
// between here and the script has to know: not the evaluators, and not a
// script that keeps `now := time.Now` and calls it later.
func (j *Journal) WrapGo(name string, fn any) any {
	class := goEffects[name]
	switch {
	case class == observe, class == act, class == sleep:
	case class == print_ && strings.HasPrefix(name, "logger."):
		// The ones in fmt write to the session's streams, and are asked about
		// there (Print). These write to stderr by themselves.
	default:
		return fn
	}
	if w, ok := j.wrapped[name]; ok {
		return w
	}
	fv := reflect.ValueOf(fn)
	call, variadic := fv.Call, fv.Type().IsVariadic()
	if variadic {
		call = fv.CallSlice // MakeFunc hands the variadic part over as a slice
	}
	w := reflect.MakeFunc(fv.Type(), func(args []reflect.Value) []reflect.Value {
		switch class {
		case act:
			return j.act(name, fv.Type(), args, call)
		case print_, sleep:
			if !j.Print() {
				return zeros(fv.Type())
			}
			return call(args)
		}
		text, full := describe(name, args, variadic)
		return j.observe(j.st.At, text, full, fv.Type(), func() []reflect.Value { return call(args) })
	}).Interface()
	j.wrapped[name] = w
	return w
}

// zeros is what a function of type t returns if it does nothing.
func zeros(t reflect.Type) []reflect.Value {
	outs := make([]reflect.Value, t.NumOut())
	for i := range outs {
		outs[i] = reflect.Zero(t.Out(i))
	}
	return outs
}

// act runs a Go function that changes something, os.RemoveAll say. It is a
// command by another name, and has a row from its start like one.
func (j *Journal) act(name string, t reflect.Type, args []reflect.Value, call func([]reflect.Value) []reflect.Value) []reflect.Value {
	text, full := describe(name, args, t.IsVariadic())
	j.mu.Lock()
	if j.stopping() {
		defer j.mu.Unlock()
		j.st.Interrupt()
		return zeros(t)
	}
	if j.re != nil {
		if old := j.next(kindAct, j.st.At, text, full); old != nil {
			defer j.mu.Unlock()
			j.said = 0
			if old.cutOff() { // see again
				j.st.Interrupt()
				return zeros(t)
			}
			return j.recorded(t, old)
		}
	}
	var e *event
	if j.recording() {
		e = j.newEvent(kindAct, j.st.At, text, full)
		j.said, j.hush = 0, 0
		if err := j.write(e); err != nil {
			j.stop(err)
		}
	}
	j.mu.Unlock() // not held while it runs: a job may end meanwhile
	outs := call(args)
	j.mu.Lock()
	defer j.mu.Unlock()
	if e == nil {
		return outs
	}
	e.Ended = time.Now()
	for _, o := range outs {
		if o.Type() == errorType && !o.IsNil() {
			e.Status = 1
		}
	}
	if j.unwinding && e.Status != 0 { // `defer os.Remove(lock)`, whose error nobody gets
		j.passed = append(j.passed, Failure{Loc: e.Loc, Status: e.Status, Text: e.Text, seq: e.Seq})
	}
	if !j.recording() {
		j.lateEnd(e)
		return outs
	}
	j.keepValues(e, outs)
	if j.off {
		return outs
	}
	if err := j.write(e); err != nil {
		j.stop(err)
	}
	return outs
}

// describe writes a call for people, with long arguments cut short, and in
// full for the fingerprint.
func describe(name string, args []reflect.Value, variadic bool) (text, full string) {
	if n := len(args) - 1; variadic { // f(a, b) and not f([]string{"a", "b"})
		rest := args[n]
		args = slices.Clone(args[:n])
		for i := range rest.Len() {
			args = append(args, rest.Index(i))
		}
	}
	var short, long []string
	for _, a := range args {
		s := fmt.Sprintf("%#v", a.Interface())
		if a.Kind() == reflect.String {
			s = strconv.Quote(a.String())
		}
		long = append(long, s)
		if r := []rune(s); len(r) > 60 {
			s = string(r[:60]) + "…"
		}
		short = append(short, s)
	}
	return name + "(" + strings.Join(short, ", ") + ")", name + "(" + strings.Join(long, ", ") + ")"
}

// ---- rows ----

// fingerprint tells an event from another. full is all there is to it, and the
// working directory counts: `rm -r build` is another command elsewhere. The line
// is left out, so that an edit further up changes nothing.
func fingerprint(k kind, cwd, full string) string {
	sum := sha256.Sum256([]byte(string(k) + "\x00" + cwd + "\x00" + full))
	mark := ""
	if strings.HasPrefix(full, captured) {
		mark = captureMark
	}
	return mark + hex.EncodeToString(sum[:12])
}

const (
	captured = "capture\x00" // in front of the text of a command in a $(...)
	// captureMark is in front of its fingerprint, where it can be seen.
	captureMark = "$"
)

// newEvent numbers an event that begins now.
func (j *Journal) newEvent(k kind, at shellexec.Loc, text, full string) *event {
	cwd, _ := os.Getwd()
	j.seq++
	j.size += rowMemory + len(text)
	return &event{Event: Event{Seq: j.seq, Kind: string(k), Loc: at, Text: text, Cwd: cwd,
		Fingerprint: fingerprint(k, cwd, full), Started: time.Now(), Said: j.said, DeferReg: j.deferReg, DeferAt: j.deferAt}}
}

// keep puts what an event recorded in the event, or in a file if it is big.
func (j *Journal) keep(e *event, b []byte) error {
	if len(b) <= maxInline {
		e.Out = append([]byte(nil), b...) // b is somebody's buffer
		j.size += len(b)
		return nil
	}
	var err error
	e.outfile, err = saveOut(j.dir, e.Seq, j.attempt, b)
	return err
}

// lateEnd writes the end of a command that began before the recording stopped,
// if that can still be done. Otherwise its row would say that grsh died in it.
func (j *Journal) lateEnd(e *event) {
	if j.db != nil && e.inTable {
		_ = j.write(e) // stop has said already that something is wrong
	}
}

// full is an error once the run has outgrown its memory.
func (j *Journal) full() error {
	if j.size <= j.limit {
		return nil
	}
	return serr.New(fmt.Sprintf("it holds %d events, and no more would fit in memory", j.seq-1))
}

// write puts an event in the table, or updates the row it has, together with
// the values that have been waiting for it.
func (j *Journal) write(e *event) error {
	// Not for an update: a command that has a start should get its end.
	if e != nil && !e.inTable {
		if err := j.full(); err != nil {
			return err
		}
	}
	pending := j.pending
	j.pending = nil
	return j.db.WriteTxn(func(tx *bytdb.Txn) error {
		for _, p := range pending {
			if err := tx.Insert(eventsTable, p.row()...); err != nil {
				return err
			}
		}
		if e == nil {
			return nil
		}
		if e.inTable {
			row, set := e.row(), map[string]any{}
			for i, c := range eventColumns {
				switch c.Name {
				case "ended", "status", "out", "outfile", "until":
					set[c.Name] = row[i]
				}
			}
			_, err := tx.Update(eventsTable, []any{e.Seq}, set)
			return err
		}
		e.inTable = true
		return tx.Insert(eventsTable, e.row()...)
	})
}

// row is the event in the order of eventColumns.
func (e *Event) row() []any {
	out := string(e.Out)
	if e.outfile != "" {
		out = "" // it is in the file
	}
	r := []any{e.Seq, e.Kind, e.Loc.File, int64(e.Loc.Line), e.Text, e.Fingerprint, e.Cwd,
		e.Started.UnixMicro(), nil, nil, out, e.outfile, e.Said, nil, nil, nil}
	if !e.Ended.IsZero() {
		r[8], r[9] = e.Ended.UnixMicro(), int64(e.Status)
	}
	if e.Until != 0 {
		r[13] = e.Until
	}
	if e.DeferReg != 0 {
		r[14], r[15] = e.DeferReg, e.DeferAt
	}
	return r
}

// Source is told about a file that is about to run: the script, and then each
// file it sources. text and err are what reading it gave, and Source returns
// what to run. It keeps a copy of each. One that is sourced again unchanged is
// kept once.
//
// A run that is abandoned runs the copies. It is to do what it did and then
// clean up, whatever has become of the script since.
func (j *Journal) Source(path string, text []byte, err error) ([]byte, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	e := j.sourcing
	j.sourcing = nil
	if j.re != nil {
		if j.abandon {
			name := scriptFile
			if e != nil {
				name = string(e.old.Out)
			}
			if b, rerr := os.ReadFile(filepath.Join(j.dir, name)); rerr == nil && name != "" {
				return b, nil
			}
			return text, err
		}
		if err == nil {
			j.re.sources = append(j.re.sources, sourceText{e, path, text})
		}
		return text, err
	}
	if err == nil && j.recording() {
		if serr := j.saveSource(e, path, text); serr != nil {
			j.stop(serr)
		}
	}
	return text, err
}

// saveSource keeps a copy of a file and notes in e, the `source`, which copy it
// is. e is nil for the script itself.
func (j *Journal) saveSource(e *event, path string, text []byte) error {
	if e == nil {
		if err := os.WriteFile(filepath.Join(j.dir, scriptFile), text, 0o600); err != nil {
			return serr.Wrap(err, "op", "keep a copy of the script")
		}
		return nil
	}
	sum := sha256.Sum256(append([]byte(path+"\x00"), text...))
	key := string(sum[:])
	name := j.sourced[key]
	if name == "" {
		var err error
		if name, err = saveSourced(j.dir, path, text); err != nil {
			return serr.Wrap(err, "op", "keep a copy of a sourced file")
		}
		j.sourced[key] = name
		if abs, err := filepath.Abs(path); err == nil {
			if err := j.setFacts(map[string]string{copyFact + name: abs}); err != nil {
				return err
			}
		}
	}
	e.Out = []byte(name)
	_, err := j.db.Update(eventsTable, []any{e.Seq}, map[string]any{"out": name})
	return err
}

// copyFact is how the facts begin that say what file a copy is of.
const copyFact = "copy "

// Copy is the kept copy of a sourced file, in a run that is being abandoned. The
// session looks into such files before the script begins (runner/sourced.go).
func (j *Journal) Copy(path string) ([]byte, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	abs, err := filepath.Abs(path)
	if j.re == nil || !j.abandon || err != nil {
		return nil, false
	}
	for name, of := range j.re.run.copies {
		if of == abs {
			b, err := os.ReadFile(filepath.Join(j.dir, name))
			return b, err == nil
		}
	}
	return nil, false
}

// ---- deferred calls ----

// Deferred implements shellexec.Cleanups. The mark is the number of the event
// that comes next, which tells what was there already when the call was
// registered.
func (j *Journal) Deferred(at shellexec.Loc, text string) int64 {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.defers = append(j.defers, deferral{at, text})
	return j.seq + 1
}

// Enter implements shellexec.Cleanups. Deferred calls run in the opposite order
// of their registration, across all functions: the inner ones have returned by
// the time an outer one does. So it is always the last one.
//
// It stays in the list until it is over. If Ctrl+C comes in the middle of it, it
// has not cleaned up, and is still waiting.
func (j *Journal) Enter(mark int64) (outer int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.stopping() {
		// The script of a run that is abandoned was to be interrupted, and the
		// function returned before it was noticed. Not in the cleanup, please.
		j.st.TakeInterrupt()
	}
	j.begun = append(j.begun, len(j.defers)-1)
	outer = j.deferReg
	if outer == 0 {
		// One inside another counts as part of it. If the first event is of
		// something else, there is none in this one, and nobody will ask.
		j.deferReg, j.deferAt = mark, j.seq+1
	}
	return outer
}

// Leave implements shellexec.Cleanups.
func (j *Journal) Leave(outer int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.deferReg = outer
	n := len(j.begun) - 1
	// Not always the last one: if it failed, there may be some after it that
	// functions called by it had registered, and that are held.
	at := j.begun[n]
	j.begun = j.begun[:n]
	j.defers = slices.Delete(j.defers, at, at+1)
}

// Hold implements shellexec.Cleanups.
func (j *Journal) Hold() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.abandon {
		// The script has failed as it did then, and now they run. What it was
		// interrupted by has done its work, and would stop them too.
		j.st.TakeInterrupt()
		j.unwinding = true
		if j.re != nil && j.re.over() {
			j.goLive(shellexec.Loc{})
		}
		return false
	}
	if j.re != nil && !j.re.over() {
		return true // it has not got to where it was, and must leave all as it is
	}
	return !j.noHold && !j.off
}

// ---- the end ----

// How a run ended, as the run table has it. One that has none of these is
// still going on, or crashed.
const (
	outcomeOK          = "ok"
	outcomeFailed      = "failed" // a nonzero status, from exit, errexit or the last command
	outcomeError       = "error"  // a Go error or a panic
	outcomeInterrupted = "interrupted"
	outcomeAbandoned   = "abandoned" // it failed, and its cleanups have been run since
)

// What ended the script, for a run that failed. It decides where to resume.
const (
	howErrexit = "errexit"
	howExit    = "exit"
	howError   = "error"
	howSignal  = "signal"
	howEnd     = "end" // it got to its last line, which failed
)

// Ending is what there is to say about a run that is over.
type Ending struct {
	Passed []Failure // what failed while the script went on, oldest first
	Note   string    // how to go on with a run that failed, or ""
	Status int       // what grsh should exit with
}

// ScriptOver says that the script has ended, before the jobs are settled and the
// run is finished. If a resumed run has got to where it was, this is further than
// that, if only to its end. So the jobs that it held back start now, while there is
// still somebody to see to them, and a journal to write down what becomes of them.
func (j *Journal) ScriptOver() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.db != nil && j.re != nil && j.re.over() {
		j.goLive(shellexec.Loc{})
	}
}

// Finish closes the run. status is what grsh is going to exit with, and err
// what the script ended by, nil if it got to its end.
func (j *Journal) Finish(status int, err error) Ending {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.db == nil {
		return Ending{Status: status}
	}
	if j.re != nil {
		if !j.re.over() {
			return j.endedEarly()
		}
		j.goLive(shellexec.Loc{}) // for a caller without a ScriptOver
	}
	outcome, msg, how, event := outcomeOK, "", "", int64(0)
	exit, isExit := errors.AsType[shellexec.ExitErr](err)
	switch {
	case j.abandon:
		outcome, status = outcomeAbandoned, 0
		if len(j.passed) > 0 {
			status = 1 // one of the cleanups failed
		}
	case errors.Is(err, shellexec.ErrInterrupted):
		outcome, how = outcomeInterrupted, howSignal
	case err != nil && !isExit:
		outcome, how, event = outcomeError, howError, j.cause(err)
		msg = serr.WrapAsSErr(err).GetError().Error()
	case isExit && exit.Code != 0 && j.tripped:
		outcome, how, event = outcomeFailed, howErrexit, j.trippedAt
	case isExit && exit.Code != 0:
		outcome, how = outcomeFailed, howExit
	case status != 0:
		outcome, how, event = outcomeFailed, howEnd, j.lastEnded
	}
	// The last command's failure is the script's own, if that is where it
	// ended. The script did not go on after it.
	passed := j.passed
	if n := len(passed); n > 0 && err == nil && status != 0 && passed[n-1].seq == j.lastEnded {
		passed = passed[:n-1]
	}
	j.cleaned = j.st.Cleaned()
	j.close(outcome, status, msg, how, event)
	end := Ending{Passed: passed, Status: status, Note: j.note}
	prune(filepath.Dir(j.dir), keepRuns)
	return end
}

// close writes the end of the run and lets go of it. Callers have the lock.
func (j *Journal) close(outcome string, status int, msg, how string, event int64) {
	said := j.said
	for _, e := range j.open {
		if !e.inTable && e.Kind != string(kindJob) {
			// A `wait`, cut off. It has no row, so what was printed before it
			// was printed after the last command that has one.
			said = e.Said
		}
	}
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return ""
	}
	facts := map[string]string{"outcome": outcome, "status": strconv.Itoa(status), "error": msg,
		"how": how, "event": strconv.FormatInt(event, 10), "said": strconv.FormatInt(said, 10),
		"cleaned": yes(j.cleaned), "nohold": yes(j.noHold),
		"ended": strconv.FormatInt(time.Now().UnixMicro(), 10)}
	if !j.off {
		if err := j.write(nil); err != nil { // the values read since the last command
			j.stop(err)
		}
	}
	held := slices.Clone(j.defers)
	for _, i := range j.begun { // the signal handler gets here in the middle of one
		held[i].text += "   (cut off in the middle)"
	}
	err := j.db.WriteTxn(func(tx *bytdb.Txn) error {
		if err := putHeld(tx, held); err != nil {
			return err
		}
		return putFacts(tx, facts)
	})
	if err == nil {
		// Read back, and not made up from what is known here, since this is
		// what a resume will go by.
		r := &Run{ID: filepath.Base(j.dir)}
		if err = r.load(j.db, j.dir); err == nil {
			j.note = r.note()
		}
	}
	if cerr := closeDB(j.db); err == nil {
		err = cerr
	}
	if err != nil && !j.off {
		// What is on the disk now is no use for a resume, and does not say
		// which cleanups are left. So this is the only place that does.
		_ = os.Remove(filepath.Join(j.dir, wholeFile))
		fmt.Fprintf(j.warn, "grsh: the end of the journal could not be written: %s\n",
			serr.WrapAsSErr(err).GetError().Error())
		if n := len(held); n > 0 {
			fmt.Fprintf(j.warn, "  %s NOT run:\n%s", plural(n, "cleanup"), heldList(held))
		}
	}
	j.db = nil
	j.lock.Close()
}

// putHeld writes the deferred calls that have not run, over what is there.
func putHeld(tx *bytdb.Txn, defers []deferral) error {
	if err := tx.Truncate(heldTable, false); err != nil {
		return err
	}
	for i := range defers {
		d := defers[len(defers)-1-i]
		if err := tx.Insert(heldTable, int64(i+1), d.loc.File, int64(d.loc.Line), d.text); err != nil {
			return err
		}
	}
	return nil
}

// release lets go of a run that is being resumed, and leaves it as it was.
func (j *Journal) release() {
	if j.db != nil {
		_ = closeDB(j.db) // nothing has been written to it
		j.db = nil
	}
	j.lock.Close()
}

// Discard removes the run, for a script that never began (Empty).
func (j *Journal) Discard() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.db != nil {
		_ = closeDB(j.db)
		j.db = nil
	}
	_ = os.RemoveAll(j.dir) // newRunDir made it, for this run alone
	j.lock.Close()
}
