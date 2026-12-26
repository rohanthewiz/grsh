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
// So it makes its own cases, and whatever a script does is a test of resuming
// in the middle of that.

// The ways to stop.
const (
	stopFail      = "fail"      // the command fails, and errexit ends the script
	stopInterrupt = "interrupt" // Ctrl+C while it runs
	stopCrash     = "crash"     // kill -9 before it runs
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
	if err != nil || step.Event < s.at || *s.done {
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
	return w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
		r, err := journal.Find(id)
		if err != nil {
			return nil, err
		}
		return sess.ResumeJournal(r, journal.Options{Warn: warn, Abandon: abandon})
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

// crashShards is how many processes the crash test is split over. The working
// directory and the environment belong to a process, and scripts change both, so
// t.Parallel is out. Most of the time goes into fsync, so a few of them do not
// need as many processors.
const crashShards = 6

// TestCrash runs itself in several processes, each with a part of the cases.
func TestCrash(t *testing.T) {
	shard, err := strconv.Atoi(os.Getenv("GRSH_CRASH_SHARD"))
	if err == nil {
		crashShard(t, shard)
		return
	}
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
		if !e.Command() || e.Kind == "act" || e.Kind == "job" {
			continue
		}
		for _, how := range []string{stopFail, stopInterrupt} {
			if !mine() {
				continue
			}
			t.Run(fmt.Sprintf("%d %s", e.Seq, how), func(t *testing.T) {
				at := fmt.Sprintf("line %d, %s", e.Loc.Line, e.Text)
				w := newWorld(t, script)
				one, ok := w.first(e.Seq, how, false)
				if !ok {
					t.Fatalf("never got to %s", at)
				}
				if r := w.recorded(one.id); how == stopFail && r.State == "ok" {
					t.Skipf("the failure of %s went to the script as a value", at)
				}
				if w.recorded(one.id).Cleaned() {
					// It failed in a cleanup that ran because of an error. See
					// TestResumePoint for the refusal.
					return
				}
				two := w.again(one.id, false)
				same(t, "error, stopped at "+at, two.err, plain.err)
				same(t, "output, stopped at "+at, one.out+two.out, plain.out)
				same(t, "files, stopped at "+at, w.files(), filesA)
				if traced {
					same(t, "what ran, stopped at "+at, strings.Join(slices.Concat(one.trace, two.trace), "\n"), strings.Join(plain.trace, "\n"))
				}
				if two.status != plain.status || !two.ended {
					t.Errorf("status %d, ended: %v, want %d", two.status, two.ended, plain.status)
				}
				if t.Failed() {
					t.Logf("the journal said:\n%s---\n%s", one.warn, two.warn)
				}

				if how == stopInterrupt && e.Kind == "source" {
					// Its file may have begun, for all the journal knows, so
					// what is deferred at the top of it is run.
					return
				}
				// And abandoned. The cleanups run, as they would have at once.
				w = newWorld(t, script)
				one, _ = w.first(e.Seq, how, false)
				two = w.again(one.id, true)
				v := newWorld(t, script)
				ref := stopFail
				if how == stopInterrupt {
					ref = stopUnwind
				}
				atOnce, _ := v.first(e.Seq, ref, true)
				same(t, "abandoned at "+at+": output", one.out+two.out, atOnce.out)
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
			})
		}
	}
}
