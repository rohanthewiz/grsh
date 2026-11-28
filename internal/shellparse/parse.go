package shellparse

import (
	"fmt"
	"strings"

	"github.com/rohanthewiz/serr"
)

// Parse parses one logical line of shell into a CmdList.
func Parse(src string) (*CmdList, error) {
	p := &parser{s: src}
	list, err := p.parseCmdList()
	if err != nil {
		// `function f() {` is bash's other function syntax. The parser's
		// own complaint (an unmatched brace) is true and says nothing
		// about why; the grsh spelling is the useful part (N-002).
		if f := strings.Fields(src); len(f) > 0 && f[0] == "function" {
			return nil, serr.New(serr.WrapAsSErr(err).GetError().Error()+
				" — functions are Go: func name(args) { ... }", "input", src)
		}
		return nil, err
	}
	p.skipSpaces()
	if !p.eof() {
		return nil, p.errf("unexpected %q", p.rest(8))
	}
	return list, nil
}

type parser struct {
	s string
	i int
	// pending heredocs on the current line, in operator order; their
	// bodies are consumed from the lines after the next newline.
	pending []pendingHeredoc
}

// pendingHeredoc locates a heredoc redirection by owner and index (the
// Redirs slice may still grow, so no pointer into it is held).
type pendingHeredoc struct {
	cmd *Command
	idx int
}

func (p *parser) eof() bool  { return p.i >= len(p.s) }
func (p *parser) peek() byte { return p.s[p.i] }

func (p *parser) at(tok string) bool { return strings.HasPrefix(p.s[p.i:], tok) }

func (p *parser) rest(n int) string {
	r := p.s[p.i:]
	if len(r) > n {
		r = r[:n] + "..."
	}
	return r
}

// skipSpaces skips spaces and tabs. Newlines are NOT whitespace: they
// separate commands and mark where pending heredoc bodies begin.
func (p *parser) skipSpaces() {
	for !p.eof() && (p.peek() == ' ' || p.peek() == '\t') {
		p.i++
	}
}

func (p *parser) errf(format string, args ...any) error {
	return serr.New(fmt.Sprintf(format, args...), "col", fmt.Sprint(p.i+1), "input", p.s)
}

func (p *parser) parseCmdList() (*CmdList, error) {
	list := &CmdList{}
	for {
		p.skipSpaces()
		if p.eof() {
			break
		}
		if p.peek() == '\n' {
			if err := p.endLine(); err != nil {
				return nil, err
			}
			continue
		}
		ao, err := p.parseAndOr()
		if err != nil {
			return nil, err
		}
		if ao != nil {
			list.Items = append(list.Items, ao)
		}
		p.skipSpaces()
		if !p.eof() && p.peek() == ';' {
			p.i++
			continue
		}
		// Newline separates commands like ;, after collecting any
		// heredoc bodies that start on the following lines.
		if !p.eof() && p.peek() == '\n' {
			if err := p.endLine(); err != nil {
				return nil, err
			}
			continue
		}
		// Lone & backgrounds the preceding and-or chain and, like ;,
		// separates it from what follows (`sleep 9 & echo hi`).
		if !p.eof() && p.peek() == '&' && !p.at("&&") {
			if ao == nil {
				return nil, p.errf("missing command before &")
			}
			ao.Background = true
			p.i++
			continue
		}
		break
	}
	if len(p.pending) > 0 {
		ph := p.pending[0]
		return nil, p.errf("unterminated heredoc <<%s (missing body)",
			ph.cmd.Redirs[ph.idx].Here.Delim)
	}
	return list, nil
}

// endLine consumes a newline and reads the bodies of any heredocs opened
// on the line that just ended, in operator order.
func (p *parser) endLine() error {
	p.i++ // consume '\n'
	for _, ph := range p.pending {
		if err := p.readHeredocBody(ph.cmd.Redirs[ph.idx].Here); err != nil {
			return err
		}
	}
	p.pending = nil
	return nil
}

