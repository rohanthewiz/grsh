// Package classify decides, per logical line, whether source is a shell
// command or Go code, and groups physical lines into chunks for the
// transform stage.
//
// The decision order (documented in docs/LANGUAGE.md):
//  1. blank / # comment / whole-line // comment → Blank
//  2. leading `sh ` → Shell (escape hatch; prefix stripped)
//  3. leading '(', '{' or '}' → Go (escape hatch for bare expressions)
//  4. leading Go keyword (if, for, func, var, ...) → Go; `go` is
//     deliberately NOT in the set — `go build` is a command
//  5. `:=` outside quotes/parens → Go
//  6. leading declared identifier followed by Go-ish punctuation → Go,
//     also behind a dereference (`*p = 1`, `**pp++`); leading registered
//     package name followed by '.' → Go
//  7. default → Shell
package classify

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/rohanthewiz/serr"
)

type Kind int

const (
	Blank Kind = iota
	Shell
	Go
)

func (k Kind) String() string {
	switch k {
	case Shell:
		return "shell"
	case Go:
		return "go"
	}
	return "blank"
}

// Chunk is a contiguous run of physical lines with one classification.
type Chunk struct {
	Kind      Kind
	Text      string // Shell: joined logical text; Go: verbatim lines joined by \n
	StartLine int    // 1-based physical line
	EndLine   int    // inclusive
	Depth     int    // brace depth at the start of the chunk
	Rule      string // which rule decided (--explain)
}

// goKeywords are leading tokens that force Go classification.
// `go` is excluded on purpose: `go build` etc. must stay shell (rule 4).
var goKeywords = map[string]bool{
	"if": true, "for": true, "func": true, "var": true, "const": true,
	"type": true, "return": true, "switch": true, "select": true,
	"defer": true, "break": true, "continue": true, "fallthrough": true,
	"case": true, "default": true, "else": true, "struct": true,
	"interface": true, "map": true, "chan": true, "range": true,
	"import": true,
}

// Scope tracks declared identifiers for rule 6a.
type Scope struct {
	parent *Scope
	names  map[string]bool
}

func NewScope(parent *Scope) *Scope {
	return &Scope{parent: parent, names: map[string]bool{}}
}

func (s *Scope) Add(name string) {
	if name != "" && name != "_" {
		s.names[name] = true
	}
}

// root is the outermost scope, the session's globals.
func (s *Scope) root() *Scope {
	for s.parent != nil {
		s = s.parent
	}
	return s
}

func (s *Scope) Has(name string) bool {
	for sc := s; sc != nil; sc = sc.parent {
		if sc.names[name] {
			return true
		}
	}
	return false
}

// Classifier is incremental: a REPL can feed source chunk by chunk and
// scope/depth state carries over.
type Classifier struct {
	scope *Scope
	pkgs  map[string]bool
	depth int
	// blocks is the construct-label stack mirroring depth: one entry per
	// open brace, e.g. ["func greet", "for"]. The REPL renders it in the
	// continuation prompt so you always know what you are inside of.
	blocks []string
	// spec memoizes the last speculative classify (see speculate). It is
	// derived state: any mutation of the fields above must clear it.
	spec *specCache

	// Sourced, if set, returns the text of the files that a shell line
	// sources, for File to declare what they define (declareSourced).
	// Finding them means parsing shell and reading files, which is the
	// session's business and not the classifier's. Clone does not copy it:
	// a speculative classify happens on each keystroke, and must not read
	// files then.
	Sourced func(line string) []string
}

func New(pkgNames []string) *Classifier {
	pkgs := map[string]bool{}
	for _, n := range pkgNames {
		pkgs[n] = true
	}
	return &Classifier{scope: NewScope(nil), pkgs: pkgs}
}

// Predeclare seeds global identifiers (the interpreter's builtins like
// glob, status, errexit) so rule 6a recognizes calls to them.
func (c *Classifier) Predeclare(names ...string) {
	root := c.scope.root()
	for _, n := range names {
		root.Add(n)
	}
	c.spec = nil // scope changed: anything speculated against it is stale
}

