package shellexec

// printf as a builtin (N-058).
//
// It is an entry in the inProcess table, so it runs inside the shell in
// every position: a simple command, a pipeline stage and a background job
// (stage.go records it; it reads no stdin). Before, every `printf` forked
// the platform's program, whose conversions are not bash's: macOS's
// /usr/bin/printf has no %q, and reads `'A` differently from bash 5.
//
// The model is bash 5's printf.def, directive by directive:
//
//	format     ::= ( literal | '\' escape | '%' directive )*
//	directive  ::= '%'                                   -- a literal %
//	             | flags* width? ('.' precision?)? lenmod* conversion
//	flags      ::= '-' | '+' | ' ' | '0' | '#' | '\''
//	width      ::= digits | '*'          -- '*' takes an argument
//	precision  ::= digits | '*'
//	lenmod     ::= h j l L t z           -- accepted and ignored, as bash does
//	conversion ::= s c b q  d i  o u x X  e E f F g G
//
// The format is run again for as long as arguments remain and the last
// run consumed some; a directive with no argument left gets "" or 0.
//
// Where it deliberately follows bash rather than Go's fmt:
//
//   - Width and precision count bytes, not characters, as C's printf
//     does (bash hands them to it). `%-10s` of a name with an accented
//     letter is one column short in bash too. Go's fmt counts runes, so
//     padding and truncation are done here instead of by fmt.
//   - The 0 flag pads strings with zeros (`%05s` of ab is 000ab), as both
//     macOS's and glibc's printf do.
//   - Numbers parse as C's strtoimax/strtold: 0x hex, a leading 0 octal,
//     `'c` for a character's code. An argument that is not a number
//     prints 0, says "invalid number" on stderr, and makes the status 1,
//     but printing carries on (POSIX).
//   - %u %o %x %X take a negative number as its two's complement, so
//     `printf %x -1` is ffffffffffffffff.
//
// Where bash's own answer depends on the platform, the modern one is
// taken: %c and `'c` read a whole UTF-8 character (bash 5 in a UTF-8
// locale, where bash 3.2 read one byte); floats are float64, which is what
// bash's long double is on arm64 macOS (on x86-64 Linux bash carries more
// digits past the 17th significant one).
//
// Not supported, each with a message rather than a guess: -v VAR (grsh's
// variables are Go: x := fmt.Sprintf(...)), %(fmt)T (Go's time package
// does it), %a/%A and bash 5.2's %Q. The ' flag (thousands grouping) is
// accepted and ignored, which is what it does in the C locale.
//
// Output goes through a bufio.Writer flushed at the end, as bash's stdio
// stdout is flushed when the builtin returns. Diagnostics go to stderr as
// they happen, so under 2>&1 they come out ahead of the output, in the
// same order bash's do; and a recorded stage gets one chunk, not one per
// directive.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// printfRun is one invocation of printf: where its output goes, the
// arguments not yet consumed, and the status so far.
type printfRun struct {
	out    *bufio.Writer
	errw   io.Writer
	args   []string
	next   int // index into args of the next argument a directive takes
	status int
}

// builtinPrintf is bash's printf builtin; see the file comment.
func builtinPrintf(args []string, stdio Stdio) (int, error) {
	// Option parsing is bash's getopt with the single option -v: a first
	// argument that starts with '-' and is more than "-" is an option, so
	// `printf -%s x` is refused there too (use `printf -- -%s x`).
	if len(args) > 0 {
		switch a := args[0]; {
		case a == "--":
			args = args[1:]
		case strings.HasPrefix(a, "-v"):
			fmt.Fprintln(stdio.Err, "grsh: printf: -v is not supported: variables are Go — x := fmt.Sprintf(format, args...)")
			return 2, nil
		case len(a) > 1 && a[0] == '-':
			fmt.Fprintf(stdio.Err, "grsh: printf: %s: invalid option\n", a[:2])
			return printfUsage(stdio)
		}
	}
	if len(args) == 0 {
		return printfUsage(stdio)
	}

	p := &printfRun{out: bufio.NewWriter(stdio.Out), errw: stdio.Err, args: args[1:]}
	format := args[0]
	for {
		start := p.next
		if !p.pass(format) {
			break // \c in a %b argument, or a directive bash refuses
		}
		// Reuse the format while arguments remain, but only if this run
		// consumed one: a format with no directives prints once whatever
		// follows it (`printf hi x y` prints "hi").
		if p.next >= len(p.args) || p.next == start {
			break
		}
	}
	if err := p.out.Flush(); err != nil {
		return 1, nil // a closed stdout fails printf with 1, as it does echo
	}
	return p.status, nil
}