// readHeredocBody consumes physical lines until the delimiter line and
// fills in the heredoc's Body and Segs.
func (p *parser) readHeredocBody(h *Heredoc) error {
	var body strings.Builder
	for {
		if p.eof() {
			return p.errf("unterminated heredoc <<%s (missing closing delimiter)", h.Delim)
		}
		start := p.i
		nl := strings.IndexByte(p.s[p.i:], '\n')
		var line string
		if nl < 0 {
			line = p.s[start:]
			p.i = len(p.s)
		} else {
			line = p.s[start : start+nl]
			p.i = start + nl + 1
		}
		if h.StripTabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.Delim {
			break
		}
		if nl < 0 {
			return p.errf("unterminated heredoc <<%s (missing closing delimiter)", h.Delim)
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	h.Body = body.String()
	if h.Quoted {
		h.Segs = []Segment{Lit{Text: h.Body, Quoted: true}}
		return nil
	}
	segs, err := parseHeredocSegs(h.Body)
	if err != nil {
		return serr.Wrap(err, "in", "heredoc <<"+h.Delim)
	}
	h.Segs = segs
	return nil
}

// parseHeredocSegs parses an expandable heredoc body: $VAR, ${VAR} and
// $(...) are live; \$ and \\ escape; everything else (quotes, braces) is
// literal, as in bash.
func parseHeredocSegs(body string) ([]Segment, error) {
	p := &parser{s: body}
	var segs []Segment
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			segs = append(segs, Lit{Text: lit.String(), Quoted: true})
			lit.Reset()
		}
	}
	for !p.eof() {
		switch c := p.peek(); c {
		case '\\':
			if p.i+1 < len(p.s) && (p.s[p.i+1] == '$' || p.s[p.i+1] == '\\') {
				lit.WriteByte(p.s[p.i+1])
				p.i += 2
				continue
			}
			lit.WriteByte('\\')
			p.i++
		case '$':
			flush()
			seg, err := p.parseDollar(true)
			if err != nil {
				return nil, err
			}
			segs = append(segs, seg)
		default:
			lit.WriteByte(c)
			p.i++
		}
	}
	flush()
	return segs, nil
}

func (p *parser) parseAndOr() (*AndOr, error) {
	first, err := p.parsePipeline()
	if err != nil {
		return nil, err
	}
	if first == nil {
		p.skipSpaces()
		if p.at("&&") || p.at("||") {
			return nil, p.errf("missing command before %q", p.rest(2))
		}
		return nil, nil
	}
	ao := &AndOr{Pipes: []*Pipeline{first}}
	for {
		p.skipSpaces()
		var op LogicOp
		switch {
		case p.at("&&"):
			op = AndOp
		case p.at("||"):
			op = OrOp
		default:
			return ao, nil
		}
		p.i += 2
		next, err := p.parsePipeline()
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, p.errf("missing command after && or ||")
		}
		ao.Ops = append(ao.Ops, op)
		ao.Pipes = append(ao.Pipes, next)
	}
}

func (p *parser) parsePipeline() (*Pipeline, error) {
	first, err := p.parseCommand()
	if err != nil {
		return nil, err
	}
	if first == nil {
		p.skipSpaces()
		if !p.eof() && p.peek() == '|' && !p.at("||") {
			return nil, p.errf("missing command before |")
		}
		return nil, nil
	}
	pl := &Pipeline{Cmds: []*Command{first}}
	for {
		p.skipSpaces()
		if p.eof() || p.peek() != '|' || p.at("||") {
			return pl, nil
		}
		p.i++
		next, err := p.parseCommand()
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, p.errf("missing command after |")
		}
		pl.Cmds = append(pl.Cmds, next)
	}
}

