// Package runner ties the pipeline stages together behind a Session:
//
//	source → classify → shellparse/transform → go/parser → interp → shellexec
//
// A script run is one Eval of the whole file; a future REPL calls Eval
// once per input chunk against the same Session (classifier scope, interp
// globals, and the shell side table all persist).
package runner

import (
	"errors"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/rohanthewiz/grsh/internal/builtins"
	"github.com/rohanthewiz/grsh/internal/classify"
	"github.com/rohanthewiz/grsh/internal/interp"
	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/stdlibreg"
	"github.com/rohanthewiz/grsh/internal/transform"
	"github.com/rohanthewiz/serr"
)

// Options configures a Session. Zero values inherit the process streams.
type Options struct {
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	ScriptName string
	ScriptArgs []string
	Explain    io.Writer // when set, classification decisions are printed
	XTrace     bool      // start with xtrace(true): print each command before it runs

	// Embedded marks a session hosted inside another program (editor
	// panel, bot): foreground pipelines run in their own process group
	// so SignalForeground can cancel them without touching the host,
	// and nothing ever claims the terminal.
	Embedded bool

	// MaxLoopIterations caps the iterations of any one `for` loop, as a
	// backstop for a host that cannot interrupt a runaway script. 0 is no
	// cap, the default (see interp.Interp.loopLimit).
	MaxLoopIterations int
}

type Session struct {
	st      *shellexec.State
	cls     *classify.Classifier
	in      *interp.Interp
	tabLen  int
	explain io.Writer
	fns     map[string]any   // the builtins, for StartJournal
	journal *journal.Journal // nil unless the run is recorded

	// depth counts RunSource calls in flight: 1 while a unit evaluates, 2+
	// while that unit is inside a `source`. It answers two questions --
	// "is this the outermost run?" (asked by RunSource itself, on the
	// evaluator's goroutine) and "is anything running at all?" (asked by
	// Interrupt, from any goroutine) -- hence atomic.
	depth atomic.Int32
}

// ParseError marks a script syntax error (exit code 1 vs 2 for runtime).
type ParseError struct{ Err error }

func (e ParseError) Error() string { return e.Err.Error() }
func (e ParseError) Unwrap() error { return e.Err }

// UserMessage renders an error as a concise one-liner for the terminal:
// "script.grsh:12: <root cause>". The full serr field chain stays behind
// the --debug flag.
func UserMessage(err error) string {
	if pe, ok := errors.AsType[ParseError](err); ok {
		err = pe.Err
	}
	// Whatever wrapped it on the way up (a call chain, a source builtin),
	// a cancellation reads as one word.
	if errors.Is(err, shellexec.ErrInterrupted) {
		return "interrupted"
	}
	se := serr.WrapAsSErr(err)
	msg := se.GetError().Error()
	if loc, ok := se.GetAttribute("loc"); ok {
		return fmt.Sprintf("%v: %s", loc, msg)
	}
	return msg
}

// CallChain returns the script-level call path an error was raised under
// -- "run > helper" -- or "" for an error raised at top level. The REPL
// uses it to say which function a failure is in when the failure's
// position lies in an earlier input (see repl.userMsg).
func CallChain(err error) string {
	if err == nil {
		return ""
	}
	if pe, ok := errors.AsType[ParseError](err); ok {
		err = pe.Err
	}
	if v, ok := serr.WrapAsSErr(err).GetAttribute("in_func"); ok {
		return fmt.Sprint(v)
	}
	return ""
}

