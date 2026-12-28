package journal_test

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// The crash test. It takes every script in testdata/scripts and in testdata/
// resume, and stops it at each of its commands in turn:
//
//	plain run                       ──▶ files A, output A, status A
//	stop at command k ──▶ resume    ──▶ files B, output B1+B2, status B    A = B
//	stop at command k ──▶ abandon   ──▶ what stopping there does without holding
//
// Stopping is one of five things: the command fails, Ctrl+C, or kill -9 before the
// command, right after it, and once its end is written.
//
// So it makes its own cases, and whatever a script does is a test of resuming
// in the middle of that.

// The ways to stop.
const (
	stopFail      = "fail"      // the command fails, and errexit ends the script
	stopInterrupt = "interrupt" // Ctrl+C while it runs
	stopCrash     = "crash"     // kill -9 before it runs
	stopDone      = "done"      // kill -9 after it has run, before its end is written
	stopAfter     = "after"     // kill -9 after that
	stopUnwind    = "unwind"    // Ctrl+C, in a shell that it does not end, so that the cleanups run
)

// stopper is the journal with a command that something happens to. That command
// does nothing: it is stopped before it has.
type stopper struct {
	*journal.Journal
	at   int64
	how  string
	done *bool
}

func (s *stopper) Begin(step *shellexec.Step) (shellexec.Verdict, error) {
	v, err := s.Journal.Begin(step)
	if s.at == 0 { // the plain run
		return v, err
	}
	if s.how == stopUnwind && step.Event >= s.at && !*s.done && s.InDefer() {
		return v, err // it is a cleanup, and is completed first
	}
	if err != nil || step.Event < s.at || *s.done || s.how == stopDone || s.how == stopAfter {
		return v, err
	}
	*s.done = true
	s.WaitJobs() // so that it is the same every time; the rest is TestJobAtFailure's
	switch s.how {
	case stopUnwind:
		return v, shellexec.ErrInterrupted
	case stopFail:
		s.End(step, shellexec.Result{Status: 1})
		s.Tripped(step.Event)
		return v, shellexec.ExitErr{Code: 1}
	case stopCrash:
		s.Crash()
		runtime.Goexit()
	case stopInterrupt:
		s.Interrupted(syscall.SIGINT)
		runtime.Goexit()
	}
	panic("unknown way to stop")
}

func (s *stopper) End(step *shellexec.Step, res shellexec.Result) {
	hit := step.Event == s.at && !step.Background
	if hit && s.how == stopAfter {
		s.Journal.End(step, res)
	}
	if hit && (s.how == stopDone || s.how == stopAfter) {
		*s.done = true
		s.WaitJobs()
		s.Crash()
		runtime.Goexit()
	}
	s.Journal.End(step, res)
}

// tracer keeps what really runs.
type tracer struct {
	mu    sync.Mutex
	steps []string
}

func (t *tracer) Begin(step *shellexec.Step) (shellexec.Verdict, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := step.String(); !strings.HasPrefix(s, "source ") {
		// Whether a `source` is traced once more on resume depends on whether
		// its file had been begun. It does nothing by itself.
		t.steps = append(t.steps, s)
	}
	return shellexec.Verdict{}, nil
}
func (t *tracer) End(*shellexec.Step, shellexec.Result) {}

// world is a directory for a script to run in, with a home for its journal.
type world struct {
	t         *testing.T
	home, dir string
	script    string
	args      []string
}

func newWorld(t *testing.T, script string) *world {
	w := &world{t: t, home: t.TempDir(), script: script}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w.dir = dir
	b, _ := os.ReadFile(strings.TrimSuffix(script, ".grsh") + ".args")
	w.args = strings.Fields(string(b))
	return w
}

// attempt is what came of running the script once.
type attempt struct {
	out, warn string
	err       string // what the script ended by, for people
	status    int
	trace     []string
	id        string
	ended     bool // and not killed on the way
	how       string
}