// parseCommand parses words and redirections until a control operator.
// Returns nil (no error) if there is nothing here.
func (p *parser) parseCommand() (*Command, error) {
	cmd := &Command{}
	for {
		p.skipSpaces()
		if p.eof() {
			break
		}
		c := p.peek()
		if c == ';' || c == '\n' {
			break
		}
		if c == '|' {
			break // both | and ||
		}
		if c == '&' {
			if p.at("&>>") || p.at("&>") {
				r, err := p.parseRedir()
				if err != nil {
					return nil, err
				}
				cmd.Redirs = append(cmd.Redirs, *r)
				continue
			}
			if p.at("&&") {
				break
			}
			break // lone &: background marker, handled at list level
		}
		if c == '#' {
			// Comment at word start: rest of the physical line is ignored
			// (not beyond the newline — heredoc bodies may follow).
			for !p.eof() && p.peek() != '\n' {
				p.i++
			}
			break
		}
		if c == '<' || c == '>' || p.atFDRedir() {
			r, err := p.parseRedir()
			if err != nil {
				return nil, err
			}
			cmd.Redirs = append(cmd.Redirs, *r)
			if r.Op == RedirHeredoc {
				p.pending = append(p.pending, pendingHeredoc{cmd: cmd, idx: len(cmd.Redirs) - 1})
			}
			continue
		}
		w, err := p.parseWord()
		if err != nil {
			return nil, err
		}
		ws, err := p.expandBraces(w)
		if err != nil {
			return nil, err
		}
		cmd.Words = append(cmd.Words, ws...)
	}
	if len(cmd.Words) == 0 && len(cmd.Redirs) == 0 {
		return nil, nil
	}
	return cmd, nil
}

// atFDRedir reports whether the parser is at a digit-prefixed redirection
// like 2> or 2>>. We are always at a word boundary when called.
func (p *parser) atFDRedir() bool {
	j := p.i
	for j < len(p.s) && p.s[j] >= '0' && p.s[j] <= '9' {
		j++
	}
	return j > p.i && j < len(p.s) && (p.s[j] == '>' || p.s[j] == '<')
}

func (p *parser) parseRedir() (*Redir, error) {
	r := &Redir{FD: -1}

	// Optional fd prefix.
	start := p.i
	for !p.eof() && p.peek() >= '0' && p.peek() <= '9' {
		p.i++
	}
	if p.i > start {
		fd := 0
		for _, c := range p.s[start:p.i] {
			fd = fd*10 + int(c-'0')
		}
		r.FD = fd
	}

	switch {
	case p.at("&>>"):
		p.i += 3
		r.Op = RedirOutErrApp
	case p.at("&>"):
		p.i += 2
		r.Op = RedirOutErr
	case p.at(">>"):
		p.i += 2
		r.Op = RedirAppend
		if r.FD < 0 {
			r.FD = 1
		}
	case p.at(">"):
		p.i++
		r.Op = RedirOut
		if r.FD < 0 {
			r.FD = 1
		}
		// N>&M dup, e.g. 2>&1
		if !p.eof() && p.peek() == '&' {
			p.i++
			dstart := p.i
			for !p.eof() && p.peek() >= '0' && p.peek() <= '9' {
				p.i++
			}
			if p.i == dstart {
				return nil, p.errf("expected file descriptor after >&")
			}
			d := 0
			for _, c := range p.s[dstart:p.i] {
				d = d*10 + int(c-'0')
			}
			r.Op = RedirDup
			r.DupTo = d
			return r, nil
		}
	case p.at("<<-"):
		p.i += 3
		return p.finishHeredoc(r, true)
	case p.at("<<"):
		p.i += 2
		return p.finishHeredoc(r, false)
	case p.at("<"):
		p.i++
		r.Op = RedirIn
		if r.FD < 0 {
			r.FD = 0
		}
	default:
		return nil, p.errf("expected redirection operator")
	}

	p.skipSpaces()
	w, err := p.parseWord()
	if err != nil {
		return nil, err
	}
	ws, err := p.expandBraces(w)
	if err != nil {
		return nil, err
	}
	if len(ws) != 1 {
		// bash's answer too: a redirection names one file.
		return nil, p.errf("ambiguous redirect: the target expands to %d words", len(ws))
	}
	w = ws[0]
	if len(w.Segs) == 0 {
		return nil, p.errf("missing redirection target")
	}
	r.Target = w
	return r, nil
}

