package interp

import (
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rohanthewiz/serr"

	"github.com/rohanthewiz/grsh/internal/stdlibreg"
)

// JSON for script values (N-069).
//
// encoding/json reflects over whatever it is handed, and a script struct is
// held as *StructVal. So json.Marshal(P{"x"}) wrote grsh's bookkeeping --
// {"Type":{"Name":"P",...},"Vals":["x"]} -- and reported no error. A []P
// showed its storage carrier the same way, a pointer wrote {}, and a func
// wrote its syntax tree.
//
// The encoder below walks the parts of a value that can hold something of
// grsh's own, and gives every other part to encoding/json:
//
//	P{Name: "x", Tags: []string{"a"}, In: Inner{1}}
//	  |                |                  |
//	  struct: here     []string: json     struct: here
//
// WHY NOT A MarshalJSON METHOD on StructVal, which is the usual way in.
// Such a method has to call json.Marshal for each field, and that starts a
// new encoder which knows nothing about the one that called it. json's own
// cycle check lives in the encoder, so `n.Next = &n` would recurse until
// the stack overflowed, and Go cannot recover from that: the whole shell
// would die. One walk that carries its own state can report the cycle. It
// also keeps json's "error calling MarshalJSON for type *interp.StructVal"
// prefix out of the script's errors, and leaves the minted storage types
// with the single promoted method store.go insists on.
//
// The json package in the registry is the only way a script value reaches
// encoding/json, so the hook covers every case.
func init() { stdlibreg.MarshalJSON = marshalJSON }

func marshalJSON(v any) ([]byte, error) {
	var e jsonEncoder
	return e.append(nil, v)
}

// jsonCycleDepth is how deep a value may nest before the encoder starts
// remembering what it is inside of. encoding/json uses the same number for
// the same reason: ordinary data never gets there, so it never pays for the
// bookkeeping, and a real cycle always does.
const jsonCycleDepth = 1000

// jsonEncoder is the state of one Marshal call.
type jsonEncoder struct {
	depth int
	// inside holds the references currently being written, recorded only
	// past jsonCycleDepth. Meeting one again means it contains itself.
	inside map[jsonRef]bool
}

// jsonRef identifies a value that other values can share: a struct, a map
// or a slice. The length is there for slices, because xs and xs[:1] start
// at the same address without being the same value.
type jsonRef struct {
	ptr uintptr
	len int
}

// append writes v's JSON to b.
func (e *jsonEncoder) append(b []byte, v Value) ([]byte, error) {
	switch x := v.(type) {
	case nil:
		return append(b, "null"...), nil
	case *StructVal:
		return e.appendStruct(b, x)
	case *Pointer:
		// A pointer is written as what it points at, as in Go. It is
		// entered like a struct or a map because a cycle can be made of
		// pointers alone: `var p any; p = &p`.
		if x == nil {
			return append(b, "null"...), nil
		}
		leave, err := e.enter(jsonRef{ptr: reflect.ValueOf(x).Pointer(), len: -1}, v)
		if err != nil {
			return nil, err
		}
		defer leave()
		target, err := x.load()
		if err != nil {
			return nil, err
		}
		return e.append(b, target)
	case *Closure:
		return nil, jsonUnsupported("func")
	}

	rv := reflect.ValueOf(v)
	if !mayHoldScriptValue(rv.Type()) {
		raw, err := json.Marshal(v)
		return append(b, raw...), err
	}
	switch rv.Kind() {
	case reflect.Slice:
		if rv.IsNil() {
			return append(b, "null"...), nil
		}
		leave, err := e.enter(jsonRef{rv.Pointer(), rv.Len()}, v)
		if err != nil {
			return nil, err
		}
		defer leave()
		return e.appendElems(b, rv)
	case reflect.Array:
		// An array is a value, so it cannot contain itself.
		return e.appendElems(b, rv)
	case reflect.Map:
		return e.appendMap(b, rv, v)
	}
	// mayHoldScriptValue says yes only for the kinds above and for the
	// carriers fromStore has already unwrapped.
	return nil, jsonUnsupported(valTypeName(v))
}

