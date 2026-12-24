// Changed for grsh: see internal/readline/README.md.

package keymap

import (
	"testing"

	"github.com/rohanthewiz/grsh/internal/readline/inputrc"
	"github.com/rohanthewiz/grsh/internal/readline/internal/core"
	"github.com/rohanthewiz/grsh/internal/readline/internal/strutil"
)

// builtinBindMaps returns every keymap exactly as the dispatcher sees it after
// a default engine is built (GNU defaults + this library's builtin overlays).
func builtinBindMaps(t *testing.T) map[string]map[string]inputrc.Bind {
	t.Helper()

	_, cfg := NewEngine(&core.Keys{}, &core.Iterations{})

	return cfg.Binds
}

// collisions returns, for a keymap, the ConvertMeta key bytes that more than one
// sequence maps to with DIFFERING binds — inputs whose exact match would depend
// on iteration order if matchBind did not impose a deterministic order.
func collisions(binds map[string]inputrc.Bind) map[string][]inputrc.Bind {
	bySeq := make(map[string][]inputrc.Bind)

	for sequence, bind := range binds {
		seq := strutil.ConvertMeta([]rune(sequence))
		bySeq[seq] = append(bySeq[seq], bind)
	}

	out := make(map[string][]inputrc.Bind)

	for seq, list := range bySeq {
		differ := false

		for _, b := range list[1:] {
			if b != list[0] {
				differ = true

				break
			}
		}

		if differ {
			out[seq] = list
		}
	}

	return out
}

// TestMatchBindSortIsLoadBearing documents why matchBind must impose a
// deterministic order: the default keymaps DO contain sequences that collapse
// (via ConvertMeta) to the same key bytes with different actions, e.g. ESC-prefixed
// meta bindings overlapping a self-insert. With those collisions present, dropping
// the ordering (as a naive optimization would) makes the exact `match` depend on
// Go's randomized map iteration — i.e. nondeterministic keybind resolution. If
// this ever reports zero collisions, the determinism requirement can be revisited.
func TestMatchBindSortIsLoadBearing(t *testing.T) {
	binds := builtinBindMaps(t)[string(Emacs)]

	cols := collisions(binds)
	if len(cols) == 0 {
		t.Fatal("expected ConvertMeta collisions in the emacs keymap; if truly none, matchBind no longer needs to order its matches")
	}

	t.Logf("emacs keymap has %d colliding key sequences whose exact match is disambiguated only by matchBind's ordering", len(cols))
}

// TestMatchBindResolvesDeterministically guards the property the ordering buys:
// for a colliding input, matchBind must return the SAME exact match on every
// call despite map iteration randomness. Runs many times so a regression to
// unordered iteration would be caught.
func TestMatchBindResolvesDeterministically(t *testing.T) {
	eng := &Engine{}
	binds := builtinBindMaps(t)[string(Emacs)]

	cols := collisions(binds)
	if len(cols) == 0 {
		t.Skip("no collisions to probe")
	}

	// Pick one colliding input deterministically (smallest key bytes).
	var probe string

	for seq := range cols {
		if probe == "" || seq < probe {
			probe = seq
		}
	}

	want, _ := eng.matchBind([]byte(probe), binds)

	for range 64 {
		got, _ := eng.matchBind([]byte(probe), binds)
		if got != want {
			t.Fatalf("matchBind(%q) is nondeterministic: got %+v, first saw %+v", probe, got, want)
		}
	}
}

// TestUnboundFunctionKeyIsDroppedWhole is N-094: the dispatcher stopped at the
// first key of a function key's sequence that was no bind's prefix, and the
// keys behind it ran as typed. F5 left ~ in the line, and in vi insert mode
// its Esc went to command mode first, where the ~ changed case.
func TestUnboundFunctionKeyIsDroppedWhole(t *testing.T) {
	tests := []struct {
		name, mode, input string
		action            string // What runs: "" for nothing.
	}{
		{"F5", "emacs", "\x1b[15~", ""},
		{"F12", "emacs", "\x1b[24~", ""},
		{"Shift+F3", "emacs", "\x1b[1;2R", ""},
		{"Shift+F1", "emacs", "\x1b[1;2P", ""},
		{"Ctrl+F3", "emacs", "\x1b[1;5R", ""},
		{"F5 in vi insert", "vi-insert", "\x1b[15~", ""},
		{"Shift+F3 in vi insert", "vi-insert", "\x1b[1;2R", ""},

		// Bound sequences still run.
		{"Right", "emacs", "\x1b[C", "forward-char"},
		{"Ctrl+Right", "emacs", "\x1b[1;5C", "forward-word"},
		{"Ctrl+Delete", "emacs", "\x1b[3;5~", "kill-word"},
		{"Delete in vi insert", "vi-insert", "\x1b[3~", "delete-char"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			keys := &core.Keys{}
			eng, _ := NewEngine(keys, &core.Iterations{})
			eng.main = Mode(test.mode)

			// A key typed behind the function key, in the same read.
			keys.Feed(true, []rune(test.input+"z")...)

			bind, _, prefix := MatchMain(eng)
			if prefix {
				t.Fatalf("matched only a prefix")
			}

			if bind.Action != test.action {
				t.Errorf("action = %q, want %q", bind.Action, test.action)
			}

			var left []byte

			for {
				key, empty := core.PopKey(keys)
				if empty {
					break
				}

				left = append(left, key)
			}

			if string(left) != "z" {
				t.Errorf("keys left = %q, want %q", left, "z")
			}
		})
	}
}
