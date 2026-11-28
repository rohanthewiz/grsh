package runner

import (
	"bytes"
	"go/scanner"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/classify"
)

// FuzzSessionEvalGoOnly feeds pure-Go source through a whole session --
// classify, transform, parse, evaluate -- and fails on the one outcome
// that is never the script's fault: a panic inside grsh, which the
// session's recover turns into "grsh internal error" (N-029).
//
// Only Go is run. A fuzzer composing shell commands would be composing
// arbitrary processes, so any input with a shell chunk, a $(...) capture
// or a mention of a process- or filesystem-touching name is skipped
// before anything runs (see unsafeForFuzz). Each run is bounded by an
// interrupt, since `for {}` is valid Go.
func FuzzSessionEvalGoOnly(f *testing.F) {
	for _, s := range []string{
		"x := 1\nfmt.Println(x + 2)\n",
		"func fib(n int) int {\n\tif n < 2 {\n\t\treturn n\n\t}\n\treturn fib(n-1) + fib(n-2)\n}\nfmt.Println(fib(10))\n",
		"m := map[string]int{\"a\": 1}\nfor k, v := range m {\n\tfmt.Println(k, v)\n}\n",
		"type P struct{ X, Y int }\np := P{1, 2}\np.X++\nfmt.Println(p)\n",
		"xs := []int{3, 1, 2}\nsort.Ints(xs)\nfmt.Println(xs[1:], len(xs), cap(xs))\n",
		"var i8 int8 = 127\ni8++\nfmt.Println(i8)\n",
		"defer func() { fmt.Println(recover()) }()\npanic(\"x\")\n",
		"s := strings.Split(\"a,b\", \",\")\nfmt.Println(iff(len(s) > 1, s[1], \"none\"))\n",
		"outer:\nfor i := 0; i < 3; i++ {\n\tfor {\n\t\tbreak outer\n\t}\n}\n",
		"d := 2 * time.Millisecond\nfmt.Println(d)\n",
		"v, err := strconv.Atoi(\"12\")\nfmt.Println(v, err)\n",
		"switch x := 3; {\ncase x > 2:\n\tfmt.Println(\"big\")\ndefault:\n}\n",
	} {
		f.Add(s)
	}
	dir := f.TempDir()
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 2000 || unsafeForFuzz(src) {
			return
		}
		var out bytes.Buffer
		sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
		for _, ch := range sess.Preview(src) {
			if ch.Kind == classify.Shell {
				return
			}
		}
		// Belt and braces: whatever the classifier said, nothing runs in
		// the source tree. The process's cwd is shared by fuzz workers'
		// goroutines only within one process, and each run is serial.
		prev, _ := os.Getwd()
		_ = os.Chdir(dir)
		defer func() { _ = os.Chdir(prev) }()

		stop := time.AfterFunc(200*time.Millisecond, func() { sess.Interrupt() })
		defer stop.Stop()
		err := sess.RunSource("f.grsh", src)
		if err != nil && strings.Contains(err.Error(), "grsh internal error") {
			t.Fatalf("internal error on %q:\n%v", src, err)
		}
	})
}

// unsafeForFuzz reports whether src mentions anything that could reach
// outside the interpreter: a shell capture, the intrinsics the transform
// emits (callable by name), the builtins that run commands or touch files,
// and whole packages that do. It goes by TOKEN, so `sh (x)` and `f := sh`
// are caught as surely as `sh("x")`. It also refuses integer literals big
// enough to ask for gigabytes (make, strings.Repeat), which would fail the
// fuzz worker rather than find a bug.
func unsafeForFuzz(src string) bool {
	if strings.Contains(src, "$(") || strings.Contains(src, "`") {
		return true // a capture, or a raw string the classifier may treat specially
	}
	deny := map[string]bool{
		"os": true, "filepath": true, "sh": true, "capture": true, "glob": true,
		"readFile": true, "writeFile": true, "appendFile": true, "exists": true,
		"cd": true, "setenv": true, "env": true, "errexit": true, "pipefail": true,
		"exit": true, "source": true,
	}
	var sc scanner.Scanner
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(src))
	sc.Init(file, []byte(src), nil, 0)
	for {
		_, tok, lit := sc.Scan()
		switch tok {
		case token.EOF:
			return false
		case token.IDENT:
			if deny[lit] || strings.HasPrefix(lit, "__") {
				return true
			}
		case token.INT:
			if n, err := strconv.ParseInt(lit, 0, 64); err != nil || n > 1<<16 {
				return true
			}
		case token.FLOAT:
			if v, err := strconv.ParseFloat(lit, 64); err != nil || v > 1<<16 {
				return true
			}
		}
	}
}
