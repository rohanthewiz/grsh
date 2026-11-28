package shellexec

import "strings"

// bashHints maps a command that bash has and grsh deliberately does not
// to the grsh way of saying it. "command not found" is TRUE for every one
// of these and useless for all of them: the person typing `local x=1`
// knows what they meant, and what they need to hear is the spelling grsh
// uses (N-002). Each name here is a bash builtin or keyword, so no real
// program on $PATH is shadowed -- the hint is only ever added after the
// lookup has already failed.
var bashHints = map[string]string{
	"local":    `variables are Go: x := 1 declares one in the current block`,
	"declare":  `variables are Go: x := 1, or var x int`,
	"typeset":  `variables are Go: x := 1, or var x int`,
	"readonly": `variables are Go; there is no read-only form`,
	"function": `functions are Go: func name(args) { ... }`,
	"set":      `set -e is errexit(true), set -o pipefail is pipefail(true); set -x is not supported yet`,
	"shopt":    `grsh has no shell options beyond errexit(true) and pipefail(true)`,
	"eval":     `there is no eval; sh("cmd args") runs a command line built at runtime`,
	"trap":     `there is no trap; in Go code, defer runs on the way out of a function or the script`,
	"exec":     `exec is not supported yet`,
	"let":      `arithmetic is Go: x := 1 + 2, or {1 + 2} in a command`,
	"then":     `if is Go's: if cond { ... } (no "then" or "fi")`,
	"fi":       `if is Go's: if cond { ... } (no "then" or "fi")`,
	"elif":     `if is Go's: if a { ... } else if b { ... }`,
	"do":       `loops are Go's: for _, x := range xs { ... } (no "do" or "done")`,
	"done":     `loops are Go's: for _, x := range xs { ... } (no "do" or "done")`,
	"while":    `loops are Go's: for cond { ... }`,
	"until":    `loops are Go's: for !cond { ... }`,
	"esac":     `case is Go's switch: switch x { case "a": ... }`,
	"[[":       `use test or [ for file and string checks, or a Go condition: if exists("f") { ... }`,
}

// notFoundText is the "command not found" message for name, with the
// grsh spelling appended when name is a bash habit. name may be a whole
// command line (the embedded runner passes the joined argv), so the
// command word is its first field.
func notFoundText(name string) string {
	msg := name + ": command not found"
	word := name
	if f := strings.Fields(name); len(f) > 0 {
		word = f[0]
	}
	if h, ok := bashHints[word]; ok {
		msg += " — " + h
	}
	return msg
}
