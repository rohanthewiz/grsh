package shellexec

import (
	"strings"
	"testing"
)

// TestPrintfConversions pins printf's output against bash's. Every want
// below was checked against bash (3.2, where it agrees with bash 5; the
// rows marked "bash 5" follow its source where 3.2 differs).
func TestPrintfConversions(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		// the format is reused while arguments remain
		{`printf '%s|' a b c`, "a|b|c|"},
		{`printf '%d %d\n' 1 2 3`, "1 2\n3 0\n"},
		{`printf '%s %s %s\n' a b c d`, "a b c\nd  \n"},
		{`printf 'no conv\n' a b`, "no conv\n"},
		{`printf '%s\n'`, "\n"},
		{`printf '%d %s|'`, "0 |"},
		// width, precision, flags
		{`printf '%5s|%-5s|' ab cd`, "   ab|cd   |"},
		{`printf '%.2s|' abcdef`, "ab|"},
		{`printf '[%05s]'  ab`, "[000ab]"},
		{`printf '%05d|%+d|% d|%x|%X|%o|%#x|%#o' 42 7 7 255 255 8 255 8`, "00042|+7| 7|ff|FF|10|0xff|010"},
		{`printf '%+08.3d|%08d|%#x|%-8.3d|' 7 -42 255 5`, "    +007|-0000042|0xff|005     |"},
		{`printf '[%-05d]' 42`, "[42   ]"},
		{`printf '[%.0d]' 0`, "[]"},
		{`printf '[%#x][%#o]' 0 0`, "[0][0]"},
		{`printf '[%+u][% x]' 5 255`, "[5][ff]"},
		{`printf '%o %#o %#.3o' 8 8 8`, "10 010 010"},
		{`printf '%.10d|%3.1s|' -5 xyz`, "-0000000005|  x|"},
		{`printf '%*d|%-*d|' 5 1 4 2`, "    1|2   |"},
		{`printf '%*s|' -5 ab`, "ab   |"},
		{`printf '%.*s|' -1 abc`, "abc|"},
		{`printf '%ld' 5`, "5"}, // length modifiers are skipped
		// numbers as C reads them
		{`printf '%d' "'A"`, "65"},
		{`printf '%d' "'é"`, "233"}, // bash 5 in a UTF-8 locale: the character, not its first byte
		{`printf '%d' "'"`, "0"},
		{`printf '%x %X %o' "'a" "'z" "'0"`, "61 7A 60"},
		{`printf '%d' 0x1f`, "31"},
		{`printf '%d' 010`, "8"},
		{`printf '%d' ' 12'`, "12"},
		{`printf '%d' ''`, "0"},
		{`printf '%u' -1`, "18446744073709551615"},
		{`printf '%x' -1`, "ffffffffffffffff"},
		{`printf '%d %d' -9223372036854775808 9223372036854775807`, "-9223372036854775808 9223372036854775807"},
		{`printf '%i' 3`, "3"},
		// floats
		{`printf '%5.1f|%e|%g|%g' 3.14159 1234.5 0.0001 1234567`, "  3.1|1.234500e+03|0.0001|1.23457e+06"},
		{`printf '%.3g|%.0g|%g|%g|%G' 0.0001234 123 100000 1000000 0.00001`, "0.000123|1e+02|100000|1e+06|1E-05"},
		{`printf '%10.4e|%-+12.3E|' 3.14159 -0.000123`, "3.1416e+00|-1.230E-04  |"},
		{`printf '%#g' 1`, "1.00000"},
		{`printf '%#.0f|%#.0e|%.0f|%.0f' 3 3 2.5 3.5`, "3.|3.e+00|2|4"},
		{`printf '[%08.3f][%-8.2e][%+g]' -3.14159 12345 2.5`, "[-003.142][1.23e+04][+2.5]"},
		{`printf '[%f][%5f][%-6F|]' -inf nan inf`, "[-inf][  nan][INF   |]"},
		{`printf '%.2f %.2f %.2f' 1.005 2.675 -0.5`, "1.00 2.67 -0.50"},
		{`printf '%f' 0x10`, "16.000000"},
		{`printf '%.*f' 2 3.14159`, "3.14"},
		// characters
		{`printf '%c|' hello`, "h|"},
		{`printf '%c%c%c|' A`, "A|"},
		{`printf '%5c|%-3c|' a b`, "    a|b  |"},
		{`printf '%c' é`, "é"}, // bash 5: a whole UTF-8 character
		// %% and literal text
		{`printf '%%|%s' x`, "%|x"},
		{`printf '%s' '%d'`, "%d"},
		// escapes in the format
		{`printf '\101\0101\x41'`, "A\b1A"},
		{`printf 'a\cb'`, `a\cb`},
		{`printf '\q'`, `\q`},
		{`printf '\"\?\x41\'`, `"?A\`},
		{`printf '\e[0m\t\u00e9\U0001F600'`, "\x1b[0m\té\U0001F600"},
		// %b: echo -e's escapes, \c ends everything
		{`printf '%b|' 'a\tb\c' x`, "a\tb"},
		{`printf '%b|%s' 'one\c' two three`, "one"},
		{`printf '%b' '\0101\101\x41'`, "AAA"},
		{`printf '%b' "\\'\\?"`, `\'\?`},
		{`printf '%5b|%.3b|' 'a\tb' xyzw`, "  a\tb|xyz|"},
		// %q
		{`printf '%q\n' 'a b' "it's" '#c' 'a,b' ''`, "a\\ b\nit\\'s\n\\#c\na\\,b\n''\n"},
		{`printf '%q\n' 'a*b' '!x' '{a}' 'a|b' 'x;y' '$HOME' 'a"b' 'x#y'`, "a\\*b\n\\!x\n\\{a\\}\na\\|b\nx\\;y\n\\$HOME\na\\\"b\nx#y\n"},
		{`printf '%q\n' '~x' 'a=~b' 'a:~b' 'a~b'`, "\\~x\na=\\~b\na:\\~b\na~b\n"}, // bash 5's tilde rule
		{`printf '%q|%-4q|' é 'a b'`, `é|a\ b|`},
		// options
		{`printf -- '%s\n' x`, "x\n"},
		{`printf '%s\n' --`, "--\n"},
		{`printf -`, "-"},
	} {
		out, errOut, status := runLineSplit(t, NewState(), c.line)
		if out != c.want || errOut != "" || status != 0 {
			t.Errorf("%s:\n got %q (stderr %q, status %d)\nwant %q", c.line, out, errOut, status, c.want)
		}
	}
}

