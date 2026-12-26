package runner

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// TestGoldenTraced runs the golden scripts with a trace, and wants what
// TestGolden wants: being watched changes neither the output nor the status.
// The trace goes to a buffer of its own, since the .want files have both
// streams in them.
func TestGoldenTraced(t *testing.T) {
	scripts, _ := filepath.Glob("../../testdata/scripts/*.grsh")
	if len(scripts) == 0 {
		t.Fatal("no golden scripts")
	}
	for _, script := range scripts {
		script, err := filepath.Abs(script)
		if err != nil {
			t.Fatal(err)
		}
		base := strings.TrimSuffix(script, ".grsh")
		t.Run(filepath.Base(base), func(t *testing.T) {
			t.Chdir(t.TempDir())
			read := func(ext string) string {
				b, _ := os.ReadFile(base + ext)
				return string(b)
			}
			var out, trace bytes.Buffer
			sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out,
				ScriptName: script, ScriptArgs: strings.Fields(read(".args"))})
			sess.st.Trace = journal.NewTrace(&trace)
			err := sess.RunFile(script)
			exit := "0"
			if xe, ok := errors.AsType[shellexec.ExitErr](err); ok {
				exit = strings.TrimPrefix(xe.Error(), "exit ")
			} else if err != nil {
				t.Fatal(UserMessage(err))
			}
			wantExit := strings.TrimSpace(read(".exit"))
			if wantExit == "" {
				wantExit = "0"
			}
			if out.String() != read(".want") || exit != wantExit {
				t.Errorf("exit %s, want %s\n--- got ---\n%s--- want ---\n%s", exit, wantExit, out.String(), read(".want"))
			}
		})
	}
}

// TestXTrace: what is printed, and where to.
func TestXTrace(t *testing.T) {
	for _, tc := range []struct{ name, src, out, err string }{
		{"on and off",
			"echo a\nxtrace(true)\necho b\nxtrace(false)\necho c\n",
			"a\nb\nc\n", "+ echo b\n"},
		{"expanded and quoted",
			"xtrace(true)\nf := \"my file\"\nxs := []string{\"a\", \"b c\"}\necho {f} {xs} $HOME_FOR_TEST '*'\n",
			"my file a b c /h *\n", "+ echo 'my file' a 'b c' /h '*'\n"},
		{"a capture comes before its command",
			"xtrace(true)\necho \"<$(echo in)>\"\nx := $(echo go)\n",
			"<in>\n", "+ echo in\n+ echo '<in>'\n+ echo go\n"},
		{"a chain shows only what runs",
			"xtrace(true)\nfalse && echo no || echo yes | cat\n",
			"yes\n", "+ false\n+ echo yes | cat\n"},
		{"a heredoc has its body",
			"xtrace(true)\nx := \"v\"\nexport V={x}\ncat <<END\n$V and {x}\nEND\n",
			"v and {x}\n", "+ export V=v\n+ cat <<'EOF'\nv and {x}\nEOF\n"},
		{"redirections",
			"xtrace(true)\necho x 2>&1 > 'o ut'\ncat < 'o ut' 2>> e\n",
			"x\n", "+ echo x 2>&1 > 'o ut'\n+ cat < 'o ut' 2>> e\n"},
		{"sh and capture",
			"xtrace(true)\nsh(\"echo s | cat\")\nx := capture(\"echo c\")\n",
			"s\n", "+ echo s | cat\n+ echo c\n"},
		{"a job", "xtrace(true)\ntrue && true &\nwait\n", "", "+ true && true &\n+ wait\n"},
		// The commands of a sourced file go where the file's stderr goes.
		{"a sourced file", "xtrace(true)\nsource lib.grsh 2> log\ncat log\n",
			"in-lib\n+ echo in-lib\n", "+ source lib.grsh 2> log\n+ cat log\n"},
		{"a sourced file can turn it on", "source on.grsh\necho x\n", "x\n", "+ echo x\n"},
		{"Go code is not commands", "xtrace(true)\nfmt.Println(1 + 1)\n", "2\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("HOME_FOR_TEST", "/h")
			for name, src := range map[string]string{"lib.grsh": "echo in-lib\n", "on.grsh": "xtrace(true)\n"} {
				if err := os.WriteFile(name, []byte(src), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var out, errOut bytes.Buffer
			sess := NewSession(Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut})
			if err := sess.RunSource("t.grsh", tc.src); err != nil {
				t.Fatal(UserMessage(err))
			}
			if out.String() != tc.out || errOut.String() != tc.err {
				t.Errorf("stdout %q\n  want %q\nstderr %q\n  want %q", out.String(), tc.out, errOut.String(), tc.err)
			}
		})
	}
}

// TestTracePastesBack runs the trace of a script as a script. It has to do the
// same as the original.
func TestTracePastesBack(t *testing.T) {
	t.Chdir(t.TempDir())
	src := `
dir := "a dir"
mkdir -p {dir}
printf '%s\n' "it's" "tab	here" {"two\nlines"} '$HOME' '{x}' > {dir}/f
A={dir} command sh -c 'echo "$A"' | tr a-z A-Z
for i := 0; i < 3; i++ {
    echo {i} >> {dir}/n
}
cat {dir}/f {dir}/n
cat <<EOF
$(echo nested) \$x
EOF
command sh -c 'echo err >&2' 2>&1
`
	runIt := func(o Options, src string) string {
		var out bytes.Buffer
		o.Stdin, o.Stdout = strings.NewReader(""), &out
		if err := NewSession(o).RunSource("t.grsh", src); err != nil {
			t.Fatalf("%s\n%s", UserMessage(err), src)
		}
		return out.String()
	}
	var trace bytes.Buffer
	want := runIt(Options{Stderr: &trace, XTrace: true}, src)
	if err := os.RemoveAll("a dir"); err != nil {
		t.Fatal(err)
	}
	// The capture's own line is in the trace too, and prints when it is run
	// as a statement. That is the one difference.
	pasted := strings.ReplaceAll("\n"+trace.String(), "\n+ ", "\n")
	pasted = strings.Replace(pasted, "\necho nested\n", "\n", 1)
	if got := runIt(Options{Stderr: &trace}, pasted); got != want {
		t.Errorf("the trace\n%s\nprinted\n%s\nwant\n%s", pasted, got, want)
	}
}
