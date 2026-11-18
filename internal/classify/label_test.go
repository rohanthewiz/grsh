package classify

import "testing"

// TestIsLabelLine pins what counts as a label line. The rule runs before
// every other classification rule, so each "not a label" row is a way a
// false positive would have turned a command (or a different piece of Go)
// into a label.
func TestIsLabelLine(t *testing.T) {
	tests := []struct {
		line string
		want bool
	}{
		{"outer:", true},
		{"outer: // retry from the top", true},
		{"_retry2:", true},

		{"default:", false},           // the switch clause, a keyword
		{"case:", false},              // likewise
		{"x := 1", false},             // a define, not a label
		{"x:= 1", false},              // same, unspaced
		{"http://example.com", false}, // nothing may touch the colon
		{"git://host/repo", false},
		{"outer://comment", false},        // a comment needs a space before it
		{"outer: for i := 0; ; {", false}, // same-line form: ordinary rules
		{"outer: echo hi", false},
		{"_:", false},     // the blank identifier labels nothing
		{":", false},      // the shell's no-op
		{"2fast:", false}, // not an identifier
		{"a.b:", false},   // not a single identifier
		{"key: value", false},
	}
	for _, tc := range tests {
		if got := isLabelLine(tc.line); got != tc.want {
			t.Errorf("isLabelLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

// TestLabelLineIsItsOwnChunk: the label must be a one-line Go chunk and
// the loop below it must classify exactly as it would unlabeled -- in
// particular a SHELL line in the loop body stays shell. That is the thing
// handing the label to consumeGo would have broken: it joins a
// colon-terminated line to the next, mistakes the loop's brace for a
// composite literal, and swallows the body as Go text.
func TestLabelLineIsItsOwnChunk(t *testing.T) {
	src := "outer:\nfor i := range 3 {\n\tls -la\n\tcontinue outer\n}"
	chunks, err := New(nil).File(src)
	if err != nil {
		t.Fatalf("File: %v", err)
	}
	want := []struct {
		kind Kind
		rule string
		line int
	}{
		{Go, "label", 1},
		{Go, "keyword", 2},
		{Shell, "default", 3},
		{Go, "keyword", 4},
		{Go, "go-punct", 5},
	}
	if len(chunks) != len(want) {
		t.Fatalf("got %d chunks, want %d: %+v", len(chunks), len(want), chunks)
	}
	for i, w := range want {
		c := chunks[i]
		if c.Kind != w.kind || c.Rule != w.rule || c.StartLine != w.line || c.EndLine != w.line {
			t.Errorf("chunk %d = {%v %s lines %d-%d}, want {%v %s line %d}",
				i, c.Kind, c.Rule, c.StartLine, c.EndLine, w.kind, w.rule, w.line)
		}
	}
	// The label neither opens a block nor closes one.
	if chunks[0].Depth != 0 || chunks[1].Depth != 0 || chunks[2].Depth != 1 {
		t.Errorf("depths = %d,%d,%d; want 0,0,1", chunks[0].Depth, chunks[1].Depth, chunks[2].Depth)
	}
}
