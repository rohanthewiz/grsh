package journal_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// The rules of resuming that the crash test cannot get at, because they are about
// what happened between the two runs: the script was edited, a directory made.

// lab is a world whose script can be changed.
func lab(t *testing.T, src string) *world {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(cwd) })
	w := newWorld(t, filepath.Join(t.TempDir(), "s.grsh"))
	w.edit(src)
	return w
}

// edit writes the script. A command has to have a line to itself, and to save
// space here, a `defer func() { a; b }()` is written out over several.
func (w *world) edit(src string) {
	w.t.Helper()
	src = oneLine.ReplaceAllStringFunc(src, func(s string) string {
		m := oneLine.FindStringSubmatch(s)
		return m[1] + "defer func() {\n" + strings.ReplaceAll(m[2], "; ", "\n") + "\n}()"
	})
	if err := os.WriteFile(w.script, []byte(src), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

var oneLine = regexp.MustCompile(`(?m)^( *)defer func\(\) \{ (.*) \}\(\)$`)

// write makes a file in the script's directory.
func (w *world) write(name, text string) {
	w.t.Helper()
	if err := os.WriteFile(filepath.Join(w.dir, name), []byte(text), 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) log() string {
	b, _ := os.ReadFile(filepath.Join(w.dir, "log"))
	return strings.Join(strings.Fields(string(b)), " ")
}

// refused checks that the run cannot be resumed or abandoned, for that reason.
func (w *world) refused(id string, abandon bool, want string) {
	w.t.Helper()
	w.t.Setenv("HOME", w.home)
	r := w.recorded(id)
	st := shellexec.NewState()
	_, err := journal.Resume(st, r, journal.Options{Warn: &bytes.Buffer{}, Abandon: abandon})
	if err == nil {
		w.t.Fatalf("not refused, want %q", want)
	}
	if got := shellexec.UserText(err); !strings.Contains(got, want) {
		w.t.Errorf("refused with %q, want %q", got, want)
	}
}

func has(t *testing.T, what, s, want string) {
	t.Helper()
	if !strings.Contains(s, want) {
		t.Errorf("%s lacks %q:\n%s", what, want, s)
	}
}

// TestResumeEdited: a script may be edited after the point where it failed, and
// further up in ways that make no difference.
func TestResumeEdited(t *testing.T) {
	w := lab(t, `errexit(true)
echo one >> log
println("said")
for i := range 3 {
    echo "in {i}" >> log
}
tpyo two >> log
`)
	one, _ := w.first(0, "", false)
	has(t, "the note", one.warn, "s.grsh:7: tpyo two >> log failed (status 127)")
	has(t, "the note", one.warn, "4 commands done.\n  grsh resume "+w.script+"    continue from line 7\n")
	w.edit(`errexit(true)
// Two lines more, and
// no command among them.
echo one >> log
println("said")
for i := range 3 {
    echo "in {i}" >> log
}
println("new")
echo two >> log
println("end")
`)
	two := w.again(one.id, false)
	same(t, "output", two.out, "new\nend\n") // but not "said"
	same(t, "log", w.log(), "one in 0 in 1 in 2 two")
	has(t, "the journal", two.warn, "grsh: 4 commands already done, continuing at line 9")
	if r := w.recorded(one.id); r.State != "ok" || r.Attempt != 2 || len(r.Events) != 5 {
		t.Errorf("the run is %s, attempt %d, %d events", r.State, r.Attempt, len(r.Events))
	}
}

// TestResumeRefusesChange: what has run must be what the script says now. If it
// is not, nothing runs, no deferred call either, and the run is as it was.
func TestResumeRefusesChange(t *testing.T) {
	const src = `errexit(true)
defer func() { echo clean >> log }()
mkdir a
cd a
echo one >> ../log
false
echo two >> ../log
`
	w := lab(t, src)
	one, _ := w.first(0, "", false)
	refuse := func(edited, want string) {
		t.Helper()
		w.edit(edited)
		two := w.again(one.id, false)
		has(t, "the refusal", two.warn, want)
		has(t, "the refusal", two.warn, "Nothing was run, and the run is as it was.")
		same(t, "log", w.log(), "one")
		if r := w.recorded(one.id); r.State != "failed" || r.Attempt != 1 || len(r.Held) != 1 {
			t.Errorf("the run is %s, attempt %d, %d held", r.State, r.Attempt, len(r.Held))
		}
	}
	refuse(strings.Replace(src, "echo one", "echo 1", 1), "s.grsh:7 has changed since it ran\n  then   echo one >> ../log\n  now    echo 1 >> ../log")
	refuse(strings.Replace(src, "cd a\n", "", 1), "s.grsh:6 has changed since it ran\n  then   cd a")
	refuse(strings.Replace(src, "echo one", "x := $(echo one", 1)+")\n", "")
	refuse("errexit(true)\nmkdir a\n", "the script ended before it got to where the run is")
	// `cd a` was fine then, and the rest of the script counts on it.
	if err := os.Rename(filepath.Join(w.dir, "a"), filepath.Join(w.dir, "b")); err != nil {
		t.Fatal(err)
	}
	refuse(src, "does not do again what it did\n  cd a\n  had status 0, and has status 1 now")
	os.Rename(filepath.Join(w.dir, "b"), filepath.Join(w.dir, "a"))
	w.edit(strings.Replace(src, "false", "true", 1))
	w.again(one.id, false)
	same(t, "log", w.log(), "one two") // and clean, in a/log
}

// TestResumeFailedCd: a `cd` that failed is not tried again. The directory is
// there now, and the script did what comes next in the one it stayed in.
func TestResumeFailedCd(t *testing.T) {
	w := lab(t, "cd sub 2> /dev/null\necho here >> log\nmkdir sub\nerrexit(true)\nls new > /dev/null\necho there >> log\n")
	one, _ := w.first(0, "", false)
	w.write("new", "")
	two := w.again(one.id, false)
	same(t, "log", w.log(), "here there")
	if two.status != 0 {
		t.Errorf("status %d: %s", two.status, two.warn)
	}
}

// TestResumePoint: how a run ended decides where it goes on, or why it does not.
func TestResumePoint(t *testing.T) {
	for _, tc := range []struct{ name, src, note, refusal string }{
		{"errexit", "errexit(true)\necho a > /dev/null\nfalse\n", "continue from line 3", ""},
		{"first command", "errexit(true)\nfalse\n", "0 commands done", ""},
		{"error of a command", "echo a > /dev/null\n_, err := $(false)\nprintln(\"oh\")\nif err != nil { panic(err) }\n", "continue from line 2", ""},
		{"wrapped", "echo a > /dev/null\n_, err := $(false)\nif err != nil { panic(fmt.Errorf(\"no: %w\", err)) }\n", "continue from line 2", ""},
		{"joined", "echo a > /dev/null\n_, err := $(false)\nif err != nil { panic(errors.Join(errors.New(\"x\"), err)) }\n", "continue from line 2", ""},
		{"error of sh", "echo a > /dev/null\nerr := sh(\"false\")\nif err != nil { panic(err) }\n", "continue from line 2", ""},
		{"another error", "echo a > /dev/null\npanic(\"no\")\n", "continue after line 1", ""},
		{"no command at all", "defer fmt.Println(1)\npanic(\"no\")\n", "start again", ""},
		{"commands since", "_, err := $(false)\ntouch x\nif err != nil { panic(err) }\n", "", "the error came from s.grsh:1, and other commands have run since"},
		{"recovered, and failed again", "func f() {\n defer func() { if r := recover();r != nil { panic(r) } }()\n panic(1)\n}\ndefer fmt.Println(1)\nf()\n", "1 cleanup is waiting", ""},
		{"might have recovered", "func f() {\n defer func() { if status() == 99 { recover() } }()\n panic(1)\n}\ndefer fmt.Println(1)\nf()\n", "", "its cleanups have run"},
		{"exit", "defer fmt.Println(1)\nexit 3\n", "the script ended with status 3", "by `exit 3`"},
		{"last command", "defer fmt.Println(1)\nfalse\n", "", "got to its end"},
		{"job", "errexit(true)\ndefer fmt.Println(1)\nsleep 5 &\nfalse\n", "It cannot be resumed: a background job was still running when it ended: sleep 5 &", "still running"},
		{"success", "true\n", "", "it got to its end"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lab(t, tc.src)
			one, _ := w.first(0, "", false)
			has(t, "the note", one.warn, tc.note)
			if tc.refusal != "" {
				w.refused(one.id, false, tc.refusal)
				if strings.Contains(one.warn, "grsh resume") {
					t.Errorf("the note offers to resume:\n%s", one.warn)
				}
			}
		})
	}
	t.Run("quiet exit", func(t *testing.T) {
		w := lab(t, "true\nexit 3\n")
		if one, _ := w.first(0, "", false); one.warn != "" {
			t.Errorf("there is nothing to say, and it said %q", one.warn)
		}
	})
	t.Run("no hold", func(t *testing.T) {
		w := lab(t, "errexit(true)\ndefer func() { echo clean >> log }()\nfalse\n")
		one, _ := w.first(0, "", true)
		same(t, "note", one.warn, "")
		same(t, "log", w.log(), "clean")
		w.refused(one.id, false, "--no-hold")
		w.refused(one.id, true, "its cleanups have run")
	})
	t.Run("crash", func(t *testing.T) {
		w := lab(t, "errexit(true)\ndefer func() { echo clean >> log }()\necho a >> log\ntouch b\necho c >> log\n")
		one, _ := w.first(2, stopCrash, false)
		w.refused(one.id, false, "it crashed")
		two := w.again(one.id, true)
		same(t, "log", w.log(), "a clean")
		if two.status != 0 {
			t.Errorf("status %d", two.status)
		}
	})
	t.Run("recording stopped", func(t *testing.T) {
		w := lab(t, "errexit(true)\ndefer fmt.Println(1)\ntrue\nfalse\n")
		one := w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
			j, err := sess.StartJournal(w.script, nil, journal.Options{Warn: warn})
			j.Break()
			return j, err
		})
		if strings.Contains(one.warn, "grsh resume") {
			t.Errorf("it offers to resume:\n%s", one.warn)
		}
		w.refused(one.id, false, "recording stopped")
	})
}

