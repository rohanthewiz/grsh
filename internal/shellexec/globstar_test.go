package shellexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `**` matches across directory levels (N-026), with bash globstar's
// rules: zero or more directories, hidden names skipped, symlinked
// directories not descended (a link cycle must not hang a glob).
func TestGlobStar(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"x.go", "a/y.go", "a/b/c/z.go", "a/n.txt", ".hid/h.go", "a/.dot/d.go"} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("../..", filepath.Join(root, "a/b/loop")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)

	for _, c := range []struct{ pat, want string }{
		{"**/*.go", "a/b/c/z.go a/y.go x.go"},
		{"a/**/*.go", "a/b/c/z.go a/y.go"},
		{"a/**", "a/b a/b/c a/b/c/z.go a/b/loop a/n.txt a/y.go"},
		{"**.go", "x.go"}, // a segment that only contains ** is a plain *
		{"**/c", "a/b/c"},
		{"*/y.go", "a/y.go"}, // no ** at all: filepath.Glob, unchanged
		{"**/.hid/*.go", ".hid/h.go"},
		{"**/*.nomatch", ""},
	} {
		got, err := glob(c.pat)
		if err != nil {
			t.Fatalf("%s: %v", c.pat, err)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%s: got %q, want %q", c.pat, g, c.want)
		}
	}
	abs, _ := glob(filepath.Join(root, "**", "z.go"))
	if len(abs) != 1 || abs[0] != filepath.Join(root, "a/b/c/z.go") {
		t.Errorf("absolute pattern: got %v", abs)
	}
}
