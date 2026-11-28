package classify

import (
	"strings"
	"testing"

	"github.com/rohanthewiz/grsh/internal/shellparse"
)

// FuzzClassifyFile: the classifier must not panic on any source, and when
// it succeeds its chunks must TILE the source -- in order, no gaps, no
// overlaps, ending at the last line. A gap is a line that silently never
// runs; an overlap is a line that runs twice; and the transform's line
// preservation (every error position) assumes the tiling (N-029).
func FuzzClassifyFile(f *testing.F) {
	for _, s := range []string{
		"echo hi\nx := 1\nfmt.Println(x)\n",
		"for i := 0; i < 3; i++ {\n\techo {i}\n}\n",
		"func f() {\n\tls\n}\nf()\n",
		"cat <<EOF\nx := 1\nEOF\necho after\n",
		"ls \\\n  -l\n",
		"outer:\nfor {\n\tbreak outer\n}\n",
		"type P struct {\n\tX int\n}\n",
		"x := `raw\nstill raw`\n",
		"# comment\n\n  \n",
		"if x {\n} else {\n}\n",
		"}", "{", "`", "<<", "\\",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		c := New([]string{"fmt", "strings", "os", "time"})
		c.Predeclare("len", "append", "make", "iff", "panic")
		chunks, err := c.File(src)
		if err != nil {
			return
		}
		lines := strings.Count(src, "\n") + 1
		next := 1
		for i, ch := range chunks {
			if ch.StartLine != next {
				t.Fatalf("chunk %d starts at line %d, want %d (gap or overlap) in %q:\n%+v", i, ch.StartLine, next, src, chunks)
			}
			if ch.EndLine < ch.StartLine {
				t.Fatalf("chunk %d ends (%d) before it starts (%d) in %q", i, ch.EndLine, ch.StartLine, src)
			}
			next = ch.EndLine + 1
		}
		if len(chunks) > 0 && next-1 > lines {
			t.Fatalf("chunks run to line %d of a %d-line source %q", next-1, lines, src)
		}
	})
}

// FuzzHeredocAgreement is the differential check between the two heredoc
// scanners -- the documented sync hazard. The classifier's scanHeredocs
// only counts the << operators on a logical line, to know how many body
// blocks follow it; shellparse is the authority. If they disagree, the
// classifier hands the parser a chunk with the wrong number of bodies:
// body lines run as commands, or a command is swallowed as a body.
//
// The check: give the parser the line plus a body for each delimiter the
// SCANNER found, and require the parser's heredocs to be the scanner's,
// in order. A parser complaint that a heredoc is missing its body means
// it saw one the scanner missed.
func FuzzHeredocAgreement(f *testing.F) {
	for _, s := range []string{
		"cat <<EOF", "cat <<-EOF | wc -l", "cat <<'E' <<\"F\"", "cat <<E\\OF",
		"echo '<<no' \"<<no\" {\"<<no\"} <<yes", "echo x # <<no", "cat <<<word",
		"cat <<A && cat <<B", "echo a#<<b", "cat < <<E",
		"echo hi&#<<no", "ls|#<<no", "a;#<<no", // # after an operator is a comment
		"x $(#<<) y", "cmd >&2#<<no", "cmd 2>&1 <<yes", "echo $(echo '<<no' \")\") <<yes",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		if strings.ContainsAny(line, "\n\r") {
			return // one logical line, as joinShell hands scanHeredocs
		}
		if _, cont := shellContinues(line); cont {
			// A trailing backslash continues the line, so joinShell never
			// hands one to scanHeredocs -- but the parser, given this line
			// and a newline, reads backslash-newline as part of the word.
			return
		}
		refs, malformed := scanHeredocLine(line)
		if malformed {
			// An open quote (or an unreadable delimiter) swallows the
			// bodies below as its own text, so the line fails to parse
			// whatever was counted.
			return
		}
		var b strings.Builder
		b.WriteString(line)
		b.WriteByte('\n')
		for _, r := range refs {
			if strings.ContainsAny(r.delim, "\n\r") || r.delim == "body" {
				return
			}
			b.WriteString("body\n")
			b.WriteString(r.delim)
			b.WriteByte('\n')
		}
		cl, err := shellparse.Parse(b.String())
		if err != nil {
			// "missing body" is the parser reaching the end wanting one
			// more body than the scanner supplied -- a heredoc only it
			// saw. Other errors (an open quote that swallowed the bodies,
			// say) are a malformed line, which both sides may disagree on
			// harmlessly: the parser reports it either way.
			// A << inside $(...) is the exception: the capture is parsed
			// from its own one-line text, so the parser rejects it with
			// this same message whatever the scanner counted.
			if strings.Contains(err.Error(), "missing body") && !strings.Contains(line, "$(") {
				t.Fatalf("the parser found a heredoc the scanner did not on %q (scanner: %v): %v", line, refs, err)
			}
			return // some other parse error: nothing to compare
		}
		got := parsedHeredocs(cl)
		if len(got) != len(refs) {
			t.Fatalf("scanner found %d heredocs, parser %d, on %q\nscanner: %v\nparser:  %v", len(refs), len(got), line, refs, got)
		}
		for i := range refs {
			if got[i] != refs[i] {
				t.Fatalf("heredoc %d disagrees on %q: scanner %+v, parser %+v", i, line, refs[i], got[i])
			}
		}
	})
}

// parsedHeredocs lists the parser's heredocs in source order.
func parsedHeredocs(cl *shellparse.CmdList) []heredocRef {
	var out []heredocRef
	if cl == nil {
		return out
	}
	for _, ao := range cl.Items {
		for _, p := range ao.Pipes {
			for _, c := range p.Cmds {
				for _, r := range c.Redirs {
					if r.Op == shellparse.RedirHeredoc && r.Here != nil {
						out = append(out, heredocRef{delim: r.Here.Delim, stripTabs: r.Here.StripTabs})
					}
				}
			}
		}
	}
	return out
}
