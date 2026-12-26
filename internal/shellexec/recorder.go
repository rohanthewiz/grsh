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
// runs. End follows for a step that ran, once it is over. For a background job
// that is on the job's goroutine, while the script is somewhere else, so End
// has to be safe to call at any time. No End comes for a step that never
// finishes: `exec`, or a job that outlives the script.
//
// Steps nest. A `source` begins, then the commands in the file begin and end,
// then the `source` ends. The commands of a $(...) or a {f()} inside a word
// come before the command the word belongs to, since they are what expanding
// it means.
type Recorder interface {
	Begin(*Step) (Verdict, error)
	End(step *Step, status int)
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

// recording reports whether anybody is looking. It is all that a session with
// neither pays: two nil checks for each pipeline.
func (st *State) recording() bool { return st.Recorder != nil || st.Trace != nil }

// record asks about step and then runs it, or does not. run is the half of the
// executor that opens and starts things.
func (st *State) record(step *Step, stdio Stdio, run func() (int, error)) (int, error) {
	rec := st.Recorder // the step may be a `source` that changes it
	v, err := st.begin(step)
	if err != nil {
		return 1, err
	}
	if v.Skip {
		if len(v.Output) > 0 && stdio.Out != nil {
			_, _ = stdio.Out.Write(v.Output)
		}
		return v.Status, nil
	}
	status, err := run()
	if rec != nil {
		rec.End(step, status)
	}
	return status, err
}

// begin asks the Recorder, and shows the Trace what is really going to run. In
// that order, since a trace of a skipped command would be a lie.
func (st *State) begin(step *Step) (Verdict, error) {
	if st.Recorder != nil {
		if v, err := st.Recorder.Begin(step); err != nil || v.Skip {
			return v, err
		}
	}
	if st.Trace != nil {
		return st.Trace.Begin(step)
	}
	return Verdict{}, nil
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

func (s *Step) render() (line, bodies string) {
	var b, here strings.Builder
	for i, pipe := range s.Pipes {
		if i > 0 {
			op := " && "
			if s.Ops[i-1] == shellparse.OrOp {
				op = " || "
			}
			b.WriteString(op)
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
