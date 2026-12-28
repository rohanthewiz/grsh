package journal_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/runner"
)

// slow is the first part of a job. It is still running when the script fails, and
// over at once when that is resumed. up says that it has begun.
const slow = "command sh -c 'touch up; test -e go || exec sleep 3'"

// awaits is a command that waits for a file, and fails if there is none after five
// seconds. A job that is not started by mistake must not hang the test.
func awaits(name string) string {
	return "command sh -c 'n=0; until test -e " + name + " || test $n = 500; do n=$((n+1)); sleep 0.01; done; test -e " + name + "'\n"
}

// cutScript has job in the background of a script that fails while slow is running.
func cutScript(job string) string {
	return "errexit(true)\n" + job + "\n" + awaits("up") + "echo a >> log\nls go > /dev/null\nwait\necho b >> log\n"
}

// TestResumeLost: a resume starts what a job had still to start when the run ended,
// if what was running then is done.
func TestResumeLost(t *testing.T) {
	const (
		all   = "done, so start the rest / start all of it again / quit"
		rerun = journal.Rerun
		done  = journal.Done
	)
	for _, tc := range []struct {
		name, job string
		lost      string // as it is recorded
		fixed     string // the job when the run is resumed, if it is another
		inDoubt   string
		answers   string
		log       string
		asked     string // how the last question ends
	}{
		{name: "done, by flag", job: slow + " && echo job >> log &", lost: "&& echo job >> log &", inDoubt: done, log: "a job b"},
		{name: "done", job: slow + " && echo job >> log &", lost: "&& echo job >> log &", answers: "d", log: "a job b",
			asked: "this background job was still running when the script ended, and the rest of it was not started\n" +
				"    s.grsh:2   no end   " + slow + " && echo job >> log &\n" +
				"  This may be running now:  " + slow + "\n  This was not started:     && echo job >> log &\n" + all},
		{name: "again", job: slow + " && echo job >> log &", lost: "&& echo job >> log &", answers: "s", log: "a job b"},
		{name: "again, by flag", job: "echo x >> log && " + slow + " && echo job >> log &", lost: "&& echo job >> log &", inDoubt: rerun, log: "x a x job b"},
		// What is in front of the lost part is not started again.
		{name: "in the middle", job: "echo x >> log && " + slow + " | cat && echo job >> log &", lost: "&& echo job >> log &", inDoubt: done, log: "x a job b"},
		// If it went well, there is no need for what is behind the ||.
		{name: "or", job: slow + " || echo job >> log &", lost: "|| echo job >> log &", answers: "d", log: "a b",
			asked: "  This was not started:     || echo job >> log &\ndone, take it as finished / start all of it again / quit"},
		{name: "or, and", job: slow + " || echo no >> log && echo job >> log &", lost: "|| echo no >> log && echo job >> log &", answers: "d", log: "a job b", asked: all},
		{name: "nothing lost", job: "echo x >> log && " + slow + " &", inDoubt: done, log: "x a b"},
		// $! was the number of what is done now, so the rest can still be started.
		{name: "number read", job: slow + " && echo job >> log &\necho $! > pid", lost: "&& echo job >> log &", answers: "d", log: "a job b",
			asked: "done, so start the rest / quit"},

		// The job was fixed, which may be what it was resumed for.
		{name: "new rest", job: slow + " && echo jbo >> log &", lost: "&& echo jbo >> log &", fixed: slow + " && echo job >> log && echo more >> log &",
			inDoubt: done, answers: "s", log: "a job more b",
			asked: "  Not started of the old one:  && echo jbo >> log &\nrun from here / start the rest of the new one / quit"},
		{name: "new rest, not due", job: slow + " && echo job >> log &", lost: "&& echo job >> log &", fixed: slow + " || echo job >> log &",
			inDoubt: done, answers: "s", log: "a b"},
		{name: "no rest", job: slow + " && echo job >> log &", lost: "&& echo job >> log &", fixed: slow + " &",
			inDoubt: done, answers: "k", log: "a b", asked: "run from here / keep the old result / quit"},
		{name: "new start", job: slow + " && echo job >> log &", lost: "&& echo job >> log &", fixed: "true && echo job >> log &",
			inDoubt: done, answers: "k", log: "a b", asked: "run from here / keep the old result / quit"},
		{name: "new job, again", job: slow + " && echo jbo >> log &", lost: "&& echo jbo >> log &", fixed: slow + " && echo job >> log &",
			inDoubt: rerun, answers: "s", log: "a job b", asked: "run from here / start the new one / quit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lab(t, cutScript(tc.job))
			one, _ := w.first(0, "", false)
			if got := w.job(one.id).Unstarted(); got != tc.lost {
				t.Fatalf("lost %q, want %q", got, tc.lost)
			}
			has(t, "the note", one.warn, ", with a question first")
			if tc.fixed != "" {
				w.edit(cutScript(tc.fixed))
			}
			w.write("go", "")
			u := &user{t: t, answers: tc.answers}
			two := w.resume(one.id, journal.Options{InDoubt: tc.inDoubt, Ask: u.ask})
			same(t, "log", w.log(), tc.log)
			if two.status != 0 || u.answers != "" {
				t.Errorf("status %d, %q not asked for\n%s", two.status, u.answers, two.warn)
			}
			if tc.asked != "" && (len(u.asked) != 1 || !strings.HasSuffix(u.asked[0], tc.asked)) {
				t.Errorf("asked %q, want one ending %q", u.asked, tc.asked)
			}
			if e := w.job(one.id); e.Ended.IsZero() || e.Unstarted() != "" {
				t.Errorf("the job has no end still, or it has lost %q", e.Unstarted())
			}
		})
	}
}

