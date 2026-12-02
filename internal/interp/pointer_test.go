package interp

import (
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"weak"
)

// ---- pointers (N-005) ----
//
// What Go itself decides -- aliasing, rebinding, receivers, linked
// structures -- is checked against `go run` output in
// internal/runner/pointers_test.go. These cover what Go cannot arbitrate:
// how grsh prints and names a pointer, the messages it fails with, and the
// type checks a declared *T applies, which Go makes at compile time and
// grsh at the store.

func TestPointerPrinting(t *testing.T) {
	cases := []struct{ name, src, want string }{
		// Go's %v: & and the value for a pointer to a struct, array,
		// slice or map; grsh's own struct spelling inside.
		{"pointer to struct", `type P struct{ X int }
fmt.Println(&P{1})`, "&P{X: 1}\n"},
		{"pointer to array", `a := [2]int{1, 2}
fmt.Println(&a)`, "&[1 2]\n"},
		{"nil pointer", `type P struct{ X int }
var p *P
fmt.Println(p)`, "<nil>\n"},
		// fmt asks each element for its String, so a []*P prints each
		// target, one level deep. (Go would print addresses here.)
		{"slice of pointers", `type P struct{ X int }
fmt.Println([]*P{{1}, {2}})`, "[&P{X: 1} &P{X: 2}]\n"},
		{"map of pointers", `type P struct{ X int }
fmt.Println(map[string]*P{"a": {3}})`, "map[a:&P{X: 3}]\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.src, c.want) })
	}
}

// A pointer INSIDE a printed value is an address, which is what keeps a
// linked structure -- or a cycle -- from printing forever. Go's rule.
func TestANestedPointerPrintsAsAnAddress(t *testing.T) {
	got := mustEval(t, `type Node struct {
	V    int
	Next *Node
}
n := &Node{V: 1}
n.Next = n
fmt.Println(n)
x := 5
fmt.Println(&x)`)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "&Node{V: 1, Next: 0x") || !strings.HasSuffix(lines[0], "}") {
		t.Fatalf("a self-referencing node should print one level with an address, got %q", got)
	}
	// A pointer to a scalar has nothing to expand: Go prints its address.
	if !strings.HasPrefix(lines[1], "0x") {
		t.Errorf("&x should print as an address, got %q", lines[1])
	}
}

func TestPointerTypeNames(t *testing.T) {
	wantOut(t, `type P struct{ X int }
x := 1
px := &x
fmt.Printf("%T %T %T %T\n", &P{}, px, &px, []*P{{1}})`, "*P *int **int []*P\n")
}

func TestPointerTypeAssertionAndSwitch(t *testing.T) {
	wantOut(t, `type P struct{ X int }
type Q struct{ X int }
var i any = &P{1}
_, isP := i.(*P)
_, isQ := i.(*Q)
_, isVal := i.(P)
fmt.Println(isP, isQ, isVal)
switch v := i.(type) {
case *Q:
	fmt.Println("Q")
case *P:
	fmt.Println("P", v.X)
}`, "true false false\nP 1\n")
}

// A declared *P holds a *P. Go refuses the rest at compile time; grsh
// refuses them at the store, at every kind of store.
func TestADeclaredPointerTypeIsHeld(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"var with a value", `type P struct{ X int }
type Q struct{ X int }
var p *P = &Q{1}`, "cannot use *Q value as *P"},
		{"assignment", `type P struct{ X int }
type Q struct{ X int }
var p *P
p = &Q{1}`, "cannot use *Q value as *P"},
		{"parameter", `type P struct{ X int }
type Q struct{ X int }
f := func(p *P) {}
f(&Q{1})`, "cannot use *Q value as *P"},
		{"a struct where a pointer is wanted", `type P struct{ X int }
f := func(p *P) {}
f(P{1})`, "cannot use P{X: 1} (P) as *P"},
		{"p := &x types p", `x := 1
p := &x
p = 5`, "cannot use 5 (int) as *int"},
		{"a pointer to another scalar", `x, s := 1, "s"
p := &x
p = &s`, "cannot use *string value as *int"},
		{"a struct field", `type P struct{ X int }
type Q struct{ X int }
type H struct{ Ptr *P }
var h H
h.Ptr = &Q{}`, "cannot use *Q value as *P"},
		{"through new", `type P struct{ X int }
type Q struct{ X int }
p := new(P)
*p = Q{1}`, "cannot use Q{X: 1} (Q) as P"},
		{"through a cell", `type P struct{ X int }
type Q struct{ X int }
p := &P{1}
*p = Q{1}`, "cannot use Q{X: 1} (Q) as P"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantErr(t, c.src, c.want) })
	}
}

func TestPointerErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"field of a nil pointer", `type P struct{ X int }
var p *P
fmt.Println(p.X)`, "invalid memory address or nil pointer dereference"},
		{"write through a nil pointer", `var p *int
*p = 1`, "nil pointer dereference"},
		{"value method on a nil pointer", `type P struct{ X int }
var p *P
_ = p == nil
fmt.Println(*p)`, "nil pointer dereference"},
		{"deref of a non-pointer", `x := 1
fmt.Println(*x)`, "invalid indirect of *x (int is not a pointer)"},
		{"address of a map element", `m := map[string]int{"a": 1}
p := &m["a"]`, "cannot take the address of a map element"},
		{"address of a call", `p := &len("x")`, "cannot take the address of len(...)"},
		{"assign to a call's array", `f := func() [2]int { return [2]int{} }
f()[0] = 1`, "cannot assign to f(...)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantErr(t, c.src, c.want) })
	}
}

// A nil dereference is a runtime error like any other, so recover sees
// it and reads Go's own message.
func TestANilDereferenceIsRecoverable(t *testing.T) {
	wantOut(t, `type P struct{ X int }
f := func() {
	defer func() { fmt.Println("recovered:", recover()) }()
	var p *P
	_ = p.X
}
f()`, "recovered: runtime error: invalid memory address or nil pointer dereference\n")
}

func TestPointerEqualityIsByLocation(t *testing.T) {
	wantOut(t, `type P struct{ X, Y int }
s := P{1, 2}
a, b := &P{}, &P{}
fmt.Println(&s == &s, &s.X == &s.X, &s.X == &s.Y, a == b, a == a)
p := &s
fmt.Println(&*p == p)`, "true true false false true\ntrue\n")
}

