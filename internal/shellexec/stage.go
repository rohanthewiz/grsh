package shellexec

// Builtins as pipeline stages (N-047).
//
// A pipeline stage used to be an exec.Cmd and nothing else, so `history |
// grep git` was refused and `echo -e 'a\tb' | cat` silently ran the
// platform's /bin/echo (on macOS it prints "-e a\tb"). Three shapes were
// on the table:
//
//	                  goroutine stage     fork grsh per stage   recorded stage
//	                  (runs alongside)    (re-exec, subshell)   (this file)
//	pid / pgroup      none                its own               none, and none needed
//	^Z, kill %1       cannot reach it     exact                 it has already finished
//	$! for `b | c &`  undefined           the fork's pid        c's pid
//	embedded host     works               os.Executable() is    works
//	                                      the HOST: no grsh
//	cost per stage    a goroutine         a fork + exec of the  a buffer
//	                                      whole interpreter
//	reads stdin       yes                 yes                   no
//
// The recorded stage wins because of one fact about the builtins that can
// sensibly be a stage: NONE of them reads its stdin. echo, printf, test,
// pwd, true/false, jobs, history, type, a listing alias or dirs -- each
// one's output is a function of its arguments and the shell's state,
// nothing else. So the stage can run to completion at the moment the
// pipeline is set up (the moment bash would fork its subshell), on the
// evaluator's own goroutine, before any process exists:
//
//	setup (evaluator goroutine)                    then the processes run
//	┌──────────────────────────────────────┐
//	│ record:  history ─▶ [fd1 bytes]       │      ┌───────────────────────┐
//	│          (status kept)  [fd2 bytes]   │      │ grep (pgroup leader,  │
//	│ play:    fd2 ─▶ stderr, now           │      │ the terminal, ^Z,     │
//	│          fd1 ─▶ feeder goroutine ─────┼─pipe─▶ kill %1, $!)        │
//	└──────────────────────────────────────┘      └───────────────────────┘
//
// Every job-control question then has the answer it has for a pipeline of
// processes alone, because the builtin is not running by the time job
// control starts: the group's leader is the first EXTERNAL stage, ^Z and
// kill %1 reach the processes there are, $! is that leader's pid, and the
// embedded SignalForeground reaches the same group. The one goroutine left
// is the feeder, which behaves like a heredoc's writer (applyResolved): it
// blocks while the reader is stopped, carries on when it resumes, and
// ends with EPIPE when the reader dies, because os.Pipe's write end is
// never fd 1 or 2 -- Go raises SIGPIPE only for those.
//
// What a recorded stage gives up, deliberately:
//
//   - Reading stdin. A stage builtin's stdin is EOF, and the stage before
//     it writes into a pipe nobody reads, so it dies of SIGPIPE as it
//     would in bash when the builtin exits first (`yes | true` ends).
//     `read` therefore does not come with this; it needs a variable model
//     first (grsh's variables are Go), and a consumer stage -- the
//     lastpipe shape, the last stage on the evaluator goroutine -- which
//     can be added beside this one without changing it.
//   - Streaming. Output is buffered whole. None of these builtins makes
//     more than the session's history, and none runs for long.
//   - A cut-off status. bash reports 141 for a builtin stage whose reader
//     quit early (`history | head -1`, under pipefail), and then only
//     when the output outran the pipe buffer. A recorded stage reports
//     the builtin's own status; the feeder's EPIPE is not a failure of it.
//
// Builtins that CHANGE the shell (cd, export, exit, a defining alias,
// dirs -c, ...) are still refused in a pipeline and in the background.
// In bash they would change a subshell and nothing else; refusing says so
// out loud instead of doing nothing.

import (
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/rohanthewiz/serr"
)