func printfUsage(stdio Stdio) (int, error) {
	fmt.Fprintln(stdio.Err, "grsh: printf: usage: printf format [arguments]")
	return 2, nil
}

// warnf reports a problem on stderr in bash's form ("printf: x: invalid
// number"). It does not change the status; the callers that should, do.
func (p *printfRun) warnf(format string, a ...any) {
	fmt.Fprintf(p.errw, "grsh: printf: "+format+"\n", a...)
}

// pass runs the format once over the arguments that remain. It reports
// false when output must end here: a \c inside a %b argument (status
// unchanged) or a directive bash refuses (status 1).
func (p *printfRun) pass(format string) bool {
	for i := 0; i < len(format); i++ {
		switch c := format[i]; c {
		case '\\':
			lit, n, _, warn := printfEscape(format[i+1:], false)
			if warn != "" {
				p.warnf("%s", warn)
			}
			p.out.WriteString(lit)
			i += n
		case '%':
			n, ok := p.directive(format[i+1:])
			if !ok {
				return false
			}
			i += n
		default:
			p.out.WriteByte(c)
		}
	}
	return true
}

// fmtSpec is a directive's flags, width and precision.
type fmtSpec struct {
	minus, plus, space, zero, alt bool
	width                         int
	prec                          int
	hasPrec                       bool // a precision was given; "%.f" gives one of 0
}

// directive prints one %-directive; s is the format after the '%'. It
// returns how many bytes of s the directive spans, and false when output
// must end with it (see pass).
func (p *printfRun) directive(s string) (int, bool) {
	if strings.HasPrefix(s, "%") {
		p.out.WriteByte('%')
		return 1, true
	}
	var sp fmtSpec
	i := 0
	for ; i < len(s) && strings.IndexByte("-+ 0#'", s[i]) >= 0; i++ {
		switch s[i] {
		case '-':
			sp.minus = true
		case '+':
			sp.plus = true
		case ' ':
			sp.space = true
		case '0':
			sp.zero = true
		case '#':
			sp.alt = true
		}
	}
	if i < len(s) && s[i] == '*' {
		// C's rule: a negative width from an argument is the - flag.
		w := p.signedArg()
		if w < 0 {
			sp.minus = true
			w = -w
		}
		sp.width = clampCount(w)
		i++
	} else {
		sp.width, i = digitRun(s, i)
	}
	if i < len(s) && s[i] == '.' {
		i++
		sp.hasPrec = true
		if i < len(s) && s[i] == '*' {
			// C's rule: a negative precision from an argument is as if
			// none had been given.
			if pr := p.signedArg(); pr < 0 {
				sp.hasPrec = false
			} else {
				sp.prec = clampCount(pr)
			}
			i++
		} else {
			sp.prec, i = digitRun(s, i)
		}
	}
	// bash's LENMODS. Not q (BSD's "quad"): %q is a conversion.
	for i < len(s) && strings.IndexByte("hjlLtz", s[i]) >= 0 {
		i++
	}
	if i >= len(s) {
		p.warnf("`%%%s': missing format character", s)
		p.status = 1
		return i, false
	}

	switch verb := s[i]; verb {
	case 's':
		p.writeText(sp, p.strArg())
	case 'c':
		p.writeText(sp, firstChar(p.strArg()))
	case 'b':
		text, stop := p.expandB(p.strArg())
		p.writeText(sp, text)
		if stop {
			return i + 1, false
		}
	case 'q':
		p.writeText(sp, shellQuote(p.strArg()))
	case 'd', 'i':
		v := p.signedArg()
		p.writeInt(sp, verb, v < 0, absInt64(v))
	case 'o', 'u', 'x', 'X':
		p.writeInt(sp, verb, false, p.unsignedArg())
	case 'e', 'E', 'f', 'F', 'g', 'G':
		p.writeFloat(sp, verb, p.floatArg())
	case '(':
		p.warnf("%%(fmt)T is not supported — use {time.Now().Format(layout)}")
		p.status = 1
		return i + 1, false
	case 'a', 'A', 'Q':
		p.warnf("`%c': format character not supported", verb)
		p.status = 1
		return i + 1, false
	default:
		r, _ := utf8.DecodeRuneInString(s[i:])
		p.warnf("`%c': invalid format character", r)
		p.status = 1
		return i + 1, false
	}
	return i + 1, true
}

