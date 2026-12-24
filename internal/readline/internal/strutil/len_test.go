// Changed for grsh: see internal/readline/README.md.

package strutil

import "testing"

// TestQuoteControls covers how the display draws the control characters the
// line holds (N-090): in caret notation, with the colors a highlighter put in
// the line left as escapes.
func TestQuoteControls(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"no control", "echo hi", "echo hi"},
		{"Ctrl+A", "a\x01b", "a^Ab"},
		{"NUL", "\x00", "^@"},
		{"Esc", "\x1bx", "^[x"},
		{"CR", "a\rb", "a^Mb"},
		{"DEL", "\x7f", "^?"},
		{"tab and newline stay", "a\tb\nc", "a\tb\nc"},
		{"a color stays an escape", "\x1b[31mred\x1b[0m", "\x1b[31mred\x1b[0m"},
		{"a color around a control", "\x1b[33m'\x01'\x1b[0m", "\x1b[33m'^A'\x1b[0m"},
		{"a color with no parameters", "\x1b[ma", "\x1b[ma"},
		{"wide text", "é世\x01", "é世^A"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := QuoteControls(test.in); got != test.want {
				t.Errorf("QuoteControls(%q) = %q, want %q", test.in, got, test.want)
			}
		})
	}
}

// TestLineSpanCountsAControlCharacterAsTwoColumns checks that the cursor is
// placed by the picture the display draws, not by the character, which
// takes no column.
func TestLineSpanCountsAControlCharacterAsTwoColumns(t *testing.T) {
	tests := []struct {
		line string
		want int
	}{
		{"ab", 2},
		{"a\x01b", 4},
		{"\x1b\x1b", 4},
		{"\x1b[31m", 0}, // Taken for a color, as the display takes it.
	}

	for _, test := range tests {
		if x, _ := LineSpan([]rune(test.line), 0, 0); x != test.want {
			t.Errorf("LineSpan(%q) x = %d, want %d", test.line, x, test.want)
		}
	}
}
