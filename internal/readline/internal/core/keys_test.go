// Changed for grsh: see internal/readline/README.md.

package core

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/readline/inputrc"
)

// errReadFailed is a static stand-in for a non-EOF input failure in tests.
var errReadFailed = errors.New("read failed")

// readStep is one scripted result of a stub stdin Read.
type readStep struct {
	data []byte
	err  error
}

// stubReadCloser plays back a fixed sequence of Read results, then EOF. It is
// not an *os.File, so the Unix key reader's poll path is skipped and reads fall
// straight through to this stub.
type stubReadCloser struct {
	steps []readStep
	index int
}

func (s *stubReadCloser) Read(p []byte) (int, error) {
	if s.index >= len(s.steps) {
		return 0, io.EOF
	}

	step := s.steps[s.index]
	s.index++

	n := copy(p, step.data)

	return n, step.err
}

func (s *stubReadCloser) Close() error { return nil }

// withStubStdin swaps the package stdin for the duration of a test.
func withStubStdin(t *testing.T, steps ...readStep) {
	t.Helper()

	original := Stdin
	Stdin = &stubReadCloser{steps: steps}

	t.Cleanup(func() { Stdin = original })
}

// TestWaitAvailableKeysMarksEOF verifies a closed stream is recorded as EOF and
// is not mistaken for a read error.
func TestWaitAvailableKeysMarksEOF(t *testing.T) {
	withStubStdin(t, readStep{err: io.EOF})

	keys := &Keys{}
	WaitAvailableKeys(keys, &inputrc.Config{})

	if !keys.IsEOF() {
		t.Fatal("expected EOF to be recorded")
	}

	if err := keys.ReadError(); err != nil {
		t.Fatalf("expected no read error on EOF, got %v", err)
	}
}

// TestWaitAvailableKeysRecordsNonEOFReadError verifies a non-EOF failure (e.g. a
// revoked tty) is surfaced via ReadError instead of being swallowed, which is
// what previously left the input loop spinning.
func TestWaitAvailableKeysRecordsNonEOFReadError(t *testing.T) {
	want := errReadFailed

	withStubStdin(t, readStep{err: want})

	keys := &Keys{}
	WaitAvailableKeys(keys, &inputrc.Config{})

	if keys.IsEOF() {
		t.Fatal("non-EOF failure must not be marked as EOF")
	}

	if err := keys.ReadError(); !errors.Is(err, want) {
		t.Fatalf("expected read error %v, got %v", want, err)
	}
}

// TestReadKeyReturnsAbortOnEOF verifies ReadKey aborts cleanly on EOF rather
// than indexing into an empty buffer and panicking (Vim f/F/t/T motions).
func TestReadKeyReturnsAbortOnEOF(t *testing.T) {
	withStubStdin(t, readStep{err: io.EOF})

	keys := &Keys{}

	key, isAbort := keys.ReadKey()

	if !isAbort {
		t.Fatal("expected ReadKey to abort on EOF")
	}

	if key != 0 {
		t.Fatalf("expected zero key on EOF, got %q", key)
	}
}

// TestReadKeySkipsEmptyReads verifies ReadKey keeps waiting past an empty read
// and returns the next real key.
func TestReadKeySkipsEmptyReads(t *testing.T) {
	withStubStdin(t, readStep{}, readStep{data: []byte("x")})

	keys := &Keys{}

	key, isAbort := keys.ReadKey()

	if isAbort {
		t.Fatal("expected ReadKey to continue after an empty read")
	}

	if key != 'x' {
		t.Fatalf("expected key %q, got %q", 'x', key)
	}
}