// declareSourced makes the names that a sourced file defines known to the
// lines after the one that sources it (N-077).
//
// A script is classified as a whole before any of it runs, `source` included.
// So the names in lib.grsh were unknown when the line after `source lib.grsh`
// was classified, and `hello("Ada")` there was a command that does not exist.
// The file is therefore classified here, on a classifier of its own, only for
// what it leaves in the root scope. That is where `source` defines things when
// it runs, whatever block it is in, and it is as generous as File is with a
// script's own lines.
//
// An error in the file is left for `source` to report when it runs: by then
// the script may have written the file anew, or decided not to source it.
func (c *Classifier) declareSourced(line string) {
	if c.Sourced == nil {
		return
	}
	for _, src := range c.Sourced(line) {
		sub := &Classifier{scope: c.scope.root().clone(), pkgs: c.pkgs, Sourced: c.Sourced}
		_, _ = sub.File(src)
		for name := range sub.scope.root().names {
			c.Predeclare(name)
		}
	}
}

// File classifies a source chunk into contiguous classified chunks.
//
// On a failure (mid-statement Go, an unterminated heredoc, a capture that
// does not close on its line) the chunks classified so far are still
// returned, capped with a best-effort tail chunk covering the unfinished
// remainder — Preview highlights from them while the user is mid-unit. Error-checking callers are unaffected:
// they bail on err before touching chunks.
func (c *Classifier) File(src string) ([]Chunk, error) {
	// File advances scope, depth and the block stack as it goes, so any
	// memoized speculation about this classifier is stale the moment it is
	// called. Clearing here rather than at each mutation site keeps the
	// invariant local to the one function that can break it.
	c.spec = nil

	lines := strings.Split(src, "\n")
	c.predeclare(lines)
	// Index the source by line once per File call. Every Go logical line
	// then lexes directly out of these bytes; see goSrc for why sharing
	// them is what keeps consumeGo linear.
	gs := newGoSrc(src)

	var chunks []Chunk
	// labelOpen is true from a label line until the statement it labels
	// has been classified. A label is not a statement by itself, so a
	// source that ENDS on one is incomplete -- which is how the REPL knows
	// to keep reading after `outer:` instead of evaluating a bare label.
	labelOpen := false
	labelLine := 0 // 1-based line of the open label, for its error
	i := 0
	for i < len(lines) {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") {
			chunks = append(chunks, Chunk{Kind: Blank, StartLine: i + 1, EndLine: i + 1, Depth: c.depth})
			i++
			continue
		}
		// A label on a line of its own (`outer:`), which is where gofmt
		// puts one. It is emitted as a complete one-line Go chunk and
		// deliberately kept away from consumeGo: a Go line ending in a
		// colon is not semicolon-terminated, so consumeGo would join it to
		// the `for ... {` below, see a brace whose head token is not a
		// block keyword, take it for a composite literal, and swallow the
		// whole loop as one Go fragment -- shell lines in the body and
		// all. Emitted separately, the loop's own line is classified
		// exactly as it would be without a label, and go/parser reunites
		// the two because the transform keeps them adjacent.
		//
		// It changes no depth and declares nothing, so neither the block
		// tracker nor the scope hears about it.
		if isLabelLine(t) {
			chunks = append(chunks, Chunk{Kind: Go, Text: lines[i], StartLine: i + 1, EndLine: i + 1, Depth: c.depth, Rule: "label"})
			labelOpen, labelLine = true, i+1
			i++
			continue
		}
		labelOpen = false
		kind, rule := c.classifyLine(t)
		if kind == Shell {
			text, end, err := joinShell(lines, i)
			if err != nil {
				chunks = append(chunks, tailChunk(Shell, lines, i, c.depth))
				return chunks, err
			}
			if rule == "sh-prefix" {
				text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "sh"))
			}
			chunks = append(chunks, Chunk{Kind: Shell, Text: text, StartLine: i + 1, EndLine: end + 1, Depth: c.depth, Rule: rule})
			c.declareSourced(text)
			i = end + 1
			continue
		}
		text, end, err := gs.consumeGo(lines, i)
		if err != nil {
			chunks = append(chunks, tailChunk(Go, lines, i, c.depth))
			// lineno is the 1-based line the unfinished statement STARTS
			// on, or the line of the capture that can never be finished.
			// The classifier has no file name, so it is the runner that
			// turns this into the `name:line` every other error carries
			// (N-044); before, "incomplete Go statement at end of script"
			// said neither where nor which.
			at := i
			if open, ok := errors.AsType[openCaptureErr](err); ok {
				at = open.line
			}
			return chunks, serr.Wrap(err, "line", strings.TrimSpace(lines[at]), "lineno", strconv.Itoa(at+1))
		}
		startDepth := c.depth
		c.trackGoLine(text)
		chunks = append(chunks, Chunk{Kind: Go, Text: text, StartLine: i + 1, EndLine: end + 1, Depth: startDepth, Rule: rule})
		i = end + 1
	}
	if labelOpen {
		// Its own message, still ErrIncomplete underneath (the REPL keeps
		// reading on it), at the label's own line.
		at := labelLine
		name := strings.TrimSuffix(firstToken(strings.TrimSpace(lines[at-1])), ":")
		return chunks, serr.Wrap(labelOpenErr{name: name}, "lineno", strconv.Itoa(at))
	}
	return chunks, nil
}

