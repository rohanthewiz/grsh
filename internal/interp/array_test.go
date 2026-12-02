package interp

import "testing"

// ---- fixed-size arrays (N-005) ----
//
// Array semantics Go defines -- value copies, element writes at any depth,
// == and map keys, range over a copy -- are checked against `go run`
// output in internal/runner/pointers_test.go. These cover the storage
// questions behind them: where a struct inside an array comes from and
// whether two arrays can end up sharing one, the refusals, and the one
// pinned divergence.

// Go's zero [2]P is two zero P's. reflect's zero for the storage would be
// two nil pointers, which fail on the first field access; every way an
// array of structs is born has to fill them.
func TestAnArrayOfStructsZeroesToStructs(t *testing.T) {
	cases := []struct{ name, src string }{
		{"var", `var a [2]P
a[1].X = 3
fmt.Println(a[0].X, a[1].X)`},
		{"literal with elements missing", `a := [2]P{}
a[1].X = 3
fmt.Println(a[0].X, a[1].X)`},
		{"nested arrays", `var a [2][1]P
a[1][0].X = 3
fmt.Println(a[0][0].X, a[1][0].X)`},
		{"make of a slice of them", `xs := make([][2]P, 1)
xs[0][1].X = 3
fmt.Println(xs[0][0].X, xs[0][1].X)`},
		{"a map miss", `m := map[string][2]P{}
a := m["none"]
a[1].X = 3
fmt.Println(a[0].X, a[1].X)`},
		{"a struct field", `type W struct{ Ps [2]P }
var w W
w.Ps[1].X = 3
fmt.Println(w.Ps[0].X, w.Ps[1].X)`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wantOut(t, "type P struct{ X int }\n"+c.src, "0 3\n")
		})
	}
}

// Every array of structs is its own: the structs are held by pointer, so
// any path that shared an array's box would share them. The struct-field
// case is newZero's -- the type's zero is one value every instance starts
// from, so it must be copied per instance, as a nested struct already is.
func TestArraysOfStructsDoNotShareTheirStructs(t *testing.T) {
	cases := []struct{ name, src, want string }{
		// Through make, because make's fill is the one zero that reaches a
		// slot with no store in between: `var a, b W` would be isolated
		// by the store's copy even if newZero shared the array.
		{"two zero instances of a struct with an array field", `type W struct{ Ps [2]P }
ws := make([]W, 2)
ws[0].Ps[0].X = 1
fmt.Println(ws[0].Ps[0].X, ws[1].Ps[0].X)`, "1 0\n"},
		{"assignment", `a := [1]P{{1}}
b := a
b[0].X = 2
fmt.Println(a[0].X, b[0].X)`, "1 2\n"},
		{"an argument", `a := [1]P{{1}}
f := func(b [1]P) { b[0].X = 2 }
f(a)
fmt.Println(a[0].X)`, "1\n"},
		{"a range variable", `a := [2]P{{1}, {2}}
for _, p := range a {
	p.X = 9
}
fmt.Println(a[0].X, a[1].X)`, "1 2\n"},
		{"into a slice literal", `a := [1]P{{1}}
xs := [][1]P{a}
xs[0][0].X = 2
fmt.Println(a[0].X, xs[0][0].X)`, "1 2\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wantOut(t, "type P struct{ X int }\n"+c.src, c.want)
		})
	}
}

// An array of plain values needs no copy at all: it is an immutable box,
// and a write builds a new one for the name written to.
func TestAnArrayWriteRebindsOnlyItsOwnName(t *testing.T) {
	wantOut(t, `a := [3]int{1, 2, 3}
b := a
b[0] = 9
c := [2][2]int{}
d := c
d[1][1] = 7
fmt.Println(a, b, c, d)`, "[1 2 3] [9 2 3] [[0 0] [0 0]] [[0 0] [0 7]]\n")
}

// The write-back evaluates each sub-expression once, even though it comes
// back through grid[next()] to store the new row.
func TestAnArrayWriteBackEvaluatesOnce(t *testing.T) {
	wantOut(t, `var grid [3][2]int
calls := 0
next := func() int { calls++; return calls }
grid[next()][1] = 5
fmt.Println(grid, calls)`, "[[0 0] [0 5] [0 0]] 1\n")
}

