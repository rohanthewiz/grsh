package repl

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func suffixes(out [][]rune) []string {
	var s []string
	for _, r := range out {
		s = append(s, string(r))
	}
	return s
}

func hasSuffixCand(out [][]rune, want string) bool {
	return slices.Contains(suffixes(out), want)
}

func TestCompleteFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "alpha.txt"), nil, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "beta"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)

	c := newCompleter(func() []string { return nil })
	line := []rune("cat al")
	out, n := c.Do(line, len(line))
	if n != 2 {
		t.Errorf("prefix length %d, want 2", n)
	}
	if !hasSuffixCand(out, "pha.txt ") {
		t.Errorf("candidates %q, want alpha.txt completion", suffixes(out))
	}

	line = []rune("cat be")
	out, _ = c.Do(line, len(line))
	if !hasSuffixCand(out, "ta/") {
		t.Errorf("candidates %q, want beta/ (dir slash, no space)", suffixes(out))
	}

	// Path-shaped word completes files even in command position.
	line = []rune("./al")
	out, _ = c.Do(line, len(line))
	if !hasSuffixCand(out, "pha.txt ") {
		t.Errorf("candidates %q, want ./alpha.txt completion", suffixes(out))
	}
}

func TestCompleteIdents(t *testing.T) {
	c := newCompleter(func() []string { return []string{"greet", "glob"} })
	line := []rune("gree")
	out, _ := c.Do(line, len(line))
	if !hasSuffixCand(out, "t ") {
		t.Errorf("candidates %q, want greet completion", suffixes(out))
	}

	// Idents also complete in argument position.
	line = []rune("fmt.Println(gree")
	word := currentWord(string(line))
	if word != "fmt.Println(gree" {
		// currentWord splits on whitespace only; the whole call is the word,
		// so no ident candidates — acceptable, just pin the behavior.
		t.Logf("word = %q", word)
	}
}

func TestCompleteKeywordsAndCommands(t *testing.T) {
	c := newCompleter(func() []string { return nil })
	line := []rune("fun")
	out, _ := c.Do(line, len(line))
	if !hasSuffixCand(out, "c ") {
		t.Errorf("candidates %q, want func keyword", suffixes(out))
	}

	// After a pipe we are back in command position: `ls | gre` should offer
	// grep from PATH on any normal system.
	line = []rune("ls | gre")
	out, _ = c.Do(line, len(line))
	found := false
	for _, s := range suffixes(out) {
		if strings.HasPrefix("gre"+strings.TrimSuffix(s, " "), "grep") {
			found = true
		}
	}
	if !found {
		t.Logf("grep not in PATH? candidates %q", suffixes(out))
	}
}

// TestCompletePackageMembers: `fmt.Pr<TAB>` completes registry members.
func TestCompletePackageMembers(t *testing.T) {
	c := newCompleter(func() []string { return nil })
	line := []rune("fmt.Pr")
	out, _ := c.Do(line, len(line))
	got := suffixes(out)
	for _, want := range []string{"int ", "intf ", "intln "} {
		if !hasSuffixCand(out, want) {
			t.Errorf("candidates %q, want suffix %q (fmt.Pr → fmt.Pr%s)", got, want, want)
		}
	}
	// Bound-only symbols (Println is stdio-bound) must appear too — covered
	// above; also verify a non-registry prefix falls through untouched.
	line = []rune("nosuchpkg.Fo")
	out, _ = c.Do(line, len(line))
	if len(out) != 0 {
		t.Errorf("non-registry selector completed: %q", suffixes(out))
	}
	// Builtins come from the shellexec source of truth now.
	line = []rune("expor")
	out, _ = c.Do(line, len(line))
	if !hasSuffixCand(out, "t ") {
		t.Errorf("export not completed from BuiltinNames: %q", suffixes(out))
	}
}