// TestPrintfQuotesNonPrintable pins %q's $'...' form. The arguments are
// built with Go escapes because the shell has no $'...' of its own.
func TestPrintfQuotesNonPrintable(t *testing.T) {
	for in, want := range map[string]string{
		"a\tb":       `$'a\tb'`,
		"a\nb c":     `$'a\nb c'`,
		"\x1b[0m":    `$'\E[0m'`,
		"\x01":       `$'\001'`,
		"it's\n":     `$'it\'s\n'`,
		"back\\\x7f": `$'back\\\177'`,
		"\xff":       `$'\377'`,
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestPrintfErrors pins the failures: what is printed, what is said on
// stderr, and the status. A bad number is not fatal (POSIX: say so, print
// 0, carry on, fail at the end); a bad directive is (output stops there).
func TestPrintfErrors(t *testing.T) {
	for _, c := range []struct {
		line, out, err string
		status         int
	}{
		{`printf '%d|%s' 12abc x`, "0|x", "printf: 12abc: invalid number", 1},
		{`printf '%d' abc`, "0", "printf: abc: invalid number", 1},
		{`printf '%d' '12 '`, "0", "printf: 12 : invalid number", 1},
		{`printf '%x' 3.5`, "0", "printf: 3.5: invalid number", 1},
		{`printf '%d' 1e3`, "0", "printf: 1e3: invalid number", 1},
		{`printf '%f' abc`, "0.000000", "printf: abc: invalid number", 1},
		{`printf '%f' 1_0`, "0.000000", "printf: 1_0: invalid number", 1},
		{`printf '%d' 99999999999999999999`, "9223372036854775807", "printf: warning: 99999999999999999999: Result too large", 0},
		{`printf '%d' -9223372036854775809`, "-9223372036854775808", "Result too large", 0},
		{`printf '%u' 18446744073709551616`, "18446744073709551615", "Result too large", 0},
		{`printf 'a%yb' 1`, "a", "printf: `y': invalid format character", 1},
		{`printf '%s %y' a b`, "a ", "`y': invalid format character", 1},
		{`printf '%5%|'`, "", "`%': invalid format character", 1},
		{`printf 'x%-'`, "x", "printf: `%-': missing format character", 1},
		{`printf '%'`, "", "`%': missing format character", 1},
		{`printf '\x|'`, `\x|`, `printf: missing hex digit for \x`, 0},
		{`printf '%b' '\u'`, `\u`, `missing unicode digit for \u`, 0},
		{`printf '%(%Y)T'`, "", "%(fmt)T is not supported", 1},
		{`printf '%a' 1`, "", "`a': format character not supported", 1},
		{`printf -x`, "", "printf: -x: invalid option", 2},
		{`printf '-%s' x`, "", "printf: -%: invalid option", 2},
		{`printf`, "", "usage: printf format [arguments]", 2},
		{`printf -v x '%s' y`, "", "-v is not supported: variables are Go", 2},
	} {
		out, errOut, status := runLineSplit(t, NewState(), c.line)
		if out != c.out || !strings.Contains(errOut, c.err) || status != c.status {
			t.Errorf("%s:\n got %q, stderr %q, status %d\nwant %q, stderr containing %q, status %d",
				c.line, out, errOut, status, c.out, c.err, c.status)
		}
	}
}

// TestPrintfDiagnosticsPrecedeOutput pins bash's ordering under 2>&1:
// output is buffered to the end, diagnostics are not.
func TestPrintfDiagnosticsPrecedeOutput(t *testing.T) {
	got, status := runLine(t, NewState(), `printf '%d\n' 1 x 3`)
	want := "grsh: printf: x: invalid number\n1\n0\n3\n"
	if got != want || status != 1 {
		t.Errorf("got %q (status %d), want %q", got, status, want)
	}
}

// TestPrintfHugeWidth: a width up to C's int is honoured without building
// it in memory, and a precision past float64's digits is capped.
func TestPrintfHugeWidth(t *testing.T) {
	out, _, status := runLineSplit(t, NewState(), `printf '%100000s|%.5000f' x 1`)
	// 100000 columns ending in x, the |, then "1." and the capped digits.
	if status != 0 || len(out) != 100000+len("|1.")+maxFloatPrec || !strings.HasSuffix(out[:100001], " x|") {
		t.Errorf("status %d, len %d", status, len(out))
	}
}

// TestPrintfAndTestRunInProcess pins that printf, test and [ fork nothing
// in each position: with $PATH empty there is no program to run, so
// every line below can only have succeeded inside the shell. `command`
// still reaches the program (and so fails here, with 127).
func TestPrintfAndTestRunInProcess(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", "")
	st := NewState()
	for _, c := range []struct{ line, want string }{
		{`printf '%s-%d\n' a 1`, "a-1\n"},
		{`[ -d . ] && printf yes`, "yes"},
		{`test -f nope || printf no`, "no"},
		{`[ 2 -gt 1 ] && [ a = b ] || printf mixed`, "mixed"},
		{`printf '%s\n' x | printf '%s\n' y`, "y\n"}, // two builtin stages
		{`printf '%s\n' a > out.txt; [ -s out.txt ] && printf written`, "written"},
	} {
		if got, s := runLine(t, st, c.line); got != c.want || s != 0 {
			t.Errorf("%s: got %q (status %d), want %q", c.line, got, s, c.want)
		}
	}
	if _, s := runLine(t, st, "[ -d nope ]"); s != 1 {
		t.Errorf("[ -d nope ]: status %d, want 1", s)
	}
	if _, s := runLine(t, st, "command printf x"); s != 127 {
		t.Errorf("command printf with no PATH: status %d, want 127 (the program, not the builtin)", s)
	}
}

// TestPrintfAsPipelineStage: printf feeds a real process, and [ as a
// stage gives the pipeline its status where it is last.
func TestPrintfAsPipelineStage(t *testing.T) {
	st := NewState()
	if got, s := runLine(t, st, `printf '%s\n' b c a | sort`); got != "a\nb\nc\n" || s != 0 {
		t.Errorf("printf | sort: %q (status %d)", got, s)
	}
	if _, s := runLine(t, st, `echo x | [ -n '' ]`); s != 1 {
		t.Errorf("echo | [ -n '' ]: status %d, want 1", s)
	}
	for _, name := range []string{"printf", "test", "["} {
		if got, _ := runLine(t, st, "type "+name); got != name+" is a shell builtin\n" {
			t.Errorf("type %s: %q", name, got)
		}
	}
}
