package journal

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// Plan is `grsh --plan`: the script's Go code runs, and what would change
// something is printed instead of done.
//
//	what the script does           a plan
//	a command, a job, exec         prints it, and takes it to have succeeded
//	os.Remove, writeFile ...       the same: no error
//	a command in $(...)            runs it, if it is allowed to (Run, Ask)
//	echo, test, [ ...              runs it, unless it writes to a file
//	cd, export, alias, source      does it: this is only about this process
//	fmt.Println, readFile ...      does it
//	time.Sleep                     goes on at once
//
// It is a preview and no more. From the first skipped command on, the world is
// not the one that the script would have found there, and what the script reads
// of it may differ. A command run for its output is marked so. For what a skipped
// command would have made, there are only the two cases that come up all the
// time: a directory to cd into (Chdir), and an output (Begin).
//
// It is a Recorder like the Journal, and like it goes by the classes in
// effects.go. Those say what a resume must not do twice, which is what a plan
// must not do once.
type Plan struct {
	st  *shellexec.State
	opt PlanOptions

	// allowed has the programs that may run for their output, and those that may
	// not (false), once that has been said.
	allowed map[string]bool
	// missed are the programs whose output the script did without.
	missed map[string]bool
	// skipped counts what was printed and not done.
	skipped int
	// width is how wide the column with the places is so far. The lines are
	// printed as they come, so it can only grow.
	width int
	// seen counts how often each thing has come by, for again.
	seen map[string]int
	// over is set when the plan is at its end and the script is not: after an
	// `exec`, or when err is set. The deferred calls still run, since the
	// evaluator has no way to end a script without, and nothing shows of it.
	over bool
	err  error
	// standIn is an empty directory, for one that is not there, and dir the path
	// that it stands for (Chdir). "" if there has been no need.
	standIn, dir string
}

// PlanOptions are the choices of `grsh --plan`.
type PlanOptions struct {
	// Out gets the plan. The script's own output goes where it always does.
	Out io.Writer
	// Run names the programs that may run for their output.
	Run []string
	// Ask puts a question to the user, as in Options. nil is nobody there.
	Ask func(question string, answers []string) int
}

// maxAgain is how often the same line may do the same thing. Scripts wait in
// loops, for a server to be up say, and what they wait for is not going to
// happen, as it was not started. Nor does the time.Sleep in it slow it down. A
// loop that does a thousand times the same is rare, and one that has a different
// file each time is not held up.
const maxAgain = 1000

// StartPlan makes st's session a plan. The builtins are the caller's to wrap,
// with WrapGo.
func StartPlan(st *shellexec.State, opt PlanOptions) *Plan {
	p := &Plan{st: st, opt: opt, allowed: map[string]bool{}, missed: map[string]bool{}, seen: map[string]int{}}
	for _, name := range opt.Run {
		p.allowed[name] = true
	}
	st.Recorder, st.Dir = p, p
	st.WrapGo = p.WrapGo
	return p
}

// Begin implements shellexec.Recorder.
func (p *Plan) Begin(step *shellexec.Step) (shellexec.Verdict, error) {
	skip := shellexec.Verdict{Skip: true}
	if p.over {
		return skip, nil
	}
	k := kindOf(step)
	writes := step.Writes()
	text := step.String()
	switch k {
	case kindSource, kindShell:
		if !writes {
			return shellexec.Verdict{}, nil
		}
		// `source lib.grsh > log`: the file counts, and the log does not. That
		// is how a resumed run does it.
		p.print(step.Loc, text, "")
		return shellexec.Verdict{Again: shellexec.AgainQuiet}, nil
	case kindQuick:
		if argv := step.Pipes[0][0].Argv; len(step.Pipes[0]) == 1 && len(argv) > 0 && argv[0] == "pwd" && !writes && p.inStandIn() {
			skip.Output = []byte(p.dir + "\n") // it asks the system, and not Getwd
			return skip, nil
		}
		if !writes && !kills(step) {
			return shellexec.Verdict{}, nil
		}
	}
	if err := p.again(step.Loc, text); err != nil {
		return skip, err
	}
	if k != kindRun || !step.Capture || step.OutputGone() {
		p.print(step.Loc, text, "")
		p.skipped++
		p.over = k == kindExec // grsh would be gone
		if p.over {
			return skip, shellexec.ExitErr{}
		}
		return skip, nil
	}

	// The script needs its output.
	run, why, err := p.mayRun(step, writes)
	if err != nil {
		return skip, err
	}
	if run {
		why = "ran"
		if p.skipped > 0 {
			why = "ran (may differ)"
		}
		p.print(step.Loc, text, why)
		return shellexec.Verdict{}, nil
	}
	p.skipped++
	// The command stands for its output. The script goes on with something that
	// can be told apart in the lines to come, where nothing at all would make
	// `rm -r {dir}/tmp` a lie: rm -r '$(mktemp -d)/tmp'.
	out := "$(" + step.Line() + ")"
	p.print(step.Loc, text, why+", so its output is taken to be "+shellexec.QuoteWord(out))
	skip.Output = []byte(out + "\n")
	return skip, nil
}

