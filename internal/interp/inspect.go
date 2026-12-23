package interp

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// inspectMaxItems bounds how many slice/map entries the inspector prints
// before eliding — a REPL convenience must never dump megabytes.
const inspectMaxItems = 20

// inspectMaxWidth bounds how WIDE one printed row gets.
//
// The item cap alone bounds only the row COUNT, which is half a budget:
// twenty rows of a megabyte each is still twenty megabytes. Both bounds
// are needed for the "never dump megabytes" intent above to hold, and
// every rendering path below goes through one of the two helpers that
// enforce this one.
const inspectMaxWidth = 60

// inspectMaxString is the wider budget for a string inspected AS the
// top-level value (`?s`), where seeing the content is the whole point of
// asking. It is not unbounded, because a variable holding a fetched page
// or a read file is exactly the case that would scroll the terminal into
// oblivion. The `(len N)` already printed alongside makes the elision
// unambiguous: the reader can tell how much was withheld.
const inspectMaxString = 2048

// Inspect pretty-prints a top-level variable's type and value for the
// REPL's `?name` command. Only the interpreter has typed Go values at a
// prompt, so this is grsh's counterpart to a debugger's variable view.
// IsFunc reports whether name is bound at top level to something callable:
// a script function or closure, or a Go builtin such as readFile. The
// shell's `type` builtin uses it to say "a Go function".
func (in *Interp) IsFunc(name string) bool {
	v, ok := in.globals.Get(name)
	if !ok || v == nil {
		return false
	}
	if _, isClosure := v.(*Closure); isClosure {
		return true
	}
	return reflect.TypeOf(v).Kind() == reflect.Func
}

func (in *Interp) Inspect(name string) (string, bool) {
	v, ok := in.globals.Get(name)
	if !ok {
		return "", false
	}
	return inspectValue(name, v), true
}

// HasVar reports whether Inspect(name) would find a binding, without
// rendering it. The REPL asks on every keystroke to color `?name`, and
// Inspect is too dear for that: it sorts every key of a map to print the
// first twenty.
func (in *Interp) HasVar(name string) bool {
	_, ok := in.globals.Get(name)
	return ok
}

// InspectParts is Inspect's data half: a variable's displayed type and
// its value as two plain strings, with none of the "name: " framing,
// quoting, or width capping the human-facing rendering applies.
//
// It exists for the tutor's `var` verifier, which grades a step like
// "bind n to 42" by matching type and value independently. Sharing
// Inspect's *string* would have made a lesson's regexp depend on the
// inspector's cosmetics — the quotes around a string, the "(len 3)", the
// 60-rune elision — so a formatting change would silently break content.
// The two callers want genuinely different things: one is a variable
// view for a human, this one is data for a predicate.
//
// The renderings, in order of the switch below:
//
//	nil     type "",  value "nil"   (a nil binding has no type to report)
//	string  type "string", value the RAW contents — a lesson writes
//	        `value=^hello$`, not `value=^"hello"$`
//	other   displayType(v) and fmt.Sprint(v), uncapped: a verifier that
//	        matched only the first 60 runes would pass a wrong answer.
func (in *Interp) InspectParts(name string) (typ, val string, ok bool) {
	v, ok := in.globals.Get(name)
	if !ok {
		return "", "", false
	}
	switch t := v.(type) {
	case nil:
		return "", "nil", true
	case string:
		return "string", t, true
	}
	return displayType(v), fmt.Sprint(v), true
}

