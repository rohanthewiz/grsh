package runner

import (
	"bytes"
	"strings"
	"testing"
)

// lastUnitErr evaluates each unit in turn on one session and returns the
// user-facing message of the LAST unit's error ("" when it succeeded).
// Earlier units must succeed -- they are setup.
func lastUnitErr(t *testing.T, units ...string) string {
	t.Helper()
	var out bytes.Buffer
	s := NewSession(Options{Stdout: &out, Stderr: &out})
	for i, u := range units {
		err := s.Eval(u)
		if i < len(units)-1 {
			if err != nil {
				t.Fatalf("setup unit %d failed: %v", i+1, err)
			}
			continue
		}
		if err == nil {
			return ""
		}
		return UserMessage(err)
	}
	return ""
}

// TestErrorColumnsAreScriptColumns pins the column half of an error
// position, which had never worked: the //line directive carried no
// column, so go/token reported 0 for every node and every message read
// `file:2:0:`. With real columns come two ways to get them wrong, both on
// lines the transform rewrites -- a hoisted `func name(` grows by three
// bytes and a `$(...)` becomes `__capture(n)` -- and both are covered.
//
// Each case names the token the column must land on, and the test derives
// the expected column from the source text rather than from a hand count,
// so a case cannot be "fixed" by adjusting a number.
func TestErrorColumnsAreScriptColumns(t *testing.T) {
	tests := []struct {
		name string
		src  string
		at   string // the column must point at the first occurrence of this
		line int
		msg  string
	}{
		{"untouched line", "x := 1\n  y := x + nope", "nope", 2, "undefined: nope"},
		{"call argument", "fmt.Println(nope)", "nope", 1, "undefined: nope"},
		{"hoisted func, same line", "func greet(n string) string { return n + missing }\ngreet(\"a\")", "missing", 1, "undefined: missing"},
		{"hoisted func, later line", "func greet(n string) string {\n\treturn n + missing\n}\ngreet(\"a\")", "missing", 2, "undefined: missing"},
		{"after one capture", "out := $(echo hi) + undefinedThing", "undefinedThing", 1, "undefined: undefinedThing"},
		{"after two captures", `a := $(echo 1) + $(echo "two words") + nope`, "nope", 1, "undefined: nope"},
		{"before a capture", "a := nope + $(echo 1)", "nope", 1, "undefined: nope"},
		{"method hoist", "type P struct{ X int }\nfunc (p P) Get(d int) int { return p.X/d + zzz }\np := P{1}\np.Get(1)", "zzz", 2, "undefined: zzz"},
		{"parse error after a capture", "out := $(echo hi) + )", ")", 1, "expected operand, found ')'"},
		{"parse error, plain line", "x := 5 + )", ")", 1, "expected operand, found ')'"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := lastUnitErr(t, tc.src)
			srcLine := strings.Split(tc.src, "\n")[tc.line-1]
			// For the parse-error cases the token is the LAST such byte
			// (an opening `$(` contains no `)` but the capture does).
			idx := strings.Index(srcLine, tc.at)
			if tc.at == ")" {
				idx = strings.LastIndex(srcLine, tc.at)
			}
			if idx < 0 {
				t.Fatalf("test bug: %q not on line %d", tc.at, tc.line)
			}
			want := "<eval>:" + itoa(tc.line) + ":" + itoa(idx+1) + ": " + tc.msg
			if got != want {
				t.Errorf("got  %q\nwant %q", got, want)
			}
		})
	}
}

// TestErrorInEarlierUnitHasAPosition: a function is nearly always defined
// in an earlier unit than the one that calls it -- at a prompt, always.
// Its body's positions index the fileset of the unit that parsed it, and
// resolving them against the calling unit's fileset printed `:0:0:`.
//
// The position must now be real, and must be marked as belonging to an
// earlier input: both units are named "<eval>", and an unmarked
// `<eval>:2:13` would point the reader at line 2 of the call.
func TestErrorInEarlierUnitHasAPosition(t *testing.T) {
	def := "x := 1\n\nfunc boom(n int) int {\n\treturn n / (n - n)\n}"

	got := lastUnitErr(t, def, "boom(3)")
	if want := "earlier <eval>:4:9: integer division by zero"; got != want {
		t.Errorf("cross-unit error:\n got  %q\n want %q", got, want)
	}

	// The same function called from the unit that defines it is NOT
	// earlier, and says so by saying nothing.
	got = lastUnitErr(t, def+"\nboom(3)")
	if want := "<eval>:4:9: integer division by zero"; got != want {
		t.Errorf("same-unit error:\n got  %q\n want %q", got, want)
	}

	// After the cross-unit call returns, the caller's own positions are
	// its own again: the source switch must be undone on the error path.
	var out bytes.Buffer
	s := NewSession(Options{Stdout: &out, Stderr: &out})
	if err := s.Eval(def); err != nil {
		t.Fatal(err)
	}
	err := s.Eval("_, e := 0, 0\nfunc wrap() int { return boom(1) }\nwrap()")
	if got := UserMessage(err); got != "earlier <eval>:4:9: integer division by zero" {
		t.Errorf("nested cross-unit error = %q", got)
	}
	err = s.Eval("y := 2\nz := y + nowhere")
	if got, want := UserMessage(err), "<eval>:2:10: undefined: nowhere"; got != want {
		t.Errorf("position after a cross-unit failure:\n got  %q\n want %q", got, want)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
