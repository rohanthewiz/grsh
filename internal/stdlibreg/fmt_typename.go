package stdlibreg

import (
	"strconv"
	"strings"
)

// TypeName renders a value's type for fmt's %T, as the script spells it.
// The interpreter sets it at init (interp cannot be imported from here);
// nil leaves %T to fmt.
//
// fmt answers %T itself, from reflect.TypeOf, before any Formatter or
// Stringer is consulted -- so for a script struct it printed grsh's own
// carrier, *interp.StructVal, and for a []P the minted storage struct
// with its grsh:"P|X:int" tag (N-007). The only place to intervene is
// before the call: withTypeNames rewrites each %T verb to %s and its
// argument to the name.
var TypeName func(v any) string

// withTypeNames returns format and args with every %T verb answered by
// TypeName.
//
// The arguments themselves are never replaced: the same argument can be
// referenced twice (`%T %[1]v`), and the %v must still see the value. So
// each type name is APPENDED as an extra argument and the %T becomes a
// %s pointing at it by explicit index. An explicit index moves fmt's
// argument cursor, so once one is used every verb in the rewritten format
// carries its own -- widths and precisions given by `*` included -- which
// makes the order of the verbs irrelevant. The walk follows fmt's own
// grammar to know which argument each verb consumes: flags, [n], width
// (`*` takes an argument), precision (likewise), [n], verb.
//
// A format with no %T is returned untouched, without allocating.
func withTypeNames(format string, args []any) (string, []any) {
	if TypeName == nil || !strings.Contains(format, "T") {
		return format, args
	}
	var out strings.Builder
	extra := append([]any(nil), args...)
	argNum := 0 // fmt's argument cursor, 0-based
	found := false
	idx := func(n int) string { return "[" + strconv.Itoa(n+1) + "]" }
	i := 0
	for i < len(format) {
		c := format[i]
		if c != '%' {
			out.WriteByte(c)
			i++
			continue
		}
		start := i
		i++
		if i < len(format) && format[i] == '%' {
			out.WriteString("%%")
			i++
			continue
		}
		var verbText strings.Builder // this verb, re-emitted with explicit indexes
		verbText.WriteByte('%')
		fs := i
		for i < len(format) && strings.IndexByte("+-# 0", format[i]) >= 0 {
			i++
		}
		verbText.WriteString(format[fs:i])
		argIndex := func() {
			if i < len(format) && format[i] == '[' {
				if j := strings.IndexByte(format[i:], ']'); j > 0 {
					if n, ok := atoiPos(format[i+1 : i+j]); ok {
						argNum = n - 1
					}
					i += j + 1
				}
			}
		}
		argIndex()
		if i < len(format) && format[i] == '*' {
			verbText.WriteString(idx(argNum) + "*")
			argNum++
			i++
		} else {
			ws := i
			for i < len(format) && format[i] >= '0' && format[i] <= '9' {
				i++
			}
			verbText.WriteString(format[ws:i])
		}
		if i < len(format) && format[i] == '.' {
			verbText.WriteByte('.')
			i++
			argIndex()
			if i < len(format) && format[i] == '*' {
				verbText.WriteString(idx(argNum) + "*")
				argNum++
				i++
			} else {
				ps := i
				for i < len(format) && format[i] >= '0' && format[i] <= '9' {
					i++
				}
				verbText.WriteString(format[ps:i])
			}
		}
		argIndex()
		if i >= len(format) {
			out.WriteString(format[start:])
			break
		}
		verb := format[i]
		i++
		switch {
		case argNum >= len(args):
			// Missing argument: left exactly as written for fmt to report.
			out.WriteString(format[start:i])
		case verb == 'T':
			found = true
			extra = append(extra, TypeName(args[argNum]))
			verbText.WriteString(idx(len(extra)-1) + "s")
			out.WriteString(verbText.String())
		default:
			verbText.WriteString(idx(argNum))
			verbText.WriteByte(verb)
			out.WriteString(verbText.String())
		}
		argNum++
	}
	if !found {
		return format, args
	}
	return out.String(), extra
}

func atoiPos(s string) (int, bool) {
	n := 0
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, n > 0
}