// End implements shellexec.Recorder.
func (p *Plan) End(*shellexec.Step, shellexec.Result) {}

// mayRun reports whether step, a pipeline in a $(...), may run, and if not, why
// not. It is asked once for each program, by name, and not by command: a script
// that calls `git tag` calls `git describe` as well.
func (p *Plan) mayRun(step *shellexec.Step, writes bool) (run bool, why string, err error) {
	if writes {
		return false, "not run, as it writes to a file", nil
	}
	if p.inStandIn() {
		return false, "not run, as its directory is not there", nil
	}
	var unknown []string
	run = true
	names := programs(step)
	for _, name := range names {
		ok, known := p.allowed[name]
		if !known && !slices.Contains(unknown, name) {
			unknown = append(unknown, name)
		}
		run = run && (ok || !known)
	}
	if run && len(unknown) > 0 {
		run = false
		if p.opt.Ask != nil {
			it := strings.Join(unknown, ", ")
			switch p.opt.Ask(fmt.Sprintf("the script needs the output of\n    %s   %s", locText(step.Loc), step.Line()),
				[]string{"run " + it + ", here and from now on", "go on without", "quit"}) {
			case 0:
				run = true
			case 1:
			default:
				return false, "", p.stop(ErrPlanQuit)
			}
			for _, name := range unknown {
				p.allowed[name] = run
			}
		}
	}
	if !run {
		for _, name := range names {
			if !p.allowed[name] {
				p.missed[name] = true
			}
		}
	}
	return run, "not run", nil
}

// ErrPlanQuit is the end of a plan that the user has had enough of.
var ErrPlanQuit = errors.New("the plan was ended")

// stop ends the plan here, with err.
func (p *Plan) stop(err error) error {
	p.over, p.err = true, err
	return shellexec.ErrInterrupted
}

// again counts text at a line, and ends the plan when that has been too often.
func (p *Plan) again(at shellexec.Loc, text string) error {
	key := fmt.Sprintf("%s:%d %s", at.File, at.Line, text)
	if p.seen[key]++; p.seen[key] <= maxAgain {
		return nil
	}
	return p.stop(serr.New(fmt.Sprintf("%s has come by %d times: %s\n  The plan ends here. This may be a loop that waits for something that a plan does not do", locText(at), maxAgain, text)))
}

// print writes a line of the plan. The text can be more than a line, with a
// heredoc, whose body is indented under it.
func (p *Plan) print(at shellexec.Loc, text, remark string) {
	place := locText(at)
	p.width = max(p.width, len(place))
	text, body, _ := strings.Cut(strings.TrimSuffix(text, "\n"), "\n")
	if remark != "" {
		text += "   # " + remark
	}
	if body != "" {
		indent := strings.Repeat(" ", p.width+5)
		text += "\n" + indent + strings.ReplaceAll(body, "\n", "\n"+indent)
	}
	fmt.Fprintf(p.opt.Out, "  %-*s   %s\n", p.width, place, text)
}

// Chdir implements shellexec.Dir. It is os.Chdir, but for a directory that is not
// there when a skipped command may be the reason: `git clone $url app`, and then
// `cd app`. The script goes to an empty directory in its place. So a relative path
// finds nothing, which is what it would find, and not something of the same name
// where the script was before.
//
//	           cd to one that is there
//	  ┌───────────────────────────────────────┐
//	  ▼                                       │
//	real ── cd to one that is not ──▶ stand-in, as dir ──┐
//	        after a skip                      ▲          │ cd ../other
//	                                          └──────────┘
func (p *Plan) Chdir(dir string) error {
	from, err := p.Getwd()
	if err != nil {
		return os.Chdir(dir)
	}
	path := dir
	if !filepath.IsAbs(path) {
		path = filepath.Join(from, path)
	}
	if p.inStandIn() {
		dir = path // relative to where the script thinks that it is
	}
	err = os.Chdir(dir)
	if err == nil || !os.IsNotExist(err) || p.skipped == 0 || dir == "" {
		return err
	}
	if p.standIn == "" {
		made, merr := os.MkdirTemp("", "grsh-plan-")
		if merr != nil {
			return err
		}
		p.standIn = made
	}
	if os.Chdir(p.standIn) != nil {
		return err
	}
	p.dir = path
	return nil
}

// Getwd implements shellexec.Dir.
func (p *Plan) Getwd() (string, error) {
	if p.inStandIn() {
		return p.dir, nil
	}
	return os.Getwd()
}

// inStandIn reports whether the script is in a directory that is not there. It
// looks where the process is, which is what counts for a command.
func (p *Plan) inStandIn() bool {
	if p.standIn == "" {
		return false
	}
	is, err1 := os.Stat(".")
	want, err2 := os.Stat(p.standIn)
	return err1 == nil && err2 == nil && os.SameFile(is, want)
}

