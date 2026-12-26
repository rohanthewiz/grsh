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
// One rule comes before the rest: a run that is recorded is the same run. It
// has the same commands, output and status as without the journal. So a journal
// that cannot go on, because the disk is full, says so once on stderr and
// stops recording, and the script never hears of it.
//
// The lock is for background jobs, which end on goroutines of their own.
// Everything else comes from the evaluator.
type Journal struct {
	st   *shellexec.State
	warn io.Writer
	dir  string
	lock *os.File

	mu  sync.Mutex
	db  *bytdb.Engine // nil once the run is over
	off bool          // recording has stopped; see stop
	seq int64         // the last event's number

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
	passed    []Failure
	lastEnded int64

	// The signals that CatchSignals catches, and a channel that gets them for
	// afterSignal. Set before the script starts, and not changed.
	seen   chan os.Signal
	caught []os.Signal

	wrapped map[string]any  // WrapGo's results
	sources map[string]bool // the files that saveSource has
}

// event is a row of the events table.
type event struct {
	seq                    int64
	kind                   kind
	loc                    shellexec.Loc
	text, fingerprint, cwd string
	started, ended         time.Time
	status                 int
	out                    []byte
	outfile                string
	inTable                bool // the start has been written
	passedBefore           int  // len(passed) when it began
}

// Failure is a command that failed, with nothing in the script to notice.
type Failure struct {
	Loc    shellexec.Loc
	Status int
	Text   string
	seq    int64
}

// Start makes a new run, for script with its arguments, and records st's
// session in it from here on. What it has to say while the script runs goes to
// warn. An error means that nothing is being recorded.
func Start(st *shellexec.State, script string, args []string, warn io.Writer) (*Journal, error) {
	root, err := Root()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	dir, lock, err := newRunDir(root, script, now)
	if err != nil {
		return nil, err
	}
	j := &Journal{st: st, warn: warn, dir: dir, lock: lock, limit: maxMemory,
		open: map[*shellexec.Step]*event{}, wrapped: map[string]any{}, sources: map[string]bool{}}
	if j.db, err = createDB(dir); err == nil {
		err = j.facts(now, script, args)
	}
	if err != nil {
		j.Discard()
		return nil, err
	}
	st.Recorder = j
	st.WrapGo = j.WrapGo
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
	return j.setFacts(map[string]string{
		"format": strconv.Itoa(format), "script": abs, "args": string(argv), "cwd": cwd,
		"pid": strconv.Itoa(os.Getpid()), "started": strconv.FormatInt(now.UnixMicro(), 10),
	})
}

// setFacts writes rows of the run table, over any there are.
func (j *Journal) setFacts(facts map[string]string) error {
	return j.db.WriteTxn(func(tx *bytdb.Txn) error {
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
	})
}

// Empty reports whether the script has done nothing so far that would be worth
// keeping: it has a syntax error, say.
func (j *Journal) Empty() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.seq == 0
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
	if !j.recording() {
		return shellexec.Verdict{}, nil
	}
	e := j.newEvent(kindOf(step), step.Loc, step.Line(), step.String())
	e.passedBefore = len(j.passed)
	j.open[step] = e
	// Only what can be cut off halfway needs a row before it starts.
	if e.kind == kindRun || e.kind == kindJob || e.kind == kindExec {
		if err := j.write(e); err != nil {
			j.stop(err)
		}
	}
	return shellexec.Verdict{}, nil // the journal watches, and never decides
}

