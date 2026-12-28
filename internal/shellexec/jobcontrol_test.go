package shellexec

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellparse"
)

// startStoppedJob launches sleep in its own pgroup, stops it, and adopts
// it — the same state a ^Z suspension produces, minus the tty.
func startStoppedJob(t *testing.T, st *State, dur string) (*Job, int) {
	t.Helper()
	c := exec.Command("sleep", dur)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	pid := c.Process.Pid
	if err := syscall.Kill(-pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	j := st.Jobs.AdoptStopped("sleep "+dur, pid, []int{pid}, map[int]int{pid: 0}, []int{0}, false)
	return j, pid
}

func waitDone(t *testing.T, j *Job, within time.Duration) {
	t.Helper()
	select {
	case <-j.Done:
	case <-time.After(within):
		t.Fatal("job did not finish in time")
	}
}

func TestBgResumesStoppedJob(t *testing.T) {
	st := NewState()
	j, _ := startStoppedJob(t, st, "0.2")

	var out bytes.Buffer
	code, err := runBuiltin(st, "bg", nil, Stdio{Out: &out, Err: &out})
	if err != nil || code != 0 {
		t.Fatalf("bg: code=%d err=%v out=%q", code, err, out.String())
	}
	if !strings.Contains(out.String(), "[1]") {
		t.Errorf("bg output %q, want job announcement", out.String())
	}
	waitDone(t, j, 5*time.Second)
	if status := st.Jobs.Wait(j); status != 0 {
		t.Errorf("resumed job status = %d, want 0", status)
	}
}

func TestFgResumesStoppedJobWithoutTTY(t *testing.T) {
	st := NewState()
	startStoppedJob(t, st, "0.2")

	var out bytes.Buffer
	code, err := runBuiltin(st, "fg", nil, Stdio{In: strings.NewReader(""), Out: &out, Err: &out})
	if err != nil || code != 0 {
		t.Fatalf("fg: code=%d err=%v out=%q", code, err, out.String())
	}
	if !strings.Contains(out.String(), "sleep 0.2") {
		t.Errorf("fg output %q, want cmdline echoed", out.String())
	}
	if len(st.Jobs.All()) != 0 {
		t.Error("fg did not reap the finished job")
	}
}

func TestJobsListsStopped(t *testing.T) {
	st := NewState()
	j, _ := startStoppedJob(t, st, "5")

	out, _ := runLine(t, st, `jobs`)
	if !strings.Contains(out, "Stopped") || !strings.Contains(out, "sleep 5") {
		t.Errorf("jobs = %q, want Stopped listing", out)
	}
	// A stopped job survives the listing (only Done jobs reap).
	if len(st.Jobs.All()) != 1 {
		t.Error("stopped job was reaped by jobs listing")
	}
	st.Jobs.ResumeBackground(j) // avoid leaking a stopped sleep past cleanup
}

func TestKillStoppedJobIsCollected(t *testing.T) {
	st := NewState()
	j, _ := startStoppedJob(t, st, "5")

	out, status := runLine(t, st, `kill %1`)
	if status != 0 {
		t.Fatalf("kill: status=%d out=%q", status, out)
	}
	waitDone(t, j, 5*time.Second)
	if s := st.Jobs.Wait(j); s != 128+int(syscall.SIGTERM) {
		t.Errorf("killed job status = %d, want %d", s, 128+int(syscall.SIGTERM))
	}
	notes := st.Jobs.Notifications()
	if len(notes) != 1 || !strings.Contains(notes[0], "Exit") {
		t.Errorf("notes = %q, want an Exit notification", notes)
	}
}

func TestWaitSkipsStoppedJob(t *testing.T) {
	st := NewState()
	j, _ := startStoppedJob(t, st, "5")

	done := make(chan struct{})
	var out string
	go func() {
		out, _ = runLine(t, st, `wait`)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("wait blocked on a stopped job (deadlock guard failed)")
	}
	if !strings.Contains(out, "stopped") {
		t.Errorf("wait output %q, want stopped-job warning", out)
	}
	st.Jobs.ResumeBackground(j)
}

func TestBgOnRunningJobRefused(t *testing.T) {
	st := NewState()
	t.Chdir(t.TempDir())
	runLine(t, st, `sleep 0.3 &`)
	out, status := runLine(t, st, `bg %1`)
	if status != 1 || !strings.Contains(out, "already in background") {
		t.Errorf("bg on running &-job: status=%d out=%q", status, out)
	}
	runLine(t, st, `wait`)
}

func texts(lost []Lost) (s []string) {
	for _, l := range lost {
		s = append(s, l.String())
	}
	return s
}

// TestLost: what is lost of a chain, for each place that it can be cut at.
func TestLost(t *testing.T) {
	const src = "a || b > 'x y' && c | d || e &"
	list, err := shellparse.Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	job := &Step{Ops: list.Items[0].Ops, Background: true}
	for _, pl := range list.Items[0].Pipes {
		var stages []Stage
		for _, cmd := range pl.Cmds {
			st := NewState()
			argv, _ := ExpandWords(st, cmd.Words, nil)
			redirs, _ := resolveRedirs(st, cmd.Redirs, nil)
			stages = append(stages, Stage{Argv: argv, redirs: redirs})
		}
		job.Pipes = append(job.Pipes, stages)
	}
	for _, tc := range []struct {
		at           int
		running      bool
		before, rest string
		due          int
		front        string // Step.Front of the same place
	}{
		{0, false, "", src, 0, ""},
		{1, true, "a", "|| b > 'x y' && c | d || e &", 2, "a ||"}, // a went well, so b is passed over
		{1, false, "a", "b > 'x y' && c | d || e &", 1, "a ||"},   // a has failed, and it was b's turn
		{2, true, "a || b > 'x y'", "&& c | d || e &", 2, "a || b > 'x y' &&"},
		{3, true, "a || b > 'x y' && c | d", "|| e &", -1, "a || b > 'x y' && c | d ||"},
		{3, false, "a || b > 'x y' && c | d", "e &", 3, "a || b > 'x y' && c | d ||"},
	} {
		if got := job.Front(tc.at); got != tc.front {
			t.Errorf("in front of %d: %q, want %q", tc.at, got, tc.front)
		}
		l := Lost{Job: job, At: tc.at, Running: tc.running}
		if l.Before() != tc.before || l.Rest() != tc.rest || l.Due() != tc.due {
			t.Errorf("at %d, running %v: %q, %q, %d", tc.at, tc.running, l.Before(), l.Rest(), l.Due())
		}
	}
}

// TestHalt: a signal leaves no time, so only what is certain is reported, and that at
// once. Nothing is started after it.
func TestHalt(t *testing.T) {
	st := NewState()
	t.Chdir(t.TempDir())
	if err := syscall.Mkfifo("fifo", 0o600); err != nil {
		t.Fatal(err)
	}
	runLine(t, st, "sleep 0.3 && touch y &")
	runLine(t, st, "cat < fifo && touch z &") // it may be opening the file still, or for ever
	runLine(t, st, "sleep 0.3 &")
	for _, j := range st.Jobs.All() {
		if j.ID != 2 {
			<-j.pgidSet
			for away := false; !away; time.Sleep(time.Millisecond) {
				st.Jobs.mu.Lock()
				away = j.isAway
				st.Jobs.mu.Unlock()
			}
		}
	}
	begin := time.Now()
	want := []string{"not started, as sleep 0.3 is still running: && touch y &"}
	if lost := texts(st.Jobs.Halt()); !slices.Equal(lost, want) || time.Since(begin) > settleWait/2 {
		t.Errorf("lost %q after %s, want %q", lost, time.Since(begin), want)
	}
	// Once more: it may come between a Settle and what the caller does about it.
	if lost := texts(st.Jobs.Halt()); !slices.Equal(lost, want) {
		t.Errorf("then lost %q, want %q", lost, want)
	}
	time.Sleep(600 * time.Millisecond)
	if _, err := os.Stat("y"); err == nil {
		t.Error("started after all")
	}
	// Let the goroutine go.
	st.Jobs.Unsettle()
	if err := os.WriteFile("fifo", nil, 0); err != nil {
		t.Fatal(err)
	}
	runLine(t, st, "wait")
}

// TestJobFrom: a job that begins in the middle of its chain begins there, whatever is
// in front of it, and is still all of it by name. The trace has only what runs.
func TestJobFrom(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, tc := range []struct {
		line   string
		from   int
		log    string
		traced string
	}{
		{"echo a >> log && echo b >> log && echo c >> log &", 1, "b c", "begin echo b >> log && echo c >> log &"},
		{"echo a >> log || echo b >> log && echo c >> log &", 1, "b c", "begin echo b >> log && echo c >> log &"},
		{"echo a >> log && false || echo c >> log &", 1, "c", "begin false || echo c >> log &"},
		{"echo a >> log && echo b >> log || echo c >> log &", 1, "b", "begin echo b >> log || echo c >> log &"},
		{"echo a >> log && echo b >> log &", 0, "a b", "begin echo a >> log && echo b >> log &"},
	} {
		st := NewState()
		_ = os.Remove("log")
		rec, trace := &fakeRecorder{skip: map[string]Verdict{"echo": {From: tc.from}}}, &fakeRecorder{}
		st.Recorder, st.Trace = rec, trace
		runLine(t, st, tc.line)
		if name := st.Jobs.All()[0].Cmdline; name != tc.line {
			t.Errorf("%s: the job is %s", tc.line, name)
		}
		st.Recorder, st.Trace = nil, nil
		runLine(t, st, "wait")
		b, _ := os.ReadFile("log")
		if got := strings.Join(strings.Fields(string(b)), " "); got != tc.log {
			t.Errorf("%s from %d: %q, want %q", tc.line, tc.from, got, tc.log)
		}
		if len(trace.log) != 1 || trace.log[0] != tc.traced {
			t.Errorf("%s from %d: traced %q, want %q", tc.line, tc.from, trace.log, tc.traced)
		}
		if n := len(rec.log); n != 2 || rec.log[1] != "end 0 "+tc.line {
			t.Errorf("%s from %d: recorded %q", tc.line, tc.from, rec.log)
		}
	}
}

// TestLostBeforeItBegins: a job that is to begin in the middle, and that Settle gives
// up on before it has got anywhere, has not lost what is in front of that.
func TestLostBeforeItBegins(t *testing.T) {
	jobs := NewJobTable()
	chain := &Step{Pipes: [][]Stage{{{Argv: []string{"a"}}}, {{Argv: []string{"b"}}}}, Ops: []shellparse.LogicOp{shellparse.AndOp}, Background: true}
	j := jobs.Add(chain.Line())
	jobs.launched(j, nil, chain, 1) // and its goroutine is never scheduled
	late, cancel := context.WithCancel(context.Background())
	cancel()
	l, ok := jobs.settle(j, late)
	if !ok || l.Rest() != "b &" {
		t.Errorf("lost %v %q, want b &", ok, l.Rest())
	}
}

// TestSettlePassesOver: a job that was suspended is running as far as Settle goes,
// and one that the recorder holds back may never start. Neither is waited for.
func TestSettlePassesOver(t *testing.T) {
	st := NewState()
	st.Jobs.AdoptStopped("cat", 0, nil, nil, nil, false)
	never := make(chan struct{})
	st.Recorder = &fakeRecorder{skip: map[string]Verdict{"sleep": {After: never}}}
	runLine(t, st, "sleep 0 &")
	begin := time.Now()
	if lost := st.Jobs.Settle(); len(lost) != 0 || time.Since(begin) > settleWait/2 {
		t.Errorf("lost %q after %s", lost, time.Since(begin))
	}
}

// TestSettleHoldsTheRest: what Settle has called not started stays that way, also if
// the pipeline before it ends while the process is still there. Unsettle lets it go.
func TestSettleHoldsTheRest(t *testing.T) {
	st := NewState()
	t.Chdir(t.TempDir())
	runLine(t, st, "sleep 0.2 && touch y &")
	want := []string{"not started, as sleep 0.2 is still running: && touch y &"}
	if lost := texts(st.Jobs.Settle()); !slices.Equal(lost, want) {
		t.Fatalf("lost %q, want %q", lost, want)
	}
	time.Sleep(600 * time.Millisecond)
	if _, err := os.Stat("y"); err == nil {
		t.Error("started after all")
	}
	// It is not over either, so a journal does not get an end for it.
	if n := len(st.Jobs.Running()); n != 1 {
		t.Errorf("%d jobs running", n)
	}
	if lost := st.Jobs.Settle(); len(lost) != 0 {
		t.Errorf("said again: %q", lost)
	}
	st.Jobs.Unsettle()
	runLine(t, st, "wait")
	if _, err := os.Stat("y"); err != nil {
		t.Error(err)
	}
}

// TestSettleLetsAJobEnd: a job with nothing left to start ends as ever after a
// Settle, and that includes one whose rest is passed over.
func TestSettleLetsAJobEnd(t *testing.T) {
	st := NewState()
	runLine(t, st, "sleep 0.1 &")
	runLine(t, st, "sleep 0.1 || sleep 60 &")
	if lost := st.Jobs.Settle(); len(lost) != 1 {
		t.Errorf("lost %q", lost)
	}
	for _, j := range st.Jobs.All() {
		select {
		case <-j.Done:
		case <-time.After(5 * time.Second):
			t.Errorf("job %d does not end", j.ID)
		}
	}
}

// TestSettleStuckInTheMiddle: the pipeline that waits for a fifo is not the first.
func TestSettleStuckInTheMiddle(t *testing.T) {
	st := NewState()
	t.Chdir(t.TempDir())
	if err := syscall.Mkfifo("fifo", 0o600); err != nil {
		t.Fatal(err)
	}
	runLine(t, st, "true && cat < fifo && touch y &")
	want := []string{"not started, as it still waits to open a file: cat < fifo && touch y &"}
	if lost := texts(st.Jobs.Settle()); !slices.Equal(lost, want) {
		t.Errorf("lost %q, want %q", lost, want)
	}
	// Let the goroutine go.
	st.Jobs.Unsettle()
	if err := os.WriteFile("fifo", nil, 0); err != nil {
		t.Fatal(err)
	}
	runLine(t, st, "wait")
}

// TestSettleFollowsTheChain: a job goes on to its next pipeline while Settle waits
// for the one before. That one is over and must not be waited for until the time is
// up, and what is late from it (its feeder) says nothing about the new one.
func TestSettleFollowsTheChain(t *testing.T) {
	jt := NewJobTable()
	j := jt.Add("a && b &")
	go func() {
		time.Sleep(50 * time.Millisecond) // Settle is waiting by now
		jt.advance(j, 1)
		jt.pipelineAway(j, 0)
		jt.mu.Lock()
		early := j.isAway
		jt.mu.Unlock()
		if early {
			t.Error("the second pipeline is away because the first one is")
		}
		jt.finish(j, 0)
	}()
	begin := time.Now()
	if lost := jt.Settle(); len(lost) != 0 || time.Since(begin) > settleWait/2 {
		t.Errorf("lost %q after %s", lost, time.Since(begin))
	}
	<-j.Done
}

// TestNoProcessIsNotAway: a pipeline of builtins leaves nothing running, so the job
// is about to go on. If it counted as away, Settle could cut the chain there, and b
// of `echo x && b &` would be lost now and then. A script hits that too rarely to
// be a test.
func TestNoProcessIsNotAway(t *testing.T) {
	jt := NewJobTable()
	j := jt.Add("echo x &")
	jt.advance(j, 0)
	runPreparedPipeline(jt, j, 0, []preparedCmd{{argv: []string{"echo", "x"}, rec: &recording{}}}, Stdio{}, false)
	time.Sleep(50 * time.Millisecond) // it would be a goroutine that says so
	jt.mu.Lock()
	defer jt.mu.Unlock()
	if j.isAway {
		t.Error("away, with the next pipeline still to be started")
	}
}