// run runs the script. start puts the journal in the session, and may be nil.
// The session has a goroutine of its own, so that Goexit can stand for the death
// of the process.
func (w *world) run(start func(*runner.Session, *bytes.Buffer) (*journal.Journal, error)) attempt {
	w.t.Helper()
	env := os.Environ()
	defer func() { // a process has its own, and a script may change it
		os.Clearenv()
		for _, kv := range env {
			k, v, _ := strings.Cut(kv, "=")
			os.Setenv(k, v)
		}
	}()
	os.Setenv("HOME", w.home)
	if err := os.Chdir(w.dir); err != nil {
		w.t.Fatal(err)
	}
	var a attempt
	var out, warn bytes.Buffer
	var failed error
	done := make(chan bool)
	go func() {
		defer close(done)
		sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out,
			ScriptName: w.script, ScriptArgs: w.args})
		j, err := start(sess, &warn)
		if err != nil {
			failed = err
			return
		}
		tr := &tracer{}
		j.State().Trace = tr
		j.SetExit(func(int) { runtime.Goexit() })
		a.id = j.ID()
		defer func() { a.trace = tr.steps }()
		err = sess.RunFile(w.script)
		status := sess.LastStatus()
		if xe, ok := errors.AsType[shellexec.ExitErr](err); ok {
			status = xe.Code
		} else if err != nil && !errors.Is(err, shellexec.ErrInterrupted) { // see resumeCommand
			status = 2
			a.err = runner.UserMessage(err)
		}
		j.ScriptOver() // these three are what cmd/grsh does
		sess.SettleJobs()
		end := j.Finish(status, err)
		warn.WriteString(end.Note)
		a.status, a.ended = end.Status, true
	}()
	<-done
	if failed != nil {
		w.t.Fatalf("not started: %s", shellexec.UserText(failed))
	}
	a.out, a.warn = w.plain(out.String()), warn.String()
	for i := range a.trace {
		a.trace[i] = w.plain(a.trace[i])
	}
	return a
}

// plain is s without what differs from one world to another.
func (w *world) plain(s string) string {
	s = jobStates.ReplaceAllString(strings.ReplaceAll(s, w.dir, "DIR"), "$1 STATE ")
	return durations.ReplaceAllString(s, "TIME")
}

var (
	durations = regexp.MustCompile(`\b[0-9.]+(ns|µs|ms|s)\b`)
	jobStates = regexp.MustCompile(`(?m)^(\[\d+\]) +(Running|Done) +`) // from `jobs`
)

// first runs the script for the first time, and stops it at event k if that is
// not 0. ok is false if it never got there.
func (w *world) first(k int64, how string, noHold bool) (a attempt, ok bool) {
	a = w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
		j, err := sess.StartJournal(w.script, w.args, journal.Options{Warn: warn, NoHold: noHold})
		if err == nil {
			j.State().Recorder = &stopper{j, k, how, &ok}
		}
		return j, err
	})
	return a, ok || k == 0
}

func (w *world) again(id string, abandon bool) attempt {
	return w.resume(id, journal.Options{Abandon: abandon})
}

func (w *world) resume(id string, opt journal.Options) attempt {
	return w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
		r, err := journal.Find(id)
		if err != nil {
			return nil, err
		}
		opt.Warn = warn
		return sess.ResumeJournal(r, opt)
	})
}

func (w *world) recorded(id string) *journal.Run {
	w.t.Helper()
	r, err := journal.ReadRun(filepath.Join(w.home, ".grsh_runs"), id)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// save copies the world, and returns a function that puts it back as it was. The
// directories stay the same ones, since their names are in the journal.
func (w *world) save() (restore func()) {
	saved := []string{w.t.TempDir(), w.t.TempDir()}
	dirs := []string{w.dir, w.home}
	check := func(err error) {
		if err != nil {
			w.t.Fatal(err)
		}
	}
	for i := range dirs {
		check(os.CopyFS(saved[i], os.DirFS(dirs[i])))
	}
	return func() {
		for i := range dirs {
			names, err := os.ReadDir(dirs[i])
			check(err)
			for _, n := range names {
				check(os.RemoveAll(filepath.Join(dirs[i], n.Name())))
			}
			check(os.CopyFS(dirs[i], os.DirFS(saved[i])))
		}
	}
}

// files is everything in the directory, with what is in it.
func (w *world) files() string {
	var b strings.Builder
	err := filepath.WalkDir(w.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(w.dir, path)
		if d.IsDir() {
			fmt.Fprintf(&b, "%s/\n", rel)
			return nil
		}
		text, err := os.ReadFile(path)
		fmt.Fprintf(&b, "%s: %q\n", rel, w.plain(string(text)))
		return err
	})
	if err != nil {
		w.t.Fatal(err)
	}
	return b.String()
}

