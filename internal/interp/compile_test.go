package interp

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ---- the compiled evaluator against the walker (N-036) ----
//
// compile.go claims each compiled node does what its walker case does,
// in the same order, with the same errors. Two kinds of check hold it to
// that:
//
//   - The whole suite runs both ways. By default every statement is
//     compiled (top level included), so the existing tests exercise the
//     compiler; GRSH_INTERP=walk runs the same tests on the walker.
//   - The differential corpus below runs each script under both
//     evaluators in one process and requires identical output AND
//     identical error text, positions included. A script whose behavior
//     matters on its own also pins its expected output, so the two
//     agreeing on a wrong answer still fails.
//
// The corpus leans on what the compiler does differently from the walker:
// cached name resolution (shadowing, late globals, shadowed predeclared
// names and packages), elided block scopes (declarations, closures), the
// inline int paths, the multi-value assignment rules, and control flow
// across compiled and walked statements.

// runMode runs body as a script with the compiler on (walk false) or off,
// returning what it printed and its error text ("" for none).
func runMode(t *testing.T, body string, walk bool) (string, string) {
	t.Helper()
	var out bytes.Buffer
	in := newTestInterp(&out, nil)
	in.walkOnly = walk
	src := "package main\n\nfunc __main() {\n" + body + "\n}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "t.grsh", src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("harness: the test source is not valid Go: %v\n%s", err, src)
	}
	errText := ""
	if err := in.Run(fset, f); err != nil {
		errText = err.Error()
	}
	return out.String(), errText
}