// finishHeredoc parses the delimiter word after << or <<-. Any quoting
// (whole or partial) makes the body literal, as in bash. The body itself
// is read later, after the current line's newline (see endLine).
func (p *parser) finishHeredoc(r *Redir, stripTabs bool) (*Redir, error) {
	r.Op = RedirHeredoc
	if r.FD < 0 {
		r.FD = 0
	}
	p.skipSpaces()
	var delim strings.Builder
	quoted := false
	for !p.eof() && !isWordDelim(p.peek()) {
		switch c := p.peek(); c {
		case '\'', '"':
			quoted = true
			p.i++
			end := strings.IndexByte(p.s[p.i:], c)
			if end < 0 {
				return nil, p.errf("unterminated quote in heredoc delimiter")
			}
			delim.WriteString(p.s[p.i : p.i+end])
			p.i += end + 1
		case '\\':
			quoted = true
			p.i++
			if p.eof() {
				return nil, p.errf("trailing backslash in heredoc delimiter")
			}
			delim.WriteByte(p.peek())
			p.i++
		default:
			delim.WriteByte(c)
			p.i++
		}
	}
	if delim.Len() == 0 {
		return nil, p.errf("missing heredoc delimiter after <<")
	}
	r.Here = &Heredoc{Delim: delim.String(), Quoted: quoted, StripTabs: stripTabs}
	return r, nil
}

// isWordDelim reports whether an unquoted byte ends a word.
func isWordDelim(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '|', '&', ';', '<', '>':
		return true
	}
	return false
}

func (p *parser) parseWord() (*Word, error) {
	w := &Word{}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			w.Segs = append(w.Segs, Lit{Text: lit.String()})
			lit.Reset()
		}
	}
	for !p.eof() {
		c := p.peek()
		if isWordDelim(c) {
			break
		}
		switch c {
		case '\'':
			flush()
			p.i++
			end := strings.IndexByte(p.s[p.i:], '\'')
			if end < 0 {
				return nil, p.errf("unterminated single quote")
			}
			w.Segs = append(w.Segs, Lit{Text: p.s[p.i : p.i+end], Quoted: true})
			p.i += end + 1
		case '"':
			flush()
			p.i++
			segs, err := p.parseDoubleQuoted()
			if err != nil {
				return nil, err
			}
			w.Segs = append(w.Segs, segs...)
		case '\\':
			flush()
			p.i++
			if p.eof() {
				return nil, p.errf("trailing backslash")
			}
			w.Segs = append(w.Segs, Lit{Text: string(p.peek()), Quoted: true})
			p.i++
		case '$':
			flush()
			seg, err := p.parseDollar(false)
			if err != nil {
				return nil, err
			}
			w.Segs = append(w.Segs, seg)
		case '{':
			flush()
			seg, err := p.parseBraceExpr(false)
			if err != nil {
				return nil, err
			}
			// A top-level comma (or a range) means a brace list, not Go;
			// see brace.go for the rule.
			if ge, ok := seg.(GoExpr); ok {
				if texts, isList := braceList(ge.Src); isList {
					if seg, err = p.parseBraceAlts(ge.Src, texts); err != nil {
						return nil, err
					}
				}
			}
			w.Segs = append(w.Segs, seg)
		case '`':
			return nil, p.backtickErr()
		default:
			lit.WriteByte(c)
			p.i++
		}
	}
	flush()
	return w, nil
}

// Bash habits that grsh spells differently. Each used to fail in a way
// that did not say why -- a backtick printed itself, `$((1+2))` became a
// command named `(1+2)`, `$'a\nb'` printed `$a\nb` -- and each error now
// names the grsh spelling (N-002). They are errors rather than
// best-effort emulations on purpose: grsh's model is that computation is
// Go, and a half-supported second syntax for it is the thing the language
// is designed not to have.

// backtickErr refuses `cmd`. bash runs it; grsh used to print the
// backticks literally, which is the silent wrong answer. A backslash
// makes a literal one (\`), in and out of double quotes.
func (p *parser) backtickErr() error {
	return p.errf("backtick command substitution is not supported; use $(...) (or \\` for a literal backtick)")
}

