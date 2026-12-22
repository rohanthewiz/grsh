package interp

import (
	"bytes"
	"go/parser"
	"go/token"
	"testing"
)

// ---- what one script function call allocates (N-064) ----
//
// A call used to make four allocations: its frame, its parameter scope,
// that scope's bindings array, and the []Value its return carried back.
// Now a frame is a value in a reused slice (frame), and the scope, its
// bindings and a return slot are one block (newCallScope). So a call of a
// function with at most four parameters and two results is one allocation.
//
// TestLoopAllocationShape sees this only as one loop shape's total.
// These tests price the call alone, for each layout newCallScope spells
// out and for each fallback, so a change to one size shows up as that
// size.

// callFixture runs src (which defines the closure name) and returns the
// interpreter and the closure, ready to be called directly.
func callFixture(t *testing.T, src, name string, walk bool) (*Interp, *Closure) {
	t.Helper()
	var out bytes.Buffer
	in := newTestInterp(&out, nil)
	in.walkOnly = walk
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "t.grsh", "package main\n\nfunc __main() {\n"+src+"\n}\n", parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("harness: %v", err)
	}
	if err := in.Run(fset, f); err != nil {
		t.Fatalf("run: %v", err)
	}
	v, ok := in.globals.Get(name)
	if !ok {
		t.Fatalf("%s is not defined", name)
	}
	cl, ok := v.(*Closure)
	if !ok {
		t.Fatalf("%s is a %T, not a closure", name, v)
	}
	return in, cl
}

// TestCallAllocations pins the allocations of one call, by shape.
//
// The arguments and results are ints below 256, which Go boxes from a
// static table, so no count here includes boxing: what is left is the
// call's own storage.
func TestCallAllocations(t *testing.T) {
	cases := []struct {
		name string
		src  string
		args []Value
		// compiled is the count with the compiler on, walked with
		// GRSH_INTERP=walk.
		compiled, walked float64
	}{
		// One block: the Env and its return slot (no bindings).
		{"no params, one result", `f := func() int { return 7 }`, nil, 1, 2},
		// One block: Env, [1]binding, return slot. Walked, the walker's
		// body block opens its own scope as well.
		{"one param, one result", `f := func(a int) int { return a + 1 }`, []Value{1}, 1, 2},
		{"two params, one result", `f := func(a, b int) int { return a + b }`, []Value{1, 2}, 1, 2},
		{"three params, one result", `f := func(a, b, c int) int { return a + b + c }`, []Value{1, 2, 3}, 1, 2},
		{"four params, one result", `f := func(a, b, c, d int) int { return a + b + c + d }`, []Value{1, 2, 3, 4}, 1, 2},
		// Past four: the Env, its bindings, and the return's own slice.
		{"five params, one result", `f := func(a, b, c, d, e int) int { return a + b + c + d + e }`, []Value{1, 2, 3, 4, 5}, 3, 4},
		// No result: the layouts without a slot.
		{"no params, no result", `f := func() {}`, nil, 1, 2},
		{"two params, no result", `f := func(a, b int) { _ = a + b }`, []Value{1, 2}, 1, 2},
		// Two results, `(T, error)` among them, have a slot of two (N-066).
		{"two results", `f := func(a int) (int, int) { return a, a }`, []Value{1}, 1, 2},
		{"four params, two results", `f := func(a, b, c, d int) (int, error) { return a, nil }`, []Value{1, 2, 3, 4}, 1, 2},
		// Named: the results are bindings too, and the slot carries them
		// out. The other allocation is the call's namedResults.
		{"one param, two named results", `f := func(a int) (n int, err error) { n = a; return }`, []Value{1}, 2, 3},
		{"two named results, returned", `f := func() (n int, err error) { return 1, nil }`, nil, 2, 3},
		// Past the shapes: the return builds its own slice.
		{"three results", `f := func(a int) (int, int, int) { return a, a, a }`, []Value{1}, 2, 3},
	}
	for _, tc := range cases {
		for _, walk := range []bool{false, true} {
			mode, want := "compiled", tc.compiled
			if walk {
				mode, want = "walked", tc.walked
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				in, cl := callFixture(t, tc.src, "f", walk)
				call := func() {
					if _, err := in.callClosure(nil, cl, tc.args); err != nil {
						t.Fatalf("call: %v", err)
					}
				}
				call() // compiles the body, grows frames and callChain
				if got := testing.AllocsPerRun(100, call); got != want {
					t.Errorf("a call allocates %.0f times, want %.0f", got, want)
				}
			})
		}
	}
}

