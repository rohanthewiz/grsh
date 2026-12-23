package repl

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/rohanthewiz/grsh/internal/runner"
)

// promptCommand is a parsed prompt-only command. Exactly one field is set.
type promptCommand struct {
	inspect string   // ?name: the variable to look up
	save    []string // session save: its arguments, at least one
}

// parsePromptCommand recognizes the prompt-only conveniences:
//
//	?name                    inspect a Go variable (type + value)
//	session save [N] file    write this session's input units (or the
//	                         last N units) as a runnable script
//
// It is separate from replCommand because two callers need the answer: the
// loop, to run the command, and the highlighter, to color it. The classifier
// knows neither form and calls both shell, so a highlighter that asked only
// the classifier painted them red, as commands that do not exist (N-081).
// One parser means the color cannot disagree with what Enter does.
//
// src is a whole input unit. `?x` inside a longer one (a block, a pipeline)
// is an ordinary shell word, and is not matched here.
func parsePromptCommand(src string) (cmd promptCommand, ok bool) {
	t := strings.TrimSpace(src)

	if rest, ok := strings.CutPrefix(t, "?"); ok {
		name := strings.TrimSpace(rest)
		// `? weird stuff` is not ours: it falls through to the shell.
		return promptCommand{inspect: name}, isIdentName(name)
	}

	// The prefix test is for the highlighter, which asks on every keystroke:
	// it keeps Fields from splitting a long buffer that cannot match.
	if !strings.HasPrefix(t, "session") {
		return promptCommand{}, false
	}
	fields := strings.Fields(t)
	if len(fields) >= 3 && fields[0] == "session" && fields[1] == "save" {
		return promptCommand{save: fields[2:]}, true
	}
	return promptCommand{}, false
}

// replCommand intercepts the prompt-only conveniences (parsePromptCommand
// lists them) before Eval.
//
// These are REPL affordances, not language: scripts never see them, and
// they are not recorded into unit history. Returns true when handled.
func replCommand(src string, sess *runner.Session, hist *historyStore, outW, errW io.Writer) bool {
	cmd, ok := parsePromptCommand(src)
	switch {
	case !ok:
		return false
	case cmd.save != nil:
		saveSession(cmd.save, hist, outW, errW)
	default:
		if s, ok := sess.Inspect(cmd.inspect); ok {
			fmt.Fprintln(outW, s)
		} else {
			fmt.Fprintf(errW, "grsh: %s is not defined\n", cmd.inspect)
		}
	}
	return true
}

// saveSession writes history units as a runnable grsh script. Interactive
// work and scripts are the same language, so the round-trip is exact.
func saveSession(args []string, hist *historyStore, outW, errW io.Writer) {
	units := hist.SessionUnits()
	path := args[0]
	if n, err := strconv.Atoi(args[0]); err == nil {
		if len(args) < 2 {
			fmt.Fprintln(errW, "grsh: usage: session save [N] file.grsh")
			return
		}
		units = hist.Last(n)
		path = args[1]
	}
	if len(units) == 0 {
		fmt.Fprintln(errW, "grsh: session save: no history units to save")
		return
	}
	if _, err := os.Stat(path); err == nil {
		fmt.Fprintf(errW, "grsh: session save: %s already exists (choose another name)\n", path)
		return
	}
	var b strings.Builder
	b.WriteString("#!/usr/bin/env grsh\n")
	for _, u := range units {
		b.WriteString("\n" + u + "\n")
	}
	if err := os.WriteFile(path, []byte(b.String()), 0755); err != nil {
		fmt.Fprintf(errW, "grsh: session save: %v\n", err)
		return
	}
	fmt.Fprintf(outW, "saved %d unit(s) to %s\n", len(units), path)
}

func isIdentName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || (i > 0 && c >= '0' && c <= '9')
		if !ok {
			return false
		}
	}
	return true
}
