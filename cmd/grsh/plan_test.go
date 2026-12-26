package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPlanFlag: `grsh --plan` from the command line. What a plan does is tested in
// internal/journal.
func TestPlanFlag(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	const note = "grsh: this is a preview. 1 step was not done, and taken to succeed.\n"
	dir := t.TempDir()
	writeScript(t, dir, "s.grsh", "touch {args()[0]}\nexit 3\n")
	writeScript(t, dir, "out.grsh", "x := $(ls s.grsh)\nfmt.Println(x)\n")
	writeScript(t, dir, "bad.grsh", "touch x\nx := (\n")
	for _, tc := range []struct {
		args       []string
		stdin      string
		code       int
		out, stder string
	}{
		{args: []string{"--plan", "s.grsh", "a b"}, code: 3, out: "  s.grsh:1   touch 'a b'\n", stder: note},
		{args: []string{"--plan", "-c", "touch x"}, out: "  <eval>:1   touch x\n", stder: note},
		{args: []string{"--plan"}, stdin: "touch x\n", out: "  <stdin>:1   touch x\n", stder: note},
		{args: []string{"--plan", "--plan-run=ls", "out.grsh"}, out: "  out.grsh:1   ls s.grsh   # ran\ns.grsh\n"},
		{args: []string{"--plan", "--plan-run", "git, ls", "-x", "out.grsh"}, out: "  out.grsh:1   ls s.grsh   # ran\ns.grsh\n", stder: "+ ls s.grsh\n"},
		{args: []string{"--plan", "nothere.grsh"}, code: 2, stder: "grsh: open nothere.grsh: no such file or directory\n"},
		{args: []string{"--plan", "--journal", "s.grsh"}, code: 2, stder: "grsh: --plan does nothing that --journal could record. Use one of them\n"},
		{args: []string{"--plan-run=ls", "s.grsh"}, code: 2, stder: "grsh: --plan-run is for --plan\n"},
	} {
		if r := runIn(t, bin, dir, tc.stdin, tc.args...); r.code != tc.code || r.stdout != tc.out || r.stderr != tc.stder {
			t.Errorf("%q: %+v", tc.args, r)
		}
	}
	if r := run(t, bin, dir, "--plan", "bad.grsh"); r.code != 1 || r.stdout != "" || strings.Contains(r.stderr, "preview") {
		t.Errorf("a syntax error: %+v", r)
	}

	screen, code := atTerminal(t, bin, dir, "r\n", "--plan", "out.grsh")
	if code != 0 || !strings.Contains(screen, "    out.grsh:1   ls s.grsh\n  [r]un ls, here and from now on  [g]o on without  [q]uit: ") || !strings.HasSuffix(screen, "\ns.grsh\n") {
		t.Errorf("status %d, screen:\n%s", code, screen)
	}
	if screen, code := atTerminal(t, bin, dir, "\x04", "--plan", "out.grsh"); code != 2 || !strings.HasSuffix(screen, "grsh: the plan was ended\n") {
		t.Errorf("Ctrl+D: status %d, screen:\n%s", code, screen)
	}
	// No script. The prompt would run what is typed.
	if screen, code := atTerminal(t, bin, dir, "", "--plan"); code != 2 || screen != "grsh: --plan needs a script\n" {
		t.Errorf("no script: status %d, screen:\n%s", code, screen)
	}

	left, _ := filepath.Glob(filepath.Join(dir, "*"))
	if len(left) != 3 {
		t.Errorf("there are other files now: %q", left)
	}
	if h, _ := os.ReadDir(home); len(h) != 0 {
		t.Errorf("in the home directory: %v", h)
	}
}
