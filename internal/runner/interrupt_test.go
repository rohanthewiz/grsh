package runner

import (
	"bytes"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// lockedBuf is a bytes.Buffer safe for the test goroutine to read while
// the session (and os/exec's copier goroutines) write to it.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// interruptAfter evaluates src on an embedded session and calls Interrupt
// once the script has announced it is under way by printing "go". It
// returns the Eval error, how long Eval took, and the output.
//
// Waiting for a marker rather than sleeping a fixed time is what makes the
// "it stopped promptly" assertions mean something: the clock starts when
// the script is provably inside the construct under test.
func interruptAfter(t *testing.T, src string) (err error, took time.Duration, out string, s *Session) {
	t.Helper()
	buf := &lockedBuf{}
	s = NewSession(Options{Stdout: buf, Stderr: buf, Stdin: shellexec.EOFStdin, Embedded: true})

	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- s.Eval(src) }()

	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), "go") {
		if time.Now().After(deadline) {
			t.Fatalf("script never printed its start marker; output: %q", buf.String())
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !s.Interrupt() {
		t.Error("Interrupt() = false while an Eval was in flight")
	}

	select {
	case err = <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("Eval did not return within 10s of Interrupt; output: %q", buf.String())
	}
	return err, time.Since(start), buf.String(), s
}

// TestInterruptStopsEvaluation is the reliability case behind N-001: work
// that is more than one child process must be cancelable. Each script
// would run for a long time (or forever) if the interrupt only did what
// it used to -- signal the foreground pipeline, when there was one.
func TestInterruptStopsEvaluation(t *testing.T) {
	tests := []struct {
		name string
		src  string
		// mustNot is output that proves the script carried on past the
		// interrupt.
		mustNot string
	}{
		{
			// No child process at all: nothing for a signal to kill.
			"empty Go loop",
			"fmt.Println(\"go\")\nfor {}\nfmt.Println(\"after\")",
			"after",
		},
		{
			"Go loop with a body",
			"fmt.Println(\"go\")\nn := 0\nfor { n++ }\nfmt.Println(\"after\")",
			"after",
		},
		{
			// The interrupt kills the running sleep; the loop must not
			// start the next one. Before, this needed one Ctrl+C per
			// iteration.
			"loop of commands",
			"fmt.Println(\"go\")\nfor i := 0; i < 50; i++ {\n\tsleep 2\n}\nfmt.Println(\"after\")",
			"after",
		},
		{
			"semicolon list",
			"echo go; sleep 5; sleep 5; echo after",
			"after",
		},
		{
			// `||` must not run its right side as the fallback for a
			// command the user cancelled.
			"or-chain",
			"echo go; sleep 5 || echo after",
			"after",
		},
		{
			// One statement, so no between-statement check can help: the
			// session's Sleep has to wake on the request itself.
			"time.Sleep",
			"fmt.Println(\"go\")\ntime.Sleep(time.Minute)\nfmt.Println(\"after\")",
			"after",
		},
		{
			"recursion",
			"func spin(n int) int {\n\tif n%2 == 5 { return n }\n\ttime.Sleep(time.Millisecond)\n\treturn spin(n+1) - 1 + 1\n}\nfmt.Println(\"go\")\nspin(0)\nfmt.Println(\"after\")",
			"after",
		},
		{
			// A {expr} capture inside a loop: the interrupt lands during
			// an expansion and must come back out through the expander.
			"capture in a loop",
			"fmt.Println(\"go\")\nfor i := 0; i < 50; i++ {\n\tout := $(sleep 2)\n\t_ = out\n}\nfmt.Println(\"after\")",
			"after",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err, took, out, s := interruptAfter(t, tc.src)
			if !errors.Is(err, shellexec.ErrInterrupted) {
				t.Errorf("Eval error = %v, want ErrInterrupted", err)
			}
			if took > 3*time.Second {
				t.Errorf("took %v to stop; the interrupt did not cancel the remaining work", took)
			}
			if strings.Contains(out, tc.mustNot) {
				t.Errorf("script ran on past the interrupt; output: %q", out)
			}
			if got := s.LastStatus(); got != 130 {
				t.Errorf("LastStatus = %d, want 130 (128+SIGINT)", got)
			}
			if got := UserMessage(err); got != "interrupted" {
				t.Errorf("UserMessage = %q, want the one word", got)
			}
		})
	}
}

// TestInterruptRunsDefers: cancellation unwinds as an error, so deferred
// calls run -- including ones whose body is script code. That is the
// reason the request is CONSUMED when taken: a flag left raised would stop
// the deferred closure at its first statement, and cleanup would be the
// one thing an interrupt reliably skipped.
func TestInterruptRunsDefers(t *testing.T) {
	src := "func work() {\n" +
		"\tdefer fmt.Println(\"cleanup-direct\")\n" +
		"\tdefer func() {\n\t\tmsg := \"cleanup-\" + \"closure\"\n\t\tfmt.Println(msg)\n\t}()\n" +
		"\tfmt.Println(\"go\")\n" +
		"\tfor {}\n" +
		"}\n" +
		"work()"
	err, _, out, _ := interruptAfter(t, src)
	if !errors.Is(err, shellexec.ErrInterrupted) {
		t.Fatalf("Eval error = %v, want ErrInterrupted", err)
	}
	for _, want := range []string{"cleanup-direct", "cleanup-closure"} {
		if !strings.Contains(out, want) {
			t.Errorf("deferred %q did not run; output: %q", want, out)
		}
	}
}

// TestInterruptDoesNotLeak: a session is usable after a cancellation, and
// an interrupt that found nothing to cancel does not lie in wait for the
// next unit.
func TestInterruptDoesNotLeak(t *testing.T) {
	_, _, _, s := interruptAfter(t, "fmt.Println(\"go\")\nfor {}")

	// The session survives, state intact.
	if err := s.Eval("x := 6 * 7"); err != nil {
		t.Fatalf("Eval after an interrupt: %v", err)
	}
	if _, val, ok := s.VarInfo("x"); !ok || val != "42" {
		t.Errorf("x = %q (defined=%v), want 42", val, ok)
	}

	// Idle: nothing to interrupt, and nothing raised.
	if s.Interrupt() {
		t.Error("Interrupt() = true on an idle session")
	}
	if err := s.Eval("y := x + 1"); err != nil {
		t.Errorf("the unit after an idle Interrupt was cancelled: %v", err)
	}
}

// TestInterruptAbandonsWait: `wait` blocks on a channel, not on a child of
// its own, so no signal ever reached it -- the shell was held until the
// job finished. Interrupting must return at once and leave the job alone.
func TestInterruptAbandonsWait(t *testing.T) {
	err, took, _, s := interruptAfter(t, "sleep 30 &\necho go\nwait")
	if !errors.Is(err, shellexec.ErrInterrupted) {
		t.Errorf("Eval error = %v, want ErrInterrupted", err)
	}
	if took > 3*time.Second {
		t.Errorf("wait took %v to abandon", took)
	}
	if n := s.JobCount(); n != 1 {
		t.Errorf("JobCount = %d after abandoning the wait, want the job still running", n)
	}
	// Tidy up: the job was deliberately left alive.
	if err := s.Eval("kill %1\nwait"); err != nil {
		t.Errorf("cleanup: %v", err)
	}
}