// digitRun reads the decimal number at s[i:], saturating, and returns it
// with the index after it (i itself, and 0, when there is none).
func digitRun(s string, i int) (int, int) {
	n := 0
	for ; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		n = clampCount(int64(n)*10 + int64(s[i]-'0'))
	}
	return n, i
}

// clampCount bounds a width or precision to C's int, as bash does. Padding
// is written a byte at a time and never allocated whole, so even the
// largest one cannot exhaust memory; it can only take a while.
func clampCount(n int64) int {
	return int(min(n, math.MaxInt32))
}

// ---- arguments ----

func (p *printfRun) arg() (string, bool) {
	if p.next >= len(p.args) {
		return "", false
	}
	a := p.args[p.next]
	p.next++
	return a, true
}

func (p *printfRun) strArg() string {
	a, _ := p.arg()
	return a
}

func (p *printfRun) invalidNumber(a string) {
	p.warnf("%s: invalid number", a)
	p.status = 1
}

// tooLarge is bash's printf_erange: a warning, the value saturated, and no
// change to the status.
func (p *printfRun) tooLarge(a string) {
	p.warnf("warning: %s: Result too large", a)
}

// signedArg is bash's getintmax: the next argument as a signed number.
func (p *printfRun) signedArg() int64 {
	a, ok := p.arg()
	if !ok {
		return 0
	}
	if r, ok := quotedChar(a); ok {
		return int64(r)
	}
	mag, neg, rest, overflow := parseCInt(a)
	if rest != "" {
		p.invalidNumber(a)
		return 0
	}
	switch {
	case !neg && (overflow || mag > math.MaxInt64):
		p.tooLarge(a)
		return math.MaxInt64
	case neg && (overflow || mag > 1<<63):
		p.tooLarge(a)
		return math.MinInt64
	case neg:
		// For mag == 1<<63 the conversion wraps to MinInt64 and the
		// negation leaves it there, which is the right answer.
		return -int64(mag)
	}
	return int64(mag)
}

// unsignedArg is bash's getuintmax (strtoumax): a minus sign negates in the
// unsigned type, so -1 is the largest value, as C prints it.
func (p *printfRun) unsignedArg() uint64 {
	a, ok := p.arg()
	if !ok {
		return 0
	}
	if r, ok := quotedChar(a); ok {
		return uint64(r)
	}
	mag, neg, rest, overflow := parseCInt(a)
	if rest != "" {
		p.invalidNumber(a)
		return 0
	}
	if overflow {
		p.tooLarge(a)
		return math.MaxUint64
	}
	if neg {
		return -mag
	}
	return mag
}

// floatArg is bash's getfloatmax: the next argument as strtold reads it.
func (p *printfRun) floatArg() float64 {
	a, ok := p.arg()
	if !ok {
		return 0
	}
	if r, ok := quotedChar(a); ok {
		return float64(r)
	}
	f, ok, outOfRange := parseCFloat(a)
	if !ok {
		p.invalidNumber(a)
		return 0
	}
	if outOfRange {
		p.tooLarge(a)
	}
	return f
}

// quotedChar handles a numeric argument that starts with a quote: its
// value is the code of the character after the quote (`'A` is 65), 0 when
// there is none. A byte that does not start valid UTF-8 counts by itself.
func quotedChar(a string) (rune, bool) {
	if a == "" || (a[0] != '\'' && a[0] != '"') {
		return 0, false
	}
	rest := a[1:]
	if rest == "" {
		return 0, true
	}
	r, size := utf8.DecodeRuneInString(rest)
	if r == utf8.RuneError && size <= 1 {
		return rune(rest[0]), true
	}
	return r, true
}

// cSpace is C's isspace, which strtoimax and strtold skip at the front.
const cSpace = " \t\n\v\f\r"

