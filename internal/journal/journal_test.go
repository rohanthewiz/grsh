package journal_test

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/builtins"
	"github.com/rohanthewiz/grsh/internal/journal"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/stdlibreg"
)

// functions is everything in Go that a script can call, by its name there.
func functions() map[string]any {
	fns := builtins.Make(shellexec.NewState())
	for _, pkg := range stdlibreg.Names() {
		for _, sym := range stdlibreg.Members(pkg) {
			v, ok := stdlibreg.Lookup(pkg, sym)
			if !ok {
				v, _ = stdlibreg.LookupBound(pkg, sym, nil, nil)
			}
			if reflect.ValueOf(v).Kind() == reflect.Func {
				fns[pkg+"."+sym] = v
			}
		}
	}
	return fns
}

// TestEveryFunctionHasAnEffect: a function that is added to the registry, or a
// builtin to the shell, has to be classified, or a resumed run would not know
// whether to do it again. See effects.go.
func TestEveryFunctionHasAnEffect(t *testing.T) {
	fns := functions()
	for name := range fns {
		if journal.EffectOf(name) == "" {
			t.Errorf("%s has no effect class: add it to goEffects in effects.go", name)
		}
	}
	for _, name := range journal.EffectNames() {
		if fns[name] == nil {
			t.Errorf("goEffects has %s, which no script can call", name)
		}
	}
	names := shellexec.BuiltinNames()
	have := map[string]bool{}
	for _, name := range names {
		have[name] = true
		if journal.BuiltinKind(name) == "" {
			t.Errorf("the builtin %s has no kind: add it to builtinKinds in effects.go", name)
		}
	}
	for _, name := range journal.BuiltinKindNames() {
		if !have[name] {
			t.Errorf("builtinKinds has %s, which is not a builtin", name)
		}
	}
}

// record runs src as a script file with a journal, in an empty directory and
// with an empty home. It returns what the script printed and the run read back.
func record(t *testing.T, src string, prepare func(*journal.Journal)) (out string, r *journal.Run, passed []journal.Failure, err error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())
	if err := os.WriteFile("s.grsh", []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf, warn bytes.Buffer
	sess := runner.NewSession(runner.Options{Stdin: strings.NewReader("one\ntwo\n"), Stdout: &buf, Stderr: &buf, ScriptName: "s.grsh"})
	j, serr := sess.StartJournal("s.grsh", nil, journal.Options{Warn: &warn})
	if serr != nil {
		t.Fatal(serr)
	}
	if prepare != nil {
		prepare(j)
	}
	err = sess.RunFile("s.grsh")
	status := sess.LastStatus()
	if xe, ok := errors.AsType[shellexec.ExitErr](err); ok {
		status = xe.Code
	}
	passed = j.Finish(status, err).Passed
	r, rerr := journal.ReadRun(filepath.Join(home, ".grsh_runs"), j.ID())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return buf.String() + warn.String(), r, passed, err
}

// TestGoldenJournaled: a recorded run is the same run. Every golden script
// prints and exits as in TestGolden, and has a journal with no loose ends.
func TestGoldenJournaled(t *testing.T) {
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
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Chdir(t.TempDir())
			read := func(ext string) string {
				b, _ := os.ReadFile(base + ext)
				return string(b)
			}
			args := strings.Fields(read(".args"))
			var out, warn bytes.Buffer
			sess := runner.NewSession(runner.Options{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &out,
				ScriptName: script, ScriptArgs: args})
			j, err := sess.StartJournal(script, args, journal.Options{Warn: &warn})
			if err != nil {
				t.Fatal(err)
			}
			err = sess.RunFile(script)
			status := 0
			if xe, ok := errors.AsType[shellexec.ExitErr](err); ok {
				status = xe.Code
			} else if err != nil {
				t.Fatal(runner.UserMessage(err))
			}
			wantExit := cmp.Or(strings.TrimSpace(read(".exit")), "0")
			if out.String() != read(".want") || strconv.Itoa(status) != wantExit {
				t.Errorf("exit %d, want %s\n--- got ---\n%s--- want ---\n%s", status, wantExit, out.String(), read(".want"))
			}
			j.Finish(status, err)
			if warn.Len() > 0 {
				t.Errorf("the journal had something to say: %s", warn.String())
			}
			r, err := journal.ReadRun(filepath.Join(home, ".grsh_runs"), j.ID())
			if err != nil {
				t.Fatal(err)
			}
			if r.Status != status || r.Ended.IsZero() || r.Stopped != "" {
				t.Errorf("the run is recorded as %s, status %d, stopped %q", r.State, r.Status, r.Stopped)
			}
			for i, e := range r.Events {
				if e.Ended.IsZero() && e.Kind != "job" { // a job may outlive the script
					t.Errorf("line %d has no end: %s", e.Loc.Line, e.Text)
				}
				if e.Seq != int64(i+1) {
					t.Fatalf("event %d has the number %d", i+1, e.Seq)
				}
			}
		})
	}
}

