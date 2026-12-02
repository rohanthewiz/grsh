package runner

import "testing"

// N-048: a script struct used as a key of an interface-typed map
// (map[any]V) is one key per VALUE, as in Go -- it used to be hashed by
// its *StructVal pointer, so `m[P{1}]++` twice left two entries.
//
// Every expected output is what `go run` printed for the same program
// (types hoisted to package level, the rest in main), so a failure is a
// divergence from Go. Struct values are not printed whole, because grsh
// deliberately renders P{X: 1} where Go prints {1}; the rendering and the
// range order are pinned in internal/interp/ifacekey_test.go.
func TestStructKeysInAnInterfaceMapMatchGo(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"increment twice is one entry", `type P struct{ X int }
m := map[any]int{}
m[P{1}]++
m[P{1}]++
m[P{2}] = 5
fmt.Println(len(m), m[P{1}], m[P{2}])`, "2 2 5\n"},
		{"comma-ok, delete and a literal", `type P2 struct {
	X int
	S string
}
m := map[any]string{P2{1, "a"}: "first", 7: "seven"}
v, ok := m[P2{1, "a"}]
_, ok2 := m[P2{1, "b"}]
fmt.Println(v, ok, ok2)
delete(m, P2{1, "a"})
fmt.Println(len(m))`, "first true false\n1\n"},
		{"range yields the struct back", `type P struct{ X int }
m := map[any]bool{P{10}: true, P{2}: true, P{1}: true}
sum := 0
for k := range m {
	p, ok := k.(P)
	if !ok {
		fmt.Println("not a P")
	}
	sum += p.X
	if k == (P{2}) {
		fmt.Println("found 2")
	}
}
fmt.Println(sum)`, "found 2\n13\n"},
		{"same shape, different type, different key", `type P struct{ X int }
type Q struct{ X int }
m := map[any]int{}
m[P{1}] = 1
m[Q{1}] = 2
fmt.Println(len(m), m[P{1}], m[Q{1}])`, "2 1 2\n"},
		{"nested struct and an any field holding one", `type In struct{ A int }
type Out struct {
	I In
	V any
}
m := map[any]int{}
m[Out{In{1}, In{2}}]++
m[Out{In{1}, In{2}}]++
m[Out{In{1}, In{3}}]++
fmt.Println(len(m), m[Out{In{1}, In{2}}])`, "2 2\n"},
		{"pointer fields key by location", `type N struct{ V int }
type E struct{ A, B *N }
ns := []N{{1}, {2}}
m := map[any]int{}
m[E{&ns[0], &ns[1]}]++
m[E{&ns[0], &ns[1]}]++
fmt.Println(len(m))`, "1\n"},
		{"a set of structs dedupes", `type PY struct{ X, Y int }
seen := map[any]bool{}
for _, p := range []PY{{1, 2}, {1, 2}, {2, 1}} {
	seen[p] = true
}
fmt.Println(len(seen))`, "2\n"},
		{"changing the range variable leaves the key", `type P struct{ X int }
m := map[any]int{P{1}: 1}
for k := range m {
	p := k.(P)
	p.X = 9
}
fmt.Println(m[P{1}], len(m))`, "1 1\n"},
		{"through an any variable, beside array keys", `type P struct{ X int }
var k any = P{3}
m := map[any]int{k: 1}
m[P{3}]++
m[[2]int{1, 2}]++
m[[2]int{1, 2}]++
fmt.Println(len(m), m[k], m[[2]int{1, 2}])`, "2 2 2\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := evalOut(t, c.src); got != c.want {
				t.Errorf("got %q, want %q (go run's output)\nsource:\n%s", got, c.want, c.src)
			}
		})
	}
}
