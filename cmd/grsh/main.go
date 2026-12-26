// grsh is a Go-powered shell scripting language.
//
//	grsh                     interactive REPL (when stdin is a terminal)
//	grsh script.grsh [args...]
//	grsh -c "ls | wc -l"
//	echo "ls" | grsh         run a script from stdin
//	grsh --plan script.grsh  print what a script would do
//	grsh --journal script.grsh   run a script and record what it does
//	grsh runs                the recorded runs
//	grsh resume script.grsh  go on with a run that failed
//	grsh abandon script.grsh run the cleanups of one, and nothing else
//
// Scripts may start with a shebang: #!/usr/bin/env grsh
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/repl"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/tutor"
	"github.com/rohanthewiz/grsh/internal/zshimport"
	"github.com/rohanthewiz/logger"
	"golang.org/x/term"
)

const version = "0.2.0-dev"

func main() {
	var (
		flagC       = flag.String("c", "", "run this command string and exit")
		flagVersion = flag.Bool("version", false, "print version and exit")
		flagDebug   = flag.Bool("debug", false, "verbose error output")
		flagExplain = flag.Bool("explain", false, "print each line's shell/Go classification and the rule that decided it (interactively: show it in the hint line)")
		flagNoRC    = flag.Bool("norc", false, "skip ~/.grshrc at interactive startup")
		flagXTrace  = flag.Bool("x", false, "print each command on stderr before it runs, like xtrace(true)")
		flagJournal = flag.Bool("journal", false, "record what the script does, so that grsh resume can go on with it if it fails")
		flagPlan    = flag.Bool("plan", false, "print the commands of the script instead of running them. A preview: each is taken to succeed")
		flagPlanRun = flag.String("plan-run", "", "with --plan: the `programs` that may run when the script needs their output, as in git,date")
		flagNoHold  = flag.Bool("no-hold", false, "with --journal: run the deferred calls at a failure. The run cannot be resumed then")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: grsh [flags] script.grsh [args...]\n   or: grsh -c \"commands\"\n   or: grsh                (interactive; reads stdin when piped)\n   or: grsh tutor [chapter] (interactive tutorial)\n   or: grsh --plan script.grsh (print what a script would do)\n   or: grsh runs           (what scripts run with --journal did)\n   or: grsh resume script.grsh (go on with a run that failed)\n   or: grsh abandon script.grsh (run its deferred calls instead)\n\nFlags:\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *flagVersion {
		fmt.Println("grsh " + version)
		return
	}
	debug := *flagDebug || os.Getenv("GRSH_DEBUG") != ""
	var explain io.Writer
	if *flagExplain {
		explain = os.Stderr
	}

	// Subcommands are dispatched before any session is built: each one
	// owns its own session setup (the tutor tees the session's output so
	// it can grade what a step printed).
	if flag.NArg() > 0 {
		switch flag.Arg(0) {
		case "init": // translate the user's zsh startup files into ~/.grshrc
			os.Exit(zshimport.Run(os.Stdout, os.Stderr))
		case "tutor": // interactive, in-REPL tutorial
			os.Exit(tutor.Run(version, flag.Args()[1:], os.Stdout, os.Stderr))
		case "runs": // list, show and remove what --journal recorded
			os.Exit(journal.RunsCommand(flag.Args()[1:], os.Stdout, os.Stderr))
		case "resume", "abandon": // go on with a run that --journal recorded
			os.Exit(resumeCommand(flag.Arg(0), flag.Args()[1:], *flagXTrace, debug))
		}
	}
	// A run is something to come back to, and that takes a script that will
	// still be there. Refused and not ignored: somebody wanted a record.
	if *flagJournal && (*flagC != "" || flag.NArg() == 0) {
		fmt.Fprintln(os.Stderr, "grsh: --journal needs a script file")
		os.Exit(2)
	}
	if *flagNoHold && !*flagJournal {
		fmt.Fprintln(os.Stderr, "grsh: --no-hold is for --journal: without it nothing is held")
		os.Exit(2)
	}

	// Refused before anything runs. With one of these ignored, somebody who wants
	// a preview would get the real thing, or a record of nothing.
	switch interactive := *flagC == "" && flag.NArg() == 0 && term.IsTerminal(int(os.Stdin.Fd())); {
	case *flagPlan && *flagJournal:
		fmt.Fprintln(os.Stderr, "grsh: --plan does nothing that --journal could record. Use one of them")
		os.Exit(2)
	case *flagPlan && interactive:
		fmt.Fprintln(os.Stderr, "grsh: --plan needs a script")
		os.Exit(2)
	case *flagPlanRun != "" && !*flagPlan:
		fmt.Fprintln(os.Stderr, "grsh: --plan-run is for --plan")
		os.Exit(2)
	}

	var err error
	var sess *runner.Session
	var jrnl *journal.Journal
	var plan *journal.Plan
	// newSession is for what is not the prompt.
	newSession := func(name string, args []string) *runner.Session {
		s := runner.NewSession(runner.Options{ScriptName: name, ScriptArgs: args, Explain: explain, XTrace: *flagXTrace})
		if *flagPlan {
			run := strings.FieldsFunc(*flagPlanRun, func(r rune) bool { return r == ',' || r == ' ' })
			plan = s.StartPlan(journal.PlanOptions{Out: os.Stdout, Run: run, Ask: terminal()})
		}
		return s
	}
	switch {
	case *flagC != "":
		sess = newSession("grsh", flag.Args())
		err = sess.Eval(*flagC)
	case flag.NArg() > 0:
		script := flag.Arg(0)
		sess = newSession(script, flag.Args()[1:])
		if *flagJournal {
			// A script that is not there gets RunFile's error, and no run.
			if _, serr := os.Stat(script); serr == nil {
				var jerr error
				if jrnl, jerr = sess.StartJournal(script, flag.Args()[1:], journal.Options{Warn: os.Stderr, NoHold: *flagNoHold}); jerr != nil {
					fmt.Fprintf(os.Stderr, "grsh: --journal: %s\n", shellexec.UserText(jerr))
					os.Exit(2)
				}
				jrnl.CatchSignals()
			}
		}
		err = sess.RunFile(script)
	case term.IsTerminal(int(os.Stdin.Fd())):
		sess = runner.NewSession(runner.Options{ScriptName: "grsh", Explain: explain, XTrace: *flagXTrace})
		code := repl.Run(sess, version, *flagNoRC)
		sess.SettleJobs()
		os.Exit(code)
	default:
		// Piped stdin: run it as a script (echo "ls" | grsh).
		src, rerr := io.ReadAll(os.Stdin)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "grsh: %v\n", rerr)
			os.Exit(2)
		}
		sess = newSession("<stdin>", nil)
		err = sess.RunSource("<stdin>", string(src))
	}

	if plan != nil {
		os.Exit(finishPlan(sess, plan, err, debug))
	}
	code := exitCode(sess, err, debug)
	if jrnl == nil {
		sess.SettleJobs()
	} else {
		// A syntax error is found before the first line runs, and leaves
		// nothing to record. One in a sourced file comes later.
		if _, ok := errors.AsType[runner.ParseError](err); ok && jrnl.Empty() {
			jrnl.Discard()
		} else {
			code = finish(sess, jrnl, code, err)
		}
	}
	os.Exit(code)
}

