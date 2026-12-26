package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// resumeCommand is `grsh resume` and `grsh abandon`, which go on with a run that
// --journal recorded. Both run the script again from the top. The journal
// answers for what has happened already, so for the rest of it this is a script
// run like any other. See internal/journal/replay.go.
//
// It returns the exit status: the script's, or 2 if there is nothing to go on
// with.
func resumeCommand(verb string, args []string, xtrace, debug bool) int {
	fs := flag.NewFlagSet("grsh "+verb, flag.ContinueOnError)
	opt := journal.Options{Warn: os.Stderr, Abandon: verb == "abandon"}
	what := "go on with a script that failed, from the command that did"
	if opt.Abandon {
		what = "run the deferred calls of a script that failed, and close the run"
	} else {
		fs.BoolVar(&opt.NoHold, "no-hold", false, "if it fails again, run the deferred calls. The run cannot be resumed then")
		fs.StringVar(&opt.From, "from", "", "go on from this `line`, as in grsh runs show: 12, lib.grsh:12, 12.3 for the third\ncommand there, or end for after the last one")
		fs.StringVar(&opt.InDoubt, "in-doubt", "", "what to do about a command that had no end: `rerun` it, or take it as done")
		opt.Ask = terminal()
	}
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: grsh %s [flags] SCRIPT\n   or: grsh %s [flags] RUN\n\n%s. SCRIPT stands for its newest run, and RUN is a name from grsh runs.\n", verb, verb, what)
		fs.PrintDefaults()
	}
	name, err := parseAround(fs, args)
	if err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2 // the flag package has said what is wrong
	}
	if name == "" {
		fs.Usage()
		return 2
	}
	if opt.InDoubt != "" && opt.InDoubt != journal.Rerun && opt.InDoubt != journal.Done {
		fmt.Fprintf(os.Stderr, "grsh: --in-doubt is %s or %s\n", journal.Rerun, journal.Done)
		return 2
	}

	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "grsh: %s: %s\n", verb, shellexec.UserText(err))
		return 2
	}
	r, err := journal.Find(name)
	if err != nil {
		return fail(err)
	}
	// Everything is relative to where the run was started, the name of the
	// script to begin with.
	if err := os.Chdir(r.Cwd); err != nil {
		return fail(err)
	}
	// Under the same name, too. A directory can have several, by symlinks, and
	// $PWD is how a process knows the one it was entered by. The script may have
	// put it into a file name, and the fingerprints of its commands have it.
	if err := os.Setenv("PWD", r.Cwd); err != nil {
		return fail(err)
	}
	sess := runner.NewSession(runner.Options{ScriptName: r.Name, ScriptArgs: r.Args, XTrace: xtrace})
	j, err := sess.ResumeJournal(r, opt)
	if errors.Is(err, journal.ErrQuit) {
		fmt.Fprintln(os.Stderr, "Nothing was run, and the run is as it was.")
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "grsh: %s: run %s: %s\n", verb, r.ID, shellexec.UserText(err))
		return 2
	}
	j.CatchSignals()
	err = sess.RunFile(r.Name)
	if opt.Abandon {
		// How the script ends is no news: it has failed before, in the same
		// way. What counts is how the cleanups went.
		return finish(sess, j, 0, err)
	}
	return finish(sess, j, exitCode(sess, err, debug), err)
}

// terminal returns the function that asks a question at the terminal, for
// journal.Options, or nil if there is none. Both ways have to be one: a question
// that goes to a log file is not going to be answered.
func terminal() func(question string, answers []string) int {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stderr.Fd())) {
		return nil
	}
	return func(question string, answers []string) int {
		fmt.Fprintf(os.Stderr, "grsh: %s\n", question)
		for {
			for _, a := range answers {
				fmt.Fprintf(os.Stderr, "  [%s]%s", a[:1], a[1:])
			}
			fmt.Fprint(os.Stderr, ": ")
			line, ok := readTypedLine()
			for i, a := range answers {
				// The letter, or as much of the answer as somebody cares to type.
				if line != "" && strings.HasPrefix(a, strings.ToLower(line)) {
					return i
				}
			}
			if !ok {
				fmt.Fprintln(os.Stderr)
				return len(answers) - 1 // Ctrl+D is to quit
			}
		}
	}
}

// readTypedLine reads a line from stdin, and not a byte more. What is typed ahead
// is for the script.
func readTypedLine() (line string, ok bool) {
	var b [1]byte
	for {
		if n, err := os.Stdin.Read(b[:]); n == 0 || err != nil {
			return "", false
		}
		if b[0] == '\n' {
			return strings.TrimSpace(line), true
		}
		line += string(b[:])
	}
}

// parseAround parses args with flags before and after the one name in them:
// `grsh resume script.grsh --no-hold` is as natural as the other way round, and
// the script's own arguments come from the journal, so nothing else can be
// meant.
func parseAround(fs *flag.FlagSet, args []string) (name string, err error) {
	for {
		if err := fs.Parse(args); err != nil {
			return "", err
		}
		if fs.NArg() == 0 {
			return name, nil
		}
		if name != "" {
			err := fmt.Errorf("one script or run at a time, and not %s and %s", name, fs.Arg(0))
			fmt.Fprintf(os.Stderr, "grsh: %v\n", err)
			return "", err
		}
		name, args = fs.Arg(0), fs.Args()[1:]
	}
}
