package runner

import (
	"strings"
	"testing"
)

// N-053: a slice expression is bounded by the slice's CAPACITY, as in Go,
// a full slice expression s[lo:hi:max] sets the capacity, and slots a
// reslice brings into view hold zero structs rather than grsh's nil
// storage. Every expected line is what `go run` printed for the same
// program (P declared at package level).
func TestReslicingMatchesGo(t *testing.T) {
	src := `type P struct{ X int }
xs := make([]int, 0, 4)
xs = xs[:2]
fmt.Println(len(xs), cap(xs), xs)
ys := []int{1, 2, 3, 4}
zs := ys[0:1:2]
fmt.Println(len(zs), cap(zs))
zs = append(zs, 9)
fmt.Println(ys)
zs = append(zs, 8)
fmt.Println(ys, zs)
ps := make([]P, 0, 3)
ps = ps[:3]
fmt.Println(ps[2].X, ps[2] == P{})
rs := make([]P, 1, 4)
rs[0].X = 7
rs = rs[:4]
fmt.Println(rs[0].X, rs[3].X, rs[3] == P{})
ts := []P{{1}, {2}, {3}}
ts = ts[:1]
ts = ts[:3]
fmt.Println(ts[2].X)
a := [4]int{1, 2, 3, 4}
s := a[1:2:3]
fmt.Println(len(s), cap(s), s)
gs := make([][2]P, 0, 2)
gs = gs[:2]
fmt.Println(gs[1][1].X)`
	want := "2 4 [0 0]\n1 2\n[1 9 3 4]\n[1 9 3 4] [1 9 8]\n0 true\n7 0 true\n3\n1 2 [2]\n0\n"
	if got := evalOut(t, src); got != want {
		t.Errorf("got:\n%s\nwant (go run's output):\n%s", got, want)
	}
}

// The out-of-range messages are Go's runtime ones, word for word, as a
// recover() sees them.
func TestSliceBoundsMessagesMatchGo(t *testing.T) {
	src := `try := func(f func()) {
	defer func() { fmt.Println(recover()) }()
	f()
}
xs := make([]int, 0, 4)
ys := []int{1, 2, 3, 4}
str := "abcd"
n, m, h, mm, lo, hi := 5, 5, 3, 2, 3, 2
try(func() { _ = xs[:n] })
try(func() { _ = ys[0:1:m] })
try(func() { _ = ys[0:h:mm] })
try(func() { _ = ys[lo:hi] })
try(func() { _ = str[:n] })`
	want := strings.Join([]string{
		"runtime error: slice bounds out of range [:5] with capacity 4",
		"runtime error: slice bounds out of range [::5] with capacity 4",
		"runtime error: slice bounds out of range [:3:2]",
		"runtime error: slice bounds out of range [3:2]",
		"runtime error: slice bounds out of range [:5] with length 4",
	}, "\n") + "\n"
	if got := evalOut(t, src); got != want {
		t.Errorf("got:\n%s\nwant (go run's output):\n%s", got, want)
	}
}
