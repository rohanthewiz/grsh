package shellexec

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellparse"
)

// runStmtLine runs a line as a statement, where errexit applies. exit is the
// code errexit ended the script with, or -1 when the script would go on.
func runStmtLine(t *testing.T, st *State, line string) (out string, exit int) {
	t.Helper()
	list, err := shellparse.Parse(line)
	if err != nil {
		t.Fatalf("Parse(%q): %v", line, err)
	}
	var buf bytes.Buffer
	_, err = RunStmt(st, list, nil, Stdio{In: strings.NewReader(""), Out: &buf, Err: &buf})
	if xe, ok := errors.AsType[ExitErr](err); ok {
		return buf.String(), xe.Code
	}
	if err != nil {
		t.Fatalf("RunStmt(%q): %v", line, err)
	}
	return buf.String(), -1
}

// TestErrExitLists: which failure in a list ends the script (N-070). Every
// row was checked against bash 5.2's `set -e`.
//
// goesOn is the status a list leaves behind when it does not trip: the
// exemption is from ending the script, and status() still sees the failure.
func TestErrExitLists(t *testing.T) {
	const goesOn = -1
	for _, tc := range []struct {
		line   string
		out    string
		exit   int // goesOn, or the code the script ends with
		status int // LastStatus afterwards
	}{
		{"true", "", goesOn, 0},
		{"false", "", 1, 1},
		{"nosuchcmd_xyz 2>/dev/null || false", "", 1, 1},
		{"sh -c 'exit 7'", "", 7, 7},

		// Only the final command of a chain counts.
		{"false && echo x", "", goesOn, 1},
		{"false && true && echo x", "", goesOn, 1},
		{"true && false && echo x", "", goesOn, 1},
		{"true && false", "", 1, 1},
		{"false || false", "", 1, 1},
		{"false || echo x", "x\n", goesOn, 0},
		{"true && false || echo x", "x\n", goesOn, 0},
		{"false || true && false", "", 1, 1},
		{"false || false && echo x", "", goesOn, 1},
		// The final command was skipped here, not run: the 1 is from the
		// middle one.
		{"true && false || false && echo x", "", goesOn, 1},

		// Each item of a `;` list is a statement of its own. The first two
		// used to run on, since the list's final status was 0.
		{"false; echo x", "", 1, 1},
		{"true && false; echo x", "", 1, 1},
		{"echo x; false", "x\n", 1, 1},
		{"false && echo x; echo y", "y\n", goesOn, 0},
		{"true; false && echo x", "", goesOn, 1},

		// A pipeline is one command, judged by its own status.
		{"false | true", "", goesOn, 0},
		{"true | false", "", 1, 1},
		{"true | false && echo x", "", goesOn, 1},

		// A job's failure is not the statement's.
		{"false & wait", "", goesOn, 0},
	} {
		t.Run(tc.line, func(t *testing.T) {
			st := NewState()
			st.ErrExit = true
			out, exit := runStmtLine(t, st, tc.line)
			if out != tc.out || exit != tc.exit || st.LastStatus != tc.status {
				t.Errorf("printed %q, exit %d, status %d; want %q, %d, %d",
					out, exit, st.LastStatus, tc.out, tc.exit, tc.status)
			}
			if st.errExitOff != 0 {
				t.Errorf("errExitOff left at %d", st.errExitOff)
			}
		})
	}
}

// TestErrExitOnlyWhereItApplies: the same failing list goes on when errexit
// is off, at a prompt, and when the caller takes the status as a value.
func TestErrExitOnlyWhereItApplies(t *testing.T) {
	const line = "false; echo x"

	if out, exit := runStmtLine(t, NewState(), line); out != "x\n" || exit != -1 {
		t.Errorf("errexit off: printed %q, exit %d", out, exit)
	}

	st := NewState()
	st.ErrExit, st.Interactive = true, true
	if out, exit := runStmtLine(t, st, line); out != "x\n" || exit != -1 {
		t.Errorf("interactive: printed %q, exit %d", out, exit)
	}

	// runLine fails the test if Run returns an error, ExitErr included.
	st = NewState()
	st.ErrExit = true
	if out, status := runLine(t, st, line); out != "x\n" || status != 0 {
		t.Errorf("Run: printed %q, status %d", out, status)
	}
}

// TestErrExitOffSurvivesPanic: a panic below an exempt command unwinds
// through runTested, and the session may go on afterwards. errexit has to
// still work then.
func TestErrExitOffSurvivesPanic(t *testing.T) {
	st := NewState()
	st.ErrExit = true
	st.SourceFn = func(string) error { panic("boom") }
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not come through")
			}
		}()
		runStmtLine(t, st, "source lib.grsh || true")
	}()
	if _, exit := runStmtLine(t, st, "false"); exit != 1 {
		t.Errorf("errexit is off after a panic: exit %d, want 1", exit)
	}
}