// labelOpenErr is a source that ends on a label. It reads as itself and
// matches ErrIncomplete, so the REPL still keeps reading after `outer:`.
type labelOpenErr struct{ name string }

func (e labelOpenErr) Error() string        { return "label " + e.name + " has no statement after it" }
func (e labelOpenErr) Is(target error) bool { return target == ErrIncomplete }

// isLabelLine reports whether t (already trimmed) is a Go label standing
// alone on its line: an identifier, a colon, and nothing else but an
// optional `//` comment set off by a space.
//
// It is strict on purpose, because it runs BEFORE every other rule and a
// false positive would turn a command into Go:
//
//	outer:              label
//	outer:  // retry    label
//	default:            not a label -- a keyword (the switch clause)
//	x := 1              not a label -- `:=`
//	http://host/        not a label -- nothing may touch the colon
//	label: for ...      not a label LINE; see below
//
// The same-line form (`outer: for i := ... {`) is left to the ordinary
// rules. It classifies as Go and runs when the loop body is pure Go, but
// a shell line inside such a loop is not recognised, for the reason given
// where File calls this. Put the label on its own line, as gofmt does.
func isLabelLine(t string) bool {
	tok := firstToken(t)
	if tok == "" || tok == "_" || goKeywords[tok] {
		return false
	}
	rest := t[len(tok):]
	if !strings.HasPrefix(rest, ":") {
		return false
	}
	rest = rest[1:]
	if rest == "" {
		return true
	}
	// Anything after the colon must be whitespace then a comment.
	trimmed := strings.TrimLeft(rest, " \t")
	return len(trimmed) < len(rest) && strings.HasPrefix(trimmed, "//")
}

// stripLabel returns t without a leading `label:` when what follows the
// label is a for, switch or select -- the statements grsh accepts a label
// on -- and t unchanged otherwise (N-042).
//
// The own-line form (`outer:` alone, gofmt's) is its own chunk; see
// isLabelLine. This is the same-line form, `outer: for i := 0; ; {`,
// which used to work only when the loop body was pure Go: everything that
// looks at a Go line's FIRST token -- the classifier's keyword rule, the
// block-vs-composite-literal decision in consumeGo, the breadcrumb label --
// saw `outer` instead of `for`, so the line's brace was taken for a
// composite literal and the whole loop was joined into one Go fragment,
// with any shell line inside it parsed as Go. Requiring the keyword after
// the colon keeps this from reaching anything else that starts `name:`.
func stripLabel(t string) string {
	tok := firstToken(t)
	if tok == "" || tok == "_" || goKeywords[tok] {
		return t
	}
	rest := t[len(tok):]
	if !strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, ":=") {
		return t
	}
	after := strings.TrimLeft(rest[1:], " \t")
	switch firstToken(after) {
	case "for", "switch", "select":
		return after
	}
	return t
}

