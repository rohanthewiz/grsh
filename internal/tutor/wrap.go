package tutor

import (
	"strings"
	"unicode/utf8"
)

// wrapProse fits a step's prose to the panel (N-012).
//
// Prose is written by hand, broken where its author liked at about 72
// columns, and the panel is anything from 40 to 76 wide (termWidth). A
// line longer than the terminal used to be left to the terminal, which
// wraps it at an arbitrary column and leaves the next line looking like a
// stray fragment. Now:
//
//   - A paragraph whose lines all fit is printed exactly as written. The
//     author's breaks are part of the writing, and on a normal-width
//     terminal nothing changes at all.
//   - A paragraph with a line that does not fit is reflowed as a whole,
//     at word boundaries, to max columns.
//
// What counts as a paragraph is deliberately narrow: a run of plain
// lines. A blank line ends one, and a line that starts a list item
// (`- `, `* `, `1. `) or is indented starts a new block -- an indented
// line is never reflowed at all, since indentation in prose is a picture
// (an aligned example) that rewrapping would destroy. Inline `code` and
// **bold** spans are kept whole, so a reflow never splits the markers
// inline() pairs up, and a span longer than max simply overflows.
func wrapProse(lines []string, max int) []string {
	var out []string
	var para []string
	flush := func() {
		if len(para) == 0 {
			return
		}
		if fits(para, max) {
			out = append(out, para...)
		} else {
			out = append(out, reflow(strings.Join(para, " "), max)...)
		}
		para = para[:0]
	}
	for _, ln := range lines {
		switch {
		case ln == "":
			flush()
			out = append(out, "")
		case ln[0] == ' ' || ln[0] == '\t':
			flush()
			out = append(out, ln) // a picture: never reflowed
		case startsListItem(ln):
			flush()
			para = append(para, ln)
		default:
			para = append(para, ln)
		}
	}
	flush()
	return out
}

func fits(lines []string, max int) bool {
	for _, l := range lines {
		if utf8.RuneCountInString(l) > max {
			return false
		}
	}
	return true
}

func startsListItem(ln string) bool {
	if strings.HasPrefix(ln, "- ") || strings.HasPrefix(ln, "* ") {
		return true
	}
	i := 0
	for i < len(ln) && ln[i] >= '0' && ln[i] <= '9' {
		i++
	}
	return i > 0 && strings.HasPrefix(ln[i:], ". ")
}

// reflow greedily fills lines of at most max runes from the paragraph's
// words, where a word is a run of non-blanks or a whole `code` / **bold**
// span (which may contain blanks).
func reflow(text string, max int) []string {
	var out []string
	var cur strings.Builder
	curLen := 0
	for _, w := range proseWords(text) {
		n := utf8.RuneCountInString(w)
		if curLen > 0 && curLen+1+n > max {
			out = append(out, cur.String())
			cur.Reset()
			curLen = 0
		}
		if curLen > 0 {
			cur.WriteByte(' ')
			curLen++
		}
		cur.WriteString(w)
		curLen += n
	}
	if curLen > 0 {
		out = append(out, cur.String())
	}
	return out
}

// proseWords splits text at blanks outside `code` and **bold** spans. An
// unclosed marker is treated as ordinary text, as inline() treats it.
func proseWords(text string) []string {
	var words []string
	var cur strings.Builder
	for i := 0; i < len(text); {
		switch {
		case text[i] == ' ' || text[i] == '\t':
			if cur.Len() > 0 {
				words = append(words, cur.String())
				cur.Reset()
			}
			i++
		case text[i] == '`':
			if j := strings.IndexByte(text[i+1:], '`'); j >= 0 {
				cur.WriteString(text[i : i+j+2])
				i += j + 2
				continue
			}
			cur.WriteByte(text[i])
			i++
		case strings.HasPrefix(text[i:], "**"):
			if j := strings.Index(text[i+2:], "**"); j >= 0 {
				cur.WriteString(text[i : i+j+4])
				i += j + 4
				continue
			}
			cur.WriteString("**")
			i += 2
		default:
			cur.WriteByte(text[i])
			i++
		}
	}
	if cur.Len() > 0 {
		words = append(words, cur.String())
	}
	return words
}
