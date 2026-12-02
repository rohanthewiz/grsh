package classify

import (
	"strings"
	"testing"
)

// N-051: every name a func header binds is a declared Go name inside the
// body -- not only the first parenthesised group. Before, a method's
// parameters (its first group is the receiver) and named results were
// unknown to the classifier, so `f = f * 2` in a method and `err = e`
// under `(n int, err error)` ran as shell commands named f and err.
//
// What stays OUT is pinned too: a method's NAME and a bare result type are
// not Go variables, so a line starting with them is still a command.
func TestFuncHeaderNamesAreDeclared(t *testing.T) {
	cases := []struct {
		name, src, line string
		want            Kind
	}{
		{"plain parameter", "func f(n int) {\n\tn = 3\n}", "\tn = 3", Go},
		{"method parameter", "func (p *P) Scale(f int) {\n\tf = f * 2\n}", "\tf = f * 2", Go},
		{"method receiver", "func (p *P) Scale(f int) {\n\tp = nil\n}", "\tp = nil", Go},
		{"named result", "func f() (r int) {\n\tr = 3\n\treturn\n}", "\tr = 3", Go},
		{"second named result", "func f() (n int, err error) {\n\terr = nil\n\treturn\n}", "\terr = nil", Go},
		{"method's named result", "func (c C) Pair() (a, b int) {\n\ta, b = 1, 2\n\treturn\n}", "\ta, b = 1, 2", Go},
		{"result in a deferred closure", "func f() (r int) {\n\tdefer func() {\n\t\tr = 2\n\t}()\n\treturn 1\n}", "\t\tr = 2", Go},
		{"func-typed parameter", "func f(g func(int) int, k int) {\n\tk = g(k)\n}", "\tk = g(k)", Go},
		{"method name is not a variable", "func (p *P) Build(x int) {\n}\nBuild = 1", "Build = 1", Shell},
		{"bare result type is not a variable", "func f(x int) string {\n\treturn \"\"\n}\nstring = 1", "string = 1", Shell},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			chunks, err := New(testPkgs).File(c.src)
			if err != nil {
				t.Fatal(err)
			}
			for _, ch := range chunks {
				for _, ln := range strings.Split(ch.Text, "\n") {
					if ln != c.line {
						continue
					}
					// A line inside a multi-line Go chunk is Go by
					// construction; a line classified on its own is
					// whatever its chunk says.
					if ch.Kind != c.want {
						t.Errorf("%q: got %v (rule %s), want %v\nsource:\n%s", c.line, ch.Kind, ch.Rule, c.want, c.src)
					}
					return
				}
			}
			t.Fatalf("line %q not found in chunks %+v", c.line, chunks)
		})
	}
}