// A returned slice is the caller's. The return slot is part of ONE call's
// scope block, so a later call of the same function, with its own block,
// cannot write over a slice an earlier call returned. A slot shared
// between calls (on the Interp, or in the reused frame) would pass every
// script test that reads a result at once, and fail here.
func TestReturnSlotIsPerCall(t *testing.T) {
	in, cl := callFixture(t, `inc := func(a int) int { return a + 1 }`, "inc", false)
	first, err := in.callClosure(nil, cl, []Value{1})
	if err != nil {
		t.Fatal(err)
	}
	second, err := in.callClosure(nil, cl, []Value{10})
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || first[0] != 2 {
		t.Errorf("first call's result is %v after a second call, want [2]", first)
	}
	if len(second) != 1 || second[0] != 11 {
		t.Errorf("second call's result is %v, want [11]", second)
	}
	if &first[0] == &second[0] {
		t.Error("two calls returned over the same slot")
	}
	// The slot was taken by the return and the caller's (none, here) put
	// back: nothing is left for a later return to find.
	if in.retBuf != nil {
		t.Error("a return slot is still set after the call returned")
	}
}

// The same for a slot of two, through every way a pair is returned: both
// values written by the return, a pair passed on by `return g()`, and named
// results, which use the slot twice. pair's second value calls pair again
// after the first is already in the slot.
func TestReturnSlotOfTwoIsPerCall(t *testing.T) {
	for _, src := range []string{
		`f := func(a int) (int, int) { return a, a * 2 }`,
		`g := func(a int) (int, int) { return a, a * 2 }
f := func(a int) (int, int) { return g(a) }`,
		`f := func(a int) (x, y int) { return a, a * 2 }`,
		`f := func(a int) (x, y int) { defer func() { y = x * 2 }(); return a, 0 }`,
		`f := func(a int) (int, int) {
	pair := func(b int) (int, int) { return b, b }
	twice := func(b int) int { p, q := pair(b); return p + q }
	return a, twice(a)
}`,
	} {
		for _, walk := range []bool{false, true} {
			in, cl := callFixture(t, src, "f", walk)
			first, err := in.callClosure(nil, cl, []Value{1})
			if err != nil {
				t.Fatal(err)
			}
			second, err := in.callClosure(nil, cl, []Value{10})
			if err != nil {
				t.Fatal(err)
			}
			if len(first) != 2 || first[0] != 1 || first[1] != 2 {
				t.Errorf("walk=%v: first call's results are %v after a second call, want [1 2]\n%s", walk, first, src)
			}
			if len(second) != 2 || second[0] != 10 || second[1] != 20 {
				t.Errorf("walk=%v: second call's results are %v, want [10 20]\n%s", walk, second, src)
			}
			if in.retBuf != nil {
				t.Errorf("walk=%v: a return slot is still set after the call returned\n%s", walk, src)
			}
		}
	}
}

// Frames are values in a slice that calls reuse, and a popped frame's
// slot is cleared, not just left behind the top. Leaving it would not run
// anything twice, because a push writes a fresh frame over the slot. But
// it would keep the deferred function and its arguments reachable until
// some later call at that depth reused the slot, which may be never.
//
// The defer here is a Go function on purpose. A deferred SCRIPT call
// pushes its own frame into the very slot being popped, which empties it
// whether or not popFrame cleared it.
func TestFrameSlotIsClearedForReuse(t *testing.T) {
	in, cl := callFixture(t, `big := make([]int, 1000)
f := func() { defer fmt.Print(len(big) - 1000) }`, "f", false)
	if _, err := in.callClosure(nil, cl, nil); err != nil {
		t.Fatal(err)
	}
	if len(in.frames) != 0 {
		t.Fatalf("%d frames still pushed", len(in.frames))
	}
	for i, f := range in.frames[:cap(in.frames)] {
		if f.defers != nil {
			t.Errorf("frame slot %d past the top still holds %d deferred call(s)", i, len(f.defers))
		}
	}
}

// A script defer runs once, at the exit of the call that deferred it, and
// not again when a later call reuses its frame's slot.
func TestDeferRunsOnceAcrossFrameReuse(t *testing.T) {
	in, cl := callFixture(t, `n := 0
f := func() { defer func() { n++ }() }
g := func() {}`, "f", false)
	gv, _ := in.globals.Get("g")
	for _, c := range []*Closure{cl, gv.(*Closure), gv.(*Closure), cl, gv.(*Closure)} {
		if _, err := in.callClosure(nil, c, nil); err != nil {
			t.Fatal(err)
		}
	}
	if n, _ := in.globals.Get("n"); n != 2 {
		t.Errorf("n = %v after two deferring calls among plain ones, want 2", n)
	}
}
