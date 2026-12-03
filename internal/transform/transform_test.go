package transform_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/classify"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/transform"
)

// The transform's two promises are what every error position grsh prints
// rests on, and nothing pinned them directly until now (N-028):
//
//  1. LINES are preserved exactly: script line N is emitted line N after
//     the //line directive, so go/token reports script line numbers.
//  2. COLUMNS are recoverable: on a line the transform rewrote,
//     Result.OrigCol maps an emitted column back to the script's.
//
// The test below checks both as one property over every golden script:
// parse the emitted Go, and for each identifier and literal the SCRIPT
// spelled, map its position back and require the script to have that very
// text there. A transform that dropped or added a line, or an OrigCol that
// was off by the length of `__capture(0)`, fails here on a named token.
//
// It is an external test package so it can classify through a real
// session (runner imports transform; transform must not import runner).

// emit classifies src the way a session does and transforms it.
func emit(t *testing.T, name, src string) *transform.Result {
	t.Helper()
	sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: os.Stderr, Stderr: os.Stderr})
	chunks := sess.Preview(src)
	res, err := transform.File(name, chunks, 0)
	if err != nil {
		t.Fatalf("%s: transform: %v", name, err)
	}
	return res
}

// emittedBody returns the emitted program's lines between the //line
// directive and the closing brace of __main.
func emittedBody(t *testing.T, res *transform.Result) []string {
	t.Helper()
	_, after, ok := strings.Cut(res.GoSrc, "\n//line ")
	if !ok {
		t.Fatalf("no //line directive in:\n%s", res.GoSrc)
	}
	_, body, _ := strings.Cut(after, "\n")   // drop the directive's own line
	body = strings.TrimSuffix(body, "\n}\n") // __main's closing brace
	return strings.Split(body, "\n")
}

// scriptLines splits the way the classifier counts: a trailing newline
// ends one more (empty) line, which the transform emits as a blank.
func scriptLines(src string) []string {
	return strings.Split(src, "\n")
}

// synthesized names have no counterpart in the script text.
func synthesized(name string) bool {
	return strings.HasPrefix(name, "__")
}

// checkPositions is the property: every token the script spelled maps back
// to itself. It returns how many tokens it checked, so a caller can tell a
// pass from a vacuous one.
func checkPositions(t *testing.T, name, src string, res *transform.Result) int {
	t.Helper()
	lines := scriptLines(src)
	fset := token.NewFileSet()
	// Parsed under a different name, so only positions the //line
	// directive maps -- the script's -- report the script's name, and the
	// wrapper (`package main`, `func __main`) is told apart by filename.
	f, err := parser.ParseFile(fset, "emitted.go", res.GoSrc, parser.SkipObjectResolution)
	if err != nil {
		// A script whose Go half does not parse is the interpreter's
		// error path, not this test's subject; the line promise is still
		// checked by the caller.
		t.Logf("%s: emitted Go does not parse (%v); positions not checked", name, err)
		return 0
	}
	checked := 0
	ast.Inspect(f, func(n ast.Node) bool {
		// __shell(n) and __capture(n): the index is the transform's own
		// spelling, on a line it may not have recorded an edit for (a
		// whole shell line is replaced). __import's argument IS the
		// script's path literal, so it is checked like any other.
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && (id.Name == "__shell" || id.Name == "__capture") {
				return false
			}
		}
		var text string
		switch x := n.(type) {
		case *ast.Ident:
			if synthesized(x.Name) {
				return true
			}
			text = x.Name
		case *ast.BasicLit:
			text = x.Value
		default:
			return true
		}
		p := fset.Position(n.Pos())
		if p.Filename != name {
			return true // the wrapper the transform adds around the script
		}
		if p.Line < 1 || p.Line > len(lines) {
			t.Errorf("%s: %q reported at line %d; the script has %d lines", name, text, p.Line, len(lines))
			return true
		}
		// A token inside a rewrite's NEW text (the `f` of a hoisted
		// `f := func(`, a capture's index literal) is the transform's
		// own spelling; OrigCol deliberately maps it to the start of what
		// was replaced, which is not the same text.
		if insideEdit(res.Cols[p.Line], p.Column) {
			return true
		}
		col := res.OrigCol(p.Line, p.Column)
		ln := lines[p.Line-1]
		if col < 1 || col-1 > len(ln) || !strings.HasPrefix(ln[col-1:], text) {
			t.Errorf("%s:%d: %q at emitted col %d maps to script col %d, where the line reads %q",
				name, p.Line, text, p.Column, col, clip(ln, col-1))
		}
		checked++
		return true
	})
	return checked
}

