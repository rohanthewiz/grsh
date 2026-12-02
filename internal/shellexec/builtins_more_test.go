package shellexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInProcessEcho(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"echo a b", "a b\n"},
		{"echo -n a", "a"},
		{`echo -e 'x\ty'`, "x\ty\n"},
		{`echo -ne 'x\ny'`, "x\ny"},
		{`echo 'x\ty'`, "x\\ty\n"}, // -E is the default
		{`echo -e 'stop\c here'`, "stop"},
		{`echo -e '\x41\0102'`, "AB\n"},
		{"echo -x - n", "-x - n\n"}, // not flags: printed as written
		{"echo", "\n"},
	} {
		if got, _ := runLine(t, NewState(), c.line); got != c.want {
			t.Errorf("%s: got %q, want %q", c.line, got, c.want)
		}
	}
	// In a pipeline it is the same echo, as a recorded stage (N-047;
	// TestEchoInAPipelineIsTheBuiltin pins the -e case that diverged).
	if got, _ := runLine(t, NewState(), "echo hi | tr a-z A-Z"); got != "HI\n" {
		t.Errorf("echo in a pipeline: %q", got)
	}
}

func TestInProcessTrueFalsePwd(t *testing.T) {
	st := NewState()
	if _, s := runLine(t, st, "true"); s != 0 {
		t.Errorf("true: %d", s)
	}
	if _, s := runLine(t, st, "false"); s != 1 {
		t.Errorf("false: %d", s)
	}
	if _, s := runLine(t, st, ":"); s != 0 {
		t.Errorf(":: %d", s)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	want, _ := os.Getwd()
	if got, _ := runLine(t, st, "pwd"); got != want+"\n" {
		t.Errorf("pwd: %q, want %q", got, want)
	}
}

func TestDirStack(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	for _, d := range []string{a, b} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	here := func() string { d, _ := os.Getwd(); return filepath.Base(d) }
	st := NewState()

	runLine(t, st, "pushd a")
	if here() != "a" {
		t.Fatalf("pushd a: in %s", here())
	}
	runLine(t, st, "pushd ../b")
	if here() != "b" {
		t.Fatalf("pushd ../b: in %s", here())
	}
	out, _ := runLine(t, st, "dirs")
	if f := strings.Fields(out); len(f) != 3 || filepath.Base(f[0]) != "b" || filepath.Base(f[1]) != "a" {
		t.Errorf("dirs: %q, want b a root", out)
	}
	runLine(t, st, "pushd") // swap the top two
	if here() != "a" {
		t.Errorf("bare pushd: in %s, want a", here())
	}
	runLine(t, st, "popd")
	if here() != "b" {
		t.Errorf("popd: in %s, want b", here())
	}
	runLine(t, st, "popd")
	if d, _ := os.Getwd(); filepath.Base(d) != filepath.Base(root) {
		t.Errorf("second popd: in %s", d)
	}
	if _, s := runLine(t, st, "popd"); s != 1 {
		t.Errorf("popd on an empty stack: status %d, want 1", s)
	}
}

func TestTypeBuiltin(t *testing.T) {
	st := NewState()
	st.Aliases["ll"] = "ls -l"
	st.GoName = func(n string) bool { return n == "greet" }
	for _, c := range []struct{ name, want string }{
		{"ll", "ll is aliased to `ls -l'"},
		{"cd", "cd is a shell builtin"},
		{"echo", "echo is a shell builtin"},
		{"greet", "greet is a Go function"},
		{"ls", "ls is /"},
	} {
		got, s := runLine(t, st, "type "+c.name)
		if s != 0 || !strings.HasPrefix(got, c.want) {
			t.Errorf("type %s: %q (status %d), want %q", c.name, got, s, c.want)
		}
	}
	if got, s := runLine(t, st, "type no-such-cmd-xyz"); s != 1 || !strings.Contains(got, "not found") {
		t.Errorf("type of nothing: %q status %d", got, s)
	}
}

func TestHistoryBuiltin(t *testing.T) {
	st := NewState()
	if got, s := runLine(t, st, "history"); got != "" || s != 0 {
		t.Errorf("no history hook: %q %d", got, s)
	}
	st.History = func() []string { return []string{"ls", "for {\n}", "pwd"} }
	got, _ := runLine(t, st, "history")
	want := "    1  ls\n    2  for {\n       }\n    3  pwd\n"
	if got != want {
		t.Errorf("history:\n%q\nwant\n%q", got, want)
	}
	if got, _ := runLine(t, st, "history 1"); got != "    3  pwd\n" {
		t.Errorf("history 1: %q", got)
	}
}

// exec's refusals; the success path replaces the process, which a test
// cannot survive (it is checked end to end by hand: `exec echo x`).
func TestExecRefusals(t *testing.T) {
	st := NewState()
	st.Embedded = true
	if got, s := runLine(t, st, "exec true"); s != 1 || !strings.Contains(got, "embedded") {
		t.Errorf("embedded exec: %q %d", got, s)
	}
	if got, s := runLine(t, NewState(), "exec"); s != 1 || !strings.Contains(got, "a command is required") {
		t.Errorf("bare exec: %q %d", got, s)
	}
	if _, s := runLine(t, NewState(), "exec no-such-cmd-xyz"); s != 127 {
		t.Errorf("exec of a missing command: status %d, want 127", s)
	}
}
