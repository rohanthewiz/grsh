package stdlibreg

import (
	"fmt"
	"testing"
)

func TestWithTypeNames(t *testing.T) {
	prev := TypeName
	TypeName = func(v any) string { return fmt.Sprintf("<%T>", v) }
	t.Cleanup(func() { TypeName = prev })

	for _, c := range []struct {
		format string
		args   []any
		want   string
	}{
		{"%T", []any{1}, "<int>"},
		{"%v %T", []any{1, "s"}, "1 <string>"},
		{"%5T|", []any{1}, "<int>|"}, // width applies to the name
		{"%-8T|", []any{1}, "<int>   |"},
		{"%*d %T", []any{3, 7, 1.5}, "  7 <float64>"}, // * consumes an argument
		{"%.*f %T", []any{1, 2.25, 1}, "2.2 <int>"},
		{"%T %[1]v %T", []any{1, "x"}, "<int> 1 <string>"},
		{"%v %T %v", []any{1, 2, 3}, "1 <int> 3"}, // the cursor is not disturbed
		{"%[2]T %[1]T", []any{1, "s"}, "<string> <int>"},
		{"%x %T", []any{255, 1}, "ff <int>"},
		{"100%% %T", []any{true}, "100% <bool>"},
		{"no verbs", nil, "no verbs"},
		{"%T", nil, "%!T(MISSING)"}, // left to fmt, which reports it
	} {
		f, a := withTypeNames(c.format, c.args)
		if got := fmt.Sprintf(f, a...); got != c.want {
			t.Errorf("%q %v: got %q, want %q", c.format, c.args, got, c.want)
		}
	}
	// The caller's slice is not written through, and the value is still
	// there for any other verb that refers to it.
	args := []any{1}
	_, a := withTypeNames("%T", args)
	if args[0] != 1 || a[0] != 1 {
		t.Errorf("args were modified in place: %v %v", args, a)
	}
	// No %T: nothing allocated, nothing changed.
	f, a := withTypeNames("%d", args)
	if f != "%d" || &a[0] != &args[0] {
		t.Error("a format without a T verb must come back untouched")
	}
}