var differentialCorpus = []struct {
	name string
	src  string
	// want, when set, is the output both must produce; wantErr, when
	// set, a substring the error must contain.
	want, wantErr string
}{
	{name: "sum loop", src: `s := 0
for i := 0; i < 1000; i++ {
	s = s + i
}
fmt.Println(s)`, want: "499500\n"},

	{name: "compound ops", src: `s, f, str := 10, 1.5, "a"
s += 5; s -= 1; s *= 2; s /= 4; s %= 5
f += 1; f *= 2
str += "b"
s <<= 2; s |= 1; s &^= 1; s ^= 3
fmt.Println(s, f, str)`},

	{name: "inc dec kinds", src: `i, f := 0, 0.5
i++; i++; i--
f++
d := time.Second
d++
fmt.Println(i, f, int64(d))`},

	{name: "mixed arithmetic falls to binaryOp", src: `a := 3
b := 1.5
fmt.Println(a * 2, b * 2, float64(a) + b, "x" + "y", a == 3, b != 1.5, "a" < "b")`},

	{name: "per-iteration clause variable", src: `fs := []any{}
for i := 0; i < 3; i++ {
	fs = append(fs, func() int { return i })
}
for _, f := range fs {
	fmt.Println(f())
}`, want: "0\n1\n2\n"},

	{name: "range closures and pointers", src: `var ps []*int
for _, v := range []int{4, 5, 6} {
	ps = append(ps, &v)
}
for i := 0; i < 3; i++ {
	ps = append(ps, &i)
}
for _, p := range ps {
	fmt.Print(*p, " ")
}
fmt.Println()`, want: "4 5 6 0 1 2 \n"},

	{name: "labels", src: `outer:
for i := 0; i < 3; i++ {
	for j := 0; j < 3; j++ {
		if j == 1 {
			continue outer
		}
		if i == 2 {
			break outer
		}
		fmt.Println(i, j)
	}
}
fmt.Println("done")`, want: "0 0\n1 0\ndone\n"},

	{name: "break inside walked switch", src: `for i := 0; i < 5; i++ {
	switch {
	case i == 3:
		fmt.Println("stop")
	}
	if i == 3 {
		break
	}
	fmt.Println(i)
}`, want: "0\n1\n2\nstop\n"},

	{name: "loop inside walked switch clause", src: `n := 2
switch n {
case 2:
	t := 0
	for i := 0; i < 4; i++ {
		t += i
	}
	fmt.Println(t)
}`, want: "6\n"},

	{name: "return from nested loops", src: `find := func(xs []int, want int) int {
	for i := range xs {
		for j := 0; j < 2; j++ {
			if xs[i] == want {
				return i*10 + j
			}
		}
	}
	return -1
}
fmt.Println(find([]int{5, 6, 7}, 6), find([]int{1}, 9))`, want: "10 -1\n"},

	{name: "shadowing after a closure caches", src: `x := 1
get := func() int { return x }
{
	fmt.Println(get())
	x := 2
	fmt.Println(x, get())
}
x = 3
fmt.Println(get())
for i := 0; i < 2; i++ {
	fmt.Println(x)
	x := 10 + i
	fmt.Println(x)
}`, want: "1\n2 1\n3\n3\n10\n3\n11\n"},

	{name: "a global declared after the miss", src: `f := func() int { return later }
probe := func() (failed bool) {
	defer func() {
		if recover() != nil {
			failed = true
		}
	}()
	f()
	return false
}
fmt.Println(probe())
later := 7
fmt.Println(f(), probe())`, want: "true\n7 false\n"},

	{name: "shadowed predeclared names", src: `f := func() {
	nil := 5
	true := false
	fmt.Println(nil, true)
}
f()
fmt.Println(nil == nil, true)`, want: "5 false\ntrue true\n"},

	{name: "a variable shadows a package", src: `up := func(s string) string { return strings.ToUpper(s) }
fmt.Println(up("a"))
g := func() {
	strings := "local"
	fmt.Println(strings)
}
g()`, want: "A\nlocal\n"},

	{name: "a variable shadows a builtin", src: `f := func(xs []int) int {
	len := func(xs []int) int { return 99 }
	return len(xs)
}
fmt.Println(f(nil), len([]int{1, 2}))`, want: "99 2\n"},

	{name: "recursion", src: `fib := func(n int) int {
	if n < 2 {
		return n
	}
	return fib(n-1) + fib(n-2)
}
fmt.Println(fib(15))`, want: "610\n"},

	{name: "multi-value rules", src: `n, err := strconv.Atoi("12")
fmt.Println(n, err)
_, err = strconv.Atoi("zz")
fmt.Println(err != nil)
m := strconv.Itoa(5)
fmt.Println(m)
a, b := 1, "s"
a, b = 2, "t"
fmt.Println(a, b)
x, y := 1, 2
x, y = y, x
fmt.Println(x, y)`},

	{name: "a single-value call aborts on its error", src: `x := strconv.Atoi("zz")
fmt.Println("not reached", x)`, wantErr: "invalid syntax"},

	{name: "a statement call aborts on its error", src: `f := func() error { return errors.New("boom") }
f()
fmt.Println("not reached")`, wantErr: "boom"},

	{name: "an ignored error does not abort", src: `f := func() error { return errors.New("boom") }
_ = f()
fmt.Println("reached")`, want: "reached\n"},

	{name: "assignment mismatch", src: `pair := func() (int, int) { return 1, 2 }
x := pair()
fmt.Println(x)`, wantErr: "assignment mismatch"},

	{name: "typed variable refuses another type", src: `f := func() {
	x := 1
	for i := 0; i < 2; i++ {
		x = "s"
	}
}
f()`, wantErr: "cannot use"},

	{name: "undefined name in a function", src: `f := func() int {
	return nope + 1
}
f()`, wantErr: "undefined: nope"},

	{name: "assigning an undeclared name", src: `for i := 0; i < 1; i++ {
	ghost = 1
}`, wantErr: "use := to declare"},

	{name: "division by zero is positioned", src: `d := 0
for i := 0; i < 3; i++ {
	fmt.Println(10 / (2 - i - d))
}`, wantErr: "integer division by zero"},

	{name: "condition must be bool", src: `for i := 0; i; i++ {
}`, wantErr: "condition must be bool"},

	{name: "named results, defer and recover", src: `safe := func(n int) (r int, err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("recovered: %v", e)
			r = -1
		}
	}()
	r = 100 / n
	return r, nil
}
r, err := safe(4)
fmt.Println(r, err)
r, err = safe(0)
fmt.Println(r, err)`, want: "25 <nil>\n-1 recovered: runtime error: integer division by zero\n"},

	{name: "variadic and builtins", src: `sum := func(xs ...int) int {
	t := 0
	for _, x := range xs {
		t += x
	}
	return t
}
xs := []int{}
for i := 0; i < 4; i++ {
	xs = append(xs, i*i)
}
fmt.Println(sum(), sum(1, 2), len(xs), xs, int(2.9), string(rune(65)))`},

	{name: "structs in loops", src: `type P struct{ X int }
ps := []P{{1}, {2}}
for _, p := range ps {
	p.X = 99
}
for i := range ps {
	ps[i].X += 10
}
q := ps[0]
q.X = -1
fmt.Println(ps, q)`, want: "[P{X: 11} P{X: 12}] P{X: -1}\n"},

	// Methods in the form the transform hoists them to (MethodPrefix).
	{name: "methods and pointer receivers", src: `type C struct{ N int }
__m_C_Inc := func(c *C) { c.N++ }
__m_C_Get := func(c C) int { return c.N }
c := C{}
for i := 0; i < 3; i++ {
	c.Inc()
}
fmt.Println(c.Get())`, want: "3\n"},

	{name: "range kinds", src: `m := map[string]int{"b": 2, "a": 1}
for k, v := range m {
	fmt.Println(k, v)
}
for i, r := range "hé" {
	fmt.Println(i, string(r))
}
for i := range 3 {
	fmt.Print(i)
}
fmt.Println()`},

	{name: "if chains with init", src: `classify := func(n int) string {
	if r := n % 3; r == 0 {
		return "three"
	} else if r == 1 {
		return "one"
	} else {
		return fmt.Sprint("r", r)
	}
}
for i := 0; i < 4; i++ {
	fmt.Println(classify(i))
}`},

	{name: "short circuit", src: `calls := 0
t := func() bool { calls++; return true }
f := func() bool { calls++; return false }
fmt.Println(f() && t(), t() || f(), !t(), calls)`, want: "false true false 3\n"},

	{name: "unary", src: `x := 5
y := 2.5
fmt.Println(-x, -y, ^x, !(x > 1), -time.Second)`},

	{name: "a label on a block is refused", src: `L:
{
	fmt.Println("x")
}`, wantErr: "label"},

	{name: "fallthrough out of place", src: `for i := 0; i < 1; i++ {
	fallthrough
}`, wantErr: "fallthrough"},

	{name: "a stray labeled break", src: `f := func() {
	for {
		break nowhere
	}
}
f()`, wantErr: "label nowhere"},

	{name: "empty statements and blocks", src: `for i := 0; i < 2; i++ {
	;
	{}
}
fmt.Println("ok")`, want: "ok\n"},

	{name: "a func literal called in place", src: `x := func(a int) int { return a * 3 }(4)
fmt.Println(x)`, want: "12\n"},

	{name: "a callee held as any", src: `m := map[string]any{"inc": func(a int) int { return a + 1 }}
s := 0
for i := 0; i < 3; i++ {
	g := m["inc"]
	s = g(s)
}
fmt.Println(s)`, want: "3\n"},

	// ---- a call's return slot and value frames (N-064) ----

	// f's slot is taken only after a(x) and b(x) have each set and
	// restored the slot around their own bodies; if either left its own in
	// place, f would write into a slot a caller already holds.
	{name: "a return slot outlives the calls its value makes", src: `a := func(x int) int { return x * 10 }
b := func(x int) int { return x + 1 }
f := func(x int) int { return a(x) + b(x) }
fmt.Println(f(2), f(3), f(2)+f(3))`, want: "23 34 57\n"},

	// The deferred closure runs after f's return has taken f's slot, and
	// it has a result of its own, so it has a slot of its own. g then
	// takes ITS slot after f has returned.
	{name: "a deferred call's return does not replace the function's", src: `f := func() int {
	defer func() int { return 99 }()
	return 1
}
g := func() int { return f() + 10 }
fmt.Println(f(), g())`, want: "1 11\n"},

	// `return inner(x)` passes inner's slice on, so the outer call returns
	// a slice over inner's slot, and its own slot goes unused. Each
	// element appended has to be its own value.
	{name: "a return passes a callee's slot on", src: `inner := func(x int) int { return x * 2 }
outer := func(x int) int { return inner(x) }
xs := []int{}
for i := 0; i < 4; i++ {
	xs = append(xs, outer(i))
}
fmt.Println(xs)`, want: "[0 2 4 6]\n"},

	// Named results never return through the slot. The deferred n++ has to
	// reach what the caller gets.
	{name: "a named result still sees its defers", src: `f := func(a int) (n int) {
	defer func() { n++ }()
	return a * 2
}
fmt.Println(f(5))`, want: "11\n"},

	// A defer's arguments are evaluated before the defer is recorded, and
	// here they recurse 40 calls deep, each pushing a frame, which grows
	// and moves in.frames. The defer must land on f's frame as it is AFTER
	// that growth, not on a stale copy of the slice.
	{name: "a defer's arguments may grow the frame stack", src: `depth := 0
rec := func(n int) int {
	defer func() { depth++ }()
	if n == 0 {
		return 0
	}
	return rec(n-1) + 1
}
f := func() {
	defer fmt.Println("deferred", rec(40))
	fmt.Println("body")
}
f()
fmt.Println(depth)`, want: "body\ndeferred 40\n41\n"},

	// A deferred call defers too. popFrame has cleared the slot it is
	// running from, so the inner defer lands in a frame of its own.
	{name: "a deferred call's own defers run", src: `f := func() {
	defer func() {
		defer fmt.Println("inner")
		fmt.Println("outer")
	}()
	defer fmt.Println("second")
	fmt.Println("body")
}
f()`, want: "body\nsecond\nouter\ninner\n"},
	{name: "return fits the declared results", src: `num := func(s string) int { return strconv.Atoi(s) }
str := func(v any) string { return v.(string) }
fmt.Println(num("4")+1, str("a"))
fmt.Println(num("x"))`, want: "5 a\n", wantErr: `parsing "x"`},
	{name: "return converts to the declared type", src: `half := func() float64 { return 1 }
two := func() (float64, uint8) { return 1, 257 }
fmt.Println(half()/2)
fmt.Println(two())
bad := func() int { return "x" }
bad()`, want: "0.5\n1 1\n", wantErr: "cannot use x (string) as int"},
	{name: "return too many values", src: `pair := func() (int, int) { return 1, 2 }
one := func() int { return (pair()) }
one()`, wantErr: "too many return values: have (int, int), want (int)"},
}