// TestReadKeyKeepsTheKeysBehind covers the keys that come along with the one a
// command asked for, or that were in the stack before it asked. ReadKey used to
// return the first key of a new read, drop the others, and not look at the stack.
func TestReadKeyKeepsTheKeysBehind(t *testing.T) {
	tests := []struct {
		name  string
		stack string // Read before the command ran, and not used yet.
		macro string // Fed by a macro, and not used yet.
		input string // What a read of stdin returns.

		key    rune
		abort  bool
		remain string // The stack, once the key is returned.
	}{
		{name: "one read", input: "abc", key: 'a', remain: "bc"},
		{name: "in the stack already", stack: "abc", key: 'a', remain: "bc"},
		{name: "the stack goes before a read", stack: "a", input: "x", key: 'a'},
		{name: "wide characters", input: "é世x", key: 'é', remain: "世x"},
		{name: "a macro has its own arguments", stack: "x", macro: "m", key: 'm', remain: "x"},

		{name: "escape", input: "\x1b", key: inputrc.Esc, abort: true},
		{name: "escape, then keys", input: "\x1bdd", key: inputrc.Esc, abort: true, remain: "dd"},
		{name: "arrow key", input: "\x1b[A", key: inputrc.Esc, abort: true, remain: "\x1b[A"},
		{name: "arrow key in the stack", stack: "\x1bOAx", key: inputrc.Esc, abort: true, remain: "\x1bOAx"},
		{name: "escape in a macro", stack: "[x", macro: "\x1b", key: inputrc.Esc, abort: true, remain: "[x"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			withStubStdin(t, readStep{data: []byte(test.input)})

			keys := &Keys{buf: []byte(test.stack), macroKeys: []rune(test.macro)}

			key, abort := keys.ReadKey()
			if key != test.key || abort != test.abort {
				t.Errorf("ReadKey() = %q, %v, want %q, %v", key, abort, test.key, test.abort)
			}

			if got := string(keys.buf); got != test.remain {
				t.Errorf("stack = %q, want %q", got, test.remain)
			}

			// A key that stays in the stack is matched when it is dispatched.
			// Marking it here too would record it twice in a macro.
			want := string(test.key)
			if strings.HasPrefix(test.remain, "\x1b") {
				want = ""
			}

			if got := string(keys.Caller()); got != want {
				t.Errorf("matched keys = %q, want %q", got, want)
			}
		})
	}
}

// TestReadLiteralTakesAnEscape verifies that a literal read has no abort key: an
// arrow key is an escape and two more keys, and none of them is lost.
func TestReadLiteralTakesAnEscape(t *testing.T) {
	withStubStdin(t, readStep{data: []byte("\x1b[A")})

	keys := &Keys{}

	for _, want := range "\x1b[A" {
		if key, ok := keys.ReadLiteral(); !ok || key != want {
			t.Errorf("ReadLiteral() = %q, %v, want %q, true", key, ok, want)
		}
	}

	if key, ok := keys.ReadLiteral(); ok {
		t.Errorf("ReadLiteral() = %q on a closed input, want none", key)
	}
}

// TestReadKeyWhileAnotherRoutineWaits verifies the case where the main loop is
// reading, and passes the keys on. The start of a longer bind can be in the
// stack at that time. It belongs to the main loop, and is not an argument.
func TestReadKeyWhileAnotherRoutineWaits(t *testing.T) {
	keys := &Keys{buf: []byte("\x18"), waiting: true, mustWait: true}

	go func() {
		for {
			keys.mutex.Lock()
			reading, pass := keys.reading, keys.keysOnce
			keys.mutex.Unlock()

			if reading {
				pass <- []byte("abc")
				return
			}

			time.Sleep(time.Millisecond)
		}
	}()

	if key, abort := keys.ReadKey(); key != 'a' || abort {
		t.Errorf("ReadKey() = %q, %v, want 'a', false", key, abort)
	}

	if got := string(keys.buf); got != "\x18bc" {
		t.Errorf("stack = %q, want %q", got, "\x18bc")
	}
}