// TestResumeTwice: the second resume starts where the first one failed, and the
// time that has passed is not waited for again.
func TestResumeTwice(t *testing.T) {
	w := lab(t, `errexit(true)
start := time.Now()
defer func() { echo clean >> log }()
echo a >> log
time.Sleep(300 * time.Millisecond)
logger.Info("one")
ls first > /dev/null
echo b >> log
println("two")
ls second > /dev/null
echo c >> log
writeFile("start", start.String())
`)
	one, _ := w.first(0, "", false)
	w.write("first", "")
	begin := time.Now()
	two := w.again(one.id, false)
	if d := time.Since(begin); d > 250*time.Millisecond {
		t.Errorf("the resume took %v: it slept again", d)
	}
	same(t, "output", strings.ReplaceAll(two.out, "ls: second: No such file or directory\n", ""), "two\n")
	has(t, "the note", two.warn, "3 commands done. 1 cleanup is waiting and has NOT run")
	w.write("second", "")
	three := w.again(one.id, false)
	same(t, "output", three.out, "")
	same(t, "log", w.log(), "a b c clean")
	// The time is the first run's.
	b, _ := os.ReadFile(filepath.Join(w.dir, "start"))
	at, err := time.Parse("2006-01-02 15:04:05.999999999 -0700 MST", string(b))
	if err != nil || at.After(begin.Add(-250*time.Millisecond)) {
		t.Errorf("start is %s, which is not before %s (%v)", b, begin, err)
	}
	w.refused(one.id, false, "it got to its end")
	w.refused(one.id, true, "it got to its end")
}