// stageBuiltin reports whether name, with these arguments, can run as a
// pipeline stage or in a background job: it reads no stdin and changes no
// shell state. The question includes the arguments because two builtins
// are listings in one form and changes in another (`alias` vs `alias
// k=v`, `dirs` vs `dirs -c`).
func stageBuiltin(name string, args []string) bool {
	if inProcess[name] != nil {
		return true
	}
	switch name {
	case "jobs", "history", "type":
		return true
	case "command": // -v or -V; the plain prefix is stripped by callers
		return commandOption(append([]string{name}, args...))
	case "alias":
		return !slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "=") })
	case "dirs":
		return !slices.Contains(args, "-c")
	}
	return false
}

// refusedStage is the error for a builtin that cannot be a stage. The
// reason is spelled out because some builtins now can be one, so "a
// builtin cannot be used in a pipeline" is no longer the whole story.
func refusedStage(name string, background bool) error {
	if background {
		return serr.New("builtin '" + name + "' cannot run in the background" +
			" (a job is a copy of the shell, so what it changes would be lost)")
	}
	return serr.New("builtin '" + name + "' cannot be used in a pipeline" +
		" (a stage is a copy of the shell, so what it changes would be lost)")
}

// runStageBuiltin dispatches a stage builtin. jobs is the one that needs
// telling apart: listing at the prompt reaps finished jobs (they have
// been reported), but a stage is a copy of the shell, as in bash, and a
// copy's listing reports nothing to the shell itself -- `jobs | wc -l`
// must not swallow the next prompt's "[1] Done".
func runStageBuiltin(st *State, argv []string, stdio Stdio) (int, error) {
	if fn := inProcess[argv[0]]; fn != nil {
		return fn(argv[1:], stdio)
	}
	if argv[0] == "jobs" {
		return listJobs(st, stdio, false)
	}
	return runBuiltin(st, argv[0], argv[1:], stdio)
}

// recording is one run of a stage builtin: its status and everything it
// wrote, fd by fd, in the order it wrote it. Keeping the order across
// both fds is what lets `type ls nosuch 2>&1 | cat` come out interleaved
// exactly as the builtin wrote it, wherever the redirections send each fd.
type recording struct {
	status int
	chunks []chunk
}

type chunk struct {
	fd int // 1 or 2
	b  []byte
}

// fdRecorder is the io.Writer a recorded builtin sees for one fd.
// Consecutive writes to the same fd extend one chunk, so a builtin that
// writes a line at a time (history) does not leave a chunk per line.
type fdRecorder struct {
	r  *recording
	fd int
}

func (w fdRecorder) Write(p []byte) (int, error) {
	if n := len(w.r.chunks); n > 0 && w.r.chunks[n-1].fd == w.fd {
		w.r.chunks[n-1].b = append(w.r.chunks[n-1].b, p...)
		return len(p), nil
	}
	w.r.chunks = append(w.r.chunks, chunk{fd: w.fd, b: slices.Clone(p)})
	return len(p), nil
}

// recordStage runs a stage builtin now, against the shell as it is, with
// stdin at EOF and both output fds recorded. It must run on the
// evaluator's goroutine: history, type and alias read session state (type
// asks the interpreter), and nothing else may touch that concurrently.
//
// The error return carries only what a builtin itself returns as an error
// (an interrupt); a builtin's ordinary failure is its status.
func recordStage(st *State, argv []string) (*recording, error) {
	rec := &recording{}
	status, err := runStageBuiltin(st, argv, Stdio{
		In:  eofReader{},
		Out: fdRecorder{r: rec, fd: 1},
		Err: fdRecorder{r: rec, fd: 2},
	})
	rec.status = status
	return rec, err
}

