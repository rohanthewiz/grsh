package shellexec

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/serr"
)

// runLineSplit is runLine with stdout and stderr kept apart: it runs one
// command line against buffer stdio, returning
// what it printed on each stream and its status.
func runLineSplit(t *testing.T, st *State, line string) (stdout, stderr string, status int) {
	t.Helper()
	list, err := shellparse.Parse(line)
	if err != nil {
		t.Fatalf("Parse(%q): %v", line, err)
	}
	var out, errb bytes.Buffer
	status, err = Run(st, list, nil, Stdio{In: eofReader{}, Out: &out, Err: &errb})
	if err != nil {
		t.Fatalf("Run(%q): %v", line, err)
	}
	return out.String(), errb.String(), status
}

// TestSpecialParamsExpand pins $?, $$ and $! as real expansions. Before
// they were handled, all three fell through parseDollar's default case and
// printed literally -- `echo $?` answered "$?" -- which is the worst kind
// of incompatibility: no error, just a wrong answer.
func TestSpecialParamsExpand(t *testing.T) {
	st := NewState()
	pid := strconv.Itoa(os.Getpid())

	// $? reads the status of the pipeline that just finished, including
	// one earlier on the same line.
	st.SetStatus(7)
	if got := expand(t, st, `echo $? ${?} "s=$?"`); strings.Join(got, "|") != "echo|7|7|s=7" {
		t.Errorf("$? forms = %q, want status 7 in all three", got)
	}
	if out, _, _ := runLineSplit(t, st, `false; echo $?`); out != "1\n" {
		t.Errorf("`false; echo $?` printed %q, want 1", out)
	}
	if out, _, _ := runLineSplit(t, st, `true; echo $?`); out != "0\n" {
		t.Errorf("`true; echo $?` printed %q, want 0", out)
	}

	if got := expand(t, st, `echo $$ ${$}`); got[1] != pid || got[2] != pid {
		t.Errorf("$$ = %q, want this process's pid %s", got[1:], pid)
	}

	// $! is empty until something has been backgrounded. An empty
	// expansion drops its field, so the word disappears entirely.
	if got := expand(t, st, `echo $!`); len(got) != 1 {
		t.Errorf("$! with no job launched = %q, want the field dropped", got[1:])
	}

	// A trailing or lone $ stays literal, and a positional still wins over
	// nothing: these are the neighbours the new case must not disturb.
	if got := expand(t, st, `echo a$ $ "x$"`); strings.Join(got, "|") != "echo|a$|$|x$" {
		t.Errorf("literal $ forms = %q", got)
	}
}

// TestLastBackgroundPid: $! must name the backgrounded job on the SAME
// line that launched it (the launch is asynchronous -- LastPid waits out
// the fork) and must keep naming it after the job has been collected and
// pruned from the table.
func TestLastBackgroundPid(t *testing.T) {
	st := NewState()
	list, err := shellparse.Parse(`sleep 0.2 &`)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if _, err := Run(st, list, nil, Stdio{In: eofReader{}, Out: &out, Err: &errb}); err != nil {
		t.Fatal(err)
	}

	jobs := st.Jobs.All()
	if len(jobs) != 1 {
		t.Fatalf("want 1 job, have %d", len(jobs))
	}
	got := st.Jobs.LastPid()
	if got == 0 {
		t.Fatal("LastPid() = 0 right after launch; it should have waited for the leader to start")
	}
	if want := st.Jobs.jobPgid(jobs[0]); got != want {
		t.Errorf("LastPid() = %d, want the job's process group leader %d", got, want)
	}
	if argv := expand(t, st, `echo $!`); len(argv) != 2 || argv[1] != strconv.Itoa(got) {
		t.Errorf("$! expanded to %q, want %d", argv, got)
	}

	// Collect and prune it; $! is a fact about the past and must survive.
	st.Jobs.Wait(jobs[0])
	st.Jobs.Reap(jobs[0])
	if len(st.Jobs.All()) != 0 {
		t.Fatal("job table should be empty after Reap")
	}
	if after := st.Jobs.LastPid(); after != got {
		t.Errorf("LastPid() after the job was reaped = %d, want %d still", after, got)
	}
}

