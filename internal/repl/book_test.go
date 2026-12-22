//go:build darwin

package repl

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rohanthewiz/grsh/internal/classify"
	"github.com/rohanthewiz/grsh/internal/runner"
	"github.com/rohanthewiz/grsh/internal/transform"
	"golang.org/x/sys/unix"
)

// This file replays the examples in docs/book and compares what they print
// with what the book says they print, so that a change to the language, or
// to the wording of an error, cannot leave the book wrong unnoticed.
//
// Each chapter is one subtest with a HOME of its own and a fresh playground
// in it, which is what the book tells its reader to do. Blocks run in reading
// order, because later ones use the files and variables of earlier ones. What
// a block is follows from its fence:
//
//	```console, a grsh prompt   typed into the chapter's one live shell
//	```console, a `$ ` prompt   each command run on its own, by grsh -c
//	```grsh then ```text        run as example.grsh; the text is its output
//	```bash then ```text        the same, by bash
//	```grsh, "save it as x"     written to x, for the blocks that use it
//	``` with no language        NOT replayed: fragments, and things only a
//	                            person can do or see (Ctrl+C, a hint line)
//
// A console, grsh or text block that fits none of these is an error rather
// than skipped, so an example cannot drop out of the replay by accident.
//
// The outputs come from macOS's own commands (`wc` pads its numbers), hence
// the build constraint.
//
// # The live shell
//
// The prompt sessions need a real terminal: `ls` prints columns only to one,
// and Ctrl+Z needs job control. They do not need the line editor, whose
// constant repainting could only be read back through a terminal emulator. So
// the shell is this test binary started again as a worker (bookWorker), which
// runs the real loop, with the real prompt, over a reader that takes its
// lines from a pipe and prints them as a finished line looks on screen:
//
//	test ──lines──► pipe (fd 3) ──► pipeReader ─► loop ─► Session
//	  ▲                                 │ prompt, line      │ output
//	  └──────── pty master ◄── terminal ┴───────────────────┘
//
// It is a process, not a goroutine, because the working directory, HOME and
// the controlling terminal belong to a process, and chapters run in parallel.

const (
	bookDir       = "../../docs/book"
	bookWorkerEnv = "GRSH_BOOK_WORKER"
	// bookReady is what the worker prints when it wants the next line. All
	// output of the line before is on the terminal by then. It is a control
	// character (record separator) so that no example can print it.
	bookReady = "\x1e"
)

// TestMain lets the test binary be the worker. See internal/tour, which does
// the same for its own.
func TestMain(m *testing.M) {
	if os.Getenv(bookWorkerEnv) != "" {
		os.Exit(bookWorker())
	}
	os.Exit(m.Run())
}

// bookWorker is RunOptions with pipeReader in place of the editor, and
// without the startup file, the banner and the history on disk.
func bookWorker() int {
	os.Unsetenv(bookWorkerEnv)
	// Not for the shell's children: a background job holding the pipe
	// would outlive the test's end of it.
	syscall.CloseOnExec(3)
	sess := runner.NewSession(runner.Options{ScriptName: "grsh"})
	hist := openHistory("")
	sess.SetHistory(hist.Units)
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, os.Interrupt)
	go func() {
		for range sigc {
			sess.Interrupt()
		}
	}()
	sess.SetInteractive(true)
	rd := &pipeReader{lines: bufio.NewReader(os.NewFile(3, "lines"))}
	return loop(sess, rd, os.Stdout, os.Stderr, hist, nil)
}

// pipeReader is the worker's lineReader.
type pipeReader struct {
	lines  *bufio.Reader
	prompt string
	width  int // of the last primary prompt
}

func (r *pipeReader) SetPrompt(p string) { r.prompt = p }

func (r *pipeReader) Readline() (string, error) {
	fmt.Print(bookReady)
	line, err := r.lines.ReadString('\n')
	if err != nil {
		return "", io.EOF
	}
	prompt := r.prompt
	if strings.HasPrefix(prompt, "grsh ") {
		r.width = len(prompt)
	} else {
		// The editor shows a continuation line as "..." aligned with the
		// primary prompt, and that is what the book prints. loop's own
		// continuation prompt, with its breadcrumb, is the legacy editor's.
		prompt = fmt.Sprintf("%*s", r.width, "... ")
	}
	fmt.Print(prompt, line)
	return strings.TrimSuffix(line, "\n"), nil
}

// bookShell is the test's end of a worker.
type bookShell struct {
	cmd    *exec.Cmd
	lines  *os.File // the write end of the worker's fd 3
	master *os.File
	out    chan []byte // what the terminal shows, as it arrives
}

