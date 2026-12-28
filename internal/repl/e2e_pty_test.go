//go:build darwin

package repl

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// This file is the end-to-end verification for the reeflective editor
// swap: it builds the real grsh binary, attaches it to a pty as its
// controlling terminal, and drives an interactive session with paced
// writes (each step waits for expected output before typing the next —
// readline must never be fed input it hasn't painted a prompt for).

// openPTYPair opens a master/slave pty pair via the BSD /dev/ptmx
// protocol (same helper pattern as shellexec's tty_test.go).
func openPTYPair(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("no pty available: %v", err)
	}
	fd := m.Fd()
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, fd, unix.TIOCPTYGRANT, 0); e != 0 {
		m.Close()
		t.Skipf("pty grant failed: %v", e)
	}
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, fd, unix.TIOCPTYUNLK, 0); e != 0 {
		m.Close()
		t.Skipf("pty unlock failed: %v", e)
	}
	var buf [128]byte
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, fd, unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&buf[0]))); e != 0 {
		m.Close()
		t.Skipf("pty name failed: %v", e)
	}
	name := string(buf[:bytes.IndexByte(buf[:], 0)])
	s, err := os.OpenFile(name, os.O_RDWR, 0)
	if err != nil {
		m.Close()
		t.Skipf("open pty slave: %v", err)
	}
	// The display engine needs a real window size; a fresh pty reports
	// 0x0, which breaks line-wrap math.
	ws := unix.Winsize{Row: 40, Col: 120}
	_ = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &ws)
	t.Cleanup(func() { m.Close(); s.Close() })
	return m, s
}

// buildGrsh compiles the grsh binary once per test run.
func buildGrsh(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "grsh")
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/grsh")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build grsh: %v\n%s", err, out)
	}
	return bin
}

// ptyShell accumulates everything the shell writes to the pty and lets
// steps block until an expected substring appears.
type ptyShell struct {
	t      *testing.T
	master *os.File
	mu     sync.Mutex
	out    bytes.Buffer
	cmd    *exec.Cmd
	home   string // the isolated $HOME (unit history lands in it)
	// writeMu serializes test keystrokes with the DSR responder: both
	// write to the master, and an unserialized reply could land BETWEEN
	// the bytes of one UTF-8 rune, corrupting the key stream mid-char.
	writeMu sync.Mutex
	// withProbe holds keys that go out glued to the front of the next DSR
	// answers, one rune per answer (see typeWithProbes). Guarded by writeMu.
	withProbe []rune
	// splitProbe cuts every DSR answer in two and pauses between the halves,
	// as a slow link can. It counts the answers sent that way, and 0 leaves
	// answers whole (see TestReefSplitProbeAnswerEndToEnd). Guarded by writeMu.
	splitProbe int
}

// interpEnv is GRSH_INTERP for a grsh that gets an environment of its own, so
// that the suite can be run on the tree walker. The read also tells go test
// that the results depend on it (interp.walkByDefault).
func interpEnv() []string {
	if mode := os.Getenv("GRSH_INTERP"); mode != "" {
		return []string{"GRSH_INTERP=" + mode}
	}
	return nil
}

func startShell(t *testing.T, env ...string) *ptyShell {
	t.Helper()
	return startShellArgs(t, nil, env...)
}

