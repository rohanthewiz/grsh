package shellexec

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Glob is glob for the Go side: the glob() builtin uses it, so
// `glob("**/*.go")` and `ls **/*.go` agree on what matches.
func Glob(pattern string) ([]string, error) { return glob(pattern) }

// glob expands a pattern the way the shell does: filepath.Glob for an
// ordinary pattern, and a recursive walk when a path segment is exactly
// `**` (N-026). filepath.Glob has no `**` -- to it the segment is `*`
// twice, one directory level -- so `ls **/*.go` used to find only the
// files one directory down, or pass the pattern through literally when
// there were none.
//
// The semantics are bash's with globstar on, which is also zsh's default:
//
//	**/x     x in this directory or any directory below it
//	a/**/x   x anywhere under a, a itself included
//	a/**     everything under a, recursively (files and directories)
//
// Hidden names are skipped unless the pattern segment itself starts with
// a dot, as `*` skips them. Symlinked directories are listed but not
// descended into, as bash has done since 4.3, so a link cycle cannot
// hang the expansion. A segment that only CONTAINS `**` (`a**b`) is an
// ordinary `*` pattern, as in bash.
func glob(pattern string) ([]string, error) {
	segs := strings.Split(pattern, "/")
	star := false
	for _, s := range segs {
		if s == "**" {
			star = true
			break
		}
	}
	if !star {
		return filepath.Glob(pattern)
	}
	// An absolute pattern walks from the root; the leading empty segment
	// becomes the starting directory.
	root, rest := ".", segs
	if segs[0] == "" {
		root, rest = "/", segs[1:]
	}
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	globWalk(root, rest, root == "/", add)
	sort.Strings(out)
	return out, nil
}

// globWalk matches segs against the tree at dir. abs reports whether the
// paths it produces are absolute; a relative pattern produces relative
// paths (`a/b.go`, not `./a/b.go`), as filepath.Glob does.
func globWalk(dir string, segs []string, abs bool, add func(string)) {
	if len(segs) == 0 {
		return
	}
	join := func(name string) string {
		if dir == "." && !abs {
			return name
		}
		return filepath.Join(dir, name)
	}
	seg, rest := segs[0], segs[1:]
	if seg == "**" {
		// Zero directories: the rest matches right here. A trailing `**`
		// matches nothing at zero depth -- it means "everything below".
		if len(rest) > 0 {
			globWalk(dir, rest, abs, add)
		}
		for _, e := range readDirQuiet(dir) {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := join(e.Name())
			if len(rest) == 0 {
				add(p)
			}
			if e.IsDir() { // DirEntry.IsDir does not follow symlinks
				globWalk(p, segs, abs, add) // `**` again, one level down
			}
		}
		return
	}
	if seg == "" {
		// `a//b` or a trailing slash: stay in place.
		globWalk(dir, rest, abs, add)
		return
	}
	for _, e := range readDirQuiet(dir) {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(seg, ".") {
			continue
		}
		ok, err := filepath.Match(seg, name)
		if err != nil || !ok {
			continue
		}
		p := join(name)
		if len(rest) == 0 {
			add(p)
			continue
		}
		// Descend through a matching directory, following a symlink here:
		// a non-`**` segment names one level, as filepath.Glob would.
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			globWalk(p, rest, abs, add)
		}
	}
}

// readDirQuiet lists dir, or nothing when it cannot be read: an
// unreadable directory is skipped by a glob, not an error.
func readDirQuiet(dir string) []os.DirEntry {
	es, _ := os.ReadDir(dir)
	return es
}
