package runner

import (
	"bytes"
	"strings"
	"testing"
)

// N-050: every session after the first in one process builds container
// zeros as ITS OWN struct type. Minted storage types are process-wide and
// remember the first StructType that minted each shape, while == and
// x.(T) compare the per-session StructType -- so a zero built from the
// storage type used to carry the first session's type, and in the second
// session `make([]In, 1)[0] == In{}` was false. The CLI and the tour run
// one interpreter per process; an embedder, and a test binary, do not.
//
// Each case runs in a fresh session AFTER a session that declared the same
// shape and built a zero of every kind, so the storage types already exist
// and are owned by that first session's In.
func TestASecondSessionBuildsItsOwnZeroStructs(t *testing.T) {
	run := func(src string) string {
		t.Helper()
		var out bytes.Buffer
		sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
		if err := sess.RunSource("m.grsh", src); err != nil {
			t.Fatalf("RunSource: %v\noutput:\n%s\nsource:\n%s", err, out.String(), src)
		}
		return out.String()
	}
	// The first session mints every storage type the cases use.
	if got := run(`type In struct{ X int }
type Out struct{ A [2]In }
xs := make([]In, 1)
var a [2]In
var o Out
m := map[string]In{}
ys := make([][2]In, 1)
clear(ys)
fmt.Println(xs[0] == In{}, a[0] == In{}, m["x"] == In{}, o.A[0] == In{}, ys[0][1] == In{})`); got != "true true true true true\n" {
		t.Fatalf("first session: %q", got)
	}

	const decl = "type In struct{ X int }\nfunc (i In) Name() string { return \"second\" }\n"
	cases := []struct{ name, src, want string }{
		{"make fills with this session's In", `xs := make([]In, 1)
_, ok := any(xs[0]).(In)
fmt.Println(xs[0] == In{}, ok, xs[0].Name())`, "true true second\n"},
		{"an array's zero elements", `var a [2]In
fmt.Println(a[0] == In{}, a[1] == In{})`, "true true\n"},
		{"an array literal's unset elements", `a := [3]In{1: {5}}
fmt.Println(a[0] == In{}, a[2] == In{}, a[1].X)`, "true true 5\n"},
		{"a map miss, plain and comma-ok", `m := map[string]In{}
v, ok := m["y"]
fmt.Println(m["x"] == In{}, v == In{}, ok)`, "true true false\n"},
		{"clear refills with this session's In", `ys := []In{{1}, {2}}
clear(ys)
zs := make([][2]In, 1)
clear(zs)
fmt.Println(ys[0] == In{}, zs[0][1] == In{})`, "true true\n"},
		{"a struct field's array zero", `type Out struct{ A [2]In }
var o Out
fmt.Println(o.A[0] == In{})`, "true\n"},
		{"a type switch on a zero element", `xs := make([]In, 1)
switch any(xs[0]).(type) {
case In:
	fmt.Println("In")
default:
	fmt.Println("other")
}`, "In\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := run(decl + c.src); got != c.want {
				t.Errorf("got %q, want %q\nsource:\n%s", got, c.want, decl+c.src)
			}
		})
	}
}
