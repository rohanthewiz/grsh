package shellexec

// test and [ as builtins (N-058).
//
// Entries in the inProcess table, so `[ -f x ] && ...` costs no fork in
// any position (simple command, pipeline stage, background job). Before,
// each one ran /bin/[ -- about a millisecond apiece, which adds up in a
// loop of file checks.
//
// The evaluator is a port of bash 5's test.c, not a fresh grammar, because
// test's grammar is ambiguous and every shell resolves it by special
// cases. `[ -n ]` is a one-argument string test (true), not -n missing
// its operand; `[ ! = x ]` compares "!" with "x"; `[ ! -a f ]` is "!" AND
// "f". POSIX fixes the meaning by argument count, and bash follows it:
//
//	args   meaning
//	0      false
//	1      true if the argument is non-empty
//	2      ! X            negation of the one-argument test
//	       -op X          a unary operator
//	3      X binop Y      a binary operator (checked first: [ ! = ! ] is a comparison)
//	       X -a Y, X -o Y both/either non-empty
//	       ! X Y          negation of the two-argument test
//	       ( X )          the one-argument test
//	4      ! X Y Z        negation of the three-argument test
//	       ( X Y )        the two-argument test
//	5+     the expression grammar below (bash's, past POSIX)
//
//	expr  ::= and ( -o expr )?          -o binds loosest
//	and   ::= term ( -a and )?
//	term  ::= ! term | ( expr ) | X binop Y | -op X | X
//
// Both sides of -a and -o are evaluated (bash does not short-circuit
// here), which matters only for which error a bad expression reports.
//
// Status: 0 true, 1 false, 2 for a malformed expression, with bash's
// wording ("[: x: unary operator expected").
//
// What is left out, with a message rather than a wrong answer: -v NAME
// and -R NAME ask about shell variables, and grsh's variables are Go; -o
// OPTION asks about shell options, and grsh's are the Go calls
// errexit(true) and pipefail(true).

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// builtinTest is `test EXPR`.
func builtinTest(args []string, stdio Stdio) (int, error) {
	return runTest("test", args, stdio)
}

// builtinBracket is `[ EXPR ]`: test whose last argument must be "]".
func builtinBracket(args []string, stdio Stdio) (int, error) {
	if len(args) == 0 || args[len(args)-1] != "]" {
		fmt.Fprintln(stdio.Err, "grsh: [: missing `]'")
		return 2, nil
	}
	return runTest("[", args[:len(args)-1], stdio)
}

func runTest(name string, args []string, stdio Stdio) (int, error) {
	t := &tester{argv: args, stdio: stdio, bracket: name == "["}
	ok, err := t.eval()
	switch {
	case err != nil:
		fmt.Fprintf(stdio.Err, "grsh: %s: %s\n", name, err)
		return 2, nil
	case ok:
		return 0, nil
	}
	return 1, nil
}

// testError is a malformed expression; its text is bash's.
type testError string

func (e testError) Error() string { return string(e) }

const errArgExpected = testError("argument expected")

// tester is one evaluation: the arguments (without [ and ]) and the index
// of the next one to read, which is test.c's pos.
type tester struct {
	argv  []string
	pos   int
	stdio Stdio // -t asks about the builtin's own stdin, stdout and stderr
	// bracket is set for [, whose closing ] bash keeps in its argument
	// array past the end: an unclosed ( then reports "found ]".
	bracket bool
}

// eval is test.c's posixtest plus the trailing-argument check of
// test_command: the argument-count cases, then the full grammar.
func (t *tester) eval() (bool, error) {
	n := len(t.argv)
	var v bool
	var err error
	switch {
	case n == 0:
		return false, nil
	case n == 1:
		return t.argv[0] != "", nil
	case n == 2:
		v, err = t.two()
	case n == 3:
		v, err = t.three()
	case n == 4 && t.argv[0] == "!":
		t.pos = 1
		v, err = t.three()
		v = !v
	case n == 4 && t.argv[0] == "(" && t.argv[3] == ")":
		t.pos = 1
		v, err = t.two()
	default:
		v, err = t.expr()
	}
	if err != nil {
		return false, err
	}
	// Only the grammar can stop short of the end; the counted forms
	// consume everything.
	if t.pos < n {
		if strings.HasPrefix(t.argv[t.pos], "-") {
			return false, testError("syntax error: `" + t.argv[t.pos] + "' unexpected")
		}
		return false, testError("too many arguments")
	}
	return v, nil
}

