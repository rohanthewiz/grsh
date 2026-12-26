package runner

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// TestExitFromACommandWord: `exit` in a function that a command word calls
// ends the script with its status, wherever the word is (N-097). It used to be
// reported as the command's own failure, and the script went on.
//
// GRSH_INTERP picks the evaluator for a whole process, so the two are not told
// apart here: the words are expanded by shellexec whichever one is running.
func TestExitFromACommandWord(t *testing.T) {
	const f = "func f() string {\n    exit 7\n    return \"x\"\n}\n"
	for _, tc := range []struct {
		name, src, want string
		exit            int
	}{
		{"a word", f + "echo a{f()}b", "", 7},
		{"a quoted word", f + "echo \"a {f()} b\"", "", 7},
		{"a prefix assignment", f + "FOO={f()} env", "", 7},
		{"a capture", f + "x := $(echo {f()})\necho {x}", "", 7},
		{"a capture whose error is taken", f + "x, err := $(echo {f()})\necho {x} {err}", "", 7},
		{"a capture in a word", f + "echo $(echo {f()})", "", 7},
		{"a capture in a heredoc", f + "cat <<EOF\n$(echo {f()})\nEOF", "", 7},
		{"a redirection target", f + "echo hi > {f()}", "", 7},
		{"a pipeline", f + "echo {f()} | cat", "", 7},
		{"a redirection in a pipeline", f + "echo hi | cat > {f()}", "", 7},
		{"a job", f + "echo {f()} &", "", 7},
		{"a job's redirection", f + "echo hi > {f()} &", "", 7},
		// The fallback is for a command that failed, and this one never ran.
		{"before an ||", f + "echo {f()} || echo fallback", "", 7},
		{"later in a list", f + "echo one; echo {f()}; echo two", "one\n", 7},
		{"exit written in the capture itself", "echo $(exit 3)", "", 3},
		{"exit 0", "func g() string {\n    exit 0\n    return \"\"\n}\necho {g()}", "", 0},

		// The defers on the way out still run, innermost first.
		{"defers run", "func g() string {\n    defer func() {\n        echo inner\n    }()\n    exit 5\n    return \"\"\n}\nfunc h() {\n    defer func() {\n        echo outer\n    }()\n    echo {g()}\n}\nh()", "inner\nouter\n", 5},
		{"recover does not stop it", f + "func h() {\n    defer func() {\n        recover()\n    }()\n    echo {f()}\n}\nh()", "", 7},
		{"in a sourced file", "source lib.grsh", "in-lib\n", 7},
		{"in a sourced file before an ||", "source lib.grsh || echo caught", "in-lib\n", 7},

		// errexit's exit travels the same way, with the status of the command
		// that failed. It used to be 1, the status of the echo around it.
		{"errexit in the function", "errexit(true)\nfunc g() string {\n    command sh -c 'exit 9'\n    return \"\"\n}\necho {g()}", "", 9},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("lib.grsh", []byte("echo in-lib\n"+f+"echo {f()}\necho no\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
			err := sess.RunSource("t.grsh", tc.src+"\necho after\n")
			xe, ok := errors.AsType[shellexec.ExitErr](err)
			if !ok {
				t.Fatalf("the script did not exit: err %v, printed %q", err, out.String())
			}
			if xe.Code != tc.exit || out.String() != tc.want {
				t.Errorf("exit %d, printed %q; want exit %d, %q", xe.Code, out.String(), tc.exit, tc.want)
			}
			if entries, _ := os.ReadDir("."); len(entries) != 1 {
				t.Errorf("a redirection was opened for a command that never ran: %v", entries)
			}
		})
	}
}

// TestOtherErrorsInAWordStillFailTheCommand: only an exit goes through. A Go
// error in a word is still the command's failure, with status 1, and the
// script decides what to do about it.
func TestOtherErrorsInAWordStillFailTheCommand(t *testing.T) {
	var out bytes.Buffer
	sess := NewSession(Options{Stdout: &out, Stderr: &out})
	err := sess.RunSource("t.grsh", "z := 0\necho {1 / z} || echo caught {status()}\necho after\n")
	if err != nil {
		t.Fatal(UserMessage(err))
	}
	if got := out.String(); !strings.Contains(got, "division by zero") || !strings.HasSuffix(got, "caught 1\nafter\n") {
		t.Errorf("printed %q", got)
	}
}
