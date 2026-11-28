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
