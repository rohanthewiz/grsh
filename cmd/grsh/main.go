// grsh is a Go-powered shell scripting language.
//
//	grsh                     interactive REPL (when stdin is a terminal)
//	grsh script.grsh [args...]
//	grsh -c "ls | wc -l"
//	echo "ls" | grsh         run a script from stdin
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
		flagNoHold  = flag.Bool("no-hold", false, "with --journal: run the deferred calls at a failure. The run cannot be resumed then")
	)
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: grsh [flags] script.grsh [args...]\n   or: grsh -c \"commands\"\n   or: grsh                (interactive; reads stdin when piped)\n   or: grsh tutor [chapter] (interactive tutorial)\n   or: grsh runs           (what scripts run with --journal did)\n   or: grsh resume script.grsh (go on with a run that failed)\n   or: grsh abandon script.grsh (run its deferred calls instead)\n\nFlags:\n")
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

	var err error
	var sess *runner.Session
	var jrnl *journal.Journal
	switch {
	case *flagC != "":
		sess = runner.NewSession(runner.Options{ScriptName: "grsh", ScriptArgs: flag.Args(), Explain: explain, XTrace: *flagXTrace})
		err = sess.Eval(*flagC)
	case flag.NArg() > 0:
		script := flag.Arg(0)
		sess = runner.NewSession(runner.Options{ScriptName: script, ScriptArgs: flag.Args()[1:], Explain: explain, XTrace: *flagXTrace})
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
		sess = runner.NewSession(runner.Options{ScriptName: "<stdin>", Explain: explain, XTrace: *flagXTrace})
		err = sess.RunSource("<stdin>", string(src))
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
// The jobs are settled on both sides of it. Before, so that a job which is over
// at once has its end in the record. After, for a job that a resume held back
// until it was sure to go on, which for one on the last line is in Finish.
func finish(sess *runner.Session, j *journal.Journal, code int, err error) int {
	sess.SettleJobs()
	end := j.Finish(code, err)
	sess.SettleJobs()
	journal.Report(os.Stderr, j.ID(), end.Passed)
	fmt.Fprint(os.Stderr, end.Note)
	return end.Status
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
