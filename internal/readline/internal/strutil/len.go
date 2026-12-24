// Changed for grsh: see internal/readline/README.md.

package strutil

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"

	"github.com/rohanthewiz/grsh/internal/readline/internal/color"
	"github.com/rohanthewiz/grsh/internal/readline/internal/term"
)

// FormatTabs replaces all '\t' occurrences in a string with 6 spaces each.
func FormatTabs(s string) string {
	return strings.ReplaceAll(s, "\t", "     ")
}

// RealLength returns the real length of a string (the number of terminal
// columns used to render the line, which may contain special graphemes).
// Before computing the width, it replaces tabs with (4) spaces, and strips colors.
func RealLength(s string) int {
	colors := color.Strip(s)
	tabs := strings.ReplaceAll(colors, "\t", "     ")

	return uniseg.StringWidth(tabs)
}

// LineSpan computes the number of columns and lines that are needed for a given line,
// accounting for any ANSI escapes/color codes, and tabulations replaced with 4 spaces.
//
// A control character counts as the two columns QuoteControls draws it in.
func LineSpan(line []rune, idx, indent int) (x, y int) {
	termWidth := term.GetWidth()
	lineLen := RealLength(QuoteControls(string(line)))
	lineLen += indent

	cursorY := lineLen / termWidth
	cursorX := lineLen % termWidth

	// Empty lines are still considered a line.
	if idx != 0 {
		cursorY++
	}

	return cursorX, cursorY
}

// rxLeadingSGR matches a color sequence at the start of a string. It is the
// form the display engine finds in a highlighted line (see ansiEscapeRegex in
// display), and the only escape a highlighter puts there.
var rxLeadingSGR = regexp.MustCompile(`^\x1b\[[0-9;]*m`)

// QuoteControls returns s with each control character in caret notation, as
// bash draws one in the line: Ctrl+A (0x01) as ^A, Esc as ^[, DEL as ^?. Tabs
// and newlines are left as they are: the display lays those out itself.
//
// The line holds the character itself, which is what quoted-insert puts there
// (N-090), and what the command gets. Written to the terminal as it is, a
// control character would draw nothing, or act: Esc starts a sequence, CR
// goes back to the start of the row. So the display draws its picture, and
// LineSpan counts the picture's two columns, so that the cursor lands where
// the picture puts it.
//
// The line may be highlighted already, and the color sequences in it must
// stay escapes. An Esc that starts one is copied with it. An Esc the user put
// in the line, followed by text that looks like a color, is taken for one:
// nothing tells them apart, and LineSpan, which strips colors, agrees.
func QuoteControls(s string) string {
	// Fast path: most lines have no control character but the Esc of a color.
	quote := false

	for i := 0; i < len(s); i++ {
		if isQuotedControl(rune(s[i])) && (s[i] != 0x1b || rxLeadingSGR.FindStringIndex(s[i:]) == nil) {
			quote = true
			break
		}
	}

	if !quote {
		return s
	}

	var b strings.Builder

	b.Grow(len(s) + 8)

	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			if loc := rxLeadingSGR.FindStringIndex(s[i:]); loc != nil {
				b.WriteString(s[i : i+loc[1]])
				i += loc[1]

				continue
			}
		}

		r, size := utf8.DecodeRuneInString(s[i:])

		if isQuotedControl(r) {
			// The caret letter is the control character with bit 6 flipped:
			// 0x01 is A, 0x1b is [, and 0x7f (DEL) is ?.
			b.WriteByte('^')
			b.WriteRune(r ^ 0x40)
		} else {
			b.WriteString(s[i : i+size])
		}

		i += size
	}

	return b.String()
}

// isQuotedControl reports whether r is drawn in caret notation: a C0 control
// character other than tab and newline, or DEL.
func isQuotedControl(r rune) bool {
	return (r < 0x20 && r != '\t' && r != '\n') || r == 0x7f
}