// TestCompiledMatchesWalker is the differential check: same script, both
// evaluators, same output and same error.
func TestCompiledMatchesWalker(t *testing.T) {
	for _, tc := range differentialCorpus {
		t.Run(tc.name, func(t *testing.T) {
			wOut, wErr := runMode(t, tc.src, true)
			cOut, cErr := runMode(t, tc.src, false)
			if wOut != cOut {
				t.Errorf("output differs\nwalker:   %q\ncompiled: %q", wOut, cOut)
			}
			if wErr != cErr {
				t.Errorf("error differs\nwalker:   %q\ncompiled: %q", wErr, cErr)
			}
			if tc.want != "" && cOut != tc.want {
				t.Errorf("output %q, want %q", cOut, tc.want)
			}
			if tc.wantErr != "" && !strings.Contains(cErr, tc.wantErr) {
				t.Errorf("error %q does not contain %q", cErr, tc.wantErr)
			}
			if tc.wantErr == "" && cErr != "" {
				t.Errorf("unexpected error: %s", cErr)
			}
		})
	}
}

// The tests above would pass if nothing were ever compiled. These make
// sure the compiled code is what runs: a function's body is compiled on
// its first call, and a loop the walker reaches is compiled and cached.
func TestCompiledCodeIsWhatRuns(t *testing.T) {
	for _, walk := range []bool{false, true} {
		var out bytes.Buffer
		in := newTestInterp(&out, nil)
		in.walkOnly = walk
		src := "package main\n\nfunc __main() {\n" + `f := func() int { return 1 }
f()
switch {
default:
	for i := 0; i < 2; i++ {
	}
}` + "\n}\n"
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, "t.grsh", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		if err := in.Run(fset, file); err != nil {
			t.Fatal(err)
		}
		v, _ := in.globals.Get("f")
		cl := v.(*Closure)
		compiled := cl.code != nil && cl.code.body != nil
		loops := 0
		if src := cl.source(); src != nil {
			loops = len(src.loops)
		}
		switch {
		case !walk && !compiled:
			t.Error("compiler on: f's body was not compiled")
		case !walk && loops != 1:
			t.Errorf("compiler on: %d loops compiled from the walked switch, want 1", loops)
		case walk && (compiled || loops != 0):
			t.Error("GRSH_INTERP=walk: something was compiled anyway")
		}
	}
}

