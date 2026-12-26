package journal_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// noPrograms is a Trace that fails the test for a program that is started.
type noPrograms struct{ t *testing.T }

func (n noPrograms) Begin(step *shellexec.Step) (shellexec.Verdict, error) {
	if journal.StartsProgram(step) {
		n.t.Errorf("it runs %s", step.Line())
	}
	return shellexec.Verdict{}, nil
}
func (noPrograms) End(*shellexec.Step, shellexec.Result) {}

// planned is a plan of the script. What it prints and what the script does are in
// out, in the order in which they came.
type planned struct {
	out, note string
	code      int
	err       error
}

func (w *world) plan(opt journal.PlanOptions, trace shellexec.Recorder) (p planned) {
	w.t.Helper()
	w.t.Setenv("HOME", w.home)
	for _, name := range []string{"PWD", "OLDPWD"} { // put back when the test ends
		w.t.Setenv(name, os.Getenv(name))
	}
	if err := os.Chdir(w.dir); err != nil {
		w.t.Fatal(err)
	}
	var out bytes.Buffer
	sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out, ScriptName: w.script, ScriptArgs: w.args})
	opt.Out = &out
	pl := sess.StartPlan(opt)
	pl.State().Trace = trace
	p.err = sess.RunFile(w.script)
	status := sess.LastStatus()
	if xe, ok := errors.AsType[shellexec.ExitErr](p.err); ok {
		status = xe.Code
	} else if p.err != nil {
		status = 2
	}
	p.note, p.code = pl.Finish(status, p.err)
	p.out = w.plain(out.String())
	return p
}

// TestPlanDoesNothing: of all the scripts there are, a plan starts no program, and
// leaves every file as it was.
func TestPlanDoesNothing(t *testing.T) {
	cwd, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(cwd) })
	var scripts []string
	for _, dir := range []string{"scripts", "resume"} {
		found, _ := filepath.Glob(filepath.Join(cwd, "../../testdata", dir, "*.grsh"))
		scripts = append(scripts, found...)
	}
	if len(scripts) < 20 {
		t.Fatalf("only %d scripts", len(scripts))
	}
	t.Setenv("TMPDIR", t.TempDir())
	for _, script := range scripts {
		t.Run(strings.TrimSuffix(filepath.Base(script), ".grsh"), func(t *testing.T) {
			w := newWorld(t, script)
			before := w.files()
			p := w.plan(journal.PlanOptions{}, noPrograms{t})
			same(t, "files", w.files(), before)
			if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "grsh-plan-*")); len(left) > 0 {
				t.Errorf("left in the temp directory: %q", left)
			}
			if home, _ := os.ReadDir(w.home); len(home) > 0 {
				t.Errorf("in the home directory: %v", home)
			}
			t.Logf("%s%s%v", p.out, p.note, p.err)
		})
	}
}

