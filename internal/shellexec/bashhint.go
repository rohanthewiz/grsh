package shellexec

import (
	"fmt"
	"strings"
)

// bashHints maps a command that bash has and grsh deliberately does not
// to the grsh way of saying it. "command not found" is TRUE for every one
// of these and useless for all of them: the person typing `local x=1`
// knows what they meant, and what they need to hear is the spelling grsh
// uses (N-002). Each name here is a bash builtin or keyword, so no real
// program on $PATH is shadowed -- the hint is only ever added after the
// lookup has already failed. The one exception is in refusedNames below.
var bashHints = map[string]string{
	"read":     `reading a line is Go: line, err := readLine("prompt: "); a command's output is x := $(cmd)`,
	"local":    `variables are Go: x := 1 declares one in the current block`,
	"declare":  `variables are Go: x := 1, or var x int`,
	"typeset":  `variables are Go: x := 1, or var x int`,
	"readonly": `variables are Go; there is no read-only form`,
	"function": `functions are Go: func name(args) { ... }`,
	"set":      `set -e is errexit(true), set -o pipefail is pipefail(true); set -x is not supported yet`,
	"shopt":    `grsh has no shell options beyond errexit(true) and pipefail(true)`,
	"eval":     `there is no eval; sh("cmd args") runs a command line built at runtime`,
	"trap":     `there is no trap; in Go code, defer runs on the way out of a function or the script`,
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

// BashHint returns the grsh way of saying a bash builtin or keyword that
// grsh does not have, and whether name is one.
func BashHint(name string) (string, bool) {
	h, ok := bashHints[name]
	return h, ok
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

// refusedNames are the bash habits refused BEFORE the $PATH lookup,
// because the lookup would succeed and run something that cannot do
// what was meant.
//
// `read` is the one (N-059). macOS ships /usr/bin/read, a /bin/sh
// wrapper around sh's own builtin. Run from grsh it reads a line into a
// variable of a child sh that exits at once: the line is consumed from
// stdin and dropped, with status 0, and `{x}` afterwards is undefined.
// It fails silently, which is the worst way to fail, so `read` is
// refused by name with the grsh spelling, whatever $PATH holds.
// `command read` still reaches the program, as `command` always skips
// grsh's own handling; its one working use is a pause.
var refusedNames = map[string]bool{"read": true}

// isRefused reports whether name is refused before the $PATH lookup.
func isRefused(name string) bool { return refusedNames[name] }

// refuseCommand reports a refused name with its grsh spelling and
// returns command-not-found's status, 127. The status matches the other
// bash habits, so a script that tests it treats `read` the way it treats
// `local`. The wording does not say "not found": on macOS the program
// is there, and `command read` would run it.
func refuseCommand(stdio Stdio, name string) (int, error) {
	fmt.Fprintf(stdio.Err, "grsh: %s: not a grsh command — %s\n", name, bashHints[name])
	return 127, nil
}