// WrapGo is shellexec.State.WrapGo, as Journal's is.
func (p *Plan) WrapGo(name string, fn any) any {
	class := goEffects[name]
	fv := reflect.ValueOf(fn)
	var do func(args []reflect.Value) []reflect.Value
	switch {
	case class == act:
		do = func(args []reflect.Value) []reflect.Value {
			text, full := describe(name, args, fv.Type().IsVariadic())
			if !p.over && p.goAgain(full) {
				p.print(p.st.At, text, "")
				p.skipped++
			}
			return zeros(fv.Type())
		}
	case class == sleep:
		do = func(args []reflect.Value) []reflect.Value {
			if _, full := describe(name, args, false); !p.over {
				p.goAgain(full)
			}
			return zeros(fv.Type())
		}
	case class == print_ && strings.HasPrefix(name, "logger."): // see Journal.WrapGo
		do = func(args []reflect.Value) []reflect.Value {
			if p.over {
				return zeros(fv.Type())
			}
			if fv.Type().IsVariadic() {
				return fv.CallSlice(args)
			}
			return fv.Call(args)
		}
	case name == "os.Getwd":
		return p.Getwd
	case name == "filepath.Abs":
		return func(path string) (string, error) {
			if !filepath.IsAbs(path) && p.inStandIn() {
				path = filepath.Join(p.dir, path)
			}
			return filepath.Abs(path)
		}
	default:
		return fn
	}
	return reflect.MakeFunc(fv.Type(), do).Interface()
}

// goAgain is again for a Go call. It reports whether the call counts. If not, the
// script ends when the evaluator looks for an interrupt, which is before its next
// statement.
func (p *Plan) goAgain(text string) bool {
	if p.again(p.st.At, text) != nil {
		p.st.Interrupt()
		return false
	}
	return true
}

// Observe implements shellexec.Watcher. There is no job, so $! is not a number. As
// the empty word that it would be, it would make `kill $!` something else.
func (p *Plan) Observe(_ shellexec.Loc, name, _ string, read func() []string) []string {
	if name == "$!" && p.skipped > 0 {
		return []string{"$!"}
	}
	return read()
}

// StatusRead implements shellexec.Watcher.
func (p *Plan) StatusRead() {}

// Print implements shellexec.Watcher.
func (p *Plan) Print() bool { return !p.over }

// Tripped implements shellexec.Watcher.
func (p *Plan) Tripped(int64) {}

// Failed implements shellexec.Watcher.
func (p *Plan) Failed(error, int64) {}

// Finish ends the plan, for a script that ended with status and err. It returns
// what there is to say about it, and the exit status. That is the script's, and 2
// for a plan that was not finished.
func (p *Plan) Finish(status int, err error) (note string, code int) {
	if p.standIn != "" {
		// Out of it first, for a system that keeps a directory in use. Remove
		// and not RemoveAll: it is empty.
		_ = os.Chdir(os.TempDir())
		_ = os.Remove(p.standIn)
	}
	var b strings.Builder
	if p.err != nil {
		status = 2
		fmt.Fprintf(&b, "grsh: %s\n", shellexec.UserText(p.err))
	}
	if p.skipped == 0 {
		return b.String(), status
	}
	fmt.Fprintf(&b, "grsh: this is a preview. %s not done, and taken to succeed.\n", were(p.skipped, "step"))
	if _, isExit := errors.AsType[shellexec.ExitErr](err); err != nil && !isExit && p.err == nil {
		b.WriteString("  The script failed. It may have missed something that one of them makes.\n")
	}
	if len(p.missed) > 0 {
		names := strings.Join(slices.Sorted(maps.Keys(p.missed)), ",")
		fmt.Fprintf(&b, "  To run what the script needs the output of: --plan-run=%s\n", shellexec.QuoteWord(names))
	}
	return b.String(), status
}

func were(n int, noun string) string {
	if n == 1 {
		return plural(n, noun) + " was"
	}
	return plural(n, noun) + " were"
}

// programs are the names of what step would start.
func programs(step *shellexec.Step) []string {
	var names []string
	for _, stage := range step.Pipes[0] {
		argv := stage.Argv
		if len(argv) > 1 && argv[0] == "command" && !strings.HasPrefix(argv[1], "-") {
			argv = argv[1:] // `command git` is git, and `command echo` a program
		} else if len(argv) == 0 || builtinKinds[argv[0]] != "" && argv[0] != "kill" {
			continue
		}
		names = append(names, argv[0])
	}
	return names
}

// kills reports whether a step of builtins has a `kill %1` in it, the one that does
// something to others.
func kills(step *shellexec.Step) bool {
	return slices.ContainsFunc(step.Pipes[0], func(s shellexec.Stage) bool { return len(s.Argv) > 0 && s.Argv[0] == "kill" })
}
