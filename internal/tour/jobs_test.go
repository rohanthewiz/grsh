package tour

import (
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// TestABackgroundJobEndsWithItsWorker is N-013 through the real process
// boundary: `sleep 300 &` gets a process group of its own, so neither the
// worker exiting nor the parent killing the worker's group reached it, and
// it ran on after the tour shut down, in a deleted playground.
//
// The worker ends it now, from the chapter teardown every exit path
// shares (tutor.chapterRun.teardown). This drives the close the way a
// server shutdown does, and checks the process the shell reported in $!.
func TestABackgroundJobEndsWithItsWorker(t *testing.T) {
	s, c, base := newTestServer(t)
	get(t, c, base+"/")
	events, stop := stream(t, c, base)
	defer stop()

	submit(t, c, base, "sleep 300 &")
	// The marker is assembled by printf so that it appears only in the
	// OUTPUT: the transcript echoes the input line too, and waiting for
	// text the input contains would match the echo before the answer.
	submit(t, c, base, "printf 'jo%sb-pid=%s;' '' $!")
	got := waitFor(t, events, "job-pid=")
	m := regexp.MustCompile(`job-pid=(\d+);`).FindStringSubmatch(got)
	if m == nil {
		t.Fatalf("no pid in %q", got)
	}
	pid, _ := strconv.Atoi(m[1])
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if syscall.Kill(pid, 0) != nil {
		t.Fatalf("pid %d is not running before shutdown; the test proves nothing", pid)
	}

	s.Close()

	// The job is the worker's child, not ours, so once killed it is the
	// worker's (or after the worker exits, init's) to reap: poll for it
	// to be gone rather than for a wait status we cannot collect.
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("pid %d (sleep 300 &) outlived the tour", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestInProcessShutdownDoesNotWaitForASleepingStudent is
// TestShutdownDoesNotWaitForASleepingStudent for -in-process (N-014).
// The local engine's Close takes the lock a running command holds; it
// now kills the command until the lock comes free, as the worker path
// does, instead of waiting out the sleep.
func TestInProcessShutdownDoesNotWaitForASleepingStudent(t *testing.T) {
	s, c, base := newTestServerWith(t, Options{InProcess: true})
	get(t, c, base+"/")
	events, stop := stream(t, c, base)
	defer stop()

	submit(t, c, base, "echo settling-in")
	running := make(chan struct{})
	go func() {
		defer close(running)
		submit(t, c, base, "echo run'ning'; sleep 300")
	}()
	waitFor(t, events, "running")

	done := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		s.Close()
		done <- time.Since(start)
	}()
	select {
	case took := <-done:
		if took > 10*time.Second {
			t.Errorf("in-process shutdown took %s — it waited for the student's command", took)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("in-process shutdown never finished; it is waiting for a five-minute sleep")
	}
	select {
	case <-running:
	case <-time.After(20 * time.Second):
		t.Error("the in-flight command never returned to its browser")
	}
}
