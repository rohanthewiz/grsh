package stdlibreg

import (
	"reflect"
	"time"
)

func init() {
	Register(&Package{Name: "time", Symbols: map[string]any{
		"Now":         time.Now,
		"Since":       time.Since,
		"Sleep":       time.Sleep,
		"Parse":       time.Parse,
		"Unix":        time.Unix,
		"Nanosecond":  time.Nanosecond,
		"Microsecond": time.Microsecond,
		"Millisecond": time.Millisecond,
		"Second":      time.Second,
		"Minute":      time.Minute,
		"Hour":        time.Hour,
		// A TYPE, registered as its reflect.Type: the interpreter reads a
		// call on one as a conversion, so time.Duration(n) works. It is
		// the first type in the registry; values of it were always
		// reachable (the constants above), but there was no way to make
		// one from a computed number.
		"Duration": reflect.TypeFor[time.Duration](),
		"RFC3339":  time.RFC3339,
		"DateOnly": time.DateOnly,
		"TimeOnly": time.TimeOnly,
		"DateTime": time.DateTime,
	}})
}