// same compares two ways to the same end.
func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n--- got ---\n%s\n--- want ---\n%s", what, got, want)
	}
}

// unrepeat returns want if that is got without a block that comes twice in a row,
// and otherwise got.
func unrepeat(got, want string) string {
	n := len(got) - len(want)
	for i := 0; n > 0 && i+2*n <= len(got); i++ {
		if got[i:i+n] == got[i+n:i+2*n] && got[:i]+got[i+n:] == want {
			return want
		}
	}
	return got
}

// crashShards is how many processes the crash test is split over. The working
// directory and the environment belong to a process, and scripts change both, so
// t.Parallel is out. Most of the time goes into fsync, so a few of them do not
// need as many processors.
const crashShards = 8

// TestCrash runs itself in several processes, each with a part of the cases.
func TestCrash(t *testing.T) {
	shard, err := strconv.Atoi(os.Getenv("GRSH_CRASH_SHARD"))
	if err == nil {
		crashShard(t, shard)
		return
	}
	// The shards inherit this, and do all the work. It is read here for go test,
	// which has to know that the results depend on it (interp.walkByDefault).
	_ = os.Getenv("GRSH_INTERP")
	for i := range crashShards {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			// The same -test.run, so that one script can be asked for: with
			// -run 'TestCrash/./jobs' the shards see TestCrash/jobs.
			args := []string{"-test.run=^TestCrash$", "-test.count=1"}
			if f := flag.Lookup("test.run"); f != nil {
				if parts := strings.SplitN(f.Value.String(), "/", 3); len(parts) == 3 {
					args[0] += "/" + parts[2]
				}
			}
			cmd := exec.Command(os.Args[0], args...)
			cmd.Env = append(os.Environ(), "GRSH_CRASH_SHARD="+strconv.Itoa(i))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v\n%s", err, out)
			}
		})
	}
}

func crashShard(t *testing.T, shard int) {
	journal.NoDisk() // no power is cut here, and it is what the test would wait for
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(cwd)
	var scripts []string
	for _, dir := range []string{"scripts", "resume"} {
		found, _ := filepath.Glob(filepath.Join(cwd, "../../testdata", dir, "*.grsh"))
		if len(found) == 0 {
			t.Fatalf("no scripts in testdata/%s", dir)
		}
		scripts = append(scripts, found...)
	}
	n := 0
	mine := func() bool { n++; return n%crashShards == shard }
	for _, script := range scripts {
		t.Run(strings.TrimSuffix(filepath.Base(script), ".grsh"), func(t *testing.T) { crash(t, script, mine) })
	}
}