// parseCInt reads s as strtoimax(s, &end, 0) does: blanks, an optional
// sign, then 0x-prefixed hex, 0-prefixed octal or decimal digits. rest is
// what follows the number (non-empty means "invalid number"); with no
// digits at all rest is the whole argument, as end is left at its start.
// An empty argument is a valid 0. overflow reports more than 64 bits.
func parseCInt(s string) (mag uint64, neg bool, rest string, overflow bool) {
	t := strings.TrimLeft(s, cSpace)
	if t != "" && (t[0] == '+' || t[0] == '-') {
		neg = t[0] == '-'
		t = t[1:]
	}
	base := uint64(10)
	switch {
	case len(t) > 2 && t[0] == '0' && (t[1] == 'x' || t[1] == 'X') && digitValue(t[2]) < 16:
		base, t = 16, t[2:]
	case t != "" && t[0] == '0':
		base = 8
	}
	i := 0
	for ; i < len(t); i++ {
		d := uint64(digitValue(t[i]))
		if d >= base {
			break
		}
		if mag > (math.MaxUint64-d)/base {
			overflow = true // keep consuming digits, as strtoimax does
			continue
		}
		mag = mag*base + d
	}
	if i == 0 {
		return 0, false, s, false
	}
	return mag, neg, t[i:], overflow
}

// digitValue is c's value as a digit in any base up to 16, or 99.
func digitValue(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return 99
}

// parseCFloat reads s as strtold does, through strconv.ParseFloat, which
// takes a superset of C's syntax that differs in two places: it allows
// Go's digit separators (1_000) and requires a p exponent on hex (0x10).
// Both are squared here. ok false is "invalid number"; outOfRange is
// strtold's ERANGE (the value is then ±Inf).
func parseCFloat(s string) (f float64, ok, outOfRange bool) {
	t := strings.TrimLeft(s, cSpace)
	if t == "" {
		return 0, s == "", false // "" is 0, as for integers; blanks alone are not a number
	}
	if strings.ContainsRune(t, '_') {
		return 0, false, false
	}
	u := strings.TrimLeft(t, "+-")
	if len(u) > 2 && u[0] == '0' && (u[1] == 'x' || u[1] == 'X') && !strings.ContainsAny(u, "pP") {
		t += "p0"
	}
	f, err := strconv.ParseFloat(t, 64)
	switch {
	case err == nil:
		return f, true, false
	case errors.Is(err, strconv.ErrRange):
		return f, true, true
	}
	return 0, false, false
}

func absInt64(v int64) uint64 {
	if v < 0 {
		return uint64(-(v + 1)) + 1 // safe for MinInt64
	}
	return uint64(v)
}

// ---- output ----

// emit writes head (a sign, a 0x), zeros, then body, padded to the width:
// spaces on the left; spaces on the right under '-'; or, when zeroPad,
// zeros between head and body, which is where C's 0 flag puts them
// (-0042, 0x00ff). Padding is written a byte at a time into the buffered
// writer, never built as a string, so a huge width cannot allocate.
func (p *printfRun) emit(sp fmtSpec, head string, zeros int, body string, zeroPad bool) {
	fill := max(sp.width-(len(head)+zeros+len(body)), 0)
	switch {
	case sp.minus:
		p.out.WriteString(head)
		p.repeat('0', zeros)
		p.out.WriteString(body)
		p.repeat(' ', fill)
	case zeroPad:
		p.out.WriteString(head)
		p.repeat('0', zeros+fill)
		p.out.WriteString(body)
	default:
		p.repeat(' ', fill)
		p.out.WriteString(head)
		p.repeat('0', zeros)
		p.out.WriteString(body)
	}
}

func (p *printfRun) repeat(c byte, n int) {
	for ; n > 0; n-- {
		p.out.WriteByte(c)
	}
}

// writeText is %s and its relatives: the precision truncates (in bytes),
// the width pads.
func (p *printfRun) writeText(sp fmtSpec, s string) {
	if sp.hasPrec && sp.prec < len(s) {
		s = s[:sp.prec]
	}
	p.emit(sp, "", 0, s, sp.zero)
}

