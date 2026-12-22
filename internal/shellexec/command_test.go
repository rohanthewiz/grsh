package shellexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCommandV: `command -v` asks about a name (N-080). The option used to be
// taken for the command to run.
func TestCommandV(t *testing.T) {
	dir := t.TempDir()
	prog := filepath.Join(dir, "prog")
	if err := os.WriteFile(prog, []byte("#!/bin/sh\necho ran \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Its own echo, to tell the program from the builtin.
	if err := os.WriteFile(filepath.Join(dir, "echo"), []byte("#!/bin/sh\nprintf 'program echo\\n'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for _, tc := range []struct {
		line, out string
		status    int
	}{
		{"command -v prog", prog + "\n", 0},
		{"command -v no-such-prog", "", 1},
		{"command -v no-such-prog prog", prog + "\n", 1},
		{"command -v cd", "cd\n", 0},
		{"command -v echo", "echo\n", 0},
		{"command -v ll", "alias ll='ls -l'\n", 0},
		{"command -v read", "", 1}, // refused by grsh, though macOS has one
		{"command -v gofn", "gofn\n", 0},
		{"command -V prog", "prog is " + prog + "\n", 0},
		{"command -v prog && echo yes", prog + "\nyes\n", 0},
		{"command -v no-such-prog || echo no", "no\n", 0},
		{"command -v prog >/dev/null", "", 0},
		{"command -v prog | tr a-z A-Z", strings.ToUpper(prog) + "\n", 0},
		// Without an option it is still the prefix.
		{"command prog -v", "ran -v\n", 0},
		{"command echo x", "program echo\n", 0},
		{"command echo x | cat", "program echo\n", 0},
	} {
		st := NewState()
		st.Aliases["ll"] = "ls -l"
		st.GoName = func(name string) bool { return name == "gofn" }
		out, status := runLine(t, st, tc.line)
		if out != tc.out || status != tc.status {
			t.Errorf("%s: printed %q with status %d, want %q with %d", tc.line, out, status, tc.out, tc.status)
		}
	}
	if out, status := runLine(t, NewState(), "command -x prog"); status == 0 || !strings.Contains(out, "command -v name") {
		t.Errorf("command -x: status %d, output %q; want the usage", status, out)
	}
	// In the background the output goes to a file, as no order is promised.
	for line, want := range map[string]string{
		"command -v prog": prog + "\n",
		"command echo x":  "program echo\n",
	} {
		st := NewState()
		file := filepath.Join(t.TempDir(), "out")
		if out, status := runLine(t, st, line+" > "+file+" &"); status != 0 {
			t.Fatalf("%s &: status %d, %s", line, status, out)
		}
		runLine(t, st, "wait")
		if b, _ := os.ReadFile(file); string(b) != want {
			t.Errorf("%s &: wrote %q, want %q", line, b, want)
		}
	}
}
