package tutor

import (
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// A student's background job must end with the chapter it was started
// in (N-013). Every pipeline gets its own process group, so nothing that
// ends the host -- the tour's worker exiting, the tutor moving on --
// reached `sleep 300 &`: it was reparented to init and kept running, with
// a deleted playground as its working directory.
//
// Both exits are checked, because they are different call sites: leaving
// a chapter for the next one, and closing the driver.
func TestChapterTeardownEndsBackgroundJobs(t *testing.T) {
	for _, exit := range []struct {
		name string
		do   func(*Driver)
	}{
		{"next chapter", func(d *Driver) { d.Submit(":next") }},
		{"close", func(d *Driver) { d.Close() }},
	} {
		t.Run(exit.name, func(t *testing.T) {
			d, buf := newTestDriver(t, 0)
			// `echo $!` on the next line rather than `&&`-chained: the pid
			// is whatever the shell recorded for the job it just started,
			// which is the process KillAll must reach.
			d.Submit("sleep 300 &")
			buf.Reset()
			d.Submit("echo pid=$!")
			m := regexp.MustCompile(`pid=(\d+)`).FindStringSubmatch(buf.String())
			if m == nil {
				t.Fatalf("no pid in the transcript: %q", buf.String())
			}
			pid, _ := strconv.Atoi(m[1])
			if !alive(pid) {
				t.Fatalf("pid %d is not running before teardown; the test proves nothing", pid)
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })

			exit.do(d)

			deadline := time.Now().Add(3 * time.Second)
			for alive(pid) {
				if time.Now().After(deadline) {
					t.Fatalf("pid %d (sleep 300 &) outlived the chapter", pid)
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}

// alive reports whether pid names a process that is still running. A
// killed child the job table has already waited for is gone (ESRCH); one
// it has not reaped yet is a zombie, which signal 0 still finds, so the
// caller polls rather than asking once.
func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }
