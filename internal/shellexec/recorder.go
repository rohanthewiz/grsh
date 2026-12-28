package shellexec

// The recorder hook: the one place where everything the shell is about to do
// can be seen, and answered for, before it happens.
//
//	 words, {expr}, $(...)      targets, heredocs
//	┌───────────────┐          ┌───────────────┐      ┌───────┐      ┌───────────────┐
//	│ ExpandWords   │ ───────▶ │ resolveRedirs │ ───▶ │ Begin │ ───▶ │ open, start,  │ ──▶ End
//	└───────────────┘          └───────────────┘      └───┬───┘ run  │ wait          │
//	                                                      │          └───────────────┘
//	                                                 skip └──▶ the verdict's status
//
// Two things fix where it goes. It is after the expansion, since what counts
// is the command as it will run: `rm {f}` says nothing, `rm /tmp/x1/a.out`
// does. And it is before the redirections are opened, since opening `> out`
// empties the file. A command that is going to be skipped must not do that,
// or skipping it would destroy what it wrote the first time.
//
// xtrace is the first user (internal/journal), and the journal and --plan are
// the others: see ai_docs/plans/journal-and-resume-plan.md.

import (
	"bytes"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rohanthewiz/grsh/internal/shellparse"
)

// Recorder sees every step after expansion and before anything is opened or
// started.
//
// Begin is called on the evaluator's goroutine, and decides whether the step
// runs. End follows once it is over, and at once for one that was skipped
// (Result.Skipped). For a background job End is on the job's goroutine, while
// the script is somewhere else, so it has to be safe to call at any time. No
// End comes for a step that never finishes, `exec` or a job that outlives the
// script, nor for a job that was skipped.
//
// Steps nest. A `source` begins, then the commands in the file begin and end,
// then the `source` ends. The commands of a $(...) or a {f()} inside a word
// come before the command the word belongs to, since they are what expanding
// it means.
type Recorder interface {
	Begin(*Step) (Verdict, error)
	End(*Step, Result)
}

// Result is how a step ended.
type Result struct {
	Status int
	// Output is what the step added to the capture it ran in, for one that
	// did (Step.Capture). It is the capture's own memory: valid during the
	// call, and not to be kept.
	Output []byte
	// Unchecked marks a failure that errexit(true) would have ended the script
	// for: no && or || after it, no capture or sh() to hand it to. errexit was
	// off, so the script went on.
	Unchecked bool
	// Skipped is set for a step that did not run, because Begin said so.
	Skipped bool
	// Unwound is set when an error went through the step: an `exit`, or a
	// `source` whose file ended the script. Such a `source` was not finished.
	Unwound bool
}

// Watcher is a Recorder that also wants to know what the script learns from
// the world without running a command for it, in a command's words.
type Watcher interface {
	// Observe is asked for a value that can be another one the next time: what
	// a glob matches, or the pid in $$ or $!. It calls read, or has the answer
	// from an earlier run. name is "glob", "$$" or "$!", and arg the pattern.
	Observe(at Loc, name, arg string, read func() []string) []string
	// StatusRead says that the script looked at the last status, with
	// status(), ok() or $?. So a failure just before was not overlooked.
	StatusRead()
	// Print is asked when the script's Go code, or grsh itself about one of its
	// words, is going to write something that no step stands for. It reports
	// whether to write it: a resumed run does not say things twice.
	Print() bool
	// Tripped says that errexit ends the script here. event is the step that
	// failed (Step.Event), or 0 when it was not a step but a word that could
	// not be expanded.
	Tripped(event int64)
	// Failed links err, which a capture or sh() is about to hand to the script,
	// to the step that failed. If the script ends by that error, this is where
	// it went wrong.
	Failed(err error, event int64)
}

// watcher is the Recorder, if it is a Watcher, or nil.
func (st *State) watcher() Watcher {
	w, _ := st.Recorder.(Watcher)
	return w
}

// Loc is a place in a script. The zero value is an unknown one.
type Loc struct {
	File string
	Line int
}

// Locator is a WordEvaluator that knows which line its words are on.
type Locator interface{ Loc() Loc }

// locOf is where the command being expanded is. A command line that sh() or
// capture() was given has no evaluator, and is where that call is.
func (st *State) locOf(ev WordEvaluator) Loc {
	if l, ok := ev.(Locator); ok {
		return l.Loc()
	}
	return st.At
}

// observe reads a value through the Recorder, if that is a Watcher.
func (st *State) observe(ev WordEvaluator, name, arg string, read func() []string) []string {
	if w := st.watcher(); w != nil {
		return w.Observe(st.locOf(ev), name, arg, read)
	}
	return read()
}