// tailChunk wraps the unconsumable remainder of the input (an unfinished
// heredoc or Go statement) as one chunk of the kind that was being read,
// so display code knows what the trailing lines are even mid-unit.
func tailChunk(kind Kind, lines []string, i, depth int) Chunk {
	return Chunk{Kind: kind, Text: strings.Join(lines[i:], "\n"),
		StartLine: i + 1, EndLine: len(lines), Depth: depth, Rule: "incomplete"}
}

func (c *Classifier) classifyLine(t string) (Kind, string) {
	// Rule 2: explicit shell escape.
	if t == "sh" || strings.HasPrefix(t, "sh ") || strings.HasPrefix(t, "sh\t") {
		return Shell, "sh-prefix"
	}
	// Rule 3: explicit Go escapes.
	switch t[0] {
	case '(', '{', '}':
		return Go, "go-punct"
	}
	tok := firstToken(t)
	// Rule 4b: `label: for ...` on one line is Go, whatever follows the
	// keyword (N-042; see stripLabel).
	if stripLabel(t) != t {
		return Go, "labeled-stmt"
	}
	// Rule 4a: `type NAME` alone is the shell's type builtin. Go's type
	// keyword always has a type after the name (`type Celsius float64`),
	// so a single bare word after it is never complete Go -- while it is
	// exactly how the builtin is used: `type ls`. The same holds when a
	// shell operator follows the word (`type ls | cat`, `type ls >f`,
	// `type ls && x`), since none of `| > & ;` can begin a Go type; that
	// form became worth recognising when builtins became pipeline stages
	// (N-047). Anything else stays Go, so a declaration is never taken
	// from a script; `command type a b` asks the shell about several
	// names.
	if tok == "type" && isTypeQuery(t[len(tok):]) {
		return Shell, "type-builtin"
	}
	// Rule 4: leading Go keyword.
	if goKeywords[tok] {
		return Go, "keyword"
	}
	// Rule 5: := outside quotes at paren depth 0.
	if hasTopLevelDefine(t) {
		return Go, "define"
	}
	// Rule 6: leading identifier known to Go. The blank identifier is
	// always "declared" (`_ = expr` discards a value).
	if tok != "" {
		rest := strings.TrimLeft(t[len(tok):], " \t")
		if (tok == "_" || c.scope.Has(tok)) && startsGoOp(rest) {
			return Go, "declared-ident"
		}
		// Package selector must be immediate: `fmt.Println` yes, `time ls` no.
		if c.pkgs[tok] && strings.HasPrefix(t[len(tok):], ".") {
			return Go, "package-selector"
		}
	}
	// Rule 6c: a dereference of a declared identifier, `*p = 5`, `*p++`,
	// `**pp = 1`, `*a, *b = *b, *a` -- rule 6 with the stars in front.
	// Without it a pointer write ran as a SHELL line: the leading `*p`
	// globbed, and either found no command or, worse, matched a file and
	// ran that. A real command starting with `*` names a glob, and a glob
	// whose text after the stars is a declared Go name followed by Go
	// punctuation is not one anybody types.
	if t[0] == '*' {
		rest := strings.TrimLeft(t, "*")
		if dtok := firstToken(rest); dtok != "" && c.scope.Has(dtok) &&
			startsGoOp(strings.TrimLeft(rest[len(dtok):], " \t")) {
			return Go, "deref"
		}
	}
	// Rule 7: default.
	return Shell, "default"
}