func NewSession(o Options) *Session {
	stdio := shellexec.OSStdio()
	if o.Stdin != nil {
		stdio.In = o.Stdin
	}
	if o.Stdout != nil {
		stdio.Out = o.Stdout
	}
	if o.Stderr != nil {
		stdio.Err = o.Stderr
	}
	st := shellexec.NewState()
	st.ScriptName = o.ScriptName
	st.ScriptArgs = o.ScriptArgs
	st.Embedded = o.Embedded
	// The one place the session's streams are kept. $() substitution stderr
	// follows them too, rather than the process's — vital when the host owns
	// the real terminal.
	st.IO = stdio
	if o.XTrace {
		journal.SetTrace(st, true)
	}

	fns := builtins.Make(st)
	cls := classify.New(stdlibreg.Names())
	for name := range fns {
		cls.Predeclare(name)
	}
	// Go builtin functions classify as Go in call position (`delete(m, k)`)
	// — but only with Go punctuation after, so `make build` stays shell.
	// iff is grsh's lazy ternary intrinsic. panic, recover, print,
	// println, clear and new are here for the same reason as the rest:
	// left out, `panic("boom")` was run as a shell command named
	// `panic(boom)` and the script carried on (N-017).
	cls.Predeclare("len", "cap", "append", "delete", "copy", "make", "min", "max", "iff",
		"panic", "recover", "print", "println", "clear", "new")
	s := &Session{
		st:      st,
		cls:     cls,
		in:      interp.New(st, fns),
		explain: o.Explain,
		fns:     fns,
	}
	s.in.SetLoopLimit(o.MaxLoopIterations)
	st.SourceFn = s.RunFile
	// `type name` reports Go functions too; the interpreter is the one
	// that knows them.
	st.GoName = s.in.IsFunc
	return s
}

// StartJournal records what the session does from here on, as a run of script
// (`grsh --journal`). The caller ends the run, with the journal's Finish.
//
// It comes before the first line runs, and is not an Option, because it can
// fail, and then the script should not start: somebody asked for a record.
func (s *Session) StartJournal(script string, args []string, opt journal.Options) (*journal.Journal, error) {
	return s.withJournal(journal.Start(s.st, script, args, opt))
}

// ResumeJournal goes on with a recorded run (`grsh resume`). The session has to
// be one for the run's script and arguments, in its directory.
func (s *Session) ResumeJournal(r *journal.Run, opt journal.Options) (*journal.Journal, error) {
	return s.withJournal(journal.Resume(s.st, r, opt))
}

func (s *Session) withJournal(j *journal.Journal, err error) (*journal.Journal, error) {
	if err != nil {
		return nil, err
	}
	s.journal = j
	// The registry's functions are wrapped when they are looked up. These are
	// not looked up but bound, so they are bound again.
	s.in.WrapBuiltins(s.fns, j.WrapGo)
	return j, nil
}

// StartPlan makes the session one that shows what a script would do (`grsh
// --plan`). The caller ends it, with the Plan's Finish.
func (s *Session) StartPlan(opt journal.PlanOptions) *journal.Plan {
	p := journal.StartPlan(s.st, opt)
	s.in.WrapBuiltins(s.fns, p.WrapGo) // as in withJournal
	return p
}

// SetHistory gives the shell's `history` builtin the units to list. The
// REPL owns the history store; a session without one (a script) lists
// nothing.
func (s *Session) SetHistory(units func() []string) { s.st.History = units }

// LastStatus exposes the status of the last unit run. RunSource settles it
// when the unit ends (whatever ran last decides, N-027); during a unit it is
// the last shell pipeline's.
func (s *Session) LastStatus() int { return s.st.LastStatus }

// NeedsMore reports whether src is an incomplete input unit (unclosed
// block, mid-expression Go line, or trailing shell continuation). The REPL
// keeps reading lines while this is true. Classifier state is not mutated.
func (s *Session) NeedsMore(src string) bool { return s.cls.NeedsMore(src) }

// Pending reports the full continuation state of src — incompleteness,
// open-block depth, and the construct breadcrumb (["func greet", "for"]).
// One call serves both the REPL's continue-reading decision and its
// continuation prompt. Classifier state is not mutated.
func (s *Session) Pending(src string) classify.PendingInfo { return s.cls.Pending(src) }