// appendStruct writes a script struct as an object: the fields jsonFieldsOf
// chose, in declaration order.
func (e *jsonEncoder) appendStruct(b []byte, sv *StructVal) ([]byte, error) {
	if sv == nil {
		return append(b, "null"...), nil
	}
	leave, err := e.enter(jsonRef{ptr: reflect.ValueOf(sv).Pointer()}, sv)
	if err != nil {
		return nil, err
	}
	defer leave()

	b = append(b, '{')
	first := true
	for i := range sv.Type.json {
		f := &sv.Type.json[i]
		v := sv.Vals[f.idx]
		if f.omitEmpty && isJSONEmpty(v, f.iface) || f.omitZero && isJSONZero(v, f.iface) {
			continue
		}
		if !first {
			b = append(b, ',')
		}
		first = false
		b = append(b, f.key...)
		start := len(b)
		if b, err = e.append(b, v); err != nil {
			return nil, err
		}
		// `json:",string"`: the value's JSON, inside a JSON string. A nil
		// pointer stays null.
		if f.quoted && string(b[start:]) != "null" {
			quoted, err := json.Marshal(string(b[start:]))
			if err != nil {
				return nil, err
			}
			b = append(b[:start], quoted...)
		}
	}
	return append(b, '}'), nil
}

// jsonField is one field json.Marshal writes for a struct type.
type jsonField struct {
	key       string // `"name":`, escaped and ready to copy
	idx       int    // into StructVal.Vals
	omitEmpty bool
	omitZero  bool
	quoted    bool
	iface     bool // declared an interface, or a type grsh does not model
}

// jsonFieldsOf works out which of t's fields json.Marshal writes and under
// what names, by encoding/json's rules (its typeFields, less embedding, which
// grsh does not have). It runs once per type, when the type is built.
//
// Only fields whose names start with a capital are written. A script has no
// packages for a lower-case field to be private to, but Go code pasted into
// one should write the same JSON, and a field kept out of the output on
// purpose should stay out. A tag does not change that, in Go either.
//
//	Name string `json:"name"`            "name"
//	Name string `json:"name,omitempty"`  "name", unless it is empty
//	Name string `json:",omitempty"`      "Name", unless it is empty
//	Name string `json:"-"`               not written
//	Name string `json:"-,"`              "-"
func jsonFieldsOf(t *StructType) []jsonField {
	type candidate struct {
		jsonField
		name   string
		tagged bool // the name came from a tag
	}
	var all []candidate
	tagged := map[string]int{} // how many fields a tag gives each name to
	for i, field := range t.Fields {
		if r, _ := utf8.DecodeRuneInString(field); !unicode.IsUpper(r) {
			continue
		}
		tag := ""
		if t.tags != nil {
			tag = reflect.StructTag(t.tags[i]).Get("json")
		}
		if tag == "-" {
			continue
		}
		name, opts, _ := strings.Cut(tag, ",")
		c := candidate{name: name, tagged: true, jsonField: jsonField{idx: i, iface: true}}
		if !isJSONTagName(name) {
			c.name, c.tagged = field, false
		}
		d := t.FieldTypes[i]
		if d.RT != nil {
			c.iface = d.RT.Kind() == reflect.Interface
		}
		for opt := range strings.SplitSeq(opts, ",") {
			switch opt {
			case "omitempty":
				c.omitEmpty = true
			case "omitzero":
				c.omitZero = true
			case "string":
				// Only for a scalar or a pointer to one; json ignores it
				// anywhere else.
				if d.RT == pointerType && d.el != nil {
					d = *d.el
				}
				c.quoted = d.RT != nil && (d.RT.Kind() == reflect.Bool ||
					d.RT.Kind() == reflect.String || classOf(d.RT.Kind()) != notNumeric)
			}
		}
		if c.tagged {
			tagged[c.name]++
		}
		// A tag's name can hold a character json escapes, such as '<'.
		// Marshalling a string cannot fail.
		quoted, _ := json.Marshal(c.name)
		c.key = string(quoted) + ":"
		all = append(all, c)
	}
	out := make([]jsonField, 0, len(all))
	for _, c := range all {
		// Two fields under one name: a tagged one wins over an untagged
		// one, and two tagged ones are both dropped, without a word, as
		// encoding/json drops them.
		if tagged[c.name] > 1 || (!c.tagged && tagged[c.name] > 0) {
			continue
		}
		out = append(out, c.jsonField)
	}
	return out
}