// ReadStatus is LastStatus for the script to see. Everything that shows the
// script the number goes through here, so that a Watcher can tell a failure
// that was looked at from one that was not.
func (st *State) ReadStatus() int {
	if w := st.watcher(); w != nil {
		w.StatusRead()
	}
	return st.LastStatus
}

// mayPrint reports whether a message for out should be written. What goes into
// a capture always is: it is a value of the script's then, and not something
// that has been said.
func (st *State) mayPrint(out io.Writer) bool {
	w := st.watcher()
	return w == nil || captureOf(out) != nil || w.Print()
}

// FromCommand notes that err stands for the failure of the last command, and
// returns it. The error itself is left as it is: an attribute with the number
// would show when the script prints it, and a recorded run has to print what an
// unrecorded one does.
func (st *State) FromCommand(err error) error {
	if w := st.watcher(); w != nil && st.failed > 0 {
		w.Failed(err, st.failed)
	}
	return err
}

// Verdict is a Recorder's answer. The zero value says to run the step.
type Verdict struct {
	// Skip leaves the step undone: nothing is opened, nothing starts, and
	// Status is taken for its status.
	Skip   bool
	Status int
	// Output is what a skipped step is to write to its standard output,
	// which is how a capture gets its value again. It is the output that got
	// as far as the pipeline's own stdout, so redirections do not apply to it.
	Output []byte
	// Again is for a step that has run before, in a run that is being resumed,
	// and that has to run again because it changes the shell and not the world.
	Again Again
	// After, if not nil, holds a job back until it is closed. There is a job
	// from now on, for `wait %1` and the like, but nothing of it has started.
	After <-chan struct{}
	// From is where in its chain a job begins. The pipelines in front of that have
	// run in an earlier run, and it is this one's turn, whatever the && or || in
	// front of it says. The job is still all of it, for `jobs` and in its End.
	From int
}

// Again is how a step runs that has run before.
type Again int

const (
	NotAgain Again = iota // it is new
	// AgainQuiet runs it and lets nothing show: what it prints goes nowhere,
	// unless into a capture, and the files it is redirected to are not touched.
	AgainQuiet
	// AgainOpen is for a `source` that is going to be in the middle of its file
	// when the replay ends, with new commands to come. Its streams are the real
	// ones. A file it was writing to is not emptied, but added to.
	AgainOpen
)

// rewire is what a step's redirections and streams are when it runs again.
func (v Verdict) rewire(redirs []resolvedRedir, stdio Stdio) ([]resolvedRedir, Stdio) {
	if v.Again == NotAgain {
		return redirs, stdio
	}
	redirs = slices.Clone(redirs)
	for i := range redirs {
		r := &redirs[i]
		switch r.Op {
		case shellparse.RedirOut:
			r.Op = shellparse.RedirAppend
		case shellparse.RedirOutErr:
			r.Op = shellparse.RedirOutErrApp
		}
		if v.Again != AgainQuiet {
			continue
		}
		switch r.Op {
		case shellparse.RedirAppend, shellparse.RedirOutErrApp:
			// Not even opened, which would make a file again that the script
			// has deleted since.
			r.path = os.DevNull
		case shellparse.RedirIn:
			if _, err := os.Stat(r.path); err != nil {
				r.path = os.DevNull // it was there when it was needed
			}
		}
	}
	if v.Again == AgainQuiet {
		if captureOf(stdio.Out) == nil {
			stdio.Out = io.Discard
		}
		if captureOf(stdio.Err) == nil {
			stdio.Err = io.Discard
		}
	}
	return redirs, stdio
}

// Step is one thing the shell is about to do: a foreground pipeline, or a
// whole background job. The pipeline is the unit, and not the command, because
// it is what has a status: `a | b` is one step, `a && b` is up to two, and the
// second one only if it runs. A job is one step whatever is in it, since that
// is what the script gets a handle on, and its && and || are decided on a
// goroutine that nobody can ask questions from.
type Step struct {
	// Pipes is one pipeline, or for a job the chain, joined by Ops.
	Pipes      [][]Stage
	Ops        []shellparse.LogicOp
	Background bool
	// Capture is set for a step whose stdout goes into a $(...), its own or
	// one further out. It is about the pipeline's stdout: `$(ls > f)` is in a
	// capture, and adds nothing to it.
	Capture bool
	Loc     Loc
	// Event is the Recorder's number for the step, which it sets in Begin. 0 is
	// none.
	Event int64
}

// Stage is one command of a pipeline, expanded: what is in it is what runs.
type Stage struct {
	Assigns []string // the NAME=value words in front
	// Argv is after aliases, and still has a leading `command`. That word
	// decides what runs (`command echo` is the program), so a trace without
	// it would be of something else.
	Argv   []string
	redirs []resolvedRedir
}