// Idents lists every identifier the classifier currently knows — builtins,
// registry packages were seeded at construction, plus anything the user has
// declared since. The REPL completes on these.
func (s *Session) Idents() []string { return s.cls.Names() }

// Preview maps src into per-line Shell/Go/Blank chunks for display — the
// REPL's syntax highlighter runs it per refresh. Clone-based: classifier
// state is not mutated, and incomplete input still yields chunks.
func (s *Session) Preview(src string) []classify.Chunk { return s.cls.Preview(src) }

// Explaining reports whether the session was asked to explain its
// classification decisions (--explain). The writer itself stays private:
// the REPL does not print to it — a prompt has nowhere to put a stream of
// lines — it puts the same verdict in the hint lane instead (see hint.go),
// and this is how it knows the user asked for one.
func (s *Session) Explaining() bool { return s.explain != nil }

// IsAlias reports whether name is a defined shell alias (the highlighter
// treats aliases as known commands).
func (s *Session) IsAlias(name string) bool {
	_, ok := s.Alias(name)
	return ok
}

// Alias returns a shell alias's expansion — the literal right-hand side as
// defined, NOT the recursive resolution the executor performs (see
// shellexec.expandAlias): the REPL's hint lane shows what the user wrote,
// which is what they are looking to confirm while typing the name.
func (s *Session) Alias(name string) (string, bool) {
	v, ok := s.st.Aliases[name]
	return v, ok
}

// Inspect pretty-prints a top-level Go variable's type and value (the
// REPL's `?name` command).
func (s *Session) Inspect(name string) (string, bool) { return s.in.Inspect(name) }

// HasVar reports whether Inspect would find name, without the cost of
// rendering its value. The highlighter colors `?name` by it.
func (s *Session) HasVar(name string) bool { return s.in.HasVar(name) }

// VarInfo is Inspect's data half — a top-level variable's displayed type
// and its value as separate, unformatted strings. The tutor's `var`
// verifier grades against these rather than against Inspect's rendered
// line, so lesson content never depends on the inspector's cosmetics.
func (s *Session) VarInfo(name string) (typ, val string, ok bool) { return s.in.InspectParts(name) }

// JobCount reports how many background jobs are still live (running or
// stopped) — a prompt segment.
func (s *Session) JobCount() int {
	n := 0
	for _, j := range s.st.Jobs.Snapshot() {
		if j.State != shellexec.JobDone {
			n++
		}
	}
	return n
}

// Notifications drains "[1]  Done  cmd &" messages for finished background
// jobs; the REPL prints them before each prompt.
func (s *Session) Notifications() []string { return s.st.Jobs.Notifications() }

// SetInteractive enables job control: foreground pipelines run in their
// own process group so Ctrl+Z suspends them into the job table. Only the
// REPL turns this on.
func (s *Session) SetInteractive(on bool) { s.st.Interactive = on }

// SignalForeground delivers sig to the process group of the embedded
// foreground pipeline currently running (an editor's stop button). It
// is the one Session method that is safe to call from another
// goroutine while Eval blocks. Returns false when nothing signalable
// is running.
func (s *Session) SignalForeground(sig syscall.Signal) bool {
	return s.st.SignalForeground(sig)
}

// Interrupt is Ctrl+C for whatever the session is doing: it asks the
// evaluator to abandon the current unit at its next statement (a `for {}`
// in Go, the rest of a `;` list, a `wait`) and delivers SIGINT to the
// embedded foreground pipeline if one is running. Safe from any goroutine.
//
// It reports whether there was anything to interrupt. Nothing is raised
// while the session is idle: a request with no evaluation to take it
// would otherwise sit until the next unit and cancel that instead.
// (RunSource also clears stale requests on entry; not raising one is the
// first line of defence, the clear is the second.)
//
// The REPL calls this from its SIGINT goroutine. There the signal half is
// a no-op -- an interactive foreground job owns the terminal and gets the
// keystroke directly -- and only the request matters.
func (s *Session) Interrupt() bool {
	running := s.depth.Load() > 0
	if running {
		s.st.Interrupt()
	}
	signaled := s.st.SignalForeground(syscall.SIGINT)
	return running || signaled
}