// job is the first background job of a run.
func (w *world) job(id string) *journal.Event {
	w.t.Helper()
	r := w.recorded(id)
	for i := range r.Events {
		if r.Events[i].Kind == "job" {
			return &r.Events[i]
		}
	}
	w.t.Fatal("there is no job")
	return nil
}

// TestResumeLostTwice: each resume takes the job a part further, and starts no part
// twice.
func TestResumeLostTwice(t *testing.T) {
	step := func(n string) string {
		return "command sh -c 'echo " + n + " >> log; touch up" + n + "; exec sleep 3'"
	}
	job := step("1") + " && " + step("2") + " && " + step("3") + " &"
	until := func(n string) string { return awaits("up" + n) }
	src := "errexit(true)\n" + job + "\n"
	w := lab(t, src+until("1")+"false\n")
	one, _ := w.first(0, "", false)
	same(t, "lost", w.job(one.id).Unstarted(), "&& "+step("2")+" && "+step("3")+" &")

	w.edit(src + until("1") + until("2") + "false\n")
	w.resume(one.id, journal.Options{InDoubt: journal.Done})
	same(t, "log", w.log(), "1 2")
	same(t, "lost", w.job(one.id).Unstarted(), "&& "+step("3")+" &")

	// Now all of it is started. What the record said before must not be there any
	// more, or the third part would be started once more.
	w.edit(src + until("1") + until("2") + until("3") + "false\n")
	w.resume(one.id, journal.Options{InDoubt: journal.Done})
	same(t, "log", w.log(), "1 2 3")
	if e := w.job(one.id); !e.Ended.IsZero() || e.Unstarted() != "" {
		t.Errorf("ended %v, lost %q", e.Ended, e.Unstarted())
	}
	same(t, "begun after", w.job(one.id).Began(), step("1")+" && "+step("2")+" &&")
	w.refused(one.id, false, "  This was done before:     "+step("1")+" && "+step("2")+" &&\n  This may be running now:  "+step("3")+"\n")
	w.edit(src + until("1") + until("2") + until("3"))
	if last := w.resume(one.id, journal.Options{InDoubt: journal.Done}); last.status != 0 {
		t.Errorf("status %d %s", last.status, last.warn)
	}
	same(t, "log", w.log(), "1 2 3")
}

