package zshimport

import (
	"regexp"
	"strings"

	"github.com/rohanthewiz/grsh/internal/classify"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/grsh/internal/stdlibreg"
	"github.com/rohanthewiz/grsh/internal/transform"
	"github.com/rohanthewiz/serr"
)

// refusal says why grsh would not run line as the command it is in zsh, or
// "" if it would.
//
// It asks grsh, by putting the line through the front end a script goes
// through, and so cannot drift from what the parser accepts. Two kinds of
// answer are possible. Some lines do not parse (`${X:-y}`, backticks), and
// one of those would keep the rest of the file from running. Others parse and
// mean something else: `[[` is a command that does not exist, and "{x}" is a
// Go expression. The tree the front end returns is searched for those.
func refusal(line string) string {
	chunks, err := classify.New(stdlibreg.Names()).File(line)
	if err != nil {
		return errText(err)
	}
	for _, ch := range chunks {
		if ch.Kind == classify.Go {
			return "grsh would read this as Go, not as a command"
		}
	}
	res, err := transform.File("zshrc", chunks, 0)
	if err != nil {
		return errText(err)
	}
	for _, list := range res.Tab {
		if why := listRefusal(list); why != "" {
			return why
		}
	}
	return ""
}

// errText is an error's message without the location, which would be a line
// of the one-line script made up here.
func errText(err error) string {
	return serr.WrapAsSErr(err).GetError().Error()
}

func listRefusal(list *shellparse.CmdList) string {
	for _, item := range list.Items {
		for _, pipe := range item.Pipes {
			for _, cmd := range pipe.Cmds {
				if why := commandRefusal(cmd); why != "" {
					return why
				}
			}
		}
	}
	return ""
}

var assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\+?=`)

func commandRefusal(cmd *shellparse.Command) string {
	words := cmd.Words
	for len(words) > 0 && assignment.MatchString(literal(words[0])) {
		words = words[1:] // X=y in front of a command
	}
	if len(words) == 0 {
		return "a shell variable; use export NAME=value, or name := value for a Go one"
	}
	name, arg := literal(words[0]), ""
	if len(words) > 1 {
		arg = literal(words[1])
	}
	hint, isBash := shellexec.BashHint(name)
	switch {
	case strings.HasPrefix(name, "("):
		return "grsh has no ( ... ) or (( ... ))"
	case name == "source" || name == ".":
		return "this sources a zsh script"
	case isZshOnly(name):
		return name + " has no grsh equivalent"
	case isBash:
		return name + ": " + hint
	case name == "command" && strings.HasPrefix(arg, "-"):
		return "command takes no options in grsh; type NAME says what a name would run"
	case name == "export" && strings.HasPrefix(arg, "-"):
		return "export takes no options in grsh"
	}
	for _, w := range words {
		if name == "export" && strings.Contains(literal(w), "=(") {
			return "grsh has no arrays in the environment"
		}
		if why := segsRefusal(w.Segs); why != "" {
			return why
		}
	}
	for _, r := range cmd.Redirs {
		if r.Target != nil {
			if why := segsRefusal(r.Target.Segs); why != "" {
				return why
			}
		}
		if r.Here != nil {
			if why := segsRefusal(r.Here.Segs); why != "" {
				return why
			}
		}
	}
	return ""
}

func segsRefusal(segs []shellparse.Segment) string {
	for _, seg := range segs {
		switch seg := seg.(type) {
		case shellparse.GoExpr:
			return "{" + seg.Src + "} is a Go expression in grsh; put it in single quotes, or write \\{"
		case shellparse.CmdSub:
			if why := listRefusal(seg.List); why != "" {
				return why
			}
		}
	}
	return ""
}

// literal is the part of a word that is plain text.
func literal(w *shellparse.Word) string {
	var b strings.Builder
	for _, seg := range w.Segs {
		if lit, ok := seg.(shellparse.Lit); ok {
			b.WriteString(lit.Text)
		}
	}
	return b.String()
}

// logicalEnd returns the index of the last line of the logical line that
// starts at i. If something is still open when the file ends, the scan has
// misread it, and i is returned: better one odd line than a file commented
// out from here on.
func logicalEnd(lines []string, i int) int {
	var st openState
	for j := i; j < len(lines); j++ {
		if !st.feed(lines[j]) {
			return j
		}
	}
	return i
}

// openState is what a line of shell leaves open for the next.
type openState struct {
	quote byte // the open quote (one of ' " `), or 0
	depth int  // open parentheses and braces, outside quotes
}

// feed reads one line and reports whether the next belongs to it: something
// is open, or the line ends in a backslash or in an operator that wants
// another command.
func (st *openState) feed(line string) bool {
	end := len(line) // where a comment starts
scan:
	for k := 0; k < len(line); k++ {
		c := line[k]
		switch {
		case c == '\\' && st.quote != '\'':
			if k == len(line)-1 {
				return true
			}
			k++
		case st.quote != 0:
			if c == st.quote {
				st.quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			st.quote = c
		case c == '#' && (k == 0 || line[k-1] == ' ' || line[k-1] == '\t'):
			end = k // an apostrophe in a comment opens nothing
			break scan
		case c == '(' || c == '{':
			st.depth++
		case (c == ')' || c == '}') && st.depth > 0:
			st.depth--
		}
	}
	if st.quote != 0 || st.depth > 0 {
		return true
	}
	code := strings.TrimRight(line[:end], " \t")
	return strings.HasSuffix(code, "&&") || strings.HasSuffix(code, "|")
}