// startShellArgs is startShell with command-line flags — for the behaviors
// that only exist under one (see TestReefExplainHintEndToEnd).
func startShellArgs(t *testing.T, args []string, env ...string) *ptyShell {
	t.Helper()
	bin := buildGrsh(t)
	master, slave := openPTYPair(t)

	cmd := exec.Command(bin, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	// New session with the pty as controlling terminal — job control and
	// raw-mode handling need the real thing, not just tty-shaped stdio.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	home := t.TempDir()
	// $INPUTRC isolates the editor from the developer's own ~/.inputrc (the
	// library resolves that path from the user database, not from $HOME, so
	// the temp HOME above does not cover it) and turns off the cursor-position
	// probe. The probe matters: this harness answers every ESC[6n with a fixed
	// "row 1, column 1", so the display engine would believe the input starts
	// at column 0 no matter how wide the prompt actually is, and every
	// column-sensitive assertion would be measured against a fiction. With the
	// probe off the engine derives the start column from the printed prompt
	// width, which is what a real terminal reports back anyway.
	inputrc := filepath.Join(home, "inputrc")
	if err := os.WriteFile(inputrc, []byte("set cursor-position-probe off\n"), 0o644); err != nil {
		t.Fatalf("write inputrc: %v", err)
	}
	cmd.Env = append([]string{
		"HOME=" + home, // isolate rc files and history
		"INPUTRC=" + inputrc,
		"PATH=" + os.Getenv("PATH"),
		"TERM=xterm-256color",
	}, append(interpEnv(), env...)...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start grsh: %v", err)
	}
	p := &ptyShell{t: t, master: master, cmd: cmd, home: home}
	go func() {
		buf := make([]byte, 4096)
		var tail []byte // carry partial DSR sequences across read boundaries
		for {
			n, err := master.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				p.mu.Lock()
				p.out.Write(chunk)
				p.mu.Unlock()
				// The editor probes the cursor position with DSR (ESC[6n)
				// and blocks until the terminal answers. A real emulator
				// replies automatically; this harness must play terminal.
				// Scan tail+chunk so a request split across reads is
				// still seen exactly once.
				scan := append(tail, chunk...)
				replies := strings.Count(string(scan), "\x1b[6n")
				if keep := len(scan); keep > 3 {
					tail = append(tail[:0], scan[keep-3:]...)
				} else {
					tail = append(tail[:0], scan...)
				}
				p.writeMu.Lock()
				for range replies {
					// One write for key and answer, so that one read on the
					// shell's side returns both.
					var key string
					if len(p.withProbe) > 0 {
						key, p.withProbe = string(p.withProbe[0]), p.withProbe[1:]
					}
					if p.splitProbe > 0 {
						// The pause is what makes the shell see two reads. The
						// cut moves along the answer from one to the next.
						const answer = "\x1b[1;1R"
						cut := 1 + p.splitProbe%(len(answer)-1)
						p.splitProbe++
						_, _ = master.WriteString(key + answer[:cut])
						time.Sleep(5 * time.Millisecond)
						_, _ = master.WriteString(answer[cut:])
						continue
					}
					_, _ = master.WriteString(key + "\x1b[1;1R")
				}
				p.writeMu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	return p
}

func (p *ptyShell) send(s string) {
	p.t.Helper()
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if _, err := p.master.WriteString(s); err != nil {
		p.t.Fatalf("write %q: %v", s, err)
	}
}

// typeWithProbes types s so that every key after the first shares a read with
// the answer to a cursor probe. A fast typist hits that by chance; here it is
// certain, because the responder sends each key and an answer in one write.
//
// The first key goes out alone to start the chain: an idle prompt has no
// probe outstanding. From there each key the shell handles repaints the line,
// the repaint probes, and the answer carries the next key.
//
// It needs a shell with the probe on, which startShell turns off.
func (p *ptyShell) typeWithProbes(s string) {
	p.t.Helper()
	keys := []rune(s)
	p.writeMu.Lock()
	p.withProbe = keys[1:]
	p.writeMu.Unlock()
	p.send(string(keys[0]))
}

// waitFor blocks until want appears in output produced AFTER the previous
// waitFor match (a moving offset — prompts repeat, so matching the whole
// transcript would race earlier occurrences).
func (p *ptyShell) waitFor(want string) {
	p.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		if i := strings.Index(p.out.String(), want); i >= 0 {
			// Consume through the match so the next waitFor starts after it.
			p.out.Next(i + len(want))
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	p.mu.Lock()
	got := p.out.String()
	p.mu.Unlock()
	p.t.Fatalf("timeout waiting for %q; pending output:\n%s", want, got)
}

// waitPast is waitFor that also returns the output it skipped on the way
// to want, for a check that something did NOT appear in between.
func (p *ptyShell) waitPast(want string) string {
	p.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		if i := strings.Index(p.out.String(), want); i >= 0 {
			skipped := string(p.out.Next(i))
			p.out.Next(len(want))
			p.mu.Unlock()
			return skipped
		}
		p.mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	p.mu.Lock()
	got := p.out.String()
	p.mu.Unlock()
	p.t.Fatalf("timeout waiting for %q; pending output:\n%s", want, got)
	return ""
}

// TestReefEditorEndToEnd drives the default (reeflective) editor through
// the behaviors the editor swap must preserve: eval, multiline units with
// classifier-driven acceptance, ^C recovery, ^Z inertness at the prompt,
// and ^D exit with the last command's status.
func TestReefEditorEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)

	p.waitFor("Ctrl+D to quit") // banner
	p.waitFor("grsh ")          // first prompt

	// Go eval round-trip. (Bare `x + 1` is deliberately shell by the
	// classifier's rules — Go usage needs a selector/assign/call shape.)
	p.send("x := 41\r")
	p.waitFor("grsh ")
	p.send("fmt.Println(x + 1)\r")
	p.waitFor("42")
	p.waitFor("grsh ")

	// NOTE on markers: every assertion below waits for output only EVAL
	// can produce. Keystroke echo (and reeflective's full-buffer repaints)
	// replay the typed source many times, so expected strings are built
	// by concatenation — the contiguous result never appears in the echo.

	// Multiline unit: Enter inside an open func must continue in-buffer.
	// The construct-breadcrumb hint below the input proves AcceptMultiline
	// consulted the classifier and the unit is pending.
	p.send("func hi() string {\r")
	p.waitFor("… func hi")
	p.send("return \"yo-\" + \"ho\"\r")
	p.send("}\r")
	p.send("fmt.Println(hi())\r")
	p.waitFor("yo-ho")

	// Shell leg still works through the same editor (external command;
	// %s formatting keeps the result out of the echo).
	p.send("printf 'sh%s\\n' ell-ok\r")
	p.waitFor("shell-ok")

	// ^C mid-line drops the input; the shell must survive and keep
	// evaluating — and the dropped text must NOT execute.
	p.send("echo doomed")
	p.send("\x03")
	p.send("fmt.Println(\"al\" + \"ive\")\r")
	p.waitFor("alive")

	// ^Z at the prompt is inert (bound to abort): no parent SIGTSTP, no
	// literal SUB byte in the buffer.
	p.send("\x1a")
	p.send("fmt.Println(\"after\" + \"-tstp\")\r")
	p.waitFor("after-tstp")

	// Unicode / wide runes through the editor and eval.
	p.send("wide := \"héllo — 世\" + \"界\"\r")
	p.send("fmt.Println(wide)\r")
	p.waitFor("héllo — 世界")

	// ^D on an empty line exits with the last status (0 here).
	p.send("true\r")
	p.waitFor("grsh ")
	p.send("\x04")

	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("grsh exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("grsh did not exit on ^D")
	}
}

// TestReefProbeKeepsTypedKeysEndToEnd is N-082: a key that arrived in the same
// read as the answer to the editor's cursor probe was thrown away with it, so
// typing quickly turned `failed` into `faied`.
//
//	terminal writes   l ESC[1;1R          one read() returns both
//	v1.3.0            answer used, `l` discarded
//	since             answer used, `l` queued as input
//
// The bug and its fix are both in the line editor (GetCursorPos), which is
// internal/readline, a copy of reeflective/readline. Its own test calls the
// probe alone; this one says that a line typed at the real prompt survives.
//
// The answers claim row 1, column 1, which is not where the prompt is, so the
// screen is not worth asserting on. What was EVALUATED is, and it is the thing
// a lost key changes.
func TestReefProbeKeepsTypedKeysEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	// An empty inputrc in place of the harness's, which turns the probe off.
	// Cmd.Env keeps the last value of a repeated key, so this one lands.
	inputrc := filepath.Join(t.TempDir(), "inputrc")
	if err := os.WriteFile(inputrc, nil, 0o644); err != nil {
		t.Fatalf("write inputrc: %v", err)
	}
	p := startShell(t, "INPUTRC="+inputrc)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// The result is split by %s so that the echo of the typed line can never
	// be mistaken for it.
	p.typeWithProbes("printf 'all%s\\n' -keys-kept\r")
	p.waitFor("all-keys-kept")

	// Every key went out with an answer. Without this, a shell that stopped
	// probing would pass while testing nothing.
	p.writeMu.Lock()
	left := string(p.withProbe)
	p.writeMu.Unlock()
	if left != "" {
		t.Errorf("keys never sent, the shell stopped probing: %q", left)
	}
}

// TestReefSplitProbeAnswerEndToEnd is N-085: an answer to the cursor probe that
// arrived over two reads matched in neither, so the editor queued both halves
// as typed keys and waited for good for an answer it had already been sent.
//
//	terminal writes   ESC[1;   (pause)   1R      two read()s, half in each
//	before            both queued as keys, the prompt stops
//	since             the first half is held and matched with the second
//
// The fix is GetCursorPos in internal/readline. Its own test pins every cut and
// what stays queued; this one says that the real prompt goes on.
func TestReefSplitProbeAnswerEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	inputrc := filepath.Join(t.TempDir(), "inputrc")
	if err := os.WriteFile(inputrc, nil, 0o644); err != nil {
		t.Fatalf("write inputrc: %v", err)
	}
	p := startShell(t, "INPUTRC="+inputrc)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	p.writeMu.Lock()
	p.splitProbe = 1
	p.writeMu.Unlock()

	// One key per split answer, so that every repaint of the line meets one.
	p.typeWithProbes("printf 'pro%s\\n' mpt-alive\r")
	p.waitFor("prompt-alive")

	// The shell has to have probed at least once per cut for this to mean
	// anything.
	p.writeMu.Lock()
	sent := p.splitProbe - 1
	p.writeMu.Unlock()
	if sent < 5 {
		t.Errorf("only %d split answers were sent, want one for each cut", sent)
	}
}