// parseDoubleQuoted parses the interior of "..." (opening quote consumed).
// $VAR, ${VAR}, $(...), and {expr} still expand; glob and tilde do not.
func (p *parser) parseDoubleQuoted() ([]Segment, error) {
	var segs []Segment
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			segs = append(segs, Lit{Text: lit.String(), Quoted: true})
			lit.Reset()
		}
	}
	for {
		if p.eof() {
			return nil, p.errf("unterminated double quote")
		}
		c := p.peek()
		switch c {
		case '"':
			p.i++
			flush()
			if len(segs) == 0 {
				// "" is an explicit empty word segment.
				segs = append(segs, Lit{Text: "", Quoted: true})
			}
			return segs, nil
		case '\\':
			p.i++
			if p.eof() {
				return nil, p.errf("unterminated double quote")
			}
			n := p.peek()
			switch n {
			case '"', '\\', '$', '`', '{', '}':
				lit.WriteByte(n)
			default:
				lit.WriteByte('\\')
				lit.WriteByte(n)
			}
			p.i++
		case '$':
			flush()
			seg, err := p.parseDollar(true)
			if err != nil {
				return nil, err
			}
			segs = append(segs, seg)
		case '{':
			flush()
			seg, err := p.parseBraceExpr(true)
			if err != nil {
				return nil, err
			}
			segs = append(segs, seg)
		case '`':
			return nil, p.backtickErr()
		default:
			lit.WriteByte(c)
			p.i++
		}
	}
}

// parseDollar parses $NAME, ${NAME}, $(...), $1..$9, $@, $#.
// The '$' has not been consumed yet.
func (p *parser) parseDollar(quoted bool) (Segment, error) {
	p.i++ // consume $
	if p.eof() {
		return Lit{Text: "$", Quoted: quoted}, nil
	}
	c := p.peek()
	switch {
	case c == '(' && p.i+1 < len(p.s) && p.s[p.i+1] == '(':
		// $((expr)): arithmetic expansion. It used to parse as a command
		// substitution of `(1+2)` and fail with "(1+2): command not
		// found". Arithmetic is Go's: the {expr} interpolation computes
		// it with Go's operators and types.
		inner, err := p.scanBalanced('(', ')')
		if err != nil {
			return nil, err
		}
		expr := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(inner, "("), ")"))
		return nil, p.errf("arithmetic expansion $((%s)) is not supported; use a Go expression: {%s}", expr, expr)
	case c == '\'':
		// $'...': ANSI-C quoting. It used to print as `$` followed by the
		// single-quoted text, escapes and all. A Go string literal in
		// {...} has the same escapes.
		return nil, p.errf(`ANSI-C quoting $'...' is not supported; use a Go string: {"a\nb"}`)
	case c == '(':
		inner, err := p.scanBalanced('(', ')')
		if err != nil {
			return nil, err
		}
		sub, err := Parse(inner)
		if err != nil {
			return nil, serr.Wrap(err, "in", "command substitution $("+inner+")")
		}
		return CmdSub{List: sub, Src: inner, Quoted: quoted}, nil
	case c == '{':
		inner, err := p.scanBalanced('{', '}')
		if err != nil {
			return nil, err
		}
		if inner == "" {
			return nil, p.errf("empty ${}")
		}
		// Only plain names (or the special params) are supported inside
		// ${...}. Anything else used to fall through to os.Getenv with the
		// operators embedded in the "name" — a silent empty string. Reject
		// loudly instead so ${VAR:-default} and friends fail at parse time.
		if !validParamName(inner) {
			return nil, p.errf("parameter expansion ${%s} is not supported (only ${NAME}); "+
				`for defaults use iff(env("%s") == "", "fallback", env("%s"))`,
				inner, paramBase(inner), paramBase(inner))
		}
		return EnvVar{Name: inner, Quoted: quoted}, nil
	case c == '@' || c == '#':
		p.i++
		return EnvVar{Name: string(c), Quoted: quoted}, nil
	case c == '?' || c == '$' || c == '!':
		// The three status-shaped special parameters: $? (last status),
		// $$ (this shell's pid), $! (the last background job's pid).
		//
		// grsh's own spelling of $? is status(), and that stays the form
		// to use from Go. But these three used to fall to the default
		// case below and print LITERALLY -- `echo $?` answered "$?" and
		// `kill -0 $$` passed the string "$$" to kill. A bash habit that
		// errors teaches the grsh spelling; one that silently prints
		// something else just produces a wrong script. They are cheap to
		// honor and cannot collide with anything: none of the three
		// characters can start an identifier.
		//
		// Values are resolved at expansion time by shellexec.lookupVar,
		// like every other EnvVar -- the parser only names them.
		p.i++
		return EnvVar{Name: string(c), Quoted: quoted}, nil
	case c >= '0' && c <= '9':
		p.i++
		return EnvVar{Name: string(c), Quoted: quoted}, nil
	case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
		start := p.i
		for !p.eof() {
			c := p.peek()
			if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
				p.i++
				continue
			}
			break
		}
		return EnvVar{Name: p.s[start:p.i], Quoted: quoted}, nil
	default:
		return Lit{Text: "$", Quoted: quoted}, nil
	}
}

