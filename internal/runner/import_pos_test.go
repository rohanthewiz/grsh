package runner

import (
	"bytes"
	"strings"
	"testing"
)

// An import error points at the path that failed, not at the `import (`
// line the whole block used to be collapsed onto (found by N-028's
// position property test, which caught `"nope"` reported at 1:22).
func TestImportErrorIsAtTheFailingPath(t *testing.T) {
	var out bytes.Buffer
	sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
	for _, c := range []struct{ src, want string }{
		{"import (\n\t\"strings\"\n\t\"nope\"\n)\n", "i.grsh:3:2: package nope is not available"},
		{"x := 1\nimport \"nope\"\n", "i.grsh:2:8: package nope is not available"},
		{"import (\n\tm \"nope\"\n)\n", "i.grsh:2:4: package nope is not available"},
	} {
		err := sess.RunSource("i.grsh", c.src)
		if err == nil {
			t.Errorf("%q: want an error", c.src)
			continue
		}
		if got := UserMessage(err); !strings.HasPrefix(got, c.want) {
			t.Errorf("%q:\n got %q\nwant %q", c.src, got, c.want)
		}
	}
	// And a good import still binds.
	if got := evalOut(t, "import (\n\t\"strings\"\n)\nfmt.Println(strings.ToUpper(\"ok\"))\n"); got != "OK\n" {
		t.Errorf("grouped import: got %q", got)
	}
}

// N-043: an error inside a shell line's {expr} is reported at the
// fragment's place in the script, not at column 1 of the fragment.
func TestFragmentErrorsAreAtTheirScriptColumn(t *testing.T) {
	var out bytes.Buffer
	sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out})
	for _, c := range []struct{ src, want string }{
		{"echo hi {nope}\n", "f.grsh:1:10: undefined: nope"},
		{"x := 1\necho a \\\n  b {x + \"s\"}\n", "f.grsh:3:6: "}, // continued line: line AND column
		{"for i := 0; i < 1; i++ {\n\techo {i} {zz}\n}\n", "f.grsh:2:12: undefined: zz"},
		{"echo \"{nope2}\"\n", "f.grsh:1:8: undefined: nope2"}, // inside double quotes
	} {
		out.Reset()
		err := sess.RunSource("f.grsh", c.src)
		got := out.String()
		if err != nil {
			got += UserMessage(err)
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%q:\n got %q\nwant it to contain %q", c.src, got, c.want)
		}
	}
}

// N-044: the classifier's end-of-input errors say where.
func TestIncompleteInputIsPositioned(t *testing.T) {
	sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}})
	for _, c := range []struct{ src, want string }{
		{"x := 1\nfmt.Println(x,\n", "s.grsh:2: incomplete Go statement at end of script"},
		{"echo a\nouter:\n", "s.grsh:2: label outer has no statement after it"},
	} {
		err := sess.RunSource("s.grsh", c.src)
		if err == nil || UserMessage(err) != c.want {
			t.Errorf("%q: got %v, want %q", c.src, err, c.want)
		}
	}
	// Still incomplete as far as the REPL is concerned: it keeps reading.
	if !sess.NeedsMore("outer:\n") {
		t.Error("a trailing label must still ask the REPL for more input")
	}
}
