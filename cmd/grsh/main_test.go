package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildBinary compiles grsh once per test run.
func buildBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "grsh")
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

type result struct {
	stdout, stderr string
	code           int
}

func run(t *testing.T, bin string, dir string, args ...string) result {
	return runIn(t, bin, dir, "", args...)
}

func runIn(t *testing.T, bin string, dir string, stdin string, args ...string) result {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if stdin != "" { // or /dev/null, where a pipe with nothing in it is a pipe
		cmd.Stdin = strings.NewReader(stdin)
	}
	err := cmd.Run()
	code := 0
	if xe, ok := err.(*exec.ExitError); ok {
		code = xe.ExitCode()
	} else if err != nil {
		t.Fatalf("run %v: %v", args, err)
	}
	return result{so.String(), se.String(), code}
}

func writeScript(t *testing.T, dir, name, src string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(src), 0755); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestCLI covers exit codes and user-facing error text end to end.
func TestCLI(t *testing.T) {
	bin := buildBinary(t)
	dir := t.TempDir()

	t.Run("dash c", func(t *testing.T) {
		r := run(t, bin, dir, "-c", "echo cli ok")
		if r.stdout != "cli ok\n" || r.code != 0 {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("last command status propagates", func(t *testing.T) {
		// bash semantics: a script exits with its last command's status.
		if r := run(t, bin, dir, "-c", "false"); r.code != 1 {
			t.Errorf("-c false exited %d, want 1", r.code)
		}
		if r := run(t, bin, dir, "-c", "false; true"); r.code != 0 {
			t.Errorf("-c 'false; true' exited %d, want 0", r.code)
		}
	})

	// N-027: a script's exit status is whatever ran LAST, shell or Go. A
	// failure the script caught and handled in Go must not leak out as
	// the exit code, which is what bash does for a trailing `echo`.
	t.Run("go after a failure decides the exit code", func(t *testing.T) {
		cases := []struct {
			name, src string
			want      int
		}{
			{"handled capture", "out, err := $(grep zzz /dev/null)\nif err != nil {\n  fmt.Println(\"none\", out)\n}\n", 0},
			{"go after failed command", "ls /nonexistent-n027 2>/dev/null\nx := 5\nfmt.Println(x)\n", 0},
			{"unhandled capture last", "out, err := $(grep zzz /dev/null)\n", 1},
			{"failed command last", "x := 5\nls /nonexistent-n027 2>/dev/null\n", 1},
		}
		for _, tc := range cases {
			p := writeScript(t, dir, "n027.grsh", tc.src)
			if r := run(t, bin, dir, p); r.code != tc.want {
				t.Errorf("%s: exited %d, want %d (%+v)", tc.name, r.code, tc.want, r)
			}
		}
	})

	// grsh -x is xtrace(true) before the first line, whichever way the
	// script comes in, and the script can turn it off again.
	t.Run("dash x traces", func(t *testing.T) {
		const src = "f := \"a b\"\necho {f}\nxtrace(false)\necho quiet\n"
		p := writeScript(t, dir, "x.grsh", src)
		for name, r := range map[string]result{
			"script": run(t, bin, dir, "-x", p),
			"-c":     run(t, bin, dir, "-x", "-c", src),
			"stdin":  runIn(t, bin, dir, src, "-x"),
		} {
			if r.stdout != "a b\nquiet\n" || r.stderr != "+ echo 'a b'\n" || r.code != 0 {
				t.Errorf("%s: got %+v", name, r)
			}
		}
	})

	t.Run("version", func(t *testing.T) {
		r := run(t, bin, dir, "-version")
		if !strings.HasPrefix(r.stdout, "grsh ") {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("no args empty stdin exits 0", func(t *testing.T) {
		r := run(t, bin, dir)
		if r.code != 0 || r.stderr != "" {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("piped stdin runs as script", func(t *testing.T) {
		r := runIn(t, bin, dir, "msg := \"from stdin\"\necho {msg}\n")
		if r.code != 0 || r.stdout != "from stdin\n" {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("piped stdin exit code propagates", func(t *testing.T) {
		r := runIn(t, bin, dir, "exit 4\n")
		if r.code != 4 {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("shell parse error exits 1 with position", func(t *testing.T) {
		p := writeScript(t, dir, "bad_shell.grsh", "echo fine\necho \"unterminated\n")
		r := run(t, bin, dir, p)
		if r.code != 1 {
			t.Errorf("code = %d, want 1 (%+v)", r.code, r)
		}
		if !strings.Contains(r.stderr, "bad_shell.grsh:2") || !strings.Contains(r.stderr, "unterminated double quote") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})

	t.Run("go parse error exits 1 with position", func(t *testing.T) {
		p := writeScript(t, dir, "bad_go.grsh", "x := 1\ny := ]oops\n")
		r := run(t, bin, dir, p)
		if r.code != 1 || !strings.Contains(r.stderr, "bad_go.grsh:2") {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("runtime error exits 2 with position", func(t *testing.T) {
		p := writeScript(t, dir, "boom.grsh", "echo one\nfmt.Println(missing)\n")
		r := run(t, bin, dir, p)
		if r.code != 2 {
			t.Errorf("code = %d (%+v)", r.code, r)
		}
		if r.stdout != "one\n" {
			t.Errorf("stdout = %q", r.stdout)
		}
		if !strings.Contains(r.stderr, "boom.grsh:2") || !strings.Contains(r.stderr, "undefined: missing") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})

	t.Run("script exit code propagates", func(t *testing.T) {
		p := writeScript(t, dir, "five.grsh", "exit 5\n")
		if r := run(t, bin, dir, p); r.code != 5 {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("script args", func(t *testing.T) {
		p := writeScript(t, dir, "args.grsh", "echo $1-$#\n")
		r := run(t, bin, dir, p, "hi", "there")
		if r.stdout != "hi-2\n" {
			t.Errorf("got %+v", r)
		}
	})

	t.Run("shebang", func(t *testing.T) {
		p := writeScript(t, dir, "sb.grsh", "#!/usr/bin/env grsh\necho via shebang\n")
		cmd := exec.Command(p)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(bin)+":"+os.Getenv("PATH"))
		out, err := cmd.Output()
		if err != nil || string(out) != "via shebang\n" {
			t.Errorf("shebang: out=%q err=%v", out, err)
		}
	})

	t.Run("stack trace context with debug", func(t *testing.T) {
		p := writeScript(t, dir, "trace.grsh", "func inner() {\n    fmt.Println(nope)\n}\nfunc outer() {\n    inner()\n}\nouter()\n")
		r := run(t, bin, dir, "--debug", p)
		if r.code != 2 {
			t.Errorf("code = %d", r.code)
		}
		// serr field chain carries the script-level call trail.
		if !strings.Contains(r.stderr, "inner") || !strings.Contains(r.stderr, "outer") || !strings.Contains(r.stderr, "trace.grsh:2") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
}

// TestJobAtTheEnd: a background job runs, also if grsh has nothing more to do when
// it has launched it. Its processes are started by a goroutine, which os.Exit and
// exec both put an end to.
func TestJobAtTheEnd(t *testing.T) {
	bin := buildBinary(t)
	t.Setenv("HOME", t.TempDir()) // for the journal, and not for the build, which has a cache there
	for _, tc := range []struct {
		name, src string
		args      []string
	}{
		{"last line", `command sh -c "echo x > y" &`, nil},
		{"before exit", "command sh -c 'echo x > y' &\nexit 0", nil},
		{"before a panic", "command sh -c 'echo x > y' &\npanic(1)", nil},
		{"before exec", "command sh -c 'echo x > y' &\nexec true", nil},
		{"builtin", "echo x > y &", nil},
		{"every stage", "command echo x | command cat | command cat | command cat > y &", nil},
		{"builtin into a pipe", "type ls | command cat > y &", nil},
		{"several", "command true &\ncommand true &\ncommand sh -c 'echo x > y' &", nil},
		{"recorded", `command sh -c "echo x > y" &`, []string{"--journal"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			writeScript(t, dir, "s.grsh", tc.src+"\n")
			r := run(t, bin, dir, append(tc.args, "s.grsh")...)
			if !comes(dir, "y") {
				t.Errorf("the job did not run: %+v", r)
			}
			if strings.Contains(r.stderr, "not started") {
				t.Errorf("stderr %q", r.stderr)
			}
		})
	}

	// It is held back until the resume is sure to go on, and that is when the
	// script is over.
	t.Run("resumed", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		// The stages take longer to start than the recording to close.
		writeScript(t, dir, "s.grsh", "command sh -c 'test -e go || exec sleep 2; echo x' 2> /dev/null "+strings.Repeat("| command cat ", 40)+"> y &\n")
		run(t, bin, dir, "--journal", "s.grsh")
		writeScript(t, dir, "go", "")
		if r := run(t, bin, dir, "resume", "s.grsh", "--from=end", "--in-doubt=rerun"); r.code != 0 || !comes(dir, "y") {
			t.Errorf("the job did not run: %+v", r)
		}
	})

	// Nobody is ever going to write to the fifo. That is said, once, and does not
	// keep grsh for good.
	t.Run("stuck", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeScript(t, dir, "s.grsh", "command cat < fifo &\necho on\n")
		begin := time.Now()
		r := run(t, bin, dir, "--journal", "s.grsh")
		if r.code != 0 || r.stdout != "on\n" || r.stderr != "grsh: not started, as it still waits to open a file: cat &\n" {
			t.Errorf("%+v", r)
		}
		if took := time.Since(begin); took > 5*time.Second {
			t.Errorf("it took %s", took)
		}
	})
}

// comes waits for a file with something in it.
func comes(dir, name string) bool {
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.Size() > 0 {
			return true
		}
	}
	return false
}
