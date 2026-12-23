package runner

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// TestErrexitNested: errexit where one statement runs others, in a sourced
// file or a function (N-070). An && or || after `source` covers the whole
// file, as in bash 5; without one the file's own failures end the script.
// The rule for a single line is TestErrExitLists, in shellexec.
func TestErrexitNested(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, src := range map[string]string{
		"fails.grsh": "false\necho in-lib\n",
		// Its last line fails and is exempt, but that leaves 1 as the
		// status of `source` itself, which nobody then looks at.
		"tail.grsh":  "false && echo x\n",
		"chain.grsh": "true && echo one\nfalse\necho two\n",
		"quiet.grsh": "ran := true\nfalse\nran = false\nfalse\n",
		// A capture of its own must not end the file's exemption.
		"captures.grsh": "x := $(false)\nfalse\ntrue\n",
	} {
		if err := os.WriteFile(name, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, src, want string
		exit            int
	}{
		{"source", "source fails.grsh", "", 1},
		{"source, then &&", "source fails.grsh && echo ok", "in-lib\nok\nafter\n", 0},
		{"source, then ||", "source fails.grsh || echo caught", "in-lib\nafter\n", 0},
		{"source as the final command", "true && source fails.grsh", "", 1},
		{"source ends in an exempt failure", "source tail.grsh", "", 1},
		{"and that is caught", "source tail.grsh || echo caught", "caught\nafter\n", 0},
		// A chain inside the exempt file must not end the file's exemption.
		{"chain in an exempt file", "source chain.grsh && echo ok", "one\ntwo\nok\nafter\n", 0},
		// The exemption ends with the command it was for.
		{"next statement", "source fails.grsh || true\nfalse", "in-lib\n", 1},

		// A function is Go, so a command in it is an ordinary statement.
		{"in a function", "func f() {\n    false && echo x\n    echo in-f\n    false\n    echo no\n}\nf()", "in-f\n", 1},
		{"in a loop", "for _, w := range []string{\"a\", \"b\"} {\n    test {w} = b && echo {w}\n}", "b\nafter\n", 0},
		// A capture hands its failure to the script instead.
		{"capture", "x := $(false; echo out)\necho {x}", "out\nafter\n", 0},

		// So does a capture around a sourced file, which used to end the
		// script from inside (N-084). The file runs to its end, and err is
		// its last status, as in bash. What it prints is another matter:
		// TestSourcedFileStreams.
		{"source in a capture", "_, err := $(source quiet.grsh)\necho {err != nil}", "true\nafter\n", 0},
		{"source in a capture that recovers", "_, err := $(source quiet.grsh; true)\necho {err != nil}", "false\nafter\n", 0},
		{"source in a word", "echo \"<$(source quiet.grsh)>\"", "<>\nafter\n", 0},
		{"source in sh()", "err := sh(\"source quiet.grsh\")\necho {err != nil}", "true\nafter\n", 0},
		{"source in capture()", "_, err := capture(\"source quiet.grsh\")\necho {err != nil}", "true\nafter\n", 0},
		{"a capture in an exempt file", "source captures.grsh && echo ok", "ok\nafter\n", 0},
		{"a function called in a capture", "func f() string {\n    false\n    return \"f\"\n}\nx := $(echo {f()})\necho {x}", "f\nafter\n", 0},
		// The exemption ends with the capture.
		{"after a capture", "x := $(source quiet.grsh)\nfalse", "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			sess := NewSession(Options{Stdout: &out, Stderr: &out})
			err := sess.RunSource("t.grsh", "errexit(true)\n"+tc.src+"\necho after\n")
			exit := 0
			if xe, ok := errors.AsType[shellexec.ExitErr](err); ok {
				exit = xe.Code
			} else if err != nil {
				t.Fatalf("%s\nprinted %q", UserMessage(err), out.String())
			}
			if out.String() != tc.want || exit != tc.exit {
				t.Errorf("printed %q, exit %d; want %q, exit %d", out.String(), exit, tc.want, tc.exit)
			}
		})
	}
}