func startBookShell(t *testing.T, home string, env []string) *bookShell {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	master, slave := openPTYPair(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Join(home, "grsh-book")
	cmd.Env = append(env, bookWorkerEnv+"=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.ExtraFiles = []*os.File{r}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	r.Close()
	s := &bookShell{cmd: cmd, lines: w, master: master, out: make(chan []byte, 64)}
	go func() {
		for {
			buf := make([]byte, 4096)
			n, err := master.Read(buf)
			if n > 0 {
				s.out <- buf[:n]
			}
			if err != nil {
				close(s.out)
				return
			}
		}
	}()
	t.Cleanup(func() {
		// The end of its input ends the shell. The kill is for one that is
		// stuck, and does nothing to one that has gone.
		w.Close()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	})
	if _, err := s.untilReady(); err != nil {
		t.Fatalf("the shell did not start: %v", err)
	}
	return s
}

// untilReady returns what the terminal shows up to the worker's next request
// for a line.
func (s *bookShell) untilReady() (string, error) {
	var got bytes.Buffer
	deadline := time.After(30 * time.Second)
	for {
		select {
		case b, ok := <-s.out:
			if !ok {
				return got.String(), errors.New("the shell has exited")
			}
			got.Write(b)
			if text, ok := strings.CutSuffix(got.String(), bookReady); ok {
				return strings.ReplaceAll(text, "\r\n", "\n"), nil
			}
		case <-deadline:
			return got.String(), errors.New("no prompt after 30s")
		}
	}
}

// typeLine enters one line and returns the terminal's text for it, prompt
// included. suspend presses Ctrl+Z once the command has the terminal.
func (s *bookShell) typeLine(line string, suspend bool) (string, error) {
	if _, err := fmt.Fprintln(s.lines, line); err != nil {
		return "", err
	}
	if suspend {
		// The command leads a process group of its own, and has the
		// terminal when that group is the foreground one. The pause after
		// is for its exec: Go waits for it, so a child that was stopped
		// before it would hang the shell.
		fd := int(s.master.Fd())
		for range 200 {
			pg, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
			if err == nil && pg > 0 && pg != s.cmd.Process.Pid {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		time.Sleep(200 * time.Millisecond)
		if _, err := s.master.Write([]byte{0x1a}); err != nil {
			return "", err
		}
	}
	return s.untilReady()
}

// bookBlock is one fenced block of a chapter.
type bookBlock struct {
	line  int    // of the opening fence, counted from 1
	lang  string // "" when the fence names none
	text  string // the contents, each line ended
	intro string // the paragraph before it, or "" when a block is
}

var bookFence = regexp.MustCompile("^```([a-z]*)$")

func bookBlocks(t *testing.T, file string) []bookBlock {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var blocks []bookBlock
	var para []string // the lines since the last blank one or block
	intro := ""
	lines := strings.Split(string(src), "\n")
	for i := 0; i < len(lines); i++ {
		m := bookFence.FindStringSubmatch(lines[i])
		switch {
		case m != nil:
			if para != nil {
				intro = strings.Join(para, " ")
			}
			b := bookBlock{line: i + 1, lang: m[1], intro: intro}
			for i++; i < len(lines) && lines[i] != "```"; i++ {
				b.text += lines[i] + "\n"
			}
			if i == len(lines) {
				t.Fatalf("%s:%d: the block is never closed", file, b.line)
			}
			blocks = append(blocks, b)
			para, intro = nil, ""
		case strings.TrimSpace(lines[i]) == "":
			if para != nil {
				intro, para = strings.Join(para, " "), nil
			}
		default:
			para = append(para, lines[i])
		}
	}
	return blocks
}

var (
	bookPrompt = regexp.MustCompile(`^grsh ~\S*(?: \[\d+\])?> (.*)$`)
	bookCont   = regexp.MustCompile(`^ +\.\.\. (.*)$`)
	bookSaveAs = regexp.MustCompile("(?i)save (?:this|it) as `([a-z]+\\.grsh)`")
	// The names that chapter 16's program gives its archives.
	bookStamp = regexp.MustCompile(`\d{8}-\d{6}`)
)

// bookTyped returns the line typed at a prompt, if text is one.
func bookTyped(text string) (string, bool) {
	for _, re := range []*regexp.Regexp{bookPrompt, bookCont} {
		if m := re.FindStringSubmatch(text); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// bookTools builds what every chapter shares: a bin directory with grsh, and
// go for the one example that runs it. PATH is that and the system's own
// directories, so a command installed on this machine cannot stand in for one
// the book describes (`type grep`), or exist where it says none does (`sl`).
func bookTools(t *testing.T) (path string) {
	t.Helper()
	bin := filepath.Dir(buildGrsh(t))
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool")
	}
	if err := os.Symlink(goTool, filepath.Join(bin, "go")); err != nil {
		t.Fatal(err)
	}
	return bin + ":/usr/bin:/bin:/usr/sbin:/sbin"
}

func TestBookExamples(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a binary and runs every example in the book")
	}
	path := bookTools(t)
	files, err := filepath.Glob(filepath.Join(bookDir, "*.md"))
	if err != nil || len(files) < 19 {
		t.Fatalf("found %d chapters in %s (%v)", len(files), bookDir, err)
	}
	var mu sync.Mutex
	replayed := 0
	// A group, so that the parallel chapters are done when it returns.
	t.Run("chapters", func(t *testing.T) {
		for _, file := range files {
			t.Run(strings.TrimSuffix(filepath.Base(file), ".md"), func(t *testing.T) {
				t.Parallel()
				n := replayChapter(t, file, path)
				mu.Lock()
				replayed += n
				mu.Unlock()
			})
		}
	})
	// A floor, well under today's count, against a parser that finds nothing.
	if !t.Failed() && replayed < 120 {
		t.Errorf("only %d recorded outputs were replayed", replayed)
	}
	t.Logf("%d recorded outputs replayed", replayed)
}

// replayChapter runs a chapter's blocks and returns how many recorded
// outputs it compared.
func replayChapter(t *testing.T, file, path string) (replayed int) {
	blocks := bookBlocks(t, file)
	// Resolved, because the temporary directory is behind a symlink on
	// macOS, and `pwd` in the book prints the name HOME has.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := []string{
		"HOME=" + home, "PATH=" + path, "USER=ada", "TERM=xterm-256color",
		"LANG=en_US.UTF-8", "TMPDIR=" + t.TempDir(), "SHELL=/bin/zsh",
	}
	// So that the book can be replayed on the tree walker as well.
	if mode := os.Getenv("GRSH_INTERP"); mode != "" {
		env = append(env, "GRSH_INTERP="+mode)
	}
	dir := filepath.Join(home, "grsh-book")
	// run runs a command in dir and returns all it prints. Its status is not
	// an error: many examples are about failing.
	run := func(dir string, argv ...string) string {
		t.Helper()
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		if _, failed := errors.AsType[*exec.ExitError](err); err != nil && !failed {
			t.Fatalf("%q: %v", argv, err)
		}
		return string(out)
	}
	grsh := filepath.Join(filepath.SplitList(path)[0], "grsh")
	examples, err := filepath.Abs(filepath.Join(bookDir, "examples"))
	if err != nil {
		t.Fatal(err)
	}
	// As the reader does it, with no argument: HOME is what makes it safe.
	if out := run(home, grsh, filepath.Join(examples, "playground.grsh")); out != "ready: "+dir+"\n" {
		t.Fatalf("playground.grsh printed %q", out)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Chapter 16 has the reader copy its program from the examples.
	for _, b := range blocks {
		if b.lang == "console" && strings.Contains(b.text, "grsh snap.grsh") {
			src, err := os.ReadFile(filepath.Join(examples, "snap.grsh"))
			if err != nil {
				t.Fatal(err)
			}
			write("snap.grsh", string(src))
			break
		}
	}

	compare := func(b bookBlock, got string) {
		t.Helper()
		replayed++
		got = strings.ReplaceAll(got, home, "/Users/ada")
		got = bookStamp.ReplaceAllString(got, "<time>")
		want := bookStamp.ReplaceAllString(b.text, "<time>")
		if got != want {
			t.Errorf("%s:%d: the book's output is not what grsh prints\n--- printed\n%s--- the book\n%s",
				filepath.Base(file), b.line, got, want)
		}
	}

	var shell *bookShell
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		// A text block directly after a script is the script's output.
		var output *bookBlock
		if i+1 < len(blocks) && blocks[i+1].lang == "text" && blocks[i+1].intro == "" {
			output = &blocks[i+1]
		}
		save := bookSaveAs.FindStringSubmatch(b.intro)
		switch {
		case b.lang == "console" && bookPrompt.MatchString(firstLine(b.text)):
			if shell == nil {
				shell = startBookShell(t, home, env)
			}
			got, err := replaySession(shell, b.text)
			if err != nil {
				t.Fatalf("%s:%d: %v; the terminal shows\n%s", filepath.Base(file), b.line, err, got)
			}
			compare(b, expandTabs(got))
		case b.lang == "console" && strings.HasPrefix(b.text, "$ "):
			got := ""
			for line := range strings.Lines(b.text) {
				if cmd, ok := strings.CutPrefix(line, "$ "); ok {
					got += line + run(dir, grsh, "-c", strings.TrimSuffix(cmd, "\n"))
				}
			}
			compare(b, got)
		case b.lang == "grsh" && save != nil:
			write(save[1], b.text)
		case (b.lang == "grsh" || b.lang == "bash") && output != nil:
			write("example."+b.lang, b.text)
			interp := grsh
			if b.lang == "bash" {
				interp = "/bin/bash"
			}
			got := run(dir, interp, "example."+b.lang)
			// Chapter 15 has a script that says so when three waits of a
			// second together took less than three. That is a claim about
			// the script, but a machine that is busy enough can make it
			// miss, so a script that reads the clock gets more tries.
			for tries := 1; tries < 3 && got != output.text && strings.Contains(b.text, "time.Since("); tries++ {
				got = run(dir, interp, "example."+b.lang)
			}
			compare(*output, got)
			i++
		case b.lang == "console", b.lang == "grsh", b.lang == "text":
			t.Errorf("%s:%d: nothing says how to replay this %s block", filepath.Base(file), b.line, b.lang)
		}
	}
	return replayed
}

// replaySession types a console block's lines and returns the screen's text.
func replaySession(s *bookShell, block string) (string, error) {
	got := ""
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	for i, line := range lines {
		typed, ok := bookTyped(line)
		if !ok {
			continue
		}
		suspend := i+1 < len(lines) && lines[i+1] == "^Z"
		text, err := s.typeLine(typed, suspend)
		got += text
		if err != nil {
			return got, err
		}
	}
	return got, nil
}

// expandTabs is what a terminal does with tabs, which `ls` lines its columns
// up with. The book has the spaces that were seen.
func expandTabs(s string) string {
	var out strings.Builder
	col := 0
	for _, r := range s {
		switch r {
		case '\t':
			n := 8 - col%8
			out.WriteString(strings.Repeat(" ", n))
			col += n
		case '\n':
			out.WriteRune(r)
			col = 0
		default:
			out.WriteRune(r)
			col++
		}
	}
	return out.String()
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// TestBookListings checks what the book shows without running it: programs
// that are also files in examples, and the links between its pages.
func TestBookListings(t *testing.T) {
	read := func(name string) string {
		src, err := os.ReadFile(filepath.Join(bookDir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(src)
	}

	// Printed whole. A chapter may show earlier versions of the script under
	// the same name, so one of its blocks has to be the file.
	for name, chapter := range map[string]string{
		"report.grsh": "10-your-first-script.md",
		"paths.grsh":  "11-giving-data-a-shape.md",
	} {
		want, found := read("examples/"+name), false
		for _, b := range bookBlocks(t, filepath.Join(bookDir, chapter)) {
			found = found || b.text == want
		}
		if !found {
			t.Errorf("no block of %s is examples/%s", chapter, name)
		}
	}

	// Chapter 16 prints its program in pieces, in unlabelled blocks. The one
	// block of that kind that is not a piece is the usage line.
	snap, pieces := read("examples/snap.grsh"), 0
	for _, b := range bookBlocks(t, filepath.Join(bookDir, "16-a-complete-program.md")) {
		if b.lang != "" || strings.HasPrefix(b.text, "snap.grsh ") {
			continue
		}
		pieces++
		if !strings.Contains(snap, b.text) {
			t.Errorf("16-a-complete-program.md:%d: this is not in examples/snap.grsh:\n%s", b.line, b.text)
		}
	}
	if pieces < 6 {
		t.Errorf("found %d pieces of snap.grsh", pieces)
	}

	// Chapter 17 prints what the transform makes of its small script.
	blocks := bookBlocks(t, filepath.Join(bookDir, "17-how-grsh-works.md"))
	var script, program string
	for _, b := range blocks {
		switch b.lang {
		case "grsh":
			script = b.text
		case "go":
			program = b.text
		}
	}
	chunks, err := classify.New(nil).File(script)
	if err != nil {
		t.Fatal(err)
	}
	res, err := transform.File("count.grsh", chunks, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(res.GoSrc) != strings.TrimSpace(program) {
		t.Errorf("chapter 17 shows this program:\n%s\nand the transform writes:\n%s", program, res.GoSrc)
	}

	link := regexp.MustCompile(`\]\(([^)#]+)(?:#[^)]*)?\)`)
	files, _ := filepath.Glob(filepath.Join(bookDir, "*.md"))
	for _, file := range files {
		for _, m := range link.FindAllStringSubmatch(read(filepath.Base(file)), -1) {
			if strings.Contains(m[1], "://") {
				continue
			}
			if _, err := os.Stat(filepath.Join(bookDir, m[1])); err != nil {
				t.Errorf("%s: broken link %s", filepath.Base(file), m[1])
			}
		}
	}
}
