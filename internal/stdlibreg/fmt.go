package stdlibreg

import (
	"fmt"
	"io"
)

func init() {
	Register(&Package{
		Name: "fmt",
		Symbols: map[string]any{
			// The formatting functions go through withTypeNames, so %T
			// names the script's types (see fmt_typename.go).
			"Sprintf": func(format string, a ...any) string {
				format, a = withTypeNames(format, a)
				return fmt.Sprintf(format, a...)
			},
			"Sprint":   fmt.Sprint,
			"Sprintln": fmt.Sprintln,
			"Errorf": func(format string, a ...any) error {
				format, a = withTypeNames(format, a)
				return fmt.Errorf(format, a...)
			},
			"Fprintln": fmt.Fprintln,
			"Fprintf": func(w io.Writer, format string, a ...any) (int, error) {
				format, a = withTypeNames(format, a)
				return fmt.Fprintf(w, format, a...)
			},
			"Fprint": fmt.Fprint,
		},
		Bound: map[string]func(stdout, stderr io.Writer) any{
			"Println": func(out, _ io.Writer) any {
				return func(a ...any) (int, error) { return fmt.Fprintln(out, a...) }
			},
			"Print": func(out, _ io.Writer) any {
				return func(a ...any) (int, error) { return fmt.Fprint(out, a...) }
			},
			"Printf": func(out, _ io.Writer) any {
				return func(format string, a ...any) (int, error) {
					format, a = withTypeNames(format, a)
					return fmt.Fprintf(out, format, a...)
				}
			},
		},
	})
}
