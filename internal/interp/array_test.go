package interp

import (
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"time"
	"unsafe"
	"weak"
)

// ---- fixed-size arrays (N-005) ----
//
// Array semantics Go defines -- value copies, element writes at any depth,
// == and map keys, range over a copy -- are checked against `go run`
// output in internal/runner/pointers_test.go. These cover the storage
// questions behind them: where a struct inside an array comes from and
// whether two arrays can end up sharing one, the refusals, the owned boxes
// a slice of an array is taken from, and the divergences left pinned.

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

// N-049 (1): Go's a[:] ALIASES the array, so grsh gives a sliced array an
// owned box (array.go). Go defines what a script sees and the runner's
// parity cases check it; these check the rules that keep the box's
// memory from showing through anywhere else, one per way it could. Each
// line would print the slice's later write -- 9, z, 9 -- if its rule were
// missing, because reflect reads an element out of a box by pointing
// into it.
func TestAnOwnedArrayLeaksNoWindow(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"an element read is a copy", `a := [3]int{1, 2, 3}
s := a[:]
x := a[0]
s[0] = 9
fmt.Println(x, a[0])`, "1 9\n"},
		{"a string element read is a copy", `a := [2]string{"a", "b"}
s := a[:]
x := a[0]
s[0] = "z"
fmt.Println(x, a[0])`, "a z\n"},
		{"a read through a pointer is a copy", `a := [3]int{1, 2, 3}
p := &a[0]
s := a[:]
x := *p
s[0] = 9
fmt.Println(x, *p)`, "1 9\n"},
		{"a store is a copy", `a := [3]int{1, 2, 3}
s := a[:]
b := a
s[0] = 9
fmt.Println(b[0], a[0])`, "1 9\n"},
		{"an argument is a copy", `keep := func(a [3]int) func() int { return func() int { return a[0] } }
a := [3]int{1, 2, 3}
s := a[:]
get := keep(a)
s[0] = 9
fmt.Println(get(), a[0])`, "1 9\n"},
		{"a range is over a copy", `a := [3]int{1, 2, 3}
s := a[:]
for i, v := range a {
	s[2] = 9
	fmt.Print(i, v, " ")
}
fmt.Println(a[2])`, "0 1 1 2 2 3 9\n"},
		{"a map[any] key is a copy", `a := [2]int{1, 2}
s := a[:]
m := map[any]int{a: 1}
s[0] = 9
fmt.Println(m[[2]int{1, 2}], m)`, "1 map[[1 2]:1]\n"},
		{"a struct key's array field is a copy", `type K struct{ A [2]int }
k := K{}
s := k.A[:]
m := map[K]int{k: 1}
s[0] = 9
fmt.Println(m[K{}], len(m))`, "1 1\n"},
		{"a nested array read is a copy", `var g [2][2]int
s := g[1][:]
row := g[1]
s[0] = 9
fmt.Println(row[0], g[1][0])`, "0 9\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.src, c.want) })
	}
}

// What still slices a copy, and why. An array in no location -- a call's
// result, which Go refuses to slice -- has nothing to alias; an array of
// one pointer-shaped element is held in its interface's own data word,
// so there is no memory behind it to own; and an impure operand is not
// re-read to find its location, so `get().Arr[:]` copies even where get
// returns a pointer and Go would alias. Pinned so that closing any of them
// is a visible change.
func TestSlicesThatStillCopy(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"a call's result", `f := func() [2]int { return [2]int{1, 2} }
s := f()[:]
s[0] = 9
fmt.Println(s, f())`, "[9 2] [1 2]\n"},
		{"one pointer-shaped element", `x, y := 1, 2
a := [1]*int{&x}
s := a[:]
s[0] = &y
fmt.Println(*a[0])`, "1\n"},
		{"an impure operand", `type P struct{ Arr [2]int }
p := &P{}
get := func() *P { return p }
s := get().Arr[:]
s[0] = 9
fmt.Println(p.Arr)`, "[0 0]\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.src, c.want) })
	}
}

// directIface is the runtime's own answer, asked of a zero value; these
// are the shapes it must get right. A zero-size array is never owned (all
// zero-size memory shares one address) whatever directIface says.
func TestDirectIfaceArrays(t *testing.T) {
	cases := []struct {
		t    reflect.Type
		want bool
	}{
		{reflect.TypeFor[[1]*int](), true},
		{reflect.TypeFor[[1]map[string]int](), true},
		{reflect.TypeFor[[1]*Pointer](), true},
		{reflect.TypeFor[[1]int](), false},
		{reflect.TypeFor[[2]*int](), false},
		{reflect.TypeFor[[1]string](), false},
		{reflect.TypeFor[[3]int](), false},
	}
	for _, c := range cases {
		if got := directIface(c.t); got != c.want {
			t.Errorf("directIface(%s) = %v, want %v", c.t, got, c.want)
		}
	}
	if _, _, ok := ownArray([0]int{}); ok {
		t.Error("a zero-size array must not be owned")
	}
}

