package interp

import (
	"strings"
	"testing"
)

// The multi-value rule (multivalue.go, N-054): where a call with more
// than one result may stand, and what it means there.
//
// Two Go functions drive the registry (reflect) side of every case below,
// and their script twins drive the closure side, because the two record
// their signatures in different places (callReflect, callClosure) and
// either could be the one that goes stale.
var mvExtra = map[string]any{
	// (T, error): the shape the error-return convention is about.
	"mayFail": func(bad bool) (string, error) {
		if bad {
			return "", errFor("it failed")
		}
		return "ok", nil
	},
	// One string in, one out: the `lines(readFile(p))` shape.
	"upper": strings.ToUpper,
	// A variadic Go function, as fmt.Println is.
	"joinAll": func(xs ...any) string {
		var b strings.Builder
		for i, x := range xs {
			if i > 0 {
				b.WriteByte('|')
			}
			b.WriteString(stringOf(x))
		}
		return b.String()
	},
	"errFor": errFor,
}

func mvOut(t *testing.T, body, want string) {
	t.Helper()
	out, err := eval(t, body, mvExtra)
	if err != nil {
		t.Fatalf("run: %v\noutput so far: %q\nsource:\n%s", err, out, body)
	}
	if out != want {
		t.Errorf("got %q, want %q\nsource:\n%s", out, want, body)
	}
}

func mvErr(t *testing.T, body, substr string) {
	t.Helper()
	out, err := eval(t, body, mvExtra)
	if err == nil {
		t.Fatalf("expected an error, got none\noutput: %q\nsource:\n%s", out, body)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Errorf("error %q does not contain %q\nsource:\n%s", err.Error(), substr, body)
	}
}

// ---- spread: Go's rule, where g has no trailing error ----

// f(g()) passes all of g's results to f, into a script function, a
// variadic one, a registry variadic, and through parentheses -- each line
// as `go run` prints it.
func TestSpreadMatchesGo(t *testing.T) {
	mvOut(t, `two := func() (int, int) { return 1, 2 }
add := func(a, b int) int { return a + b }
sum := func(xs ...int) int {
	s := 0
	for _, x := range xs {
		s += x
	}
	return s
}
fmt.Println(two())
fmt.Println(add(two()))
fmt.Println(sum(two()))
fmt.Println(fmt.Sprint(two()))
fmt.Println(add((two())))
fmt.Println(joinAll(two()))`, "1 2\n3\n3\n1 2\n3\n1|2\n")
}

// A method's receiver heads its own parameter list but is not an
// argument: p.Add(two()) fills a and b, for a value and a pointer
// receiver alike.
func TestSpreadIntoAMethod(t *testing.T) {
	mvOut(t, `type P struct{ N int }
__m_P_Add := func(p P, a, b int) int { return p.N + a + b }
__m_P_Set := func(p *P, a, b int) { p.N = a * b }
two := func() (int, int) { return 3, 4 }
p := P{N: 10}
fmt.Println(p.Add(two()))
p.Set(two())
fmt.Println(p.N)`, "17\n12\n")
}

// `defer f(g())` spreads where Go evaluates it: at the defer statement.
func TestSpreadIntoADeferredCall(t *testing.T) {
	mvOut(t, `two := func() (int, int) { return 1, 2 }
show := func(a, b int) { fmt.Println("deferred", a, b) }
f := func() {
	defer show(two())
	fmt.Println("body")
}
f()`, "body\ndeferred 1 2\n")
}

// What decides "g has a trailing error" is g's DECLARED result list, not
// its values: (int, *P) returning nil spreads and prints <nil>, as Go
// does. Read off the values, that nil is indistinguishable from a nil
// error, and the call would have printed 7 alone.
func TestSpreadReadsTheDeclaredResultsNotTheValues(t *testing.T) {
	mvOut(t, `type P struct{ N int }
pair := func() (int, *P) { return 7, nil }
fmt.Println(pair())`, "7 <nil>\n")
}