// writeInt is C's integer formatting for d i o u x X. neg and mag are the
// value's sign and magnitude (the unsigned conversions pass neg false).
//
//	%+08.3d of 7    head "+"   zeros 2 (precision)   body "7"   -> "    +007"
//	%08d    of -42  head "-"   zeros 0               body "42"  -> "-0000042"
//	%#x     of 255  head "0x"  zeros 0               body "ff"  -> "0xff"
func (p *printfRun) writeInt(sp fmtSpec, verb byte, neg bool, mag uint64) {
	base := 10
	switch verb {
	case 'o':
		base = 8
	case 'x', 'X':
		base = 16
	}
	digits := strconv.FormatUint(mag, base)
	if verb == 'X' {
		digits = strings.ToUpper(digits)
	}
	if sp.hasPrec && sp.prec == 0 && mag == 0 {
		digits = "" // C: a zero precision prints no digits for 0
	}
	zeros := 0
	if sp.hasPrec && sp.prec > len(digits) {
		zeros = sp.prec - len(digits)
	}

	var head string
	switch {
	case neg:
		head = "-"
	case verb == 'd' || verb == 'i':
		// + and space mean nothing to the unsigned conversions in C,
		// though Go's fmt would print a + for them.
		if sp.plus {
			head = "+"
		} else if sp.space {
			head = " "
		}
	}
	if sp.alt {
		switch {
		case verb == 'o' && zeros == 0 && !strings.HasPrefix(digits, "0"):
			zeros = 1 // # makes octal's first digit a 0
		case (verb == 'x' || verb == 'X') && mag != 0:
			head += "0" + string(verb) // and is no prefix at all for 0
		}
	}
	// A precision turns the 0 flag off for integers (C).
	p.emit(sp, head, zeros, digits, sp.zero && !sp.hasPrec)
}

// maxFloatPrec is where a float64 runs out of digits: its exact decimal
// expansion never needs more than 1074 after the point. A larger precision
// would print the same digits and then zeros; it is capped here so that a
// typo like %.999999999f cannot allocate a gigabyte. (Those trailing zeros
// are the one thing it leaves out.)
const maxFloatPrec = 1100

// writeFloat is C's e E f F g G. Go's fmt formats the magnitude; the sign,
// the padding and inf/nan are C's and done here.
func (p *printfRun) writeFloat(sp fmtSpec, verb byte, v float64) {
	var head string
	switch {
	case math.Signbit(v):
		head = "-"
	case sp.plus:
		head = "+"
	case sp.space:
		head = " "
	}
	a := math.Abs(v)
	upper := verb == 'E' || verb == 'F' || verb == 'G'
	if math.IsInf(a, 0) || math.IsNaN(a) {
		body := "inf" // C's spelling; Go's would be +Inf and NaN
		if math.IsNaN(a) {
			body = "nan"
		}
		if upper {
			body = strings.ToUpper(body)
		}
		p.emit(sp, head, 0, body, false) // padded with spaces even under 0
		return
	}
	prec := 6
	if sp.hasPrec {
		prec = min(sp.prec, maxFloatPrec)
	}
	goVerb := verb
	if verb == 'F' {
		goVerb = 'f' // F differs from f only in INF and NAN, handled above
	}
	// Go's %g with an explicit precision is C's: %e when the exponent is
	// below -4 or at least the precision, trailing zeros dropped unless
	// '#'. Its default precision is not C's 6, so one is always passed.
	directive := "%." + strconv.Itoa(prec) + string(goVerb)
	if sp.alt {
		directive = "%#." + strconv.Itoa(prec) + string(goVerb)
	}
	p.emit(sp, head, 0, fmt.Sprintf(directive, a), sp.zero)
}

// ---- escapes ----

