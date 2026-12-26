package main

import (
	"flag"
	"fmt"
	"os"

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
	if err != nil {
		fmt.Fprintf(os.Stderr, "grsh: %s: run %s: %s\n", verb, r.ID, shellexec.UserText(err))
		return 2
	}
	j.CatchSignals()
	err = sess.RunFile(r.Name)
	if opt.Abandon {
		// How the script ends is no news: it has failed before, in the same
		// way. What counts is how the cleanups went.
		return finish(j, 0, err)
	}
	return finish(j, exitCode(sess, err, debug), err)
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
