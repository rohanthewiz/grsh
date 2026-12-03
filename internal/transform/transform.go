// Package transform rewrites classified .grsh source into one valid Go
// file plus a side table of parsed shell fragments.
//
// The rewrite is strictly line-preserving: physical line N of the script
// is physical line N of the emitted region, so with the //line directive
// every go/token position already reports .grsh coordinates.
//
// Rewrites:
//   - shell chunk            → __shell(n)          (n indexes the side table)
//   - $(...) inside Go lines → __capture(n)
//   - top-level `func f(...)` → `f := func(...)`   (interp pre-hoists these)
//   - import "x"             → __import("x")
//   - # comments / blanks    → empty lines
package transform

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/rohanthewiz/grsh/internal/classify"
	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/serr"
)

// Result is the transformed program.
type Result struct {
	GoSrc string
	Tab   []*shellparse.CmdList // side table; __shell(n)/__capture(n) index it

	// Cols records, per script line, the rewrites that changed that
	// line's length. Lines the transform left alone have no entry. See
	// ColEdit and OrigCol.
	Cols map[int][]ColEdit
}

// ColEdit is one in-line rewrite: the script's bytes [OrigStart, OrigEnd)
// were replaced by the emitted bytes [NewStart, NewEnd). Offsets are
// 0-based within the line.
//
// The transform preserves LINES exactly, which is what lets a //line
// directive make every go/token line number a script line number. It does
// not preserve columns on the lines it rewrites:
//
//	script    out := $(echo hi) + nope
//	emitted   out := __capture(0) + nope
//	                 ^^^^^^^^^^^^  2 bytes longer than what it replaced
//
// so `nope` sits at column 21 of the script and column 23 of the emitted
// line, and a caret drawn from the emitted column lands two characters to
// the right of the thing it is pointing at. Recording the edits is enough
// to undo that; nothing else on the line moves.
type ColEdit struct {
	OrigStart, OrigEnd int
	NewStart, NewEnd   int
}

// growth is how many bytes longer than the script's the edits leave a
// line: the emitted offset of anything to the right of all of them is its
// script offset plus this.
func growth(edits []ColEdit) int {
	g := 0
	for _, e := range edits {
		g += (e.NewEnd - e.NewStart) - (e.OrigEnd - e.OrigStart)
	}
	return g
}

// OrigCol maps a 1-based column of the EMITTED program back to the
// 1-based column of the script, for the given script line.
//
// Edits on a line are stored left to right and never overlap, so one pass
// settles it:
//
//	before the first edit        unchanged
//	inside an edit's new text    the start of what it replaced -- the
//	                             emitted bytes there (`__capture(0)`) have
//	                             no counterpart in the script, and the
//	                             construct's first character is the
//	                             honest place to point
//	after an edit                shifted back by that edit's growth,
//	                             measured from the edit's own end so the
//	                             shifts of earlier edits are already in it
//
// A column of 0 means "unknown" to go/token and stays 0.
func (r *Result) OrigCol(line, col int) int {
	if r == nil || col <= 0 {
		return col
	}
	edits := r.Cols[line]
	if len(edits) == 0 {
		return col
	}
	t := col - 1 // 0-based offset into the emitted line
	orig := t
	for _, e := range edits {
		if t < e.NewStart {
			break // edits are ordered; nothing further left of t
		}
		if t < e.NewEnd {
			return e.OrigStart + 1
		}
		orig = e.OrigEnd + (t - e.NewEnd)
	}
	return orig + 1
}

