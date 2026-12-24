// Changed for grsh: see internal/readline/README.md.

//go:build unix

package display_test

import (
	"testing"
)

// TestQuotedInsertDrawsAControlCharacter is N-090: Ctrl+V and a control key
// put the key's picture in the line, the two characters ^A, where bash puts
// the character itself. The line now holds the character, the display draws
// its picture, and the cursor is placed by the picture's two columns.
func TestQuotedInsertDrawsAControlCharacter(t *testing.T) {
	c := newConsole(t, "> ", 80, 24)
	c.waitForScreen(">")

	cursorX := func() int {
		c.mu.Lock()
		defer c.mu.Unlock()

		return c.term.Cursor().X
	}

	// Ctrl+V Ctrl+A, then Ctrl+V Esc. A raw Esc would start a sequence and
	// eat the x behind it.
	c.send("a\x16\x01b\x16\x1bx")
	c.waitForScreen("> a^Ab^[x")

	if got, want := cursorX(), len("> a^Ab^[x"); got != want {
		t.Errorf("cursor column = %d, want %d", got, want)
	}

	// Back over x, the Esc and b, then type: the cursor has to have stepped
	// over each picture whole for X to land after the ^A.
	c.send("\x1b[D\x1b[D\x1b[DX")
	c.waitForScreen("> a^AXb^[x")

	if got, want := cursorX(), len("> a^AX"); got != want {
		t.Errorf("cursor column = %d, want %d", got, want)
	}

	// The accepted line has the characters, not their pictures. The child
	// prints it as it is, and the emulator draws nothing for 0x01, while ESC x
	// is taken as a sequence. What is left shows that no ^ was in it.
	c.send("\r")
	c.waitForScreen("[LINE:aXb")
}
