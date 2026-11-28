package shellparse

import (
	"strings"
	"testing"
)

// FuzzShellparseParse: a shell parses whatever is typed at it, so a panic
// here is the REPL's problem, not the user's (N-029). Errors are fine;
// crashing, and answering differently on a second call, are not.
func FuzzShellparseParse(f *testing.F) {
	for _, s := range []string{
		"echo hi", "ls -l | wc -l && echo ok || echo no", "a; b & c",
		"cat <<EOF\nbody $X ${Y}\nEOF\n", "cat <<-'E'\n\tq\n\tE\n",
		"echo $(ls $(pwd)) \"$HOME\" '$lit'", "x 2>&1 >out <in &>both &>>app",
		"echo {1 + 2} {strings.ToUpper(\"a\")}", "echo \\$ \\\\ \"\\\"\"",
		"echo $? $$ $! ${?}", "echo # comment", "(", ")", "<<", "{", "$(", "\"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		cl1, err1 := Parse(src)
		cl2, err2 := Parse(src)
		if (err1 == nil) != (err2 == nil) {
			t.Fatalf("Parse is not deterministic on %q: %v then %v", src, err1, err2)
		}
		if err1 == nil && (cl1 == nil) != (cl2 == nil) {
			t.Fatalf("Parse returned nil once and a list once on %q", src)
		}
		// A successful parse of shell input that is not blank must hold
		// something to run; an empty list for `echo` would be a silently
		// dropped command.
		if err1 == nil && cl1 != nil && len(cl1.Items) == 0 && strings.TrimSpace(src) != "" &&
			!strings.HasPrefix(strings.TrimSpace(src), "#") {
			t.Logf("empty parse for %q", src) // not fatal: `;` alone is legitimately empty
		}
	})
}