// TestAbandon: only the deferred calls run, those of the script as it was.
func TestAbandon(t *testing.T) {
	const src = `errexit(true)
source lib.grsh
println("said")
func f(name string) {
    defer func() { println("bye", name); echo "f {name}" >> log }()
    ls {name} 2> /dev/null
}
f("nothere")
echo never >> log
`
	w := lab(t, src)
	w.write("lib.grsh", "echo in lib >> log\nfunc tidy() {\n    echo lib >> log\n}\n")
	w.edit(strings.Replace(src, "println(\"said\")", "defer tidy()\nprintln(\"said\")", 1))
	one, _ := w.first(0, "", false)
	same(t, "log", w.log(), "in lib")
	has(t, "the note", one.warn, "2 cleanups are waiting and have NOT run")
	has(t, "the note", one.warn, "run the cleanups and close the run")
	w.edit("this is no script(\n")
	w.write("lib.grsh", "func tidy() {\n    rm -rf nothing\n}\n")
	w.write("nothere", "") // the command that failed is not tried again
	two := w.again(one.id, true)
	same(t, "log", w.log(), "in lib f nothere lib")
	same(t, "output", two.out, "bye nothere\n")
	has(t, "the journal", two.warn, "grsh: 2 cleanups to run:\n")
	if r := w.recorded(one.id); r.State != "abandoned" || len(r.Held) != 0 || two.status != 0 {
		t.Errorf("the run is %s with %d held, status %d", r.State, len(r.Held), two.status)
	}
	w.refused(one.id, true, "it was abandoned")
	w.refused(one.id, false, "it was abandoned")
}

