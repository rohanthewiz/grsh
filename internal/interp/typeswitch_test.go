package interp

import "testing"

// Type switches and fallthrough (N-005).
func TestTypeSwitch(t *testing.T) {
	for _, c := range []struct{ name, body, want string }{
		{"each case type in order", `
vals := []any{1, "s", 2.5, nil, true, []int{1}}
for _, v := range vals {
	switch x := v.(type) {
	case int:
		fmt.Println("int", x+1)
	case string, bool:
		fmt.Println("string or bool", x)
	case float64:
		fmt.Println("float", x*2)
	case nil:
		fmt.Println("nil")
	default:
		fmt.Println("other", x)
	}
}`, "int 2\nstring or bool s\nfloat 5\nnil\nstring or bool true\nother [1]\n"},

		{"script structs are told apart", `
type P struct{ X int }
type Q struct{ X int }
for _, v := range []any{P{1}, Q{2}} {
	switch v.(type) {
	case P:
		fmt.Println("P")
	case Q:
		fmt.Println("Q")
	}
}`, "P\nQ\n"},

		{"an init statement and no binding", `
switch v := any(3); v.(type) {
case int:
	fmt.Println("int")
}`, "int\n"},

		{"a single-type clause binds that type", `
var v any = 1
switch x := v.(type) {
case int:
	x = 2.0
	fmt.Printf("%T %v\n", x, x)
}`, "int 2\n"},

		{"each clause has its own binding", `
var v any = "a"
switch x := v.(type) {
case string:
	x = "changed"
	fmt.Println(x)
}
fmt.Println(v)`, "changed\na\n"},

		{"break leaves the switch", `
for i := 0; i < 2; i++ {
	switch any(i).(type) {
	case int:
		if i == 0 {
			break
		}
		fmt.Println("after break", i)
	}
}`, "after break 1\n"},
	} {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.body, c.want) })
	}
	wantErr(t, "var v any = 1\nswitch v.(type) {\ncase int:\n\tfallthrough\ncase string:\n}", "cannot fallthrough in type switch")
	wantErr(t, "var v any = 1\nx := v.(type)", "outside a type switch")
}

func TestFallthrough(t *testing.T) {
	wantOut(t, `
for _, n := range []int{1, 2, 4} {
	switch n {
	case 1:
		fmt.Println("one")
		fallthrough
	case 2:
		fmt.Println("two")
	case 3:
		fmt.Println("three")
		fallthrough
	default:
		fmt.Println("default")
		fallthrough
	case 5:
		fmt.Println("five")
	}
}`, "one\ntwo\ntwo\ndefault\nfive\n")
	// default falls into the clause written after it, not into the case
	// that would have matched.
	wantOut(t, `
switch 9 {
default:
	fmt.Println("d")
	fallthrough
case 1:
	fmt.Println("1")
}`, "d\n1\n")
	wantErr(t, "switch 1 {\ncase 1:\n\tfallthrough\n}", "cannot fallthrough final case")
	wantErr(t, "for i := 0; i < 1; i++ {\n\tfallthrough\n}", "fallthrough statement out of place")
	wantErr(t, "switch 1 {\ncase 1:\n\tfallthrough\n\tfmt.Println(1)\ncase 2:\n}", "fallthrough statement out of place")
}

// Anonymous struct types (N-005).
func TestAnonymousStructs(t *testing.T) {
	wantOut(t, `p := struct {
	A int
	B string
}{1, "x"}
fmt.Println(p, p.A)
fmt.Printf("%T\n", p)`, "struct{A int; B string}{A: 1, B: x} 1\nstruct{A int; B string}\n")
	// Identical anonymous types are one type, as in Go.
	wantOut(t, `a := struct{ X int }{1}
b := struct{ X int }{1}
var c struct{ X int }
c = a
c.X = 5
fmt.Println(a == b, a.X, c.X)`, "true 1 5\n")
	// In containers, with elision; and evaluated in a loop.
	wantOut(t, `xs := []struct{ N int }{{1}, {2}}
m := map[string]struct{ Ok bool }{"a": {true}}
n := 0
for i := 0; i < 3; i++ {
	v := struct{ I int }{i}
	n += v.I
}
fmt.Println(xs[1].N, m["a"].Ok, n)`, "2 true 3\n")
	// A different shape is a different type.
	wantErr(t, `var a struct{ X int }
a = struct{ Y int }{1}`, "cannot use")
}
