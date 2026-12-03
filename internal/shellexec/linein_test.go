package shellexec

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readLine and the `read` refusal (N-059, linein.go and bashhint.go).

// stdinKinds builds the three kinds of stdin ReadLine reads differently,
// each holding data: a regular file (chunk, then seek back), a pipe (a
// byte per read after select) and a plain Reader (a byte per Read).
func stdinKinds(t *testing.T, data string) map[string]func() io.Reader {
	t.Helper()
	return map[string]func() io.Reader{
		"regular file": func() io.Reader {
			p := filepath.Join(t.TempDir(), "in")
			if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.Close() })
			return f
		},
		"pipe": func() io.Reader {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { r.Close() })
			go func() {
				_, _ = io.WriteString(w, data)
				w.Close()
			}()
			return r
		},
		"reader": func() io.Reader { return strings.NewReader(data) },
	}
}

// The one rule: a line is taken, and nothing after it. Whatever reads
// stdin next -- here io.ReadAll, in a script `cat` -- must get the rest
// whole. A bufio.Reader in ReadLine fails this for every kind.
func TestReadLineTakesOneLineAndNoMore(t *testing.T) {
	long := strings.Repeat("x", 1300) // spans three of the file path's 512-byte chunks
	data := "one\r\ntwo\n" + long + "\nrest\nmore"
	for name, open := range stdinKinds(t, data) {
		t.Run(name, func(t *testing.T) {
			in := open()
			st := NewState()
			stdio := Stdio{In: in, Err: &bytes.Buffer{}}
			for _, want := range []string{"one", "two", long} {
				got, err := st.ReadLine(stdio, "")
				if err != nil || got != want {
					t.Fatalf("ReadLine = %.20q, %v; want %.20q", got, err, want)
				}
			}
			rest, err := io.ReadAll(in)
			if err != nil || string(rest) != "rest\nmore" {
				t.Errorf("what was left = %q, %v; want %q", rest, err, "rest\nmore")
			}
		})
	}
}

// End of input follows bufio.Scanner: a last line with no newline is a
// line, an empty line is a line, and only then does the error come --
// one that errors.Is reads as io.EOF.
func TestReadLineEndOfInput(t *testing.T) {
	for name, open := range stdinKinds(t, "a\n\nb") {
		t.Run(name, func(t *testing.T) {
			st := NewState()
			stdio := Stdio{In: open(), Err: &bytes.Buffer{}}
			for _, want := range []string{"a", "", "b"} {
				if got, err := st.ReadLine(stdio, ""); err != nil || got != want {
					t.Fatalf("ReadLine = %q, %v; want %q", got, err, want)
				}
			}
			for range 2 { // and it stays at the end
				got, err := st.ReadLine(stdio, "")
				if got != "" || !errors.Is(err, io.EOF) {
					t.Fatalf("at the end: %q, %v; want \"\" and io.EOF", got, err)
				}
				if err.Error() != "readLine: end of input" {
					t.Errorf("message %q", err.Error())
				}
			}
		})
	}
	if _, err := NewState().ReadLine(Stdio{}, ""); !errors.Is(err, io.EOF) {
		t.Errorf("no stdin at all: %v, want end of input", err)
	}
}

// Ctrl+C at a prompt ends the wait. The request is left PENDING so the
// next statement takes it (a two-value call must not be able to swallow
// it), and the abandoned wait consumed nothing: a line that arrives
// afterwards is still there for the next reader.
func TestReadLineInterruptEndsTheWait(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	st := NewState()
	stdio := Stdio{In: r, Err: &bytes.Buffer{}}

	done := make(chan error, 1)
	go func() {
		_, err := st.ReadLine(stdio, "")
		done <- err
	}()
	time.Sleep(50 * time.Millisecond) // let it reach select
	st.Interrupt()
	select {
	case err := <-done:
		if !errors.Is(err, ErrInterrupted) {
			t.Fatalf("interrupted ReadLine returned %v, want ErrInterrupted", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ReadLine did not notice the interrupt")
	}
	if !st.Interrupted() {
		t.Error("ReadLine took the request; it must leave it for the next statement")
	}

	st.TakeInterrupt()
	if _, err := io.WriteString(w, "late\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ReadLine(stdio, ""); err != nil || got != "late" {
		t.Errorf("after the interrupt: %q, %v; want \"late\"", got, err)
	}
}

// bash's `read -p` rule: the prompt is for a person, so it is written
// only when stdin is a terminal. (The terminal case is driven through a
// real pty in repl's TestReadLineEndToEnd.)
func TestReadLinePromptOnlyOnATerminal(t *testing.T) {
	for name, open := range stdinKinds(t, "x\n") {
		var errOut bytes.Buffer
		if _, err := NewState().ReadLine(Stdio{In: open(), Err: &errOut}, "Name: "); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if errOut.Len() != 0 {
			t.Errorf("%s: prompt written to a non-terminal stdin's stderr: %q", name, errOut.String())
		}
	}
}

// A Reader that answers (0, nil) forever must not hang ReadLine.
func TestReadLineGivesUpOnAStuckReader(t *testing.T) {
	_, err := NewState().ReadLine(Stdio{In: stuckReader{}}, "")
	if !errors.Is(err, io.ErrNoProgress) {
		t.Errorf("got %v, want io.ErrNoProgress", err)
	}
}

type stuckReader struct{}

func (stuckReader) Read([]byte) (int, error) { return 0, nil }

// `read` never reaches $PATH: on macOS that is /usr/bin/read, which reads
// a line into a child sh and drops it. It is refused in every position a
// command can run in, with the grsh spelling and status 127, and `type`
// says the same. `command read` still reaches the program.
func TestReadIsRefusedWithTheGrshSpelling(t *testing.T) {
	const want = `read: not a grsh command — reading a line is Go: line, err := readLine("prompt: ")`
	st := NewState()
	for _, line := range []string{"read x", "echo hi | read x", "read -p 'go? ' x"} {
		out, status := runLine(t, st, line)
		if status != 127 || !strings.Contains(out, want) {
			t.Errorf("%s: status %d, output %q; want 127 and %q", line, status, out, want)
		}
	}

	out, status := runLine(t, st, "read x &")
	if status != 127 || !strings.Contains(out, want) {
		t.Errorf("read x &: status %d, output %q", status, out)
	}
	if st.Jobs.Find("%1") != nil {
		t.Error("a refused background read still made a job")
	}

	out, status = runLine(t, st, "type read")
	if status != 1 || !strings.Contains(out, "type: "+want) {
		t.Errorf("type read: status %d, output %q", status, out)
	}

	if _, err := exec.LookPath("read"); err != nil {
		t.Log("no read on $PATH here; skipping the `command read` case")
		return
	}
	// runLine's stdin is empty, so the program's read hits EOF: status 1.
	if out, status := runLine(t, st, "command read q"); status == 127 || strings.Contains(out, "not a grsh command") {
		t.Errorf("command read: status %d, output %q; want the program run", status, out)
	}
}