// TestReefKeyArgumentKeepsKeysEndToEnd is N-086: a command that reads one more
// key used to take the first key of a new read and discard the rest, and it did
// not see the keys that were already queued.
//
//	Ctrl+V, then `abcd` in one read    kept the `a`
//	Ctrl+V and `abcd` in one read      waited for a key it had been sent
//
// The vi commands that take a character read it the same way.
func TestReefKeyArgumentKeepsKeysEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	// The editor draws the cursor as an underline while a command waits for
	// its key. Seeing it is what makes the next write a new read.
	const waiting = "\x1b[3 q"

	// start opens a prompt in the given editing mode. The probe is off, as in
	// the harness's own inputrc, which this one replaces.
	start := func(t *testing.T, mode string) *ptyShell {
		inputrc := filepath.Join(t.TempDir(), "inputrc")
		conf := "set cursor-position-probe off\nset editing-mode " + mode + "\n"
		if err := os.WriteFile(inputrc, []byte(conf), 0o644); err != nil {
			t.Fatalf("write inputrc: %v", err)
		}
		p := startShell(t, "INPUTRC="+inputrc)
		p.waitFor("Ctrl+D to quit")
		p.waitFor("grsh ")
		return p
	}

	// As above, %s keeps each result out of the echo of its own line.
	t.Run("quoted insert", func(t *testing.T) {
		p := start(t, "emacs")

		p.send("printf 'one%s\\n' -\x16read-kept\r")
		p.waitFor("one-read-kept")

		p.send("printf 'two%s\\n' -\x16")
		p.waitFor(waiting)
		p.send("reads-kept\r")
		p.waitFor("two-reads-kept")
	})

	t.Run("vi find and replace", func(t *testing.T) {
		p := start(t, "vi")

		// Esc goes alone, as a terminal sends it: with a key behind it in the
		// same read it would be Alt and that key. The block cursor says that
		// command mode has it.
		p.send("printf 'one%s\\n' -Xead-kept")
		p.send("\x1b")
		p.waitFor("\x1b[1 q")
		p.send("0fXrr\r")
		p.waitFor("one-read-kept")
	})

	t.Run("vi find and an arrow key", func(t *testing.T) {
		p := start(t, "vi")

		// An arrow key is no character to find. It cancels the find and moves
		// the cursor, and no part of it runs as a command (`C` would cut the rest).
		p.send("printf 'two%s\\n' -aXrow-kept")
		p.send("\x1b")
		p.waitFor("\x1b[1 q")
		p.send("0f-f")
		p.waitFor(waiting)
		p.waitFor(waiting)
		p.send("\x1b[C\x1b[Crr\r")
		p.waitFor("two-arrow-kept")
	})
}