// isJSONTagName is encoding/json's isValidTag: whether a tag's name part can
// be used as a key. One that cannot is ignored, and the field keeps its own.
func isJSONTagName(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c) &&
			!unicode.IsLetter(c) && !unicode.IsDigit(c) {
			return false
		}
	}
	return s != ""
}

// isJSONEmpty is omitempty's test, encoding/json's isEmptyValue: false, zero,
// nil, and a string or container with nothing in it. A struct is never empty.
// iface says the field is declared an interface, which is empty only when it
// is nil, whatever it holds.
func isJSONEmpty(v Value, iface bool) bool {
	if v == nil {
		return true
	}
	if _, ok := v.(*StructVal); ok || iface {
		return false
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Array, reflect.Map, reflect.Slice, reflect.String:
		return rv.Len() == 0
	case reflect.Struct:
		return false
	}
	return rv.IsZero()
}

// isJSONZero is omitzero's test: the zero value of the field's type, or what
// a library type's own IsZero says (a time.Time). A script struct is zero
// when all its fields are, and an array when all its elements are; reflect
// cannot answer for those, since both hold their structs by pointer. An
// IsZero method declared in the script is not consulted.
func isJSONZero(v Value, iface bool) bool {
	if v == nil {
		return true
	}
	if iface {
		return false
	}
	switch x := v.(type) {
	case *StructVal:
		if x == nil {
			return true
		}
		for i, fv := range x.Vals {
			rt := x.Type.FieldTypes[i].RT
			if !isJSONZero(fv, rt == nil || rt.Kind() == reflect.Interface) {
				return false
			}
		}
		return true
	case *Pointer:
		return x == nil
	case interface{ IsZero() bool }:
		return x.IsZero()
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Array {
		elemIface := rv.Type().Elem().Kind() == reflect.Interface
		for i := range rv.Len() {
			if !isJSONZero(fromStore(rv.Index(i)), elemIface) {
				return false
			}
		}
		return true
	}
	return rv.IsZero()
}

// appendElems writes the elements of a slice or an array. fromStore turns a
// []P's stored element back into the struct the script put there.
func (e *jsonEncoder) appendElems(b []byte, rv reflect.Value) ([]byte, error) {
	b = append(b, '[')
	for i, n := 0, rv.Len(); i < n; i++ {
		if i > 0 {
			b = append(b, ',')
		}
		var err error
		if b, err = e.append(b, fromStore(rv.Index(i))); err != nil {
			return nil, err
		}
	}
	return append(b, ']'), nil
}

// appendMap writes a map as an object with its keys sorted, as
// encoding/json does. A key type JSON has no spelling for is refused even
// when the map is empty or nil, because json decides that from the type.
func (e *jsonEncoder) appendMap(b []byte, rv reflect.Value, v Value) ([]byte, error) {
	if !jsonKeyType(rv.Type().Key()) {
		return nil, jsonUnsupported(valTypeName(v))
	}
	if rv.IsNil() {
		return append(b, "null"...), nil
	}
	leave, err := e.enter(jsonRef{ptr: rv.Pointer()}, v)
	if err != nil {
		return nil, err
	}
	defer leave()

	type entry struct {
		key string
		val reflect.Value
	}
	entries := make([]entry, 0, rv.Len())
	for it := rv.MapRange(); it.Next(); {
		key, err := jsonKey(it.Key())
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry{key, it.Value()})
	}
	slices.SortFunc(entries, func(x, y entry) int {
		// Bytewise, which is json's order: "10" sorts before "9".
		if x.key < y.key {
			return -1
		}
		if x.key > y.key {
			return 1
		}
		return 0
	})

	b = append(b, '{')
	for i, en := range entries {
		if i > 0 {
			b = append(b, ',')
		}
		// A key is any string at all, so json does the quoting.
		quoted, err := json.Marshal(en.key)
		if err != nil {
			return nil, err
		}
		b = append(append(b, quoted...), ':')
		if b, err = e.append(b, fromStore(en.val)); err != nil {
			return nil, err
		}
	}
	return append(b, '}'), nil
}