// validParamName accepts what ${...} actually supports: a plain
// identifier, a digit sequence ($1-style positionals), or the special
// params @ and #. Operator forms (${VAR:-x}, ${VAR%.txt}, ${#VAR}, ...)
// are parameter expansions grsh does not implement.
func validParamName(s string) bool {
	if s == "@" || s == "#" || s == "?" || s == "$" || s == "!" {
		return true // the braced spellings of the special parameters
	}
	digits := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			digits = false
		}
		ok := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !ok {
			return false
		}
	}
	if digits {
		return true
	}
	c := s[0]
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// paramBase extracts the leading identifier from a rejected ${...} body
// (e.g. "VAR:-default" → "VAR") so the error hint can name it.
func paramBase(s string) string {
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || (i > 0 && c >= '0' && c <= '9') {
			i++
			continue
		}
		break
	}
	if i == 0 {
		return "VAR"
	}
	return s[:i]
}

// parseBraceExpr parses {expr} Go interpolation. The '{' has not been
// consumed. `{}` yields a literal (so `find -exec ... {} \;` works).
func (p *parser) parseBraceExpr(quoted bool) (Segment, error) {
	inner, err := p.scanBalancedGo()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(inner) == "" {
		return Lit{Text: "{" + inner + "}", Quoted: quoted}, nil
	}
	return GoExpr{Src: inner, Quoted: quoted}, nil
}

// scanBalanced consumes open..close (nesting-aware, shell-quote-aware)
// and returns the interior. Used for $(...) and ${...}.
func (p *parser) scanBalanced(open, close byte) (string, error) {
	if p.peek() != open {
		return "", p.errf("expected %q", string(open))
	}
	p.i++
	start := p.i
	depth := 1
	for !p.eof() {
		c := p.peek()
		switch c {
		case '\\':
			p.i++ // skip escaped char
		case '\'':
			p.i++
			end := strings.IndexByte(p.s[p.i:], '\'')
			if end < 0 {
				return "", p.errf("unterminated single quote")
			}
			p.i += end
		case '"':
			p.i++
			for !p.eof() && p.peek() != '"' {
				if p.peek() == '\\' {
					p.i++
				}
				p.i++
			}
			if p.eof() {
				return "", p.errf("unterminated double quote")
			}
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				inner := p.s[start:p.i]
				p.i++
				return inner, nil
			}
		}
		p.i++
	}
	return "", p.errf("missing closing %q", string(close))
}

// scanBalancedGo consumes {...} where the interior is a Go expression:
// braces nest, and Go string/rune literals ("", ”, “) are skipped.
func (p *parser) scanBalancedGo() (string, error) {
	if p.peek() != '{' {
		return "", p.errf("expected '{'")
	}
	p.i++
	start := p.i
	depth := 1
	for !p.eof() {
		c := p.peek()
		switch c {
		case '"', '\'':
			q := c
			p.i++
			for !p.eof() && p.peek() != q {
				if p.peek() == '\\' {
					p.i++
				}
				p.i++
			}
			if p.eof() {
				return "", p.errf("unterminated Go string in {expr}")
			}
		case '`':
			p.i++
			end := strings.IndexByte(p.s[p.i:], '`')
			if end < 0 {
				return "", p.errf("unterminated raw string in {expr}")
			}
			p.i += end
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				inner := p.s[start:p.i]
				p.i++
				return inner, nil
			}
		}
		p.i++
	}
	return "", p.errf("unmatched '{' (use \\{ for a literal brace)")
}
