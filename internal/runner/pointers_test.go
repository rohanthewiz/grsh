package runner

import (
	"strings"
	"testing"
)

// N-005: pointers and fixed-size arrays, end to end.
//
// Every case below is a program that is ALSO valid Go, and every expected
// output is what `go run` printed for it (types and funcs hoisted to the
// top of a main package, the rest in main) -- not what grsh was believed
// to print. So a failure here is a divergence from Go, not from a guess.
// The cases print fields and scalars rather than whole structs, because a
// struct is the one value grsh deliberately prints differently from Go
// (P{X: 1} rather than {1}); those renderings are pinned in
// internal/interp/pointer_test.go instead.
//
// They run through the whole pipeline -- classify, transform, interpret --
// because two of the things pointers needed are outside the interpreter:
// a line like `*p = 5` must classify as Go (rule 7b), and a method with a
// pointer receiver arrives through the transform's rewrite.
func TestPointersAndArraysMatchGo(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"var pointer reads and writes", `x := 1
p := &x
*p = 5
fmt.Println(x, *p)
x = 7
fmt.Println(*p)`, "5 5\n7\n"},
		{"pointer to struct shares the struct", `type P struct{ X int }
s := P{1}
p := &s
p.X = 9
fmt.Println(s.X, p.X, (*p).X)`, "9 9 9\n"},
		{"rebinding the variable is seen through the pointer", `type P struct{ X int }
s := P{1}
p := &s
s = P{42}
fmt.Println(p.X)`, "42\n"},
		{"*p = v overwrites the variable", `type P struct{ X int }
s := P{1}
p := &s
*p = P{3}
fmt.Println(s.X)`, "3\n"},
		{"copy through deref is a copy", `type P struct{ X int }
p := &P{1}
c := *p
c.X = 2
fmt.Println(p.X, c.X)`, "1 2\n"},
		{"pointers alias, copies do not", `type P struct{ X int }
a := &P{1}
b := a
b.X = 5
fmt.Println(a.X, a == b)`, "5 true\n"},
		{"new", `p := new(int)
*p += 4
*p++
fmt.Println(*p)`, "5\n"},
		{"new struct", `type P struct{ X int; S string }
p := new(P)
p.S = "hi"
fmt.Println(p.X, p.S)`, "0 hi\n"},
		{"pointer receiver through variable", `type C struct{ N int }
func (c *C) Inc() { c.N++ }
var c C
c.Inc()
c.Inc()
fmt.Println(c.N)`, "2\n"},
		{"pointer receiver replaces whole struct", `type C struct{ N int; S string }
func (c *C) Reset() { *c = C{S: "fresh"} }
c := C{N: 5, S: "old"}
c.Reset()
fmt.Println(c.N, c.S)`, "0 fresh\n"},
		{"pointer receiver on slice element", `type C struct{ N int }
func (c *C) Inc() { c.N++ }
cs := []C{{1}, {2}}
cs[1].Inc()
fmt.Println(cs[0].N, cs[1].N)`, "1 3\n"},
		{"value receiver through pointer gets a copy", `type C struct{ N int }
func (c C) Bumped() int { c.N++; return c.N }
p := &C{1}
fmt.Println(p.Bumped(), p.N)`, "2 1\n"},
		{"pointer method keeps its receiver", `type Node struct{ V int }
var all []*Node
func (n *Node) Register() { all = append(all, n) }
a := Node{1}
a.Register()
a.V = 10
fmt.Println(all[0].V)`, "10\n"},
		{"linked list", `type Node struct {
	V    int
	Next *Node
}
var head *Node
for i := 1; i <= 3; i++ {
	head = &Node{V: i, Next: head}
}
sum := 0
for n := head; n != nil; n = n.Next {
	sum += n.V
	fmt.Print(n.V, " ")
}
fmt.Println(sum)`, "3 2 1 6\n"},
		{"nil receiver method", `type Node struct {
	V    int
	Next *Node
}
func (n *Node) Len() int {
	if n == nil {
		return 0
	}
	return 1 + n.Next.Len()
}
var empty *Node
l := &Node{1, &Node{2, nil}}
fmt.Println(empty.Len(), l.Len())`, "0 2\n"},
		{"tree insert", `type T struct {
	V           int
	Left, Right *T
}
func insert(t *T, v int) *T {
	if t == nil {
		return &T{V: v}
	}
	if v < t.V {
		t.Left = insert(t.Left, v)
	} else {
		t.Right = insert(t.Right, v)
	}
	return t
}
func walk(t *T, f func(int)) {
	if t == nil {
		return
	}
	walk(t.Left, f)
	f(t.V)
	walk(t.Right, f)
}
var root *T
for _, v := range []int{5, 2, 8, 1, 9, 3} {
	root = insert(root, v)
}
walk(root, func(v int) { fmt.Print(v, " ") })
fmt.Println()`, "1 2 3 5 8 9 \n"},
		{"pointer to slice element aliases", `xs := []int{1, 2, 3}
p := &xs[1]
*p = 20
fmt.Println(xs)`, "[1 20 3]\n"},
		{"pointer to field", `type P struct{ X, Y int }
s := P{1, 2}
py := &s.Y
*py = 7
fmt.Println(s.Y)
s = P{3, 4}
fmt.Println(*py)`, "7\n4\n"},
		{"pointer equality", `x, y := 1, 1
p1, p2, q := &x, &x, &y
fmt.Println(p1 == p2, p1 == q, p1 != q)
xs := []int{1, 2}
fmt.Println(&xs[0] == &xs[0], &xs[0] == &xs[1])`, "true false true\ntrue false\n"},
		{"nil pointer", `type P struct{ X int }
var p *P
fmt.Println(p == nil)
p = &P{1}
fmt.Println(p == nil, p != nil)`, "true\nfalse true\n"},
		{"swap through pointers", `func swap(a, b *int) { *a, *b = *b, *a }
x, y := 1, 2
swap(&x, &y)
fmt.Println(x, y)`, "2 1\n"},
		{"map of pointers shares", `type P struct{ N int }
m := map[string]*P{"a": {1}}
m["a"].N++
p := m["a"]
p.N++
fmt.Println(m["a"].N)`, "3\n"},
		{"slice of pointers elision", `type P struct{ N int }
ps := []*P{{1}, {2}}
for _, p := range ps {
	p.N *= 10
}
fmt.Println(ps[0].N, ps[1].N)`, "10 20\n"},
		{"pointer as map key", `x, y := 1, 2
seen := map[*int]bool{}
seen[&x] = true
seen[&x] = true
seen[&y] = true
fmt.Println(len(seen), seen[&x])`, "2 true\n"},
		{"pointer to pointer", `x := 1
p := &x
pp := &p
**pp = 9
fmt.Println(x)`, "9\n"},
		{"loop variable pointers are per iteration", `var ps []*int
for i := 0; i < 3; i++ {
	ps = append(ps, &i)
}
for _, p := range ps {
	fmt.Print(*p, " ")
}
fmt.Println()`, "0 1 2 \n"},
		{"escape a local", `func counter() *int {
	n := 0
	return &n
}
a, b := counter(), counter()
*a = 5
fmt.Println(*a, *b)`, "5 0\n"},
		{"array basics", `var a [3]int
a[1] = 5
b := a
b[0] = 9
fmt.Println(a, b, len(a), a == [3]int{0, 5, 0})`, "[0 5 0] [9 5 0] 3 true\n"},
		{"array literal forms", `a := [...]string{"x", "y", "z"}
b := [5]int{1, 2, 4: 9}
c := [...]int{3: 1}
fmt.Println(len(a), a, b, len(c), c)`, "3 [x y z] [1 2 0 0 9] 4 [0 0 0 1]\n"},
		{"array of arrays", `var g [2][3]int
g[1][2] = 5
g[0][0]++
fmt.Println(g)`, "[[1 0 0] [0 0 5]]\n"},
		{"array in struct", `type B struct{ Cells [3]int }
var b B
b.Cells[1] = 4
c := b
c.Cells[1] = 8
fmt.Println(b.Cells, c.Cells)`, "[0 4 0] [0 8 0]\n"},
		{"array of structs is a value", `type P struct{ X int }
var a [2]P
a[0].X = 1
b := a
b[0].X = 2
a[1] = P{7}
fmt.Println(a[0].X, b[0].X, a[1].X, b[1].X)`, "1 2 7 0\n"},
		{"array range over copy", `a := [3]int{1, 2, 3}
for i, v := range a {
	if i == 0 {
		a[2] = 100
	}
	fmt.Print(v, " ")
}
fmt.Println(a)`, "1 2 3 [1 2 100]\n"},
		{"array as map key", `m := map[[2]int]string{}
m[[2]int{1, 2}] = "a"
k := [2]int{1, 2}
fmt.Println(m[k], len(m))`, "a 1\n"},
		{"array passed by value", `func f(a [3]int) { a[0] = 100 }
a := [3]int{1, 2, 3}
f(a)
fmt.Println(a)`, "[1 2 3]\n"},
		{"pointer to array", `a := [3]int{1, 2, 3}
p := &a
p[1] = 20
(*p)[2] = 30
fmt.Println(a, len(p))
for i, v := range p {
	fmt.Print(i, v, " ")
}
fmt.Println()`, "[1 20 30] 3\n0 1 1 20 2 30 \n"},
		{"slice an array", `a := [4]int{1, 2, 3, 4}
s := a[1:3]
fmt.Println(s, len(s))`, "[2 3] 2\n"},
		{"pointer to array element", `a := [3]int{1, 2, 3}
p := &a[1]
*p = 50
fmt.Println(a)
a[1] = 60
fmt.Println(*p)`, "[1 50 3]\n60\n"},
		{"struct with array of structs compares", `type P struct{ X int }
type W struct{ Ps [2]P }
a := W{[2]P{{1}, {2}}}
b := W{[2]P{{1}, {2}}}
fmt.Println(a == b, [2]P{{1}, {2}} == [2]P{{1}, {3}})`, "true false\n"},
		{"array element compound and incdec", `a := [2]int{1, 2}
a[0] += 10
a[1]++
fmt.Println(a)`, "[11 3]\n"},
		{"slice of arrays", `xs := make([][2]int, 2)
xs[1][0] = 7
fmt.Println(xs)`, "[[0 0] [7 0]]\n"},
		{"make array of structs elements are zero structs", `type P struct{ X int }
xs := make([][2]P, 2)
xs[1][1].X = 3
fmt.Println(xs[0][0].X, xs[1][1].X)`, "0 3\n"},
		{"map of arrays write through", `m := map[string][2]int{}
a := m["k"]
a[0] = 1
m["k"] = a
fmt.Println(m)`, "map[k:[1 0]]\n"},
		{"address through a pointer-valued call or map entry", `type P struct{ X int }
func mk() *P { return &P{1} }
q := &mk().X
*q = 5
m := map[string]*P{"a": {2}}
r := &m["a"].X
*r = 7
fmt.Println(*q, m["a"].X)`, "5 7\n"},
		{"pointer receiver replaces an element whole", `type C struct{ N int; S string }
func (c *C) Reset() { *c = C{N: -1, S: "r"} }
func (c *C) Inc() { c.N++ }
cs := []C{{1, "a"}, {2, "b"}}
cs[1].Reset()
cs[1].Inc()
var arr [2]C
arr[0].Reset()
type W struct{ In C }
w := W{C{5, "w"}}
w.In.Reset()
fmt.Println(cs[0].N, cs[1].N, cs[1].S, arr[0].N, arr[1].N, w.In.N, w.In.S)`, "1 0 r -1 0 -1 r\n"},
		// The receiver of a pointer method called on a VARIABLE is the
		// variable's own pointer, so one the method keeps follows a later
		// whole reassignment -- which a pointer to the struct in hand
		// would not.
		{"a kept receiver follows its variable", `type Node struct{ V int }
var kept []*Node
func (n *Node) Keep() { kept = append(kept, n) }
a := Node{1}
a.Keep()
a = Node{20}
fmt.Println(kept[0].V)`, "20\n"},
		// N-049: a STRUCT clause variable is per-iteration too. Each of
		// these printed the last iteration's value three times before:
		// every iteration's cell held the holder's one *StructVal, and a
		// pointer-receiver call took the address without the capture scan
		// seeing it.
		{"a kept receiver of a clause variable is per iteration", `type C struct{ N int }
func (c *C) Keep() *C { return c }
var kept []*C
for c := (C{}); c.N < 3; c.N++ {
	kept = append(kept, c.Keep())
}
for _, p := range kept {
	fmt.Print(p.N, " ")
}
fmt.Println()`, "0 1 2 \n"},
		{"&c of a struct clause variable is per iteration", `type C struct{ N int }
var kept []*C
for c := (C{}); c.N < 3; c.N++ {
	kept = append(kept, &c)
}
for _, p := range kept {
	fmt.Print(p.N, " ")
}
fmt.Println()`, "0 1 2 \n"},
		{"a kept receiver inside a clause variable is per iteration", `type C struct{ N int }
func (c *C) Keep() *C { return c }
type W struct {
	In  C
	Arr [2]C
}
var kept []*C
for w := (W{}); w.In.N < 3; w.In.N, w.Arr[1].N = w.In.N+1, w.Arr[1].N+10 {
	kept = append(kept, w.In.Keep(), w.Arr[1].Keep())
}
for _, p := range kept {
	fmt.Print(p.N, " ")
}
fmt.Println()`, "0 0 1 10 2 20 \n"},
		// The counter-case: a slice element is NOT part of the variable,
		// so every copy of w shares it and Go prints the last value.
		{"a slice element in a clause variable is shared", `type C struct{ N int }
func (c *C) Keep() *C { return c }
type W struct {
	In    C
	Items []C
}
var kept []*C
for w := (W{Items: []C{{}}}); w.In.N < 3; w.In.N++ {
	w.Items[0].N = w.In.N
	kept = append(kept, w.Items[0].Keep())
}
for _, p := range kept {
	fmt.Print(p.N, " ")
}
fmt.Println()`, "2 2 2 \n"},
		{"a struct beside an int in the clause is per iteration", `type C struct{ N int }
func (c C) Val() int { return c.N }
var kept []*C
for i, c := 0, (C{}); i < 3; i++ {
	c.N = i * c.Val()
	c.N = i
	kept = append(kept, &c)
}
for _, p := range kept {
	fmt.Print(p.N, " ")
}
fmt.Println()`, "0 1 2 \n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := evalOut(t, c.src); got != c.want {
				t.Errorf("got %q, want %q (go run's output)\nsource:\n%s", got, c.want, c.src)
			}
		})
	}
}

// A dereference at the start of a line inside a function body is Go too:
// the classifier tracks a parameter as declared, so `*a = ...` in swap
// reaches the interpreter rather than the shell.
func TestDerefLineInsideAFunctionBody(t *testing.T) {
	out := evalOut(t, strings.Join([]string{
		`func set(p *int, v int) {`,
		`	*p = v`,
		`	*p++`,
		`}`,
		`n := 0`,
		`set(&n, 41)`,
		`fmt.Println(n)`,
	}, "\n"))
	if out != "42\n" {
		t.Errorf("got %q, want %q", out, "42\n")
	}
}
