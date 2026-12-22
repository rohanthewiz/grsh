package classify

import (
	"strings"
	"testing"
)

// captureLines are complete one-line Go statements whose capture holds
// text that go/scanner misreads: comment openers, quotes and brackets that
// mean nothing to Go in the way the shell means them (N-067).
//
// `$(//bin/echo x)` is here for BlankCapture's sake. The interior's very
// first bytes are the comment, so it fails if go/scanner ever looks more
// than one character past the '$'.
var captureLines = []string{
	`x := $(curl https://example.com/)`,
	`x := $(ls notes/*.md)`,
	`x := $(ls .//d)`,
	`x := $(//bin/echo x)`,
	`x := $(/*/echo x)`,
	`x := $(echo it\'s)`,
	`x := $(echo \()`,
	`x := $(echo \))`,
	`x := $(echo [)`,
	`x := $(echo {)`,
	`x := $(echo })`,
	"x := $(echo \\`)",
	`x := $(echo ')' "//" '/*')`,
	`x := $(echo $(echo a//b) c//d)`,
	`x := $(echo a//b) + $(echo c/*d)`,
	`x := $()`,
	`x, err := $(curl https://example.com/) // a real comment, with a (`,
	`fmt.Println($(curl https://example.com/), "$(", 1)`,
}

// TestCaptureInteriorIsNotGo: each of captureLines ends on its own line,
// so the shell line after it is still a line of its own.
func TestCaptureInteriorIsNotGo(t *testing.T) {
	for _, ln := range captureLines {
		t.Run(ln, func(t *testing.T) {
			c := New(testPkgs)
			if c.NeedsMore(ln) {
				t.Error("NeedsMore: the prompt would wait on `...`")
			}
			chunks, err := c.File(ln + "\nls -l")
			if err != nil {
				t.Fatal(err)
			}
			if len(chunks) != 2 || chunks[0].Kind != Go || chunks[0].Text != ln || chunks[1].Kind != Shell {
				t.Errorf("want one Go line and one shell line, got %+v", chunks)
			}
			if c.depth != 0 {
				t.Errorf("depth = %d after a line that opens no block", c.depth)
			}
		})
	}
}

// TestCaptureInABlockHeader: the `{` after a capture still opens a block,
// and a brace inside one neither opens nor closes any. trackGoLine lexes
// the line on its own, separately from consumeGo, so this is a second
// place the interior has to be skipped.
func TestCaptureInABlockHeader(t *testing.T) {
	src := strings.Join([]string{
		`if $(ls .//d) != "" {`,
		`	x := $(echo } }) + $(echo {)`,
		`	ls -l`,
		`}`,
		`ls -l`,
	}, "\n")
	c := New(testPkgs)
	if p := c.Pending(src[:strings.IndexByte(src, '\n')]); !p.NeedsMore || p.Depth != 1 {
		t.Errorf("header alone: %+v, want one open block", p)
	}
	chunks, err := c.File(src)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		kind  Kind
		depth int
	}{{Go, 0}, {Go, 1}, {Shell, 1}, {Go, 1}, {Shell, 0}}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks, want %d: %+v", len(chunks), len(want), chunks)
	}
	for i, w := range want {
		if chunks[i].Kind != w.kind || chunks[i].Depth != w.depth {
			t.Errorf("line %d: got %v at depth %d, want %v at depth %d",
				i+1, chunks[i].Kind, chunks[i].Depth, w.kind, w.depth)
		}
	}
}

// TestCaptureDeclaresNothing: words in a capture are the command's, never
// Go declarations. `$(type ls)` used to declare ls, after which
// `ls [a-c]*` was an index expression.
func TestCaptureDeclaresNothing(t *testing.T) {
	for _, first := range []string{
		`p := $(type ls)`,
		`p := $(echo var ls)`,
		`p := $(echo func ls)`,
		`p := $(echo ls := 1)`,
	} {
		chunks, err := New(testPkgs).File(first + "\nls [a-c]*")
		if err != nil {
			t.Errorf("%q: %v", first, err)
			continue
		}
		if last := chunks[len(chunks)-1]; last.Kind != Shell {
			t.Errorf("after %q, `ls [a-c]*` is %v (rule %s), want shell", first, last.Kind, last.Rule)
		}
	}
}

// TestUnclosedCaptureIsLeftAlone pins what BlankCapture does not change: a
// capture that does not close on its line is still an unfinished line, and
// `$(` in a string or a comment is no capture at all.
func TestUnclosedCaptureIsLeftAlone(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want bool // NeedsMore
	}{
		{`x := $(echo hi`, true},
		{`x := $(curl https://example.com/`, true},
		{`x := $(echo 'hi)`, true},
		{`x := "$("`, false},
		{"x := `$(`", false},
		{`x := 1 // $(`, false},
		{`x := 1 /* $( */`, false},
	} {
		if got := New(testPkgs).NeedsMore(tc.src); got != tc.want {
			t.Errorf("NeedsMore(%q) = %v, want %v", tc.src, got, tc.want)
		}
	}
}

func TestBlankCapture(t *testing.T) {
	for _, tc := range []struct {
		src  string
		at   int
		want string // b afterwards
		end  int
		ok   bool
	}{
		{`a $(b//c) d`, 2, `a $(    ) d`, 9, true},
		{`$()`, 0, `$()`, 3, true},
		{`$(é)`, 0, `$(  )`, 5, true}, // bytes, so offsets hold
		{"$(a\n)", 0, "$(a\n)", 0, false},
		{`$(a`, 0, `$(a`, 0, false},
		{`$x`, 0, `$x`, 0, false},
		{`$`, 0, `$`, 0, false},
	} {
		b := []byte(tc.src)
		end, ok := BlankCapture(b, tc.src, tc.at)
		if string(b) != tc.want || end != tc.end || ok != tc.ok {
			t.Errorf("BlankCapture(%q, %d) = %d, %v leaving %q; want %d, %v, %q",
				tc.src, tc.at, end, ok, b, tc.end, tc.ok, tc.want)
		}
	}
}