// TestReefFunctionKeyLikeAProbeAnswerEndToEnd is N-089: xterm sends Shift+F3 as
// ESC[1;2R and Ctrl+F3 as ESC[1;5R, which have the form of an answer to the
// cursor probe. The key reader took one for an answer with no probe waiting,
// sent it on a channel that nobody reads, and blocked for good. The prompt
// stopped, and Ctrl+C did not bring it back.
//
//	terminal writes   ESC[1;2R            the prompt is idle, no probe asked
//	before            taken for an answer, the read blocks
//	since             a key, dispatched like any other
//
// It is checked with the probe off, as the fault was found, and on, where the
// prompt probes before each repaint but is idle when the key comes.
func TestReefFunctionKeyLikeAProbeAnswerEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	const shiftF3, ctrlF3 = "\x1b[1;2R", "\x1b[1;5R"

	for _, probe := range []string{"off", "on"} {
		t.Run("probe "+probe, func(t *testing.T) {
			inputrc := filepath.Join(t.TempDir(), "inputrc")
			conf := "set cursor-position-probe " + probe + "\n"
			if err := os.WriteFile(inputrc, []byte(conf), 0o644); err != nil {
				t.Fatalf("write inputrc: %v", err)
			}
			p := startShell(t, "INPUTRC="+inputrc)
			p.waitFor("Ctrl+D to quit")
			p.waitFor("grsh ")

			// Each key goes in a read of its own, once the line before it is
			// drawn: drawn means the probe for that repaint has its answer.
			// Neither key is bound, and what an unbound key leaves in the line
			// is TestReefUnboundFunctionKeyEndToEnd's business (N-094), so
			// only the start of the result is matched. %s keeps it out of the
			// echo of the line.
			p.send("printf 'f3%s\\n' -alive")
			p.waitFor("-alive")
			p.send(shiftF3)
			time.Sleep(100 * time.Millisecond)
			p.send(ctrlF3)
			time.Sleep(100 * time.Millisecond)
			p.send("\r")
			p.waitFor("f3-alive")

			// The prompt is back, and takes a line.
			p.waitFor("grsh ")
			p.send("printf 'still%s\\n' -here\r")
			p.waitFor("still-here")
		})
	}
}

// TestReefViLineStartsInInsertModeEndToEnd is N-092: a line accepted from vi
// command mode left the next prompt in command mode, so the next line typed
// there ran as commands. In bash each prompt starts in insert mode.
//
//	Esc, Enter       the line runs from command mode
//	before           the next prompt is in command mode, and `p` puts
//	since            the next prompt is in insert mode, and `p` is a p
func TestReefViLineStartsInInsertModeEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	inputrc := filepath.Join(t.TempDir(), "inputrc")
	conf := "set cursor-position-probe off\nset editing-mode vi\n"
	if err := os.WriteFile(inputrc, []byte(conf), 0o644); err != nil {
		t.Fatalf("write inputrc: %v", err)
	}
	p := startShell(t, "INPUTRC="+inputrc)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// Esc goes alone, and the block cursor says command mode has it.
	p.send("printf 'one%s\\n' -from-command-mode")
	p.send("\x1b")
	p.waitFor("\x1b[1 q")
	p.send("\r")
	p.waitFor("one-from-command-mode")

	// The next prompt draws the insert-mode cursor, and a line typed at it
	// is text. %s keeps the result out of the echo of the line.
	p.waitFor("grsh ")
	p.waitFor("\x1b[5 q")
	p.send("printf 'two%s\\n' -typed-as-text\r")
	p.waitFor("two-typed-as-text")
}

// TestReefQuotedInsertPutsTheCharacterEndToEnd is N-090: Ctrl+V Ctrl+A put the
// two characters ^A in the line, so a command got a caret and a letter where
// bash gives it the control character. od shows the bytes the command got.
func TestReefQuotedInsertPutsTheCharacterEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// The line draws the character as ^A (the editor's display test checks
	// that), and the command gets 0x01 between X (58) and Y (59). tr squeezes
	// the spaces, of which od puts more than one between bytes on macOS.
	p.send("printf %s 'X\x16\x01Y' | od -An -tx1 | tr -s ' '\r")
	p.waitFor("58 01 59")
}

// TestReefMacroKeysGoFirstEndToEnd is N-093: the keys of a macro had a queue of
// their own, behind the keys typed and not yet used. A key typed in the same
// read as the one that ran the macro went first, and so did the rest of a
// macro that ran another one.
//
//	Ctrl+X m z in one read, Ctrl+X m is "hello"    before zhello, since helloz
//	Ctrl+X n is "a", Ctrl+X m, "b"                 before abhello, since ahellob
func TestReefMacroKeysGoFirstEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	inputrc := filepath.Join(t.TempDir(), "inputrc")
	conf := "set cursor-position-probe off\n" +
		"\"\\C-xm\": \"hello\"\n" +
		"\"\\C-xn\": \"a\\C-xmb\"\n"
	if err := os.WriteFile(inputrc, []byte(conf), 0o644); err != nil {
		t.Fatalf("write inputrc: %v", err)
	}
	p := startShell(t, "INPUTRC="+inputrc)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// The result is printed in brackets, which the echo of the line never
	// has right after a word.
	p.send("printf '[%s]\\n' \x18mz\r")
	p.waitFor("[helloz]")

	p.waitFor("grsh ")
	p.send("printf '[%s]\\n' \x18nz\r")
	p.waitFor("[ahellobz]")

	// The last recorded macro, Ctrl+X e. Recording types its keys too.
	p.waitFor("grsh ")
	p.send("printf '[%s]\\n' \x18(ab\x18)")
	p.waitFor("ab")
	p.send("\x18ez\r")
	p.waitFor("[ababz]")
}

// TestReefUnboundFunctionKeyEndToEnd is N-094: the editor matched a function
// key's sequence while it was the prefix of some bind, and the keys behind
// the first one that was not ran as typed. F5 left ~ in the line. In vi insert
// mode the Esc went to command mode first, where that ~ changed case.
func TestReefUnboundFunctionKeyEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	const f5, f12, shiftF3 = "\x1b[15~", "\x1b[24~", "\x1b[1;2R"

	for _, mode := range []string{"emacs", "vi"} {
		t.Run(mode, func(t *testing.T) {
			inputrc := filepath.Join(t.TempDir(), "inputrc")
			conf := "set cursor-position-probe off\nset editing-mode " + mode + "\n"
			if err := os.WriteFile(inputrc, []byte(conf), 0o644); err != nil {
				t.Fatalf("write inputrc: %v", err)
			}
			p := startShell(t, "INPUTRC="+inputrc)
			p.waitFor("Ctrl+D to quit")
			p.waitFor("grsh ")

			// One key per read, as a terminal sends them, each once the line
			// before it is drawn. The brackets keep the result apart from the
			// echo of the line.
			p.send("printf '[%s]\\n' ab")
			p.waitFor("ab")
			for _, key := range []string{f5, f12, shiftF3} {
				p.send(key)
				time.Sleep(100 * time.Millisecond)
			}
			p.send("cd\r")
			p.waitFor("[abcd]")
		})
	}
}

