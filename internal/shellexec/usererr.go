package shellexec

import (
	"errors"
	"strings"

	"github.com/rohanthewiz/serr"
)

// userText renders an error for a person at a terminal:
//
//	[loc: ]message[ (key: value, ...)][ — hint]
//
// It replaces serr.StringFromErr at the shell leg's reporting sites. That
// function is the right tool for a log — it prints every attribute,
// including the frame context serr records on each wrap — but at a prompt
// it produced lines like
//
//	grsh: builtin 'cd' cannot be used in a pipeline - Error:
//	  location[shellexec/exec.go:200], function[internal/shellexec.runPipes]
//
// where everything after the dash describes grsh's source code rather
// than the user's command. The full chain is still reachable: errors that
// propagate to main are logged in full under --debug.
//
// What survives is chosen by role, not by an allow-list of every key:
//
//	loc    the script position — leads the line, compiler-style, so an
//	       editor's file:line matcher can jump to it.
//	hint   the "here is the grsh spelling" half of a rejection — trails
//	       the line, because it is the part the reader acts on.
//	others shown in parentheses in the order they were attached. These
//	       are the caller-supplied facts (`got: abc`, `in: heredoc <<EOF`).
//
// internalKeys names the attributes that are bookkeeping for grsh's own
// stages; serr's frame keys never reach us at all (UserFields drops them).
//
// The same key can be attached at more than one wrap level — `in` is
// added both by the {expr} evaluator and by the word expander around it.
// Fields arrive innermost-first, so for `loc` the first one wins (the
// innermost position is the precise one: the fragment's own column, not
// the enclosing statement's line), and for everything else repeats of an
// identical value collapse to one.
func userText(err error) string {
	if err == nil {
		return ""
	}
	se, ok := errors.AsType[*serr.SErr](err)
	if !ok || se == nil {
		return err.Error() // a plain error has no attributes to curate
	}

	msg := err.Error()
	if root := se.GetError(); root != nil {
		msg = root.Error()
	}

	var loc, hint string
	var details []string
	seen := map[string]bool{} // "key\x00value" pairs already rendered

	fields := se.UserFields() // ordered key, value pairs; frame keys removed
	for i := 0; i+1 < len(fields); i += 2 {
		key, val := fields[i], fields[i+1]
		switch {
		case key == "loc":
			if loc == "" {
				loc = val
			}
		case key == "hint":
			if hint == "" {
				hint = val
			}
		case internalKeys[key] || val == "":
			// grsh's own stage bookkeeping, or nothing to show.
		default:
			id := key + "\x00" + val
			if seen[id] {
				continue
			}
			seen[id] = true
			details = append(details, key+": "+val)
		}
	}

	var b strings.Builder
	if loc != "" {
		b.WriteString(loc)
		b.WriteString(": ")
	}
	b.WriteString(msg)
	if len(details) > 0 {
		b.WriteString(" (")
		b.WriteString(strings.Join(details, ", "))
		b.WriteString(")")
	}
	if hint != "" {
		b.WriteString(" — ")
		b.WriteString(hint)
	}
	return b.String()
}

// internalKeys are attributes that describe which part of grsh was
// running rather than anything about the user's input. `op` in particular
// only ever restates the message ("redirect" beside "open x: no such file
// or directory").
var internalKeys = map[string]bool{
	"op":     true,
	"stage":  true,
	"script": true,
	"stack":  true,
}

// UserText is userText for the packages above this one (the builtins
// bound into the Go leg report the same class of user-level failure).
func UserText(err error) string { return userText(err) }
