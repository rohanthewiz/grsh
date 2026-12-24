// Changed for grsh: see internal/readline/README.md.

package keymap

import (
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/readline/inputrc"
	"github.com/rohanthewiz/grsh/internal/readline/internal/core"
)

// TestEmacsBackspaceDeletesChar guards the \C-h binding: on many terminals
// Backspace sends ^H, so \C-h must resolve to backward-delete-char (the GNU
// default), not backward-kill-word, which would delete a whole word on every
// Backspace. The emacsKeys overlay must therefore NOT override the default.
func TestEmacsBackspaceDeletesChar(t *testing.T) {
	keys := &core.Keys{}
	iters := &core.Iterations{}

	_, cfg := NewEngine(keys, iters)

	got := cfg.Binds[string(Emacs)][inputrc.Unescape(`\C-h`)].Action

	if got == "backward-kill-word" {
		t.Fatal(`\C-h is bound to backward-kill-word: Backspace would delete a whole word on terminals that send ^H`)
	}

	if got != "backward-delete-char" {
		t.Fatalf(`\C-h resolved to %q, want "backward-delete-char"`, got)
	}
}

// TestDeleteHomeAndEndAreBound is N-096: the emacs keymap bound neither Delete
// (ESC[3~) nor Home and End in their ~ forms, so on terminals that send those
// the keys did nothing. vi-insert and vi-command lacked the ~ forms of Home
// and End.
func TestDeleteHomeAndEndAreBound(t *testing.T) {
	keys := map[string]string{
		"Delete":    "\x1b[3~",
		"Home (1~)": "\x1b[1~",
		"Home (7~)": "\x1b[7~",
		"Home (H)":  "\x1b[H",
		"End (4~)":  "\x1b[4~",
		"End (8~)":  "\x1b[8~",
		"End (F)":   "\x1b[F",
	}

	want := map[string]string{
		"Delete": "delete-char",
		"Home":   "beginning-of-line",
		"End":    "end-of-line",
	}

	for _, mode := range []Mode{Emacs, ViInsert, ViCommand} {
		for name, seq := range keys {
			t.Run(string(mode)+"/"+name, func(t *testing.T) {
				keys := &core.Keys{}
				eng, _ := NewEngine(keys, &core.Iterations{})
				eng.main = mode

				keys.Feed(true, []rune(seq)...)

				bind, _, prefix := MatchMain(eng)
				if prefix {
					t.Fatal("matched only a prefix")
				}

				action := want[strings.Fields(name)[0]]
				if bind.Action != action {
					t.Errorf("action = %q, want %q", bind.Action, action)
				}
			})
		}
	}
}
