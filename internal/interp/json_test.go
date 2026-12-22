package interp

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// json.Marshal of script values (json.go, N-069).

// Each case is a script value beside the Go value it stands for, and the
// expectation is what encoding/json writes for the Go one. Nobody's reading
// of the format is involved.
func TestMarshalMatchesGo(t *testing.T) {
	type Inner struct{ A int }
	type P struct {
		Name string
		age  int
		In   Inner
		Tags []string
		Ins  []Inner
		M    map[string]Inner
		Next *P
		Any  any
		Arr  [2]Inner
	}
	const decl = `
type Inner struct{ A int }
type P struct {
	Name string
	age  int
	In   Inner
	Tags []string
	Ins  []Inner
	M    map[string]Inner
	Next *P
	Any  any
	Arr  [2]Inner
}
`
	full := P{
		Name: `a<b & "c"` + "\n", age: 3, In: Inner{1}, Tags: []string{"x", "é"},
		Ins: []Inner{{2}, {3}}, M: map[string]Inner{"z": {4}, "b": {5}},
		Any: map[string]any{"in": Inner{6}, "list": []any{Inner{7}, nil, 1.5, true}},
		Arr: [2]Inner{{8}, {9}},
	}
	full.Next = &P{Name: "next"}
	const fullSrc = `
	p := P{
		Name: "a<b & \"c\"\n", age: 3, In: Inner{1}, Tags: []string{"x", "é"},
		Ins: []Inner{{2}, {3}}, M: map[string]Inner{"z": {4}, "b": {5}},
		Any: map[string]any{"in": Inner{6}, "list": []any{Inner{7}, nil, 1.5, true}},
		Arr: [2]Inner{{8}, {9}},
	}
	p.Next = &P{Name: "next"}
`
	type empty struct{ a int }

	for _, c := range []struct {
		name, src, expr string
		want            any
	}{
		{"zero struct", "", `P{}`, P{}},
		{"every kind of field", fullSrc, `p`, full},
		{"pointer to a struct", fullSrc, `&p`, &full},
		{"slice of structs", "", `[]Inner{{1}, {2}}`, []Inner{{1}, {2}}},
		{"empty slice of structs", "", `[]Inner{}`, []Inner{}},
		{"nil slice of structs", "var xs []Inner\n", `xs`, []Inner(nil)},
		{"slice of slices of structs", "", `[][]Inner{{{1}}, {}}`, [][]Inner{{{1}}, {}}},
		{"array of structs", "", `[2]Inner{{1}, {2}}`, [2]Inner{{1}, {2}}},
		{"slice of pointers", "", `[]*Inner{&Inner{1}, nil}`, []*Inner{{1}, nil}},
		{"nil pointer", "var np *Inner\n", `np`, (*Inner)(nil)},
		{"map of structs", "", `map[string]Inner{"b": {1}, "a": {2}}`, map[string]Inner{"b": {1}, "a": {2}}},
		{"nil map of structs", "var m map[string]Inner\n", `m`, map[string]Inner(nil)},
		{"integer keys sort as text", "", `map[int]Inner{9: {1}, 10: {2}, -1: {3}}`, map[int]Inner{9: {1}, 10: {2}, -1: {3}}},
		{"keys that need quoting", "", `map[string]any{"a\"b": Inner{1}, "<": 1}`, map[string]any{`a"b`: Inner{1}, "<": 1}},
		{"no exported field", "type e struct{ a int }\n", `e{1}`, empty{1}},
		{"anonymous struct", "", `struct{ A int; B []Inner }{1, []Inner{{2}}}`, struct {
			A int
			B []Inner
		}{1, []Inner{{2}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			wantB, err := json.Marshal(c.want)
			if err != nil {
				t.Fatal(err)
			}
			wantIndent, err := json.MarshalIndent(c.want, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			for fn, want := range map[string]string{"json.Marshal": string(wantB), "json.MarshalIndent": string(wantIndent)} {
				got := mustEval(t, decl+c.src+"fmt.Print("+fn+"("+c.expr+"))")
				if got != want {
					t.Errorf("%s:\n got %s\nwant %s", fn, got, want)
				}
			}
		})
	}
}

// A value with nothing of grsh's in it must come out exactly as
// encoding/json writes it, whether the encoder hands it over whole or walks
// it because an `any` inside could have held a struct.
func TestMarshalLeavesGoValuesToJSON(t *testing.T) {
	for _, v := range []any{
		nil, 1, int64(1) << 60, 1.5, 1e21, 1e-7, "a<b>&\u2028\xff", true, 'x',
		[]byte("bytes are base64"), []any{[]byte("inside too"), nil},
		[]any(nil), []any{}, map[string]any(nil), map[string]any{},
		map[string]any{"b": 1, "a": []any{1, "2", map[string]any{"c": nil}}, "": 0},
		map[int8]any{-1: 1, 10: 2, 9: 3}, map[uint]any{10: 1, 9: 2},
		map[time.Duration]any{time.Second: 1},
		time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), []any{time.Second},
		[3]any{1, "x"}, []error{nil}, [][]any{{1}, nil},
	} {
		want, werr := json.Marshal(v)
		got, err := marshalJSON(v)
		if (err == nil) != (werr == nil) {
			t.Errorf("%#v: error %v, json's is %v", v, err, werr)
		}
		if string(got) != string(want) {
			t.Errorf("%#v:\n got %s\nwant %s", v, got, want)
		}
	}
}

// What cannot be written says so, in the script's own type names, and a
// value that contains itself is an error rather than a dead process.
func TestMarshalRefusals(t *testing.T) {
	const decl = `
type P struct{ X int }
type Node struct {
	V    any
	Next *Node
}
`
	for _, c := range []struct{ name, src, want string }{
		{"struct keys", `json.Marshal(map[P]int{P{1}: 2})`, "json: unsupported type: map[P]int"},
		{"any keys", `json.Marshal(map[any]int{1: 2})`, "json: unsupported type: map[interface {}]int"},
		{"a func", `json.Marshal(func() {})`, "json: unsupported type: func"},
		{"a func in a field", `json.Marshal(Node{V: func() {}})`, "json: unsupported type: func"},
		{"a cycle of pointers to structs", "n := Node{}\nn.Next = &n\njson.Marshal(n)", "encountered a cycle via"},
		{"a cycle through a map", "m := map[string]any{}\nm[\"m\"] = m\njson.Marshal(m)", "encountered a cycle via"},
		{"a cycle through a slice", "xs := []any{1}\nxs[0] = xs\njson.Marshal(xs)", "encountered a cycle via"},
		{"a cycle of pointers alone", "var p any\np = &p\njson.Marshal(p)", "encountered a cycle via"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := eval(t, decl+c.src, nil)
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("error %q does not contain %q", err, c.want)
			}
			if strings.Contains(err.Error(), "interp.") {
				t.Errorf("error %q names one of grsh's own types", err)
			}
		})
	}
}