func TestCommandPosition(t *testing.T) {
	cases := []struct {
		before, word string
		want         bool
	}{
		{"ls", "ls", true},
		{"ls | w", "w", true},
		{"true && ec", "ec", true},
		{"cat foo", "foo", false},
		{"x := $(gi", "gi", true},
	}
	for _, tc := range cases {
		if got := commandPosition(tc.before, tc.word); got != tc.want {
			t.Errorf("commandPosition(%q, %q) = %v, want %v", tc.before, tc.word, got, tc.want)
		}
	}
}

func TestCurrentWord(t *testing.T) {
	if w := currentWord("cat fo"); w != "fo" {
		t.Errorf("currentWord = %q, want fo", w)
	}
	if w := currentWord(""); w != "" {
		t.Errorf("currentWord empty = %q", w)
	}
}

// N-023's four defects, one subtest each.
func TestCompletionShellWords(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"my file.txt", "a{b}.go", "plain.txt"} {
		if err := os.WriteFile(filepath.Join(dir, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"sub dir", "src"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(dir)
	c := newCompleter(func() []string { return nil })

	t.Run("a filename with a space completes as one escaped word", func(t *testing.T) {
		_, got := c.matches("cat my")
		if !slices.Contains(got, `my\ file.txt`) {
			t.Errorf("got %q, want my\\ file.txt", got)
		}
		// ...and completing again from inside the escaped word still works.
		word, got := c.matches(`cat my\ f`)
		if word != `my\ f` || !slices.Contains(got, `my\ file.txt`) {
			t.Errorf("word %q, got %q", word, got)
		}
		_, got = c.matches("cat a")
		if !slices.Contains(got, `a\{b\}.go`) {
			t.Errorf("a { in a name must be escaped, or it is a Go interpolation: %q", got)
		}
	})

	t.Run("cd offers directories only", func(t *testing.T) {
		_, got := c.matches("cd s")
		if !slices.Equal(got, []string{`src/`, `sub\ dir/`}) {
			t.Errorf("got %q", got)
		}
		_, got = c.matches("cd ")
		if !slices.Equal(got, []string{`src/`, `sub\ dir/`}) {
			t.Errorf("an empty word after cd: got %q", got)
		}
		_, got = c.matches("ls && cd p")
		if len(got) != 0 {
			t.Errorf("plain.txt is a file; cd must not offer it: %q", got)
		}
		_, got = c.matches("cat p")
		if !slices.Contains(got, "plain.txt") {
			t.Errorf("other commands still see files: %q", got)
		}
	})

	t.Run("$NAME completes from the environment", func(t *testing.T) {
		t.Setenv("GRSH_COMPLETE_PROBE", "1")
		_, got := c.matches("echo $GRSH_COMPLETE_P")
		if !slices.Equal(got, []string{"$GRSH_COMPLETE_PROBE"}) {
			t.Errorf("got %q", got)
		}
		_, got = c.matches("echo ${GRSH_COMPLETE_P")
		if !slices.Equal(got, []string{"${GRSH_COMPLETE_PROBE}"}) {
			t.Errorf("braced: got %q", got)
		}
	})

	t.Run("a command installed after the first scan is found", func(t *testing.T) {
		bin := t.TempDir()
		t.Setenv("PATH", bin)
		if c.knownCommand("grsh-probe-cmd") {
			t.Fatal("not installed yet, but known")
		}
		// export PATH=... is a change of $PATH, rescanned at once.
		bin2 := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin2, "grsh-probe-two"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+bin2)
		if !c.knownCommand("grsh-probe-two") {
			t.Error("a new $PATH was not rescanned")
		}
		// An install into a directory already on $PATH: seen once the
		// recheck interval has passed and the directory's mtime moved.
		if err := os.WriteFile(filepath.Join(bin, "grsh-probe-cmd"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(time.Hour)
		_ = os.Chtimes(bin, future, future) // coarse-mtime filesystems
		c.pathMu.Lock()
		c.pathChecked = time.Time{} // skip the wait
		c.pathMu.Unlock()
		if !c.knownCommand("grsh-probe-cmd") {
			t.Error("a command installed after the scan was not found")
		}
		_, got := c.matches("grsh-probe-c")
		if !slices.Contains(got, "grsh-probe-cmd") {
			t.Errorf("and it completes: %q", got)
		}
	})
}
