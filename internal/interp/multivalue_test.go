package interp

import (
	"fmt"
	"math"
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

// ---- declaration: var a, b = g() (N-056) ----

// One value for many names takes `a, b := g()`'s rules. Each name used to
// take eval1 of its own value, so the call filled the first name through
// the single-value rule and the second failed with "declaration needs a
// type or a value".
func TestVarSpecBindsEveryResult(t *testing.T) {
	// A registry (T, error): the caller owns the error, nil or live --
	// two names never abort, as `n, err := ...` never does.
	mvOut(t, `var n, err = strconv.Atoi("12")
var m, bad = strconv.Atoi("x")
fmt.Println(n, err, m, bad != nil)`, "12 <nil> 0 true\n")
	// A script function's (T, U), and the same from a registry function.
	mvOut(t, `two := func() (int, string) { return 1, "a" }
var a, b = two()
var rest, found = strings.CutPrefix("ab", "a")
fmt.Println(a, b, rest, found)`, "1 a b true\n")
	// Comma-ok on a map index and on a type assertion.
	mvOut(t, `m := map[string]int{"k": 1}
var v, ok = m["k"]
var w, ok2 = m["z"]
var x any = "s"
var s, isS = x.(string)
var i, isI = x.(int)
fmt.Println(v, ok, w, ok2, s, isS, i, isI)`, "1 true 0 false s true 0 false\n")
	// A blank name takes its result and binds nothing.
	mvOut(t, `var _, err = strconv.Atoi("7")
fmt.Println(err)`, "<nil>\n")
}

// The error-return convention holds in a declaration as in `:=`: a
// declared error one past the names is dropped when nil and aborts when
// live, and one name is single-value context.
func TestVarSpecAppliesTheErrorConvention(t *testing.T) {
	mvOut(t, `get := func() (int, string, error) { return 1, "a", nil }
var a, b = get()
var x = mayFail(false)
fmt.Println(a, b, x)`, "1 a ok\n")
	mvErr(t, `get := func() (int, string, error) { return 0, "", errFor("script failed") }
var a, b = get()
fmt.Println("still here")`, "script failed")
	mvErr(t, `var x = mayFail(true)
fmt.Println("still here")`, "it failed")
}

// The spec's type is applied to every name it declares, from one call as
// from a list, and a result the type cannot hold is refused at the call.
func TestVarSpecTypeAppliesToEveryName(t *testing.T) {
	mvOut(t, `two := func() (int, int) { return 3, 4 }
var a, b int64 = two()
fmt.Printf("%T %v %T %v\n", a, a, b, b)
a = 1.9
fmt.Println(a)`, "int64 3 int64 4\n1\n")
	mvErr(t, `two := func() (int, string) { return 3, "s" }
var a, b int = two()`, "cannot use s (string) as int")
}

// Every count Go's checker refuses, in its words: the arity check for a
// declaration (a name with no value, a value with no name -- and a const
// with one value for two names, which can never be a call), and the
// assignment mismatch the one-value form shares with :=.
func TestVarSpecCountIsGos(t *testing.T) {
	mvErr(t, `var a, b, c = 1, 2`, "missing init expr for c")
	mvErr(t, `var a, b, c int = 1, 2`, "missing init expr for c")
	mvErr(t, `const a, b = 1`, "missing init expr for b")
	mvErr(t, `var a, b = 1, 2, 3`, "extra init expr 3")
	mvErr(t, `var a, b = 1, 2, strconv.Atoi("1")`, "extra init expr strconv.Atoi(...)")
	mvErr(t, `pair := func() (int, int) { return 1, 2 }
var a = 1, pair()`, "extra init expr pair()")
	mvErr(t, `var a, b = 1`, "assignment mismatch: 2 variables but 1 value")
	mvErr(t, `var a, b int = 1`, "assignment mismatch: 2 variables but 1 value")
	mvErr(t, `one := func() int { return 1 }
var a, b = one()`, "assignment mismatch: 2 variables but one returns 1 value")
	mvErr(t, `pair := func() (int, error) { return 1, nil }
var a, b, c = pair()`, "assignment mismatch: 3 variables but pair returns 2 values")
	mvErr(t, `none := func() {}
var a, b = none()`, "none() (no value) used as value")
	// One name stays single-value context, as Go has it for a var: not
	// the assignment-mismatch wording `x := pair()` gets.
	mvErr(t, `type P struct{ N int }
pair := func() (int, *P) { return 7, nil }
var x = pair()`, "multiple-value pair() (value of type (int, *P)) in single-value context")
	// A list value is single-valued, wherever it stands.
	mvErr(t, `type P struct{ N int }
pair := func() (int, *P) { return 7, nil }
var x, y = pair(), 1`, "multiple-value pair() (value of type (int, *P)) in single-value context")
}

// A spec's names are bound only after its whole right side is evaluated,
// converted and typed: in a function the scope of a declared name begins
// at the END of its VarSpec. The values here read the OUTER names. Bound
// name by name, as before, the inner a was already in scope for b's
// value -- `1 1` -- and b took the inner a's int type, so the string
// assignment below was refused.
func TestVarSpecBindsAfterItsWholeRightSide(t *testing.T) {
	mvOut(t, `x, y := 5, 6
a := "outer"
{
	var x, y = y, x
	var a, b = 1, a
	b = "still a string"
	fmt.Println(x, y, a, b)
}`, "6 5 1 still a string\n")
}

// A one-name spec costs per iteration what the := it mirrors costs: it
// is answered into a stack array, not the []Value assignRHS builds, so
// moving the value path into declareValues added nothing per
// declaration. Measured against := rather than pinned to a count, so the
// loop shapes in bench_test.go stay the one place a baseline lives.
//
// A spec with a type costs one more, as it did before N-056: evalDecl
// resolves the type into a TypeDesc the binding keeps, and so moves to
// the heap.
func TestVarSpecCostsWhatDefineCosts(t *testing.T) {
	loop := func(stmt string) func(n int) string {
		return func(n int) string {
			return fmt.Sprintf("s := 0\nfor i := 0; i < %d; i++ {\n\t%s\n\ts = x\n}\n_ = s", n, stmt)
		}
	}
	define := perIterationAllocs(t, loop("x := i"))
	decl := perIterationAllocs(t, loop("var x = i"))
	typed := perIterationAllocs(t, loop("var x int = i"))
	if math.Abs(decl-define) > allocTolerance || math.Abs(typed-(define+1)) > allocTolerance {
		t.Errorf("per iteration: x := i %.2f, var x = i %.2f (want the same), var x int = i %.2f (want one more)",
			define, decl, typed)
	}
}

// ---- return g(): a return fits its function's results (N-068) ----

// `return g()` follows `x := g()`: a (T, error) call gives T or aborts, at
// the return and in the callee's name.
func TestReturnTakesTheValueOfAnErrorResult(t *testing.T) {
	const decl = `num := func(s string) int { return strconv.Atoi(s) }
named := func(s string) (n int) {
	defer func() { n++ }()
	return strconv.Atoi(s)
}
`
	mvOut(t, decl+`x := num("41")
fmt.Println(x+1, num("7"), named("9"))`, "42 7 10\n")
	mvErr(t, decl+`x := num("no")
fmt.Println("still here")`, `parsing "no"`)
	mvErr(t, decl+`x := named("no")`, `parsing "no"`)
}

// `return v.(T)` is one value in a function that declares one, and a failed
// assertion is an error there. Declared with two, the ok value is wanted.
func TestReturnOfATypeAssertion(t *testing.T) {
	const decl = `str := func(v any) string { return v.(string) }
two := func(v any) (string, bool) { return v.(string) }
`
	mvOut(t, decl+`x := str("a")
s, ok := two(1)
fmt.Println(x, s == "", ok, (str("b")))`, "a true false b\n")
	mvErr(t, decl+`x := str(1)`, "type assertion failed")
}

// As many values as the function declares still pass through whole, the
// error unread, and so does a (T, U, error) call where (T, U) is declared.
func TestReturnPassesDeclaredResultsOn(t *testing.T) {
	mvOut(t, `both := func(bad bool) (string, error) { return mayFail(bad) }
three := func() (int, int, error) { return 1, 2, nil }
two := func() (int, int) { return three() }
_, err := both(true)
a, b := two()
fmt.Println(err, a, b)`, "it failed 1 2\n")
}

// What the rule cannot fit is reported at the return, whether or not the
// caller looks at the result. It used to be the caller's mismatch.
func TestReturnOfTooManyValuesIsRefused(t *testing.T) {
	mvErr(t, `pair := func() (int, string) { return 1, "a" }
one := func() int { return pair() }
one()`, "too many return values: have (int, string), want (int)")
	mvErr(t, `one := func() int { return 1, "a" }
one()`, "too many return values: have (int, string), want (int)")
	// No declared results: `return g()` is "do this and leave".
	mvOut(t, `leave := func() { return mayFail(false) }
leave()
fmt.Println("ok")`, "ok\n")
}

// ---- a return converts to the declared type (N-076) ----

// An unnamed result is held to what a parameter of its type is held to. The
// first line is the one that mattered: half() returned the int 1, and 1/2
// is 0.
func TestReturnConvertsToTheDeclaredType(t *testing.T) {
	mvOut(t, `half := func() float64 { return 1 }
small := func() uint8 { return 300 }
wait := func() time.Duration { return 5 }
pair := func() (float64, string) { return 3, "x" }
fmt.Println(half()/2, small(), wait())
a, s := pair()
fmt.Println(a/2, s)`, "0.5 44 5ns\n1.5 x\n")
	// return g(): the value fitted from a call converts too.
	mvOut(t, `f := func(s string) float64 { return strconv.Atoi(s) }
fmt.Println(f("5")/2)`, "2.5\n")
	// Left alone, as a parameter leaves them: an any, a container, nil.
	mvOut(t, `a := func() any { return 1 }
xs := func() []any { return []int{1, 2} }
m := func() map[string]int { return nil }
fmt.Println(a(), xs(), m() == nil)`, "1 [1 2] true\n")
	// The caller's struct is returned, not converted into another one.
	mvOut(t, `type P struct{ X float64 }
mk := func() P { return P{X: 1} }
ptr := func(p *P) *P { return p }
q := mk()
ptr(&q).X = 7
fmt.Println(q.X/2)`, "3.5\n")
}

func TestReturnOfTheWrongTypeIsRefused(t *testing.T) {
	const decl = `type P struct{ X int }
type Q struct{ X int }
`
	for _, c := range []struct{ body, want string }{
		{`f := func() int { return "x" }`, "cannot use x (string) as int"},
		{`f := func() string { return 65 }`, "cannot use 65 (int) as string (use strconv.Itoa)"},
		{`f := func() (string, int) { return "a", "b" }`, "cannot use b (string) as int"},
		{`f := func() P { return Q{1} }`, "cannot use Q{X: 1} (Q) as P"},
		{`f := func() *P { return &Q{1} }`, "as *P"},
		{`f := func() (string, error) { return "a" }`, "not enough return values: have (string), want (string, error)"},
	} {
		mvErr(t, decl+c.body+"\nf()", c.want)
	}
	// It is an error of the body, so the function's own defers run.
	out, err := eval(t, `f := func() int {
	defer fmt.Println("deferred")
	return "x"
}
f()`, nil)
	if err == nil || out != "deferred\n" {
		t.Errorf("got %q, %v; want the defer to run and an error", out, err)
	}
}

// `error` is an interface and those are dynamically typed, but a result
// declared one is checked: `return $(make)` from a func() error would hand
// back make's output as the error. A script's own error type passes.
func TestReturnedErrorIsAnError(t *testing.T) {
	const decl = `type Bad struct{ Code int }
type Plain struct{ Code int }
`
	// The method is declared the way the transform leaves it.
	methods := map[string]any{}
	in, cl := callFixture(t, `m := func(e any) string { return "bad" }`, "m", false)
	_ = in
	methods["__m_Bad_Error"] = cl

	run := func(body string) (string, error) { return eval(t, decl+body, methods) }
	out, err := run(`a := func() error { return Bad{3} }
b := func() error { return &Bad{4} }
c := func() error { return nil }
d := func() error { return errors.New("e") }
e := func() (err error) { return Bad{5} }
fmt.Println(a() != nil, b() != nil, c() == nil, d(), e() != nil)`)
	if err != nil || out != "true true true e true\n" {
		t.Errorf("got %q, %v", out, err)
	}
	for body, want := range map[string]string{
		`f := func() error { return "text" }`:       "cannot use text (string) as error",
		`f := func() (err error) { return "text" }`: "cannot use text (string) as error",
		`f := func() (int, error) { return 1, 2 }`:  "cannot use 2 (int) as error",
		`f := func() error { return Plain{1} }`:     "cannot use Plain{Code: 1} (Plain) as error",
	} {
		if _, err := run(body + "\nf()"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", body, err, want)
		}
	}
}