// TestReefDeleteHomeAndEndEndToEnd is N-096: in grsh's default emacs mode,
// Delete (ESC[3~) and Home and End in their ~ forms (ESC[1~, ESC[4~) did
// nothing, because no bind had them.
func TestReefDeleteHomeAndEndEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// One key per read, each once the line before it is drawn. The line is
	// typed without its first letter, which Home then goes back for; End
	// comes back to finish it. Delete takes out the x left before the end.
	keys := []string{
		"rintf '[%s]\\n' abxc",
		"\x1b[1~", "p",
		"\x1b[4~", "\x1b[D\x1b[D", "\x1b[3~",
		"\x1b[4~", "d\r",
	}
	for _, key := range keys {
		p.send(key)
		time.Sleep(100 * time.Millisecond)
	}
	p.waitFor("[abcd]")
}

// TestReefViRepeatFindEndToEnd is N-095: vi's ; and , read a character to find,
// as f does, where they should repeat the last find. `0fb;x` on abcabc left
// the line as it was (; took x as its character). It deletes the second b.
func TestReefViRepeatFindEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	inputrc := filepath.Join(t.TempDir(), "inputrc")
	conf := "set cursor-position-probe off\nset editing-mode vi\n"
	if err := os.WriteFile(inputrc, []byte(conf), 0o644); err != nil {
		t.Fatalf("write inputrc: %v", err)
	}
	p := startShell(t, "INPUTRC="+inputrc)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// Esc goes alone, and the block cursor says command mode has it. Then
	// f, ; and , from the start of the last word: , comes back to the b
	// that ; left behind, so the x takes the second b of abcabc.
	p.send("printf '[%s]\\n' abcabcabc")
	p.send("\x1b")
	p.waitFor("\x1b[1 q")
	p.send("Bfb;;,x\r")
	p.waitFor("[abcacabc]")
}

// TestReefHighlightAndIndentEndToEnd drives the Round 2 display features
// through a real pty: syntax-highlight SGR sequences in the repaint
// stream (color is live — the pty makes colorEnabled true), auto-indent
// seeding real spaces into the buffer, and the electric } dedent. The
// buffer-content assertions read the persisted unit store: what was
// EVALUATED (indent included) is exactly what Append wrote.
func TestReefHighlightAndIndentEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// A resolvable command paints green in the input line repaint.
	p.send("true")
	p.waitFor("\x1b[32mtrue")
	p.send("\r")
	p.waitFor("grsh ")

	// An unresolvable one paints red; ^C drops it unrun.
	p.send("qzqxjw")
	p.waitFor("\x1b[31mqzqxjw")
	p.send("\x03")
	p.waitFor("grsh ")

	// Go literals: the number takes the numeric color in the repaint.
	p.send("n := 41")
	p.waitFor("\x1b[36m41")
	p.send("\r")
	p.waitFor("grsh ")

	// Auto-indent + electric brace, proven through evaluation and the
	// persisted unit: Enter after { seeds two real spaces, the typed }
	// dedents back to column 0, and the unit still evaluates.
	p.send("func hi() string {\r")
	// The continuation gutter, dim, right-aligned into the prompt's width and
	// painted in the blank indent the engine leaves before the code. Asserted
	// BEFORE the breadcrumb because both live in the same frame, gutter first:
	// waiting for the breadcrumb would consume past it (waitFor's offset only
	// moves forward), and no further frame arrives until the next keystroke.
	p.waitFor("\x1b[2m... \x1b[0m")
	p.waitFor("… func hi") // pending-unit breadcrumb: multiline mode is on
	p.send("return \"in\" + \"dent\"\r")
	p.send("}")
	// Three rows deep, the mark is on EVERY continuation row: the engine
	// paints its own column glyph above the last row, so the secondary
	// callback repaints those rows — mark, CRLF, mark — over it.
	p.waitFor("\x1b[2m... \x1b[0m\r\x1b[1B")
	p.send("\r")
	p.send("fmt.Println(hi())\r")
	p.waitFor("indent")
	p.waitFor("grsh ") // back at the prompt: raw mode owns the tty again, so ^D below reaches readline

	// The unit store escapes newlines as literal \n, one unit per line.
	units, err := os.ReadFile(filepath.Join(p.home, ".grsh_units"))
	if err != nil {
		t.Fatalf("read unit store: %v", err)
	}
	want := `func hi() string {\n  return "in" + "dent"\n}`
	if !strings.Contains(string(units), want) {
		t.Fatalf("persisted unit lacks seeded indent + dedented brace:\nwant %q in:\n%s", want, units)
	}

	p.send("\x04")
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("grsh exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		p.mu.Lock()
		pending := p.out.String()
		p.mu.Unlock()
		t.Fatalf("grsh did not exit on ^D; pending output:\n%q", pending)
	}
}

// TestReefGhostTextEndToEnd drives fish-style ghost text through a real
// pty: a unit run at one prompt must be offered, dimmed, as an inline
// suggestion when its prefix is retyped at the next one, and ^F must
// accept it into the buffer so Enter runs the WHOLE command.
//
// The `%s` split in the seeded command is deliberate: keystroke echo and
// the editor's full-buffer repaints replay the typed source constantly, so
// only real evaluation can produce the contiguous string "ghost-seed".
func TestReefGhostTextEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	const seed = `printf 'gho%s\n' st-seed`
	p.send(seed + "\r")
	p.waitFor("ghost-seed") // ran, and the loop appended it to the unit store
	p.waitFor("grsh ")

	// Retype a prefix: the remainder is painted after the cursor in the
	// library's suggestion color (dim + 256-color grey 242), unhighlighted.
	const prefix = "printf 'gho"
	p.send(prefix)
	p.waitFor("\x1b[38;05;242m" + strings.TrimPrefix(seed, prefix))

	// ^F (forward-char at the end of the line) accepts the whole ghost.
	p.send("\x06\r")
	p.waitFor("ghost-seed")
	p.waitFor("grsh ")

	p.send("\x04")
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("grsh exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		p.mu.Lock()
		pending := p.out.String()
		p.mu.Unlock()
		t.Fatalf("grsh did not exit on ^D; pending output:\n%q", pending)
	}
}