// two is the two-argument test at pos: `! X` or `-op X`.
func (t *tester) two() (bool, error) {
	a0, a1 := t.argv[t.pos], t.argv[t.pos+1]
	t.pos = len(t.argv)
	switch {
	case a0 == "!":
		return a1 == "", nil
	case isUnaryTestOp(a0):
		return t.unary(a0, a1)
	}
	return false, testError(a0 + ": unary operator expected")
}

// three is the three-argument test at pos. The order of the checks is the
// disambiguation: a binary operator in the middle wins over everything.
func (t *tester) three() (bool, error) {
	a0, a1, a2 := t.argv[t.pos], t.argv[t.pos+1], t.argv[t.pos+2]
	switch {
	case isBinaryTestOp(a1):
		t.pos = len(t.argv)
		return t.binary(a0, a1, a2)
	case a1 == "-a":
		t.pos = len(t.argv)
		return a0 != "" && a2 != "", nil
	case a1 == "-o":
		t.pos = len(t.argv)
		return a0 != "" || a2 != "", nil
	case a0 == "!":
		t.pos++
		v, err := t.two()
		return !v, err
	case a0 == "(" && a2 == ")":
		t.pos = len(t.argv)
		return a1 != "", nil
	}
	return false, testError(a1 + ": binary operator expected")
}

// expr, and and term are the grammar in the file comment.
func (t *tester) expr() (bool, error) {
	if t.pos >= len(t.argv) {
		return false, errArgExpected
	}
	v, err := t.and()
	if err != nil || t.pos >= len(t.argv) || t.argv[t.pos] != "-o" {
		return v, err
	}
	t.pos++
	w, err := t.expr()
	return v || w, err
}

func (t *tester) and() (bool, error) {
	v, err := t.term()
	if err != nil || t.pos >= len(t.argv) || t.argv[t.pos] != "-a" {
		return v, err
	}
	t.pos++
	w, err := t.and()
	return v && w, err
}

func (t *tester) term() (bool, error) {
	n := len(t.argv)
	if t.pos >= n {
		return false, errArgExpected
	}
	switch a := t.argv[t.pos]; {
	case a == "!":
		// A run of !s; an odd number negates the term after it.
		neg := false
		for t.pos < n && t.argv[t.pos] == "!" {
			t.pos++
			neg = !neg
		}
		v, err := t.term()
		return v != neg, err
	case a == "(":
		t.pos++
		v, err := t.expr()
		if err != nil {
			return false, err
		}
		if t.pos >= n {
			if t.bracket {
				return false, testError("`)' expected, found ]")
			}
			return false, testError("`)' expected")
		}
		if t.argv[t.pos] != ")" {
			return false, testError("`)' expected, found " + t.argv[t.pos])
		}
		t.pos++
		return v, nil
	case t.pos+3 <= n && isBinaryTestOp(t.argv[t.pos+1]):
		t.pos += 3
		return t.binary(a, t.argv[t.pos-2], t.argv[t.pos-1])
	case t.pos+2 <= n && isUnaryTestOp(a):
		t.pos++
		// -t's operand is optional in the grammar (bash): one that is not
		// a number is left for whatever follows, and the test is false.
		if a == "-t" {
			if _, ok := testInt(t.argv[t.pos]); !ok {
				return false, nil
			}
		}
		t.pos++
		return t.unary(a, t.argv[t.pos-1])
	}
	t.pos++
	return t.argv[t.pos-1] != "", nil
}

// isUnaryTestOp is test.c's test_unop: every operator bash knows, so that
// the argument-count rules parse a line as bash would even where grsh
// then declines the operator (-o, -v, -R).
func isUnaryTestOp(s string) bool {
	return len(s) == 2 && s[0] == '-' && strings.IndexByte("abcdefghknoprstuvwxzGLNORS", s[1]) >= 0
}

func isBinaryTestOp(s string) bool {
	switch s {
	case "=", "==", "!=", "<", ">",
		"-nt", "-ot", "-ef", "-eq", "-ne", "-lt", "-le", "-gt", "-ge":
		return true
	}
	return false
}

// binary evaluates X op Y.
func (t *tester) binary(x, op, y string) (bool, error) {
	switch op {
	case "=", "==":
		return x == y, nil
	case "!=":
		return x != y, nil
	case "<":
		return x < y, nil // byte order, as bash's test (not [[) compares
	case ">":
		return x > y, nil
	case "-nt", "-ot", "-ef":
		return fileCompare(x, op, y), nil
	}
	l, ok := testInt(x)
	if !ok {
		return false, testError(x + ": integer expression expected")
	}
	r, ok := testInt(y)
	if !ok {
		return false, testError(y + ": integer expression expected")
	}
	switch op {
	case "-eq":
		return l == r, nil
	case "-ne":
		return l != r, nil
	case "-lt":
		return l < r, nil
	case "-le":
		return l <= r, nil
	case "-gt":
		return l > r, nil
	}
	return l >= r, nil // -ge
}

