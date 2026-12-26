package shellexec

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/rohanthewiz/serr"
)

// The builtins N-003 asked for: the directory stack, type, history and
// exec as real builtins, and echo, true, false, pwd and `:` run inside
// the shell instead of forking.
//
// Why the second group is a table of its own rather than more entries in
// builtinNames: each of them also exists as a program, and `command echo`
// must still reach that program; and each one is a stage builtin by
// nature (no stdin, no state), which stageBuiltin reads from here. As a
// simple command they save the fork (~1.2ms each, 360ms for 300 `true`s);
// in a pipeline or a background job they run as a recorded stage
// (stage.go, N-047), so `echo -e` means bash's echo everywhere -- before
// N-047 a pipeline ran the platform's /bin/echo, which on macOS prints
// the "-e".

// inProcess are the commands run inside the shell in every position: as
// a simple command directly, and as a pipeline or background stage
// through a recording. `command NAME` runs the program of the same name.
//
// printf, test and [ joined in N-058 (printf.go, testcmd.go). They save
// the fork in the shapes scripts repeat: `[ -f x ] && ...` chains and
// `printf ... | cmd`.
var inProcess = map[string]func(args []string, stdio Stdio) (int, error){
	"true":   func([]string, Stdio) (int, error) { return 0, nil },
	":":      func([]string, Stdio) (int, error) { return 0, nil },
	"false":  func([]string, Stdio) (int, error) { return 1, nil },
	"echo":   builtinEcho,
	"printf": builtinPrintf,
	"test":   builtinTest,
	"[":      builtinBracket,
	// Not State.Getwd, as there is no State here. What sets State.Dir sees to
	// this command as well (journal.Plan.Begin).
	"pwd": func(_ []string, stdio Stdio) (int, error) {
		dir, err := os.Getwd()
		if err != nil {
			return userErr(stdio, serr.Wrap(err, "op", "pwd"))
		}
		fmt.Fprintln(stdio.Out, dir)
		return 0, nil
	},
}

// builtinEcho is bash's builtin echo: -n drops the newline, -e turns on
// backslash escapes, -E (the default) turns them off, and the flags may
// be combined (-ne). An argument is a flag only while every argument
// before it was one and it consists of nothing but those letters, so
// `echo -x` and `echo - n` print as written.
//
// That is a superset of macOS's /bin/echo, which knows only -n; GNU
// coreutils' echo matches it. `command echo` runs the platform's.
func builtinEcho(args []string, stdio Stdio) (int, error) {
	newline, escapes := true, false
	for len(args) > 0 && isEchoFlags(args[0]) {
		for _, c := range args[0][1:] {
			switch c {
			case 'n':
				newline = false
			case 'e':
				escapes = true
			case 'E':
				escapes = false
			}
		}
		args = args[1:]
	}
	s := strings.Join(args, " ")
	if escapes {
		var stop bool
		s, stop = echoEscapes(s)
		if stop {
			newline = false
		}
	}
	if newline {
		s += "\n"
	}
	if _, err := io.WriteString(stdio.Out, s); err != nil {
		return 1, nil // a closed stdout fails echo with status 1, as /bin/echo's does
	}
	return 0, nil
}

func isEchoFlags(a string) bool {
	if len(a) < 2 || a[0] != '-' {
		return false
	}
	for _, c := range a[1:] {
		if c != 'n' && c != 'e' && c != 'E' {
			return false
		}
	}
	return true
}

