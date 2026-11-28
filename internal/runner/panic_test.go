package runner

import (
	"bytes"
	"strings"
	"testing"
)

// The bug N-017 was raised for is a CLASSIFICATION one: none of these
// names was predeclared, so `panic("boom")` ran as a shell command called
// `panic(boom)`, failed with 127, and the script carried on. The
// interpreter tests cannot see that -- they bypass the classifier -- so
// this drives a whole session.
func TestGoBuiltinsClassifyAsGo(t *testing.T) {
	var out bytes.Buffer
	sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
	err := sess.RunSource("p.grsh", "echo before\npanic(\"boom\")\necho after\n")
	if err == nil {
		t.Fatalf("panic should fail the script; output:\n%s", out.String())
	}
	if msg := UserMessage(err); msg != "p.grsh:2:1: panic: boom" {
		t.Errorf("message = %q", msg)
	}
	if strings.Contains(out.String(), "after") || strings.Contains(out.String(), "command not found") {
		t.Errorf("output %q: the script must stop at the panic, as Go code", out.String())
	}

	got := evalOut(t, strings.Join([]string{
		`func f() {`,
		`	defer func() { println("recovered:", recover()) }()`,
		`	panic("x")`,
		`}`,
		`f()`,
		`m := map[int]int{1: 1}`,
		`clear(m)`,
		`print(len(m), "\n")`,
	}, "\n"))
	if got != "recovered: x\n0\n" {
		t.Errorf("got %q", got)
	}
}
