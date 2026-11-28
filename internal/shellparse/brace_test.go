package shellparse

import (
	"strings"
	"testing"
)

// wordTexts renders a command's words for comparison: literal text as is,
// any other segment as <Type>. Enough to see how a brace list multiplied a
// word and what each copy holds.
func wordTexts(t *testing.T, src string) []string {
	t.Helper()
	cl, err := Parse(src)
	if err != nil {
		t.Fatalf("%q: %v", src, err)
	}
	var out []string
	for _, w := range cl.Items[0].Pipes[0].Cmds[0].Words[1:] {
		var b strings.Builder
		for _, s := range w.Segs {
			switch x := s.(type) {
			case Lit:
				b.WriteString(x.Text)
			case EnvVar:
				b.WriteString("$" + x.Name)
			case GoExpr:
				b.WriteString("<go " + x.Src + ">")
			case CmdSub:
				b.WriteString("<sub " + x.Src + ">")
			default:
				t.Fatalf("%q: a %T survived parsing", src, s)
			}
		}
		out = append(out, b.String())
	}
	return out
}

// Brace lists and ranges (N-026), and -- just as important -- the {expr}
// forms that must stay Go under the top-level-comma rule.
func TestBraceExpansion(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"echo a{b,c}d", "abd acd"},
		{"echo {1,2,3}", "1 2 3"},
		{"echo x{,y}", "x xy"},
		{"echo {a,b}{1,2}", "a1 a2 b1 b2"},
		{"echo {a,{b,c}d}", "a bd cd"},
		{"echo {1..4}", "1 2 3 4"},
		{"echo {3..1}", "3 2 1"},
		{"echo {0..10..5}", "0 5 10"},
		{"echo {c..a}", "c b a"},
		{"echo {$HOME,/tmp}/q", "$HOME/q /tmp/q"},
		{"echo {a,b}$(date)", "a<sub date> b<sub date>"},
		{"echo {'x,y',z}", "x,y z"},

		// Go, not lists.
		{"echo {1+2}", "<go 1+2>"},
		{"echo {f(a, b)}", "<go f(a, b)>"},
		{"echo {[]int{1,2}}", "<go []int{1,2}>"},
		{`echo {"a,b"}`, `<go "a,b">`},
		{"echo {}", "{}"},
		{"echo {a, b}", "<go a, b>"}, // a blank: not one word, so Go's to judge
	} {
		if got := strings.Join(wordTexts(t, c.src), " "); got != c.want {
			t.Errorf("%q: got %q, want %q", c.src, got, c.want)
		}
	}
	for _, c := range []struct{ src, want string }{
		{"echo {1..100000}", "more than 10000 words"},
		{"echo x > {a,b}", "ambiguous redirect"},
		{"echo {1..100}{1..100}{1..100}", "more than 10000 words"},
	} {
		if _, err := Parse(c.src); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: got %v, want an error with %q", c.src, err, c.want)
		}
	}
	// Inside double quotes a brace is interpolation, never a list.
	cl, err := Parse(`echo "{1,2}"`)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(cl.Items[0].Pipes[0].Cmds[0].Words); n != 2 {
		t.Errorf(`"{1,2}" made %d words; it must stay one`, n)
	}
}