// isTypeQuery reports whether rest (what follows `type`) is one bare
// word: blanks, then a name made of characters a command name can hold,
// then nothing. A name followed by anything at all -- another word, a
// brace, `=` -- is left to Go.
func isTypeQuery(rest string) bool {
	w := strings.TrimSpace(rest)
	if w == "" || len(rest) == len(strings.TrimLeft(rest, " \t")) {
		return false // `type` alone, or `typex` (not the keyword)
	}
	// The one word: up to the first rune a command name cannot hold.
	end := strings.IndexFunc(w, func(r rune) bool {
		return !(r == '-' || r == '_' || r == '.' || r == '/' || r == '[' ||
			unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	if end < 0 {
		return true // `type ls`: the word is the whole line
	}
	if end == 0 {
		return false
	}
	return startsShellOperator(strings.TrimLeft(w[end:], " \t"))
}

// startsShellOperator reports whether s begins with an operator that ends
// a shell command and can never begin a Go type: a pipe or `||`, a
// redirection (`>`, `>>`, `2>`), `&`/`&&`, or `;`. `<` is left out on
// purpose: `<-chan T` is a type.
func startsShellOperator(s string) bool {
	if s == "" {
		return false
	}
	switch s[0] {
	case '|', '>', '&', ';':
		return true
	case '1', '2':
		return len(s) > 1 && s[1] == '>'
	}
	return false
}

// firstToken returns the leading identifier-shaped token, or "".
func firstToken(t string) string {
	i := 0
	for i < len(t) {
		c := t[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || (i > 0 && c >= '0' && c <= '9') {
			i++
			continue
		}
		break
	}
	return t[:i]
}

// startsGoOp reports whether rest begins with punctuation that marks the
// preceding declared identifier as Go usage. A dot only counts when it is
// selector-shaped (`x.field`), so `cd ..` and `cd ./dir` stay shell.
func startsGoOp(rest string) bool {
	// The bitwise compound assignments matter beyond classification: a
	// missed `x <<= 2` would fall to shell, where << reads as a heredoc
	// operator and leaves the REPL waiting for a delimiter forever.
	for _, op := range []string{"++", "--", "+=", "-=", "*=", "/=", "%=",
		"&^=", "<<=", ">>=", "&=", "|=", "^=", "=", ",", "(", "["} {
		if strings.HasPrefix(rest, op) {
			return true
		}
	}
	if len(rest) >= 2 && rest[0] == '.' {
		c := rest[1]
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
	}
	return false
}

// hasTopLevelDefine reports whether t contains := outside quotes and
// outside parens/brackets (so `awk '{x := 1}'` and `dd if=x` stay shell).
func hasTopLevelDefine(t string) bool {
	depth := 0
	for i := 0; i < len(t); i++ {
		switch t[i] {
		case '\'', '"', '`':
			q := t[i]
			i++
			for i < len(t) && t[i] != q {
				if t[i] == '\\' && q != '\'' {
					i++
				}
				i++
			}
			if i >= len(t) {
				return false // unbalanced quote: not Go-looking
			}
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ':':
			if depth == 0 && i+1 < len(t) && t[i+1] == '=' {
				return true
			}
		}
	}
	return false
}

// joinShell applies shell continuation rules (trailing \, |, &&, ||)
// starting at physical line i, then collects raw heredoc body lines
// (newlines preserved) for any << operators on the logical line; returns
// the chunk text and last line index. Running out of lines mid-heredoc
// reports ErrIncomplete so the REPL reads more and a script run fails.
func joinShell(lines []string, i int) (string, int, error) {
	text := lines[i]
	for {
		trimmed := strings.TrimRight(text, " \t")
		joined, ok := shellContinues(trimmed)
		if !ok || i+1 >= len(lines) {
			break
		}
		i++
		text = joined + " " + strings.TrimLeft(lines[i], " \t")
	}
	hds := scanHeredocs(text)
	if len(hds) == 0 {
		// The overwhelmingly common case. Returning text unchanged keeps
		// a plain shell line allocation-free beyond what joining already
		// cost — no Builder, no second copy of the string.
		return text, i, nil
	}
	// Heredoc bodies are copied verbatim, one physical line at a time, and
	// a body is unbounded (a here-doc'd file can be thousands of lines).
	// `text += "\n" + lines[i]` allocated a fresh string holding EVERY
	// byte accumulated so far on each line, so the total copying was
	// quadratic in body length: a 512-line body burned ~5MB to produce a
	// ~20KB chunk. A Builder appends into a doubling buffer instead, so
	// the whole body costs O(total bytes) with an amortized-constant
	// number of reallocations.
	var b strings.Builder
	b.Grow(len(text))
	b.WriteString(text)
	for _, hd := range hds {
		for {
			if i+1 >= len(lines) {
				return "", 0, fmt.Errorf("heredoc <<%s: %w", hd.delim, errors.Join(ErrHeredoc, ErrIncomplete))
			}
			i++
			b.WriteByte('\n')
			b.WriteString(lines[i])
			cmp := lines[i]
			if hd.stripTabs {
				cmp = strings.TrimLeft(cmp, "\t")
			}
			if cmp == hd.delim {
				break
			}
		}
	}
	// Note the delimiter scan runs on `text`, the continuation-joined FIRST
	// logical line, not on the accumulated chunk — body lines are raw data
	// and must never be scanned for further << operators. Hoisting the scan
	// above the Builder preserves that; it is not merely a fast path.
	return b.String(), i, nil
}

// heredocRef is one << operator found on a logical shell line.
type heredocRef struct {
	delim     string
	stripTabs bool
}

// scanHeredocs finds heredoc operators on one logical shell line, skipping
// quoted regions, {expr} Go interpolations, and word-start # comments. It
// mirrors the shellparse rules closely enough to know how many body blocks
// follow; the parser remains the authority on validity.
func scanHeredocs(s string) []heredocRef {
	refs, _ := scanHeredocLine(s)
	return refs
}

// scanHeredocLine is scanHeredocs that also reports whether the line is
// malformed in a way that makes the count meaningless: it ends inside an
// open quote, or a heredoc delimiter is unreadable. Such a line is a
// parse error whatever is counted -- an open quote swallows the lines
// below as its own text -- and the differential fuzz test needs to know
// not to compare on it.
func scanHeredocLine(s string) (out []heredocRef, malformed bool) {
	for j := 0; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'':
			end := strings.IndexByte(s[j+1:], '\'')
			if end < 0 {
				return out, true
			}
			j += end + 1
		case '"':
			j = skipDoubleQuoted(s, j)
			if j >= len(s) {
				return out, true
			}
		case '{':
			j = skipGoBrace(s, j)
		case '$':
			// A $(...) capture is parsed on its own, from its own text, so
			// a << inside it can never own body lines below this one: the
			// parser rejects `$(cat <<EOF)` outright. Counting it here
			// would make the classifier swallow the following lines as a
			// body the parser never reads -- `$(#<<)` (a comment inside
			// the capture, to the parser) took the next line hostage.
			if j+1 < len(s) && s[j+1] == '(' {
				j = skipShellParen(s, j+1)
			}
		case '>':
			// `>&N`, a descriptor dup, is a whole token to the parser: it
			// reads the digits and stops, so a `#` straight after them is
			// at a token boundary and starts a comment (`>&2#<<x` has no
			// heredoc). Anywhere else after `>` a `#` is part of the
			// target word, which the default case already leaves alone.
			if j+2 < len(s) && s[j+1] == '&' && s[j+2] >= '0' && s[j+2] <= '9' {
				j += 2
				for j+1 < len(s) && s[j+1] >= '0' && s[j+1] <= '9' {
					j++
				}
				if j+1 < len(s) && s[j+1] == '#' {
					return out, false
				}
			}
		case '#':
			// A comment at WORD start: the rest of the line is ignored.
			// Word start is the parser's notion -- after blanks, and also
			// straight after a control operator, since ;, & and | end the
			// command and the next one starts at the #. Checking only for
			// a blank (as this did) made `cmd&#<<EOF` read as a heredoc
			// the parser never opens, and the next lines were swallowed as
			// its body (found by FuzzHeredocAgreement).
			if j == 0 || strings.IndexByte(" \t;&|", s[j-1]) >= 0 {
				return out, false
			}
		case '<':
			if j+1 >= len(s) || s[j+1] != '<' {
				continue
			}
			if j+2 < len(s) && s[j+2] == '<' {
				j += 2 // <<<: not a heredoc
				continue
			}
			j += 2
			strip := false
			if j < len(s) && s[j] == '-' {
				strip = true
				j++
			}
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
			delim, end := scanHeredocDelim(s, j)
			if delim == "" {
				return out, true // malformed; the parser reports it
			}
			out = append(out, heredocRef{delim: delim, stripTabs: strip})
			j = end - 1
		}
	}
	return out, false
}

// scanHeredocDelim reads a heredoc delimiter (quotes stripped) starting at
// j, returning it and the index just past it.
func scanHeredocDelim(s string, j int) (string, int) {
	var b strings.Builder
	for j < len(s) {
		switch c := s[j]; c {
		case '\'', '"':
			end := strings.IndexByte(s[j+1:], c)
			if end < 0 {
				return "", j
			}
			b.WriteString(s[j+1 : j+1+end])
			j += end + 2
		case '\\':
			if j+1 >= len(s) {
				return "", j
			}
			b.WriteByte(s[j+1])
			j += 2
		case ' ', '\t', '|', '&', ';', '<', '>':
			return b.String(), j
		default:
			b.WriteByte(c)
			j++
		}
	}
	return b.String(), j
}

// skipDoubleQuoted advances from the opening '"' to its closing one,
// returning that index (len(s) if it never closes).
//
// A {expr} interpolation and a $(...) capture are skipped whole, because grsh interpolates
// inside double quotes and the Go expression may hold quotes of its own:
// in `"{"<<"}"` the string is `"` {"<<"} `"`, with no heredoc in it. Ending
// the string at the first inner quote, as this used to, found one
// (FuzzHeredocAgreement).
func skipDoubleQuoted(s string, j int) int {
	for j++; j < len(s) && s[j] != '"'; j++ {
		switch s[j] {
		case '\\':
			j++
		case '{':
			j = skipGoBrace(s, j)
		case '$':
			// "$(cmd)" is a capture inside the string, with its own
			// quoting: `"$("<<'")'"` holds no heredoc and no quote end.
			if j+1 < len(s) && s[j+1] == '(' {
				j = skipShellParen(s, j+1)
			}
		}
	}
	return j
}

// skipShellParen advances past a balanced (...) region starting at the
// '(' -- quotes and backslashes respected, as the shell scans them --
// returning the index of the closing paren, or len(s) if it never closes
// (the parser reports that).
func skipShellParen(s string, j int) int {
	depth := 0
	for ; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '\'':
			end := strings.IndexByte(s[j+1:], '\'')
			if end < 0 {
				return len(s)
			}
			j += end + 1
		case '"':
			j = skipDoubleQuoted(s, j)
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return len(s)
}

// skipGoBrace advances past a balanced {expr} region (Go string literals
// respected), returning the index of the closing brace — or len(s) if it
// never closes (the parser reports that).
func skipGoBrace(s string, j int) int {
	depth := 0
	for ; j < len(s); j++ {
		switch s[j] {
		case '"', '\'':
			q := s[j]
			j++
			for j < len(s) && s[j] != q {
				if s[j] == '\\' {
					j++
				}
				j++
			}
			if j >= len(s) {
				return j
			}
		case '`':
			end := strings.IndexByte(s[j+1:], '`')
			if end < 0 {
				return len(s)
			}
			j += end + 1
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return j
			}
		}
	}
	return j
}

func shellContinues(s string) (string, bool) {
	if s == "" {
		return "", false
	}
	if j, ok := strings.CutSuffix(s, "\\"); ok {
		return strings.TrimRight(j, " \t"), true
	}
	for _, op := range []string{"&&", "||", "|"} {
		if strings.HasSuffix(s, op) {
			return s, true
		}
	}
	return "", false
}
