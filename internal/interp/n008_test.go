package interp

import "testing"

// N-008: an identical re-declaration of a struct type is ONE type.
//
// Before, each declaration built its own *StructType while storage
// interned by shape, so the type was split down the middle: a []P took a
// P from either declaration, but a map KEY (whose encoding carries the
// *StructType), == and x.(P) told them apart. The scenario that surfaced
// it is a prompt: store under P, re-run `type P struct{X int}`, look up.
func TestARedeclaredStructIsTheSameType(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"a map key stored before the re-declaration is found after it", `type P struct{ X int }
m := map[P]string{P{1}: "one"}
type P struct{ X int }
fmt.Println(m[P{1}])`, "one\n"},
		{"== across the re-declaration", `type P struct{ X int }
var a any = P{1}
type P struct{ X int }
fmt.Println(a == P{1})`, "true\n"},
		{"x.(P) across the re-declaration", `type P struct{ X int }
var a any = P{1}
type P struct{ X int }
_, ok := a.(P)
fmt.Println(ok)`, "true\n"},
		{"a type switch across the re-declaration", `type P struct{ X int }
var a any = P{1}
type P struct{ X int }
switch a.(type) {
case P:
	fmt.Println("P")
default:
	fmt.Println("other")
}`, "P\n"},
		{"an inner-scope declaration is the outer P", `type P struct{ X int }
mk := func() any {
	type P struct{ X int }
	return P{7}
}
_, ok := mk().(P)
fmt.Println(ok, mk() == P{7})`, "true true\n"},
		{"a nested struct key survives its field type's re-declaration", `type In struct{ N int }
type Out struct{ I In }
m := map[Out]int{Out{In{1}}: 5}
type In struct{ N int }
type Out struct{ I In }
fmt.Println(m[Out{In{1}}])`, "5\n"},
		// The rule is by SHAPE, so a changed declaration is still a new
		// type, and the old key is rightly unreachable through it.
		{"a changed shape is still a different type", `type P struct{ X int }
var a any = P{1}
type P struct{ X int; Y int }
_, ok := a.(P)
fmt.Println(ok)`, "false\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { wantOut(t, c.src, c.want) })
	}
}

// Every pass through a declaration in a loop body yields the same
// *StructType -- what Go says of a type declared in a loop -- so values
// from different iterations compare equal and assert to each other.
//
// (The test does not go through a map[any] key: a struct in an `any`
// key position is still hashed by pointer, a separate defect filed as
// its own Next-list item -- it misses even with one declaration.)
func TestALoopDeclaredStructIsOneType(t *testing.T) {
	wantOut(t, `var ts []any
for i := 0; i < 3; i++ {
	type P struct{ X int }
	ts = append(ts, P{1})
}
fmt.Println(ts[0] == ts[2])`, "true\n")

	in, _, err := evalKeep(t, `var ts []any
for i := 0; i < 3; i++ {
	type P struct{ X int }
	ts = append(ts, P{})
}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(in.structBySig); n != 1 {
		t.Errorf("three passes through one declaration left %d interned types, want 1", n)
	}
}

// The signature spells every unresolved field as "?", so it cannot by
// itself tell a func field (which makes the struct incomparable) from any
// other unmodelled type. sameDeclaration has to refuse the swap there, or
// re-declaring would silently move the == verdict.
func TestSameDeclarationKeepsTheComparabilityVerdict(t *testing.T) {
	fn := &StructType{FieldTypes: []TypeDesc{{}}, noCmp: &cmpDefect{Path: "F", Type: "func"}}
	other := &StructType{FieldTypes: []TypeDesc{{}}}
	if sameDeclaration(fn, other) || sameDeclaration(other, fn) {
		t.Error("a comparable and an incomparable struct were treated as one declaration")
	}
	if !sameDeclaration(fn, &StructType{FieldTypes: []TypeDesc{{}}, noCmp: &cmpDefect{Path: "F", Type: "func"}}) {
		t.Error("two declarations with the same defect were refused")
	}
}
