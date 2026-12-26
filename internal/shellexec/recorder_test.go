package shellexec

import (
	"bytes"
	"fmt"
	"io"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellparse"
)

// fakeRecorder keeps what it is asked, and answers from skip: a step whose
// first word is a key gets that verdict.
type fakeRecorder struct {
	mu   sync.Mutex // End comes from job goroutines
	log  []string
	skip map[string]Verdict
}

func (r *fakeRecorder) Begin(s *Step) (Verdict, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log = append(r.log, "begin "+s.String())
	if argv := s.Pipes[0][0].Argv; len(argv) > 0 {
		return r.skip[argv[0]], nil
	}
	return Verdict{}, nil
}

func (r *fakeRecorder) End(s *Step, res Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	word := "end "
	if res.Skipped {
		word = "skipped "
	}
	r.log = append(r.log, word+strconv.Itoa(res.Status)+" "+s.String())
}

// goStrings evaluates the one kind of {expr} that QuoteWord writes.
type goStrings struct{}

func (goStrings) EvalGoExpr(src string) ([]string, error) {
	s, err := strconv.Unquote(src)
	return []string{s}, err
}

// TestRecorderSeesSteps: what is a step, in which order steps come, and how
// each is written.
func TestRecorderSeesSteps(t *testing.T) {
	for _, tc := range []struct {
		line string
		want []string
	}{
		{"true", []string{"begin true", "end 0 true"}},
		{"command sh -c 'exit 3'", []string{"begin command sh -c 'exit 3'", "end 3 command sh -c 'exit 3'"}},
		// A pipeline is one step, and a chain is one for each pipeline that runs.
		{"echo a | cat > /dev/null", []string{"begin echo a | cat > /dev/null", "end 0 echo a | cat > /dev/null"}},
		{"false && echo x || true", []string{"begin false", "end 1 false", "begin true", "end 0 true"}},
		{"true; false", []string{"begin true", "end 0 true", "begin false", "end 1 false"}},
		// What a word needs comes first.
		{"echo $(echo in)", []string{"begin echo in", "end 0 echo in", "begin echo in", "end 0 echo in"}},
		{"cat < $(echo /dev/null)", []string{"begin echo /dev/null", "end 0 echo /dev/null", "begin cat < /dev/null", "end 0 cat < /dev/null"}},
		// A job is one step, chain and all. Its end is there once wait is back.
		{"true && false & wait", []string{"begin true && false &", "BEGIN wait", "END 1 true && false &", "end 0 wait"}},
		// The words are what will run: aliases are resolved, `command` stays.
		{"hi there", []string{"begin echo hi there", "end 0 echo hi there"}},
		{"command echo x | cat", []string{"begin command echo x | cat", "end 0 command echo x | cat"}},
		{"A=1 B='x y' env > /dev/null", []string{"begin A=1 B='x y' env > /dev/null", "end 0 A=1 B='x y' env > /dev/null"}},
		{"> out.txt", []string{"begin > out.txt", "end 0 > out.txt"}},
		// Nothing runs, so there is nothing to see.
		{"$UNSET_FOR_TEST", nil},
		{"echo $(", nil},
	} {
		t.Run(tc.line, func(t *testing.T) {
			t.Chdir(t.TempDir())
			list, err := shellparse.Parse(tc.line)
			if err != nil {
				if tc.want != nil {
					t.Fatal(err)
				}
				return
			}
			rec := &fakeRecorder{}
			st := NewState()
			st.Aliases["hi"] = "echo hi"
			st.Recorder = rec
			var out bytes.Buffer
			if _, err := RunStmt(st, list, nil, Stdio{In: strings.NewReader(""), Out: &out, Err: &out}); err != nil {
				t.Fatal(err)
			}
			got := rec.log
			if len(tc.want) == 4 && tc.want[1] == "BEGIN wait" {
				// The job may end before `wait` is asked about or after.
				slices.Sort(got)
				tc.want = []string{"begin true && false &", "begin wait", "end 0 wait", "end 1 true && false &"}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("got\n\t%s\nwant\n\t%s", strings.Join(got, "\n\t"), strings.Join(tc.want, "\n\t"))
			}
		})
	}
}