// TestResumeBegan: a job that a resume has started in the middle, and that is cut off
// once more, is started again from there. What was done before that is not in doubt.
func TestResumeBegan(t *testing.T) {
	// A part of the job says that it runs, and goes on running until the script has
	// failed, unless there is a file that lets it end.
	part := func(n string) string {
		return "command sh -c 'echo " + n + " >> log; touch up" + n + "; test -e go" + n + " || exec sleep 3'"
	}
	// before is where the script is changed for the second attempt, so that it waits
	// for the second part then.
	script := func(job, before string) string {
		return "errexit(true)\n" + job + "\n" + awaits("up1") + "echo a >> log\n" + before + "ls go > /dev/null\nwait\necho b >> log\n"
	}
	const (
		again = "start it again, without what was done"
		rerun = journal.Rerun
	)
	one, two := part("1"), part("2")
	rest := one + " && " + two + " && echo job >> log &"
	last := one + " && " + two + " &"
	doubt := "  This was done before:     " + one + " &&\n  This may be running now:  " + two + "\n"
	list := "\n    s.grsh:2   no end   "
	for _, tc := range []struct {
		name, job string
		crash     bool   // kill -9 ends the second attempt
		fixed     string // the job in the third attempt, if it is another
		inDoubt   string
		answers   string
		log       string
		asked     string // how the last question ends
	}{
		{name: "again", job: rest, answers: "s", log: "1 a 2 2 job b",
			asked: "still running when the script ended, and the rest of it was not started" + list + rest + "\n" + doubt +
				"  This was not started:     && echo job >> log &\ndone, so start the rest / " + again + " / quit"},
		{name: "again, by flag", job: rest, inDoubt: rerun, log: "1 a 2 2 job b"},
		{name: "done", job: rest, answers: "d", log: "1 a 2 job b"},
		{name: "the last part", job: last, answers: "s", log: "1 a 2 2 b",
			asked: "still running when the script ended" + list + last + "\n" + doubt + "done, take it as finished / " + again + " / quit"},
		{name: "the last part, done", job: last, answers: "d", log: "1 a 2 b"},
		// Nobody could say what is lost, but where the job began was written before. The
		// first question is about the ls.
		{name: "killed", job: last, crash: true, answers: "rs", log: "1 a 2 2 b", asked: doubt + "done, take it as finished / " + again + " / quit"},

		// The job was fixed in the part that is started again, or behind it.
		{name: "new rest", job: rest, fixed: one + " && " + two + " && echo more >> log &", inDoubt: rerun, answers: "s", log: "1 a 2 2 more b",
			asked: "\n  Done before of the old one:  " + one + " &&\nrun from here / start the rest of the new one / quit"},
		// And here in what was done, so that is not known to be done.
		{name: "new start", job: rest, fixed: "echo x >> log && " + two + " && echo job >> log &", inDoubt: rerun, answers: "s", log: "1 a 2 x 2 job b",
			asked: "run from here / start the new one / quit"},
		// The second part is not what follows if the first one went well.
		{name: "new operator", job: rest, fixed: one + " || " + two + " && echo job >> log &", inDoubt: rerun, answers: "s", log: "1 a 2 1 job b",
			asked: "run from here / start the new one / quit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lab(t, script(tc.job, ""))
			first, _ := w.first(0, "", false)
			if got := w.job(first.id).Began(); got != "" {
				t.Errorf("the first attempt began after %q", got)
			}
			w.edit(script(tc.job, awaits("up2")))
			events := w.recorded(first.id).Events
			crashed := false
			w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
				r, err := journal.Find(first.id)
				if err != nil {
					return nil, err
				}
				j, err := sess.ResumeJournal(r, journal.Options{Warn: warn, InDoubt: journal.Done})
				if err == nil && tc.crash {
					// The ls that failed is behind the new line now.
					j.State().Recorder = &stopper{j, events[len(events)-1].Seq + 1, stopCrash, &crashed}
				}
				return j, err
			})
			if crashed != tc.crash {
				t.Fatalf("crashed: %v", crashed)
			}
			same(t, "log", w.log(), "1 a 2")
			same(t, "begun after", w.job(first.id).Began(), one+" &&")

			if tc.fixed != "" {
				w.edit(script(tc.fixed, awaits("up2")))
			}
			for _, name := range []string{"go", "go1", "go2"} {
				w.write(name, "")
			}
			u := &user{t: t, answers: tc.answers}
			opt := journal.Options{InDoubt: tc.inDoubt, Ask: u.ask}
			three := w.resume(first.id, opt)
			same(t, "log", w.log(), tc.log)
			if three.status != 0 || u.answers != "" {
				t.Errorf("status %d, %q not asked for\n%s", three.status, u.answers, three.warn)
			}
			if n := len(tc.answers); len(u.asked) != n || n > 0 && !strings.HasSuffix(u.asked[n-1], tc.asked) {
				t.Errorf("asked %q, want %d, the last one ending %q", u.asked, n, tc.asked)
			}
		})
	}

	// It stays so for as many times as it is cut off there.
	t.Run("twice", func(t *testing.T) {
		w := lab(t, script(rest, ""))
		first, _ := w.first(0, "", false)
		w.edit(script(rest, awaits("up2")))
		w.resume(first.id, journal.Options{InDoubt: journal.Done})
		if err := os.Remove(filepath.Join(w.dir, "up2")); err != nil {
			t.Fatal(err)
		}
		// Back to where it waits, which is after the job.
		w.resume(first.id, journal.Options{InDoubt: rerun, From: "4"})
		same(t, "log", w.log(), "1 a 2 a 2")
		same(t, "begun after", w.job(first.id).Began(), one+" &&")
		same(t, "lost", w.job(first.id).Unstarted(), "&& echo job >> log &")
		w.write("go", "")
		w.write("go2", "")
		w.resume(first.id, journal.Options{InDoubt: rerun})
		same(t, "log", w.log(), "1 a 2 a 2 2 job b")
	})

	// One that was edited in what was done begins at its beginning, and that has to
	// take the place of what the record said before.
	t.Run("new start, cut off", func(t *testing.T) {
		w := lab(t, script(rest, ""))
		first, _ := w.first(0, "", false)
		w.edit(script(rest, awaits("up2")))
		w.resume(first.id, journal.Options{InDoubt: journal.Done})
		w.edit(script("echo x >> log && "+rest, awaits("up2")))
		u := &user{t: t, answers: "s"}
		w.resume(first.id, journal.Options{InDoubt: rerun, Ask: u.ask})
		same(t, "begun after", w.job(first.id).Began(), "")
	})

	// A resume from the job itself, or from before it, does all of it again. Another
	// job has its number then, and must not be taken for one that began in the middle.
	t.Run("from the job", func(t *testing.T) {
		w := lab(t, script(rest, ""))
		first, _ := w.first(0, "", false)
		w.edit(script(rest, awaits("up2")))
		w.resume(first.id, journal.Options{InDoubt: journal.Done})
		if err := os.Remove(filepath.Join(w.dir, "up1")); err != nil {
			t.Fatal(err)
		}
		w.resume(first.id, journal.Options{From: "2"})
		same(t, "log", w.log(), "1 a 2 1 a")
		same(t, "begun after", w.job(first.id).Began(), "")
		same(t, "lost", w.job(first.id).Unstarted(), "&& "+two+" && echo job >> log &")
	})
}

