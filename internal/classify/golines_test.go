package classify

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// runBoth drives the live consumeGo and the frozen reference over the same
// input and reports both results. Comparing (text, end, err) rather than
// just the end index matters: the text becomes Chunk.Text and is fed to
// trackGoLine, so a divergence there would corrupt scope and brace depth
// even when the line boundary happened to agree.
func runBoth(t *testing.T, src string, i int) (gotText string, gotEnd int, gotErr error,
	wantText string, wantEnd int, wantErr error,
) {
	t.Helper()
	lines := strings.Split(src, "\n")
	gotText, gotEnd, gotErr = newGoSrc(src).consumeGo(lines, i)
	wantText, wantEnd, wantErr = consumeGoRef(lines, i)
	return
}

// errKey is what has to match about an error: which one it is, and for an
// unclosed capture the line it names. "" is no error.
func errKey(err error) string {
	if err == nil {
		return ""
	}
	if open, ok := errors.AsType[openCaptureErr](err); ok {
		return fmt.Sprintf("%v at line %d", err, open.line)
	}
	return err.Error()
}

// consumeGoCorpus is the shared corpus for the differential test and the
// fuzz seed. Every entry is source as the classifier would see it, with the
// Go logical line starting at line 0.
var consumeGoCorpus = []string{
	// Ordinary complete lines.
	"x := 1",
	"x := 1\ny := 2",
	"fmt.Println(x)",
	"return 5",

	// Continuations: the line cannot end where it looks like it might.
	"x := 1 +\n2",
	"fmt.Println(\n\tx,\n\ty,\n)",
	"xs := []int{\n1,\n2,\n}",
	"m := map[string]int{\n\"a\": 1,\n\"b\": 2,\n}",
	"x := foo(\nbar(\nbaz,\n),\n)",
	"v := []map[string]any{\n{\"k\": 1},\n{\"k\": 2},\n}",

	// Block openers: classification continues per line INSIDE them, so
	// these must stop at line 0.
	"func f() {\nreturn 1\n}",
	"if x {\ny()\n}",
	"for i := range xs {\nf(i)\n}",
	"switch x {\ncase 1:\n}",
	"select {\ncase <-c:\n}",
	"} else {\nx()\n}",
	"f := func(a int) {\nb()\n}",
	"f := func(a int) int {\nreturn a\n}",
	"{\nx()\n}",
	"}",

	// case/default end in a colon but are complete.
	"case 1:\nx()",
	"default:\nx()",
	"case \"a\", \"b\":\nx()",
	// A label also ends in a colon but is NOT case/default.
	"loop:\nfor {\n}",

	// Struct and type declarations — braces that are not statement blocks.
	"type T struct {\nA int\n}",
	"var x = struct{\nA int\n}{1}",

	// Multi-line tokens: the documented start-line attribution.
	"s := `raw\nstring`\nx := 1",
	"s := `raw\nstring`",
	"x := 1 /* c\nont */ + 2\ny := 2",
	"x := /* c\nont */ 1\ny := 2",
	"x := `a`\ny := 2",

	// Malformed / unterminated input: the REPL sees this on every
	// keystroke, so agreement here is not a corner case.
	"s := \"unterminated\nx := 1",
	"x := (",
	"x := [",
	"x := {",
	"xs := []int{",
	"func f() {",
	"x :=",
	"@#$%",
	"x := 'a",

	// Blank and comment lines inside a pending fragment.
	"xs := []int{\n\n1,\n\n}",
	"xs := []int{\n// comment\n1,\n}",
	"x := foo(\n\n)",
	"{\n\n}",

	// Shell text following an incomplete Go line: consumeGo lexes straight
	// through it, and both versions must do so identically.
	"x := 1 +\necho `date`",
	"x := (\nls -la | grep x",

	// Captures: shell text whose interior is hidden from the lexer. Both
	// versions get that from the same call, so what these check is that
	// blanking one line's capture never reaches another line's lexing.
	"x := $(curl https://example.com/)\ny := 2",
	"x := f(\n$(ls notes/*.md),\n$(echo \\(),\n)\ny := 2",
	"xs := []string{\n$(echo a//b),\n$(echo }),\n}",
	"x := 1\n$(echo a//b)",
	"x := $(echo a//b\n)",
	// Not closed on their line: refused there, not joined (N-074).
	"x := $(echo hi",
	"x := $(echo 'hi)\ny := 2",
	"x := f(1,\n$(echo hi,\n2)\n)",
	"x := 1\ny := $(echo hi",
	"x := f(`$(`,\n\"$(\", // $(\n$(echo hi",
	"if $(ls .//d) != \"\" {\nls\n}",

	// Trailing blank line, which strings.Split always produces for input
	// ending in a newline.
	"x := 1\n",
	"xs := []int{\n1,\n}\n",
	"func f() {\n",
}

