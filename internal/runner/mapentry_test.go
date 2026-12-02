package runner

import (
	"bytes"
	"strings"
	"testing"
)

// N-052: what lies inside a map entry's value is not a location, as in Go.
// `m[k].X = 1` used to write into the map's own struct on a hit and into a
// zero that was then dropped on a miss; `m[k][0] = 1` on a map of arrays
// wrote back into the entry; `m[k].Inc()` ran a pointer method on the
// map's struct. Go refuses all of them at compile time, and every message
// below is the compiler's, word for word (`go build` on the same lines).
func TestMapEntryValuesAreNotAssignable(t *testing.T) {
	const decl = "type In struct{ X int }\ntype Out struct{ I In }\ntype A struct{ Arr [2]int }\ntype S struct{ M map[string]In }\nfunc (i *In) Inc() { i.X++ }\n"
	cases := []struct{ name, src, want string }{
		{"a field of the entry", `m := map[string]In{"x": {1}}
m["x"].X = 5`, `cannot assign to struct field m["x"].X in map`},
		{"a field of a missing entry", `m := map[string]In{}
m["x"].X = 5`, `cannot assign to struct field m["x"].X in map`},
		{"++ on a field of the entry", `m := map[string]In{"x": {1}}
m["x"].X++`, `cannot assign to struct field m["x"].X in map`},
		{"+= on a field of the entry", `m := map[string]In{}
m["x"].X += 2`, `cannot assign to struct field m["x"].X in map`},
		{"a field further in", `o := map[string]Out{"x": {}}
o["x"].I.X = 5`, `cannot assign to o["x"].I.X (neither addressable nor a map index expression)`},
		{"an element of an array entry", `a := map[string][2]int{"x": {1, 2}}
a["x"][0] = 9`, `cannot assign to a["x"][0] (neither addressable nor a map index expression)`},
		{"a field of an array entry's element", `m := map[string][2]In{"x": {}}
m["x"][0].X = 1`, `cannot assign to m["x"][0].X (neither addressable nor a map index expression)`},
		{"an array field's element", `a := map[string]A{"x": {}}
a["x"].Arr[0] = 1`, `cannot assign to a["x"].Arr[0] (neither addressable nor a map index expression)`},
		{"a map reached through a field", `s := S{M: map[string]In{"a": {}}}
s.M["a"].X = 1`, `cannot assign to struct field s.M["a"].X in map`},
		{"a pointer method on the entry", `m := map[string]In{"x": {1}}
m["x"].Inc()`, `cannot call pointer method Inc on In`},
		{"a pointer method further in", `o := map[string]Out{"x": {}}
o["x"].I.Inc()`, `cannot call pointer method Inc on In`},
		{"the address of a field", `m := map[string]In{"x": {1}}
p := &m["x"].X`, `cannot take the address of m["x"].X`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
			err := sess.RunSource("m.grsh", decl+c.src)
			if err == nil {
				t.Fatalf("no error; output %q\nsource:\n%s", out.String(), c.src)
			}
			if got := UserMessage(err); !strings.Contains(got, c.want) {
				t.Errorf("got %q, want it to contain %q", got, c.want)
			}
		})
	}
}

// What stays legal, each expected output from `go run`: a pointer anywhere
// between the entry and the store makes it a location again, a slice
// element is one wherever the slice came from, a map stored in an entry is
// indexed as a map, and reading -- a field, a value method -- was never
// the problem.
func TestMapEntryStoresGoAllows(t *testing.T) {
	const decl = "type In struct{ X int }\ntype A struct{ P *In }\ntype W struct{ M map[string]int }\nfunc (i *In) Inc() { i.X++ }\nfunc (i In) Name() string { return \"in\" }\n"
	cases := []struct{ name, src, want string }{
		{"a map of pointers", `m := map[string]*In{"x": {1}}
m["x"].X = 5
m["x"].Inc()
fmt.Println(m["x"].X)`, "6\n"},
		{"a pointer field of the entry", `m := map[string]A{"x": {P: &In{1}}}
m["x"].P.X = 7
m["x"].P.Inc()
fmt.Println(m["x"].P.X)`, "8\n"},
		{"a slice in the entry", `m := map[string][]In{"x": {{1}}}
m["x"][0].X = 3
m["x"][0].Inc()
fmt.Println(m["x"][0].X)`, "4\n"},
		{"a map in the entry", `m := map[string]W{"x": {M: map[string]int{}}}
m["x"].M["a"] = 1
fmt.Println(m["x"].M)`, "map[a:1]\n"},
		{"reads, and replacing the entry whole", `m := map[string]In{"x": {1}}
fmt.Println(m["x"].Name(), m["x"].X)
m["x"] = In{4}
v := m["x"]
v.X++
fmt.Println(m["x"].X, v.X)`, "in 1\n4 5\n"},
		{"an array in a variable", `grid := [2][2]In{}
grid[1][0].X = 4
grid[1][0].Inc()
fmt.Println(grid[1][0].X)`, "5\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := evalOut(t, decl+c.src); got != c.want {
				t.Errorf("got %q, want %q (go run's output)\nsource:\n%s", got, c.want, c.src)
			}
		})
	}
}