// crash stops one script at each of its commands. mine picks the cases that are
// this process's.
func crash(t *testing.T, script string, mine func() bool) {
	src, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld(t, script)
	plain, _ := w.first(0, "", false)
	filesA := w.files()
	// A script that turns the trace on takes the place of ours.
	traced := !strings.Contains(string(src), "xtrace(")
	for _, e := range w.recorded(plain.id).Events {
		if !e.Command() || e.Kind == "act" || e.Kind == "job" || !mine() {
			continue
		}
		at := fmt.Sprintf("line %d, %s", e.Loc.Line, e.Text)
		// These get a row when they are over. If kill -9 comes before that, what
		// Go code had printed since the last row is printed once more, and one
		// that changes the shell is run once more, which it is in any case.
		late := e.Kind == "quick" || e.Kind == "shell"
		// check compares a run that was stopped and resumed with the plain one.
		check := func(t *testing.T, w *world, one, two attempt) {
			t.Helper()
			same(t, "error, stopped at "+at, two.err, plain.err)
			got, files := one.out+two.out, w.files()
			if late && (one.how == stopCrash || one.how == stopDone) {
				got, files = unrepeat(got, plain.out), unrepeat(files, filesA)
			}
			if n := len(one.trace) - 1; late && one.how == stopDone && len(two.trace) > 0 && one.trace[n] == two.trace[0] {
				one.trace = one.trace[:n]
			}
			same(t, "output, stopped at "+at, got, plain.out)
			same(t, "files, stopped at "+at, files, filesA)
			if traced {
				same(t, "what ran, stopped at "+at, strings.Join(slices.Concat(one.trace, two.trace), "\n"), strings.Join(plain.trace, "\n"))
			}
			if two.status != plain.status || !two.ended {
				t.Errorf("status %d, ended: %v, want %d", two.status, two.ended, plain.status)
			}
			if t.Failed() {
				t.Logf("the journal said:\n%s---\n%s", one.warn, two.warn)
			}
		}
		// The same for one that was abandoned: its cleanups run, as they would
		// have at once.
		abandoned := func(t *testing.T, w *world, one attempt, v *world, atOnce attempt) {
			t.Helper()
			two := w.again(one.id, true)
			got := one.out + two.out
			if late && one.how == stopCrash {
				got = unrepeat(got, atOnce.out)
			}
			same(t, "abandoned at "+at+": output", got, atOnce.out)
			same(t, "abandoned at "+at+": files", w.files(), v.files())
			if traced {
				same(t, "abandoned at "+at+": what ran", strings.Join(slices.Concat(one.trace, two.trace), "\n"), strings.Join(atOnce.trace, "\n"))
			}
			if r := w.recorded(one.id); r.State != "abandoned" || len(r.Held) > 0 {
				t.Errorf("abandoned at %s: it is %s, with %d cleanups waiting", at, r.State, len(r.Held))
			}
			if t.Failed() {
				t.Logf("the journal said:\n%s---\n%s", one.warn, two.warn)
			}
		}
		stop := func(t *testing.T, how string) (*world, attempt) {
			t.Helper()
			w := newWorld(t, script)
			one, ok := w.first(e.Seq, how, false)
			if !ok {
				t.Fatalf("never got to %s", at)
			}
			one.how = how
			return w, one
		}

		t.Run(fmt.Sprintf("%d %s", e.Seq, stopFail), func(t *testing.T) {
			w, one := stop(t, stopFail)
			r := w.recorded(one.id)
			if r.State == "ok" {
				t.Skipf("the failure of %s went to the script as a value", at)
			}
			if r.Cleaned() {
				// It failed in a cleanup that ran because of an error. See
				// TestResumePoint for the refusal.
				return
			}
			restore := w.save()
			check(t, w, one, w.again(one.id, false))
			restore()
			v := newWorld(t, script)
			atOnce, _ := v.first(e.Seq, stopFail, true)
			abandoned(t, w, one, v, atOnce)
		})

		// Ctrl+C and kill -9 before the command: the reference is the same.
		v := newWorld(t, script)
		atOnce, _ := v.first(e.Seq, stopUnwind, true)
		for _, how := range []string{stopInterrupt, stopCrash} {
			t.Run(fmt.Sprintf("%d %s", e.Seq, how), func(t *testing.T) {
				w, one := stop(t, how)
				restore := w.save()
				opt := journal.Options{}
				if how == stopCrash {
					opt.InDoubt = journal.Rerun
				}
				check(t, w, one, w.resume(one.id, opt))
				if e.Kind == "source" {
					// Its file may have begun, for all the journal knows, so
					// what is deferred at the top of it is run.
					return
				}
				restore()
				abandoned(t, w, one, v, atOnce)
			})
		}

		// A quick command has no row until it is over. If grsh is killed in the
		// microseconds between, it runs a second time, and there is no telling.
		if e.Kind != "quick" {
			t.Run(fmt.Sprintf("%d %s", e.Seq, stopDone), func(t *testing.T) {
				w, one := stop(t, stopDone)
				if e.Kind == "run" && (e.Status != 0 || e.Captured()) {
					// "Done" is for one that went well, and whose output nobody
					// needs. Of this one, all there is to say is that it asks.
					w.refused(one.id, false, "--in-doubt=rerun")
					return
				}
				check(t, w, one, w.resume(one.id, journal.Options{InDoubt: journal.Done}))
			})
		}
		t.Run(fmt.Sprintf("%d %s", e.Seq, stopAfter), func(t *testing.T) {
			w, one := stop(t, stopAfter)
			check(t, w, one, w.again(one.id, false))
		})
	}
}
