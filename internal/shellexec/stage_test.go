package shellexec

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Builtins as pipeline stages (N-047, stage.go). Each test names the
// property of the recorded-stage design it pins.

// The bug that made this worth doing: a pipeline ran the platform's echo,
// and macOS's knows only -n, so the escapes came out as "-e a\tb".
func TestEchoInAPipelineIsTheBuiltin(t *testing.T) {
	if got, _ := runLine(t, NewState(), `echo -e 'a\tb' | cat`); got != "a\tb\n" {
		t.Errorf("echo -e in a pipeline: %q, want %q", got, "a\tb\n")
	}
	// `command` still reaches the program.
	if got, _ := runLine(t, NewState(), `command echo hi | cat`); got != "hi\n" {
		t.Errorf("command echo in a pipeline: %q", got)
	}
}

// The listings that were refused before, each into a real process.
func TestListingBuiltinsAsStages(t *testing.T) {
	st := NewState()
	st.Aliases["ll"] = "ls -l"
	st.Aliases["g"] = "git"
	st.History = func() []string { return []string{"ls", "git status", "pwd", "git log"} }
	dir := t.TempDir()
	t.Chdir(dir)
	here, _ := os.Getwd()

	for _, c := range []struct{ line, want string }{
		{"alias | grep ll", "alias ll='ls -l'\n"},
		{"history | grep -c git", "2\n"},
		{"history | tail -1", "    4  git log\n"},
		{"type ll | cat", "ll is aliased to `ls -l'\n"},
		{"pwd | cat", here + "\n"},
		{"dirs | cat", tildeAbbrev(here) + "\n"},
		{"echo a | echo b", "b\n"},              // no process at all
		{"echo x | cat | echo -n y | cat", "y"}, // builtin in the middle
	} {
		if got, s := runLine(t, st, c.line); got != c.want || s != 0 {
			t.Errorf("%s: %q (status %d), want %q", c.line, got, s, c.want)
		}
	}
}

// Statuses sit at their pipeline positions, so the last-stage rule and
// pipefail see a builtin like any other stage.
func TestBuiltinStageStatuses(t *testing.T) {
	st := NewState()
	t.Chdir(t.TempDir())
	for _, c := range []struct {
		line     string
		pipefail bool
		want     int
	}{
		{"false | cat", false, 0},
		{"echo | false", false, 1},
		{"echo | sh -c 'exit 3' | true", false, 0},
		{"false | cat", true, 1},
		{"sh -c 'exit 3' | false | cat", true, 1}, // rightmost nonzero
		{"type no-such-cmd-xyz | cat", true, 1},
	} {
		st.PipeFail = c.pipefail
		if _, s := runLine(t, st, c.line); s != c.want {
			t.Errorf("%s (pipefail %v): status %d, want %d", c.line, c.pipefail, s, c.want)
		}
	}
}

