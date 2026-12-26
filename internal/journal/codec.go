package journal

import (
	"bytes"
	"encoding/gob"
	"errors"
	"reflect"

	"github.com/rohanthewiz/serr"
)

var errorType = reflect.TypeFor[error]()

// encodeValues writes what a function returned, for decodeValues to make
// again from the function's type.
//
// gob and not JSON, because the strings are file contents and file names, and
// those need not be UTF-8. JSON would replace the bytes that are not, without a
// word, and a resumed run would go on with a different file.
//
// An error is kept as its message. That is all a script can get out of one,
// apart from comparing it with another.
func encodeValues(vals []reflect.Value) ([]byte, error) {
	var b bytes.Buffer
	enc := gob.NewEncoder(&b)
	for _, v := range vals {
		if v.Type() == errorType {
			var msgs []string // none for a nil error
			if !v.IsNil() {
				msgs = []string{v.Interface().(error).Error()}
			}
			v = reflect.ValueOf(msgs)
		}
		if err := enc.EncodeValue(v); err != nil {
			return nil, serr.Wrap(err, "op", "record a value", "type", v.Type().String())
		}
	}
	return b.Bytes(), nil
}

// decodeValues is the inverse, for a function of type t.
func decodeValues(t reflect.Type, b []byte) ([]reflect.Value, error) {
	dec := gob.NewDecoder(bytes.NewReader(b))
	out := make([]reflect.Value, t.NumOut())
	for i := range out {
		v := reflect.New(t.Out(i)).Elem()
		if t.Out(i) == errorType {
			var msgs []string
			if err := dec.Decode(&msgs); err != nil {
				return nil, serr.Wrap(err, "op", "read a recorded error")
			}
			if len(msgs) > 0 {
				v.Set(reflect.ValueOf(errors.New(msgs[0])))
			}
		} else if err := dec.DecodeValue(v.Addr()); err != nil {
			return nil, serr.Wrap(err, "op", "read a recorded value", "type", t.Out(i).String())
		}
		out[i] = v
	}
	return out, nil
}
