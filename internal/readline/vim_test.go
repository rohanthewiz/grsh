// Changed for grsh: see internal/readline/README.md.

package readline

import (
	"testing"

	"github.com/rohanthewiz/grsh/internal/readline/internal/core"
	"github.com/rohanthewiz/grsh/internal/readline/internal/keymap"
)

// TestViFindReadsItsCharacterOnce is N-091: the find commands looped over the
// count, and viFindChar, which each of them calls, looped over it too. Get
// resets the count, so each outer pass read a character of its own: 2fb waited
// for a second b and took whatever came next as it. With t and T, a count also
// stopped at the first occurrence, because each pass searched again from the
// cursor, which t leaves beside that occurrence.
func TestViFindReadsItsCharacterOnce(t *testing.T) {
	// Occurrences of b in the line are at 1, 5 and 9.
	const line = "abcdabcdabcd"

	tests := []struct {
		name   string
		find   func(rl *Shell)
		cursor int    // Where the cursor starts.
		count  string // The numeric argument, "" for none.
		want   int    // Where the cursor ends.
	}{
		{"f", (*Shell).viFindNextChar, 0, "", 1},
		{"2f", (*Shell).viFindNextChar, 0, "2", 5},
		{"3f", (*Shell).viFindNextChar, 0, "3", 9},
		{"4f, one short, ends at the last", (*Shell).viFindNextChar, 0, "4", 9},

		{"t", (*Shell).viFindNextCharSkip, 0, "", 0},
		{"2t", (*Shell).viFindNextCharSkip, 0, "2", 4},
		{"3t", (*Shell).viFindNextCharSkip, 0, "3", 8},

		{"F", (*Shell).viFindPrevChar, 11, "", 9},
		{"2F", (*Shell).viFindPrevChar, 11, "2", 5},
		{"3F", (*Shell).viFindPrevChar, 11, "3", 1},

		{"T", (*Shell).viFindPrevCharSkip, 11, "", 10},
		{"2T", (*Shell).viFindPrevCharSkip, 11, "2", 6},
		{"3T", (*Shell).viFindPrevCharSkip, 11, "3", 2},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rl := NewShell()
			rl.line.Set([]rune(line)...)
			rl.cursor.Set(test.cursor)
			rl.Iterations.Add(test.count)

			// The character to find, then a key that is not one. The second
			// key must still be waiting once the find is done.
			rl.Keys.Feed(false, 'b', 'Z')

			test.find(rl)

			if got := rl.cursor.Pos(); got != test.want {
				t.Errorf("cursor = %d, want %d", got, test.want)
			}

			if key, empty := core.PopKey(rl.Keys); empty || key != 'Z' {
				t.Errorf("next key = %q (empty %v), want 'Z': the find read more than its character", key, empty)
			}
		})
	}
}

// TestViCharSearchReadsItsCharacterOnce covers vi-char-search, the readline
// name for the same four commands, which picks one by the key that ran it.
func TestViCharSearchReadsItsCharacterOnce(t *testing.T) {
	rl := NewShell()
	rl.line.Set([]rune("abcdabcdabcd")...)
	rl.cursor.Set(0)
	rl.Iterations.Add("2")
	core.MatchedKeys(rl.Keys, []byte("t"))
	rl.Keys.Feed(false, 'b', 'Z')

	rl.viCharSearch()

	if got := rl.cursor.Pos(); got != 4 {
		t.Errorf("cursor = %d, want 4", got)
	}

	if key, empty := core.PopKey(rl.Keys); empty || key != 'Z' {
		t.Errorf("next key = %q (empty %v), want 'Z'", key, empty)
	}
}

// TestViLineStartsInInsertMode is N-092: a line accepted from vi command mode
// left the next prompt in command mode, so the next line typed there ran as
// commands. Readline calls viStartInsert before it draws each prompt.
func TestViLineStartsInInsertMode(t *testing.T) {
	tests := []struct {
		main, local keymap.Mode // The keymaps the last line was accepted in.
		want        keymap.Mode // The main keymap the next line starts in.
	}{
		{keymap.ViCommand, "", keymap.ViInsert},
		{keymap.ViMove, "", keymap.ViInsert},
		{keymap.Vi, "", keymap.ViInsert},
		{keymap.ViCommand, keymap.Visual, keymap.ViInsert},
		{keymap.ViInsert, "", keymap.ViInsert},
		{keymap.Emacs, "", keymap.Emacs},
		{keymap.EmacsStandard, "", keymap.EmacsStandard},
	}

	for _, test := range tests {
		t.Run(string(test.main)+"/"+string(test.local), func(t *testing.T) {
			rl := NewShell()
			rl.Keymap.SetMain(string(test.main))
			rl.Keymap.SetLocal(string(test.local))

			rl.viStartInsert()

			if got := rl.Keymap.Main(); got != test.want {
				t.Errorf("main keymap = %q, want %q", got, test.want)
			}

			// Only a vi line is touched, and then nothing of the mode it was in
			// is left.
			wantLocal := test.local
			if test.want == keymap.ViInsert && test.main != keymap.ViInsert {
				wantLocal = ""
			}

			if got := rl.Keymap.Local(); got != wantLocal {
				t.Errorf("local keymap = %q, want %q", got, wantLocal)
			}
		})
	}
}
