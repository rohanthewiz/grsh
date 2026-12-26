package journal

import (
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// What is said about a run that failed: at its end, and by `grsh runs show`.

// note is what is said on stderr when a run fails: what is waiting, and how to go
// on.
func (r *Run) note() string {
	if r.State == outcomeOK || r.State == outcomeAbandoned || r.Stopped != "" || r.noHold {
		return ""
	}
	at, _, perr := r.propose()
	p := r.pointAt(at)
	if (r.how == howExit || r.how == howEnd) && !r.did() && len(r.Held) == 0 {
		return "" // it printed how to use it, and then `exit 2`
	}
	var b strings.Builder
	switch at := locText(p.loc); {
	case r.how == howErrexit && r.event != 0:
		fmt.Fprintf(&b, "grsh: %s: %s failed (status %d)\n", at, p.text, r.Status)
	case r.how == howSignal && p.text != "":
		fmt.Fprintf(&b, "\ngrsh: %s: %s was interrupted\n", at, p.text) // after the ^C
	case r.how == howSignal:
		fmt.Fprint(&b, "\ngrsh: interrupted\n")
	case r.how == howExit, r.how == howEnd:
		fmt.Fprintf(&b, "grsh: the script ended with status %d\n", r.Status)
	}
	them := "the cleanup"
	fmt.Fprintf(&b, "  %s done.", plural(p.done, "command"))
	if n := len(r.Held); n > 0 {
		is, has := "is", "has"
		if n > 1 {
			is, has, them = "are", "have", "the cleanups"
		}
		fmt.Fprintf(&b, " %s %s waiting and %s NOT run:\n%s", plural(n, "cleanup"), is, has, heldList(r.Held))
	} else {
		b.WriteString("\n")
	}
	if perr != nil {
		fmt.Fprintf(&b, "  It cannot be resumed: %s.\n", perr)
	} else if r.input != "" && (p.done > 0 || p.text != "") {
		b.WriteString("  It had piped input. A resumed run does not get again what was read of that.\n")
	}
	w := tabwriter.NewWriter(&b, 0, 0, 4, ' ', 0)
	name := shellexec.QuoteWord(r.Name)
	if perr == nil {
		fmt.Fprintf(w, "  grsh resume %s\t%s\n", name, r.goesOn())
	}
	if len(r.Held) > 0 {
		fmt.Fprintf(w, "  grsh abandon %s\trun %s and close the run\n", name, them)
	}
	_ = w.Flush()
	return b.String()
}

// goesOn says where a resume goes on: "continue from line 31". It is for a run that
// has a point to propose.
func (r *Run) goesOn() string {
	at, since, _ := r.propose()
	p := r.pointAt(at)
	s := r.pointText(p)
	asks := len(since) > 0 || r.State == stateCrashed && (p.text != "" || r.rebooted())
	for i := range r.Events {
		e := &r.Events[i]
		asks = asks || e.Kind == string(kindJob) && e.Ended.IsZero() && e.Seq < p.at && !e.lost.certain()
	}
	if asks {
		s += ", with a question first"
	}
	return s
}

func (r *Run) pointText(p point) string {
	switch {
	case p.text != "":
		return "continue from " + r.place(p.loc)
	case p.in:
		return "continue in the file of " + r.place(p.loc)
	case p.done == 0:
		return "start again"
	}
	return "continue after " + r.place(p.loc)
}

// place is a line of the script, or of a file that it sources.
func (r *Run) place(l shellexec.Loc) string {
	if l.File == r.Name {
		return fmt.Sprintf("line %d", l.Line)
	}
	return locText(l)
}

// heldList has a line for each deferred call, the next one to run first.
func heldList(held []deferral) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	for i := range held {
		d := held[len(held)-1-i]
		fmt.Fprintf(w, "    %s\t%s\n", locText(d.loc), d.text)
	}
	_ = w.Flush()
	return b.String()
}

// eventList has a line for each of the commands.
func eventList(r *Run, es ...*Event) string {
	var b strings.Builder
	w := tabwriter.NewWriter(&b, 0, 0, 3, ' ', 0)
	const most = 12
	for i, e := range es {
		if len(es) > most && i == most/2 {
			fmt.Fprintf(w, "    ...\t\t%d more\n", len(es)-most)
		}
		if len(es) > most && i >= most/2 && i < len(es)-most/2 {
			continue
		}
		state := "ok"
		switch {
		case e.Ended.IsZero():
			state = "no end"
		case e.Status != 0:
			state = fmt.Sprintf("status %d", e.Status)
		}
		fmt.Fprintf(w, "    %s\t%s\t%s\n", r.specText(e), state, e.Text)
	}
	_ = w.Flush()
	return b.String()
}

// specText is where the command is, for people, and in a way that --from takes.
func (r *Run) specText(e *Event) string {
	s := r.spec(e)
	if e.Loc.File == r.Name {
		s = strings.TrimSuffix(locText(e.Loc), fmt.Sprint(e.Loc.Line)) + s
	}
	return s
}