// The signature is the one g returned with, not one recorded by a call g
// made along the way -- including its deferred calls, which run after
// its return statement. Each inner call below is (T, error); had its
// signature been the one read, two() would have looked like a (T, error)
// and been refused as one.
func TestSpreadIsNotFooledByCallsInsideG(t *testing.T) {
	mvOut(t, `two := func() (int, int) {
	defer func() { _, _ = strconv.Atoi("1") }()
	_ = mayFail(false)
	return 1, 2
}
fmt.Println(two())`, "1 2\n")
}

// A count that does not fit is Go's error, worded as Go words it, and
// placed at g -- not the callee's "expects 1 argument(s), got 2", which
// reads wrong beside a call with one argument.
func TestSpreadCountMismatchIsGosMessage(t *testing.T) {
	mvErr(t, `two := func() (int, int) { return 1, 2 }
add3 := func(a, b, c int) int { return a }
add3(two())`, "not enough arguments in call to add3: have (int, int), want (int, int, int)")
	mvErr(t, `two := func() (int, int) { return 1, 2 }
fmt.Println(upper(two()))`, "too many arguments in call to upper: have (int, int), want (string)")
}

// ---- (T, error): the first value, with the convention applied ----

// A nil error passes the value; the error is not spread into a variadic
// f, so fmt.Println(json.Parse(...)) keeps printing just the value.
func TestErrorResultArgumentPassesTheValue(t *testing.T) {
	mvOut(t, `fmt.Println(upper(mayFail(false)))
fmt.Println(mayFail(false))
fmt.Println(joinAll(mayFail(false)))`, "OK\nok\nok\n")
}

// A non-nil error in argument position aborts, as `v := g()` does. It
// used to be dropped: upper ran on "" and the script carried on.
func TestErrorResultArgumentAborts(t *testing.T) {
	for _, body := range []string{
		`fmt.Println(upper(mayFail(true)))`, // a one-parameter f
		`fmt.Println(mayFail(true))`,        // a variadic f
		`s := upper(mayFail(true))`,         // inside an assignment's right side
	} {
		mvErr(t, body+"\nfmt.Println(\"still here\")", "it failed")
	}
}

// The same convention everywhere else one value is wanted: an operand,
// a condition, an index, a composite literal's element.
func TestErrorResultInEverySingleValueContextAborts(t *testing.T) {
	for _, body := range []string{
		`x := mayFail(true) + "!"`,
		`if mayFail(true) == "" { fmt.Println("ran on empty") }`,
		`m := map[string]int{}
_ = m[mayFail(true)]`,
		`xs := []string{mayFail(true)}`,
	} {
		mvErr(t, body, "it failed")
	}
	mvOut(t, `fmt.Println(mayFail(false) + "!")`, "ok!\n")
}

// A script function's (T, error) is held to the same rule as a registry
// function's: the signature comes from callClosure there.
func TestScriptErrorResultArgumentAborts(t *testing.T) {
	mvErr(t, `get := func() (string, error) { return "", errFor("script failed") }
fmt.Println(upper(get()))`, "script failed")
	mvOut(t, `get := func() (string, error) { return "v", nil }
fmt.Println(upper(get()))`, "V\n")
}

// f declaring exactly g's results, error included, gets them all: it
// asked for the error, so it handles it. Go's `must(g())` helper.
func TestExactArityTakesTheError(t *testing.T) {
	mvOut(t, `must := func(s string, err error) string {
	if err != nil {
		return "handled: " + err.Error()
	}
	return s
}
fmt.Println(must(mayFail(false)))
fmt.Println(must(mayFail(true)))`, "ok\nhandled: it failed\n")
}

// ---- refused: shapes with no one value to pick ----

// Go's message, for an operand and for a builtin -- builtins take the
// single-value rule only.
func TestMultiValueInSingleValueContextIsRefused(t *testing.T) {
	mvErr(t, `two := func() (int, int) { return 1, 2 }
x := two() + 1`, "multiple-value two() (value of type (int, int)) in single-value context")
	mvErr(t, `two := func() (int, int) { return 1, 2 }
fmt.Println(len(two()))`, "multiple-value two() (value of type (int, int)) in single-value context")
	mvErr(t, `two := func() (int, int) { return 1, 2 }
a, b := two(), 1`, "multiple-value two() (value of type (int, int)) in single-value context")
}

