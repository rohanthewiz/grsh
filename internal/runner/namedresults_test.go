package runner

import (
	"bytes"
	"strings"
	"testing"
)

// N-051: named results. Every expected output is what `go run` printed
// for the same program (declarations at package level, the rest in main),
// so a failure is a divergence from Go.
//
// They run through the whole pipeline because half of the fix is the
// classifier: before it, `r = 3` under `func f() (r int)` -- and `f = f *
// 2` under a METHOD's parameter -- were shell lines running a command
// named r or f.
func TestNamedResultsMatchGo(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"a bare return returns them", `func split(sum int) (x, y int) {
	x = sum * 4 / 9
	y = sum - x
	return
}
x, y := split(17)
fmt.Println(x, y)`, "7 10\n"},
		{"a deferred closure changes the result after return", `func double() (r int) {
	defer func() { r *= 2 }()
	return 3
}
fmt.Println(double())`, "6\n"},
		{"recover into err", `func safeDiv(a, b int) (q int, err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("recovered: %v", e)
		}
	}()
	if b == 0 {
		panic("divide by zero")
	}
	q = a / b
	return
}
q, err := safeDiv(6, 3)
fmt.Println(q, err)
q, err = safeDiv(1, 0)
fmt.Println(q, err)`, "2 <nil>\n0 recovered: divide by zero\n"},
		{"they start at zero and accumulate", `func count() (n int) {
	for i := 0; i < 3; i++ {
		n += i
	}
	return
}
fmt.Println(count())`, "3\n"},
		{"a struct result is fresh per call", `type P struct{ X int }
func mk(v int) (p P) {
	p.X = v
	return
}
p1 := mk(1)
p2 := mk(2)
p1.X = 9
fmt.Println(p1.X, p2.X, mk(3).X)`, "9 2 3\n"},
		{"a result holds its declared type", `func fl() (f float64) {
	f = 1
	return
}
fmt.Printf("%v %T\n", fl(), fl())`, "1 float64\n"},
		{"a blank result", `func blank() (_ int, err error) {
	return 5, nil
}
v, err := blank()
fmt.Println(v, err)`, "5 <nil>\n"},
		{"a method's named results", `type C struct{ N int }
func (c C) Pair() (a, b int) {
	a, b = c.N, c.N*2
	return
}
a, b := C{4}.Pair()
fmt.Println(a, b)`, "4 8\n"},
		{"recursion", `func fib(n int) (r int) {
	if n < 2 {
		r = n
		return
	}
	r = fib(n-1) + fib(n-2)
	return
}
fmt.Println(fib(10))`, "55\n"},
		{"return with values overrides what was set", `func override() (a int) {
	a = 1
	return 2
}
fmt.Println(override())`, "2\n"},
		{"a deferred call sees the returned value", `func seen() (r int) {
	defer func() { fmt.Println("in defer", r) }()
	return 7
}
fmt.Println(seen())`, "in defer 7\n7\n"},
		{"a function literal", `g := func() (s string) {
	s = "lit"
	return
}
fmt.Println(g())`, "lit\n"},
		{"a method parameter is a Go name", `type P struct{ X int }
func (p *P) Scale(f int) {
	f = f * 2
	p.X = f
}
p := P{1}
p.Scale(3)
fmt.Println(p.X)`, "6\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := evalOut(t, c.src); got != c.want {
				t.Errorf("got %q, want %q (go run's output)\nsource:\n%s", got, c.want, c.src)
			}
		})
	}
}

// What Go refuses at compile time grsh refuses when the return runs, at
// the return statement.
func TestNamedResultErrors(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"a wrong type into a result", "func f() (n int) {\n\tn = \"s\"\n\treturn\n}\nf()", "m.grsh:2:2: cannot use s (string) as int"},
		{"a wrong type through return", "func f() (n int) {\n\treturn \"s\"\n}\nf()", "m.grsh:2:2: cannot use s (string) as int"},
		{"too few values", "func f() (a, b int) {\n\treturn 1\n}\nf()", "m.grsh:2:2: not enough return values: have (int), want (int, int)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
			err := sess.RunSource("m.grsh", c.src)
			if err == nil {
				t.Fatalf("no error; output %q", out.String())
			}
			if got := UserMessage(err); !strings.Contains(got, c.want) {
				t.Errorf("got %q, want it to contain %q", got, c.want)
			}
		})
	}
}
