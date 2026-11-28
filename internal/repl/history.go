package repl

import (
	"os"
	"path/filepath"
	"strings"
)

// historyStore persists complete input units — a multi-line func or
// heredoc is one entry, not N fragments the way readline's per-physical-
// line history records it. Format is fish-style: one unit per file line,
// backslash and newline escaped. chzyer's own history keeps handling
// up-arrow recall; this store backs `session save` (and, later, unit
// recall and autosuggestions when the editor is swapped).
type historyStore struct {
	path         string
	units        []string // newest last
	sessionStart int      // index of the first unit from this session
	// lastSaved is the unit most recently written to the file, for the
	// consecutive-duplicate check in Append.
	lastSaved string
}

// The file is bounded (N-024). It used to grow forever -- every unit of
// every session, read whole at every startup -- and to store a command
// run five times in a row five times. maxUnits is what a compaction keeps;
// compaction runs on open, and only once the file is a quarter over the
// cap, so a store near the limit is not rewritten on every start.
const (
	maxUnits     = 10000
	compactSlack = maxUnits / 4
)

// openHistory loads path (missing file → empty store). An empty path
// disables persistence but keeps the in-memory store working.
//
// Loading collapses consecutive duplicates, which a file written by an
// older build may hold, and keeps the newest maxUnits. When that changed
// anything the file is rewritten to match (see compactHistory).
func openHistory(path string) *historyStore {
	h := &historyStore{path: path}
	if path == "" {
		return h
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return h
	}
	lines := 0
	for _, ln := range strings.Split(string(b), "\n") {
		if ln == "" {
			continue
		}
		lines++
		u := unescapeUnit(ln)
		if n := len(h.units); n > 0 && h.units[n-1] == u {
			continue
		}
		h.units = append(h.units, u)
	}
	dups := lines - len(h.units)
	if over := len(h.units) - maxUnits; over > compactSlack || (dups > 0 && len(h.units) > 0) {
		if over > 0 {
			h.units = h.units[over:]
		}
		compactHistory(path, h.units)
	}
	if n := len(h.units); n > 0 {
		h.lastSaved = h.units[n-1]
	}
	h.sessionStart = len(h.units)
	return h
}

// compactHistory rewrites the file to hold exactly units. It writes a
// temporary file beside it and renames it into place, so a crash or a
// full disk mid-write leaves the old history rather than half of it --
// and a second grsh appending meanwhile loses at most its last unit, not
// the file. Failures are ignored: history is a convenience.
func compactHistory(path string, units []string) {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".grsh_units-*")
	if err != nil {
		return
	}
	var b strings.Builder
	for _, u := range units {
		b.WriteString(escapeUnit(u))
		b.WriteByte('\n')
	}
	_, werr := tmp.WriteString(b.String())
	cerr := tmp.Close()
	if werr != nil || cerr != nil || os.Chmod(tmp.Name(), 0600) != nil || os.Rename(tmp.Name(), path) != nil {
		_ = os.Remove(tmp.Name())
	}
}

// Append records one complete input unit and persists it.
//
// The in-memory store keeps every unit, repeats included: `session save`
// turns this session into a script, and a command run twice is two lines
// of it. The FILE skips a unit identical to the one before it -- recall
// and suggestions gain nothing from five copies of `make` in a row, and
// that is most of what made the file grow.
func (h *historyStore) Append(unit string) {
	if strings.TrimSpace(unit) == "" {
		return
	}
	h.units = append(h.units, unit)
	if h.path == "" || unit == h.lastSaved {
		return
	}
	h.lastSaved = unit
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return // history is a convenience; never break the prompt over it
	}
	defer f.Close()
	_, _ = f.WriteString(escapeUnit(unit) + "\n")
}

// Units returns all stored units, oldest first.
func (h *historyStore) Units() []string { return h.units }

// LenUnits returns the number of stored units.
func (h *historyStore) LenUnits() int { return len(h.units) }

// SessionUnits returns only the units entered in this session.
func (h *historyStore) SessionUnits() []string { return h.units[h.sessionStart:] }

// Last returns the most recent n units (oldest first); n <= 0 or n larger
// than the store returns everything.
func (h *historyStore) Last(n int) []string {
	if n <= 0 || n >= len(h.units) {
		return h.units
	}
	return h.units[len(h.units)-n:]
}

func escapeUnit(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, "\n", `\n`)
}

func unescapeUnit(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			if s[i] == 'n' {
				b.WriteByte('\n')
			} else {
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// unitHistoryPath returns ~/.grsh_units, or "" when home is unknown.
func unitHistoryPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".grsh_units")
}
