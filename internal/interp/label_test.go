package interp

import "testing"

// TestLabeledBranches pins labeled break/continue against what Go prints
// for the same source.
//
// The reason these tests exist is the first one. Before labels were
// implemented the interpreter ignored BranchStmt.Label entirely, so
// `continue outer` ran as a plain `continue` on the INNER loop and the
// script printed a different, plausible-looking answer -- no error, no
// warning. The documented position was "labels are not supported", but an
// unsupported feature has to fail, not miscompute.
func TestLabeledBranches(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{
			"continue outer from a for",
			"outer:\nfor i := 0; i < 3; i++ {\n\tfor j := 0; j < 3; j++ {\n\t\tif j == 1 { continue outer }\n\t\tfmt.Println(i, j)\n\t}\n}",
			"0 0\n1 0\n2 0\n",
		},
		{
			"break outer from a for",
			"outer:\nfor i := 0; i < 3; i++ {\n\tfor j := 0; j < 3; j++ {\n\t\tif i == 1 { break outer }\n\t\tfmt.Println(i, j)\n\t}\n}\nfmt.Println(\"end\")",
			"0 0\n0 1\n0 2\nend\n",
		},
		{
			"through a range",
			"outer:\nfor _, a := range []int{1, 2, 3} {\n\tfor _, b := range []int{10, 20} {\n\t\tif b == 20 { continue outer }\n\t\tif a == 3 { break outer }\n\t\tfmt.Println(a, b)\n\t}\n}",
			"1 10\n2 10\n",
		},
		{
			// The everyday reason for a label: a plain break in a switch
			// only leaves the switch.
			"break a loop from inside a switch",
			"loop:\nfor i := 0; i < 5; i++ {\n\tswitch i {\n\tcase 2:\n\t\tbreak loop\n\t}\n\tfmt.Println(i)\n}",
			"0\n1\n",
		},
		{
			"continue a loop from inside a switch",
			"loop:\nfor i := 0; i < 4; i++ {\n\tswitch i {\n\tcase 1, 2:\n\t\tcontinue loop\n\t}\n\tfmt.Println(i)\n}",
			"0\n3\n",
		},
		{
			"a label on the switch itself",
			"for i := 0; i < 2; i++ {\n\tsw:\n\tswitch {\n\tcase true:\n\t\tif i == 0 { break sw }\n\t\tfmt.Println(\"in\", i)\n\t}\n\tfmt.Println(\"after\", i)\n}",
			"after 0\nin 1\nafter 1\n",
		},
		{
			"three deep, to the middle",
			"for a := 0; a < 2; a++ {\n\tmid:\n\tfor b := 0; b < 2; b++ {\n\t\tfor c := 0; c < 2; c++ {\n\t\t\tif c == 1 { continue mid }\n\t\t\tfmt.Println(a, b, c)\n\t\t}\n\t}\n}",
			"0 0 0\n0 1 0\n1 0 0\n1 1 0\n",
		},
		{
			// The per-iteration clause variable must still advance when a
			// labeled continue arrives from an inner loop: the copy-back
			// sits on that path too.
			"labeled continue with a closure in the loop",
			"outer:\nfor i := 0; i < 3; i++ {\n\tf := func() int { return i }\n\tfor j := 0; j < 2; j++ {\n\t\tfmt.Println(f())\n\t\tcontinue outer\n\t}\n}",
			"0\n1\n2\n",
		},
		{
			// An unlabeled branch is untouched by all of this.
			"plain break still means the inner loop",
			"for i := 0; i < 2; i++ {\n\tfor j := 0; j < 5; j++ {\n\t\tif j == 1 { break }\n\t\tfmt.Println(i, j)\n\t}\n}",
			"0 0\n1 0\n",
		},
		{
			// A label names ONE statement: the loop nested inside a
			// labeled loop is not labeled, and neither is the next loop.
			"a label does not leak into the next loop",
			"first:\nfor i := 0; i < 1; i++ {\n}\nfor i := 0; i < 2; i++ {\n\tfor j := 0; j < 2; j++ {\n\t\tif j == 1 { break }\n\t\tfmt.Println(i, j)\n\t}\n}",
			"0 0\n1 0\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { wantOut(t, tc.src, tc.want) })
	}
}

// TestLabelErrors: what cannot be honored is refused by name.
func TestLabelErrors(t *testing.T) {
	tests := []struct{ name, src, wantSub string }{
		{
			"unknown label",
			"for i := 0; i < 2; i++ {\n\tbreak nosuch\n}",
			"label nosuch is not defined on an enclosing for, range or switch",
		},
		{
			// A label does not reach across a function boundary.
			"label in the caller",
			"f := func() {\n\tfor {\n\t\tbreak outer\n\t}\n}\nouter:\nfor i := 0; i < 1; i++ {\n\tf()\n}",
			"label outer is not defined",
		},
		{
			"label on a plain statement",
			"x := 0\nhere:\nx = 1\n_ = x",
			"a label is supported only on a for, range or switch statement",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { wantErr(t, tc.src, tc.wantSub) })
	}
}
