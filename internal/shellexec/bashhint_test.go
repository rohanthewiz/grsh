package shellexec

import (
	"strings"
	"testing"
)

func TestNotFoundNamesTheGrshSpelling(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"local", "x := 1"},
		{"set", "errexit(true)"},
		{"set -o pipefail", "pipefail(true)"}, // the embedded runner passes the joined argv
		{"eval", `sh("cmd args")`},
		{"trap", "defer"},
		{"exec", "not supported yet"},
		{"done", `for _, x := range xs`},
		{"while", "for cond"},
	} {
		got := notFoundText(c.name)
		if !strings.HasPrefix(got, c.name+": command not found — ") || !strings.Contains(got, c.want) {
			t.Errorf("%q: got %q, want the hint naming %q", c.name, got, c.want)
		}
	}
	if got := notFoundText("nosuchprog"); got != "nosuchprog: command not found" {
		t.Errorf("an ordinary missing command got a hint: %q", got)
	}
}