// Deep is not the same as circular: a list longer than the depth at which
// the encoder starts keeping track still encodes, and so does one value
// appearing many times over side by side.
func TestMarshalDeepAndSharedValues(t *testing.T) {
	const src = `
type Node struct {
	V    int
	Next *Node
}
var head *Node
for i := 0; i < 3000; i++ {
	head = &Node{V: i, Next: head}
}
shared := &Node{V: 7}
a := json.Marshal(head)
b := json.Marshal([]any{head, head, shared, shared})
fmt.Println(a)
fmt.Println(b)
`
	type Node struct {
		V    int
		Next *Node
	}
	var head *Node
	for i := range 3000 {
		head = &Node{i, head}
	}
	shared := &Node{V: 7}
	a, _ := json.Marshal(head)
	b, _ := json.Marshal([]any{head, head, shared, shared})
	// Not printed on failure: each is tens of kilobytes.
	if want := string(a) + "\n" + string(b) + "\n"; mustEval(t, src) != want {
		t.Error("a 3000-deep list does not encode as it does in Go")
	}
}

// Struct tags (N-075), against encoding/json again: the same declaration, in
// the script and in Go, with zero values and with values.
func TestMarshalTagsMatchGo(t *testing.T) {
	type In struct {
		A int
		b any
	}
	type T struct {
		Name    string         `json:"name"`
		Keep    string         `json:",omitempty"`
		Skip    string         `json:"-"`
		Dash    int            `json:"-,"`
		Other   int            `db:"other_col"`
		Both    int            `db:"x" json:"both,omitempty"`
		Quoted  int            `json:"quoted,string"`
		QuotedS string         `json:",string"`
		QuotedP *int           `json:",string"`
		NotQ    []int          `json:",string"`
		List    []string       `json:"list,omitempty"`
		M       map[string]int `json:"m,omitempty"`
		P       *In            `json:"p,omitempty"`
		AnyE    any            `json:"any_e,omitempty"`
		AnyZ    any            `json:"any_z,omitzero"`
		InE     In             `json:"in_e,omitempty"`
		InZ     In             `json:"in_z,omitzero"`
		ArrZ    [2]In          `json:"arr_z,omitzero"`
		When    time.Time      `json:"when,omitzero"`
		ListZ   []string       `json:"list_z,omitzero"`
		Odd     int            `json:"a<b"`
		Bad     int            `json:"a\\b"`
		Takes   int            `json:"Taken"`
		Taken   int
		Unknown int `json:"unknown,whatever"`
	}
	// The script's declaration is this file's, so the two cannot differ.
	src, err := os.ReadFile("json_test.go")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(src), "func TestMarshalTagsMatchGo(t *testing.T) {\n")
	decl, _, ok := strings.Cut(after, "\t// The script's declaration is")
	if !ok || !strings.Contains(decl, "omitzero") {
		t.Fatal("the declarations are not where this test looks for them")
	}

	seven, zero := 7, 0
	full := T{
		Name: "n", Keep: "k", Skip: "s", Dash: 1, Other: 2, Both: 3, Quoted: 4,
		QuotedS: `q"<`, QuotedP: &seven, NotQ: []int{5}, List: []string{"l"}, M: map[string]int{"a": 1},
		P: &In{}, AnyE: 0, AnyZ: 0, InE: In{A: 1}, InZ: In{b: 0}, ArrZ: [2]In{{}, {A: 1}},
		When: time.Unix(0, 0).UTC(), ListZ: []string{}, Odd: 6, Bad: 7,
		Takes: 11, Taken: 12, Unknown: 15,
	}
	for _, c := range []struct {
		name, src string
		want      any
	}{
		{"zero", `T{}`, T{}},
		{"empty but not nil", `T{List: []string{}, M: map[string]int{}, QuotedP: new(int), AnyE: ""}`,
			T{List: []string{}, M: map[string]int{}, QuotedP: &zero, AnyE: ""}},
		{"full", `T{
	Name: "n", Keep: "k", Skip: "s", Dash: 1, Other: 2, Both: 3, Quoted: 4,
	QuotedS: "q\"<", QuotedP: &seven, NotQ: []int{5}, List: []string{"l"}, M: map[string]int{"a": 1},
	P: &In{}, AnyE: 0, AnyZ: 0, InE: In{A: 1}, InZ: In{b: 0}, ArrZ: [2]In{{}, {A: 1}},
	When: time.Unix(0, 0).UTC(), ListZ: []string{}, Odd: 6, Bad: 7,
	Takes: 11, Taken: 12, Unknown: 15,
}`, full},
	} {
		t.Run(c.name, func(t *testing.T) {
			want, err := json.Marshal(c.want)
			if err != nil {
				t.Fatal(err)
			}
			if got := mustEval(t, decl+"\nseven := 7\n_ = seven\nfmt.Print(json.Marshal("+c.src+"))"); got != string(want) {
				t.Errorf("\n got %s\nwant %s", got, want)
			}
		})
	}
}