// TestPlan: what is printed, what is done, and what the script gets to see.
func TestPlan(t *testing.T) {
	const preview = " not done, and taken to succeed.\n"
	for _, tc := range []struct {
		name, src string
		run       []string
		answers   string
		out, note string
		code      int
	}{
		{name: "commands", src: "errexit(true)\nf := \"a b\"\nfalse || touch {f} && ls | wc -l 2> /dev/null\n",
			out: "  s.grsh:3   touch 'a b'\n  s.grsh:3   ls | wc -l 2> /dev/null\n", note: "grsh: this is a preview. 2 steps were" + preview},
		{name: "every one succeeds", src: "errexit(true)\nls nothere\necho $?\nif ok() {\n    println(\"good\")\n}\n",
			out: "  s.grsh:2   ls nothere\n0\ngood\n", note: "grsh: this is a preview. 1 step was" + preview},
		{name: "nothing to do", src: "test -d . && echo yes\nx := $(echo one)\nprintln(x)\nexit 4\n", out: "yes\none\n", code: 4},
		{name: "a heredoc", src: "psql db <<END\nselect 1;\nEND\necho after\n",
			out: "  s.grsh:1   psql db <<'EOF'\n             select 1;\n             EOF\nafter\n", note: "grsh: this is a preview. 1 step was" + preview},
		{name: "builtins that write", src: "echo x > f\n> g\nexport A=1 > h\necho $A > /dev/null\necho {env(\"A\")}\nsource lib.grsh > log\nkill %1\necho no >&2\n",
			out: "  s.grsh:1   echo x > f\n  s.grsh:2   > g\n  s.grsh:3   export A=1 > h\n1\n  s.grsh:6   source lib.grsh > log\n  lib.grsh:2   touch lib\n  s.grsh:7     kill %1\nno\n"},
		{name: "go calls", src: "err := os.Remove(\"lib.grsh\")\nprintln(err == nil, exists(\"lib.grsh\"))\nos.WriteFile(\"f\", \"hi\")\nappendFile(\"s.grsh\", \"x\")\n",
			out: "  s.grsh:1   os.Remove(\"lib.grsh\")\ntrue true\n  s.grsh:3   os.WriteFile(\"f\", \"hi\")\n  s.grsh:4   appendFile(\"s.grsh\", \"x\")\n"},
		{name: "sleep", src: "time.Sleep(time.Hour)\necho on\n", out: "on\n"},
		{name: "jobs", src: "sleep 60 &\necho $! > pid\nkill $!\nwait %1\necho $?\n",
			out: "  s.grsh:1   sleep 60 &\n  s.grsh:2   echo '$!' > pid\n  s.grsh:3   kill '$!'\n0\n"},
		{name: "exec", src: "defer fmt.Println(\"no\")\ndefer os.Remove(\"x\")\nexec ls\ntouch x\n", out: "  s.grsh:3   exec ls\n", note: "grsh: this is a preview. 1 step was" + preview},
		{name: "cleanups", src: "func f() {\n    defer os.Remove(\"x\")\n    touch x\n}\nf()\nls\n", out: "  s.grsh:3   touch x\n  s.grsh:2   os.Remove(\"x\")\n  s.grsh:6   ls\n"},

		{name: "output, not run", src: "x := $(ls -a | head -1)\ntouch {x}\n",
			out:  "  s.grsh:1   ls -a | head -1   # not run, so its output is taken to be '$(ls -a | head -1)'\n  s.grsh:2   touch '$(ls -a | head -1)'\n",
			note: "grsh: this is a preview. 2 steps were" + preview + "  To run what the script needs the output of: --plan-run=head,ls\n"},
		{name: "output, run", src: "x := $(ls -a | grep grsh)\ntouch {x}\ny := $(command ls lib.grsh)\nprintln(x, y)\n", run: []string{"ls", "grep"},
			out:  "  s.grsh:1   ls -a | grep grsh   # ran\n  s.grsh:2   touch lib.grsh\n  s.grsh:3   command ls lib.grsh   # ran (may differ)\nlib.grsh lib.grsh\n",
			note: "grsh: this is a preview. 1 step was" + preview},
		{name: "allowed is for output only", src: "touch x\necho $(touch y > z) $(ls)\n", run: []string{"touch"},
			out:  "  s.grsh:1   touch x\n  s.grsh:2   touch y > z\n  s.grsh:2   ls   # not run, so its output is taken to be '$(ls)'\n$(ls)\n",
			note: "grsh: this is a preview. 3 steps were" + preview + "  To run what the script needs the output of: --plan-run=ls\n"},
		{name: "errors to a file", src: "x := $(ls 2> err)\n", run: []string{"ls"}, out: "  s.grsh:1   ls 2> err   # not run, as it writes to a file, so its output is taken to be '$(ls 2> err)'\n"},
		{name: "asked", src: "x := $(ls lib.grsh)\ny := $(ls lib.grsh | cat)\nz := $(cat lib.grsh)\nprintln(x, y, z)\n", answers: "rg",
			out: "  s.grsh:1   ls lib.grsh   # ran\n  s.grsh:2   ls lib.grsh | cat   # not run, so its output is taken to be '$(ls lib.grsh | cat)'\n" +
				"  s.grsh:3   cat lib.grsh   # not run, so its output is taken to be '$(cat lib.grsh)'\nlib.grsh $(ls lib.grsh | cat) $(cat lib.grsh)\n"},
		{name: "asked, and quit", src: "defer fmt.Println(\"no\")\ndefer os.Remove(\"x\")\ntouch x\nx := $(ls)\ntouch y\n", answers: "q",
			out: "  s.grsh:3   touch x\n", note: "grsh: the plan was ended\ngrsh: this is a preview. 1 step was" + preview, code: 2},

		{name: "a directory to come", src: "errexit(true)\nold := pwd()\ngit clone app\ncd app\nprintln(strings.TrimPrefix(pwd(), old), strings.TrimPrefix($(pwd), old), strings.TrimPrefix(env(\"PWD\"), old))\n" +
			"d, _ := os.Getwd()\na, _ := filepath.Abs(\"x\")\nprintln(strings.TrimPrefix(d, old), strings.TrimPrefix(a, old), exists(\"lib.grsh\"), len(glob(\"*\")))\n" +
			"pushd sub > /dev/null\necho $(pwd) {strings.TrimPrefix(pwd(), old)} > /dev/null\nprintln(strings.TrimPrefix(pwd(), old))\npopd > /dev/null\nprintln(strings.TrimPrefix(env(\"PWD\"), old))\n" +
			"x := $(ls)\nerr := cd(\"../\")\nprintln(err == nil, pwd() == old, env(\"PWD\") == old, exists(\"lib.grsh\"))\ncd -\nprintln(strings.TrimPrefix(pwd(), old))\n", run: []string{"ls"},
			out: "  s.grsh:3   git clone app\n/app /app /app\n/app /app/x false 0\n/app/sub\n/app\n" +
				"  s.grsh:14   ls   # not run, as its directory is not there, so its output is taken to be '$(ls)'\ntrue true true true\nDIR/app\n/app\n"},
		{name: "a directory that is not there", src: "errexit(true)\ncd app\necho no\n", out: "grsh: cd: app: no such file or directory\n", code: 1},

		{name: "a file to come", src: "make > f\ns := readFile(\"f\")\nprintln(s)\n", out: "  s.grsh:1   make > f\n",
			note: "grsh: this is a preview. 1 step was" + preview + "  The script failed. It may have missed something that one of them makes.\n", code: 2},
		{name: "a wait", src: "for !exists(\"up\") {\n    time.Sleep(time.Second)\n}\n",
			note: "grsh: s.grsh:2 has come by 1000 times: time.Sleep(1000000000)\n  The plan ends here. This may be a loop that waits for something that a plan does not do\n", code: 2},
		{name: "no wait", src: "for i := range 1200 {\n    touch {i}\n}\necho end\n", note: "grsh: this is a preview. 1200 steps were" + preview, out: "..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := lab(t, tc.src)
			w.write("lib.grsh", "echo lib\ntouch lib\n")
			before := w.files()
			opt := journal.PlanOptions{Run: tc.run}
			u := &user{t: t, answers: tc.answers}
			if tc.answers != "" {
				opt.Ask = u.ask
			}
			p := w.plan(opt, nil)
			same(t, "files", w.files(), before)
			if tc.out != "..." {
				same(t, "output", p.out, tc.out)
			}
			if tc.note != "" {
				same(t, "note", p.note, tc.note)
			}
			if p.code != tc.code || u.answers != "" {
				t.Errorf("status %d, want %d; %q not asked for", p.code, tc.code, u.answers)
			}
		})
	}
}

// TestPlanAsks: the question names the programs that are new, each one once.
func TestPlanAsks(t *testing.T) {
	w := lab(t, "x := $(ls | cat | cat)\ny := $(ls | sort)\n")
	u := &user{t: t, answers: "rr"}
	w.plan(journal.PlanOptions{Ask: u.ask}, nil)
	want := []string{
		"the script needs the output of\n    s.grsh:1   ls | cat | cat\nrun ls, cat, here and from now on / go on without / quit",
		"the script needs the output of\n    s.grsh:2   ls | sort\nrun sort, here and from now on / go on without / quit",
	}
	if !slices.Equal(u.asked, want) {
		t.Errorf("asked %q", u.asked)
	}
}
