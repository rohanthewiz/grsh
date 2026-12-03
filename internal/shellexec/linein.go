package shellexec

import (
	"bytes"
	"io"
	"os"
	"time"

	"github.com/rohanthewiz/serr"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Reading a line of the shell's stdin from Go: the readLine helper, and
// the reason grsh has no `read` builtin (N-059).
//
// bash's `read x` sets a shell variable. grsh has one variable model --
// Go variables plus the environment -- so a command that assigns from
// the shell leg would need a third path into the Go scope, and the
// classifier would have to treat `read x` as declaring x. A function
// gives the same thing in the language that already owns variables:
//
//	name, err := readLine("Name: ")       bash: read -p "Name: " name
//	x := $(cmd)                            bash: cmd | read x
//	for _, l := range lines($(cmd)) {...}  bash: cmd | while read l; ...
//
// THE ONE RULE: TAKE ONE LINE, NOT ONE BUFFER. A script mixes Go and
// commands that share stdin:
//
//	first, _ := readLine()
//	cat                       # must see the second line onward
//
// so readLine may not consume a byte past the newline. A bufio.Reader
// would read ahead, and that input would be lost to cat. bash has the
// same problem and the same two answers, picked by what stdin is:
//
//	stdin is            how a line is read
//	─────────────────   ───────────────────────────────────────────────
//	a regular file      a chunk, then lseek back over what followed the
//	                    newline (the offset is shared with every child
//	                    holding the fd, so cat resumes right after it)
//	a pipe, tty, ...    one byte per read(2): nothing can be given back
//	any other Reader    one byte per Read (an embedder's io.Reader)
//
// One byte per read is a syscall per byte, which is nothing at a
// keyboard and about a microsecond a byte from a pipe. Bulk input
// belongs to lines(readFile(p)) or lines($(cmd)), which LANGUAGE.md
// points to.
//
// INTERRUPTS. A blocked read(2) is one statement the evaluator cannot
// get past, so Ctrl+C at a prompt would do nothing until Enter (the gap
// N-001 left for blocking registry calls). For a file descriptor the
// wait is a select(2) with a short timeout, re-checking the interrupt
// request between rounds, and the byte is read only once select says
// it is there. select, not poll: macOS's poll(2) does not support
// devices, and a terminal is the case that matters most. An io.Reader
// that is not a file cannot be waited on this way, so a read on one is
// not interruptible. The embedded default (EOFStdin) never blocks.
//
// The request is LEFT PENDING, not taken (compare State.Sleep). readLine
// returns two values, and `line, _ := readLine()` would otherwise
// swallow the Ctrl+C. Left pending, it is taken at the next statement
// and abandons the unit, as an interrupt anywhere else does, with the
// script's defers run on the way out.
//
// THE PROMPT goes to stderr, and only when stdin is a terminal. That is
// bash's `read -p` rule: a script fed from a pipe or a file prints no
// prompts into its output.

// readLineWait is how long one select(2) waits before the interrupt
// request is checked again: the worst-case delay between Ctrl+C and the
// prompt giving up. Waking ten times a second while idle costs nothing
// measurable.
const readLineWait = 100 * time.Millisecond

// errEndOfInput is what readLine returns once stdin has no more lines.
// It unwraps to io.EOF so a Go embedder can test it with errors.Is. The
// script-facing text names the helper, because a bare "EOF" aborting a
// script reads like an internal failure.
var errEndOfInput error = endOfInput{}

type endOfInput struct{}

func (endOfInput) Error() string { return "readLine: end of input" }
func (endOfInput) Unwrap() error { return io.EOF }

// ReadLine reads one line from the session's stdin, without the newline
// (or a "\r\n"). Rules for the last line and end of input follow
// bufio.Scanner: a final line with no newline is returned with a nil
// error, and the call after it returns "" and an error that unwraps to
// io.EOF. So `for { l, err := readLine(); if err != nil { break } ... }`
// sees every line. A pending interrupt request makes it return
// ErrInterrupted and is left pending (see the file comment).
func (st *State) ReadLine(stdio Stdio, prompt string) (string, error) {
	if stdio.In == nil {
		return "", errEndOfInput
	}
	f, ok := stdio.In.(*os.File)
	if !ok {
		return readLineFrom(stdio.In)
	}
	fd := int(f.Fd())
	if prompt != "" && stdio.Err != nil && term.IsTerminal(fd) {
		_, _ = io.WriteString(stdio.Err, prompt)
	}
	if fi, err := f.Stat(); err == nil && fi.Mode().IsRegular() {
		return readLineSeekable(f)
	}
	return st.readLineWaiting(f, fd)
}

// readLineSeekable reads a line from a regular file a chunk at a time and
// seeks back over everything after the newline, so the file offset ends
// just past the line. 512 bytes holds a typical line in one read
// without making a short read cost much.
func readLineSeekable(f *os.File) (string, error) {
	var line []byte
	chunk := make([]byte, 512)
	for {
		n, err := f.Read(chunk)
		if i := bytes.IndexByte(chunk[:n], '\n'); i >= 0 {
			line = append(line, chunk[:i]...)
			if back := n - i - 1; back > 0 {
				if _, serr2 := f.Seek(int64(-back), io.SeekCurrent); serr2 != nil {
					// The line is good, but the bytes after it are now
					// lost to every later reader of stdin. Say so rather
					// than return a line as if nothing happened.
					return "", serr.Wrap(serr2, "op", "readLine")
				}
			}
			return finishLine(line), nil
		}
		line = append(line, chunk[:n]...)
		if err == io.EOF {
			return lastLine(line)
		}
		if err != nil {
			return "", serr.Wrap(err, "op", "readLine")
		}
	}
}

// readLineWaiting reads a line one byte at a time from a descriptor that
// cannot be seeked (a pipe, a terminal, a socket), waiting for each byte
// in select so an interrupt request can end the wait.
func (st *State) readLineWaiting(f *os.File, fd int) (string, error) {
	var line []byte
	var b [1]byte
	for {
		if err := st.waitReadable(fd); err != nil {
			return "", err
		}
		n, err := f.Read(b[:])
		if n == 1 {
			if b[0] == '\n' {
				return finishLine(line), nil
			}
			line = append(line, b[0])
			continue
		}
		if err == io.EOF {
			return lastLine(line)
		}
		if err != nil {
			return "", serr.Wrap(err, "op", "readLine")
		}
	}
}

// waitReadable blocks until fd has a byte to read (or is at EOF, which
// select also reports as readable), checking the interrupt request every
// readLineWait.
//
// A descriptor at or above FD_SETSIZE does not fit an fd_set, so it is
// left to block in read(2): uninterruptible, but correct. Only an
// embedder's own *os.File could get there; the shell's stdin is fd 0.
func (st *State) waitReadable(fd int) error {
	if fd < 0 || fd >= unix.FD_SETSIZE {
		return nil
	}
	for {
		if st.Interrupted() {
			return ErrInterrupted
		}
		var set unix.FdSet
		set.Set(fd)
		tv := unix.NsecToTimeval(readLineWait.Nanoseconds())
		n, err := unix.Select(fd+1, &set, nil, nil, &tv)
		switch {
		case err == unix.EINTR:
			// A signal landed -- SIGINT itself, usually -- so loop round
			// to the interrupt check rather than treat it as a failure.
			continue
		case err != nil:
			return serr.Wrap(err, "op", "readLine")
		case n > 0:
			return nil
		}
	}
}

// readLineFrom reads a line from a Reader that is not a file, one byte
// per Read so that nothing after the newline is consumed.
//
// io.Reader allows (0, nil). A reader that only ever answered that would
// spin here forever, so after enough of them in a row this gives up
// with io.ErrNoProgress, as bufio does.
func readLineFrom(r io.Reader) (string, error) {
	var line []byte
	var b [1]byte
	empty := 0
	for {
		n, err := r.Read(b[:])
		if n == 1 {
			empty = 0
			if b[0] == '\n' {
				return finishLine(line), nil
			}
			line = append(line, b[0])
			continue
		}
		if err == io.EOF {
			return lastLine(line)
		}
		if err != nil {
			return "", serr.Wrap(err, "op", "readLine")
		}
		if empty++; empty >= 100 {
			return "", serr.Wrap(io.ErrNoProgress, "op", "readLine")
		}
	}
}

// lastLine settles end of input: what was read since the last newline is
// a line of its own, and only an empty remainder is the end.
func lastLine(line []byte) (string, error) {
	if len(line) == 0 {
		return "", errEndOfInput
	}
	return finishLine(line), nil
}

// finishLine drops a "\r" left by a "\r\n" ending, as bufio.ScanLines
// does, so a file written on Windows reads the same.
func finishLine(line []byte) string {
	if n := len(line); n > 0 && line[n-1] == '\r' {
		line = line[:n-1]
	}
	return string(line)
}