// printfEscape decodes the backslash escape at the start of s, the text
// after a backslash, as bash's tescape does. inB selects %b's dialect
// (echo -e's) over the format's. It returns the bytes to print, how many
// bytes of s the escape used, whether it was %b's \c (stop printing), and
// a warning to report, if any.
//
//	              format                   %b argument
//	\NNN          up to 3 octal digits     the same
//	\0NNN         \0 and up to 2 more      \0 and up to 3 more (echo's form)
//	\' \" \?      the character            kept as written
//	\c            kept as written          end all output here
//	\xHH          1-2 hex digits (none: a warning, and \x is printed)
//	\uHHHH \UHHHHHHHH   a character, as UTF-8
//	\a \b \e \E \f \n \r \t \v \\   their usual bytes
//	anything else kept as written, backslash and all
func printfEscape(s string, inB bool) (lit string, n int, stop bool, warn string) {
	if s == "" {
		return `\`, 0, false, "" // a trailing lone backslash prints as itself
	}
	c := s[0]
	switch c {
	case 'a':
		return "\a", 1, false, ""
	case 'b':
		return "\b", 1, false, ""
	case 'e', 'E':
		return "\x1b", 1, false, ""
	case 'f':
		return "\f", 1, false, ""
	case 'n':
		return "\n", 1, false, ""
	case 'r':
		return "\r", 1, false, ""
	case 't':
		return "\t", 1, false, ""
	case 'v':
		return "\v", 1, false, ""
	case '\\':
		return `\`, 1, false, ""
	case '\'', '"', '?':
		if !inB {
			return string(c), 1, false, ""
		}
	case 'c':
		if inB {
			return "", 1, true, ""
		}
	case 'x':
		v, j := hexRun(s[1:], 2)
		if j == 0 {
			return `\x`, 1, false, `missing hex digit for \x`
		}
		return string([]byte{byte(v)}), 1 + j, false, ""
	case 'u', 'U':
		maxDigits := 4
		if c == 'U' {
			maxDigits = 8
		}
		v, j := hexRun(s[1:], maxDigits)
		if j == 0 {
			return `\` + string(c), 1, false, `missing unicode digit for \` + string(c)
		}
		return string(utf8.AppendRune(nil, rune(v))), 1 + j, false, ""
	}
	if c >= '0' && c <= '7' {
		maxDigits := 3
		if inB && c == '0' {
			maxDigits = 4
		}
		v, j := 0, 0
		for j < len(s) && j < maxDigits && s[j] >= '0' && s[j] <= '7' {
			v = v*8 + int(s[j]-'0')
			j++
		}
		return string([]byte{byte(v & 0xff)}), j, false, ""
	}
	return `\` + string(c), 1, false, ""
}

// hexRun reads up to maxDigits hex digits from the front of s and returns
// their value and how many there were.
func hexRun(s string, maxDigits int) (uint32, int) {
	var v uint32
	j := 0
	for j < len(s) && j < maxDigits && digitValue(s[j]) < 16 {
		v = v*16 + uint32(digitValue(s[j]))
		j++
	}
	return v, j
}

// expandB is %b: the argument with its escapes decoded in %b's dialect.
// stop reports a \c, after which printf prints nothing more.
func (p *printfRun) expandB(s string) (string, bool) {
	if !strings.Contains(s, `\`) {
		return s, false
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		lit, n, stop, warn := printfEscape(s[i+1:], true)
		if warn != "" {
			p.warnf("%s", warn)
		}
		if stop {
			return b.String(), true
		}
		b.WriteString(lit)
		i += n
	}
	return b.String(), false
}

// firstChar is %c's argument: its first UTF-8 character (one byte when
// the bytes are not valid UTF-8), or nothing for an empty argument.
func firstChar(s string) string {
	if s == "" {
		return ""
	}
	_, size := utf8.DecodeRuneInString(s)
	return s[:size]
}

// ---- %q ----

// shellQuote is %q: s quoted so that the shell reads it back as the one
// word s. It follows bash 5's choice of form:
//
//	''         the empty string
//	$'...'     when s holds a character that is not printable (a newline,
//	           a tab, an escape, a byte that is not UTF-8): ANSI-C quoting
//	a\ b\*c    otherwise: a backslash before each character the shell
//	           would act on
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size <= 1) || !unicode.IsPrint(r) {
			return ansiCQuote(s)
		}
		i += size
	}
	return backslashQuote(s)
}

// backslashSpecial is bash's bstab: the characters %q puts a backslash
// before anywhere in the word. (# and ~ are special only in some places;
// see backslashQuote.)
const backslashSpecial = "\t\n !\"$&'()*,;<>?[\\]^`{|}"

// backslashQuote is bash's sh_backslash_quote(s, 0, 3): bstab, plus # at
// the start (a comment) and ~ at the start or after : or = (a tilde
// expansion, as in PATH=~/bin:~/go). Bytes outside ASCII are copied.
func backslashQuote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case strings.IndexByte(backslashSpecial, c) >= 0,
			c == '#' && i == 0,
			c == '~' && (i == 0 || s[i-1] == ':' || s[i-1] == '='):
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// ansiCQuote is bash's ansic_quote: $'...' with C's escapes for the
// control characters it has names for, \E for escape, a backslash before
// \ and ', printable characters as they are, and \NNN octal for every
// other byte.
func ansiCQuote(s string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch r {
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\v':
			b.WriteString(`\v`)
		case 0x1b:
			b.WriteString(`\E`)
		case '\\', '\'':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			if (r == utf8.RuneError && size <= 1) || !unicode.IsPrint(r) {
				for _, c := range []byte(s[i : i+size]) {
					fmt.Fprintf(&b, `\%03o`, c)
				}
			} else {
				b.WriteString(s[i : i+size])
			}
		}
		i += size
	}
	b.WriteByte('\'')
	return b.String()
}