// TestEvaluatorIsNoted: go test's cache has to know that GRSH_INTERP matters, or
// `GRSH_INTERP=walk go test` answers with the results of the compiled run
// (N-108). It knows the variables that a test binary writes to its test log, so
// this looks at the log of one other test.
func TestEvaluatorIsNoted(t *testing.T) {
	log := filepath.Join(t.TempDir(), "testlog")
	out, err := exec.Command(os.Args[0], "-test.run=^TestLoopAllocationShape$", "-test.testlogfile="+log).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "\ngetenv GRSH_INTERP\n") {
		t.Errorf("GRSH_INTERP is not in the test log:\n%s", b)
	}
}

// ---- slot: the cached lookup must be Env.cell's answer ----
//
// Each case builds a chain by hand, resolves through one slot (so the
// cache is warm), changes the chain, and asks again.

func slotFor(name string) *slot { return newSlot(&ast.Ident{Name: name}) }

// A binding declared NEARER than the cached one is seen: inner scopes are
// never cached.
func TestSlotSeesALaterShadow(t *testing.T) {
	globals := NewEnv(nil)
	globals.Define("x", "global")
	inner := NewEnv(NewEnv(globals))
	s := slotFor("x")
	if b := s.cell(inner); b == nil || b.val != "global" {
		t.Fatalf("first lookup: %v", b)
	}
	inner.parent.Define("x", "middle")
	if b := s.cell(inner); b == nil || b.val != "middle" {
		t.Fatalf("after a nearer declaration: %v, want middle", b)
	}
}