// TestReefHintLineEndToEnd drives the hint lane through a real pty: typing a
// registry symbol must print its reflected signature under the input, and an
// alias name must print its expansion — both dimmed, both without touching
// the buffer (Enter still runs exactly what was typed).
//
// Going through a pty is what proves the lane is real: the hint is painted
// BELOW the input line, so the display engine has to reserve a row for it and
// walk back up, and a hint that broke that math would corrupt the prompt
// rather than merely look wrong.
func TestReefHintLineEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("Ctrl+D to quit")
	p.waitFor("grsh ")

	// Signature help: dim (\x1b[2m), reflected from the registry, appearing
	// while the call is still open.
	p.send("fmt.Println(strings.ToUpper(")
	p.waitFor("\x1b[2mstrings.ToUpper(string) string")

	// The hint is display-only: finishing the call runs it unchanged.
	p.send(`"hi"))` + "\r")
	p.waitFor("HI")
	p.waitFor("grsh ")

	// Alias expansion, on the shell side of the same lane.
	p.send("alias gsay='printf'\r")
	p.waitFor("grsh ")
	p.send("gsay")
	p.waitFor("\x1b[2mgsay → printf")

	p.send(" 'ali%s\\n' as-ran\r")
	p.waitFor("alias-ran")
	p.waitFor("grsh ")

	p.send("\x04")
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("grsh exited with error: %v", err)
		}
	case <-time.After(10 * time.Second):
		p.mu.Lock()
		pending := p.out.String()
		p.mu.Unlock()
		t.Fatalf("grsh did not exit on ^D; pending output:\n%q", pending)
	}
}

// TestReefEditorNonzeroExitStatus checks the ^D exit code carries the
// last command's status, matching script semantics.
func TestReefEditorNonzeroExitStatus(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("grsh ")
	p.send("false\r")
	p.waitFor("[1]") // prompt flags the failed status
	p.send("exit\r")

	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		var xe *exec.ExitError
		if err == nil {
			t.Fatal("expected nonzero exit status")
		} else if !errors.As(err, &xe) || xe.ExitCode() != 1 {
			t.Fatalf("want exit 1, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("grsh did not exit")
	}
}

// TestCtrlCStopsEvaluationEndToEnd presses the real key on a real
// terminal. The runner's interrupt tests cover the mechanism through the
// embedding API's Interrupt(); what only a pty can show is that the
// KEYSTROKE reaches it, by the two different routes it takes:
//
//	no child running     the shell is the terminal's foreground group, the
//	                     kernel sends it SIGINT, and the REPL's signal
//	                     goroutine raises the request
//	a job-controlled     the CHILD's group owns the terminal, so the shell
//	child running        gets no signal at all -- it learns of the key
//	                     from the child's wait status
//
// Each phase would previously have hung this test: `for {}` until the
// 100M-iteration cap (~25s, past waitFor's deadline), and the loop of
// sleeps for one Ctrl+C per iteration.
func TestCtrlCStopsEvaluationEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("grsh ")

	// Markers are built by concatenation so the echo of the typed source
	// can never satisfy a waitFor meant for evaluated output.

	// Route 1: pure Go, no child. The loop announces itself so the key is
	// provably sent while it is spinning.
	p.send("fmt.Println(\"spin\" + \"ning\")\r")
	p.waitFor("spinning")
	p.waitFor("grsh ")
	p.send("for { }\r")
	time.Sleep(300 * time.Millisecond) // let the loop start; nothing to wait on
	p.send("\x03")
	p.waitFor("[130]") // back at a prompt, flagged as interrupted

	// Route 2: a loop of job-controlled commands. One Ctrl+C must end the
	// LOOP, not just the sleep it lands on. Each iteration prints, so a
	// loop that carried on would show a second mark.
	//
	// Sent as a multi-line unit: a shell command inside a Go block has to
	// sit on a line of its own (the classifier works per line).
	p.send("for i := 0; i < 20; i++ {\r")
	p.send("fmt.Println(\"it\" + \"er\", i)\r")
	p.send("sleep 5\r")
	p.send("}\r")
	p.waitFor("iter 0")
	time.Sleep(200 * time.Millisecond) // the sleep is now the foreground job
	p.send("\x03")
	p.waitFor("[130]")

	// The shell survived both and still evaluates; and iteration 1 never
	// started, which is the whole point of route 2.
	p.send("fmt.Println(\"still\" + \"-here\")\r")
	p.waitFor("still-here")
	p.mu.Lock()
	tail := p.out.String()
	p.mu.Unlock()
	if strings.Contains(tail, "iter 1") {
		t.Errorf("the loop ran another iteration after Ctrl+C:\n%s", tail)
	}

	// An interrupt that found nothing left to cancel must not cancel the
	// next unit: a single killed command, then an ordinary one.
	p.send("sleep 5\r")
	time.Sleep(300 * time.Millisecond)
	p.send("\x03")
	p.waitFor("[130]")
	p.send("fmt.Println(\"not\" + \"-cancelled\")\r")
	p.waitFor("not-cancelled")
}

