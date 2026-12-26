package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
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
		} {
			if r := run(t, bin, dir, tc.args...); r.code != tc.code || !strings.Contains(r.stderr, tc.want) || r.stdout != "" {
				t.Errorf("%v: %+v", tc.args, r)
			}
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