// TestConsumeGoMatchesRef is the correctness argument for the incremental
// rewrite: same answers as the version it replaced, on everything.
func TestConsumeGoMatchesRef(t *testing.T) {
	for _, src := range consumeGoCorpus {
		t.Run(fmt.Sprintf("%q", src), func(t *testing.T) {
			gotText, gotEnd, gotErr, wantText, wantEnd, wantErr := runBoth(t, src, 0)
			if errKey(gotErr) != errKey(wantErr) {
				t.Fatalf("err: got %v, ref %v", gotErr, wantErr)
			}
			if gotEnd != wantEnd {
				t.Errorf("end line: got %d, ref %d", gotEnd, wantEnd)
			}
			if gotText != wantText {
				t.Errorf("text:\n got %q\n ref %q", gotText, wantText)
			}
		})
	}
}

// TestConsumeGoMatchesRefAtOffset repeats the sweep starting from every
// non-blank line of every corpus entry, not just line 0.
//
// It exists because the incremental version's head facts (headCloses,
// headTok, bareBrace) are derived from lines[i] and then held constant, and
// its scanner is initialized at gs.offs[i]. Both are exactly the kind of
// thing that works at i=0 and is off by one line everywhere else — starting
// only from the top would never notice.
func TestConsumeGoMatchesRefAtOffset(t *testing.T) {
	for _, src := range consumeGoCorpus {
		lines := strings.Split(src, "\n")
		for i := range lines {
			if strings.TrimSpace(lines[i]) == "" {
				continue // File never calls consumeGo on a blank line
			}
			t.Run(fmt.Sprintf("%q@%d", src, i), func(t *testing.T) {
				gotText, gotEnd, gotErr, wantText, wantEnd, wantErr := runBoth(t, src, i)
				if errKey(gotErr) != errKey(wantErr) {
					t.Fatalf("err: got %v, ref %v", gotErr, wantErr)
				}
				if gotEnd != wantEnd || gotText != wantText {
					t.Errorf("got (%q, %d), ref (%q, %d)", gotText, gotEnd, wantText, wantEnd)
				}
			})
		}
	}
}

// TestConsumeGoLinear is the complexity guard, asserted rather than left to
// a benchmark someone has to remember to read.
//
// It counts the scanner's work directly: goSrc.scanned is the number of
// tokens consumeGo lexed. A quadratic implementation re-lexes the
// accumulated fragment for every line it adds, so 8x the lines costs
// ~64x the tokens; a linear one lexes each token once, ~8x.
//
// This used to time the two runs and allow a 16x ratio. Timing is noise
// under a loaded machine, and it failed once in a full `go test ./...`
// (22x) without consumeGo having changed (N-046). A token count is the
// same on every machine and every run, so the bound can be tight: 9x
// allows for the fixed tokens around the literal and nothing else.
func TestConsumeGoLinear(t *testing.T) {
	work := func(n int) int {
		src := compositeSrc(n)
		gs := newGoSrc(src)
		if _, _, err := gs.consumeGo(strings.Split(src, "\n"), 0); err != nil {
			t.Fatal(err)
		}
		return gs.scanned
	}
	small, large := work(64), work(512)
	if ratio := float64(large) / float64(small); ratio > 9 {
		t.Errorf("8x the lines lexed %.1fx the tokens — consumeGo looks super-linear again "+
			"(64 lines: %d tokens, 512 lines: %d)", ratio, small, large)
	}
}

// compositeSrc builds an n-element composite literal spanning n+2 physical
// lines — one logical line, the shape the quadratic lived on.
func compositeSrc(n int) string {
	var b strings.Builder
	b.WriteString("xs := []int{\n")
	for i := range n {
		fmt.Fprintf(&b, "\t%d,\n", i)
	}
	b.WriteString("}")
	return b.String()
}

// FuzzConsumeGoMatchesRef attacks the equivalence directly. The corpus
// above is what a person thought to write down; this is for what they did
// not — the lexer edge cases around raw strings, comments and unterminated
// literals, which is exactly where lexing the whole source could diverge
// from lexing a truncated prefix.
func FuzzConsumeGoMatchesRef(f *testing.F) {
	for _, src := range consumeGoCorpus {
		f.Add(src)
	}
	// Fragments chosen to be mixed and mangled by the fuzzer.
	for _, extra := range []string{"`", "/*", "*/", "\"", "'", "{}", "()", "[]", ":", ";", "$(", "$(//)", "\\"} {
		f.Add(extra)
	}
	f.Fuzz(func(t *testing.T, src string) {
		lines := strings.Split(src, "\n")
		if strings.TrimSpace(lines[0]) == "" {
			return // File never calls consumeGo on a blank first line
		}
		gotText, gotEnd, gotErr := newGoSrc(src).consumeGo(lines, 0)
		wantText, wantEnd, wantErr := consumeGoRef(lines, 0)
		if errKey(gotErr) != errKey(wantErr) {
			t.Fatalf("err mismatch on %q: got %v, ref %v", src, gotErr, wantErr)
		}
		if gotErr != nil {
			return // both incomplete: text and end are not meaningful
		}
		if gotEnd != wantEnd || gotText != wantText {
			t.Fatalf("mismatch on %q:\n got (%q, %d)\n ref (%q, %d)",
				src, gotText, gotEnd, wantText, wantEnd)
		}
	})
}