// TestReadLineEndToEnd drives readLine (N-059) on a real terminal, the
// one place its prompt is shown and the place Ctrl+C matters. The editor
// has handed the terminal back in cooked mode by the time Go code runs,
// so the typed line echoes and arrives whole at Enter. Ctrl+C at the
// prompt must end the wait (select, not a blocked read) and abandon the
// rest of the unit, and the shell must read its next line normally.
func TestReadLineEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("grsh ")

	// Markers are concatenated so the echo of the typed source never
	// matches a waitFor meant for evaluated output.
	p.send("name, err := readLine(\"Who\" + \"? \")\r")
	p.waitFor("Who? ")
	p.send("bob\r")
	p.waitFor("grsh ")
	p.send("fmt.Println(\"hi-\" + name, err)\r")
	p.waitFor("hi-bob <nil>")
	p.waitFor("grsh ")

	p.send("x, _ := readLine(\"Wait\" + \"ing: \"); fmt.Println(\"after\" + \"-read\")\r")
	p.waitFor("Waiting: ")
	time.Sleep(200 * time.Millisecond) // the wait is now in select
	p.send("\x03")
	if between := p.waitPast("[130]"); strings.Contains(between, "after-read") {
		t.Errorf("the unit carried on after Ctrl+C at readLine:\n%s", between)
	}

	p.send("fmt.Println(\"still\" + \"-here\")\r")
	p.waitFor("still-here")
}

// TestReefExplainHintEndToEnd covers the wiring the unit tests cannot: that
// --explain, parsed in main, reaches the hinter the display engine calls.
// Everything in between — Options.Explain, Session.Explaining, newHinter —
// is a chain of plumbing that each unit test sees only one link of.
//
// It types without pressing Enter, which is the whole point of the lane:
// the verdict is there before the line runs.
func TestReefExplainHintEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("pty end-to-end test")
	}
	p := startShellArgs(t, []string{"--explain"})
	p.waitFor("type exit or Ctrl+D to quit")

	p.send("ls -la")
	p.waitFor("shell · rule=default")

	// The same buffer, one keyword later, is read as Go — and the lane
	// tracks it live rather than reporting the line that already ran.
	p.send("\x03") // ^C: drop the line, reprompt
	p.send("for i := range 3 {")
	p.waitFor("go · rule=keyword")

	p.send("\x03")
	p.send("\x04") // ^D on an empty line: exit
	if err := p.cmd.Wait(); err != nil {
		t.Fatalf("exit: %v", err)
	}
}

// TestTutorEndToEnd drives `grsh tutor` through the real binary on a real
// pty — the proof that the interceptor seam, the output tee, the
// verifiers and the embedded content work together at an actual prompt
// rather than only in unit tests. It walks chapter 1 whole: a miss (which
// must NOT advance), then all eight correct answers, then the completion
// banner and a clean exit without the user typing anything to leave.
func TestTutorEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShellArgs(t, []string{"tutor"})

	p.waitFor("grsh tutor")              // intro
	p.waitFor("It's just a shell")       // chapter 1's title in the panel rule
	p.waitFor("Start by looking around") // step 1 task
	p.waitFor("grsh ")                   // the real prompt, not a simulation

	// A wrong answer is graded as a miss and the step must NOT advance:
	// the shell really ran the command, it just isn't the exercise.
	p.send("printf 'good%s\\n' bye\r")
	p.waitFor("goodbye")   // the user's command really ran
	p.waitFor("not quite") // ...and was graded a miss

	p.send("ls\r")
	p.waitFor("nice")       // step 1 passes
	p.waitFor("Count them") // step 2's panel follows immediately

	p.send("grep -c 500 access.log\r")
	p.waitFor("17")
	p.waitFor("nice")
	p.waitFor("with a pipe")

	p.send("ls *.go | wc -l\r")
	p.waitFor("nice")
	p.waitFor("at any depth")

	// ** walks notes/ and notes/archive/ alike: 3 files, not the 2 a
	// single-level star would find.
	p.send("ls notes/**/*.md | wc -l\r")
	p.waitFor("nice")
	p.waitFor("errs.txt")

	p.send("grep 500 access.log > errs.txt\r")
	p.waitFor("nice")
	p.waitFor("typing the name twice")

	// The brace list is graded by the file it made, so the expansion has
	// to have really happened before cp ran.
	p.send("cp access.log{,.bak}\r")
	p.waitFor("nice")
	p.waitFor("short-circuit")

	p.send("test -f access.log && echo found\r")
	p.waitFor("found")
	p.waitFor("nice")
	p.waitFor("Single quotes")

	// The last step's fixture data is graded byte for byte (output-exact),
	// which is what makes a deterministic playground load-bearing.
	p.send("awk '{print $1}' access.log | head -1\r")
	p.waitFor("10.0.0.1")
	p.waitFor("nice")

	// A finished chapter does NOT end the session while there is a next
	// one: the outro names an action, so the prompt stays open to take it.
	p.waitFor("Chapter 1 of 8 complete.")
	p.waitFor("2. Two languages, one prompt")

	// :next is the Phase-4 seam — a chapter switch is a teardown and a
	// rebuild (new playground, new session, new editor), and only a real
	// pty can prove the second chapter is as live as the first.
	p.send(":next\r")
	p.waitFor("Fresh playground:")
	p.waitFor("Two languages, one prompt") // chapter 2's own panel rule
	p.waitFor("Rule 9")

	// The rebuilt session really works, and it was built the way chapter
	// 2 asked: `explain: on` in its front matter means the hint lane
	// names the verdict and the rule for the line being typed, BEFORE
	// Enter — which is the chapter's whole lesson, since it grades the
	// classification rules one at a time.
	p.send("wc -l access.log")
	p.waitFor("shell · rule=default")
	p.send("\r")
	p.waitFor("120")
	p.waitFor("nice")

	p.send(":quit\r")
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("tutor exited with %v, want 0", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tutor did not exit after :quit")
	}
}