// play writes a recording into the stdio its stage ended up with, after
// pipe wiring and redirections. pipeW is the write end of the pipe to the
// next stage (nil for the last stage). It returns the stage's status.
//
// Everything bound for pipeW goes to a feeder goroutine, which writes it
// and then closes pipeW -- always, even with nothing to write, because
// the reader waits for that close as its EOF. Everything else (the
// terminal, a redirect target, the pipeline's own stdout) is written here
// and now, before any process starts: while the shell still has the
// terminal, so a write to it can never be a background write that
// SIGTTOU would stop the shell for.
//
// feeding has the feeder until it is through. A foreground pipeline has no use
// for that, as it ends when its processes do. A shell that is about to leave a
// job behind does (JobTable.Settle).
func (rec *recording) play(sio Stdio, pipeW *os.File, feeding *sync.WaitGroup) int {
	status := rec.status
	var feed []byte
	for _, c := range rec.chunks {
		dst := sio.Out
		if c.fd == 2 {
			dst = sio.Err
		}
		if pipeW != nil && dst == io.Writer(pipeW) {
			feed = append(feed, c.b...)
			continue
		}
		if dst == nil {
			continue
		}
		// A write that fails (a full disk, a closed descriptor) fails the
		// stage with 1, as the in-process echo does for its own stdout.
		if _, err := dst.Write(c.b); err != nil && status == 0 {
			status = 1
		}
	}
	if pipeW != nil {
		feeding.Go(func() { feedPipe(pipeW, feed) })
	}
	return status
}

// feedPipe writes a recorded stage's output into the pipe to the next
// stage and closes it. A write error means the reader is gone (EPIPE once
// the last read end closes) -- the bytes have nowhere to go, which is not
// an error of the stage's; see the file comment on the cut-off status.
func feedPipe(w *os.File, b []byte) {
	if len(b) > 0 {
		_, _ = w.Write(b)
	}
	_ = w.Close()
}

// stageWiring is the stdio of every stage in a pipeline before
// redirections: the pipeline's stdin into the first, its stdout out of the
// last, stderr to all, and an os.Pipe between each neighbour pair.
type stageWiring struct {
	sios []Stdio
	// pipeOut[i] is the write end of the pipe out of stage i, for a
	// builtin stage only (its feeder owns and closes it). nil otherwise.
	pipeOut []*os.File
	// parentFiles are the pipe ends the shell holds only until the
	// processes start: every read end, and the write ends of external
	// stages. Closing them is what makes EOF and EPIPE happen.
	parentFiles []io.Closer
	// feeding counts the feeders that are not through yet.
	feeding sync.WaitGroup
}

// wireStages builds the pipes for n stages; builtin[i] marks the stages
// that will be played from a recording instead of started as a process.
//
// A read end feeding a builtin stage is never handed to anyone, so once
// parentFiles closes, the stage before it writes into a pipe with no
// reader and gets SIGPIPE -- bash's outcome when a builtin exits without
// reading. (os/exec's own pipes would not give that: it would copy into
// the builtin's EOF reader with a goroutine.)
func wireStages(n int, builtin []bool, base Stdio) (*stageWiring, error) {
	w := &stageWiring{sios: make([]Stdio, n), pipeOut: make([]*os.File, n)}
	for i := range w.sios {
		w.sios[i].Err = base.Err
	}
	w.sios[0].In = base.In
	w.sios[n-1].Out = base.Out
	for i := 0; i < n-1; i++ {
		pr, pw, err := os.Pipe()
		if err != nil {
			w.abort()
			return nil, serr.Wrap(err, "op", "create pipe")
		}
		w.sios[i].Out = pw
		w.sios[i+1].In = pr
		w.parentFiles = append(w.parentFiles, pr)
		if builtin[i] {
			w.pipeOut[i] = pw
		} else {
			w.parentFiles = append(w.parentFiles, pw)
		}
	}
	return w, nil
}

// abort closes every pipe end the shell holds, for a pipeline given up on
// before anything started (a redirection that failed). The feeders were
// not started, so their write ends are closed here too.
func (w *stageWiring) abort() {
	closeAll(w.parentFiles)
	for _, pw := range w.pipeOut {
		if pw != nil {
			_ = pw.Close()
		}
	}
}
