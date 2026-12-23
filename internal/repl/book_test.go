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
	"slices"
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
// README.md is replayed too, by replayReadme, because its fences mean other
// things: grsh samples are ```go or ```bash there, which GitHub colours and
// ```grsh is not, and each is a script on its own.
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

// startBookShell starts a worker in dir.
func startBookShell(p *bookPlace, dir string) *bookShell {
	t := p.t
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
	cmd.Dir = dir
	// Clipped, so that two workers of one place cannot share a backing array.
	cmd.Env = append(slices.Clip(p.env), bookWorkerEnv+"=1")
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

// bookOutput returns the text block directly after block i, which is the
// output of the script in block i, or nil.
func bookOutput(blocks []bookBlock, i int) *bookBlock {
	if i+1 < len(blocks) && blocks[i+1].lang == "text" && blocks[i+1].intro == "" {
		return &blocks[i+1]
	}
	return nil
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
		// "README" is the book's own first page, above.
		t.Run("front-page", func(t *testing.T) {
			t.Parallel()
			n := replayReadme(t, path)
			// It has seven. A sample that lost its output would only be
			// a block of Go to the parser, and this is what notices.
			if !t.Failed() && n < 7 {
				t.Errorf("only %d of README.md's outputs were replayed", n)
			}
			mu.Lock()
			replayed += n
			mu.Unlock()
		})
	})
	// A floor, well under today's count, against a parser that finds nothing.
	if !t.Failed() && replayed < 120 {
		t.Errorf("only %d recorded outputs were replayed", replayed)
	}
	t.Logf("%d recorded outputs replayed", replayed)
}

// bookPlace is where examples run: a HOME with a fresh playground in it.
type bookPlace struct {
	t    *testing.T
	home string
	dir  string // ~/grsh-book, the playground
	grsh string
	env  []string
}

func newBookPlace(t *testing.T, path string) *bookPlace {
	t.Helper()
	// Resolved, because the temporary directory is behind a symlink on
	// macOS, and `pwd` in the book prints the name HOME has.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &bookPlace{
		t: t, home: home, dir: filepath.Join(home, "grsh-book"),
		grsh: filepath.Join(filepath.SplitList(path)[0], "grsh"),
		env: []string{
			"HOME=" + home, "PATH=" + path, "USER=ada", "TERM=xterm-256color",
			"LANG=en_US.UTF-8", "TMPDIR=" + t.TempDir(), "SHELL=/bin/zsh",
		},
	}
	// So that the book can be replayed on the tree walker as well.
	if mode := os.Getenv("GRSH_INTERP"); mode != "" {
		p.env = append(p.env, "GRSH_INTERP="+mode)
	}
	// As the reader does it, with no argument: HOME is what makes it safe.
	if out := p.run(home, p.grsh, filepath.Join(bookExamples(t), "playground.grsh")); out != "ready: "+p.dir+"\n" {
		t.Fatalf("playground.grsh printed %q", out)
	}
	return p
}

// bookExamples is absolute because commands run in directories of their own.
func bookExamples(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(bookDir, "examples"))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

// run runs a command in dir and returns all it prints. Its status is not an
// error: many examples are about failing.
func (p *bookPlace) run(dir string, argv ...string) string {
	p.t.Helper()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, p.env
	out, err := cmd.CombinedOutput()
	if _, failed := errors.AsType[*exec.ExitError](err); err != nil && !failed {
		p.t.Fatalf("%q: %v", argv, err)
	}
	return string(out)
}