// File transforms classified chunks. baseTab offsets side-table indices so
// a Session can accumulate fragments across Eval calls (REPL seam).
func File(name string, chunks []classify.Chunk, baseTab int) (*Result, error) {
	res := &Result{}
	var out []string

	addTab := func(cl *shellparse.CmdList) int {
		res.Tab = append(res.Tab, cl)
		return baseTab + len(res.Tab) - 1
	}
	// addCols is called by the Go-chunk rewriter for each line it changed.
	// The map is allocated on first use: most scripts are mostly lines the
	// transform never touches.
	addCols := func(line int, edits []ColEdit) {
		if len(edits) == 0 {
			return
		}
		if res.Cols == nil {
			res.Cols = map[int][]ColEdit{}
		}
		res.Cols[line] = edits
	}

	for _, ch := range chunks {
		switch ch.Kind {
		case classify.Blank:
			out = append(out, "")
		case classify.Shell:
			cl, err := shellparse.Parse(ch.Text)
			if err != nil {
				return nil, serr.Wrap(err, "loc", fmt.Sprintf("%s:%d", name, ch.StartLine))
			}
			out = append(out, fmt.Sprintf("__shell(%d)", addTab(cl)))
			for l := ch.StartLine + 1; l <= ch.EndLine; l++ {
				out = append(out, "")
			}
		case classify.Go:
			lines := strings.Split(ch.Text, "\n")
			lines, err := rewriteGoChunk(name, ch, lines, addTab, addCols)
			if err != nil {
				return nil, err
			}
			out = append(out, lines...)
		}
	}

	var b strings.Builder
	b.WriteString("package main\nfunc __main() {\n")
	// The directive carries a COLUMN as well as a line, and that third
	// field is load-bearing. go/token treats `//line f:1` as "column
	// information is unavailable from here on" and reports column 0 for
	// every position after it -- go/parser's syntax errors included. So
	// every error read `script.grsh:2:0:`, and the REPL's caret, which
	// needs a column to point at, never fired outside its own unit test.
	//
	// `//line f:1:1` says the next line starts at line 1, column 1, and
	// lines after it keep their real columns. Those are columns of the
	// EMITTED program, which differ from the script's only on lines this
	// package rewrote; Result.OrigCol undoes that difference.
	fmt.Fprintf(&b, "//line %s:1:1\n", name)
	b.WriteString(strings.Join(out, "\n"))
	b.WriteString("\n}\n")
	res.GoSrc = b.String()
	return res, nil
}