// Kill is the escalation for a foreground pipeline that ignored
// Interrupt: SIGKILL to its process group, plus the same request to stop
// evaluating, so a loop does not simply start the next command.
func (s *Session) Kill() bool {
	running := s.depth.Load() > 0
	if running {
		s.st.Interrupt()
	}
	signaled := s.st.SignalForeground(syscall.SIGKILL)
	return running || signaled
}

// SettleJobs sees to it that the background jobs are started. A process that ends
// by os.Exit calls it first, or the job on a script's last line never runs.
func (s *Session) SettleJobs() { s.st.SettleJobs(os.Stderr) }

// KillJobs ends the session's background jobs with SIGKILL, returning
// how many it signalled. A host that is discarding a session calls it
// first: each job has its own process group, so nothing that ends the
// host's process reaches them (see shellexec.JobTable.KillAll).
//
// SIGKILL rather than the SIGHUP a login shell sends on exit, because
// the hosts that discard sessions are sandboxes -- the tutor's playground,
// the tour's per-visitor worker -- where a `nohup`'d or HUP-ignoring job
// outliving its playground is exactly the leak being closed.
func (s *Session) KillJobs() int { return s.st.Jobs.KillAll(syscall.SIGKILL) }

func (s *Session) RunFile(path string) error {
	b, err := os.ReadFile(path)
	if s.journal != nil {
		b, err = s.journal.Source(path, b, err)
	}
	if err != nil {
		return serr.Wrap(err, "op", "read script")
	}
	return s.RunSource(path, string(b))
}

// Eval runs a chunk of source (the -c flag, and the REPL seam for v2).
func (s *Session) Eval(src string) error {
	return s.RunSource("<eval>", src)
}