// A trailing error does not license dropping a result before it:
// (int, string, error) into a variadic f is refused, not cut to its
// first value.
func TestThreeResultsWithAnErrorAreRefused(t *testing.T) {
	mvErr(t, `three := func() (int, string, error) { return 1, "x", nil }
fmt.Println(three())`, "multiple-value three() (value of type (int, string, error)) in single-value context")
}

// ---- assignment: the same declared-results question (N-055) ----

// `x := g()` drops g's last result only when g DECLARES it error. A nil
// *P is not a nil error, though the two arrive as the same untyped nil:
// Go refuses, in these words, and so does grsh -- for a script function,
// a method, and a registry function alike. It used to bind 7.
func TestAssignReadsTheDeclaredResultsNotTheValues(t *testing.T) {
	mvErr(t, `type P struct{ N int }
pair := func() (int, *P) { return 7, nil }
x := pair()
fmt.Println(x)`, "assignment mismatch: 1 variable but pair returns 2 values")
	// A method, spelled as the transform spells `func (T) pair()`.
	mvErr(t, `type P struct{ N int }
type T struct{}
__m_T_pair := func(T) (int, *P) { return 7, nil }
var t T
x := t.pair()
fmt.Println(x)`, "assignment mismatch: 1 variable but t.pair returns 2 values")
	// A registry (T, bool): the bool is no error either, nil or not.
	mvErr(t, `x := strings.CutPrefix("ab", "a")
fmt.Println(x)`, "assignment mismatch: 1 variable but strings.CutPrefix returns 2 values")
	// `=` is held to it as `:=` is.
	mvErr(t, `type P struct{ N int }
pair := func() (int, *P) { return 7, nil }
x := 0
x = pair()`, "assignment mismatch: 1 variable but pair returns 2 values")
}

// The convention itself is unchanged: a declared error is dropped when
// nil and aborts when not, for one target and for several, from a script
// function and a registry one.
func TestAssignStillAppliesTheErrorConvention(t *testing.T) {
	mvOut(t, `x := mayFail(false)
get := func() (int, string, error) { return 1, "a", nil }
a, b := get()
fmt.Println(x, a, b)`, "ok 1 a\n")
	mvErr(t, `x := mayFail(true)
fmt.Println("still here")`, "it failed")
	mvErr(t, `get := func() (int, string, error) { return 0, "", errFor("script failed") }
a, b := get()
fmt.Println("still here")`, "script failed")
}

// The signature read is g's own, not that of a (T, error) call g made on
// the way -- including a deferred one, which returns after g's return
// statement ran. Had that been read, pair() would have passed as a
// (T, error) with a nil error and bound 7.
func TestAssignIsNotFooledByCallsInsideG(t *testing.T) {
	mvErr(t, `type P struct{ N int }
pair := func() (int, *P) {
	defer func() { _, _ = strconv.Atoi("1") }()
	_ = mayFail(false)
	return 7, nil
}
x := pair()`, "assignment mismatch: 1 variable but pair returns 2 values")
}

// Every mismatch in Go's words: the call form, the list form, a call with
// no result, and a function literal, which exprText cannot spell. The
// $(...) spelling needs the transform, so it is pinned in the runner's
// TestErrorPositions instead.
func TestAssignMismatchIsGosMessage(t *testing.T) {
	mvErr(t, `one := func() int { return 1 }
a, b := one()`, "assignment mismatch: 2 variables but one returns 1 value")
	mvErr(t, `a, b := 1, 2, 3`, "assignment mismatch: 2 variables but 3 values")
	mvErr(t, `a, b := 1`, "assignment mismatch: 2 variables but 1 value")
	mvErr(t, `none := func() {}
a, b := none()`, "none() (no value) used as value")
	mvErr(t, `type P struct{ N int }
x := func() (int, *P) { return 1, nil }()`, "assignment mismatch: 1 variable but func literal returns 2 values")
}

// A parenthesised type assertion is the single-target assertion it
// wraps: its ok value does not leak into the count, and a failure is the
// assertion's error. It used to fail as `1 variables but 2 values`.
func TestAssignParenthesisedTypeAssertion(t *testing.T) {
	mvOut(t, `var v any = 3
x := (v.(int))
fmt.Println(x)`, "3\n")
	mvErr(t, `var v any = "s"
x := (v.(int))`, "type assertion failed")
}