func insideEdit(edits []transform.ColEdit, col int) bool {
	for _, e := range edits {
		if col-1 >= e.NewStart && col-1 < e.NewEnd {
			return true
		}
	}
	return false
}

func clip(s string, from int) string {
	if from < 0 || from > len(s) {
		return "<out of range>"
	}
	s = s[from:]
	if len(s) > 24 {
		s = s[:24] + "…"
	}
	return s
}

func TestTransformPreservesLinesAndColumnsOverTheGoldenScripts(t *testing.T) {
	paths, err := filepath.Glob("../../testdata/scripts/*.grsh")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no golden scripts found (%v)", err)
	}
	total := 0
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		name := filepath.Base(p)
		t.Run(name, func(t *testing.T) {
			res := emit(t, name, src)
			if got, want := len(emittedBody(t, res)), len(scriptLines(src)); got != want {
				t.Errorf("emitted %d lines for a %d-line script", got, want)
			}
			total += checkPositions(t, name, src, res)
		})
	}
	// A floor, so a harness bug that silently skipped everything (every
	// script failing to parse, say) cannot pass as green.
	if total < 1000 {
		t.Errorf("only %d tokens were position-checked across %d scripts; the property ran vacuously", total, len(paths))
	}
}

// The rewrites one at a time, each on a line built to stress its column
// bookkeeping: a token AFTER the rewrite is where an uncorrected column is
// wrong by exactly the rewrite's growth.
func TestEachRewriteKeepsPositions(t *testing.T) {
	cases := []struct{ name, src string }{
		{"capture", "out := $(echo hi) + nope\n"},
		{"two captures on a line", "a, b := $(echo one), $(echo two); use(a, b)\n"},
		{"func hoist then a capture", "func greet(n string) string { return n + $(echo !) + tail }\n"},
		{"method hoist", "type P struct{ X int }\nfunc (p P) Get(k int) int { return p.X + k }\n"},
		{"method with no params", "type P struct{ X int }\nfunc (p *P) Bump() { p.X++ }\n"},
		{"method with an unnamed receiver", "type P struct{ X int }\nfunc (P) Get(k int) int { return k + tail }\n"},
		{"pointer method with an unnamed receiver", "type P struct{ X int }\nfunc ( *P ) Bump() { tail++ }\n"},
		// N-060: each `_ ` is a 2-byte insertion after the hoist, so
		// `tail` and the capture after it are off by hoist + 2 + 2
		// unless every edit on the line is accounted for.
		{"method with unnamed params then a capture", "type P struct{ X int }\nfunc (P) Get(int, string) string { return $(echo hi) + tail }\n"},
		{"method with unnamed params across lines", "type P struct{ X int }\nfunc (p *P) Grow(\n\tint, []string,\n\t...float64,\n) int { return p.X + tail }\n"},
		{"shell chunk keeps the line", "echo one\nx := 1\nls -l |\n  wc -l\ny := x + 2\n"},
		{"import block", "import (\n\t\"strings\"\n\tm \"math\"\n)\nz := strings.ToUpper(\"q\")\n"},
		{"capture inside a string is not one", "s := \"$(echo no)\" + `$(nor this)` // $(or this)\nk := s\n"},
		{"blank and comment lines", "\n# a comment\nx := 1\n\n# another\ny := x\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := emit(t, "c.grsh", c.src)
			if got, want := len(emittedBody(t, res)), len(scriptLines(c.src)); got != want {
				t.Errorf("emitted %d lines for a %d-line script:\n%s", got, want, res.GoSrc)
			}
			if checkPositions(t, "c.grsh", c.src, res) == 0 {
				t.Errorf("nothing was position-checked:\n%s", res.GoSrc)
			}
		})
	}
}

