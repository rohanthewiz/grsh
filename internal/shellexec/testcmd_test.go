package shellexec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTestBuiltinGrammar pins test's argument-count rules and expression
// grammar against bash's answers (each checked with bash).
func TestTestBuiltinGrammar(t *testing.T) {
	for _, c := range []struct {
		line   string
		status int
	}{
		// 0 and 1 arguments: a string test, whatever the string
		{"[ ]", 1},
		{"test", 1},
		{"[ -n ]", 0},
		{"[ ! ]", 0},
		{"[ = ]", 0},
		{"[ -x ]", 0},
		{"[ '' ]", 1},
		{"test a", 0},
		// 2: ! X and unary operators
		{"[ -z '' ]", 0},
		{"[ -z a ]", 1},
		{"[ -n a ]", 0},
		{"[ ! '' ]", 0},
		// 3: binary operators first
		{"[ a = a ]", 0},
		{"[ a == a ]", 0},
		{"[ a != b ]", 0},
		{"[ a '<' b ]", 0},
		{"[ B '<' a ]", 0}, // byte order: upper case sorts first
		{"[ b '>' a ]", 0},
		{"[ ! = x ]", 1},
		{"[ ! = ! ]", 0},
		{"[ a -a b ]", 0},
		{"[ a -a '' ]", 1},
		{"[ '' -o b ]", 0},
		{"[ ! -a f ]", 0}, // "!" -a "f": both non-empty
		{"[ ! a = a ]", 1},
		{"[ '(' a ')' ]", 0},
		// integers
		{"[ 1 -eq 1 ]", 0},
		{"[ 10 -lt 9 ]", 1},
		{"[ ' 1 ' -eq 1 ]", 0},
		{"[ -1 -lt 0 ]", 0},
		{"[ +1 -eq 1 ]", 0},
		{"[ 007 -eq 7 ]", 0},
		{"[ 3 -ge 3 ]", 0},
		{"[ 3 -le 2 ]", 1},
		{"[ 3 -ne 2 ]", 0},
		{"[ 3 -gt 2 ]", 0},
		// 4 and more: the grammar, -a over -o, ! and parentheses
		{"[ '(' a = a ')' ]", 0},
		{"[ ! '(' a = b ')' ]", 0},
		{"[ 3 -ge 3 -a 2 -le 1 -o x = x ]", 0},
		{"[ x = y -o a = a -a b = c ]", 1},
		{"[ ! ! ! a = b ]", 0},
		{"test 1 -eq 1 -a '(' a != b -o -z x ')'", 0},
	} {
		got, s := runLine(t, NewState(), c.line)
		if s != c.status || got != "" {
			t.Errorf("%s: status %d (output %q), want %d", c.line, s, got, c.status)
		}
	}
}

// TestTestBuiltinErrors: a malformed expression is status 2 with bash's
// wording, never a quiet true or false.
func TestTestBuiltinErrors(t *testing.T) {
	for _, c := range []struct{ line, msg string }{
		{"[ a = ]", "grsh: [: a: unary operator expected"},
		{"[ -q a ]", "[: -q: unary operator expected"},
		{"[ abc -eq 1 ]", "[: abc: integer expression expected"},
		{"[ 0x10 -eq 16 ]", "0x10: integer expression expected"},
		{"[ 99999999999999999999 -eq 1 ]", "integer expression expected"},
		{"[ 1 -eq ]", "[: 1: unary operator expected"},
		{"[ a b c ]", "[: b: binary operator expected"},
		{"[ a b c d e ]", "[: too many arguments"},
		{"[ -f f", "[: missing `]'"},
		{"[ 1 -eq 1 ] extra", "[: missing `]'"},
		{"test -f f ]", "test: f: binary operator expected"},
		{"[ '(' a = a ]", "[: `)' expected, found ]"},
		{"test '(' a = a", "test: `)' expected"},
		{"[ '(' a = a b ')' ]", "`)' expected, found b"},
		{"[ 1 -eq 1 -a ]", "[: argument expected"},
		{"[ a -eq b -o 1 -eq 1 ]", "a: integer expression expected"},
		{"[ -v x ]", "-v: not supported: variables are Go"},
		{"[ -o errexit ]", "-o: shell options are not supported"},
	} {
		_, errOut, s := runLineSplit(t, NewState(), c.line)
		if s != 2 || !strings.Contains(errOut, c.msg) {
			t.Errorf("%s: status %d, stderr %q; want 2 and %q", c.line, s, errOut, c.msg)
		}
	}
}