// End implements shellexec.Recorder.
func (j *Journal) End(step *shellexec.Step, res shellexec.Result) {
	j.afterSignal(step, res.Status) // before the lock, which the signal needs
	j.mu.Lock()
	defer j.mu.Unlock()
	e := j.open[step]
	delete(j.open, step)
	if e == nil {
		return // it began before the recording did, or the run is over
	}
	e.ended, e.status = time.Now(), res.Status
	j.notePassed(e, res)
	if !j.recording() {
		j.lateEnd(e)
		return
	}
	// What a `source` printed into a capture is what the commands in the file
	// did, and theirs is recorded. It runs again on resume, and so do they.
	if step.Capture && e.kind != kindShell {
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
	if e.kind == kindJob {
		return // over at any time, and no statement's status
	}
	j.lastEnded = e.seq
	if res.Status == 0 {
		return
	}
	if e.kind == kindShell && len(j.passed) > e.passedBefore {
		// A `source` has the status of the file's last command. That failure
		// is in the list, and looking at the status of the `source` is looking
		// at it.
		j.lastEnded = j.passed[len(j.passed)-1].seq
		return
	}
	if res.Unchecked {
		j.passed = append(j.passed, Failure{Loc: e.loc, Status: res.Status, Text: e.text, seq: e.seq})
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

// ---- values ----

// Observe implements shellexec.Watcher.
func (j *Journal) Observe(at shellexec.Loc, name, arg string, read func() []string) []string {
	vals := read()
	text := name
	if arg != "" {
		text += " " + shellexec.QuoteWord(arg)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.recording() {
		j.observeValues(at, text, text, []reflect.Value{reflect.ValueOf(vals)})
	}
	return vals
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
	if class != observe && class != act {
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
		if class == act {
			return j.act(name, args, variadic, call)
		}
		outs := call(args)
		text, full := describe(name, args, variadic)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.recording() {
			j.observeValues(j.st.At, text, full, outs)
		}
		return outs
	}).Interface()
	j.wrapped[name] = w
	return w
}

// observeValues adds a value to the ones waiting for the next command.
func (j *Journal) observeValues(at shellexec.Loc, text, full string, vals []reflect.Value) {
	e := j.newEvent(kindObserve, at, text, full)
	e.ended = e.started
	b, err := encodeValues(vals)
	if err == nil {
		err = j.keep(e, b)
	}
	if err == nil {
		err = j.full()
	}
	if err != nil {
		j.stop(err)
		return
	}
	j.pending = append(j.pending, e)
}

// act runs a Go function that changes something, os.RemoveAll say. It is a
// command by another name, and has a row from its start like one.
func (j *Journal) act(name string, args []reflect.Value, variadic bool, call func([]reflect.Value) []reflect.Value) []reflect.Value {
	text, full := describe(name, args, variadic)
	j.mu.Lock()
	var e *event
	if j.recording() {
		e = j.newEvent(kindAct, j.st.At, text, full)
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
	e.ended = time.Now()
	for _, o := range outs {
		if o.Type() == errorType && !o.IsNil() {
			e.status = 1
		}
	}
	if !j.recording() {
		j.lateEnd(e)
		return outs
	}
	b, err := encodeValues(outs)
	if err == nil {
		err = j.keep(e, b)
	}
	if err == nil {
		err = j.write(e)
	}
	if err != nil {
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

// newEvent numbers an event that begins now. full is what the fingerprint is
// of, with the working directory: `rm -r build` is another command elsewhere.
// The line is left out of it, so that an edit further up changes nothing.
func (j *Journal) newEvent(k kind, at shellexec.Loc, text, full string) *event {
	cwd, _ := os.Getwd()
	sum := sha256.Sum256([]byte(string(k) + "\x00" + cwd + "\x00" + full))
	j.seq++
	j.size += rowMemory + len(text)
	return &event{seq: j.seq, kind: k, loc: at, text: text, cwd: cwd,
		fingerprint: hex.EncodeToString(sum[:12]), started: time.Now()}
}

// keep puts what an event recorded in the event, or in a file if it is big.
func (j *Journal) keep(e *event, b []byte) error {
	if len(b) <= maxInline {
		e.out = append([]byte(nil), b...) // b is somebody's buffer
		j.size += len(b)
		return nil
	}
	var err error
	e.outfile, err = saveOut(j.dir, e.seq, b)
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
			_, err := tx.Update(eventsTable, []any{e.seq}, map[string]any{
				"ended": e.ended.UnixMicro(), "status": int64(e.status), "out": string(e.out), "outfile": e.outfile})
			return err
		}
		e.inTable = true
		return tx.Insert(eventsTable, e.row()...)
	})
}

// row is the event in the order of eventColumns.
func (e *event) row() []any {
	r := []any{e.seq, string(e.kind), e.loc.File, int64(e.loc.Line), e.text, e.fingerprint, e.cwd,
		e.started.UnixMicro(), nil, nil, string(e.out), e.outfile}
	if !e.ended.IsZero() {
		r[8], r[9] = e.ended.UnixMicro(), int64(e.status)
	}
	return r
}

// Source keeps the text of a file that is about to run: the script, and then
// each file it sources. One that is sourced again unchanged is kept once.
func (j *Journal) Source(path string, text []byte) {
	sum := sha256.Sum256(append([]byte(path+"\x00"), text...))
	key := string(sum[:])
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.recording() || j.sources[key] {
		return
	}
	n := len(j.sources)
	j.sources[key] = true
	if err := saveSource(j.dir, path, text, n); err != nil {
		j.stop(serr.Wrap(err, "op", "keep a copy of the script"))
	}
}

// ---- the end ----

// How a run ended, as the run table has it. One that has none of these is
// still going on, or crashed.
const (
	outcomeOK          = "ok"
	outcomeFailed      = "failed" // a nonzero status, from exit, errexit or the last command
	outcomeError       = "error"  // a Go error or a panic
	outcomeInterrupted = "interrupted"
)

// Finish closes the run. status is what grsh is going to exit with, and err
// what the script ended by, nil if it got to its end. It returns the failures
// that the script went on after, oldest first.
func (j *Journal) Finish(status int, err error) []Failure {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.db == nil {
		return nil
	}
	outcome, msg := outcomeOK, ""
	var exit shellexec.ExitErr
	switch {
	case errors.Is(err, shellexec.ErrInterrupted):
		outcome = outcomeInterrupted
	case err != nil && !errors.As(err, &exit):
		outcome, msg = outcomeError, serr.WrapAsSErr(err).GetError().Error()
	case status != 0:
		outcome = outcomeFailed
	}
	// The last command's failure is the script's own, if that is where it
	// ended. The script did not go on after it.
	passed := j.passed
	if n := len(passed); n > 0 && err == nil && status != 0 && passed[n-1].seq == j.lastEnded {
		passed = passed[:n-1]
	}
	j.close(outcome, status, msg)
	if root := filepath.Dir(j.dir); root != "" {
		prune(root)
	}
	return passed
}

// close writes the end of the run and lets go of it. Callers have the lock.
func (j *Journal) close(outcome string, status int, msg string) {
	facts := map[string]string{"outcome": outcome, "status": strconv.Itoa(status), "error": msg,
		"ended": strconv.FormatInt(time.Now().UnixMicro(), 10)}
	if !j.off {
		if err := j.write(nil); err != nil { // the values read since the last command
			j.stop(err)
		}
	}
	err := j.setFacts(facts)
	if cerr := j.db.Close(); err == nil {
		err = cerr
	}
	if err != nil && !j.off {
		fmt.Fprintf(j.warn, "grsh: the end of the journal could not be written: %s\n",
			serr.WrapAsSErr(err).GetError().Error())
	}
	j.db = nil
	j.lock.Close()
}

// Discard removes the run, for a script that never began (Empty).
func (j *Journal) Discard() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.db != nil {
		_ = j.db.Close()
		j.db = nil
	}
	_ = os.RemoveAll(j.dir) // newRunDir made it, for this run alone
	j.lock.Close()
}