// TestAbandonFailing: a cleanup that fails makes `grsh abandon` fail, and does not
// keep the others from running.
func TestAbandonFailing(t *testing.T) {
	for _, bad := range []string{"defer func() { ls missing 2> /dev/null; echo more >> log }()", `defer os.Remove("missing")`} {
		w := lab(t, "defer func() { echo clean >> log }()\n"+bad+"\nerrexit(true)\nfalse\n")
		one, _ := w.first(0, "", false)
		two := w.again(one.id, true)
		has(t, "log", w.log(), "clean")
		if two.status != 1 || strings.Contains(w.log(), "more") {
			t.Errorf("%s: status %d, log %s", bad, two.status, w.log())
		}
	}
}

// TestAbandonInterrupted: Ctrl+C came in the middle of the Go code. Abandoning
// goes on until something new, so that a `defer` after the last command counts.
func TestAbandonInterrupted(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"defer after the last command", `echo a >> log
defer func() { echo clean >> log }()
println(1)
for { println(2) }
`, "a clean"},
		// The function returns with the interrupt pending, and its cleanup has
		// to run nevertheless.
		{"returning", `func f() {
    defer func() { echo f >> log }()
    echo a >> log
    println(1)
    println(2)
}
defer func() { echo clean >> log }()
f()
echo b >> log
`, "a f clean"},
		{"before a change", `defer func() { echo clean >> log }()
echo a >> log
println(1)
println(2)
writeFile("log", "gone")
`, "a clean"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lab(t, tc.src)
			one := w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
				j, err := sess.StartJournal(w.script, nil, journal.Options{Warn: warn})
				if err == nil {
					j.State().Recorder = &printStopper{j, 1}
				}
				return j, err
			})
			if r := w.recorded(one.id); r.State != "interrupted" {
				t.Fatalf("the run is %s", r.State)
			}
			two := w.again(one.id, true)
			same(t, "log", w.log(), tc.want)
			same(t, "output", one.out+two.out, "1\n")
		})
	}
}

// printStopper is Ctrl+C after so many prints: at the next one, which is not
// printed.
type printStopper struct {
	*journal.Journal
	left int
}

func (s *printStopper) Print() bool {
	if s.left == 0 {
		s.Interrupted(syscall.SIGINT)
		runtime.Goexit()
	}
	s.left--
	return s.Journal.Print()
}

// TestAbandonTwice: Ctrl+C in one of the cleanups. The ones that are done are not
// done again, and the one that was cut off is.
func TestAbandonTwice(t *testing.T) {
	w := lab(t, `defer func() { echo last >> log }()
defer func() { echo mid >> log; touch mid; echo mid2 >> log }()
defer func() { echo first >> log }()
sleep 0.01
echo never >> log
`)
	one, _ := w.first(1, stopInterrupt, false)
	r := w.recorded(one.id)
	var done bool
	w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
		j, err := sess.ResumeJournal(r, journal.Options{Warn: warn, Abandon: true})
		if err == nil {
			j.State().Recorder = &stopper{j, 4, stopInterrupt, &done} // touch mid
		}
		return j, err
	})
	same(t, "log", w.log(), "first mid")
	r = w.recorded(one.id)
	if r.State != "interrupted" || len(r.Held) != 2 || !done {
		t.Fatalf("the run is %s with %d held, stopped: %v", r.State, len(r.Held), done)
	}
	w.refused(one.id, false, "some of its cleanups have run")
	three := w.again(one.id, true)
	same(t, "log", w.log(), "first mid mid2 last")
	if r := w.recorded(one.id); r.State != "abandoned" || three.status != 0 {
		t.Errorf("the run is %s, status %d: %s", r.State, three.status, three.warn)
	}
}

// TestHeldStays: a run with cleanups waiting outlives newer ones, and says what
// it takes with it when it is removed by hand.
func TestHeldStays(t *testing.T) {
	w := lab(t, "errexit(true)\ndefer func() { echo clean >> log }()\nfalse\n")
	one, _ := w.first(0, "", false)
	root := filepath.Join(w.home, ".grsh_runs")
	journal.Prune(root, 0)
	w.recorded(one.id)
	t.Setenv("HOME", w.home)
	var out, errOut bytes.Buffer
	journal.RunsCommand(nil, &out, &errOut)
	has(t, "the list", out.String(), "failed (1), 1 cleanup waiting")
	out.Reset()
	journal.RunsCommand([]string{"show"}, &out, &errOut)
	has(t, "the run", out.String(), "s.grsh:2   echo clean >> log")
	has(t, "the run", out.String(), "would continue from line 5")
	journal.RunsCommand([]string{"rm", one.id}, &out, &errOut)
	has(t, "the warning", errOut.String(), one.id+" is gone, and 1 cleanup of it will never run")
}