// TestTestBuiltinFiles covers the file operators on a fixture tree.
func TestTestBuiltinFiles(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile("full", []byte("x\n"), 0o755))
	must(os.WriteFile("empty", nil, 0o600))
	must(os.WriteFile("old", nil, 0o644))
	must(os.Mkdir("d", 0o755))
	must(os.Symlink("full", "lnk"))
	must(os.Symlink("nowhere", "dangling"))
	past := time.Now().Add(-time.Hour)
	must(os.Chtimes("old", past, past))

	for _, c := range []struct {
		line   string
		status int
	}{
		{"[ -e full ]", 0},
		{"[ -a full ]", 0},
		{"[ -e nope ]", 1},
		{"[ -f full ]", 0},
		{"[ -f d ]", 1},
		{"[ -d d ]", 0},
		{"[ -d full ]", 1},
		{"[ -s full ]", 0},
		{"[ -s empty ]", 1},
		{"[ -L lnk ]", 0},
		{"[ -h lnk ]", 0},
		{"[ -L full ]", 1},
		{"[ -f lnk ]", 0},      // stat follows the link
		{"[ -e dangling ]", 1}, // ...to nothing
		{"[ -L dangling ]", 0},
		{"[ -x full ]", 0},
		{"[ -x empty ]", 1},
		{"[ -r empty ]", 0},
		{"[ -w empty ]", 0},
		{"[ -O full ]", 0},
		{"[ -G full ]", 0},
		{"[ -c /dev/null ]", 0},
		{"[ -b /dev/null ]", 1},
		{"[ -p full ]", 1},
		{"[ -S full ]", 1},
		{"[ -u full ]", 1},
		{"[ -g full ]", 1},
		{"[ -k full ]", 1},
		{"[ -f '' ]", 1},
		{"[ full -nt old ]", 0},
		{"[ old -nt full ]", 1},
		{"[ full -nt nope ]", 0}, // an existing file is newer than a missing one
		{"[ nope -ot full ]", 0},
		{"[ old -ot full ]", 0},
		{"[ full -ef lnk ]", 0},
		{"[ full -ef empty ]", 1},
		{"[ nope -ef nope ]", 1},
		{"[ -f full -a -d d ]", 0},
		{"[ -f full -a ! -d d ]", 1},
		{"[ -f nope -o -d d ]", 0},
		{"[ '(' -f nope -o -d d ')' -a a = b ]", 1},
		{"test -d d", 0},
	} {
		if _, s := runLine(t, NewState(), c.line); s != c.status {
			t.Errorf("%s: status %d, want %d", c.line, s, c.status)
		}
	}

	// A path with a space, through a Go expression: the shapes a script
	// actually writes.
	must(os.WriteFile(filepath.Join(dir, "a b"), []byte("x"), 0o644))
	if _, s := runLine(t, NewState(), `[ -f "a b" ] && [ ! -d "a b" ]`); s != 0 {
		t.Errorf(`[ -f "a b" ]: status %d`, s)
	}
}

// TestTestBuiltinTerminal: -t asks about the builtin's own descriptors,
// which in a test (and in a $(...) capture) are buffers.
func TestTestBuiltinTerminal(t *testing.T) {
	for _, line := range []string{"[ -t 0 ]", "[ -t 1 ]", "[ -t 2 ]", "[ -t x ]", "[ -t -1 ]"} {
		if _, s := runLine(t, NewState(), line); s != 1 {
			t.Errorf("%s: status %d, want 1", line, s)
		}
	}
	if _, s := runLine(t, NewState(), "[ -t ]"); s != 0 {
		t.Errorf("[ -t ]: a one-argument string test, status %d", s)
	}
}
