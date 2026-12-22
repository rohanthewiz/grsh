package stdlibreg

import (
	"bytes"
	"encoding/json"
)

// MarshalJSON encodes a value for json.Marshal and MarshalIndent. The
// interpreter replaces it at init (interp cannot be imported from here), as
// it does TypeName: encoding/json reflects over what it is given, and for a
// script struct that is grsh's own carrier rather than the script's fields
// (N-069). The default is what a Go value needs.
var MarshalJSON = json.Marshal

// The json surface is adapted for scripting: Marshal returns string, and
// Parse replaces Unmarshal (scripts have no pointers to pass).
func init() {
	Register(&Package{Name: "json", Symbols: map[string]any{
		"Marshal": func(v any) (string, error) {
			b, err := MarshalJSON(v)
			return string(b), err
		},
		"MarshalIndent": func(v any) (string, error) {
			// json.MarshalIndent is Marshal followed by Indent. Doing the
			// two steps here is what lets it share MarshalJSON.
			b, err := MarshalJSON(v)
			if err != nil {
				return "", err
			}
			var buf bytes.Buffer
			if err := json.Indent(&buf, b, "", "  "); err != nil {
				return "", err
			}
			return buf.String(), nil
		},
		"Parse": func(s string) (any, error) {
			var v any
			err := json.Unmarshal([]byte(s), &v)
			return v, err
		},
		"Valid": func(s string) bool { return json.Valid([]byte(s)) },
	}})
}
