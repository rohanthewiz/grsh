package shellparse

import (
	"strings"
	"testing"
)

// The bash spellings grsh refuses, each with the grsh one in the message
// (N-002). Before, each failed without saying why -- or did not fail at
// all, and printed something the user did not ask for.
func TestBashHabitsNameTheGrshSpelling(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"echo $((1+2))", "use a Go expression: {1+2}"},
		{"echo $(( x * 3 ))", "{x * 3}"},
		{"echo `date`", "use $(...)"},
		{"echo \"now: `date`\"", "use $(...)"},
		{"echo $'a\\nb'", `use a Go string: {"a\nb"}`},
		{"function f() {", "functions are Go: func name(args)"},
	} {
		_, err := Parse(c.src)
		if err == nil {
			t.Errorf("%q: want an error naming %q", c.src, c.want)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: error %q does not name %q", c.src, err, c.want)
		}
	}
	// What must keep working: a literal backtick, and $(...) itself.
	for _, src := range []string{"echo \\`x\\`", "echo \"\\`x\\`\"", "echo '`x`'", "echo $(echo (a))"} {
		if _, err := Parse(src); err != nil {
			t.Errorf("%q: %v", src, err)
		}
	}
}
