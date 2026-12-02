package runner

import (
	"bytes"
	"errors"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// LastStatus is written by the shell leg only (shellexec.State.SetStatus).
// Before RunSource reconciled it, a unit containing no shell command left
// whatever the previous shell pipeline had set — so `false` followed by a
// perfectly good Go statement kept reporting 1, both in the REPL prompt
// badge and to status()/ok() in internal/builtins.
//
// The reconciliation is guarded by StatusSeq and GoStmtSeq rather than by
// chunk kinds, because a Go statement can still reach the shell (a {expr}
// interpolation, a $() capture) and that pipeline's status must win. The
// cases below pin both directions: the Go leg's 0 wins when a Go statement
// ran after the last command (N-027), and never overwrites the status of a
// command that ran last.
func TestGoUnitStatus(t *testing.T) {
	tests := []struct {
		name string
		// steps run in order on one session; only the last one's effect on
		// LastStatus is asserted, so each case can set up a dirty status first.
		steps []string
		want  int
	}{
		{"shell failure is reported", []string{"false\n"}, 1},
		{"shell success clears it", []string{"false\n", "true\n"}, 0},

		// The regression itself, in both shapes a REPL user hits: an
		// expression statement and a declaration.
		{"go call after a failure", []string{"false\n", "fmt.Println(\"ok\")\n"}, 0},
		{"go declaration after a failure", []string{"false\n", "x := 5\n"}, 0},

		// A failing Go unit must not report success. It cannot report a
		// meaningful code either — Go statements have no exit status — so it
		// takes the shell's general-error convention.
		{"go runtime error", []string{"true\n", "var m map[string]int\nm[\"k\"] = 1\n"}, 1},
		{"go parse error", []string{"true\n", "x := (\n"}, 1},

		// Mixed units (N-027): whatever ran LAST decides, as in bash. A
		// shell command that runs last gives its own status. A Go statement
		// that runs after the last command gives 0. A Go statement that ran
		// shell inside it counts as shell.
		{"trailing shell command wins", []string{"true\n", "x := 1\nfalse\n"}, 1},
		{"capture as the last statement keeps its status", []string{"true\n", "s := $(false)\n"}, 1},
		{"capture inside a go call keeps its status", []string{"true\n", "fmt.Println($(false))\n"}, 1},
		{"go after a capture decides", []string{"true\n", "s := $(false)\nfmt.Println(len(s))\n"}, 0},
		{"handled capture error", []string{"true\n",
			"out, err := $(false)\nif err != nil {\n  fmt.Println(\"handled\", out)\n}\n"}, 0},
		{"go after a failed command", []string{"true\n", "false\nx := 5\n"}, 0},
		{"ok() checked after a failure", []string{"true\n",
			"false\nif !ok() {\n  fmt.Println(\"handled\")\n}\n"}, 0},
		// An `if` whose branch is not taken still ran last, and bash's
		// `false; if false; then :; fi` is 0 too.
		{"untaken if after a failure", []string{"true\n", "false\nif ok() {\n  fmt.Println(\"no\")\n}\n"}, 0},
		{"hoisted func definition after a failure", []string{"true\n",
			"false\nf := func() int { return 1 }\n"}, 0},

		// Nesting: the innermost statement that ran last decides, not the
		// compound statement around it.
		{"loop ending in a command", []string{"true\n",
			"for i := 0; i < 2; i++ {\n  false\n}\n"}, 1},
		// The post statement runs after the last body pass but is loop
		// machinery: neither a plain `i++` nor a post that calls Go code
		// with statements of its own may count as Go running last.
		{"loop post calling go", []string{"true\n",
			"step := func(i int) int {\n  j := i + 1\n  return j\n}\nfor i := 0; i < 2; i = step(i) {\n  false\n}\n"}, 1},
		{"loop with no passes after a failure", []string{"true\n",
			"false\nfor i := 0; i < 0; i++ {\n  false\n}\n"}, 0},
		{"loop ending in go", []string{"true\n",
			"for i := 0; i < 2; i++ {\n  false\n  fmt.Println(i)\n}\n"}, 0},
		{"go func whose last statement is a command", []string{"true\n",
			"g := func() {\n  false\n}\ng()\n"}, 1},
		{"go func that handles its command", []string{"true\n",
			"h := func() bool {\n  false\n  return ok()\n}\nh()\n"}, 0},

		// An error ends the unit and so ran last, even after a command
		// that succeeded.
		{"go error after a command", []string{"true\n", "true\nvar m map[string]int\nm[\"k\"] = 1\n"}, 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			sess := newTestSession(&out)
			for _, src := range tc.steps {
				// Errors are the point of several cases; the session must stay
				// usable either way, which the final LastStatus read proves.
				_ = sess.RunSource("<test>", src)
			}
			if got := sess.LastStatus(); got != tc.want {
				t.Errorf("LastStatus = %d, want %d\noutput: %s", got, tc.want, out.String())
			}
		})
	}
}

// TestStatusMidUnitIsLastPipeline pins what the N-027 rule leaves alone.
// Only a unit's FINAL status follows "whatever ran last". Inside the
// unit, status()/ok() and $? keep reading the last shell pipeline, so a
// Go statement between a command and the check of its result does not
// hide the failure. This is where grsh departs from bash on purpose: in
// bash, `x=1` would have reset $? to 0.
func TestStatusMidUnitIsLastPipeline(t *testing.T) {
	var out bytes.Buffer
	sess := newTestSession(&out)
	src := "false\nn := 1\nfmt.Println(ok(), status(), n)\necho $?\n"
	if err := sess.RunSource("<test>", src); err != nil {
		t.Fatalf("RunSource: %v", err)
	}
	// The trailing `echo $?` still sees 1 even though two Go statements
	// ran since `false`, and as the last statement it makes the unit's
	// status 0.
	if got, want := out.String(), "false 1 1\n1\n"; got != want {
		t.Errorf("output = %q, want %q", got, want)
	}
	if got := sess.LastStatus(); got != 0 {
		t.Errorf("LastStatus = %d, want 0 (echo ran last)", got)
	}
}

// TestExitKeepsItsCode guards the one path the reconciliation must not
// touch: `exit N` reports its code through ExitErr, and rewriting
// LastStatus to the general-error 1 would make the shell exit with the
// wrong code.
func TestExitKeepsItsCode(t *testing.T) {
	var out bytes.Buffer
	sess := newTestSession(&out)

	err := sess.RunSource("<test>", "exit 7\n")
	exit, ok := errors.AsType[shellexec.ExitErr](err)
	if !ok {
		t.Fatalf("RunSource(exit 7) = %v, want ExitErr", err)
	}
	if exit.Code != 7 {
		t.Errorf("exit code = %d, want 7", exit.Code)
	}
	if got := sess.LastStatus(); got == 1 {
		t.Errorf("LastStatus = 1: the exit path was rewritten to a general error")
	}
}