// TestResumeLostAtTheEnd: the job is on the last line, so nothing comes after the
// replay that would start it. The script got to its end, which takes a --from.
func TestResumeLostAtTheEnd(t *testing.T) {
	w := lab(t, "echo a >> log\n"+slow+" && "+strings.ReplaceAll(slow, "go", "go2")+" && echo job >> log &\n")
	one, _ := w.first(0, "", false)
	w.write("go", "")
	opt := journal.Options{From: "end", InDoubt: journal.Done}
	w.resume(one.id, opt)
	same(t, "log", w.log(), "a")
	// What the second part lost has to be recorded too.
	same(t, "lost", w.job(one.id).Unstarted(), "&& echo job >> log &")
	w.resume(one.id, opt)
	same(t, "log", w.log(), "a job")
}

// TestResumeStuck: a job that waits for a fifo has not started what comes next, and
// there is nothing to ask about it.
func TestResumeStuck(t *testing.T) {
	for _, tc := range []struct{ name, job, log string }{
		{"first", "command cat < fifo >> log && echo job >> log &", "a x job b"},
		{"after another", "echo y >> log && command cat < fifo >> log && echo job >> log &", "y a x job b"},
		// It was its turn because of the failure, which is not to be asked for again.
		{"after a failure", "false || command cat < fifo >> log &", "a x b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lab(t, "errexit(true)\n"+tc.job+"\nsleep 0.1\necho a >> log\nls go > /dev/null\nwait\necho b >> log\n")
			fifo := filepath.Join(w.dir, "fifo")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			one, _ := w.first(0, "", false)
			has(t, "the note", one.warn, "continue from line 5\n") // without a question
			// The job of the first run is in this process, and is still opening the
			// fifo. Go does that again after a signal, by name, and would find the
			// file that is about to be there. So it gets its other end, with
			// nothing in it. The pause is for it to notice before that is gone.
			end, err := os.OpenFile(fifo, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(50 * time.Millisecond)
			end.Close()
			if err := os.Remove(fifo); err != nil {
				t.Fatal(err)
			}
			w.write("fifo", "x\n")
			w.write("go", "")
			// The flag is for what is in doubt, and this is not.
			for _, opt := range []journal.Options{{InDoubt: journal.Done}, {InDoubt: journal.Rerun}, {}} {
				restore := w.save()
				two := w.resume(one.id, opt)
				same(t, "log", w.log(), tc.log)
				if two.status != 0 {
					t.Errorf("status %d %s", two.status, two.warn)
				}
				restore()
			}
		})
	}
}