// A method declaration hoists to __m_<Type>_<Name> with the receiver as
// the first parameter, for all four receiver spellings Go allows. An
// unnamed receiver (N-057) used to go unmatched, leaving `func (T) f()`
// in a function body, where go/parser refused it. It is bound to `_`: a
// bare `T` would be read as a parameter name when the method's own
// parameters are named (`func(T, k int)` is two ints). Since the receiver
// is then always named, unnamed method parameters are named `_` (N-060):
// `func(t T, int)` mixes the two forms, which go/parser refuses.
func TestMethodHoistForEveryReceiverSpelling(t *testing.T) {
	for _, c := range []struct{ decl, want string }{
		{"func (p P) Get(k int) int { return k }", "__m_P_Get := func(p P, k int) int { return k }"},
		{"func (p *P) Get(k int) int { return k }", "__m_P_Get := func(p *P, k int) int { return k }"},
		{"func (P) Get(k int) int { return k }", "__m_P_Get := func(_ P, k int) int { return k }"},
		{"func (*P) Get(k int) int { return k }", "__m_P_Get := func(_ *P, k int) int { return k }"},
		{"func ( * P ) Get() int { return 1 }", "__m_P_Get := func(_ *P) int { return 1 }"},
		{"func (P) Get() int { return 1 }", "__m_P_Get := func(_ P) int { return 1 }"},

		// N-060: the method's own parameters unnamed. The receiver is
		// always a named parameter, so each of them is named `_`.
		{"func (p P) Get(int) int { return 1 }", "__m_P_Get := func(p P, _ int) int { return 1 }"},
		{"func (P) Get(int, string) int { return 1 }", "__m_P_Get := func(_ P, _ int, _ string) int { return 1 }"},
		{"func (*P) Get(...int) int { return 1 }", "__m_P_Get := func(_ *P, _ ...int) int { return 1 }"},
		{"func (p P) Get( int ) int { return 1 }", "__m_P_Get := func(p P,  _ int ) int { return 1 }"},
		// Only the list's own fields: the func type's (int) stays as is.
		{"func (p P) Get(func(int) int, []string) int { return 1 }", "__m_P_Get := func(p P, _ func(int) int, _ []string) int { return 1 }"},
		// (P, P) is two unnamed types, decided by go/parser: a text
		// sniff could take them for two names awaiting a type.
		{"func (p P) Get(P, P) int { return 1 }", "__m_P_Get := func(p P, _ P, _ P) int { return 1 }"},
		// A ")" in a comment does not end the list.
		{"func (p P) Get(int /* ) */, string) int { return 1 }", "__m_P_Get := func(p P, _ int /* ) */, _ string) int { return 1 }"},
		// Named parameters, grouped or not, are left alone.
		{"func (p P) Get(a, b int) int { return a }", "__m_P_Get := func(p P, a, b int) int { return a }"},
		{"func (P) Get(a int, s string) int { return a }", "__m_P_Get := func(_ P, a int, s string) int { return a }"},
	} {
		res := emit(t, "m.grsh", "type P struct{ X int }\n"+c.decl+"\n")
		if body := emittedBody(t, res); len(body) < 2 || body[1] != c.want {
			t.Errorf("%s\n  emitted %q\n  want    %q", c.decl, body, c.want)
		}
		if _, err := parser.ParseFile(token.NewFileSet(), "m.go", res.GoSrc, 0); err != nil {
			t.Errorf("%s: emitted Go does not parse: %v\n%s", c.decl, err, res.GoSrc)
		}
	}
}

// A parameter list across lines gets its `_ ` on the line each parameter
// is on, and keeps the line count. A list with a capture in it is not
// a Go parameter list; it is left for go/parser to refuse, not guessed at.
func TestMethodHoistNamesUnnamedParamsAcrossLines(t *testing.T) {
	src := "type P struct{ X int }\nfunc (p *P) Grow(\n\tint, []string,\n\t...float64,\n) int { return 1 }\n"
	want := []string{
		"__m_P_Grow := func(p *P, ",
		"\t_ int, _ []string,",
		"\t_ ...float64,",
		") int { return 1 }",
	}
	body := emittedBody(t, emit(t, "ml.grsh", src))
	if len(body) < 5 || strings.Join(body[1:5], "\n") != strings.Join(want, "\n") {
		t.Errorf("emitted\n%s\nwant\n%s", strings.Join(body, "\n"), strings.Join(want, "\n"))
	}

	body = emittedBody(t, emit(t, "cap.grsh", "type P struct{ X int }\nfunc (p P) Get($(echo int)) int { return 1 }\n"))
	if len(body) < 2 || strings.Contains(body[1], "_ ") {
		t.Errorf("a list holding a capture was given `_ `: %q", body)
	}
}