// TestSkippedStepTouchesNothing: the reason the recorder is asked before the
// redirections are opened. A step that is skipped has its verdict's status,
// and the file it would have written keeps what is in it.
func TestSkippedStepTouchesNothing(t *testing.T) {
	skip := map[string]Verdict{
		"echo":    {Skip: true, Status: 4},
		"nosuch":  {Skip: true},
		"capture": {Skip: true, Output: []byte("recorded\n")},
	}
	for _, tc := range []struct {
		line, out string
		status    int
	}{
		{"echo new > keep.txt", "", 4},
		{"echo new >> keep.txt", "", 4},
		{"echo new | cat > keep.txt", "", 4},
		{"echo new &> keep.txt", "", 4},
		{"nosuch > made.txt", "", 0},
		{"nosuch < missing.txt", "", 0}, // not even looked for
		{"nosuch | nosuch2", "", 0},
		{"nosuch && nosuch", "", 0},
		{"echo a || nosuch", "", 0}, // the status decides the chain
		{"capture", "recorded\n", 0},
		{"true $(capture)", "", 0},
		{"echo new > keep.txt & wait %1", "", 4}, // a job that is over
		{"nosuch & wait", "", 0},
	} {
		t.Run(tc.line, func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("keep.txt", []byte("old\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			rec := &fakeRecorder{skip: skip}
			var trace fakeRecorder
			st := NewState()
			st.Recorder, st.Trace = rec, &trace
			out, status := runLine(t, st, tc.line)
			if out != tc.out || status != tc.status {
				t.Errorf("printed %q, status %d; want %q, %d", out, status, tc.out, tc.status)
			}
			if b, _ := os.ReadFile("keep.txt"); string(b) != "old\n" {
				t.Errorf("keep.txt was written to: %q", b)
			}
			if entries, _ := os.ReadDir("."); len(entries) != 1 {
				t.Errorf("files were made: %v", entries)
			}
			for _, l := range append(rec.log, trace.log...) {
				if strings.HasPrefix(l, "end ") && !strings.HasPrefix(l, "end 0 true") && !strings.Contains(l, "wait") {
					t.Errorf("a skipped step ended: %q", l)
				}
			}
			if s := strings.Join(trace.log, "\n"); strings.Contains(s, "nosuch") || strings.Contains(s, "echo") {
				t.Errorf("a skipped step was traced:\n%s", s)
			}
		})
	}
}

// TestAgain: a step that runs again to bring the shell to where it was. What it
// did to the world is there already.
func TestAgain(t *testing.T) {
	const quiet, open = AgainQuiet, AgainOpen
	for _, tc := range []struct {
		line      string
		again     Again
		out, keep string
		status    int
	}{
		{"source lib > keep.txt", quiet, "", "old\n", 0},
		{"source lib >> keep.txt", quiet, "", "old\n", 0},
		{"source lib &> keep.txt", quiet, "", "old\n", 0},
		{"source lib > made.txt", quiet, "", "old\n", 0}, // deleted since
		{"source lib < missing.txt", quiet, "", "old\n", 0},
		{"source lib", quiet, "", "old\n", 0},
		{"cd nowhere", quiet, "", "old\n", 1}, // without its message
		{"cat keep.txt no$(source lib)", quiet, "", "old\n", 1},
		// The script was in the middle of the file. What comes now is new, and
		// goes after what is there.
		{"source lib > keep.txt", open, "", "old\nlib\n", 0},
		{"source lib >> keep.txt", open, "", "old\nlib\n", 0},
		{"source lib &> keep.txt", open, "", "old\nlib\n", 0},
		{"source lib", open, "lib\n", "old\n", 0},
	} {
		t.Run(fmt.Sprint(tc.line, " ", tc.again), func(t *testing.T) {
			t.Chdir(t.TempDir())
			for name, text := range map[string]string{"keep.txt": "old\n", "lib": "echo lib\n"} {
				if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			v := Verdict{Again: tc.again}
			st := NewState()
			var trace fakeRecorder
			st.Recorder, st.Trace = &fakeRecorder{skip: map[string]Verdict{"source": v, "cd": v}}, &trace
			st.SourceFn = func(string) error {
				_, err := io.WriteString(st.Out(), "lib\n")
				return err
			}
			out, errOut, status := runLineSplit(t, st, tc.line)
			if strings.HasPrefix(tc.line, "cat") {
				// The output of the capture is there, though nobody hears of
				// the step that made it: `cat keep.txt nolib`, which is not there.
				if out != "old\n" || !strings.Contains(errOut, "lib") {
					t.Errorf("printed %q and %q", out, errOut)
				}
				return
			}
			if out != tc.out || status != tc.status || errOut != "" {
				t.Errorf("printed %q and %q, status %d; want %q, %d", out, errOut, status, tc.out, tc.status)
			}
			if b, _ := os.ReadFile("keep.txt"); string(b) != tc.keep {
				t.Errorf("keep.txt is %q, want %q", b, tc.keep)
			}
			if _, err := os.Stat("made.txt"); err == nil {
				t.Error("made.txt was made again")
			}
			if len(trace.log) != 0 {
				t.Errorf("traced: %q", trace.log)
			}
		})
	}
}

// TestJobHeldBack: there is a job at once, and nothing of it starts before the
// recorder says so, with a trace or without.
func TestJobHeldBack(t *testing.T) {
	for _, traced := range []bool{false, true} {
		t.Chdir(t.TempDir())
		live := make(chan struct{})
		st := NewState()
		st.Recorder = &fakeRecorder{skip: map[string]Verdict{"touch": {After: live}}}
		if traced {
			st.Trace = &fakeRecorder{}
		}
		runLine(t, st, "touch made &")
		time.Sleep(100 * time.Millisecond)
		if _, err := os.Stat("made"); err == nil {
			t.Error("the job did not wait")
		}
		close(live)
		if _, status := runLine(t, st, "wait %1"); status != 0 {
			t.Errorf("wait %%1: status %d", status)
		}
		if _, err := os.Stat("made"); err != nil {
			t.Error("the job did not run")
		}
	}
}

// readBack parses a rendered step and expands it, giving the stages it would
// run.
func readBack(t *testing.T, src string) (stages [][]string, redirs [][]resolvedRedir) {
	t.Helper()
	list, err := shellparse.Parse(src)
	if err != nil {
		t.Fatalf("does not parse: %v\n%s", err, src)
	}
	st := NewState()
	for _, pl := range list.Items[0].Pipes {
		for _, cmd := range pl.Cmds {
			argv, err := ExpandWords(st, cmd.Words, goStrings{})
			if err != nil {
				t.Fatalf("%v\n%s", err, src)
			}
			rs, err := resolveRedirs(st, cmd.Redirs, goStrings{})
			if err != nil {
				t.Fatalf("%v\n%s", err, src)
			}
			stages, redirs = append(stages, argv), append(redirs, rs)
		}
	}
	return stages, redirs
}

// TestStepReadsBack: a rendered step, read by grsh, is the same step. Random
// words are made of everything the shell, Go and the terminal treat specially.
func TestStepReadsBack(t *testing.T) {
	t.Chdir(t.TempDir()) // so that no glob matches
	alphabet := []string{"a", "Z", "9", " ", "'", `"`, `\`, "$", "$HOME", "$(", ")", "{", "}", "{a,b}", "`", "~", "*", "?", "[a]",
		"#", "&", "|", ";", "<", ">", "!", "=", ",", "-", "é", "日", "\n", "\t", "\x1b[31m", "\x00", "\xff", "EOF", "\nEOF\n"}
	rng := rand.New(rand.NewSource(1))
	word := func() string {
		var b strings.Builder
		for range rng.Intn(5) {
			b.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		return b.String()
	}
	for range 3000 {
		var step Step
		var want [][]string
		var bodies []string
		var pipe []Stage
		for range 1 + rng.Intn(3) {
			g := Stage{Argv: []string{"cmd"}}
			for range rng.Intn(4) {
				g.Argv = append(g.Argv, word())
			}
			if rng.Intn(3) == 0 {
				g.Assigns = []string{"FOO=" + word()}
			}
			if rng.Intn(3) == 0 {
				body := word() + "\n"
				g.redirs = append(g.redirs, resolvedRedir{Redir: shellparse.Redir{Op: shellparse.RedirHeredoc}, hereBody: body})
				bodies = append(bodies, body)
			}
			if rng.Intn(3) == 0 {
				g.redirs = append(g.redirs, resolvedRedir{Redir: shellparse.Redir{Op: shellparse.RedirOut, FD: rng.Intn(3)}, path: "f" + word()})
				bodies = append(bodies, "")
			}
			pipe = append(pipe, g)
			want = append(want, append(slices.Clone(g.Assigns), g.Argv...))
		}
		step.Pipes = [][]Stage{pipe}
		src := step.String()
		got, redirs := readBack(t, src)
		if !slices.EqualFunc(got, want, slices.Equal) {
			t.Fatalf("%s\nreads back as %q\nwant          %q", src, got, want)
		}
		k := 0
		for i, rs := range redirs {
			for j, r := range rs {
				w := pipe[i].redirs[j]
				if r.Op != w.Op || r.FD != w.FD || r.path != w.path || r.hereBody != bodies[k] {
					t.Fatalf("%s\nredirection reads back as %+v\nwant %+v", src, r, w)
				}
				k++
			}
		}
		if strings.Contains(step.Line(), "\n") {
			t.Fatalf("Line has more than one line: %q", step.Line())
		}
	}
}

// TestQuoteWord pins how words look, which reading them back does not.
func TestQuoteWord(t *testing.T) {
	for in, want := range map[string]string{
		"":            "''",
		"app.tgz":     "app.tgz",
		"--opt=a:b,c": "--opt=a:b,c",
		"/tmp/my dir": "'/tmp/my dir'",
		"it's":        `'it'\''s'`,
		"$HOME":       "'$HOME'",
		"~/x":         "'~/x'",
		"a~b":         "a~b",
		"*.go":        "'*.go'",
		"{x}":         "'{x}'",
		"café":        "café",
		"a\nb":        `{"a\nb"}`,
		"\x1b[31m":    `{"\x1b[31m"}`,
	} {
		if got := QuoteWord(in); got != want {
			t.Errorf("QuoteWord(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestEmptyAlias: an alias for nothing used to index the empty argv, and fail
// as an internal error.
func TestEmptyAlias(t *testing.T) {
	t.Chdir(t.TempDir())
	st := NewState()
	st.Aliases["x"] = ""
	for _, line := range []string{"x", "x > made.txt"} {
		if out, status := runLine(t, st, line); out != "" || status != 0 {
			t.Errorf("%s: printed %q, status %d", line, out, status)
		}
	}
	if _, err := os.Stat("made.txt"); err != nil {
		t.Error("the redirection was not opened")
	}
}