// finish closes a recorded run and says what there is to say about it. It
// returns the exit status.
//
// The jobs are settled before that. Then one that is over at once has its end in the
// record, and one that something is lost of has that. ScriptOver comes first, since
// it starts the jobs that a resume held back until it was sure to go on.
func finish(sess *runner.Session, j *journal.Journal, code int, err error) int {
	j.ScriptOver()
	sess.SettleJobs()
	end := j.Finish(code, err)
	journal.Report(os.Stderr, j.ID(), end.Passed)
	fmt.Fprint(os.Stderr, end.Note)
	return end.Status
}

// finishPlan is finish for `grsh --plan`.
func finishPlan(sess *runner.Session, plan *journal.Plan, err error, debug bool) int {
	code := 0
	if !errors.Is(err, shellexec.ErrInterrupted) { // that is the plan, which says why itself
		code = exitCode(sess, err, debug)
	}
	sess.SettleJobs()
	note, code := plan.Finish(code, err)
	fmt.Fprint(os.Stderr, note)
	return code
}

// exitCode is what grsh exits with after a script that ended by err. An error
// that is not an exit is printed.
func exitCode(sess *runner.Session, err error, debug bool) int {
	if err == nil {
		// bash semantics: a script's exit status is its last command's
		// status. `grsh -c 'false' && ...` must behave like `sh -c`.
		return sess.LastStatus()
	}
	if xe, ok := errors.AsType[shellexec.ExitErr](err); ok {
		return xe.Code
	}
	if debug {
		logger.LogErr(err)
	} else {
		fmt.Fprintf(os.Stderr, "grsh: %s\n", runner.UserMessage(err))
	}
	if _, ok := errors.AsType[runner.ParseError](err); ok {
		return 1
	}
	return 2
}
