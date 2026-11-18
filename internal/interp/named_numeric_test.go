package interp

import (
	"strings"
	"testing"
)

// TestNamedNumericArithmetic pins operators on package-declared numeric
// types. Before namedNumericOp, binaryOp recognised only the builtin
// kinds, so the single most common line of Go in a script --
// time.Sleep(2 * time.Second) -- failed with "operator * is not defined
// on int and time.Duration", and so did every comparison of two
// Durations.
//
// The expected strings are fmt's rendering of a time.Duration, which is
// what proves the RESULT TYPE as well as the value: an int that happened
// to hold the right number of nanoseconds would print as digits.
func TestNamedNumericArithmetic(t *testing.T) {
	tests := []struct{ name, src, want string }{
		{"const * named", `fmt.Println(2 * time.Second)`, "2s\n"},
		{"named * const", `fmt.Println(time.Millisecond * 5)`, "5ms\n"},
		{"named / const", `fmt.Println(time.Second / 100)`, "10ms\n"},
		{"named + named", `fmt.Println(time.Second + 500*time.Millisecond)`, "1.5s\n"},
		{"named - named", `fmt.Println(time.Minute - time.Second)`, "59s\n"},
		{"unary minus keeps the type", `fmt.Println(-time.Second)`, "-1s\n"},
		// Go rejects this one (1.5 is not an integer constant); grsh has
		// no untyped constants and computes it in float64 instead.
		{"float * named", `fmt.Println(1.5 * time.Second)`, "1.5s\n"},
		// A variable is indistinguishable from a literal by the time it
		// gets here, so it is accepted where Go would want a conversion.
		{"named * int variable", "n := 3\nfmt.Println(time.Second * n)", "3s\n"},
		{"compound assign", "d := time.Second\nd += 500 * time.Millisecond\nfmt.Println(d)", "1.5s\n"},
		{"increment", "d := time.Second\nd++\nfmt.Println(d)", "1.000000001s\n"},
		{"result keeps its methods", `fmt.Println((90 * time.Second).Minutes())`, "1.5\n"},
		{"remainder and shift", `fmt.Println(time.Second%7, time.Millisecond<<1)`, "6ns 2ms\n"},

		{"less than", `fmt.Println(time.Millisecond < time.Second)`, "true\n"},
		{"greater or equal", `fmt.Println(time.Millisecond >= time.Second)`, "false\n"},
		// These two used to reach the fallback equality, which compares
		// dynamic types and so called a zero Duration unequal to 0.
		{"equals a literal", `fmt.Println(time.Duration(0) == 0, time.Second == 0)`, "true false\n"},
		{"not equal to a literal", `fmt.Println(time.Second != 0)`, "true\n"},

		{"conversion from int", `fmt.Println(time.Duration(1500) * time.Millisecond)`, "1.5s\n"},
		{"conversion from a variable", "n := 2\nfmt.Println(time.Duration(n) * time.Hour)", "2h0m0s\n"},
		{"passes a Duration parameter", "time.Sleep(2 * time.Millisecond)\nfmt.Println(\"ok\")", "ok\n"},
		{"feeds a method taking one", `fmt.Println(time.Unix(0, 0).Add(2 * time.Hour).Unix())`, "7200\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { wantOut(t, tc.src, tc.want) })
	}
}

// TestNamedNumericRejections: the permissive cases above must not turn
// into "anything goes". A named numeric still refuses a non-number, and
// the conversion refuses what the builtin conversions refuse.
func TestNamedNumericRejections(t *testing.T) {
	tests := []struct{ name, src, wantErr string }{
		{"named + string", `x := time.Second + "a"`, "operator + is not defined on time.Duration and string"},
		{"string to named", `x := time.Duration("5")`, "cannot convert string to time.Duration"},
		{"conversion arity", `x := time.Duration(1, 2)`, "time.Duration conversion expects one argument"},
		{"division by zero stays an error", `x := time.Second / 0`, "integer division by zero"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := eval(t, tc.src, nil)
			if err == nil {
				t.Fatalf("no error, want one containing %q", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error = %q, want it to contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}