// TestTutorResumesEndToEnd is the Phase-4 resume path, and it needs two
// processes to mean anything: the record is written by one `grsh tutor`
// and read by the next, through ~/.grsh_tutor.db in a shared $HOME.
//
// $HOME is overridden rather than the harness's own temp home reused,
// because each shell gets a fresh one — which is exactly the isolation
// that makes every other pty test independent, and exactly what a resume
// test must undo. Cmd.Env keeps the LAST value of a repeated key, so the
// override lands.
func TestTutorResumesEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	home := t.TempDir()

	first := startShellArgs(t, []string{"tutor"}, "HOME="+home)
	first.waitFor("Start by looking around")
	first.send("ls\r")
	first.waitFor("nice")
	first.waitFor("Count them") // step 2's panel: this is the saved place
	first.send(":quit\r")
	first.waitFor("your place is saved")
	if _, err := first.cmd.Process.Wait(); err != nil {
		t.Fatalf("first tutor: %v", err)
	}

	// A bare `grsh tutor` carries on rather than starting over: same
	// chapter, and the step the student had reached.
	second := startShellArgs(t, []string{"tutor"}, "HOME="+home)
	second.waitFor("Resuming at chapter 1 (It's just a shell), step 2")
	second.waitFor("Count them")
	second.send(":quit\r")
	second.waitFor("your place is saved")
}

// TestTutorMetaCommandsEndToEnd is the Phase-2 counterpart: it proves the
// Command hook, the sandbox, and :quit work through the real binary on a
// real pty — the three things a unit test can only approximate, since
// each depends on the loop, the process cwd, or the exit path.
func TestTutorMetaCommandsEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShellArgs(t, []string{"tutor"})

	p.waitFor("Playground:")       // the intro names the throwaway dir
	p.waitFor("It's just a shell") // chapter 1's panel
	p.waitFor("grsh ")

	// The prompt really is inside the playground: `ls *.go` finds the
	// fixtures, which is what makes "count the Go files" a gradable step
	// rather than a lottery in the user's home directory.
	p.send("ls *.go\r")
	p.waitFor("util.go")

	// A colon line is claimed by the tutor: it never reaches the shell,
	// so there is no "command not found" and no status change.
	p.send(":hint\r")
	p.waitFor("hint:")

	p.send(":skip\r")
	p.waitFor("skipped")
	p.waitFor("Count them") // step 2's panel follows immediately

	p.send(":quit\r")
	p.waitFor("your place is saved")

	// :quit ends the loop itself, at exit code 0 — leaving a tutorial is
	// a choice, not a failure.
	done := make(chan error, 1)
	go func() { done <- p.cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("tutor exited with %v, want 0", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("tutor did not exit after :quit")
	}
}

// TestReefCompletesAFilenameWithASpace (N-023): Tab through the real
// editor inserts a completion once, and a completed filename is
// inserted as ONE shell word. The editor finds the word being completed by
// splitting on blanks, which knows nothing of `\ `, so this is checked
// through the real editor rather than through completer.matches alone --
// both the first completion and one continued from inside an escaped word.
func TestReefCompletesAFilenameWithASpace(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "my file.txt"), []byte("spa"+"ced-ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plainname.txt"), []byte("pla"+"in-ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := startShell(t)
	p.waitFor("grsh ")
	p.send("cd " + dir + "\r")
	p.waitFor("grsh ")

	// The plain case first: every Tab completion in this editor used to
	// insert the typed word twice (`cat plai` -> `plaiplainname.txt`).
	p.send("cat plai\t")
	time.Sleep(300 * time.Millisecond)
	p.send("\r")
	p.waitFor("plain-ok")
	p.waitFor("grsh ")

	p.send("cat my\t")
	time.Sleep(300 * time.Millisecond) // let the completion land before Enter
	p.send("\r")
	p.waitFor("spaced-ok")
	p.waitFor("grsh ")

	p.send("cat my\\ f\t")
	time.Sleep(300 * time.Millisecond)
	p.send("\r")
	p.waitFor("spaced-ok")
}

// TestBuiltinStageJobControlEndToEnd covers the runner unit tests cannot
// reach: the interactive one, with a real terminal (N-047). A builtin
// stage has finished before the processes start (shellexec/stage.go), so
// the first EXTERNAL stage leads the group and takes the terminal. If it
// did not, ^Z would land on grsh itself instead of the job, and nothing
// after it would answer.
func TestBuiltinStageJobControlEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and drives a pty")
	}
	p := startShell(t)
	p.waitFor("grsh ")

	// A listing builtin into a process, through the classifier and the
	// job-control runner. The typed line is lowercase; only the output
	// can be upper.
	p.send("echo abc-def\r")
	p.waitFor("grsh ")
	p.send("history | tr a-z A-Z\r")
	p.waitFor("ECHO ABC-DEF")
	p.waitFor("grsh ")
	// `type NAME | ...` is the builtin, not a Go declaration.
	p.send("type ls | tr a-z A-Z\r")
	p.waitFor("LS IS /")
	p.waitFor("grsh ")

	// ^Z suspends the external stage; the builtin stage is long done.
	p.send("echo x | sleep 2\r")
	time.Sleep(400 * time.Millisecond) // sleep is now the foreground group
	p.send("\x1a")
	p.waitFor("Stopped    echo x | sleep 2")
	p.waitFor("grsh ")
	p.send("jobs\r")
	p.waitFor("[1]  Stopped")
	p.waitFor("grsh ")
	// fg resumes it with the terminal and collects it; the shell answers
	// afterwards, which it could not if the job had never let go.
	p.send("fg\r")
	p.waitFor("echo x | sleep 2")
	p.waitFor("grsh ")
	p.send("fmt.Println(\"after\" + \"-fg\")\r")
	p.waitFor("after-fg")
	p.waitFor("grsh ")

	// A suspended command is named as it was written, like a background job: one
	// command, and a pipeline, which get there by different ways (N-105).
	for _, line := range []string{"A='x y' command sleep 5 2> /dev/null", "echo 'a  b' | command sleep 5 > /dev/null"} {
		p.send(line + "\r")
		time.Sleep(400 * time.Millisecond)
		p.send("\x1a")
		p.waitFor("Stopped    " + line)
		p.waitFor("grsh ")
		p.send("kill %1; wait %1\r")
		p.waitFor("grsh ")
	}
}
