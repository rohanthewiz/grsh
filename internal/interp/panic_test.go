package interp

import (
	"errors"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// Go's panic/recover semantics, one rule per case. Each case names the rule
// it pins, because the implementation reaches them by different routes
// (the panicCtx stack, its depth test, the zero-results path in callClosure)
// and a regression in one route leaves the others passing.
func TestPanicRecover(t *testing.T) {
	cases := []struct{ name, body, want string }{
		{"recover returns the panic value", `
f := func() {
	defer func() { fmt.Println("got", recover()) }()
	panic("boom")
}
f()
fmt.Println("after")`, "got boom\nafter\n"},

		{"recover sees an interpreter runtime error", `
f := func() {
	defer func() { fmt.Println(recover()) }()
	x := 0
	fmt.Println(1 / x)
}
f()`, "runtime error: integer division by zero\n"},

		{"a recovered function returns its results' zero values", `
f := func() (int, string, error) {
	defer func() { recover() }()
	panic("x")
}
a, b, c := f()
fmt.Printf("%d %q %v\n", a, b, c)`, "0 \"\" <nil>\n"},

		{"recover outside a panic is nil", `
f := func() {
	defer func() { fmt.Println(recover()) }()
}
f()`, "<nil>\n"},

		{"recover not called directly by the deferred function is nil", `
helper := func() { fmt.Println("helper:", recover()) }
g := func() {
	defer func() {
		helper()
		fmt.Println("direct:", recover())
	}()
	panic("p")
}
g()`, "helper: <nil>\ndirect: p\n"},

		{"only the first recover takes the panic", `
f := func() {
	defer func() { fmt.Println("second:", recover()) }()
	defer func() { fmt.Println("first:", recover()) }()
	panic("once")
}
f()`, "first: once\nsecond: <nil>\n"},

		{"a panic unwinds through frames that do not recover", `
inner := func() { panic("deep") }
outer := func() {
	defer func() { fmt.Println("outer got", recover()) }()
	inner()
	fmt.Println("unreached")
}
outer()`, "outer got deep\n"},

		{"panic with an error value recovers the error", `
f := func() {
	defer func() {
		r := recover()
		e, ok := r.(error)
		fmt.Println(ok, e)
	}()
	panic(errors.New("bad"))
}
f()`, "true bad\n"},

		{"panic(nil) is not mistaken for no panic", `
f := func() {
	defer func() { fmt.Println(recover() != nil) }()
	panic(nil)
}
f()`, "true\n"},

		{"top-level recover ends the script normally", `
defer func() { fmt.Println("top:", recover()) }()
panic("at top")`, "top: at top\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.body, c.want) })
	}
}

// An unrecovered panic is an ordinary positioned error, rendered the way
// Go's runtime prints one.
func TestPanicUnrecovered(t *testing.T) {
	out, err := eval(t, "fmt.Println(\"before\")\npanic(\"boom\")\nfmt.Println(\"after\")", nil)
	if err == nil {
		t.Fatal("expected the panic to fail the run")
	}
	if !strings.Contains(err.Error(), "panic: boom") {
		t.Errorf("error %q should read `panic: boom`", err)
	}
	if out != "before\n" {
		t.Errorf("output %q: the statement after the panic must not run", out)
	}
	var p PanicErr
	if !errors.As(err, &p) || p.Val != "boom" {
		t.Errorf("error should carry the panic value; got %#v", p)
	}
}

// recover must not swallow the two errors that are not script failures:
// Ctrl+C, and `exit N`. Either one recovered would break a promise made
// elsewhere -- a loop with a recovering helper could not be stopped.
func TestRecoverDoesNotStopInterruptOrExit(t *testing.T) {
	for _, e := range []error{shellexec.ErrInterrupted, shellexec.ExitErr{Code: 3}} {
		raise := func() error { return e }
		got, err := eval(t, `
f := func() {
	defer func() { fmt.Println("recovered:", recover()) }()
	if err := raise(); err != nil {
		fail(err)
	}
}
f()`, map[string]any{
			"raise": raise,
			// fail stands in for the evaluator propagating the error: a
			// registry function's returned error in statement position
			// unwinds, and returning the sentinel itself keeps it
			// errors.Is-able.
			"fail": func(err error) error { return err },
		})
		if !errors.Is(err, e) && !errors.As(err, new(shellexec.ExitErr)) {
			t.Errorf("%v: want it to reach the top, got err=%v out=%q", e, err, got)
		}
		if !strings.Contains(got, "recovered: <nil>") {
			t.Errorf("%v: the deferred call should run and see no panic; out=%q", e, got)
		}
	}
}

func TestPrintClearNew(t *testing.T) {
	// print/println go to stderr; the harness merges the two streams.
	wantOut(t, `println("a", 1); print("b", 2, "\n")`, "a 1\nb2\n")
	wantOut(t, `m := map[string]int{"a": 1, "b": 2}; clear(m); fmt.Println(len(m))`, "0\n")
	wantOut(t, `s := []int{1, 2, 3}; clear(s); fmt.Println(s, len(s))`, "[0 0 0] 3\n")
	wantOut(t, `
type P struct{ X int }
s := []P{{1}, {2}}
clear(s)
fmt.Println(s[0].X, s[1].X)`, "0 0\n")
	// An array-of-structs element clears to zero structs too, not to the
	// nil pointers reflect's Clear leaves in the array (Go prints 0 0).
	wantOut(t, `
type P struct{ X int }
s := [][2]P{{{1}, {2}}}
clear(s)
fmt.Println(s[0][0].X, s[0][1].X)`, "0 0\n")
	// new(T) used to be refused for want of pointers; it is a pointer to
	// a fresh zero T now (N-005, covered in pointer_test.go).
	wantOut(t, `x := new(int); *x = 3; fmt.Println(*x)`, "3\n")
	wantErr(t, `clear(3)`, "clear is not defined on int")
}