func TestArrayPrintingAndNames(t *testing.T) {
	wantOut(t, `type P struct{ X int }
a := [2]P{{1}, {2}}
fmt.Printf("%v %T %T\n", a, a, [3]int{})`, "[P{X: 1} P{X: 2}] [2]P [3]int\n")
	if got, want := inspect(t, `type P struct{ X int }
a := [2]P{{1}, {2}}`, "a"), "a: [2]P (len 2) [\n    0: P{X: 1}\n    1: P{X: 2}\n]"; got != want {
		t.Errorf("inspector: got %q, want %q", got, want)
	}
}

func TestArrayLiteralForms(t *testing.T) {
	wantOut(t, `a := [...]string{"x", "y"}
b := [4]int{1, 3: 9}
c := [...]int{2: 1, 7}
fmt.Println(len(a), b, len(c), c)`, "2 [1 0 0 9] 4 [0 0 1 7]\n")
}

func TestArrayErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"index out of range on write", `var a [3]int
a[3] = 1`, "index out of range [3] with length 3"},
		{"index out of range on read", `var a [3]int
fmt.Println(a[5])`, "index out of range [5] with length 3"},
		{"negative length", `n := -1
var a [n]int`, "invalid array length -1 (negative)"},
		{"non-integer length", `var a ["x"]int`, "array length must be an integer"},
		{"too large", `var a [1 << 40]int`, "is too large"},
		{"[...] outside a literal", `var a [...]int`, "invalid use of [...] array"},
		{"too many elements", `a := [2]int{1, 2, 3}`, "index 2 out of bounds [0:2]"},
		{"duplicate index", `a := [3]int{1: 1, 1: 2}`, "duplicate index 1 in array literal"},
		{"make of an array", `make([3]int)`, "cannot make [3]int"},
		// A struct is held by pointer in an array, which a map would hash
		// by identity, so every fresh key would miss. Refused rather than
		// silently wrong -- as a whole key, and as part of a struct key.
		{"array of structs as a map key", `type P struct{ X int }
m := map[[2]P]int{}`, "an array of structs cannot be a map key yet"},
		{"array of structs inside a struct key", `type P struct{ X int }
type K struct{ Ps [1]P }
m := map[K]int{}
m[K{}] = 1`, "an array of structs cannot be part of a map key yet"},
		// Comparing two arrays of an incomparable struct is the struct's
		// own refusal, one container out.
		{"array of incomparable structs", `type Q struct{ S []int }
fmt.Println([1]Q{} == [1]Q{})`, "Q cannot be compared with =="},
		{"incomparable via an array field as a key", `type Q struct{ S []int }
type W struct{ Qs [1]Q }
m := map[W]int{}`, "invalid map key type W: field Qs[].S has type []int"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantErr(t, c.src, c.want) })
	}
}

// Go's a[:] ALIASES the array: a write through the slice reaches it. An
// array in an interface has no memory a slice could alias, so grsh slices
// a copy -- reading is right, which is the overwhelmingly common use
// (sum[:] of a hash), but a write does not come back. A known divergence,
// pinned so that closing it is a visible change.
func TestSlicingAnArrayCopiesIt(t *testing.T) {
	wantOut(t, `a := [3]int{1, 2, 3}
s := a[:]
s[0] = 9
fmt.Println(a[0], s[0], len(s))`, "1 9 3\n")
}

// A registry function can hand back an array: slicing one used to panic
// inside reflect (an array in an interface is not addressable), which
// surfaced as an internal error.
func TestSlicingANativeArrayFromGo(t *testing.T) {
	out, err := eval(t, `a := sum("ab")
fmt.Println(a[:], len(a[1:]))`, map[string]any{
		"sum": func(s string) [2]byte { return [2]byte{s[0], s[1]} },
	})
	if err != nil {
		t.Fatal(err)
	}
	if out != "[97 98] 1\n" {
		t.Errorf("got %q", out)
	}
}