// A builtin stage reads nothing, so the stage feeding it must be cut off
// as it would be in bash when the builtin exits first: `yes | true` ends,
// with yes dead of SIGPIPE (141, visible under pipefail).
func TestBuiltinStageCutsOffItsWriter(t *testing.T) {
	st := NewState()
	st.PipeFail = true
	done := make(chan int, 1)
	go func() {
		_, s := runLine(t, st, "yes | true")
		done <- s
	}()
	select {
	case s := <-done:
		if s != 141 {
			t.Errorf("yes | true under pipefail: status %d, want 141 (SIGPIPE)", s)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("yes | true did not finish: the pipe into the builtin was never closed")
	}
}

// Output larger than a pipe buffer goes through the feeder whole, and a
// reader that quits early does not leave the pipeline waiting on it.
func TestBuiltinStageBigOutput(t *testing.T) {
	st := NewState()
	units := make([]string, 20000)
	for i := range units {
		units[i] = fmt.Sprintf("command-number-%d", i) // ~25 bytes a line, ~500KB
	}
	st.History = func() []string { return units }

	got, s := runLine(t, st, "history | wc -l")
	if strings.TrimSpace(got) != "20000" || s != 0 {
		t.Errorf("history | wc -l: %q status %d", got, s)
	}
	start := time.Now()
	got, s = runLine(t, st, "history | head -1")
	if got != "    1  command-number-0\n" || s != 0 {
		t.Errorf("history | head -1: %q status %d", got, s)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("history | head -1 took %v", time.Since(start))
	}
}

// Redirections apply to a builtin stage as to a process: a redirected
// stdout leaves the pipe empty (the reader still sees EOF), and 2>&1
// sends the error message down the pipe instead of to stderr.
func TestBuiltinStageRedirections(t *testing.T) {
	st := NewState()
	dir := t.TempDir()
	t.Chdir(dir)

	out, errOut, _ := runLineSplit(t, st, "echo hi > f.txt | cat")
	if out != "" || errOut != "" {
		t.Errorf("echo hi > f | cat: stdout %q stderr %q, want both empty", out, errOut)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "f.txt")); string(b) != "hi\n" {
		t.Errorf("f.txt = %q", b)
	}

	out, errOut, _ = runLineSplit(t, st, "type no-such-cmd-xyz 2>&1 | tr a-z A-Z")
	if !strings.Contains(out, "NOT FOUND") || errOut != "" {
		t.Errorf("type 2>&1 | tr: stdout %q stderr %q", out, errOut)
	}
	// Without the dup, the message is the stage's stderr, not the pipe's.
	out, errOut, _ = runLineSplit(t, st, "type no-such-cmd-xyz | tr a-z A-Z")
	if out != "" || !strings.Contains(errOut, "not found") {
		t.Errorf("type | tr: stdout %q stderr %q", out, errOut)
	}
	// A redirection that fails stops the pipeline before the builtin runs.
	_, errOut, s := runLineSplit(t, st, "echo hi < no-such-file | cat")
	if s != 1 || !strings.Contains(errOut, "no such file") {
		t.Errorf("failed redirect: status %d stderr %q", s, errOut)
	}
}

// Builtins that change the shell are still refused, with the reason, and
// nothing they would have changed is changed.
func TestStateChangingBuiltinsRefusedAsStages(t *testing.T) {
	st := NewState()
	st.DirStack = []string{"/tmp"}
	for _, line := range []string{
		"echo hi | cd /tmp",
		"alias x=y | cat",
		"dirs -c | cat",
		"exit 3 | cat",
		"cat /dev/null | export A=b",
	} {
		_, errOut, s := runLineSplit(t, st, line)
		if s != 1 || !strings.Contains(errOut, "cannot be used in a pipeline (a stage is a copy of the shell") {
			t.Errorf("%s: status %d stderr %q", line, s, errOut)
		}
	}
	if _, ok := st.Aliases["x"]; ok {
		t.Error("alias x=y in a pipeline defined x")
	}
	if len(st.DirStack) != 1 {
		t.Error("dirs -c in a pipeline cleared the stack")
	}
}

// A listing in a stage is a copy's listing: `jobs | cat` shows a finished
// job but does not count as the shell having reported it.
func TestJobsStageDoesNotReap(t *testing.T) {
	st := NewState()
	runLine(t, st, "true &")
	j := st.Jobs.Find("%1")
	st.Jobs.Wait(j)

	if got, _ := runLine(t, st, "jobs | cat"); !strings.Contains(got, "[1]  Done") {
		t.Errorf("jobs | cat: %q", got)
	}
	if notes := st.Jobs.Notifications(); len(notes) != 1 {
		t.Errorf("after jobs | cat the prompt's notifications are %q, want the Done line", notes)
	}
}

