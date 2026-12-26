package journal

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

const runsUsage = `usage: grsh runs             list the recorded runs, newest first
   or: grsh runs show [RUN]  what a run did; without RUN, the newest
   or: grsh runs rm RUN...   delete runs

RUN is a name from the list, or its last four letters.
A run is recorded with grsh --journal script.grsh, in ~/.grsh_runs.
One that failed goes on with grsh resume, and is cleaned up by grsh abandon.
`

// RunsCommand is `grsh runs`. It returns the exit status.
func RunsCommand(args []string, out, errOut io.Writer) int {
	usage := func() int {
		fmt.Fprint(errOut, runsUsage)
		return 2
	}
	root, err := Root()
	if err == nil {
		switch {
		case len(args) == 0:
			err = listRuns(root, out)
		case args[0] == "show" && len(args) <= 2:
			err = showRun(root, strings.Join(args[1:], ""), out)
		case args[0] == "rm" && len(args) > 1:
			err = removeRuns(root, args[1:], errOut)
		default:
			return usage()
		}
	}
	if err != nil {
		fmt.Fprintf(errOut, "grsh: runs: %s\n", shellexec.UserText(err))
		return 1
	}
	return 0
}

func listRuns(root string, out io.Writer) error {
	ids, err := runIDs(root)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		fmt.Fprintln(out, "No runs yet. grsh --journal script.grsh records one.")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "RUN\tSTATE\tCOMMANDS\tSCRIPT")
	for _, id := range ids {
		r, err := readRun(root, id)
		if err != nil {
			// One that cannot be read must not hide the others.
			fmt.Fprintf(w, "%s\tunreadable\t\t%s\n", id, serr.WrapAsSErr(err).GetError())
			continue
		}
		n := 0
		for i := range r.Events {
			if r.Events[i].Command() {
				n++
			}
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", id, r.stateText(), n, r.commandLine(filepath.Base(r.Script)))
	}
	return w.Flush()
}

// stateText is the state with the status, where that says more, and with what is
// still to be done.
func (r *Run) stateText() string {
	s := r.State
	if s == outcomeFailed {
		s = fmt.Sprintf("failed (%d)", r.Status)
	}
	if n := len(r.Held); n > 0 {
		s += fmt.Sprintf(", %s waiting", plural(n, "cleanup"))
	}
	return s
}

// commandLine is what was run, with script for the script.
func (r *Run) commandLine(script string) string {
	if r.Script == "" {
		return "(gone before it began)" // killed while the journal was being made
	}
	words := []string{shellexec.QuoteWord(script)}
	for _, a := range r.Args {
		words = append(words, shellexec.QuoteWord(a))
	}
	return strings.Join(words, " ")
}

func showRun(root, name string, out io.Writer) error {
	if name == "" {
		ids, err := runIDs(root)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return serr.New("there are no runs yet")
		}
		name = ids[0]
	}
	id, err := findRun(root, name)
	if err != nil {
		return err
	}
	r, err := readRun(root, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "run      %s\nscript   %s\nin       %s\n", r.ID, r.commandLine(r.Script), r.Cwd)
	if !r.Started.IsZero() {
		fmt.Fprintf(out, "started  %s\n", r.Started.Format("2006-01-02 15:04:05"))
	}
	fmt.Fprintf(out, "state    %s", r.stateText())
	if !r.Ended.IsZero() {
		fmt.Fprintf(out, ", after %s", roundTime(r.Ended.Sub(r.Started)))
	}
	if r.Error != "" {
		fmt.Fprintf(out, ": %s", r.Error)
	}
	fmt.Fprintln(out)
	if r.Attempt > 1 {
		fmt.Fprintf(out, "attempts %d, of which this is the last, with what it did not have to do again\n", r.Attempt)
	}
	if r.Stopped != "" {
		fmt.Fprintf(out, "NOTE     the recording stopped early: %s\n", r.Stopped)
	}
	if len(r.Held) > 0 {
		fmt.Fprintf(out, "waiting  not run yet, and run by grsh abandon %s:\n%s", r.short(), heldList(r.Held))
	}
	if _, _, err := r.propose(); err == nil {
		fmt.Fprintf(out, "resume   grsh resume %s would %s\n", r.short(), r.goesOn())
	}

	fmt.Fprintln(out)
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	values, cut := 0, false
	var unstarted strings.Builder
	for i := range r.Events {
		e := &r.Events[i]
		if !e.Command() {
			values++
			continue
		}
		state, took := "ok", ""
		switch {
		case e.Ended.IsZero() && r.State == stateRunning:
			state = "running"
		case e.Kind == string(kindSource) && e.Until == 0:
			state = "cut off" // the script ended in the file
		case e.lost.certain():
			state = "not started" // or no more than what is in front of that
		case e.Ended.IsZero():
			state, cut = "no end", true
		case e.Status != 0:
			state = fmt.Sprintf("status %d", e.Status)
		}
		if e.lost.Rest != "" {
			fmt.Fprintf(&unstarted, "  %s  %s\n", r.specText(e), e.lost.Rest)
		}
		if !e.Ended.IsZero() {
			took = roundTime(e.Ended.Sub(e.Started)).String()
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", r.specText(e), state, took, e.Text)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if cut && r.Stopped == "" { // otherwise it is the journal that was gone
		fmt.Fprint(out, "\nno end: grsh was gone before the command was. It may have done its work, or part of it.\n")
	}
	if unstarted.Len() > 0 {
		fmt.Fprintf(out, "\nnot started, since grsh was gone before it was their turn:\n%s", unstarted.String())
	}
	if values > 0 {
		fmt.Fprintf(out, "\n%d value(s) that the script read are recorded too: times, files, globs.\n", values)
	}
	return nil
}

