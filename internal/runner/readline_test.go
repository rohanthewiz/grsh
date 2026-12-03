package runner

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readLine is grsh's `read` (N-059). Through a whole session, with a real
// child process sharing stdin: the line readLine takes is the only one it
// takes, so `cat` afterwards gets the rest -- through the shared file
// offset when stdin is a file, and through the pipe when it is one. The
// prompt is not written, since stdin is not a terminal, and the call
// after the input runs out reads the end-of-input error.
func TestReadLineSharesStdinWithCommands(t *testing.T) {
	const src = `first, err := readLine("Name: ")
fmt.Println("first:", first, err)
cat
last, err := readLine()
fmt.Println("after cat:", last, err)
`
	const want = "first: a <nil>\nb\nc\nafter cat:  readLine: end of input\n"
	const input = "a\nb\nc\n"

	stdins := map[string]func() *os.File{
		"file": func() *os.File {
			p := filepath.Join(t.TempDir(), "in")
			if err := os.WriteFile(p, []byte(input), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			return f
		},
		"pipe": func() *os.File {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				_, _ = io.WriteString(w, input)
				w.Close()
			}()
			return r
		},
	}
	for name, open := range stdins {
		t.Run(name, func(t *testing.T) {
			in := open()
			defer in.Close()
			var out, errOut bytes.Buffer
			sess := NewSession(Options{Stdin: in, Stdout: &out, Stderr: &errOut})
			if err := sess.RunSource("r.grsh", src); err != nil {
				t.Fatalf("RunSource: %v (stderr %q)", err, errOut.String())
			}
			if out.String() != want {
				t.Errorf("stdout %q, want %q", out.String(), want)
			}
			if errOut.Len() != 0 {
				t.Errorf("stderr %q; the prompt is for a terminal only", errOut.String())
			}
		})
	}
}

// A bare readLine() on its own line is a Go statement (it is predeclared
// like every helper), so at the end of input it aborts the unit with its
// own message -- grsh's rule for an error nobody bound -- rather than
// running as a command named `readLine()`.
func TestBareReadLineIsGo(t *testing.T) {
	var out bytes.Buffer
	sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
	err := sess.RunSource("r.grsh", "readLine(\"Press Enter \")\necho not-reached\n")
	if err == nil || !strings.Contains(UserMessage(err), "readLine: end of input") {
		t.Fatalf("got %v, want the end-of-input error", err)
	}
	if strings.Contains(out.String(), "not-reached") {
		t.Error("the unit carried on past the failed readLine")
	}
}
