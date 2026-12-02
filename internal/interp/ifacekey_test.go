package interp

import (
	"reflect"
	"testing"
)

// N-048, the grsh-specific half: what an interface-typed map does with a
// script struct key beyond what `go run` can check (the Go-parity cases
// live in internal/runner/ifacekeys_test.go).
//
// The encoding is keyIn's: a struct crossing into a map[any] key becomes
// its minted key type boxed in the interface, and decodeIfaceKeys turns
// it back into the script's struct on the way out of a range.

// A range hands the script its own struct -- never grsh's encoding -- and
// visits the struct keys in fmt's field-wise order, as fmt.Println does.
func TestAnInterfaceMapKeyComesBackAsTheStruct(t *testing.T) {
	// rawType reports the GO type a value has at the registry boundary,
	// which is what a leaked minted key would show: a struct type with a
	// grsh tag rather than the *StructVal every script struct is.
	raw := map[string]any{
		"rawType": func(v any) string { return reflect.TypeOf(v).String() },
	}
	out, err := eval(t, `type P struct{ X int }
m := map[any]int{P{10}: 1, P{2}: 2, P{1}: 3}
for k, v := range m {
	fmt.Println(k, v, rawType(k))
}
fmt.Println(m)`, raw)
	if err != nil {
		t.Fatal(err)
	}
	want := "P{X: 1} 3 *interp.StructVal\n" +
		"P{X: 2} 2 *interp.StructVal\n" +
		"P{X: 10} 1 *interp.StructVal\n" +
		"map[P{X: 1}:3 P{X: 2}:2 P{X: 10}:1]\n"
	if out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
}

// Only the struct keys are decoded; the others in the same map come back
// as themselves, and a nil key stays nil.
func TestAnInterfaceMapDecodesOnlyItsStructKeys(t *testing.T) {
	wantOut(t, `type P struct{ X int }
m := map[any]int{P{1}: 1, "s": 2, 3: 3, nil: 4}
n := 0
for k := range m {
	switch k.(type) {
	case P:
		n += 100
	case string:
		n += 10
	case int:
		n += 1
	case nil:
		n += 1000
	}
}
fmt.Println(n, len(m))`, "1111 4\n")
}

// A literal naming the same struct key twice is one entry, the last one,
// as Go does for a non-constant key.
func TestAnInterfaceMapLiteralRepeatsAKey(t *testing.T) {
	wantOut(t, `type P struct{ X int }
m := map[any]string{P{1}: "a", P{1}: "b"}
fmt.Println(len(m), m[P{1}])`, "1 b\n")
}

// What cannot be an interface map key is refused, never keyed by address.
// Go panics at the hash for the first; the second is the typed-map
// refusal (map[[2]P] cannot be built) applied at the key.
func TestAnInterfaceMapRefusesUnhashableStructKeys(t *testing.T) {
	wantErr(t, `type S struct{ L []int }
m := map[any]int{}
m[S{}] = 1`, "hash of unhashable type S")
	wantErr(t, `type S struct{ L []int }
m := map[any]int{S{}: 1}`, "hash of unhashable type S")
	wantErr(t, `type S struct{ A any }
m := map[any]int{}
m[S{[]int{1}}] = 1`, "cannot use []int as part of a map key")
	wantErr(t, `type P struct{ X int }
m := map[any]int{}
m[[2]P{{1}, {2}}] = 1`, "an array of structs cannot be a map key yet")

	// recover sees the refusal as Go's runtime error.
	wantOut(t, `type S struct{ L []int }
try := func() {
	defer func() { fmt.Println(recover()) }()
	m := map[any]int{}
	m[S{}] = 1
}
try()`, "runtime error: hash of unhashable type S\n")
}