// write puts a file in the playground.
func (p *bookPlace) write(name, text string) {
	p.t.Helper()
	if err := os.WriteFile(filepath.Join(p.dir, name), []byte(text), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

// script saves text in the playground as the reader is told to, under a name
// that error messages repeat, and returns what interp prints for it. want is
// only a reason to try again.
func (p *bookPlace) script(interp, name, text, want string) string {
	p.t.Helper()
	p.write(name, text)
	got := p.run(p.dir, interp, name)
	// Chapter 15 has a script that says so when three waits of a second
	// together took less than three, and the README has one like it. That is
	// a claim about the script, but a machine that is busy enough can make it
	// miss, so a script that reads the clock gets more tries.
	for tries := 1; tries < 3 && got != want && strings.Contains(text, "time.Since("); tries++ {
		got = p.run(p.dir, interp, name)
	}
	return got
}

// compare holds what was printed to the recorded output, block b of file.
func (p *bookPlace) compare(file string, b bookBlock, got string) {
	p.t.Helper()
	got = strings.ReplaceAll(got, p.home, "/Users/ada")
	got = bookStamp.ReplaceAllString(got, "<time>")
	want := bookStamp.ReplaceAllString(b.text, "<time>")
	if got != want {
		p.t.Errorf("%s:%d: the recorded output is not what grsh prints\n--- printed\n%s--- recorded\n%s",
			filepath.Base(file), b.line, got, want)
	}
}

// replayChapter runs a chapter's blocks and returns how many recorded
// outputs it compared.
func replayChapter(t *testing.T, file, path string) (replayed int) {
	blocks := bookBlocks(t, file)
	p := newBookPlace(t, path)
	// Chapter 16 has the reader copy its program from the examples.
	for _, b := range blocks {
		if b.lang == "console" && strings.Contains(b.text, "grsh snap.grsh") {
			src, err := os.ReadFile(filepath.Join(bookExamples(t), "snap.grsh"))
			if err != nil {
				t.Fatal(err)
			}
			p.write("snap.grsh", string(src))
			break
		}
	}

	compare := func(b bookBlock, got string) {
		t.Helper()
		replayed++
		p.compare(file, b, got)
	}

	var shell *bookShell
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		output := bookOutput(blocks, i)
		save := bookSaveAs.FindStringSubmatch(b.intro)
		switch {
		case b.lang == "console" && bookPrompt.MatchString(firstLine(b.text)):
			if shell == nil {
				shell = startBookShell(p, p.dir)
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
					got += line + p.run(p.dir, p.grsh, "-c", strings.TrimSuffix(cmd, "\n"))
				}
			}
			compare(b, got)
		case b.lang == "grsh" && save != nil:
			p.write(save[1], b.text)
		case (b.lang == "grsh" || b.lang == "bash") && output != nil:
			interp := p.grsh
			if b.lang == "bash" {
				interp = "/bin/bash"
			}
			got := p.script(interp, "example."+b.lang, b.text, output.text)
			compare(*output, got)
			i++
		case b.lang == "console", b.lang == "grsh", b.lang == "text":
			t.Errorf("%s:%d: nothing says how to replay this %s block", filepath.Base(file), b.line, b.lang)
		}
	}
	return replayed
}

// replayReadme runs README.md's samples and returns how many recorded outputs
// it compared. A sample gets a playground of its own, where a chapter's blocks
// share one: a reader arrives at any of them first. What a block is:
//
//	```go or ```bash then ```text    run by grsh as example.grsh
//	``` that begins `$ grsh`         typed into a live shell started in HOME
//	```go with grsh.NewSession       real Go, for a host program: compiled
//	                                 and run, so the API it shows exists
//	``` with no language             not replayed: installing, and a diagram
//
// Anything else is an error, as it is in the book.
func replayReadme(t *testing.T, path string) (replayed int) {
	const file = "../../README.md"
	blocks := bookBlocks(t, file)
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		output := bookOutput(blocks, i)
		session, isSession := strings.CutPrefix(b.text, "$ grsh\n")
		switch {
		case (b.lang == "go" || b.lang == "bash") && output != nil:
			p := newBookPlace(t, path)
			replayed++
			p.compare(file, *output, p.script(p.grsh, "example.grsh", b.text, output.text))
			i++
		case isSession:
			p := newBookPlace(t, path)
			got, err := replaySession(startBookShell(p, p.home), session)
			if err != nil {
				t.Fatalf("README.md:%d: %v; the terminal shows\n%s", b.line, err, got)
			}
			replayed++
			// The worker is started here, not by the typed `grsh`.
			p.compare(file, bookBlock{line: b.line + 1, text: session}, expandTabs(got))
		case b.lang == "go" && strings.Contains(b.text, "grsh.NewSession("):
			runReadmeHost(t, b)
		case b.lang != "":
			t.Errorf("README.md:%d: nothing says how to replay this %s block", b.line, b.lang)
		}
	}
	return replayed
}