// testInt is bash's legal_number: a base-10 integer, optionally signed,
// with blanks allowed around it. No 0x, no arithmetic, nothing past 64
// bits (all "integer expression expected").
func testInt(s string) (int64, bool) {
	s = strings.TrimRight(strings.TrimLeft(s, cSpace), " \t")
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

// fileCompare is -nt, -ot and -ef, following symlinks as stat does.
// A file that exists is newer than one that does not.
func fileCompare(x, op, y string) bool {
	fx, errX := os.Stat(x)
	fy, errY := os.Stat(y)
	switch op {
	case "-nt":
		return (errX == nil && errY != nil) || (errX == nil && errY == nil && fx.ModTime().After(fy.ModTime()))
	case "-ot":
		return (errX != nil && errY == nil) || (errX == nil && errY == nil && fx.ModTime().Before(fy.ModTime()))
	}
	return errX == nil && errY == nil && os.SameFile(fx, fy) // -ef
}

// unary evaluates -op X. A file that cannot be stat'd fails every file
// test rather than raising an error, as in every shell.
func (t *tester) unary(op, x string) (bool, error) {
	switch op {
	case "-z":
		return x == "", nil
	case "-n":
		return x != "", nil
	case "-t":
		fd, ok := testInt(x)
		return ok && t.isTerminal(fd), nil
	case "-o":
		return false, testError("-o: shell options are not supported (grsh's are Go calls: errexit(true), pipefail(true))")
	case "-v", "-R":
		return false, testError(op + ": not supported: variables are Go")
	case "-h", "-L":
		fi, err := os.Lstat(x)
		return err == nil && fi.Mode()&os.ModeSymlink != 0, nil
	case "-r":
		return accessible(x, unix.R_OK), nil
	case "-w":
		return accessible(x, unix.W_OK), nil
	case "-x":
		return accessible(x, unix.X_OK), nil
	case "-O", "-G", "-N":
		var st unix.Stat_t
		if unix.Stat(x, &st) != nil {
			return false, nil
		}
		switch op {
		case "-O":
			return int(st.Uid) == os.Geteuid(), nil
		case "-G":
			return int(st.Gid) == os.Getegid(), nil
		}
		// -N, "modified since it was last read": bash's mtime >= atime.
		return st.Mtim.Nano() >= st.Atim.Nano(), nil
	}

	fi, err := os.Stat(x)
	if err != nil {
		return false, nil
	}
	m := fi.Mode()
	switch op {
	case "-f":
		return m.IsRegular(), nil
	case "-d":
		return m.IsDir(), nil
	case "-s":
		return fi.Size() > 0, nil
	case "-b":
		return m&os.ModeDevice != 0 && m&os.ModeCharDevice == 0, nil
	case "-c":
		return m&os.ModeCharDevice != 0, nil
	case "-p":
		return m&os.ModeNamedPipe != 0, nil
	case "-S":
		return m&os.ModeSocket != 0, nil
	case "-g":
		return m&os.ModeSetgid != 0, nil
	case "-u":
		return m&os.ModeSetuid != 0, nil
	case "-k":
		return m&os.ModeSticky != 0, nil
	}
	return true, nil // -e, and -a as its old synonym
}

// accessible is access(2) with the effective ids, as bash's eaccess: the
// answer for what this process may do, which is what a script means.
func accessible(path string, mode uint32) bool {
	return unix.Faccessat(unix.AT_FDCWD, path, mode, unix.AT_EACCESS) == nil
}

// isTerminal is -t FD. Descriptors 0-2 are the builtin's own stdio, which
// a redirection or a $(...) capture may have replaced: `[ -t 1 ]` inside
// $(...) is false, as it is in bash. As a pipeline stage the builtin
// writes into a recording, so there `[ -t 1 ]` and `[ -t 2 ]` are both
// false, where bash would see the terminal on 2. Higher descriptors are
// the process's own.
func (t *tester) isTerminal(fd int64) bool {
	var s any
	switch fd {
	case 0:
		s = t.stdio.In
	case 1:
		s = t.stdio.Out
	case 2:
		s = t.stdio.Err
	default:
		return fd > 2 && fd <= 1<<20 && term.IsTerminal(int(fd))
	}
	f, ok := s.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}
