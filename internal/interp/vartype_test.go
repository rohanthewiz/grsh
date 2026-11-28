package interp

import "testing"

// A variable holds its declared type (N-009). Each case is one of the
// ways the audit found a declared type being ignored, plus the cases that
// must STAY loose -- the inference is conservative on purpose, and a
// regression that made it eager would reject valid Go.
func TestAVariableHoldsItsDeclaredType(t *testing.T) {
	ok := []struct{ name, body, want string }{
		{"var converts its value", `var f float64 = 1; fmt.Printf("%T %v\n", f, f)`, "float64 1\n"},
		{"a qualified type in type position", `var d time.Duration = 5; fmt.Println(d)`, "5ns\n"},
		{"sized int arithmetic wraps on store", `var i8 int8 = 127; i8++; fmt.Println(i8)`, "-128\n"},
		{"unsigned wraps too", `var u uint8 = 255; u += 1; fmt.Println(u)`, "0\n"},
		{"a sized conversion", `y := int8(3); fmt.Printf("%T\n", y)`, "int8\n"},
		{"an inferred int takes a float literal, truncating like a field", `x := 1; x = 2.5; fmt.Println(x)`, "2\n"},
		{"any takes anything", `var a any = 1; a = "s"; fmt.Println(a)`, "s\n"},
		{"error takes an error", `var e error; e = errors.New("x"); fmt.Println(e)`, "x\n"},
		{"a redeclaration retypes", `x := 1; x := "s"; fmt.Println(x)`, "s\n"},
		{"a Duration keeps its type through arithmetic", `d := time.Second; d = d * 2; fmt.Println(d)`, "2s\n"},
		{"the type follows a copy", `x := 1; y := x; y = 2.0; fmt.Printf("%T\n", y)`, "int\n"},
		{"a parameter converts its argument", `f := func(x float64) { fmt.Printf("%T\n", x) }; f(1)`, "float64\n"},

		// Not self-typed: these must stay dynamic.
		{"an index into map[string]any stays dynamic", `
m := map[string]any{"a": 1, "b": "s"}
v := m["a"]
v = m["b"]
fmt.Println(v)`, "s\n"},
		{"a call result stays dynamic", `
g := func(b bool) any { return iff(b, 1, "s") }
v := g(true)
v = g(false)
fmt.Println(v)`, "s\n"},
		{"a container parameter still aliases", `
f := func(xs []int) { xs[0] = 9 }
xs := []int{1}
f(xs)
fmt.Println(xs)`, "[9]\n"},
	}
	for _, c := range ok {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.body, c.want) })
	}

	bad := []struct{ name, body, want string }{
		{"var refuses a string for an int", `var x int = "s"`, "cannot use s (string) as int"},
		{"assignment refuses a string for an inferred int", `x := 1; x = "str"`, "cannot use str (string) as int"},
		{"a literal that overflows", `var i8 int8 = 200`, "constant 200 overflows int8"},
		{"a negative literal for unsigned", `var u uint = -1`, "constant -1 overflows uint"},
		{"a struct of another type", "type P struct{ X int }\ntype Q struct{ X int }\np := P{1}\np = Q{2}", "cannot use Q{X: 2} (Q) as P"},
		{"a parameter refuses a string for an int", `f := func(x int) {}; f("s")`, "cannot use s (string) as int"},
		{"bool is not a number", `var b bool = true; b = 1`, "cannot use 1 (int) as bool"},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) { wantErr(t, c.body, c.want) })
	}
}