func inspectValue(name string, v Value) string {
	switch t := v.(type) {
	case nil:
		return name + " = nil"
	case *Closure:
		return name + " = " + t.String() + signatureOf(t)
	case *Pointer:
		// A nil pointer holds no target to name its type by.
		if t == nil {
			return name + " = nil"
		}
		return fmt.Sprintf("%s: %s = %s", name, t.typeName(), t.String())
	case *StructVal:
		if t == nil {
			return name + " = nil"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s {\n", name, t.Type.Name)
		w := maxWidth(t.Type.Fields)
		for i, f := range t.Type.Fields {
			fmt.Fprintf(&b, "  %-*s  %s\n", w, f, oneLine(t.Vals[i]))
		}
		b.WriteString("}")
		return b.String()
	case string:
		return fmt.Sprintf("%s: string (len %d) = %s", name, len(t), quoteBounded(t, inspectMaxString))
	case error:
		return fmt.Sprintf("%s: error = %v", name, t)
	}

	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s (len %d) [\n", name, displayType(v), rv.Len())
		n := rv.Len()
		if n > inspectMaxItems {
			n = inspectMaxItems
		}
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "  %3d: %s\n", i, oneLine(fromStore(rv.Index(i))))
		}
		if rv.Len() > n {
			fmt.Fprintf(&b, "  ... %d more\n", rv.Len()-n)
		}
		b.WriteString("]")
		return b.String()
	case reflect.Map:
		// vals is non-nil exactly when a value cannot be looked back up
		// by its key -- a NaN key is a live entry MapIndex can never
		// find. See mapKeysAndVals; inspecting such a map used to panic
		// on the zero Value the lookup handed back.
		keys, vals := mapKeysAndVals(rv)
		strs := make([]string, len(keys))
		for i, k := range keys {
			strs[i] = oneLine(k.Interface())
		}
		sort.Sort(&keySorter{strs, keys, vals})
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s (len %d) {\n", name, displayType(v), rv.Len())
		w := maxWidth(strs)
		n := len(keys)
		if n > inspectMaxItems {
			n = inspectMaxItems
		}
		for i := 0; i < n; i++ {
			val := rv.MapIndex(keys[i])
			if vals != nil {
				val = vals[i]
			}
			fmt.Fprintf(&b, "  %-*s: %s\n", w, strs[i], oneLine(fromStore(val)))
		}
		if len(keys) > n {
			fmt.Fprintf(&b, "  ... %d more\n", len(keys)-n)
		}
		b.WriteString("}")
		return b.String()
	}
	return fmt.Sprintf("%s: %s = %v", name, displayType(v), v)
}

// displayType names a value's type the way the script spells it.
//
// A script struct has no reflect.Type of its own (see TypeDesc), so a
// []Job arrives here as []*interp.StructVal — grsh's own internals, which
// a variable view must never print. The name is recovered from an
// ELEMENT, since every instance carries its StructType; an empty
// container is the one case where nothing on the value knows, and it
// falls back to the neutral word.
//
// One level of nesting is handled, because that is what the inspector
// prints a header for. A [][]Job still falls through to %T: deeper
// shapes are rendered row by row below, where each row is a value that
// does know its own name.
//
// The element side is now answered by the TYPE, since a container holds
// its struct's own minted type (see store.go) -- so an EMPTY []Job reads
// as []Job rather than the neutral word it used to fall back to. Reading
// the name off an instance survives as the fallback for a container that
// still holds the bare erasure, which convertTo can still produce.
func displayType(v Value) string {
	if sv, ok := v.(*StructVal); ok {
		if sv == nil {
			return "struct"
		}
		return sv.Type.Name
	}
	if p, ok := v.(*Pointer); ok && p != nil {
		return p.typeName()
	}
	if name, ok := pointerContainerName(v); ok {
		return name
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		if name, ok := elemStructName(rv, rv.Type().Elem()); ok {
			if rv.Kind() == reflect.Array {
				return "[" + strconv.Itoa(rv.Len()) + "]" + name
			}
			return "[]" + name
		}
	case reflect.Map:
		kt, et := rv.Type().Key(), rv.Type().Elem()
		val, valIsStruct := elemStructName(rv, et)
		// The key side is answered by the TYPE now, exactly as the
		// element side is: a struct key is minted per struct, so even an
		// EMPTY map[P]int can be named map[P]int rather than falling back
		// to the neutral word.
		keySt := keyOwnerOf(kt)
		if keySt != nil || valIsStruct {
			key := kt.String()
			if keySt != nil {
				key = keySt.Name
			}
			if !valIsStruct {
				val = scriptTypeName(et)
			}
			return "map[" + key + "]" + val
		}
	}
	return fmt.Sprintf("%T", v)
}

// elemStructName names the script struct a container's elements hold, and
// reports whether they hold one at all.
func elemStructName(rv reflect.Value, et reflect.Type) (string, bool) {
	if st := storeOwnerOf(et); st != nil {
		return st.Name, true
	}
	if et == structValType {
		return structNameIn(rv), true
	}
	return "", false
}

// structNameIn reads the struct type's name off the first non-nil entry
// of a container whose element type has erased to *StructVal.
func structNameIn(rv reflect.Value) string {
	elems := func(yield func(reflect.Value) bool) {
		if rv.Kind() == reflect.Map {
			// MapRange rather than MapKeys plus MapIndex: only the
			// values are wanted here, and an iterator reaches the value
			// of a NaN key, which no lookup can.
			for iter := rv.MapRange(); iter.Next(); {
				if !yield(iter.Value()) {
					return
				}
			}
			return
		}
		for i := 0; i < rv.Len(); i++ {
			if !yield(rv.Index(i)) {
				return
			}
		}
	}
	name := "struct"
	elems(func(e reflect.Value) bool {
		if sv, ok := fromStore(e).(*StructVal); ok && sv != nil {
			name = sv.Type.Name
			return false
		}
		return true
	})
	return name
}

// signatureOf renders a closure's parameter list from its AST.
func signatureOf(c *Closure) string {
	if c.Fn == nil || c.Fn.Type == nil {
		return "()"
	}
	var parts []string
	for _, p := range flattenParams(nil, c.Fn.Type.Params) {
		n := p.name
		if p.variadic {
			n = "..." + n
		}
		parts = append(parts, n)
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// oneLine renders a value compactly for table rows. Every branch ends in
// a width bound: strings through quoteBounded, everything else through
// truncated.
func oneLine(v Value) string {
	switch t := v.(type) {
	case nil:
		return "nil"
	case string:
		return quoteBounded(t, inspectMaxWidth)
	case *StructVal:
		return truncated(t.String(), inspectMaxWidth)
	case *Closure:
		return truncated(t.String(), inspectMaxWidth)
	}
	return truncated(fmt.Sprint(v), inspectMaxWidth)
}

// truncated bounds an already-rendered value to max runes, spending
// three of them on the "..." that marks the cut.
//
// Rune-aware, not byte-aware: a cut landing mid-rune renders as U+FFFD,
// which reads as corrupted data rather than as elision — the inspector
// would be lying about the value in the one place it is meant to be
// describing it.
func truncated(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	n := 0
	for i := range s { // ranging a string yields rune START offsets
		if n == max-3 {
			return s[:i] + "..."
		}
		n++
	}
	return s
}

// quoteBounded renders s quoted and no wider than max runes.
//
// The cut is taken in the CONTENT and the result re-quoted, so the
// closing quote always survives:
//
//	"abcdef"...    the string starts like this, and there is more
//	"abcd\x        what cutting the QUOTED form can leave: a split
//	               escape and an open quote, unreadable either way
//
// Where the content has to be cut is measured rather than computed,
// because quoting expands by a factor that depends on the bytes (one
// byte can become the four of \xff). The starting prefix is already
// bounded by max, so this shrinks at most max times over a string of at
// most max runes — microseconds, once per row, at a prompt.
func quoteBounded(s string, max int) string {
	q := strconv.Quote(s)
	if utf8.RuneCountInString(q) <= max {
		return q
	}
	rs := []rune(s)
	if len(rs) > max {
		rs = rs[:max]
	}
	for len(rs) > 0 {
		q = strconv.Quote(string(rs))
		if utf8.RuneCountInString(q)+len("...") <= max {
			break
		}
		rs = rs[:len(rs)-1]
	}
	return q + "..."
}

// maxWidth is the padding width for a column of rendered strings.
//
// Counted in RUNES because that is what fmt's `%-*s` pads in; measuring
// in bytes over-pads any row whose key is not pure ASCII, which is the
// alignment the map rendering exists to guarantee.
func maxWidth(ss []string) int {
	w := 0
	for _, s := range ss {
		if n := utf8.RuneCountInString(s); n > w {
			w = n
		}
	}
	return w
}

// keySorter sorts map keys by their rendered form, keeping the reflect
// values in step so output is deterministic.
//
// vals is the map's values, and is present only when the caller had to
// read them beside the keys rather than look them up; it is nil for every
// key type that can find its own entry again. See mapKeysAndVals.
type keySorter struct {
	strs []string
	keys []reflect.Value
	vals []reflect.Value
}

func (k *keySorter) Len() int { return len(k.strs) }
func (k *keySorter) Swap(i, j int) {
	k.strs[i], k.strs[j] = k.strs[j], k.strs[i]
	k.keys[i], k.keys[j] = k.keys[j], k.keys[i]
	if k.vals != nil {
		k.vals[i], k.vals[j] = k.vals[j], k.vals[i]
	}
}
func (k *keySorter) Less(i, j int) bool { return k.strs[i] < k.strs[j] }