var (
	topFuncRe = regexp.MustCompile(`^(\s*)func\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	// methodRe matches a method declaration's opening up to the "(" of its
	// parameter list. Groups: 1 indent, 2 receiver name, 3 "*" or "",
	// 4 receiver type, 5 method name.
	//
	// The receiver name is optional, as it is in Go: `func (T) f(` and
	// `func (*T) f(` leave group 2 empty. The optional group needs no
	// lookahead to stay unambiguous: in `(T)` it takes "T", then needs
	// whitespace and finds ")", so it matches nothing and "T" goes to the
	// type group; in `(*T)` it cannot start at "*" at all.
	methodRe     = regexp.MustCompile(`^(\s*)func\s*\(\s*(?:([A-Za-z_][A-Za-z0-9_]*)\s+)?(\*?)\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)\s*([A-Za-z_][A-Za-z0-9_]*)\s*\(`)
	importRe     = regexp.MustCompile(`^\s*import\s+(?:[A-Za-z_][A-Za-z0-9_]*\s+)?"([^"]+)"\s*$`)
	quotedPathRe = regexp.MustCompile(`"([^"]+)"`)
)

// MethodPrefix names the globals that top-level method declarations become:
// `func (p Point) Dist(...)` → `__m_Point_Dist := func(p Point, ...)`. The
// interpreter hoists them like other top-level funcs and dispatches
// sv.Dist(...) to __m_Point_Dist with the receiver prepended.
const MethodPrefix = "__m_"

func rewriteGoChunk(name string, ch classify.Chunk, lines []string, addTab func(*shellparse.CmdList) int, addCols func(line int, edits []ColEdit)) ([]string, error) {
	// import "x" (single-line or grouped) → __import calls, blank filler.
	if strings.HasPrefix(strings.TrimSpace(lines[0]), "import") {
		return rewriteImports(name, ch, lines, addCols)
	}

	// Top-level `func name(` → `name := func(` (same line, positions keep).
	//
	// pre holds, per chunk line index, the rewrites that precede that
	// line's captures: the func/method hoist at the start of the chunk's
	// first line, and the `_ ` a method's unnamed parameters are given
	// (unnamedParamSites), which may sit on any line the parameter list
	// spans. They are kept aside, left to right, so the capture edits
	// found afterwards -- measured on the already-rewritten line -- can be
	// shifted back into script columns.
	var pre map[int][]ColEdit
	if ch.Depth == 0 {
		if m := topFuncRe.FindStringSubmatch(lines[0]); m != nil {
			repl := m[1] + m[2] + " := func("
			pre = map[int][]ColEdit{0: {{OrigStart: len(m[1]), OrigEnd: len(m[0]), NewStart: len(m[1]), NewEnd: len(repl)}}}
			lines[0] = repl + lines[0][len(m[0]):]
		}
		// Method `func (p Point) Dist(` → `__m_Point_Dist := func(p Point, `
		// (receiver becomes the first parameter).
		if m := methodRe.FindStringSubmatch(lines[0]); m != nil {
			indent, recvName, star, recvType, name := m[1], m[2], m[3], m[4], m[5]
			// An unnamed receiver, `func (T) f(`, still becomes the
			// first parameter, and it is spelled `_ T` rather than a bare
			// `T`. A bare type would be read as a parameter NAME once the
			// method's own parameters are named: `func(T, k int)` is
			// T and k, both int, which parses and silently misbinds. `_`
			// keeps the receiver a type, matching what a named receiver
			// emits. Either way the receiver is a NAMED parameter, so the
			// method's own parameters must be named too: `func (T) f(int)`
			// would emit `func(_ T, int)`, which go/parser refuses
			// (`missing parameter type`). Unnamed ones are named `_` just
			// below (N-060).
			if recvName == "" {
				recvName = "_"
			}
			// Read the parameter list BEFORE the hoist rewrites line 0, so
			// the sites are in script columns. m[0] ends at the list's "(".
			sites := unnamedParamSites(lines, len(m[0])-1)
			rest := lines[0][len(m[0]):]
			head := indent + MethodPrefix + recvType + "_" + name +
				" := func(" + recvName + " " + star + recvType
			if !strings.HasPrefix(strings.TrimLeft(rest, " \t"), ")") {
				head += ", "
			}
			// Unlike the plain-func hoist this one is not a pure prefix
			// swap -- the receiver moves into the parameter list -- but
			// it is still one contiguous replacement of the declaration's
			// opening, which is all a ColEdit describes.
			pre = map[int][]ColEdit{0: {{OrigStart: len(indent), OrigEnd: len(m[0]), NewStart: len(indent), NewEnd: len(head)}}}
			lines[0] = head + rest

			// `_ ` before each unnamed parameter's type. Each insertion
			// is its own ColEdit with an empty original range, so OrigCol
			// sends a column on the `_ ` to the type it precedes and
			// shifts everything after it back by two. Sites come in list
			// order, so on any one line they are left to right, and the
			// emitted offset is the script offset plus what has already
			// grown on that line: the hoist's growth on line 0, two bytes
			// per earlier insertion.
			for _, s := range sites {
				at := s.off + growth(pre[s.line])
				lines[s.line] = lines[s.line][:at] + "_ " + lines[s.line][at:]
				pre[s.line] = append(pre[s.line], ColEdit{OrigStart: s.off, OrigEnd: s.off, NewStart: at, NewEnd: at + 2})
			}
		}
	}

	// $(...) captures, one physical line at a time.
	for i, ln := range lines {
		rewritten, caps, err := rewriteCaptures(name, ch.StartLine+i, ln, addTab)
		if err != nil {
			return nil, err
		}
		lines[i] = rewritten

		// Column bookkeeping for this line. rewriteCaptures reports its
		// edits against the line it was GIVEN, which may already carry
		// the hoist (line 0) or a parameter's `_ ` (any line of the
		// list), so its "original" offsets sit `grow` bytes right of the
		// script's. Every capture lies wholly after those rewrites: the
		// hoisted prefix ends at the opening paren of the parameter list,
		// and a list with a `$(` in it is never given `_ ` (the scanner
		// refuses the "$"), so one subtraction suffices.
		var edits []ColEdit
		if p := pre[i]; len(p) > 0 {
			edits = append(edits, p...)
			grow := growth(p)
			for k := range caps {
				caps[k].OrigStart -= grow
				caps[k].OrigEnd -= grow
			}
		}
		edits = append(edits, caps...)
		addCols(ch.StartLine+i, edits)
	}
	return lines, nil
}

// rewriteImports turns an import declaration, single-line or grouped,
// into one __import("path") call per path, ON THE LINE THAT PATH IS ON.
//
// It used to join every call onto the declaration's first line, which
// kept the line count but not the lines: `import (` / `"strings"` /
// `"nope"` reported the unknown package at 1:22 -- the `(` line, at a
// column that existed only in the emitted program. Each call now sits on
// its own path's line, and two ColEdits per line put the path literal
// back at the script's column:
//
//	script    \t"nope"            import "nope"
//	emitted   __import("nope")    __import("nope")
//	          ^^^^^^^^^ [0,q) of the script → `__import(`
//	                         ^ the rest of the line → `)`
//
// so OrigCol sends a position on the literal to the literal, and anything
// in the synthesized parts to the start of what they replaced.
func rewriteImports(name string, ch classify.Chunk, lines []string, addCols func(line int, edits []ColEdit)) ([]string, error) {
	out := make([]string, len(lines))
	for i, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "import" || t == "import (" || t == "(" || t == ")" || t == "" {
			continue // a blank filler line keeps the line count
		}
		// `import "x"`, `import alias "x"`, or inside a block `"x"` /
		// `alias "x"`: in every form the path is the first quoted string.
		// The alias is dropped, as it always has been -- __import binds
		// the package under its own name.
		if importRe.MatchString(ln) || !strings.HasPrefix(t, "import") {
			if loc := quotedPathRe.FindStringIndex(ln); loc != nil {
				const head = "__import("
				lit := ln[loc[0]:loc[1]]
				out[i] = head + lit + ")"
				litEnd := len(head) + len(lit)
				addCols(ch.StartLine+i, []ColEdit{
					{OrigStart: 0, OrigEnd: loc[0], NewStart: 0, NewEnd: len(head)},
					{OrigStart: loc[1], OrigEnd: len(ln), NewStart: litEnd, NewEnd: litEnd + 1},
				})
				continue
			}
		}
		return nil, serr.New("unsupported import form", "loc",
			fmt.Sprintf("%s:%d", name, ch.StartLine+i), "line", t)
	}
	return out, nil
}

// rewriteCaptures replaces $(...) with __capture(n) on one Go source line,
// skipping Go string literals and // comments. Each replacement is also
// returned as a ColEdit whose "original" offsets index ln as given.
func rewriteCaptures(name string, lineNum int, ln string, addTab func(*shellparse.CmdList) int) (string, []ColEdit, error) {
	var b strings.Builder
	var edits []ColEdit
	i := 0
	for i < len(ln) {
		c := ln[i]
		switch {
		case c == '/' && i+1 < len(ln) && ln[i+1] == '/':
			b.WriteString(ln[i:])
			return b.String(), edits, nil
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(ln) && ln[j] != c {
				if ln[j] == '\\' {
					j++
				}
				j++
			}
			// A backslash as the line's last byte steps j one past the
			// end: `x := "a\` crashed the shell with a slice-bounds panic
			// (FuzzSessionEvalGoOnly). The literal is unterminated; keep
			// the rest of the line and let go/parser report it.
			if j > len(ln) {
				j = len(ln)
			} else if j < len(ln) {
				j++
			}
			b.WriteString(ln[i:j])
			i = j
		case c == '`':
			j := strings.IndexByte(ln[i+1:], '`')
			if j < 0 {
				// Raw string continues past this line; emit rest verbatim.
				b.WriteString(ln[i:])
				return b.String(), edits, nil
			}
			b.WriteString(ln[i : i+j+2])
			i += j + 2
		case c == '$' && i+1 < len(ln) && ln[i+1] == '(':
			inner, end, err := scanShellParen(ln, i+1)
			if err != nil {
				return "", nil, serr.Wrap(err, "loc", fmt.Sprintf("%s:%d", name, lineNum))
			}
			cl, err := shellparse.Parse(inner)
			if err != nil {
				return "", nil, serr.Wrap(err, "loc", fmt.Sprintf("%s:%d", name, lineNum))
			}
			newStart := b.Len()
			fmt.Fprintf(&b, "__capture(%d)", addTab(cl))
			edits = append(edits, ColEdit{OrigStart: i, OrigEnd: end, NewStart: newStart, NewEnd: b.Len()})
			i = end
		default:
			b.WriteByte(c)
			i++
		}
	}
	return b.String(), edits, nil
}

// scanShellParen scans a shell-quoted balanced (...) starting at the '('.
// Returns the interior and the index just past the ')'.
func scanShellParen(s string, open int) (string, int, error) {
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