// TestEvents: what is recorded, and in which order. A line is the kind, the
// line in the script, the status and the text, with the output in <> if any.
func TestEvents(t *testing.T) {
	src := `line, more := readLine()
x := $(command printf hi)
if exists("s.grsh") {
    ls s.grsh | wc -c > n
}
a, err := $(echo in; false)
writeFile("f", "text")
rerr := os.Remove("nothere")
touch a.txt b.txt; echo *.txt none* > /dev/null
sleep 0.01 &
wait
cd /
[ $? = 0 ] && command true
s := sh("command true")
echo {line} > /dev/null
`
	_, r, _, err := record(t, src, nil)
	if err != nil {
		t.Fatal(runner.UserMessage(err))
	}
	var got []string
	for _, e := range r.Events {
		s := fmt.Sprintf("%s %d %d %s", e.Kind, e.Loc.Line, e.Status, e.Text)
		if len(e.Out) > 0 && e.Kind != "observe" && e.Kind != "act" {
			s += fmt.Sprintf(" <%s>", e.Out)
		}
		got = append(got, s)
		if filepath.Base(e.Loc.File) != "s.grsh" || e.Fingerprint == "" || e.Ended.IsZero() {
			t.Errorf("incomplete: %+v", e)
		}
	}
	want := []string{
		`observe 1 0 readLine()`,
		`run 2 0 command printf hi <hi>`,
		`observe 3 0 exists("s.grsh")`,
		`run 4 0 ls s.grsh | wc -c > n`,
		"quick 6 0 echo in <in\n>",
		`quick 6 1 false`,
		`act 7 0 writeFile("f", "text")`,
		`act 8 1 os.Remove("nothere")`,
		`run 9 0 touch a.txt b.txt`,
		`observe 9 0 glob '*.txt'`,
		`observe 9 0 glob 'none*'`,
		`quick 9 0 echo a.txt b.txt 'none*' > /dev/null`,
		`job 10 0 sleep 0.01 &`,
		`shell 11 0 wait`,
		`shell 12 0 cd /`,
		`quick 13 0 '[' 0 = 0 ']'`,
		`run 13 0 command true`,
		`run 14 0 command true`,
		`quick 15 0 echo one > /dev/null`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("--- got ---\n%s\n--- want ---\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestFingerprint: it stands for the words and the directory, and not for the
// line, so that an edit elsewhere in the script leaves it alone.
func TestFingerprint(t *testing.T) {
	_, r, _, _ := record(t, "command true a\n\ncommand true a\ncommand true b\ncommand true a > f\ncd /\ncommand true a\n", nil)
	var fp []string
	for _, e := range r.Events {
		fp = append(fp, e.Fingerprint)
	}
	if len(fp) != 6 || fp[0] != fp[1] {
		t.Fatalf("the same command twice: %q", fp)
	}
	for _, i := range []int{2, 3, 5} { // other words, a redirection, elsewhere
		if fp[i] == fp[0] {
			t.Errorf("%q has the fingerprint of %q", r.Events[i].Text, r.Events[0].Text)
		}
	}
}

// TestPassedOver: which failures are listed at the end. Those are the ones that
// nothing in the script can have noticed.
func TestPassedOver(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"alone", "false\necho a", "1"},
		{"in a pipeline", "true | command false\necho a", "1"},
		{"at the end of a chain", "true && false\necho a", "1"},
		{"a Go condition", "false\nif !ok() {\n    echo a\n}\necho b", ""},
		{"status()", "false\ns := status()\necho {s}", ""},
		{"$?", "false\necho $?", ""},
		{"read too late", "false\ntrue\necho $?", "1"},
		{"with ||", "false || true\necho a", ""},
		{"before &&", "false && true\necho a", ""},
		{"negated by a chain", "false || false || true\necho a", ""},
		{"captured", "x, err := $(false)\necho {x} {err}", ""},
		{"sh", "s := sh(\"false\")\necho {s}", ""},
		{"a job", "false &\nwait\necho a", ""},
		{"the last command", "echo a\nfalse", ""},
		{"before the last", "false\nfalse", "1"},
		{"exit", "false\nexit 3", "1"},
		{"a bare exit", "false\nexit", ""},
		{"errexit", "errexit(true)\nfalse\necho a", ""},
		{"in a function", "func f() {\n    false\n    echo a\n}\nf()\necho b", "2"},
		{"in a sourced file", "echo false > lib.grsh\nsource lib.grsh\necho a", "1"},
		{"a source that was looked at", "echo false > lib.grsh\nsource lib.grsh\nif !ok() {\n    echo a\n}\necho b", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, passed, err := record(t, tc.src+"\n", nil)
			if _, isExit := errors.AsType[shellexec.ExitErr](err); err != nil && !isExit {
				t.Fatal(runner.UserMessage(err))
			}
			var got []string
			for _, f := range passed {
				got = append(got, strconv.Itoa(f.Loc.Line))
			}
			if s := strings.Join(got, " "); s != tc.want {
				t.Errorf("passed over on lines %q, want %q", s, tc.want)
			}
		})
	}
}

