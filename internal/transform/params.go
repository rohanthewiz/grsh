package transform

import (
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"strings"
)

// paramSite is a place in a chunk's ORIGINAL lines where a method's
// unnamed parameter type starts: chunk line index and byte offset within
// that line.
type paramSite struct{ line, off int }

// unnamedParamSites reports where `_ ` has to go so that a method's own
// parameter list can follow its receiver in one func literal.
//
// The method hoist moves the receiver into the parameter list:
//
//	func (t T) f(int, string) int   →   __m_T_f := func(t T, int, string) int
//
// and Go does not allow a list to mix named and unnamed parameters, so
// go/parser refuses the right-hand side (`missing parameter type`). The
// receiver is always named (an unnamed one is emitted as `_ T`, see
// rewriteGoChunk), so the list is made all-named by naming every
// parameter `_`:
//
//	__m_T_f := func(t T, _ int, _ string) int
//
// The all-unnamed alternative, `func(T, int, string)`, was not taken: it
// is reachable only when the receiver is unnamed too, so it would be a
// second path covering a subset of the first. `_` costs the interpreter
// nothing, since flattenParams already binds an unnamed parameter as `_`.
//
// open indexes the "(" that starts the parameter list on lines[0]. The
// list may run across lines (one parameter per line, a trailing comma),
// so the chunk is joined and scanned as Go tokens from there:
//
//	lines[0]   func (t T) h(        ← open
//	lines[1]   	int,                 site {1, 1}
//	lines[2]   	...string,           site {2, 1}
//	lines[3]   ) int { ... }        ← matching ")" ends the list
//
// Nil means "leave the list alone": it is empty, its parameters are
// already named, or it could not be read as a Go parameter list. In the
// last case go/parser reports the real problem at the real place once the
// emitted program is parsed, which beats guessing here.
func unnamedParamSites(lines []string, open int) []paramSite {
	src := strings.Join(lines, "\n")
	if open < 0 || open >= len(src) || src[open] != '(' {
		return nil
	}
	end, ok := matchParamParen(src[open:])
	if !ok {
		return nil
	}
	list := src[open : open+end]

	// Named versus unnamed is decided by go/parser, not by looking at the
	// text: `(a, b)` is two unnamed types and `(a, b int)` two named ints,
	// and only the parser's own resolution of the list tells them apart.
	// `func` + the list is a func TYPE, which ParseExpr accepts as an
	// expression; the lead's length is subtracted from every offset below.
	const lead = "func"
	fset := token.NewFileSet()
	x, err := parser.ParseExprFrom(fset, "", lead+list, parser.SkipObjectResolution)
	if err != nil {
		return nil
	}
	ft, ok := x.(*ast.FuncType)
	if !ok || ft.Params == nil || len(ft.Params.List) == 0 {
		return nil
	}

	var sites []paramSite
	for _, f := range ft.Params.List {
		// A legal list is all one form, so one named field settles it.
		if len(f.Names) > 0 {
			return nil
		}
		// Unnamed parameters are never grouped: each field is one type,
		// and its Pos is where `_ ` belongs (the "..." of a variadic,
		// the "(" of a parenthesized type, the "func" of a func type).
		abs := open + fset.Position(f.Type.Pos()).Offset - len(lead)
		sites = append(sites, siteOf(lines, abs))
	}
	return sites
}

// matchParamParen returns the length of the parenthesized list that s
// starts with, closing ")" included.
//
// go/scanner does the reading, so a ")" inside a string, a rune literal
// or a comment (a struct tag, `/* (a) */`) is not mistaken for the end.
// Only parentheses are counted: brackets and braces inside a parameter
// list (`[]int`, `struct{ A int }`) are balanced in any legal list and
// cannot hide a ")" from the scanner.
//
// An ILLEGAL token or any scanner error gives up. Neither belongs in a Go
// parameter list, and the likeliest source of one here is a `$(...)`
// capture written where a parameter should be.
func matchParamParen(s string) (int, bool) {
	fset := token.NewFileSet()
	file := fset.AddFile("", fset.Base(), len(s))
	var sc scanner.Scanner
	sc.Init(file, []byte(s), nil, 0) // mode 0: comments are skipped
	depth := 0
	for {
		pos, tok, _ := sc.Scan()
		if sc.ErrorCount > 0 {
			return 0, false
		}
		switch tok {
		case token.EOF, token.ILLEGAL:
			return 0, false
		case token.LPAREN:
			depth++
		case token.RPAREN:
			depth--
			if depth == 0 {
				return file.Offset(pos) + 1, true
			}
		}
	}
}

// siteOf turns an offset into strings.Join(lines, "\n") back into a line
// index and an offset within that line.
func siteOf(lines []string, abs int) paramSite {
	for i, ln := range lines {
		if abs <= len(ln) {
			return paramSite{line: i, off: abs}
		}
		abs -= len(ln) + 1 // the line and the "\n" that joined it
	}
	// Unreachable for an offset taken from the joined text; the last
	// line's end is the safe answer.
	last := len(lines) - 1
	return paramSite{line: last, off: len(lines[last])}
}