// &x is interned on the scope, so it is the same pointer every time --
// which is what makes it usable as a map key at all.
func TestAPointerToAVariableIsCanonical(t *testing.T) {
	in, _, err := evalKeep(t, `x := 1
a := &x
b := &x`, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := in.globals.Get("a")
	b, _ := in.globals.Get("b")
	if a.(*Pointer) != b.(*Pointer) {
		t.Error("two &x should be one *Pointer")
	}
}

// N-049 (4): an element or field pointer is built fresh per `&`, and is
// made canonical only as a map key. Asked directly, because a map that
// merely ends up with the right length could also be one that compared
// some other way: two pointers to one location must turn into the SAME
// *Pointer, and pointers to different locations -- including a struct
// element and its own first field, which share an address in Go and here
// share a root -- must not.
func TestKeyPointersAreCanonicalPerLocation(t *testing.T) {
	in, _, err := evalKeep(t, `type In struct{ W int }
type P struct{ X, Y int; In In; Arr [2]int }
xs := make([]P, 2)
s := P{}
c := &P{}
e1, e2, e0 := &xs[1], &xs[1], &xs[0]
f1, f2, fy := &s.X, &s.X, &s.Y
a1, a2, a0 := &s.Arr[1], &s.Arr[1], &s.Arr[0]
n1, n2 := &xs[1].In.W, &xs[1].In.W
c1, c2 := &c.X, &c.X
x0 := &xs[0].X
q := &xs[1]
via := &q.In.W`, nil)
	if err != nil {
		t.Fatal(err)
	}
	key := func(name string) *Pointer {
		t.Helper()
		v, ok := in.globals.Get(name)
		if !ok {
			t.Fatalf("no %s", name)
		}
		return v.(*Pointer).asKey()
	}
	same := [][2]string{{"e1", "e2"}, {"f1", "f2"}, {"a1", "a2"}, {"n1", "n2"}, {"c1", "c2"}, {"n1", "via"}}
	for _, p := range same {
		if key(p[0]) != key(p[1]) {
			t.Errorf("%s and %s name one location but are two keys", p[0], p[1])
		}
	}
	differ := [][2]string{{"e1", "e0"}, {"f1", "fy"}, {"a1", "a0"}, {"e0", "x0"}, {"f1", "c1"}}
	for _, p := range differ {
		if key(p[0]) == key(p[1]) {
			t.Errorf("%s and %s name different locations but are one key", p[0], p[1])
		}
	}
	// &x and a cell are already canonical: asKey is the identity on them.
	if p, _ := in.globals.Get("c"); p.(*Pointer).asKey() != p.(*Pointer) {
		t.Error("a cell pointer should key as itself")
	}
}

// The canonical-pointer table keeps nothing alive: once the map holding a
// key is gone, the entry's cleanup removes it. Without that, every
// `seen[&xs[i]]` a long session ever wrote would stay in the table, and
// with it -- had the root been held by reference -- the slice itself.
func TestKeyPointerTableHoldsNothingAlive(t *testing.T) {
	in, _, err := evalKeep(t, `type N struct{ V int }
ns := make([]N, 200)
seen := map[*N]bool{}
for i := range ns {
	seen[&ns[i]] = true
}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Only this run's entries are counted -- those rooted at an element
	// of ns's type -- because an earlier test's entries may be dropped by
	// their own cleanups at any moment, which would move a global count.
	ns, _ := in.globals.Get("ns")
	elemT := reflect.TypeOf(ns).Elem()
	count := func() int {
		keyPointers.mu.Lock()
		defer keyPointers.mu.Unlock()
		n := 0
		for k := range keyPointers.m {
			if k.kind == plElem && k.typ == elemT {
				n++
			}
		}
		return n
	}
	// Counted while the interpreter -- and so the map -- is still alive,
	// so a collection landing here cannot have dropped any yet.
	if got := count(); got != 200 {
		t.Fatalf("the run should have recorded 200 keys, recorded %d", got)
	}
	runtime.KeepAlive(in)
	in, ns = nil, nil
	// Cleanups run on their own goroutine after a collection finds the
	// pointer dead, so give them a bounded while to land.
	deadline := time.Now().Add(5 * time.Second)
	for count() > 0 && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if n := count(); n > 0 {
		t.Errorf("%d key pointers outlived their map", n)
	}
}

// A cleanup that arrives after its entry was REPLACED -- the old pointer
// died, weak.Value read nil, a new pointer took the slot -- must leave the
// new entry in place.
func TestAKeyPointerCleanupSparesItsReplacement(t *testing.T) {
	k := locKey{kind: plElem, root: 1, path: "test"}
	old, cur := &Pointer{}, &Pointer{}
	keyPointers.mu.Lock()
	keyPointers.m[k] = weak.Make(cur)
	keyPointers.mu.Unlock()
	dropKeyPointer(keyEntry{k, weak.Make(old)})
	keyPointers.mu.Lock()
	w, ok := keyPointers.m[k]
	delete(keyPointers.m, k)
	keyPointers.mu.Unlock()
	if !ok || w.Value() != cur {
		t.Error("a stale cleanup deleted the entry that replaced it")
	}
	runtime.KeepAlive(old)
}

// A field pointer is a PATH through its base: when the base variable is
// rebound to a fresh struct, the pointer follows it, as Go's would follow
// an overwrite in place. A dynamically typed base rebound to a struct of
// another type is refused rather than read at the old field's position.
func TestAFieldPointerFollowsItsBase(t *testing.T) {
	wantOut(t, `type P struct{ X, Y int }
s := P{1, 2}
py := &s.Y
s = P{3, 4}
fmt.Println(*py)
s.Y = 5
fmt.Println(*py)`, "4\n5\n")
	wantErr(t, `type P struct{ X, Y int }
type Q struct{ A, B string }
mk := func(i int) any {
	if i == 0 {
		return P{1, 2}
	}
	return Q{"a", "b"}
}
s := mk(0)
py := &s.Y
s = mk(1)
fmt.Println(*py)`, "the pointer's struct is now a Q, not the P it was taken from")
}

// A method called on a nil *T still runs when something declares T: the
// variable's type, a parameter's, or the field the nil sits in. That is
// the idiom a recursive Len or walk on a tree relies on.
func TestAMethodOnANilPointerFindsItsType(t *testing.T) {
	in := `type Node struct {
	V    int
	Next *Node
}
__m_Node_Len := func(n *Node) int {
	if n == nil {
		return 0
	}
	return 1 + n.Next.Len()
}
var empty *Node
fmt.Println(empty.Len(), (&Node{1, &Node{2, nil}}).Len())`
	wantOut(t, in, "0 2\n")
}

// `Next *Node` names the struct being declared, which nothing else may do
// before a declaration finishes. Pointing at it is what a linked
// structure needs, and the field is typed: it starts nil and refuses
// anything but a *Node.
func TestASelfPointerFieldIsTyped(t *testing.T) {
	wantOut(t, `type Node struct {
	V    int
	Next *Node
	Kids []*Node
}
var n Node
fmt.Println(n.Next == nil, n.Kids == nil)
n.Kids = append(n.Kids, &Node{V: 2})
fmt.Println(n.Kids[0].V)`, "true true\n2\n")
	wantErr(t, `type Node struct {
	V    int
	Next *Node
}
type Q struct{ V int }
var n Node
n.Next = &Q{1}`, "cannot use *Q value as *Node")
}

// N-008 holds for a struct that points at itself: declaring it again is
// still the one type. Each declaration's self pointer points at its own
// self, which sameDeclaration has to see as the same field.
//
// The checks are on a VALUE: x.(Node) and == compare the *StructType
// itself, which is what a second, un-interned Node would split. A pointer
// assertion would not notice -- a pointer's target is compared by its
// minted storage, which the two declarations share regardless.
func TestARedeclaredSelfPointingStructIsOneType(t *testing.T) {
	wantOut(t, `type Node struct {
	V    int
	Next *Node
}
var a any = Node{V: 1}
type Node struct {
	V    int
	Next *Node
}
_, ok := a.(Node)
fmt.Println(ok, a == Node{V: 1})`, "true true\n")
}

// Two fields that differ only in what they point at are different shapes:
// every pointer is a *Pointer in storage, so the signature spells the
// target out. Within one interpreter sameDeclaration also compares the
// targets, which settles x.(H); the signature is what keeps the two H's
// MINTED storage apart, so a []H of one refuses an H of the other.
func TestPointerFieldsToDifferentStructsAreDifferentShapes(t *testing.T) {
	wantOut(t, `type A struct{ X int }
type B struct{ X int }
type H struct{ P *A }
var h any = H{}
type H struct{ P *B }
_, ok := h.(H)
fmt.Println(ok)`, "false\n")
	wantErr(t, `type A struct{ X int }
type B struct{ X int }
type H struct{ P *A }
xs := []H{}
type H struct{ P *B }
xs = append(xs, H{})`, "cannot use")
}

// A pointer-receiver method gets the variable's own address, so it can
// replace the struct whole -- the case a shared *StructVal alone could
// not serve.
func TestAPointerReceiverCanReplaceItsStruct(t *testing.T) {
	wantOut(t, `type C struct{ N int }
__m_C_Reset := func(c *C) { *c = C{N: -1} }
c := C{N: 5}
c.Reset()
fmt.Println(c.N)`, "-1\n")
}

// Go refuses a pointer method on a value that is not addressable. grsh has
// always run it against the temporary, and keeps doing so: the receiver
// is a pointer to the temporary, so nothing outside it changes.
func TestAPointerMethodOnATemporaryStillRuns(t *testing.T) {
	wantOut(t, `type C struct{ N int }
__m_C_Inc := func(c *C) int { c.N++; return c.N }
fmt.Println(C{1}.Inc())`, "2\n")
}

// The inspector names a pointer's type and shows its target.
func TestInspectAPointer(t *testing.T) {
	if got, want := inspect(t, `type P struct{ X int }
p := &P{1}`, "p"), "p: *P = &P{X: 1}"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := inspect(t, `type P struct{ X int }
var p *P`, "p"), "p = nil"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// []*P and []*Q are the same storage type -- every pointer is a *Pointer --
// so a container of pointers does not check what its pointers point at,
// and an assertion cannot tell the two apart. A known divergence from Go,
// pinned so that closing it is a visible change.
func TestAContainerOfPointersDoesNotCheckTheirTargets(t *testing.T) {
	wantOut(t, `type P struct{ X int }
type Q struct{ X int }
var a any = []*Q{}
_, ok := a.([]*P)
fmt.Println(ok)`, "true\n")
}
