package classify

import (
	"strings"

	"github.com/rohanthewiz/serr"
)

// This file is the one definition of how far a `$(...)` in Go code
// reaches, and the means of hiding its interior from go/scanner.
//
// A capture is a piece of shell inside a Go line. Three stages have to
// agree on where it ends:
//
//	classify     where does the Go logical line end?      BlankCapture
//	transform    which text becomes `__capture(n)`?       ScanCapture
//	highlight    which text is painted as shell?          BlankCapture
//
// The transform always read the interior as shell. The other two ran
// go/scanner straight through it, where shell text means something else:
//
//	x := $(curl https://example.com/)
//	                  ^^^^^^^^^^^^^^^ a comment, closing paren and all
//	x := $(echo it\'s)
//	               ^^^ an unterminated rune literal
//	x := $(echo \()
//	             ^ an open parenthesis
//
// Each left a paren open, so the classifier went on joining lines and a
// good script failed as `incomplete Go statement at end of script`
// (N-067). Sharing one scanner means the stages cannot drift apart again.

// ScanCapture scans a shell-quoted balanced (...) starting at the '(' at
// s[open]. It returns the interior and the index just past the ')'.
//
// s must be a single physical line: a capture that has not closed by the
// end of s is an error, which is how the one-line rule is enforced.
func ScanCapture(s string, open int) (string, int, error) {
	depth := 0
	i := open
	for i < len(s) {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return "", 0, serr.New("unterminated single quote in $(...)")
			}
			i += j + 1
		case '"':
			i++
			for i < len(s) && s[i] != '"' {
				if s[i] == '\\' {
					i++
				}
				i++
			}
			if i >= len(s) {
				return "", 0, serr.New("unterminated double quote in $(...)")
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[open+1 : i], i + 1, nil
			}
		}
		i++
	}
	return "", 0, serr.New("unclosed $(...) capture (must be on one line)")
}

// BlankCapture overwrites the interior of the capture whose '$' is at
// src[at] with spaces in b, so that a go/scanner reading b sees `$`, `(`
// and `)` and nothing between them. b must be a private byte copy of src.
// It returns the index just past the ')'.
//
// It returns 0 and no error when src[at] does not start a `$(`, and
// ScanCapture's error when the capture does not close on its own line.
// Either way b is unchanged.
//
// # When to call it
//
// Call it when the scanner has just returned the '$' (as token.ILLEGAL,
// since '$' is not Go). Waiting for that token is what makes the context
// right for free: go/scanner has already ruled out a `$(` inside a string,
// a raw string or a comment, and none of that logic is repeated here.
//
//	b:       x := $(curl https://example.com/) + y
//	              ^^^
//	              ||rdOffset: the next byte the scanner will read
//	              |s.ch, already read: always the '('
//	              the token just returned
//
//	after:   x := $(                         ) + y
//
// This writes to the scanner's input while it is being scanned, which is
// sound because go/scanner keeps the slice it is given and looks exactly
// one character ahead, and that character is the '('. The alternative, a
// second scanner started at the ')', needs a new token.File per capture
// and line numbers rebased onto it. Overwriting in place costs nothing and
// keeps every offset and line number true. TestCaptureInteriorIsNotGo has
// captures whose first byte matters (`$(//bin/echo x)`), so a scanner that
// read further ahead would be caught.
//
// Spaces rather than removal, for the same reason: offsets hold.
func BlankCapture(b []byte, src string, at int) (int, error) {
	if at+1 >= len(src) || src[at] != '$' || src[at+1] != '(' {
		return 0, nil
	}
	line := src[at:]
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = line[:nl]
	}
	_, n, err := ScanCapture(line, 1)
	if err != nil {
		return 0, err
	}
	end := at + n
	for k := at + 2; k < end-1; k++ {
		b[k] = ' '
	}
	return end, nil
}

// openCaptureErr is a Go line holding a capture that does not close on the
// line it opens on (N-074).
//
// It is an error of its own and deliberately not ErrIncomplete. Every other
// open paren can be closed further down, so the classifier asks for another
// line; this one cannot, whatever is typed next. Asking anyway left the
// prompt on `...` with no way out but Ctrl+C, and in a script joined every
// line below to this one and blamed the end of the file.
//
// The text is ScanCapture's, so a script reads the same words here as it
// would from the transform.
type openCaptureErr struct {
	err  error
	line int // index of the line the capture is on, not of the statement's first
}

func (e openCaptureErr) Error() string { return e.err.Error() }
func (e openCaptureErr) Unwrap() error { return e.err }