// TestBigOutput: more than fits a row is kept in a file, and comes back whole.
func TestBigOutput(t *testing.T) {
	out, r, _, err := record(t, "x := $(command head -c 200000 /dev/zero)\necho {len(x)}\n", nil)
	if err != nil || out != "200000\n" {
		t.Fatal(out, err)
	}
	if n := len(r.Events[0].Out); n != 200000 {
		t.Errorf("%d bytes came back", n)
	}
}

// TestJournalFull: a run that outgrows the memory it may take goes on without
// the journal, which says so, there and in the run.
func TestJournalFull(t *testing.T) {
	src := "command true\nsource lib.grsh\necho end\n"
	out, r, _, err := record(t, "echo 'for i := 0; i < 50; i++ {' > lib.grsh\necho '[ a = a ]' >> lib.grsh\necho '}' >> lib.grsh\n"+src,
		func(j *journal.Journal) { j.SetLimit(60_000) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "end\n") || strings.Count(out, "stopped recording") != 1 {
		t.Errorf("got %q", out)
	}
	if n := len(r.Events); r.Stopped == "" || r.State != "ok" || n < 10 || n > 25 {
		t.Errorf("%d events, %s, stopped: %q", n, r.State, r.Stopped)
	}
}

// TestJournalBroken: a journal that cannot be written, not even to say so, is
// not taken for that of a crash. Commands have run that it knows nothing of.
func TestJournalBroken(t *testing.T) {
	out, r, _, err := record(t, "command true\necho a\nx := $(echo b)\necho {x}\n", (*journal.Journal).Break)
	if err != nil || !strings.HasPrefix(out, "a\nb\n") || strings.Count(out, "stopped recording") != 1 {
		t.Errorf("got %q, %v", out, err)
	}
	if r.State != "unknown" || r.Stopped == "" || len(r.Events) != 0 {
		t.Errorf("%s, stopped: %q, %d events", r.State, r.Stopped, len(r.Events))
	}
}

// TestCodec: what a function returned comes back the same.
func TestCodec(t *testing.T) {
	now := time.Now()
	vals := []reflect.Value{}
	for _, v := range []any{now, "not \xff UTF-8\x00", []string{"a", "b\xfe"}, []byte{0, 1, 255}, true, 42, 3 * time.Second} {
		vals = append(vals, reflect.ValueOf(v))
	}
	failure, none := errors.New("no such file"), error(nil)
	vals = append(vals, reflect.ValueOf(&failure).Elem(), reflect.ValueOf(&none).Elem())
	var types []reflect.Type
	for _, v := range vals {
		types = append(types, v.Type())
	}
	b, err := journal.Encode(vals)
	if err != nil {
		t.Fatal(err)
	}
	got, err := journal.Decode(reflect.FuncOf(nil, types, false), b)
	if err != nil {
		t.Fatal(err)
	}
	if g := got[0].Interface().(time.Time); !g.Equal(now) || g.Format(time.RFC1123) != now.Format(time.RFC1123) {
		t.Errorf("the time came back as %v, not %v", g, now)
	}
	for i := 1; i < len(vals)-2; i++ {
		if !reflect.DeepEqual(got[i].Interface(), vals[i].Interface()) {
			t.Errorf("%#v came back as %#v", vals[i], got[i])
		}
	}
	if g, _ := got[len(got)-2].Interface().(error); g == nil || g.Error() != "no such file" {
		t.Errorf("the error came back as %v", g)
	}
	if !got[len(got)-1].IsNil() {
		t.Error("a nil error came back as one")
	}

	// And every function whose result is recorded returns what can be.
	for name, fn := range functions() {
		if c := journal.EffectOf(name); c != "observe" && c != "act" {
			continue
		}
		ft := reflect.TypeOf(fn)
		var zeros []reflect.Value
		for i := range ft.NumOut() {
			zeros = append(zeros, reflect.New(ft.Out(i)).Elem())
		}
		b, err := journal.Encode(zeros)
		if err == nil {
			_, err = journal.Decode(ft, b)
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestPrune: a run goes when it is over and has keepRuns newer ones. One that
// is going on stays, and so does one that crashed.
func TestPrune(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".grsh_runs")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.Local)
	bare := func(name string, age int) *os.File {
		dir, lock, err := journal.NewRunDir(root, name, start.Add(time.Duration(age)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		db, err := journal.CreateDB(dir)
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
		return lock
	}
	bare("crashed.grsh", 0).Close()
	defer bare("alive.grsh", 1).Close()
	var first string
	for i := range journal.KeepRuns + 1 { // all newer than the two
		j, err := journal.Start(shellexec.NewState(), "done.grsh", nil, journal.Options{Warn: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = j.ID()
		}
		j.Finish(0, nil)
	}
	ids, err := journal.RunIDs(root)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(ids, " ")
	if len(ids) != journal.KeepRuns+2 || !strings.Contains(all, "crashed") || !strings.Contains(all, "alive") || slices.Contains(ids, first) {
		t.Errorf("%d runs are left, the oldest %s among them: %v\n%s", len(ids), first, slices.Contains(ids, first), all)
	}
	// Runs of one second are in the order they were made, and not by name.
	if ids[0] == first || !strings.Contains(ids[len(ids)-1], "crashed") {
		t.Errorf("out of order: %s", all)
	}
}
