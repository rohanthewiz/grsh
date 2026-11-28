package shellparse

import (
	"strconv"
	"strings"
	"unicode"
)

// Brace expansion: a{b,c}d → abd acd, and {1..3} → 1 2 3.
//
// grsh spends `{...}` on Go interpolation, so brace lists collide with it
// by design, and need a rule that tells them apart (N-026). The rule is
// one Go itself supplies: an expression never has a comma at its top
// level. `{f(a, b)}`, `{[]int{1, 2}}` and `{"a,b"}` all keep their commas
// inside a call, a literal or a string; `{b,c}` has one at depth zero, so
// it cannot be Go and is a list. A range `1..3` is never Go either. Two
// more conditions keep the rule from reaching too far:
//
//   - No unquoted blank inside. bash only brace-expands a single word, so
//     `{a, b}` is not a list there; here it stays Go and fails as Go.
//   - Unquoted context only. Inside "..." a brace is interpolation, as it
//     is in bash, where "{a,b}" is literal.
//
// Expansion happens at PARSE time, producing one Word per alternative.
// That is bash's order -- brace expansion precedes every other expansion
// -- so `{a,b}$(date)` runs the substitution once per word, as bash does,
// and an alternative may itself hold $VAR, {expr} or a nested list.

// braceAlts is a parsed brace list inside a word, before expansion: each
// alternative already expanded (a nested list makes one alternative into
// several words). It never survives parsing -- expandBraces replaces it.
type braceAlts struct{ alts []*Word }

func (braceAlts) seg() {}

// braceList reports whether inner (the text between the braces) is a
// brace list or range rather than a Go expression, and returns the
// alternatives' source text if so.
func braceList(inner string) ([]string, bool) {
	if strings.TrimSpace(inner) == "" {
		return nil, false
	}
	if alts, ok := braceRange(inner); ok {
		return alts, true
	}
	if braceRangeShape(inner) {
		return nil, true // a range, but too long: braceAltsOf reports it
	}
	var parts []string
	depth, start := 0, 0
	for i := 0; i < len(inner); i++ {
		switch c := inner[i]; c {
		case '\\':
			i++
		case '"', '\'':
			// Skip a quoted run. Its content is literal to the shell and a
			// string to Go; either way a comma in it is not a separator.
			for i++; i < len(inner) && inner[i] != c; i++ {
				if inner[i] == '\\' {
					i++
				}
			}
		case '`':
			if j := strings.IndexByte(inner[i+1:], '`'); j >= 0 {
				i += j + 1
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ' ', '\t', '\n':
			return nil, false // bash expands one word only; this is Go's to judge
		case ',':
			if depth == 0 {
				parts = append(parts, inner[start:i])
				start = i + 1
			}
		}
	}
	if parts == nil {
		return nil, false // no top-level comma: a Go expression
	}
	return append(parts, inner[start:]), true
}

// braceRange expands {N..M[..S]} over integers and {a..e} over single
// letters, as bash does. The step's sign is ignored; the direction comes
// from the endpoints.
func braceRange(inner string) ([]string, bool) {
	f := strings.Split(inner, "..")
	if len(f) != 2 && len(f) != 3 {
		return nil, false
	}
	step := 1
	if len(f) == 3 {
		s, err := strconv.Atoi(f[2])
		if err != nil || s == 0 {
			return nil, false
		}
		step = max(s, -s)
	}
	if a, errA := strconv.Atoi(f[0]); errA == nil {
		b, errB := strconv.Atoi(f[1])
		if errB != nil {
			return nil, false
		}
		// A bound, so `{1..100000000}` is an error rather than an
		// allocation the size of a disk (braceRangeShape still calls it a
		// range, so it is reported as one rather than as bad Go).
		if n := (max(a, b)-min(a, b))/step + 1; n > braceMax {
			return nil, false
		}
		var out []string
		if a <= b {
			for i := a; i <= b; i += step {
				out = append(out, strconv.Itoa(i))
			}
		} else {
			for i := a; i >= b; i -= step {
				out = append(out, strconv.Itoa(i))
			}
		}
		return out, true
	}
	ra, rb := []rune(f[0]), []rune(f[1])
	if len(ra) != 1 || len(rb) != 1 || !unicode.IsLetter(ra[0]) || !unicode.IsLetter(rb[0]) {
		return nil, false
	}
	var out []string
	if ra[0] <= rb[0] {
		for r := ra[0]; r <= rb[0]; r += rune(step) {
			out = append(out, string(r))
		}
	} else {
		for r := ra[0]; r >= rb[0]; r -= rune(step) {
			out = append(out, string(r))
		}
	}
	return out, true
}

// braceRangeShape reports whether inner is spelled like an integer range,
// whatever its length.
func braceRangeShape(inner string) bool {
	f := strings.Split(inner, "..")
	if len(f) != 2 && len(f) != 3 {
		return false
	}
	for _, x := range f {
		if _, err := strconv.Atoi(x); err != nil {
			return false
		}
	}
	return true
}

// braceMax caps how many words one brace expression may produce,
// counting the cross product of a word's lists.
const braceMax = 10000

// parseBraceAlts parses each alternative as a shell word of its own, so
// it can hold quoting, $VAR, {expr} or a nested list. An empty
// alternative (`a{,b}`) is an empty word, which joins as nothing.
func (p *parser) parseBraceAlts(inner string, texts []string) (Segment, error) {
	if texts == nil {
		return nil, p.errf("brace range {%s} would produce more than %d words", inner, braceMax)
	}
	var alts []*Word
	for _, t := range texts {
		if t == "" {
			alts = append(alts, &Word{})
			continue
		}
		sub := &parser{s: t}
		w, err := sub.parseWord()
		if err != nil {
			return nil, err
		}
		if !sub.eof() {
			return nil, p.errf("unexpected %q in brace list {%s}", sub.rest(8), strings.Join(texts, ","))
		}
		ws, err := sub.expandBraces(w)
		if err != nil {
			return nil, err
		}
		alts = append(alts, ws...)
	}
	return braceAlts{alts: alts}, nil
}

// expandBraces returns w with each brace list multiplied out: the cross
// product of its lists, in bash's order (left list varies slowest). A word
// with no list is returned as is.
func (p *parser) expandBraces(w *Word) ([]*Word, error) {
	has := false
	for _, s := range w.Segs {
		if _, ok := s.(braceAlts); ok {
			has = true
			break
		}
	}
	if !has {
		return []*Word{w}, nil
	}
	out := []*Word{{}}
	for _, s := range w.Segs {
		ba, ok := s.(braceAlts)
		if !ok {
			for _, o := range out {
				o.Segs = append(o.Segs, s)
			}
			continue
		}
		if len(out)*len(ba.alts) > braceMax {
			return nil, p.errf("brace expansion would produce more than %d words", braceMax)
		}
		next := make([]*Word, 0, len(out)*len(ba.alts))
		for _, o := range out {
			for _, a := range ba.alts {
				segs := make([]Segment, 0, len(o.Segs)+len(a.Segs))
				segs = append(append(segs, o.Segs...), a.Segs...)
				next = append(next, &Word{Segs: segs})
			}
		}
		out = next
	}
	return out, nil
}
