package runner

import (
	"bytes"
	"strings"
	"testing"
)

// Bash control statements start with a Go keyword, so they classify as Go
// and go/parser rejects them in Go's terms. The message now says what to
// write instead (N-002); a real Go typo on such a line does not get it.
func TestBashControlFormsGetAHint(t *testing.T) {
	sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	for _, c := range []struct{ src, want string }{
		{"if [ -f x ]; then\n", `if exists("x")`},
		{"for i in 1 2 3; do\n", "range []int{1, 2, 3}"},
		{"x := 1\nfor f in *.go; do\n", "for _, i := range"},
	} {
		err := sess.RunSource("b.grsh", c.src)
		if err == nil || !strings.Contains(UserMessage(err), c.want) {
			t.Errorf("%q: got %v, want a hint naming %q", c.src, err, c.want)
		}
	}
	err := sess.RunSource("b.grsh", "if x == {\n}\n")
	if err == nil {
		t.Fatal("a Go syntax error must still fail")
	}
	if strings.Contains(UserMessage(err), " — ") {
		t.Errorf("a plain Go typo got a bash hint: %q", UserMessage(err))
	}
}

func TestBashSyntaxHintShapes(t *testing.T) {
	for _, c := range []struct {
		line string
		hint bool
	}{
		{"if [ -f x ]; then", true},
		{"  if [[ $a == b ]]", true},
		{"if test -f x; then", true},
		{"for i in 1 2 3; do", true},
		{"for x in $(ls)", true},
		{"case $x in", true},
		{"if x > 1 {", false},
		{"for i := 0; i < 3; i++ {", false},
		{"for _, v := range xs {", false},
		{"switch x {", false},
	} {
		if got := bashSyntaxHint(c.line) != ""; got != c.hint {
			t.Errorf("%q: hint=%v, want %v", c.line, got, c.hint)
		}
	}
}
