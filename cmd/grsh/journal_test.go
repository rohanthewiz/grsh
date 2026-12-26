package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestJournal is `grsh --journal` and `grsh runs` from outside: what a user
// sees, and what is left of a run that did not get to its end. What is recorded
// has its tests in internal/journal.
func TestJournal(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".grsh_runs")
	dir := t.TempDir()
	// show is what `grsh runs show` prints, which is about the newest run.
	show := func(t *testing.T) string {
		t.Helper()
		r := run(t, bin, dir, "runs", "show")
		if r.code != 0 {
			t.Fatalf("runs show: %d %s", r.code, r.stderr)
		}
		return r.stdout
	}
	wantIn := func(t *testing.T, got string, wants ...string) {
		t.Helper()
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("no %q in:\n%s", w, got)
			}
		}
	}

	t.Run("nothing recorded", func(t *testing.T) {
		if r := run(t, bin, dir, "runs"); r.code != 0 || !strings.Contains(r.stdout, "No runs yet") {
			t.Errorf("%+v", r)
		}
		writeScript(t, dir, "bad.grsh", "echo a\nif {\n")
		if r := run(t, bin, dir, "--journal", "bad.grsh"); r.code != 1 || r.stdout != "" {
			t.Errorf("a syntax error: %+v", r)
		}
		if r := run(t, bin, dir, "--journal", "missing.grsh"); r.code != run(t, bin, dir, "missing.grsh").code {
			t.Errorf("a missing script: %+v", r)
		}
		if left, _ := os.ReadDir(root); len(left) > 0 {
			t.Errorf("a script that never ran left %v", left)
		}
	})

	t.Run("a run", func(t *testing.T) {
		writeScript(t, dir, "ok.grsh", "source lib.grsh\nls nothere 2> /dev/null\necho {args()[0]}\n")
		writeScript(t, dir, "lib.grsh", "echo from lib\n")
		r := run(t, bin, dir, "--journal", "ok.grsh", "my arg")
		if r.code != 0 || r.stdout != "from lib\nmy arg\n" {
			t.Errorf("%+v", r)
		}
		// stderr is the report and nothing else.
		if ok, _ := regexp.MatchString(`^grsh: 1 command failed, and the script went on:\n`+
			`  ok.grsh:2  status \d+  ls nothere 2> /dev/null\n  All of it:               grsh runs show [a-z2-7]{4}\n  Again from one of them:  grsh resume [a-z2-7]{4} --from LINE\n$`, r.stderr); !ok {
			t.Errorf("reported:\n%s", r.stderr)
		}
		wantIn(t, show(t), "ok.grsh 'my arg'", "state    ok, after ", "lib.grsh:1  ok ", "echo from lib")
		wantIn(t, run(t, bin, dir, "runs").stdout, "-ok-", "ok.grsh 'my arg'")

		// Nobody else can read any of it.
		files := 0
		err := filepath.Walk(root, func(path string, fi os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			files++
			if fi.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s has mode %v", path, fi.Mode())
			}
			return nil
		})
		if err != nil || files < 6 {
			t.Errorf("%d files, %v", files, err)
		}
	})

	t.Run("a script that fails", func(t *testing.T) {
		writeScript(t, dir, "fail.grsh", "errexit(true)\ncommand sh -c 'exit 7'\necho never\n")
		if r := run(t, bin, dir, "--journal", "fail.grsh"); r.code != 7 || r.stdout != "" ||
			r.stderr != "grsh: fail.grsh:2: command sh -c 'exit 7' failed (status 7)\n  0 commands done.\n  grsh resume fail.grsh    continue from line 2\n" {
			t.Errorf("%+v", r)
		}
		wantIn(t, show(t), "failed (7)", "status 7")
		writeScript(t, dir, "goerr.grsh", "xs := []int{1}\necho {xs[3]}\nn := xs[4]\necho {n}\n")
		plain, r := run(t, bin, dir, "goerr.grsh"), run(t, bin, dir, "--journal", "goerr.grsh")
		if r.code != plain.code || !strings.HasPrefix(r.stderr, plain.stderr) {
			t.Errorf("%+v, without a journal %+v", r, plain)
		}
		wantIn(t, show(t), "state    error, after ", "out of range")
	})

	t.Run("exec", func(t *testing.T) {
		writeScript(t, dir, "exec.grsh", "echo a\nexec echo b\n")
		if r := run(t, bin, dir, "--journal", "exec.grsh"); r.code != 0 || r.stdout != "a\nb\n" {
			t.Errorf("%+v", r)
		}
		wantIn(t, show(t), "state    exec\n")
	})

	// started runs a script that says so and then sleeps, and calls f with the
	// process once it is asleep.
	started := func(t *testing.T, name string, f func(p *os.Process)) error {
		t.Helper()
		writeScript(t, dir, name, "sleep 6 &\nsleep 6 &\nsleep 5\necho never > never\n")
		cmd := exec.Command(bin, "--journal", name)
		cmd.Dir = dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		// The sleep is in the group and outlives grsh in some of these.
		defer syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			// By its name too: until it has begun, the newest is the one before.
			if s := show(t); strings.Contains(s, name) && strings.Contains(s, "sleep 5") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the script never got to its sleep")
			}
		}
		f(cmd.Process)
		err := cmd.Wait()
		if _, serr := os.Stat(filepath.Join(dir, "never")); serr == nil {
			t.Error("the script went on")
		}
		return err
	}
	diedOf := func(t *testing.T, err error, sig syscall.Signal) {
		t.Helper()
		xe, ok := err.(*exec.ExitError)
		if !ok || xe.Sys().(syscall.WaitStatus).Signal() != sig {
			t.Errorf("ended by %v, not by %v", err, sig)
		}
	}

	t.Run("going on, and then killed", func(t *testing.T) {
		err := started(t, "crash.grsh", func(p *os.Process) {
			wantIn(t, show(t), "state    running", "running")
			id := regexp.MustCompile(`run +(\S+)`).FindStringSubmatch(show(t))[1]
			if r := run(t, bin, dir, "runs", "rm", id); r.code != 1 || !strings.Contains(r.stderr, "still going on") {
				t.Errorf("rm of a live run: %+v", r)
			}
			p.Kill()
		})
		diedOf(t, err, syscall.SIGKILL)
		wantIn(t, show(t), "state    crashed", "no end", "may have done its work")
	})
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			// To the group, as a terminal does it. The sleep dies of it too, and
			// then it is a race whether the script gets to its next line.
			err := started(t, "sig"+strconv.Itoa(int(sig))+".grsh", func(p *os.Process) { _ = syscall.Kill(-p.Pid, sig) })
			diedOf(t, err, sig)
			wantIn(t, show(t), "state    interrupted, after ")
		})
	}

	t.Run("rm", func(t *testing.T) {
		ids, _ := os.ReadDir(root)
		if r := run(t, bin, dir, "runs", "rm", ids[0].Name(), "nosuch"); r.code != 1 || !strings.Contains(r.stderr, `no run "nosuch"`) {
			t.Errorf("%+v", r)
		}
		if left, _ := os.ReadDir(root); len(left) != len(ids) {
			t.Error("one was removed, though the other name was wrong")
		}
		name := ids[0].Name()
		if r := run(t, bin, dir, "runs", "rm", name[len(name)-4:]); r.code != 0 {
			t.Errorf("%+v", r)
		}
		if left, _ := os.ReadDir(root); len(left) != len(ids)-1 {
			t.Errorf("%d runs were %d", len(left), len(ids))
		}
	})

	t.Run("refused", func(t *testing.T) {
		for _, args := range [][]string{{"--journal"}, {"--journal", "-c", "echo a"}, {"runs", "nosuch"}, {"runs", "rm"}} {
			if r := run(t, bin, dir, args...); r.code != 2 || r.stdout != "" || r.stderr == "" {
				t.Errorf("%v: %+v", args, r)
			}
		}
		// No record, no run: somebody asked for one.
		t.Setenv("HOME", filepath.Join(dir, "ok.grsh"))
		if r := run(t, bin, dir, "--journal", "ok.grsh", "x"); r.code != 2 || r.stdout != "" || !strings.HasPrefix(r.stderr, "grsh: --journal: ") {
			t.Errorf("without a home: %+v", r)
		}
	})
}