func (s *Session) RunSource(name, src string) (err error) {
	// Give the Go leg a status of its own.
	//
	// LastStatus is written only by shellexec, so before this a unit with no
	// shell command in it left whatever the last shell pipeline had set —
	// `false` followed by a perfectly good `fmt.Println(...)` kept reporting
	// [1] in the prompt, and status()/ok() in internal/builtins reported the
	// same stale value to Go code.
	//
	// The reconciliation runs deferred, and registered FIRST so it executes
	// LAST: the recover() below is registered after it and therefore runs
	// before it, meaning a panic has already been folded into err by the time
	// the status is decided. Registering here also covers the early parse
	// error returns above the interpreter call.
	//
	// The rule is bash's: a unit's status is that of whatever ran LAST
	// (N-027). Two counters on the shell state decide which leg that was,
	// so no inspection of chunk kinds is needed:
	//
	//	StatusSeq  ticks on every shell status write
	//	GoStmtSeq  = StatusSeq as of the last Go statement that ran no shell
	//
	//	unit                                     last to run    status
	//	false                                    shell          1
	//	false; x := 5                            Go             0
	//	out, err := $(grep z f)                  shell (inside) grep's
	//	  if err != nil { fmt.Println("none") }  Go             0
	//	for _, f := range fs { cp {f} d }        shell          cp's
	//	x := 1; false                            shell          1
	//
	// A statement that ran shell INSIDE it (a $() capture, a {expr}
	// interpolation) counts as shell, like bash's `x=$(false)`, so
	// `fmt.Println($(false))` still reports [1].
	//
	// This used to be "a mixed unit keeps its last shell pipeline's status",
	// which was right for a one-line prompt input but wrong for a script's
	// exit code. A script that caught a failed grep and handled it in Go
	// still exited 1.
	//
	// Only the FINAL status follows this rule. Inside the unit, status()/
	// ok()/$? still read the last shell pipeline, so Go code can test a
	// command's result after unrelated Go statements.

	// An interrupt request left over from before this unit is not for this
	// unit. One can be pending legitimately: a lone `sleep 10` killed by
	// Ctrl+C raises it and then simply finishes, with nothing left to
	// cancel. Only the OUTERMOST run clears -- a `source` nested inside a
	// running unit must not swallow a Ctrl+C aimed at that unit.
	if s.depth.Add(1) == 1 {
		s.st.TakeInterrupt()
	}
	defer s.depth.Add(-1)

	seq := s.st.StatusSeq
	defer func() {
		// Interrupted is 130 whichever leg was running. The shell leg
		// usually set that already (the child died of SIGINT), but an
		// interrupted Go loop set nothing, and a status of 1 -- "general
		// error" -- would be the wrong thing to show for a cancellation.
		if errors.Is(err, shellexec.ErrInterrupted) {
			s.st.SetStatus(128 + int(syscall.SIGINT))
			return
		}
		if _, isExit := errors.AsType[shellexec.ExitErr](err); isExit {
			return // `exit` carries its own code; the caller reads it from the error
		}
		// An error ends the unit, so it is the last thing that ran. That
		// holds even when a shell command ran before it: `true` followed by
		// a Go runtime error is a failed unit, not a successful one. Go
		// errors have no code of their own, so this uses the shell's
		// general-error 1.
		if err != nil {
			s.st.SetStatus(1)
			return
		}
		shellSpoke := s.st.StatusSeq != seq
		goLast := s.st.GoStmtSeq == s.st.StatusSeq
		if shellSpoke && !goLast {
			return // a shell command ran last; its status is the unit's status
		}
		// Either the unit ran no shell at all, or Go statements ran after
		// the last command, so whatever that command returned was already
		// seen and dealt with.
		s.st.SetStatus(0)
	}()

	// No stage of running a unit may take down the session: a REPL or an
	// embedding host has to survive any bug in grsh. Root-cause fixes
	// exist for the known panic vectors; this is the backstop. It covers
	// the front end as well as the evaluator -- it used to be installed
	// only after parsing, so `x := "a\` at a prompt (a slice-bounds panic
	// in the transform's string scan, found by FuzzSessionEvalGoOnly)
	// killed the shell outright. A front-end panic leaves the classifier
	// uncommitted, as any front-end failure does.
	defer func() {
		if r := recover(); r != nil {
			err = serr.New(fmt.Sprintf("grsh internal error: %v", r),
				"script", name, "stack", string(debug.Stack()))
		}
	}()

	// Classify on a clone and commit only once the input has fully parsed:
	// a chunk that opens a brace but then fails transform or go/parser
	// would otherwise leave the live classifier's depth incremented,
	// wedging the REPL into demanding phantom closing braces forever.
	cls := s.cls.Clone()
	cls.Sourced = s.sourcedFiles()
	chunks, err := cls.File(src)
	if err != nil {
		// The classifier reports a line number without a file; this is
		// where the file is known, so the error gets the same `name:line`
		// location as every other (N-044).
		fields := []string{"stage", "classify"}
		if n, ok := serr.WrapAsSErr(err).GetAttribute("lineno"); ok {
			fields = append(fields, "loc", fmt.Sprintf("%s:%v", name, n))
		}
		return ParseError{Err: serr.Wrap(err, fields...)}
	}
	if s.explain != nil {
		for _, ch := range chunks {
			if ch.Kind == classify.Blank {
				continue
			}
			fmt.Fprintf(s.explain, "%s:%d-%d\t%-5s\trule=%s\t%s\n",
				name, ch.StartLine, ch.EndLine, ch.Kind, ch.Rule, firstLine(ch.Text))
		}
	}

	res, err := transform.File(name, chunks, s.tabLen)
	if err != nil {
		return ParseError{Err: err}
	}

	fset := token.NewFileSet()
	astf, err := parser.ParseFile(fset, name, res.GoSrc, parser.SkipObjectResolution)
	if err != nil {
		return ParseError{Err: goParseErr(err, res, src)}
	}

	// The input is syntactically valid: commit the classifier state.
	// Runtime failures below still commit — REPL units are depth-balanced
	// by construction (NeedsMore), and shell side effects already ran.
	s.cls = cls

	s.tabLen += len(res.Tab)
	s.in.AddTab(res.Tab)

	if err := s.in.RunUnitSource(fset, astf, res.OrigCol, src); err != nil {
		if _, isExit := errors.AsType[shellexec.ExitErr](err); isExit {
			return err
		}
		// Returned bare, like an exit: there is no script position worth
		// attaching to "the user pressed Ctrl+C", and callers match it
		// with errors.Is either way.
		if errors.Is(err, shellexec.ErrInterrupted) {
			return shellexec.ErrInterrupted
		}
		return serr.Wrap(err, "script", name)
	}
	return nil
}

