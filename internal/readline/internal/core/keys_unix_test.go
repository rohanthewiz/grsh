// Changed for grsh: see internal/readline/README.md.

//go:build unix

package core

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"

	"github.com/rohanthewiz/grsh/internal/readline/internal/term"
)

func TestGetCursorPosPreservesCoalescedInput(t *testing.T) {
	ptmx, tty, err := pty.Open()
	if err != nil {
		t.Fatalf("pty: %v", err)
	}
	defer ptmx.Close()
	defer tty.Close()

	// Raw mode, as Readline always sets before the probe runs — in the
	// slave's default canonical mode a read would block waiting for \n.
	if _, err := term.MakeRaw(int(tty.Fd())); err != nil {
		t.Fatalf("raw mode: %v", err)
	}

	origStdin := os.Stdin
	os.Stdin = tty
	defer func() { os.Stdin = origStdin }()

	// The typed line and the cursor answer arrive as one chunk: written
	// before the probe reads, they sit together in the tty input queue.
	if _, err := ptmx.Write([]byte("echo hello\r\x1b[5;10R")); err != nil {
		t.Fatalf("write: %v", err)
	}

	keys := &Keys{}

	x, y := keys.GetCursorPos()
	if x != 10 || y != 5 {
		t.Errorf("cursor position = (%d, %d), want (10, 5)", x, y)
	}
	if got := string(keys.buf); got != "echo hello\r" {
		t.Errorf("pending input = %q, want %q (typed bytes must survive the probe)", got, "echo hello\r")
	}
}

// TestGetCursorPosAnswerSplitAcrossReads covers an answer that takes more than
// one read to arrive. No single read then matches, so the probe used to queue
// each piece as typed keys and wait forever for an answer it had already had.
func TestGetCursorPosAnswerSplitAcrossReads(t *testing.T) {
	const answer = "\x1b[5;10R"

	type testCase struct {
		name   string
		first  string // What the first read returns, after the marker key.
		second string // What arrives once the first read is done.
		want   string // The input still pending once the probe has returned.
	}

	tests := []testCase{
		// These look like the start of an answer until the next read.
		{"escape key, then the answer", "\x1b", answer, "\x1b"},
		{"split arrow key, then the answer", "\x1b[", "A" + answer, "\x1b[A"},
		{"escape key, then a split answer", "\x1b\x1b[5;", "10R", "\x1b"},
	}

	// Every place an answer can be cut, with a key typed behind it.
	for cut := 1; cut < len(answer); cut++ {
		tests = append(tests, testCase{
			name:   "cut after ESC" + strings.TrimPrefix(answer[:cut], "\x1b"),
			first:  answer[:cut],
			second: answer[cut:] + "z",
			want:   "z",
		})
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ptmx, tty, err := pty.Open()
			if err != nil {
				t.Fatalf("pty: %v", err)
			}
			defer tty.Close()
			defer ptmx.Close()

			if _, err := term.MakeRaw(int(tty.Fd())); err != nil {
				t.Fatalf("raw mode: %v", err)
			}

			origStdin := os.Stdin
			os.Stdin = tty
			defer func() { os.Stdin = origStdin }()

			keys := &Keys{}
			pos := make(chan [2]int, 1)

			go func() {
				x, y := keys.GetCursorPos()
				pos <- [2]int{x, y}
			}()

			// The marker key is queued as input as soon as its read is done.
			// Waiting for it, and not for some time to pass, is what makes
			// sure that the second write is a second read.
			const marker = "a"

			if _, err := ptmx.WriteString(marker + test.first); err != nil {
				t.Fatalf("write: %v", err)
			}

			pending := func() string {
				keys.mutex.Lock()
				defer keys.mutex.Unlock()

				return string(keys.buf)
			}

			deadline := time.Now().Add(5 * time.Second)
			for !strings.HasPrefix(pending(), marker) {
				if time.Now().After(deadline) {
					t.Fatal("the first read never happened")
				}

				time.Sleep(time.Millisecond)
			}

			if _, err := ptmx.WriteString(test.second); err != nil {
				t.Fatalf("write: %v", err)
			}

			select {
			case got := <-pos:
				if got != [2]int{10, 5} {
					t.Errorf("cursor position = %v, want [10 5]", got)
				}
			case <-time.After(2 * time.Second):
				// Send a whole answer, so that the probe is not left reading
				// a stdin that the next test replaces.
				got := pending()
				_, _ = ptmx.WriteString(answer)
				<-pos
				t.Fatalf("the probe is still waiting, with %q pending", got)
			}

			if got := pending(); got != marker+test.want {
				t.Errorf("pending input = %q, want %q", got, marker+test.want)
			}
		})
	}
}