// The registry keeps nothing alive: once the arrays a script sliced are
// gone, their entries are dropped -- and with them the count every check
// is gated on, so a script that sliced an array once does not pay for the
// lookups forever.
func TestOwnedArrayRegistryHoldsNothingAlive(t *testing.T) {
	// keep holds the slices, and through them the owned memory, until
	// the entries have been found.
	in, _, err := evalKeep(t, `var keep [][]int
for i := 0; i < 100; i++ {
	var a [4]int
	s := a[:]
	s[0] = i
	keep = append(keep, s)
}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Only this run's entries are followed -- found by the addresses the
	// kept slices point at -- because an earlier test's entries may be
	// dropped by their own cleanups at any moment.
	keep, _ := in.globals.Get("keep")
	var addrs []uintptr
	for _, s := range keep.([][]int) {
		addrs = append(addrs, uintptr(unsafe.Pointer(unsafe.SliceData(s))))
	}
	live := func() (n int, consistent bool) {
		ownedArrays.mu.Lock()
		defer ownedArrays.mu.Unlock()
		for _, a := range addrs {
			if _, ok := ownedArrays.m[a]; ok {
				n++
			}
		}
		return n, int64(len(ownedArrays.m)) == ownedArrays.n.Load()
	}
	if n, _ := live(); n != 100 {
		t.Fatalf("the run should have owned 100 boxes, owns %d", n)
	}
	runtime.KeepAlive(in)
	in, keep = nil, nil
	deadline := time.Now().Add(5 * time.Second)
	for n, _ := live(); n > 0 && time.Now().Before(deadline); n, _ = live() {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	n, consistent := live()
	if n > 0 {
		t.Errorf("%d owned boxes outlived their arrays", n)
	}
	// The count every check is gated on must agree with the table, or a
	// script that sliced an array once would pay for the lookups forever.
	if !consistent {
		t.Error("the owned count and the table disagree")
	}
}

// A cleanup that arrives after its address was recorded again -- the old
// memory died and new owned memory landed at the same address -- must
// leave the new entry alone, or the new box would stop being owned and
// its slice would silently detach.
func TestAnOwnedCleanupSparesItsReplacement(t *testing.T) {
	box, _, ok := ownArray([3]int{1, 2, 3})
	if !ok {
		t.Fatal("a [3]int should be ownable")
	}
	_, data := unboxKeyArr(box)
	stale := weak.Make(new(byte))
	dropOwnedArray(ownedEntry{uintptr(data), stale})
	if _, ok := ownedMem(box); !ok {
		t.Error("a stale cleanup dropped the entry that replaced it")
	}
	runtime.KeepAlive(box)
}

// The registry trusts an entry only while its weak pointer still answers
// with the box's own address. An entry whose memory died -- here forged
// by pointing it at other memory -- must read as NOT owned, or a box that
// merely landed at a recycled address would be written in place.
func TestAStaleOwnedEntryIsNotBelieved(t *testing.T) {
	box := any([3]int{1, 2, 3})
	_, data := unboxKeyArr(box)
	other := new([3]int)
	ownedArrays.mu.Lock()
	ownedArrays.m[uintptr(data)] = weak.Make((*byte)(unsafe.Pointer(other)))
	ownedArrays.n.Add(1)
	ownedArrays.mu.Unlock()
	defer func() {
		ownedArrays.mu.Lock()
		delete(ownedArrays.m, uintptr(data))
		ownedArrays.n.Add(-1)
		ownedArrays.mu.Unlock()
	}()
	if _, ok := ownedMem(box); ok {
		t.Error("an entry recorded for other memory was believed")
	}
	runtime.KeepAlive(other)
}

// An element write into an owned box lands in its memory: no copy of the
// array, where an unowned array's write copies it whole to rebind. The
// two loops differ only in whether a slice was taken first; were the
// in-place path missing, the owned one would still be RIGHT -- the
// copy would be written back in place -- and only slower, which is what
// this pins.
func TestAnOwnedArrayIsWrittenInPlace(t *testing.T) {
	per := func(src string) float64 {
		t.Helper()
		in, fset, f := prepScript(t, src)
		if err := in.Run(fset, f); err != nil {
			t.Fatal(err)
		}
		return testing.AllocsPerRun(5, func() {
			if err := in.Run(fset, f); err != nil {
				t.Fatal(err)
			}
		})
	}
	const loop = `var a [64]int
%s
for i := 0; i < 1000; i++ {
	a[i%%64] = 300
}`
	owned := per(fmt.Sprintf(loop, "s := a[:]\n_ = s"))
	unowned := per(fmt.Sprintf(loop, ""))
	t.Logf("allocs per run: owned %.0f, unowned %.0f", owned, unowned)
	if owned > unowned-900 {
		t.Errorf("1000 writes into an owned array allocated %.0f times, an unowned one %.0f; the owned writes should not copy", owned, unowned)
	}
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