// enter records that ref is being written and returns the function that
// takes it off again. It reports an error when ref is already being
// written, in encoding/json's words.
func (e *jsonEncoder) enter(ref jsonRef, v Value) (leave func(), err error) {
	e.depth++
	if e.depth <= jsonCycleDepth {
		return func() { e.depth-- }, nil
	}
	if e.inside[ref] {
		return nil, serr.New("json: unsupported value: encountered a cycle via " + valTypeName(v))
	}
	if e.inside == nil {
		e.inside = map[jsonRef]bool{}
	}
	e.inside[ref] = true
	return func() {
		e.depth--
		delete(e.inside, ref)
	}, nil
}

// mayHoldScriptValue reports whether a value of type t can have something of
// grsh's own inside it. Everything else -- a []string, a map[string]int, a
// time.Time -- is encoding/json's to write, which keeps its special cases
// (a []byte is base64, a time is RFC 3339) out of here.
//
// A Go struct from a library is not looked into. No registry function
// returns one that holds a script value.
func mayHoldScriptValue(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.Interface:
		return true
	case reflect.Struct:
		return storeOwnerOf(t) != nil
	case reflect.Pointer:
		return t == structValType || t == pointerType || t == reflect.TypeFor[*Closure]()
	case reflect.Slice, reflect.Array:
		return mayHoldScriptValue(t.Elem())
	case reflect.Map:
		// The key counts too: json's own refusal of a map[P]int would
		// name the minted key type.
		return keyOwnerOf(t.Key()) != nil || mayHoldScriptValue(t.Elem())
	}
	return false
}

var textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()

// jsonKeyType reports whether JSON can spell a map key of type t:
// encoding/json's list, which is strings, integers, and a type that says how
// to write itself.
func jsonKeyType(t reflect.Type) bool {
	switch t.Kind() {
	case reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return true
	}
	return t.Implements(textMarshalerType)
}

// jsonKey is the object key for one map key. The order of the tests is
// encoding/json's: a string is itself even if it could marshal as text, and
// an integer is asked for its text first.
func jsonKey(k reflect.Value) (string, error) {
	if k.Kind() == reflect.String {
		return k.String(), nil
	}
	if tm, ok := k.Interface().(encoding.TextMarshaler); ok {
		if k.Kind() == reflect.Pointer && k.IsNil() {
			return "", nil
		}
		text, err := tm.MarshalText()
		return string(text), err
	}
	if k.CanInt() {
		return strconv.FormatInt(k.Int(), 10), nil
	}
	if k.CanUint() {
		return strconv.FormatUint(k.Uint(), 10), nil
	}
	return "", jsonUnsupported(fmt.Sprintf("map key %v", k))
}

// jsonUnsupported is encoding/json's UnsupportedTypeError, with the type
// named as the script spells it. The real one holds a reflect.Type and
// would print grsh's storage.
func jsonUnsupported(typeName string) error {
	return serr.New("json: unsupported type: " + typeName)
}