// TestAKeyThatLooksLikeACursorAnswer is N-089. xterm sends Shift+F3 as
// ESC[1;2R, which has the form of an answer to the cursor probe. With no probe
// waiting, the key reader took it for one anyway, and sent it on a channel that
// nobody reads: the read blocked for good, and the prompt with it.
func TestAKeyThatLooksLikeACursorAnswer(t *testing.T) {
	const shiftF3 = "\x1b[1;2R"

	t.Run("no probe waits, so it is a key", func(t *testing.T) {
		withStubStdin(t, readStep{data: []byte("a" + shiftF3 + "b")})

		keys := &Keys{}
		done := make(chan struct{})

		go func() {
			WaitAvailableKeys(keys, inputrc.NewDefaultConfig())
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("the key reader is blocked on a key it took for a cursor answer")
		}

		if got := string(keys.buf); got != "a"+shiftF3+"b" {
			t.Errorf("stack = %q, want %q", got, "a"+shiftF3+"b")
		}
	})

	t.Run("a probe waits, so it is the answer", func(t *testing.T) {
		keys := &Keys{cursor: make(chan []byte, 1)}
		keys.cursorDue.Add(1)

		if got := string(keys.cursorAnswer([]byte("a" + shiftF3 + "b"))); got != "ab" {
			t.Errorf("keys = %q, want %q", got, "ab")
		}

		select {
		case got := <-keys.cursor:
			if string(got) != shiftF3 {
				t.Errorf("answer = %q, want %q", got, shiftF3)
			}
		default:
			t.Error("the probe was sent no answer")
		}
	})
}

// TestMacroKeysGoFirst is N-093: macro keys had a queue of their own, read
// after the typed one, so a key typed behind the one that ran a macro went
// before the macro, and a macro run by another went after the rest of it.
func TestMacroKeysGoFirst(t *testing.T) {
	// drain takes every key in the stack, the way the dispatcher does.
	drain := func(keys *Keys) string {
		var got []byte

		for {
			if char, empty := PeekChar(keys); !empty && len(char) > 1 {
				PopChar(keys)
				got = append(got, char...)

				continue
			}

			key, empty := PopKey(keys)
			if empty {
				return string(got)
			}

			got = append(got, key)
		}
	}

	t.Run("a key typed behind the macro", func(t *testing.T) {
		keys := &Keys{buf: []byte("z")}
		keys.Feed(true, []rune("hello")...)

		if got := drain(keys); got != "helloz" {
			t.Errorf("keys = %q, want %q", got, "helloz")
		}
	})

	t.Run("a macro run by a macro", func(t *testing.T) {
		// The outer macro was "a", the inner one, "b": a and the inner
		// macro's key are used, b is left, and the inner macro is fed.
		keys := &Keys{buf: []byte("z"), macroKeys: []rune("b")}
		keys.Feed(true, []rune("héllo")...)

		if got := drain(keys); got != "héllobz" {
			t.Errorf("keys = %q, want %q", got, "héllobz")
		}
	})

	t.Run("the other ways to take a key", func(t *testing.T) {
		for name, take := range map[string]func(*Keys) (byte, bool){
			"PeekKey":  PeekKey,
			"PopForce": PopForce,
			"Pop":      (*Keys).Pop,
		} {
			keys := &Keys{buf: []byte("z"), macroKeys: []rune("m")}

			if key, empty := take(keys); empty || key != 'm' {
				t.Errorf("%s = %q, %v, want 'm'", name, key, empty)
			}
		}
	})
}

// TestPutBackKeepsTheOrder covers the keys a local keymap reads and does not
// use, which MatchedKeys puts back. They go back ahead of the keys behind
// them, in whichever queue is read first.
func TestPutBackKeepsTheOrder(t *testing.T) {
	tests := []struct {
		name         string
		macro, typed string // The stack once the keys were taken.
		back         string // The keys taken, in the order taken.
		want         string // Every key, in the order it will be taken.
	}{
		{"typed only", "", "yz", "x", "xyz"},
		{"from a macro, with more of it left", "c", "z", "ab", "abcz"},
		{"the end of a macro, then typed", "", "yz", "ax", "axyz"},
		{"a wide character from a macro", "c", "", "é", "éc"},
		{"a meta byte from a macro", "c", "", "\xe6", "æc"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			keys := &Keys{buf: []byte(test.typed), macroKeys: []rune(test.macro)}
			MatchedKeys(keys, nil, []byte(test.back)...)

			// A meta byte put back among macro keys becomes the rune it was
			// read from (U+00E6), not an invalid one.
			got := string(keys.macroKeys) + string(keys.buf)
			if got != test.want {
				t.Errorf("stack = %q, want %q", got, test.want)
			}
		})
	}
}