func locText(l shellexec.Loc) string {
	if l.File == "" {
		return "-"
	}
	return fmt.Sprintf("%s:%d", filepath.Base(l.File), l.Line)
}

// roundTime keeps three digits or so.
func roundTime(d time.Duration) time.Duration {
	for _, unit := range []time.Duration{time.Second, time.Millisecond, time.Microsecond} {
		if d >= unit {
			return d.Round(unit / 100)
		}
	}
	return d
}

// short is the part of the run's name that is enough to tell it apart.
func (r *Run) short() string { return r.ID[strings.LastIndexByte(r.ID, '-')+1:] }

func removeRuns(root string, names []string, errOut io.Writer) error {
	// All of them are looked up first: a typo in the third must not come out
	// when two are gone.
	var ids []string
	for _, n := range names {
		id, err := findRun(root, n)
		if err != nil {
			return err
		}
		ids = append(ids, id)
	}
	for _, id := range ids {
		// Not refused, since that is what was asked for. But it is the last
		// that anybody will hear of these.
		r, rerr := readRun(root, id)
		if err := removeRun(root, id); err != nil {
			return err
		}
		if rerr == nil && len(r.Held) > 0 {
			fmt.Fprintf(errOut, "grsh: runs: %s is gone, and %s of it will never run:\n%s", id, plural(len(r.Held), "cleanup"), heldList(r.Held))
		}
	}
	return nil
}

// reportMax is how many failures Report lists.
const reportMax = 10

// Report prints the failures that a script went on after. Such a run looks
// like a success, and this is where the journal earns its keep without anybody
// asking it: nothing else says that `git tag` failed in the middle.
func Report(w io.Writer, runID string, passed []Failure) {
	if len(passed) == 0 {
		return
	}
	// A command in a loop is one line, with how often.
	type line struct {
		Failure
		times int
	}
	var ls []line
	at := map[string]int{}
	for _, f := range passed {
		key := fmt.Sprint(f.Loc, f.Status, f.Text)
		if i, ok := at[key]; ok {
			ls[i].times++
			continue
		}
		at[key] = len(ls)
		ls = append(ls, line{f, 1})
	}
	noun := "commands"
	if len(passed) == 1 {
		noun = "command"
	}
	fmt.Fprintf(w, "grsh: %d %s failed, and the script went on:\n", len(passed), noun)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for i, l := range ls {
		if i == reportMax {
			break
		}
		times := ""
		if l.times > 1 {
			times = fmt.Sprintf("  (%d times)", l.times)
		}
		fmt.Fprintf(tw, "  %s\tstatus %d\t%s%s\n", locText(l.Loc), l.Status, l.Text, times)
	}
	_ = tw.Flush()
	if n := len(ls) - reportMax; n > 0 {
		fmt.Fprintf(w, "  and %d more\n", n)
	}
	id := runID[strings.LastIndexByte(runID, '-')+1:]
	fmt.Fprintf(w, "  All of it:               grsh runs show %s\n  Again from one of them:  grsh resume %s --from LINE\n", id, id)
}
