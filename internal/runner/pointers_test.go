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
		// N-049 (4): a pointer key is its LOCATION, however the pointer
		// was made. Each of these held one key per `&` before: an
		// element, field or array-element pointer is built fresh, and the
		// map hashed the fresh *Pointer.
		{"element pointers key a map by location", `type Node struct{ V int }
nodes := make([]Node, 3)
seen := map[*Node]bool{}
for i := range nodes {
	seen[&nodes[i]] = true
}
p := &nodes[2]
fmt.Println(len(seen), seen[&nodes[1]], seen[p])
delete(seen, &nodes[0])
v, ok := seen[&nodes[0]]
fmt.Println(len(seen), v, ok)
lit := map[*Node]int{&nodes[0]: 1}
lit[&nodes[0]] = 2
fmt.Println(len(lit), lit[&nodes[0]])`, "3 true true\n2 false false\n1 2\n"},
		// The comma-ok read and an address taken THROUGH a map entry
		// (placeOf's map case) convert their keys on paths of their own.
		{"a pointer key found by comma-ok and through an entry", `type Node struct{ V int }
ns := make([]Node, 3)
seen := map[*Node]bool{&ns[1]: true}
v, ok := seen[&ns[1]]
fmt.Println(v, ok)
next := map[*Node]*Node{}
next[&ns[0]] = &ns[2]
r := &next[&ns[0]].V
*r = 7
fmt.Println(ns[2].V)`, "true true\n7\n"},
		{"field and array-element pointers key a map by location", `type P struct {
	X, Y int
	Arr  [3]int
}
s := P{X: 1, Y: 2}
m := map[*int]string{}
m[&s.X] = "x"
m[&s.Y] = "y"
m[&s.X] = "x2"
m[&s.Arr[1]] = "a1"
m[&s.Arr[1]] += "!"
s = P{X: 3}
fmt.Println(len(m), m[&s.X], m[&s.Y], m[&s.Arr[1]])
any := map[any]int{}
any[&s.Y]++
any[&s.Y]++
fmt.Println(len(any))`, "3 x2 y a1!\n1\n"},
		{"pointers inside struct and array keys", `type Node struct{ V int }
type Edge struct{ From, To *Node }
ns := make([]Node, 3)
edges := map[Edge]int{}
edges[Edge{&ns[0], &ns[1]}]++
edges[Edge{&ns[0], &ns[1]}]++
edges[Edge{&ns[1], &ns[2]}]++
fmt.Println(len(edges), edges[Edge{&ns[0], &ns[1]}])
pairs := map[[2]*Node]bool{}
pairs[[2]*Node{&ns[0], &ns[2]}] = true
fmt.Println(pairs[[2]*Node{&ns[0], &ns[2]}], pairs[[2]*Node{&ns[2], &ns[0]}], len(pairs))`, "2 2\ntrue false 1\n"},
		{"pointer keys through a method, a pointer and a nested field", `type In struct{ W int }
type Box struct {
	N   int
	Arr [2]int
	In  In
}
func (b *Box) NP() *int { return &b.N }
b := Box{}
m := map[*int]string{}
m[b.NP()] = "via method"
m[&b.N] = "direct"
fmt.Println(len(m), m[b.NP()])
bs := []Box{{}, {}}
m2 := map[*int]int{}
m2[&bs[1].Arr[1]] = 1
q := &bs[1]
m2[&q.Arr[1]]++
c := &Box{}
m2[&c.N]++
m2[&c.N]++
m2[&bs[0].In.W] = 5
fmt.Println(len(m2), m2[&bs[1].Arr[1]], m2[&c.N])
for k, v := range m2 {
	if v == 5 {
		*k = 42
	}
}
fmt.Println(bs[0].In.W)`, "1 direct\n3 2 2\n42\n"},
		// N-049 (1): a slice of an array ALIASES it. Each of these used to
		// slice a copy: sort.Ints(a[:]) sorted nothing, and every write
		// through a slice -- or to the array after slicing -- was lost.
		{"sort.Ints, copy and writes through a slice of an array", `a := [4]int{4, 2, 3, 1}
sort.Ints(a[:])
fmt.Println(a)
s := a[1:3]
s[0] = 9
fmt.Println(a, s)
a[2] = 7
fmt.Println(a, s)
b := a
s[1] = 100
fmt.Println(a, b, s)
a = [4]int{5, 6, 7, 8}
fmt.Println(s)
var dst [3]byte
n := copy(dst[:], "abcdef")
fmt.Println(n, dst)`, "[1 2 3 4]\n[1 9 3 4] [9 3]\n[1 9 7 4] [9 7]\n[1 9 100 4] [1 9 7 4] [9 100]\n[6 7]\n3 [97 98 99]\n"},
		{"a slice of a field, a nested array, a slice element or a pointer aliases it", `type P struct{ X int; Arr [3]int }
func a2f() [2]int { return [2]int{7, 8} }
p := P{}
s := p.Arr[:]
s[1] = 4
fmt.Println(p.Arr)
grid := [2][3]int{}
r := grid[1][:]
r[2] = 5
fmt.Println(grid)
xs := [][2]int{{1, 2}, {3, 4}}
t := xs[1][:]
t[0] = 30
fmt.Println(xs)
q := &P{}
u := q.Arr[:]
u[0] = 8
fmt.Println(q.Arr)
pa := &[3]int{1, 2, 3}
w := pa[:]
w[2] = 33
fmt.Println(*pa)
for i, v := range a2f() {
	fmt.Print(i, v, " ")
}
fmt.Println()
arr := [3]int{1, 2, 3}
sl := arr[:]
for i, v := range arr {
	sl[2] = 99
	fmt.Print(i, v, " ")
}
fmt.Println(arr)`, "[0 4 0]\n[[0 0 0] [0 0 5]]\n[[1 2] [30 4]]\n[8 0 0]\n[1 2 33]\n0 7 1 8 \n0 1 1 2 2 3 [1 2 99]\n"},
		{"reading an array a slice aliases gives copies", `a := [3]int{1, 2, 3}
p := &a[1]
s := a[:]
x := *p
y := a[2]
s[1], s[2] = 5, 6
fmt.Println(x, y, *p, a)
words := [2]string{"a", "b"}
ws := words[:]
w0 := words[0]
ws[0] = "z"
fmt.Println(w0, words)
c := a
s[0] = 100
fmt.Println(c, a)
for i, v := range a {
	s[2] = 99
	fmt.Print(i, v, " ")
}
fmt.Println(a)
m := map[any]int{}
m[a] = 1
s[0] = -1
fmt.Println(m[[3]int{100, 5, 99}], len(m))`, "2 3 5 [1 5 6]\na [z b]\n[1 5 6] [100 5 6]\n0 100 1 5 2 6 [100 5 99]\n1 1\n"},
		{"writes to an array reach the slices of it", `type Grid struct{ Cells [2][3]int }
func fill(xs []int, v int) {
	for i := range xs {
		xs[i] = v
	}
}
var g Grid
row := g.Cells[1][:]
fill(row, 7)
g.Cells[1][0] = 1
fmt.Println(g.Cells, row)
pg := &g
fill(pg.Cells[0][:2], 4)
fmt.Println(g.Cells)
a := [4]int{}
s := a[1:3]
a = [4]int{5, 6, 7, 8}
fmt.Println(s)
g.Cells[1] = [3]int{9, 9, 9}
fmt.Println(row)
pa := &a
*pa = [4]int{}
fmt.Println(s, cap(s))`, "[[0 0 0] [1 7 7]] [1 7 7]\n[[4 4 0] [1 7 7]]\n[6 7]\n[9 9 9]\n[0 0] 3\n"},
		{"a struct replaced whole keeps its sliced arrays", `type In struct{ Arr [2]int }
type P struct {
	N  int
	Arr [2]int
	In In
}
func (p *P) Reset() { *p = P{Arr: [2]int{3, 4}, In: In{[2]int{5, 6}}} }
s := P{}
sl := s.Arr[:]
il := s.In.Arr[:]
s = P{Arr: [2]int{7, 8}, In: In{[2]int{1, 2}}}
fmt.Println(sl, il)
s.Arr[0] = 1
fmt.Println(sl)
s.Reset()
fmt.Println(sl, il)
s.In = In{[2]int{9, 9}}
fmt.Println(il)
t := s
t.Arr[1] = 0
fmt.Println(sl, t.Arr)
ps := []P{{}}
el := ps[0].Arr[:]
ps[0] = P{Arr: [2]int{8, 8}}
fmt.Println(el)
var as [2]P
al := as[1].In.Arr[:]
as[1] = P{In: In{[2]int{4, 2}}}
fmt.Println(al)
pe := &ps[0]
*pe = P{Arr: [2]int{6, 6}}
fmt.Println(el)`, "[7 8] [1 2]\n[1 8]\n[3 4] [5 6]\n[9 9]\n[3 4] [3 0]\n[8 8]\n[4 2]\n[6 6]\n"},
		{"writes through pointers reach the slices of an array", `type In struct{ Arr [2]int }
type P struct{ Arr [3]int; Ins [2]In }
s := P{}
pf := &s.Arr
sl := s.Arr[:]
*pf = [3]int{1, 2, 3}
fmt.Println(sl)
pc := &[3]int{}
cl := pc[:]
*pc = [3]int{4, 5, 6}
dl := (*pc)[1:]
dl[0] = 50
fmt.Println(cl, *pc)
il := s.Ins[1].Arr[:]
all := s.Ins[:]
s.Ins[1] = In{[2]int{7, 7}}
fmt.Println(il, len(all))`, "[1 2 3]\n[4 50 6] [4 50 6]\n[7 7] 2\n"},
		{"a pointer method resetting an element or a field keeps its sliced arrays", `type C struct{ N int; Arr [2]int }
func (c *C) Reset() { *c = C{N: 1, Arr: [2]int{8, 9}} }
type W struct{ In C }
cs := []C{{}, {}}
el := cs[1].Arr[:]
cs[1].Reset()
w := W{}
fl := w.In.Arr[:]
w.In.Reset()
fmt.Println(el, fl, cs[1].N, w.In.N)`, "[8 9] [8 9] 1 1\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := evalOut(t, c.src); got != c.want {
				t.Errorf("got %q, want %q (go run's output)\nsource:\n%s", got, c.want, c.src)
			}
		})
	}
}

// N-049 (6), declined as N-063 -- a pinned divergence: a pointer method
// called on an ELEMENT gets the struct the element holds, not the slot
// (pointer.go, plStruct).
// So a receiver the method keeps is not == &xs[1], keys a map apart from
// it, and does not follow `xs[1] = C{9}`. Go prints "true\n9\n1\n"
// here. A method called on a VARIABLE gets the variable's own pointer and
// matches Go -- see "a kept receiver follows its variable" above.
func TestAnElementReceiverIsTheStructInHand(t *testing.T) {
	out := evalOut(t, `type C struct{ N int }
func (c *C) Keep() *C { return c }
xs := []C{{1}, {2}}
k := xs[1].Keep()
fmt.Println(k == &xs[1])
xs[1] = C{9}
fmt.Println(k.N)
m := map[*C]int{&xs[1]: 1}
fmt.Println(m[k])`)
	if want := "false\n2\n0\n"; out != want {
		t.Errorf("got %q, want %q (grsh's pinned divergence; Go prints \"true\\n9\\n1\\n\")", out, want)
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