// goParseErr formats a go/parser error list. The //line directive means
// the file and line already point into the .grsh source; the column is
// the emitted program's and goes through res.OrigCol, which differs from
// it only on lines the transform rewrote. A zero column (go/token's
// "unknown") is left off rather than printed as `:0`.
//
// When the failing line is a bash control statement -- `if [ -f x ];
// then`, `for i in 1 2 3; do` -- go/parser's complaint ("expected type,
// found ';'") is accurate and no help, so the grsh spelling is appended
// (see bashSyntaxHint). src is the unit's source, for reading that line.
func goParseErr(err error, res *transform.Result, src string) error {
	if list, ok := err.(scanner.ErrorList); ok && len(list) > 0 {
		e := list[0]
		loc := fmt.Sprintf("%s:%d", e.Pos.Filename, e.Pos.Line)
		if col := res.OrigCol(e.Pos.Line, e.Pos.Column); col > 0 {
			loc = fmt.Sprintf("%s:%d", loc, col)
		}
		msg := e.Msg
		if h := bashSyntaxHint(srcLine(src, e.Pos.Line)); h != "" {
			msg += " — " + h
		}
		return serr.New(msg, "loc", loc)
	}
	return err
}

// srcLine returns 1-based line n of src, or "" when out of range.
func srcLine(src string, n int) string {
	for i := 1; ; i++ {
		ln, rest, more := strings.Cut(src, "\n")
		if i == n {
			return ln
		}
		if !more {
			return ""
		}
		src = rest
	}
}

// bashSyntaxHint recognises the bash control forms that classify as Go
// -- they start with a Go keyword -- and then fail go/parser with a
// message about Go's grammar. It returns the grsh spelling, or "" for a
// line that is not one of them (N-002). The tests are on the shape bash
// requires (`; then`, ` in ` with `do`), so a genuine Go typo on an if
// or for line is left with go/parser's own message.
func bashSyntaxHint(line string) string {
	t := strings.TrimSpace(line)
	word, rest, _ := strings.Cut(t, " ")
	hasWord := func(w string) bool {
		for _, f := range strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '\t' || r == ';' }) {
			if f == w {
				return true
			}
		}
		return false
	}
	switch word {
	case "if":
		if hasWord("then") || strings.HasPrefix(rest, "[ ") || strings.HasPrefix(rest, "[[ ") {
			return `if is Go's: if exists("x") { ... }, or if status() == 0 { ... } after a command`
		}
	case "for":
		if hasWord("do") || hasWord("in") {
			return `for is Go's: for _, i := range []int{1, 2, 3} { ... }, or for i := 1; i <= 3; i++ { ... }`
		}
	case "switch", "case":
		if hasWord("in") {
			return `case is Go's switch: switch x { case "a": ... }`
		}
	}
	return ""
}

func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i] + " ..."
		}
	}
	return s
}