// TestUserTextHidesInternals pins the terminal rendering of shell-leg
// errors: the message, the script position and the hint survive; serr's
// frame context (location/function) and grsh's stage bookkeeping do not.
func TestUserTextHidesInternals(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"plain error passes through", errors.New("boom"), "boom"},
		{"bare message", serr.New("empty command in pipeline"), "empty command in pipeline"},
		{
			"hint trails the message",
			serr.New("shell assignment is not supported", "hint", "use export FOO=bar"),
			"shell assignment is not supported — use export FOO=bar",
		},
		{
			"caller facts go in parentheses",
			serr.New("exit: numeric argument required", "got", "abc"),
			"exit: numeric argument required (got: abc)",
		},
		{
			"op is bookkeeping, not a fact",
			serr.Wrap(errors.New("open /x: no such file or directory"), "op", "redirect"),
			"open /x: no such file or directory",
		},
		{
			// The {expr} path: the evaluator attaches loc and in, and the
			// word expander wraps with the same in again.
			"loc leads; a repeated identical value collapses",
			serr.Wrap(serr.New("undefined: nope", "loc", "s.grsh:3:7", "in", "{nope}"), "in", "{nope}"),
			"s.grsh:3:7: undefined: nope (in: {nope})",
		},
		{
			"innermost loc wins over an outer one",
			serr.Wrap(serr.New("bad", "loc", "s.grsh:3:7"), "loc", "s.grsh:3"),
			"s.grsh:3:7: bad",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := userText(tc.err)
			if got != tc.want {
				t.Errorf("userText = %q\n          want %q", got, tc.want)
			}
			for _, leak := range []string{"location[", "function[", "Error:", ".go:"} {
				if strings.Contains(got, leak) {
					t.Errorf("userText leaked %q: %s", leak, got)
				}
			}
		})
	}
}

// TestPipelineErrorIsClean is the end-to-end form of the above, through
// the real reporting site: the line a user actually reads.
func TestPipelineErrorIsClean(t *testing.T) {
	_, stderr, status := runLineSplit(t, NewState(), `echo hi | cd /tmp`)
	if status != 1 {
		t.Errorf("status = %d, want 1", status)
	}
	if want := "grsh: builtin 'cd' cannot be used in a pipeline (a stage is a copy of the shell, so what it changes would be lost)\n"; stderr != want {
		t.Errorf("stderr = %q\n   want %q", stderr, want)
	}
}

// TestChildKilledBySIGINTAbandonsTheList pins the rule that makes Ctrl+C
// stop a command LIST rather than one command: in an interactive session,
// a foreground child that died of SIGINT raises an interrupt request, and
// Run takes it before starting the next item.
//
// The child signals itself, which is what a terminal's Ctrl+C looks like
// from the wait status' point of view, without needing a terminal.
func TestChildKilledBySIGINTAbandonsTheList(t *testing.T) {
	line := `sh -c 'kill -INT $$'; echo after`

	// Interactive: the list is abandoned.
	st := NewState()
	st.Interactive = true
	list, err := shellparse.Parse(line)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	status, err := Run(st, list, nil, Stdio{In: eofReader{}, Out: &out, Err: &out})
	if !errors.Is(err, ErrInterrupted) {
		t.Errorf("interactive: err = %v, want ErrInterrupted", err)
	}
	if status != 130 {
		t.Errorf("interactive: status = %d, want 130", status)
	}
	if strings.Contains(out.String(), "after") {
		t.Errorf("interactive: the list carried on past the killed command: %q", out.String())
	}
	if st.Interrupted() {
		t.Error("the request should have been consumed when it was taken")
	}

	// A script has no keyboard: there the same death is just a command
	// that exited 130, and the next command runs.
	out.Reset()
	got, status := runLine(t, NewState(), line)
	if got != "after\n" || status != 0 {
		t.Errorf("script mode: output %q status %d, want the list to continue", got, status)
	}

	// A child that exits 130 on its own was not killed by the signal and
	// does not count, even interactively -- that is a program handling
	// its own Ctrl+C.
	st = NewState()
	st.Interactive = true
	got, _ = runLine(t, st, `sh -c 'exit 130'; echo after`)
	if got != "after\n" {
		t.Errorf("exit 130 without a signal abandoned the list: %q", got)
	}
}

// TestPipelineInterruptFollowsItsLastCommand: a pipeline counts as
// interrupted when the command that decides its status died of SIGINT,
// not when any stage did. `git log | less` is the case: Ctrl+C kills git,
// the pager catches it and carries on, and the user is still reading.
func TestPipelineInterruptFollowsItsLastCommand(t *testing.T) {
	// First stage dies of SIGINT, last stage exits normally: not an
	// interrupt, and the list continues.
	st := NewState()
	st.Interactive = true
	got, _ := runLine(t, st, `sh -c 'kill -INT $$' | cat; echo after`)
	if got != "after\n" {
		t.Errorf("an early stage's death abandoned the list: %q", got)
	}
	if st.Interrupted() {
		t.Error("an early stage's death raised an interrupt request")
	}

	// Last stage dies of SIGINT: the pipeline was interrupted.
	st = NewState()
	st.Interactive = true
	list, err := shellparse.Parse(`true | sh -c 'kill -INT $$'; echo after`)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if _, err := Run(st, list, nil, Stdio{In: eofReader{}, Out: &out, Err: &out}); !errors.Is(err, ErrInterrupted) {
		t.Errorf("err = %v, want ErrInterrupted; output %q", err, out.String())
	}
}