// Writes reports whether the step writes to a file, as far as its redirections
// go. The names for the shell's own streams are not files, and nor is /dev/null.
func (s *Step) Writes() bool {
	for _, pl := range s.Pipes {
		for _, stage := range pl {
			if slices.ContainsFunc(stage.redirs, resolvedRedir.writes) {
				return true
			}
		}
	}
	return false
}

func (r resolvedRedir) writes() bool {
	switch r.Op {
	case shellparse.RedirOut, shellparse.RedirAppend, shellparse.RedirOutErr, shellparse.RedirOutErrApp:
	default:
		return false
	}
	switch r.path {
	case os.DevNull, "/dev/stdout", "/dev/stderr", "/dev/tty":
		return false
	}
	return !strings.HasPrefix(r.path, "/dev/fd/")
}

// OutputGone reports whether the output of a foreground step is redirected, so
// that there is none for the $(...) that it is in.
func (s *Step) OutputGone() bool {
	last := s.Pipes[0][len(s.Pipes[0])-1]
	return slices.ContainsFunc(last.redirs, func(r resolvedRedir) bool {
		switch r.Op {
		case shellparse.RedirOutErr, shellparse.RedirOutErrApp:
			return true
		case shellparse.RedirOut, shellparse.RedirAppend, shellparse.RedirDup:
			return r.FD == 1
		}
		return false
	})
}

// recording reports whether anybody is looking. It is all that a session with
// neither pays: two nil checks for each pipeline.
func (st *State) recording() bool { return st.Recorder != nil || st.Trace != nil }

// failedHere is what State.failed is set to while a step runs, to tell a step
// that failed by itself from a `source` with a failed command in it.
const failedHere = -1

// record asks about step and then runs it, or does not. run is the half of the
// executor that opens and starts things.
func (st *State) record(step *Step, stdio Stdio, run func(Verdict) (int, error)) (int, error) {
	rec := st.Recorder // the step may be a `source` that changes it
	buf := captureOf(stdio.Out)
	step.Capture = buf != nil
	mark := 0
	if buf != nil {
		mark = buf.Len()
	}
	v, err := st.begin(step)
	if err != nil {
		return 1, err
	}
	status := v.Status
	st.failed = failedHere
	if v.Skip {
		if len(v.Output) > 0 && stdio.Out != nil {
			_, _ = stdio.Out.Write(v.Output)
		}
	} else {
		status, err = run(v)
	}
	if status != 0 && st.failed == failedHere {
		st.failed = step.Event
	}
	if rec != nil {
		res := Result{Status: status, Skipped: v.Skip, Unwound: err != nil}
		if buf != nil {
			// Nothing writes to it now: run has waited for its processes, and
			// a job started in a capture has no way in (jobSafeWriter).
			res.Output = buf.Bytes()[mark:]
		}
		// The same test as in runList, one level further in. There the item
		// says whether its last pipeline is the one that failed, and here
		// errExitOff does: runAndOr raises it for every pipeline but the last.
		// An err is not a failure that anybody passed over. It is on its way
		// to ending the script.
		res.Unchecked = status != 0 && err == nil && !st.ErrExit && st.errExitOff == 0
		rec.End(step, res)
	}
	return status, err
}

// captureBuffer is the stdout of a $(...). It has a type of its own so that a
// step can tell a capture from a session whose stdout is some other buffer.
type captureBuffer struct{ bytes.Buffer }

// captureOf returns the capture that out leads to, or nil. A pipeline's stdout
// may have a syncWriter around it.
func captureOf(out io.Writer) *captureBuffer {
	if sw, ok := out.(*syncWriter); ok {
		out = sw.w
	}
	buf, _ := out.(*captureBuffer)
	return buf
}

// begin asks the Recorder, and shows the Trace what is really going to run. In
// that order, since a trace of a skipped command would be a lie. One that runs
// again has been in a trace already.
//
// What the Recorder said is what goes back, also about a step that runs: a job
// may have to wait (Verdict.After). The Trace has no say.
func (st *State) begin(step *Step) (v Verdict, err error) {
	if st.Recorder != nil {
		if v, err = st.Recorder.Begin(step); err != nil || v.Skip || v.Again != NotAgain {
			return v, err
		}
	}
	if st.Trace != nil {
		if v.From > 0 {
			step = step.rest(v.From)
		}
		_, err = st.Trace.Begin(step)
	}
	return v, err
}

// String is the step as a command that can be pasted back into grsh, and does
// the same there. A heredoc's body follows on the lines below, as it has to.
func (s *Step) String() string {
	line, bodies := s.render()
	return line + bodies
}