// Tags that are mistakes, which vet would report in a Go declaration: the Go
// type is put together with reflect instead, and encoding/json still decides.
func TestMarshalMistakenTagsMatchGo(t *testing.T) {
	fields := []struct{ name, tag string }{
		{"A", `json:"dup"`}, {"B", `json:"dup"`}, // both dropped
		{"C", `json: "space"`}, {"D", `json:"open`}, {"E", `json`}, // not tags at all
		{"f", `json:"f"`},                               // unexported all the same
		{"G", `json:"H"`}, {"H", ``}, {"I", `json:"H"`}, // two tags against a name
	}
	var decl strings.Builder
	var goFields []reflect.StructField
	decl.WriteString("type T struct {\n")
	for _, f := range fields {
		decl.WriteString("\t" + f.name + " int `" + f.tag + "`\n")
		sf := reflect.StructField{Name: f.name, Type: reflect.TypeFor[int](), Tag: reflect.StructTag(f.tag)}
		if f.name == "f" {
			sf.PkgPath = "interp"
		}
		goFields = append(goFields, sf)
	}
	decl.WriteString("}\n")
	want, err := json.Marshal(reflect.Zero(reflect.StructOf(goFields)).Interface())
	if err != nil {
		t.Fatal(err)
	}
	if got := mustEval(t, decl.String()+"fmt.Print(json.Marshal(T{}))"); got != string(want) {
		t.Errorf("\n got %s\nwant %s", got, want)
	}
}

// A tag is part of a type. One shape is one type (N-008), so without that a
// struct declared again with other tags would keep the first one's.
func TestTagsArePartOfTheType(t *testing.T) {
	got := mustEval(t, "if true {\n\ttype P struct{ X int `json:\"one\"` }\n\tfmt.Println(json.Marshal([]P{{1}}))\n}\n"+
		"if true {\n\ttype P struct{ X int `json:\"two\"` }\n\tfmt.Println(json.Marshal([]P{{1}}))\n}\n"+
		"a := struct{ X int `json:\"a\"` }{1}\nb := struct{ X int }{1}\n"+
		"fmt.Println(json.Marshal(a), json.Marshal(b))\nfmt.Println(a)")
	want := `[{"one":1}]
[{"two":1}]
{"a":1} {"X":1}
struct{X int ` + "`json:\"a\"`" + `}{X: 1}
`
	if got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
	// A minted storage type's name holds the tag. Messages still say P.
	_, err := eval(t, "type P struct{ X int `json:\"x\"` }\nxs := []P{}\nxs = append(xs, 1)", nil)
	if err == nil || !strings.Contains(err.Error(), "(int) as P") {
		t.Errorf("error %v, want it to name P", err)
	}
}
