package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSourcedNamesAreDeclared: what a sourced file defines can be used on the
// lines after it as if it had been written there (N-077). Each script used to
// end in "command not found", because it is classified before `source` runs.
func TestSourcedNamesAreDeclared(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("SEEN", "")
	t.Setenv("LIBS", filepath.Join(dir, "libs"))
	for name, src := range map[string]string{
		"lib.grsh": "#!/usr/bin/env grsh\n\nlimit := 3\n\nfunc hello(who string) {\n    echo \"hello {who}\"\n}\n",
		// Sources another, which sources it in turn: only the first look at
		// each counts, and the guard ends it when they run.
		"outer.grsh":      "source inner.grsh\nfunc outer() {\n    echo outer\n}\n",
		"inner.grsh":      "if env(\"SEEN\") == \"\" {\n    export SEEN=1\n    source outer.grsh\n}\nfunc inner() {\n    echo inner\n}\n",
		"libs/other.grsh": "func other() {\n    echo other\n}\n",
		"broken.grsh":     "func fine() {\n    echo fine\n}\necho ${X:-y}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, src, want string }{
		{"call", "source lib.grsh\nhello(\"Ada\")", "hello Ada\n"},
		{"dot", ". lib.grsh\nhello(\"Ada\")", "hello Ada\n"},
		{"assign", "source lib.grsh\nlimit = 4\nlimit++\necho {limit}", "5\n"},
		{"home", "source ~/lib.grsh\nhello(\"Ada\")", "hello Ada\n"},
		{"variable", "source $LIBS/other.grsh\nother()", "other\n"},
		{"in a list", "test -f lib.grsh && source lib.grsh\nhello(\"Ada\")", "hello Ada\n"},
		{"in a block", "if exists(\"lib.grsh\") {\n    source lib.grsh\n    hello(\"in\")\n}\nhello(\"out\")", "hello in\nhello out\n"},
		{"in a function", "func load() {\n    source lib.grsh\n}\nload()\nhello(\"Ada\")", "hello Ada\n"},
		{"through another", "source outer.grsh\nouter()\ninner()", "outer\ninner\n"},
		// A name only counts from the `source` on, and a command of the same
		// name is still one when it is written as a command.
		{"commands stay", "source lib.grsh\nlimit := \"x\"\necho hello limit", "hello limit\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			sess := NewSession(Options{Stdout: &out, Stderr: &out})
			if err := sess.Eval(tc.src); err != nil {
				t.Fatalf("%s\nprinted %q", UserMessage(err), out.String())
			}
			if out.String() != tc.want {
				t.Errorf("printed %q, want %q", out.String(), tc.want)
			}
		})
	}

	// An error in the sourced file is `source`'s to report, when it runs.
	var out bytes.Buffer
	sess := NewSession(Options{Stdout: &out, Stderr: &out})
	err := sess.Eval("echo first\nsource broken.grsh\nfine()")
	if err == nil || !strings.Contains(UserMessage(err), "broken.grsh:4") || out.String() != "first\n" {
		t.Errorf("a broken file: printed %q, error %v", out.String(), err)
	}
}

// TestSourcedPipeIsNotRead: looking ahead into a pipe would wait for a writer
// that the script may be about to start, and then take what it wrote.
func TestSourcedPipeIsNotRead(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := syscall.Mkfifo("pipe", 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan []string, 1)
	go func() { done <- sourcedFiles()("source pipe") }()
	select {
	case srcs := <-done:
		if len(srcs) != 0 {
			t.Errorf("read %q from a pipe", srcs)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting on the pipe")
	}
}

// TestSourceOfItself: a file that sources itself is an error, and the session
// goes on. It used to overflow the Go stack, which ends the process (N-079).
func TestSourceOfItself(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("self.grsh", []byte("source self.grsh\necho not reached\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sess := NewSession(Options{Stdout: &out, Stderr: &out})
	err := sess.Eval("source self.grsh")
	if err == nil || !strings.Contains(UserMessage(err), "does it source itself?") {
		t.Errorf("error %v, want one that names the cause", err)
	}
	if err := sess.Eval("echo alive"); err != nil || out.String() != "alive\n" {
		t.Errorf("afterwards: %v, printed %q; want only \"alive\"", err, out.String())
	}
}
