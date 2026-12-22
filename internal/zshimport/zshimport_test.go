package zshimport

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/runner"
)

func TestTranslate(t *testing.T) {
	src := `# my zshrc
export EDITOR=vim
alias gs='git status'
alias weird='ls | wc -l'
alias -g G='| grep'
setopt AUTO_CD
bindkey -e
PATH=$HOME/bin:$PATH
path+=(/opt/tools/bin)
FOO=bar
source $ZSH/oh-my-zsh.sh
eval "$(starship init zsh)"
greet() {
  echo "hi $1"
}
if [[ -d ~/x ]]; then
  export HAS_X=1
fi
mkdir -p ~/scratch
`
	r := Translate(src)
	out := r.Output

	active := []string{
		"export EDITOR=vim",
		"alias gs='git status'",
		"export PATH=$HOME/bin:$PATH",
		`export PATH="$PATH:/opt/tools/bin"`,
		"mkdir -p ~/scratch",
	}
	for _, want := range active {
		if !hasActiveLine(out, want) {
			t.Errorf("missing active line %q in:\n%s", want, out)
		}
	}

	commented := []string{
		"alias weird=", "alias -g", "setopt", "bindkey",
		"source $ZSH", "eval ", "greet()", "if [[", "FOO=bar",
	}
	for _, frag := range commented {
		if hasActiveLine(out, frag) {
			t.Errorf("zsh-specific line %q leaked as active in:\n%s", frag, out)
		}
		if !strings.Contains(out, frag) {
			t.Errorf("line %q was dropped entirely (should be preserved as a comment)", frag)
		}
	}

	if r.Todos < 2 { // function + eval at minimum
		t.Errorf("Todos = %d, want >= 2", r.Todos)
	}
	if !strings.Contains(out, "port function \"greet\"") {
		t.Errorf("function porting hint missing:\n%s", out)
	}
}

// hasActiveLine reports whether out contains a non-comment line that
// contains frag.
func hasActiveLine(out, frag string) bool {
	for _, ln := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(ln, frag) {
			return true
		}
	}
	return false
}

// TestTranslatedFileRuns: grsh parses a script before it runs any of it, so
// one active line it cannot parse disabled the whole file (N-078). Each line
// here used to be kept. The file has to run without a word, and the lines
// around the bad ones have to take effect.
func TestTranslatedFileRuns(t *testing.T) {
	refused := []string{
		"export PAGER=${PAGER:-less}",
		"export DAY=`date`",
		"export N=$((1+2))",
		"[[ -f ~/.extra ]] && source ~/.extra",
		"[ -f ~/.fzf.zsh ] && source ~/.fzf.zsh",
		"(( COLUMNS > 80 )) && export WIDE=1",
		"(cd ~ && ls)",
		"[ -n \"$TTY\" ] && GPG_TTY=$TTY",
		"export -U PATH",
		"export DIRS=(a b)",
		`export LESS="-R {x}"`,
		`alias dps="docker ps --format {{.Names}}"`,
		"command -v fzf >/dev/null && export HAS_FZF=1",
		"umask 022",
		"ulimit -n 4096",
		"noglob true",
		"export V=$(print -P x)",
		"fpath+=(~/.zfunc)",
	}
	multi := `plugins=(
  touch-me
  no-such-plugin # it's fine
)
export OPTS='--height 40%
  --layout=reverse
  --border'
true &&
  export AFTER_AND=1
mkdir -p one \
  two
[[ -d ~/x ]] && {
  touch leaked
}
`
	src := "export BEFORE=1\n" + strings.Join(refused, "\n") + "\n" + multi + "export LAST=1\n"
	r := Translate(src)

	for _, line := range refused {
		if hasActiveLine(r.Output, line) {
			t.Errorf("kept active: %s", line)
		}
		if !strings.Contains(r.Output, "[zsh ") || !strings.Contains(r.Output, "] "+line) {
			t.Errorf("not preserved as a comment: %s", line)
		}
	}
	// grsh has no quoted text that runs over a line's end in a command, so
	// OPTS goes too, and its middle line must not stay behind.
	for _, frag := range []string{"touch-me", "no-such-plugin", "touch leaked", "--layout=reverse"} {
		if hasActiveLine(r.Output, frag) {
			t.Errorf("part of a longer line became a command: %s", frag)
		}
	}

	dir := t.TempDir()
	t.Chdir(dir)
	for _, name := range []string{"BEFORE", "AFTER_AND", "LAST"} {
		t.Setenv(name, "") // so that the test's own environment is put back
	}
	rc := filepath.Join(dir, ".grshrc")
	if err := os.WriteFile(rc, []byte(r.Output), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sess := runner.NewSession(runner.Options{Stdout: &out, Stderr: &out, ScriptName: "init"})
	if err := sess.RunFile(rc); err != nil {
		t.Fatalf("the file does not run: %s\n%s", runner.UserMessage(err), r.Output)
	}
	if out.Len() != 0 {
		t.Errorf("starting the shell would print:\n%s", out.String())
	}
	if err := sess.Eval(`fmt.Print(env("BEFORE") + env("AFTER_AND") + env("LAST"), exists("one"), exists("two"))`); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "111true true"; got != want {
		t.Errorf("the kept lines had the effect %q, want %q\n%s", got, want, r.Output)
	}
}

// TestLogicalEnd: where a line that something is open on stops.
func TestLogicalEnd(t *testing.T) {
	for _, tc := range []struct {
		src  string
		want int
	}{
		{"echo one\necho two", 0},
		{"a=(\n  b\n)\necho", 2},
		{"echo 'a\nb'\necho", 1},
		{"echo a \\\nb\necho", 1},
		{"a &&\nb ||\nc |\nd\necho", 3},
		{"a && # why it's here\nb\necho", 1},
		{"echo '\\'\necho", 0},
		{"echo \"it's\"\necho", 0},
		{"echo $# ${#x}\necho", 0},
		{"echo never 'closed\necho\necho", 0},
	} {
		if got := logicalEnd(strings.Split(tc.src, "\n"), 0); got != tc.want {
			t.Errorf("logicalEnd(%q) = %d, want %d", tc.src, got, tc.want)
		}
	}
}