// A miss is cached only while the outermost scope is the same length: a
// later global is found.
func TestSlotSeesALaterGlobal(t *testing.T) {
	globals := NewEnv(nil)
	for i := range 20 { // past envScanMax, so the globals are indexed
		globals.Define(strings.Repeat("g", i+1), i)
	}
	env := NewEnv(globals)
	s := slotFor("late")
	if b := s.cell(env); b != nil {
		t.Fatalf("unbound name resolved to %v", b)
	}
	if b := s.cell(env); b != nil {
		t.Fatalf("cached miss resolved to %v", b)
	}
	globals.Define("late", 1)
	if b := s.cell(env); b == nil || b.val != 1 {
		t.Fatalf("after declaring it: %v, want 1", b)
	}
	// A redeclaration overwrites in place: the cached position still
	// names it, with the new value.
	globals.Define("late", 2)
	if b := s.cell(env); b == nil || b.val != 2 {
		t.Fatalf("after redeclaring it: %v, want 2", b)
	}
}

// One slot asked from two different chains, as a node reached from two
// places would be, answers for each chain.
func TestSlotAcrossChains(t *testing.T) {
	g1, g2 := NewEnv(nil), NewEnv(nil)
	g1.Define("x", 1)
	g2.Define("pad", 0)
	g2.Define("x", 2)
	s := slotFor("x")
	for range 2 {
		if b := s.cell(NewEnv(g1)); b == nil || b.val != 1 {
			t.Fatalf("chain 1: %v", b)
		}
		if b := s.cell(NewEnv(g2)); b == nil || b.val != 2 {
			t.Fatalf("chain 2: %v", b)
		}
		local := NewEnv(g1)
		local.Define("x", 3)
		if b := s.cell(local); b == nil || b.val != 3 {
			t.Fatalf("shadowed chain: %v", b)
		}
	}
}

// A block that declares nothing runs in its parent's scope; one that
// declares opens its own. Observable only through where a declaration
// lands, which is what the scope tests pin; this pins the decision
// itself, for each statement kind declaresHere lists.
func TestDeclaresHere(t *testing.T) {
	cases := map[string]bool{
		"x := 1":                    true,
		"var x int":                 true,
		"type T struct{}":           true,
		"x = 1":                     false,
		"x++":                       false,
		"f()":                       false,
		"if y := 1; y > 0 {}":       false,
		"for i := 0; i < 1; i++ {}": false,
		"for _, v := range xs {}":   false,
		"switch y := 1; y {}":       false,
		"{ z := 1 }":                false,
		"return":                    false,
		"defer f()":                 false,
		"L: for {}":                 false,
		"go f()":                    true, // unknown to the evaluator: keep the scope
	}
	for src, want := range cases {
		f, err := parser.ParseFile(token.NewFileSet(), "", "package p\nfunc _() {\n"+src+"\n}", 0)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		st := f.Decls[0].(*ast.FuncDecl).Body.List[0]
		if got := declaresHere(st); got != want {
			t.Errorf("declaresHere(%s) = %v, want %v", src, got, want)
		}
	}
}