// Line is String without the heredoc bodies: one line, for a listing.
func (s *Step) Line() string {
	line, _ := s.render()
	return line
}

// rest is what is left of a job's chain at pipeline i.
func (s *Step) rest(i int) *Step {
	return &Step{Pipes: s.Pipes[i:], Ops: s.Ops[i:], Background: s.Background, Loc: s.Loc}
}

// Front is what is in front of pipeline i of a job's chain, with the operator that
// joins the two: `a &&` for the b of `a && b &`. It is empty for the first one. Line
// begins with it and a space, so a Recorder that has kept both can take them apart
// without parsing anything.
func (s *Step) Front(i int) string {
	if i == 0 {
		return ""
	}
	front := Step{Pipes: s.Pipes[:i], Ops: s.Ops[:i-1]}
	return front.Line() + " " + opText(s.Ops[i-1])
}

func opText(op shellparse.LogicOp) string {
	if op == shellparse.OrOp {
		return "||"
	}
	return "&&"
}

func (s *Step) render() (line, bodies string) {
	var b, here strings.Builder
	for i, pipe := range s.Pipes {
		if i > 0 {
			b.WriteString(" " + opText(s.Ops[i-1]) + " ")
		}
		for j, stage := range pipe {
			if j > 0 {
				b.WriteString(" | ")
			}
			stage.render(&b, &here)
		}
	}
	if s.Background {
		b.WriteString(" &")
	}
	if here.Len() > 0 {
		return b.String(), "\n" + strings.TrimSuffix(here.String(), "\n")
	}
	return b.String(), ""
}

func (g *Stage) render(b, here *strings.Builder) {
	sep := ""
	word := func(s string) {
		b.WriteString(sep)
		b.WriteString(s)
		sep = " "
	}
	for _, a := range g.Assigns {
		// Only the value is quoted. `'FOO=a b' cmd` would do the same, but
		// nobody writes it.
		name, val, _ := strings.Cut(a, "=")
		if val == "" {
			word(name + "=")
			continue
		}
		word(name + "=" + QuoteWord(val))
	}
	for i, a := range g.Argv {
		if i == 0 && len(g.Assigns) == 0 && a == "sh" {
			// A line that starts with the word sh is grsh's way of saying
			// "this is a command", and loses the word. Quoted, it is a name.
			word("'sh'")
			continue
		}
		word(QuoteWord(a))
	}
	for _, r := range g.redirs {
		word(r.render(here))
	}
}

// render returns the redirection as it is written, and adds the body of a
// heredoc to here.
func (r *resolvedRedir) render(here *strings.Builder) string {
	// The descriptor is written only where it is not the operator's own.
	fd := func(usual int) string {
		if r.FD == usual {
			return ""
		}
		return strconv.Itoa(r.FD)
	}
	switch r.Op {
	case shellparse.RedirAppend:
		return fd(1) + ">> " + QuoteWord(r.path)
	case shellparse.RedirIn:
		return fd(0) + "< " + QuoteWord(r.path)
	case shellparse.RedirDup:
		return fd(1) + ">&" + strconv.Itoa(r.DupTo)
	case shellparse.RedirOutErr:
		return "&> " + QuoteWord(r.path)
	case shellparse.RedirOutErrApp:
		return "&>> " + QuoteWord(r.path)
	case shellparse.RedirHeredoc:
		// The body is expanded already, so the delimiter is quoted to keep it
		// from being expanded again. It must not be a line of the body.
		delim := "EOF"
		for n := 2; strings.Contains("\n"+r.hereBody, "\n"+delim+"\n"); n++ {
			delim = "EOF" + strconv.Itoa(n)
		}
		here.WriteString(r.hereBody)
		here.WriteString(delim + "\n")
		return fd(0) + "<<'" + delim + "'"
	default: // RedirOut
		return fd(1) + "> " + QuoteWord(r.path)
	}
}

// QuoteWord writes s as a shell word that grsh reads back as exactly s: bare
// if it can be, in single quotes if not.
//
// Control characters are the odd case. bash has $'\n' for them and grsh does
// not, but a Go string in {...} is one field, whatever is in it. That also
// keeps an escape sequence in an argument from reaching the terminal the trace
// is printed on, and a newline from breaking the line.
func QuoteWord(s string) string {
	if s == "" {
		return "''"
	}
	bare := s[0] != '~' // a tilde in front is a home directory
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) {
			return "{" + strconv.Quote(s) + "}"
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_-./:=@%+,~", r) {
			bare = false
		}
	}
	if bare {
		return s
	}
	// Nothing is special inside single quotes, so a quote has to be written
	// outside them: it's -> 'it'\''s'.
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