// Captures are found outside Go strings and comments only. Checked on the
// side table directly: one capture spelled, one fragment recorded.
func TestCapturesSkipStringsAndComments(t *testing.T) {
	res := emit(t, "s.grsh", "s := \"$(a)\" + '$' + `$(b)` + $(echo yes) // $(c)\n")
	if len(res.Tab) != 1 {
		t.Fatalf("want exactly one capture, got %d:\n%s", len(res.Tab), res.GoSrc)
	}
	if !strings.Contains(res.GoSrc, `"$(a)"`) || !strings.Contains(res.GoSrc, "`$(b)`") || !strings.Contains(res.GoSrc, "// $(c)") {
		t.Errorf("string or comment text was rewritten:\n%s", res.GoSrc)
	}
}

// baseTab offsets side-table indices, which is how a REPL session keeps
// one table across inputs.
func TestBaseTabOffsetsIndices(t *testing.T) {
	sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: os.Stderr, Stderr: os.Stderr})
	res, err := transform.File("b.grsh", sess.Preview("echo a\nx := $(echo b)\n"), 7)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.GoSrc, "__shell(7)") || !strings.Contains(res.GoSrc, "__capture(8)") {
		t.Errorf("indices not offset by baseTab:\n%s", res.GoSrc)
	}
	if len(res.Tab) != 2 {
		t.Errorf("the table holds this unit's fragments only; got %d", len(res.Tab))
	}
}

// OrigCol on hand-built edits: the three regions its comment names.
func TestOrigCol(t *testing.T) {
	// script   out := $(echo hi) + nope      ($(echo hi) is [7,17))
	// emitted  out := __capture(0) + nope    (__capture(0) is [7,19))
	r := &transform.Result{Cols: map[int][]transform.ColEdit{
		1: {{OrigStart: 7, OrigEnd: 17, NewStart: 7, NewEnd: 19}},
	}}
	for _, c := range []struct{ line, col, want int }{
		{1, 1, 1},   // before the edit: unchanged
		{1, 8, 8},   // first byte of the edit: its start
		{1, 15, 8},  // inside the new text: the start of what it replaced
		{1, 23, 21}, // `nope`: shifted back by the edit's growth of 2
		{2, 23, 23}, // a line with no edits
		{1, 0, 0},   // unknown stays unknown
	} {
		if got := r.OrigCol(c.line, c.col); got != c.want {
			t.Errorf("OrigCol(%d, %d) = %d, want %d", c.line, c.col, got, c.want)
		}
	}
	var nilRes *transform.Result
	if got := nilRes.OrigCol(1, 5); got != 5 {
		t.Errorf("a nil Result maps nothing; got %d", got)
	}
}

// Errors from inside the transform carry the script line.
func TestTransformErrorsArePositioned(t *testing.T) {
	sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: os.Stderr, Stderr: os.Stderr})
	for _, c := range []struct{ src, want string }{
		{"x := 1\ny := $(echo unclosed\n", "e.grsh:2"},
		{"x := 1\nimport foo bar baz\n", ""}, // classified as shell; must not panic
	} {
		chunks := sess.Preview(c.src)
		_, err := transform.File("e.grsh", chunks, 0)
		if c.want == "" {
			continue
		}
		if err == nil {
			t.Errorf("%q: want an error", c.src)
			continue
		}
		if !strings.Contains(runner.UserMessage(err), c.want) {
			t.Errorf("%q: error %q does not carry %q", c.src, runner.UserMessage(err), c.want)
		}
	}
	_ = classify.Go // keep the import honest: chunks are classify.Chunk
}

// A backslash as the last byte of an unterminated string stepped the
// capture scanner past the end of the line: `x := "a\` panicked the shell
// (found by FuzzSessionEvalGoOnly). It is go/parser's to reject now.
func TestUnterminatedStringEndingInBackslash(t *testing.T) {
	for _, src := range []string{`x := "a\`, `:="\`, `y := 'b\`} {
		res := emit(t, "u.grsh", src)
		if !strings.Contains(res.GoSrc, src) {
			t.Errorf("%q: the line was not carried through verbatim:\n%s", src, res.GoSrc)
		}
	}
}