// TestLostAndOver: a job can come to its end after it was said what is lost of it, if
// that is passed over. Then it has an end, and there is nothing to ask or to start.
func TestLostAndOver(t *testing.T) {
	w := lab(t, "command sleep 0.2 || echo job >> log &\n")
	t.Setenv("HOME", w.home)
	t.Chdir(w.dir)
	var out, warn bytes.Buffer
	sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out, ScriptName: w.script})
	j, err := sess.StartJournal(w.script, nil, journal.Options{Warn: &warn})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.RunFile(w.script); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // it is started by then, and Halt does not wait
	lost := j.State().Jobs.Halt()
	if len(lost) != 1 {
		t.Fatalf("lost %v", lost)
	}
	j.JobLost(lost[0])
	same(t, "lost", w.job(j.ID()).Unstarted(), "|| echo job >> log &")
	j.WaitJobs()
	j.Finish(0, nil)
	if e := w.job(j.ID()); e.Ended.IsZero() || e.Unstarted() != "" {
		t.Errorf("ended %v, lost %q", e.Ended, e.Unstarted())
	}
}

// TestAbandonLost: abandoning a run starts no job, and what is lost stays in the
// record if that is itself interrupted.
func TestAbandonLost(t *testing.T) {
	w := lab(t, strings.Replace(cutScript(slow+" && echo job >> log &"), "echo a >> log\n", "echo a >> log\ndefer func() { echo c1 >> log; echo c2 >> log }()\n", 1))
	one, _ := w.first(0, "", false)
	events := w.recorded(one.id).Events
	ok := false
	w.run(func(sess *runner.Session, warn *bytes.Buffer) (*journal.Journal, error) {
		r, err := journal.Find(one.id)
		if err != nil {
			return nil, err
		}
		j, err := sess.ResumeJournal(r, journal.Options{Warn: warn, Abandon: true})
		if err == nil {
			j.State().Recorder = &stopper{j, events[len(events)-1].Seq + 2, stopCrash, &ok}
		}
		return j, err
	})
	if !ok {
		t.Fatal("it was not interrupted")
	}
	same(t, "log", w.log(), "a c1")
	same(t, "lost", w.job(one.id).Unstarted(), "&& echo job >> log &")
	w.again(one.id, true)
	same(t, "log", w.log(), "a c1 c2")
}
