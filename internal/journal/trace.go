// Package journal holds what looks at a script's commands as they run, each
// one a shellexec.Recorder. The design is in
// ai_docs/plans/journal-and-resume-plan.md.
package journal

import (
	"io"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// Trace is xtrace(true), grsh's `set -x`: every pipeline and job on a line of
// its own, after expansion and before it runs.
//
//	f := "my file"
//	wc -l {f} > n.txt     + wc -l 'my file' > n.txt
//
// It differs from bash's in that the line can be pasted back. bash prints a
// line for each command of a pipeline, in whatever order they start, and
// leaves out the redirections.
type Trace struct{ w io.Writer }

// NewTrace returns a Trace that writes to w.
func NewTrace(w io.Writer) *Trace { return &Trace{w: w} }

// SetTrace turns the tracing of a session on or off. It is behind both
// xtrace() and `grsh -x`, so each can undo the other.
func SetTrace(st *shellexec.State, on bool) {
	if !on {
		st.Trace = nil
		return
	}
	// It is the stderr of the statement that is running, looked up at each
	// write. A traced `source lib.grsh 2> log` has its commands in the log
	// with everything else the file says, as in bash.
	st.Trace = NewTrace(st.TraceErr())
}

// Begin writes the step. In one Write, so that a background job's output does
// not land in the middle of the line.
func (t *Trace) Begin(step *shellexec.Step) (shellexec.Verdict, error) {
	// A failed write is ignored: a script must not fail for being watched.
	_, _ = io.WriteString(t.w, "+ "+step.String()+"\n")
	return shellexec.Verdict{}, nil
}

// End does nothing: the next line says that this step is over.
func (t *Trace) End(*shellexec.Step, shellexec.Result) {}