// echoEscapes expands echo -e's escapes. \c ends the output there, with
// no newline; stop reports that it was seen.
func echoEscapes(s string) (out string, stop bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; c {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'v':
			b.WriteByte('\v')
		case 'e', 'E':
			b.WriteByte(0x1b)
		case '\\':
			b.WriteByte('\\')
		case 'c':
			return b.String(), true
		case '0', 'x':
			// \0nnn (up to three octal digits) and \xHH (up to two hex).
			base, maxDigits := 8, 3
			if c == 'x' {
				base, maxDigits = 16, 2
			}
			j := i + 1
			for j < len(s) && j-(i+1) < maxDigits && isDigitIn(s[j], base) {
				j++
			}
			if c == 'x' && j == i+1 {
				b.WriteString(`\x`) // no digits: printed as written
				continue
			}
			n, _ := strconv.ParseUint(s[i+1:j], base, 8)
			b.WriteByte(byte(n))
			i = j - 1
		default:
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	return b.String(), false
}

func isDigitIn(c byte, base int) bool {
	switch {
	case c >= '0' && c <= '7':
		return true
	case c == '8' || c == '9':
		return base == 16
	case (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F'):
		return base == 16
	}
	return false
}

// ---- directory stack ----

// builtinPushd is bash's pushd for the forms people type: `pushd dir`
// (remember here, go there), bare `pushd` (swap with the top), `pushd
// +N` (rotate the Nth entry to the top). It prints the stack afterwards,
// as bash does.
func builtinPushd(st *State, args []string, stdio Stdio) (int, error) {
	here, _ := st.Getwd()
	switch {
	case len(args) == 0:
		if len(st.DirStack) == 0 {
			return userErr(stdio, serr.New("pushd: no other directory"))
		}
		top := st.DirStack[len(st.DirStack)-1]
		if code, _ := builtinCd(st, []string{top}, stdio); code != 0 {
			return code, nil
		}
		st.DirStack[len(st.DirStack)-1] = here
	case strings.HasPrefix(args[0], "+") && len(args[0]) > 1:
		n, err := strconv.Atoi(args[0][1:])
		full := dirsList(st, here)
		if err != nil || n < 0 || n >= len(full) {
			return userErr(stdio, serr.New("pushd: "+args[0]+": directory stack index out of range"))
		}
		// Rotate so entry n is first: full[n:] + full[:n].
		rot := append(append([]string{}, full[n:]...), full[:n]...)
		if code, _ := builtinCd(st, []string{rot[0]}, stdio); code != 0 {
			return code, nil
		}
		st.DirStack = reverse(rot[1:])
	default:
		if code, _ := builtinCd(st, []string{args[0]}, stdio); code != 0 {
			return code, nil
		}
		st.DirStack = append(st.DirStack, here)
	}
	return builtinDirs(st, nil, stdio)
}

// builtinPopd leaves the current directory for the top of the stack.
func builtinPopd(st *State, args []string, stdio Stdio) (int, error) {
	if len(st.DirStack) == 0 {
		return userErr(stdio, serr.New("popd: directory stack empty"))
	}
	top := st.DirStack[len(st.DirStack)-1]
	if code, _ := builtinCd(st, []string{top}, stdio); code != 0 {
		return code, nil
	}
	st.DirStack = st.DirStack[:len(st.DirStack)-1]
	return builtinDirs(st, nil, stdio)
}

// builtinDirs prints the stack, current directory first, $HOME as ~.
// `dirs -c` clears it; `dirs -v` numbers it one per line.
func builtinDirs(st *State, args []string, stdio Stdio) (int, error) {
	here, _ := st.Getwd()
	verbose := false
	for _, a := range args {
		switch a {
		case "-c":
			st.DirStack = nil
			return 0, nil
		case "-v":
			verbose = true
		default:
			return userErr(stdio, serr.New("dirs: unsupported option "+a))
		}
	}
	full := dirsList(st, here)
	for i := range full {
		full[i] = tildeAbbrev(full[i])
	}
	if verbose {
		for i, d := range full {
			fmt.Fprintf(stdio.Out, "%2d  %s\n", i, d)
		}
		return 0, nil
	}
	fmt.Fprintln(stdio.Out, strings.Join(full, " "))
	return 0, nil
}

// dirsList is the stack as dirs shows it: here, then the most recently
// pushed first. DirStack itself is kept oldest-first, so a push is an
// append.
func dirsList(st *State, here string) []string {
	return append([]string{here}, reverse(st.DirStack)...)
}

func reverse(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

func tildeAbbrev(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+string(filepath.Separator)); ok {
		return "~/" + rest
	}
	return p
}

// ---- type ----

// builtinType says what each name would run as, in the order the shell
// resolves it: an alias, a builtin, a Go function the session knows (a
// shell line can call one through {expr}, and a typed name at the prompt
// may be one), then the first match on $PATH. Status 1 if any name is
// none of those, as in bash.
func builtinType(st *State, args []string, stdio Stdio) (int, error) {
	if len(args) == 0 {
		return userErr(stdio, serr.New("type: usage: type name [name ...]"))
	}
	status := 0
	for _, name := range args {
		switch {
		case st.Aliases[name] != "":
			fmt.Fprintf(stdio.Out, "%s is aliased to `%s'\n", name, st.Aliases[name])
		case isBuiltin(name) || inProcess[name] != nil || name == "command" || name == "kill":
			fmt.Fprintf(stdio.Out, "%s is a shell builtin\n", name)
		case st.GoName != nil && st.GoName(name):
			fmt.Fprintf(stdio.Out, "%s is a Go function\n", name)
		case isRefused(name):
			// What `read` would do is refuse, so that is the answer,
			// not the /usr/bin/read the lookup below would find.
			fmt.Fprintf(stdio.Err, "grsh: type: %s: not a grsh command — %s\n", name, bashHints[name])
			status = 1
		default:
			if p, err := exec.LookPath(name); err == nil {
				fmt.Fprintf(stdio.Out, "%s is %s\n", name, p)
				continue
			}
			fmt.Fprintf(stdio.Err, "grsh: type: %s: not found\n", name)
			status = 1
		}
	}
	return status, nil
}

// commandOption reports whether argv is `command` with an option, which asks
// about a name instead of running it: `command -v fzf`. That form is a builtin
// like `type`. Every other use of `command` is a prefix that callers strip.
func commandOption(argv []string) bool {
	return len(argv) > 1 && argv[0] == "command" && strings.HasPrefix(argv[1], "-")
}

// builtinCommand is `command -v name...`, the portable way for a script to ask
// whether a program is there: it prints what the name would run, and nothing
// for one that is not there, with status 1. A program gives its path, an alias
// its definition, and a builtin or Go function just its name. `-V` is `type`.
//
// It used to be taken for the prefix, and looked for a program named `-v`. So
// `command -v fzf && ...` said "not found" for a program that was (N-080).
func builtinCommand(st *State, args []string, stdio Stdio) (int, error) {
	if args[0] == "-V" {
		return builtinType(st, args[1:], stdio)
	}
	if args[0] != "-v" || len(args) == 1 {
		return userErr(stdio, serr.New("command: usage: command -v name, command -V name, or command cmd ...", "got", args[0]))
	}
	status := 0
	for _, name := range args[1:] {
		switch {
		case st.Aliases[name] != "":
			fmt.Fprintf(stdio.Out, "alias %s='%s'\n", name, st.Aliases[name])
			continue
		case isBuiltin(name) || inProcess[name] != nil || name == "command" || name == "kill",
			st.GoName != nil && st.GoName(name):
			fmt.Fprintln(stdio.Out, name)
			continue
		case !isRefused(name): // `read` runs nothing, whatever $PATH has
			if p, err := exec.LookPath(name); err == nil {
				fmt.Fprintln(stdio.Out, p)
				continue
			}
		}
		status = 1
	}
	return status, nil
}

// ---- history ----

// builtinHistory lists the session's input units, numbered, oldest first;
// `history N` shows the last N. The units come from st.History, which the
// REPL sets; a script has none and prints nothing, as bash's
// non-interactive history does.
func builtinHistory(st *State, args []string, stdio Stdio) (int, error) {
	if st.History == nil {
		return 0, nil
	}
	units := st.History()
	start := 0
	if len(args) > 0 {
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 0 {
			return userErr(stdio, serr.New("history: numeric argument required", "got", args[0]))
		}
		start = max(len(units)-n, 0)
	}
	for i := start; i < len(units); i++ {
		// A multi-line unit is shown on its lines, indented under its
		// number, so the listing stays one entry per number.
		fmt.Fprintf(stdio.Out, "%5d  %s\n", i+1, strings.ReplaceAll(units[i], "\n", "\n       "))
	}
	return 0, nil
}

// ---- exec ----

// builtinExec replaces the shell with a program, as bash's does: the
// process becomes cmd, with the same pid, environment and descriptors.
//
// Two forms are refused rather than half-done. In an embedded session the
// process is the HOST's, and replacing it is not the session's to do. And
// `exec >log` -- redirecting the shell's own descriptors with no command
// -- would need redirections that outlive one command, which grsh does
// not have.
func builtinExec(st *State, args []string, stdio Stdio) (int, error) {
	if st.Embedded {
		return userErr(stdio, serr.New("exec: not available in an embedded session (it would replace the host process)"))
	}
	if len(args) == 0 {
		return userErr(stdio, serr.New("exec: a command is required (redirecting the shell's own descriptors is not supported)"))
	}
	path, err := exec.LookPath(args[0])
	if err != nil {
		return externalStatus(stdio, args[0], err)
	}
	// The goroutines that start the jobs do not survive it.
	st.SettleJobs(stdio.Err)
	// Exec does not return on success. On failure the shell carries on,
	// which is bash's behaviour for a non-interactive shell with execfail.
	// So do the jobs then. SettleJobs has said that the rest of `a && b &` is
	// not started, which was true, and the message below says why it may be yet.
	err = syscall.Exec(path, args, os.Environ())
	st.Jobs.Unsettle()
	return userErr(stdio, serr.Wrap(err, "op", "exec "+args[0]))
}
