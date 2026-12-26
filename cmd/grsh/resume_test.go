package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// TestResume is `grsh resume` and `grsh abandon` from outside. The rules for what
// runs again have their tests in internal/journal.
func TestResume(t *testing.T) {
	bin := buildBinary(t)
	t.Setenv("HOME", t.TempDir())
	const release = `errexit(true)
mkdir -p work
defer func() {
    rm -r work
}()
echo {args()[0]} > work/app
fmt.Println("built", $0)
ls ready > /dev/null
cp work/app app
fmt.Println("released")
`
	exists := func(dir, name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}

	t.Run("failed and fixed", func(t *testing.T) {
		dir := t.TempDir()
		writeScript(t, dir, "release.grsh", strings.Replace(release, "$0", "1", 1))
		r := run(t, bin, dir, "--journal", "release.grsh", "my app")
		want := `grsh: release.grsh:8: ls ready > /dev/null failed (status 1)
  2 commands done. 1 cleanup is waiting and has NOT run:
    release.grsh:3   rm -r work
  grsh resume release.grsh     continue from line 8
  grsh abandon release.grsh    run the cleanup and close the run
`
		if _, note, _ := strings.Cut(r.stderr, "directory\n"); r.code != 1 || r.stdout != "built 1\n" || note != want {
			t.Errorf("status %d, stdout %q, stderr:\n%s\nwant:\n%s", r.code, r.stdout, r.stderr, want)
		}
		if !exists(dir, "work/app") {
			t.Error("the cleanup was not held")
		}
		if s := run(t, bin, dir, "runs").stdout; !strings.Contains(s, "failed (1), 1 cleanup waiting") {
			t.Errorf("runs:\n%s", s)
		}
		// From somewhere else: the run knows its directory and its arguments.
		writeScript(t, dir, "ready", "")
		r = run(t, bin, t.TempDir(), "resume", filepath.Join(dir, "release.grsh"))
		if r.code != 0 || r.stdout != "released\n" || r.stderr != "grsh: 2 commands already done, continuing at line 8\n" {
			t.Errorf("%+v", r)
		}
		if b, _ := os.ReadFile(filepath.Join(dir, "app")); string(b) != "my app\n" || exists(dir, "work") {
			t.Errorf("app is %q, and work is there: %v", b, exists(dir, "work"))
		}
		if r = run(t, bin, dir, "resume", "release.grsh"); r.code != 2 || !strings.Contains(r.stderr, "it got to its end") {
			t.Errorf("once more: %+v", r)
		}
	})

	t.Run("abandoned", func(t *testing.T) {
		dir := t.TempDir()
		writeScript(t, dir, "release.grsh", strings.Replace(release, "$0", "1", 1))
		run(t, bin, dir, "--journal", "release.grsh", "x")
		id := regexp.MustCompile(`-([a-z2-7]{4}) `).FindStringSubmatch(run(t, bin, dir, "runs").stdout)
		r := run(t, bin, dir, "abandon", id[1])
		if r.code != 0 || r.stdout != "" || r.stderr != "grsh: 1 cleanup to run:\n    release.grsh:3   rm -r work\n" || exists(dir, "work") {
			t.Errorf("%+v", r)
		}
		if s := run(t, bin, dir, "runs").stdout; !strings.Contains(s, "abandoned") {
			t.Errorf("runs:\n%s", s)
		}
	})

	t.Run("no hold", func(t *testing.T) {
		dir := t.TempDir()
		writeScript(t, dir, "release.grsh", strings.Replace(release, "$0", "1", 1))
		if r := run(t, bin, dir, "--journal", "--no-hold", "release.grsh", "x"); r.code != 1 || strings.Contains(r.stderr, "resume") || exists(dir, "work") {
			t.Errorf("%+v", r)
		}
		run(t, bin, dir, "--journal", "release.grsh", "x")
		if r := run(t, bin, dir, "resume", "release.grsh", "--no-hold"); r.code != 1 || strings.Contains(r.stderr, "waiting") || exists(dir, "work") {
			t.Errorf("%+v", r)
		}
		if r := run(t, bin, dir, "resume", "release.grsh"); r.code != 2 || !strings.Contains(r.stderr, "--no-hold") {
			t.Errorf("%+v", r)
		}
	})

	t.Run("piped input", func(t *testing.T) {
		dir := t.TempDir()
		writeScript(t, dir, "in.grsh", "errexit(true)\nx, _ := readLine(\"\")\necho {x} > /dev/null\nfalse\n")
		if r := runIn(t, bin, dir, "a line\n", "--journal", "in.grsh"); !strings.Contains(r.stderr, "It had piped input.") {
			t.Errorf("%+v", r)
		}
		writeScript(t, dir, "ok.grsh", "true\n")
		if r := runIn(t, bin, dir, "a line\n", "--journal", "ok.grsh"); r.stderr != "" {
			t.Errorf("a run that is fine says %q", r.stderr)
		}
	})

	t.Run("usage", func(t *testing.T) {
		dir := t.TempDir()
		for _, tc := range []struct {
			args []string
			code int
			want string
		}{
			{[]string{"resume"}, 2, "usage: grsh resume"},
			{[]string{"abandon", "-h"}, 0, "usage: grsh abandon"},
			{[]string{"abandon", "--no-hold", "x"}, 2, "not defined"},
			{[]string{"resume", "a.grsh", "b.grsh"}, 2, "one script or run at a time"},
			{[]string{"resume", "a.grsh"}, 2, "no run of a script"},
			{[]string{"--no-hold", "a.grsh"}, 2, "--no-hold is for --journal"},
			{[]string{"resume", "--in-doubt=maybe", "a.grsh"}, 2, "--in-doubt is rerun or done"},
		} {
			if r := run(t, bin, dir, tc.args...); r.code != tc.code || !strings.Contains(r.stderr, tc.want) || r.stdout != "" {
				t.Errorf("%v: %+v", tc.args, r)
			}
		}
	})

	// At a terminal the questions are asked, and a script that reads from it
	// gets what is typed after the answer.
	t.Run("questions", func(t *testing.T) {
		const src = `errexit(true)
echo a >> log
command sh -c 'test -e go || { echo $$ > pid; exec sleep 9; }'
name, _ := readLine("name: ")
echo {name} >> log
`
		// crashed leaves a run that was killed in the sleep.
		crashed := func(t *testing.T) (dir string) {
			dir = t.TempDir()
			writeScript(t, dir, "s.grsh", src)
			cmd := exec.Command(bin, "--journal", "s.grsh")
			cmd.Dir = dir
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(10 * time.Second); !exists(dir, "pid"); time.Sleep(5 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("it never got there")
				}
			}
			time.Sleep(20 * time.Millisecond) // the pid is in the file
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			b, _ := os.ReadFile(filepath.Join(dir, "pid"))
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL) // the sleep, which outlives grsh
			}
			return dir
		}
		log := func(dir string) string {
			b, _ := os.ReadFile(filepath.Join(dir, "log"))
			return string(b)
		}
		at := func(t *testing.T, dir, typed string, args ...string) (string, int) {
			t.Helper()
			return atTerminal(t, bin, dir, typed, args...)
		}

		dir := crashed(t)
		if r := run(t, bin, dir, "resume", "s.grsh"); r.code != 2 || !strings.Contains(r.stderr, "There is no terminal to ask what to do.") || !strings.Contains(r.stderr, "    --in-doubt=done    done, so go on after it\n") {
			t.Errorf("without a terminal: %+v", r)
		}
		screen, code := at(t, dir, "x\nd\nmy name\n", "resume", "s.grsh")
		if log(dir) != "a\nmy name\n" || code != 0 {
			t.Errorf("log %q, status %d, screen:\n%s", log(dir), code, screen)
		}
		if n := strings.Count(screen, "  [r]un it again  [d]one, so go on after it  [q]uit: "); n != 2 { // x is no answer
			t.Errorf("the question was put %d times:\n%s", n, screen)
		}

		dir = crashed(t)
		if screen, code := at(t, dir, "q\n", "resume", "s.grsh"); code != 2 || !strings.Contains(screen, "Nothing was run, and the run is as it was.") {
			t.Errorf("quit: status %d, screen:\n%s", code, screen)
		}
		// Ctrl+C at a question that comes in the middle of the script.
		writeScript(t, dir, "s.grsh", strings.Replace(src, "echo a", "echo b", 1))
		screen, _ = at(t, dir, "\x03", "resume", "s.grsh", "--in-doubt=done")
		if s := run(t, bin, dir, "runs", "show").stdout; !strings.Contains(s, "state    crashed") || strings.Contains(s, "attempts") || log(dir) != "a\n" {
			t.Errorf("Ctrl+C at a question: log %q, the run is\n%s\nscreen:\n%s", log(dir), s, screen)
		}
		if r := runIn(t, bin, dir, "piped\n", "resume", "s.grsh", "--in-doubt=done", "--from", "end"); r.code != 2 || !strings.Contains(r.stderr, "--from 2   run from here") {
			t.Errorf("%+v", r)
		}
		writeScript(t, dir, "go", "") // the command runs again, and need not sleep
		if r := runIn(t, bin, dir, "piped\n", "resume", "--from=2", "s.grsh"); r.code != 0 || log(dir) != "a\nb\npiped\n" {
			t.Errorf("%+v, log %q", r, log(dir))
		}
	})

	// interrupted runs grsh with args, and sends it a Ctrl+C when the file
	// `ready` is there and a little later. The pause is for a script that goes
	// on to a loop: there is nothing to see it by.
	interrupted := func(t *testing.T, dir string, args ...string) (stderr string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		var b bytes.Buffer
		cmd.Stderr = &b
		cmd.WaitDelay = 5 * time.Second
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		for deadline := time.Now().Add(10 * time.Second); !exists(dir, "ready"); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("it never got ready")
			}
		}
		time.Sleep(150 * time.Millisecond)
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGINT)
		late := time.AfterFunc(10*time.Second, func() { _ = cmd.Process.Kill() })
		defer late.Stop()
		_ = cmd.Wait()
		return b.String()
	}

	t.Run("ctrl+c in a command", func(t *testing.T) {
		dir := t.TempDir()
		writeScript(t, dir, "s.grsh", "defer func() {\n    echo clean >> log\n}()\necho a >> log\ntouch ready\ncommand sh -c 'test -e go || exec sleep 9'\necho b >> log\n")
		if s := interrupted(t, dir, "--journal", "s.grsh"); !strings.Contains(s, "s.grsh:6: command sh -c 'test -e go || exec sleep 9' was interrupted\n  2 commands done. 1 cleanup is waiting") {
			t.Errorf("it said:\n%s", s)
		}
		writeScript(t, dir, "go", "")
		r := run(t, bin, dir, "resume", "s.grsh")
		if b, _ := os.ReadFile(filepath.Join(dir, "log")); r.code != 0 || string(b) != "a\nb\nclean\n" {
			t.Errorf("%+v, log %q", r, b)
		}
	})

	// What a job had still to start is known however grsh came to its end, other than
	// by kill -9 (N-106).
	t.Run("ctrl+c with a job", func(t *testing.T) {
		dir := t.TempDir()
		writeScript(t, dir, "s.grsh", "command sh -c 'test -e go || exec sleep 3' && echo job >> log &\ntouch ready\ncommand sh -c 'test -e go || exec sleep 9'\nwait\necho b >> log\n")
		interrupted(t, dir, "--journal", "s.grsh")
		if s := run(t, bin, dir, "runs", "show").stdout; !strings.Contains(s, "\nnot started, since grsh was gone before it was their turn:\n  s.grsh:1  && echo job >> log &\n") {
			t.Errorf("the run is\n%s", s)
		}
		writeScript(t, dir, "go", "")
		r := run(t, bin, dir, "resume", "s.grsh", "--in-doubt=done")
		if b, _ := os.ReadFile(filepath.Join(dir, "log")); r.code != 0 || string(b) != "job\nb\n" {
			t.Errorf("%+v, log %q", r, b)
		}
	})
	t.Run("exec with a job", func(t *testing.T) {
		dir := t.TempDir()
		const quiet = " > /dev/null 2>&1" // or the job would keep our pipes open
		writeScript(t, dir, "s.grsh", "command sleep 1"+quiet+" && command touch y &\nexec true\n")
		run(t, bin, dir, "--journal", "s.grsh")
		if s := run(t, bin, dir, "runs", "show").stdout; !strings.Contains(s, "  s.grsh:1  && command touch y &\n") || !strings.Contains(s, "state    exec") {
			t.Errorf("the run is\n%s", s)
		}
		// If the exec fails, the job goes on, and in the end nothing is lost of it.
		writeScript(t, dir, "bad", "#!/nosuch/interpreter\n")
		writeScript(t, dir, "s.grsh", "command sleep 0.3"+quiet+" && command sleep 3"+quiet+" &\nexec ./bad\ncommand sleep 1\n")
		r := run(t, bin, dir, "--journal", "s.grsh")
		if s := run(t, bin, dir, "runs", "show").stdout; !strings.Contains(r.stderr, "not started") || strings.Contains(s, "not started") || !strings.Contains(s, "no end") {
			t.Errorf("%+v, the run is\n%s", r, s)
		}
	})

	// Nothing in such a loop is in the journal, so the way out of it has to be
	// another one than being asked for a command that did not run.
	for _, tc := range []struct {
		loop  string
		again bool // it takes another Ctrl+C
	}{{"for { time.Sleep(20 * time.Millisecond) }", false}, {"for {}", true}} {
		t.Run("ctrl+c in "+tc.loop, func(t *testing.T) {
			dir := t.TempDir()
			writeScript(t, dir, "s.grsh", "defer func() {\n    echo clean >> log\n}()\ntouch ready\n"+tc.loop+"\n")
			interrupted(t, dir, "--journal", "s.grsh")
			if tc.again {
				interrupted(t, dir, "abandon", "s.grsh")
			} else if r := run(t, bin, dir, "abandon", "s.grsh"); r.code != 0 {
				t.Errorf("%+v", r)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "log")); string(b) != "clean\n" {
				t.Errorf("log %q", b)
			}
		})
	}
}

// atTerminal runs grsh with a terminal, and types when it asks. It returns what is
// on the screen in the end, and the status.
func atTerminal(t *testing.T, bin, dir, typed string, args ...string) (screen string, code int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	f, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	late := time.AfterFunc(10*time.Second, func() {
		t.Error("it did not come to an end")
		_ = cmd.Process.Kill()
	})
	defer late.Stop()
	// Typed when it asks. Before that there is nobody to get a Ctrl+C.
	var b strings.Builder
	for buf := make([]byte, 4096); ; {
		n, err := f.Read(buf) // fails when the process is gone
		b.Write(buf[:n])
		if typed != "" && strings.Contains(b.String(), "[q]uit: ") {
			_, _ = f.WriteString(typed)
			typed = ""
		}
		if err != nil {
			break
		}
	}
	_ = cmd.Wait()
	return strings.ReplaceAll(b.String(), "\r\n", "\n"), cmd.ProcessState.ExitCode()
}