// runReadmeHost runs the embedding sample inside the smallest program that
// declares what it leaves out. It runs from this package's directory and with
// the test's own environment, so that `go run` finds this module, not a
// released one, and the build cache.
func runReadmeHost(t *testing.T, b bookBlock) {
	t.Helper()
	main := filepath.Join(t.TempDir(), "main.go")
	src := `package main

import (
	"os"

	"github.com/rohanthewiz/grsh"
)

func main() {
	out := os.Stdout
` + b.text + `
	if err != nil {
		panic(err)
	}
}
`
	if err := os.WriteFile(main, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("go", "run", main).CombinedOutput()
	// It counts the files in a directory, so any number will do.
	if err != nil || !regexp.MustCompile(`^\s*\d+\n$`).Match(out) {
		t.Errorf("README.md:%d: the embedding sample: %v\n%s", b.line, err, out)
	}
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
// that are also files in examples, and the transform's output.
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
}

var (
	pageLink    = regexp.MustCompile(`\]\(([^)#\s]*)(?:#([^)\s]*))?\)`)
	pageHeading = regexp.MustCompile(`^#{1,6} +(.*?)(?: +#+)?$`)
	headingLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	slugDrop    = regexp.MustCompile(`[^\p{L}\p{M}\p{N}_ -]`)
)

// pageAnchors returns the names GitHub gives a page's headings: the text in
// lower case, without punctuation, each space a hyphen, and a number after a
// name that is taken.
func pageAnchors(page string) map[string]bool {
	anchors := map[string]bool{}
	for line := range strings.Lines(page) {
		m := pageHeading.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
		if m == nil {
			continue
		}
		text := headingLink.ReplaceAllString(m[1], "$1")
		slug := strings.ReplaceAll(slugDrop.ReplaceAllString(strings.ToLower(text), ""), " ", "-")
		name := slug
		for n := 1; anchors[name]; n++ {
			name = fmt.Sprintf("%s-%d", slug, n)
		}
		anchors[name] = true
	}
	return anchors
}

// readPage returns a page without its fenced blocks, where a comment looks
// like a heading and an index and a call look like a link.
func readPage(t *testing.T, file string) string {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	fenced := false
	for line := range strings.Lines(string(src)) {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		} else if !fenced {
			out.WriteString(line)
		}
	}
	return out.String()
}

// TestBookLinks follows the links inside the repo, from the README, the book
// and the references: the file has to exist, and the heading in it.
func TestBookLinks(t *testing.T) {
	files := []string{"../../README.md"}
	for _, pattern := range []string{"../../docs/*.md", bookDir + "/*.md"} {
		found, err := filepath.Glob(pattern)
		if err != nil || len(found) == 0 {
			t.Fatalf("%s: found no pages (%v)", pattern, err)
		}
		files = append(files, found...)
	}
	links, anchors := 0, 0
	for _, file := range files {
		for _, m := range pageLink.FindAllStringSubmatch(readPage(t, file), -1) {
			if strings.Contains(m[1], "://") {
				continue
			}
			links++
			target := file // "#heading" alone is this page's
			if m[1] != "" {
				target = filepath.Join(filepath.Dir(file), m[1])
			}
			if _, err := os.Stat(target); err != nil {
				t.Errorf("%s: broken link %s", file, m[1])
				continue
			}
			if m[2] == "" {
				continue
			}
			anchors++
			if !pageAnchors(readPage(t, target))[m[2]] {
				t.Errorf("%s: %s has no heading #%s", file, target, m[2])
			}
		}
	}
	// Floors, as in TestBookExamples: the README alone has 28 and 4.
	if links < 60 || anchors < 4 {
		t.Errorf("found only %d links, %d of them to a heading", links, anchors)
	}
	t.Logf("%d links, %d of them to a heading", links, anchors)
}