// In the background a builtin stage runs at launch and is played when its
// pipeline's turn comes. $! is the first external stage's pid.
func TestBackgroundBuiltinStages(t *testing.T) {
	st := NewState()
	dir := t.TempDir()
	t.Chdir(dir)

	runLine(t, st, "echo -e 'x\\ty' | cat > piped.txt &")
	pid := st.Jobs.LastPid()
	if pid == 0 {
		t.Error("$! after `echo | cat &` is empty; want cat's pid")
	}
	if pid != st.Jobs.jobPgid(st.Jobs.Find("%1")) {
		t.Errorf("$! = %d, want the job's group leader", pid)
	}
	if _, s := runLine(t, st, "wait"); s != 0 {
		t.Errorf("wait: %d", s)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "piped.txt")); string(b) != "x\ty\n" {
		t.Errorf("piped.txt = %q", b)
	}

	// No process at all: the job still finishes, and $! names no pid.
	runLine(t, st, "pwd > here.txt &")
	if _, s := runLine(t, st, "wait"); s != 0 {
		t.Errorf("wait: %d", s)
	}
	here, _ := os.Getwd()
	if b, _ := os.ReadFile(filepath.Join(dir, "here.txt")); string(b) != here+"\n" {
		t.Errorf("here.txt = %q", b)
	}

	// The recording is played only if the chain reaches the pipeline: a
	// short-circuited stage prints nothing, not even its error.
	_, errOut, _ := runLineSplit(t, st, "false && type no-such-cmd-xyz | cat &")
	runLine(t, st, "wait")
	if errOut != "" {
		t.Errorf("short-circuited background stage wrote %q", errOut)
	}
}

// Without a tty an embedded session still gives the pipeline its own
// group (runForegroundEmbedded), skipping the builtin stage.
func TestEmbeddedBuiltinStage(t *testing.T) {
	st := NewState()
	st.Embedded = true
	if got, s := runLine(t, st, "echo -n abc | wc -c"); strings.TrimSpace(got) != "3" || s != 0 {
		t.Errorf("embedded echo | wc: %q status %d", got, s)
	}
	if got, s := runLine(t, st, "sh -c 'exit 4' | false"); got != "" || s != 1 {
		t.Errorf("embedded external | builtin: %q status %d", got, s)
	}
	st.PipeFail = true
	if _, s := runLine(t, st, "sh -c 'exit 4' | true"); s != 4 {
		t.Errorf("embedded pipefail: status %d, want 4", s)
	}
}

// stageBuiltin's split, by arguments where it depends on them.
func TestStageBuiltinSplit(t *testing.T) {
	for _, c := range []struct {
		argv []string
		want bool
	}{
		{[]string{"echo", "x"}, true},
		{[]string{"history"}, true},
		{[]string{"alias"}, true},
		{[]string{"alias", "ll"}, true},
		{[]string{"alias", "ll=ls"}, false},
		{[]string{"dirs", "-v"}, true},
		{[]string{"dirs", "-c"}, false},
		{[]string{"cd"}, false},
		{[]string{"wait"}, false},
		{[]string{"ls"}, false}, // not a builtin at all
	} {
		if got := stageBuiltin(c.argv[0], c.argv[1:]); got != c.want {
			t.Errorf("stageBuiltin(%q) = %v, want %v", c.argv, got, c.want)
		}
	}
}

// The recording keeps the order of writes across both fds, so a stage
// whose stdout and stderr end up in one place reads as it was written.
func TestRecordingKeepsWriteOrder(t *testing.T) {
	rec := &recording{}
	out, errW := fdRecorder{r: rec, fd: 1}, fdRecorder{r: rec, fd: 2}
	fmt.Fprint(out, "a")
	fmt.Fprint(out, "b")
	fmt.Fprint(errW, "E")
	fmt.Fprint(out, "c")
	if len(rec.chunks) != 3 {
		t.Errorf("consecutive writes to one fd should share a chunk: %d chunks", len(rec.chunks))
	}
	var both strings.Builder
	rec.play(Stdio{Out: &both, Err: &both}, nil, nil)
	if both.String() != "abEc" {
		t.Errorf("played %q, want abEc", both.String())
	}
	var o, e strings.Builder
	rec.play(Stdio{Out: &o, Err: &e}, nil, nil)
	if o.String() != "abc" || e.String() != "E" {
		t.Errorf("split play: out %q err %q", o.String(), e.String())
	}
}
