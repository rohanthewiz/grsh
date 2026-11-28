package repl

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/stdlibreg"
)

// goKeywords a user plausibly starts an input line with.
var goKeywords = []string{
	"if", "for", "func", "var", "const", "type", "return",
	"switch", "defer", "import",
}

// completer implements readline.AutoCompleter.
//
//	command position → PATH executables, known idents, Go keywords
//	path-shaped word → directory listing
//	argument         → directory listing plus known idents
type completer struct {
	idents func() []string // live: builtins + user declarations + packages

	// The $PATH scan is cached, and the cache is checked rather than
	// trusted (N-023): it used to be built once per session, so a command
	// installed afterwards was highlighted red and never completed, and
	// `export PATH=...` was ignored. It is rebuilt when $PATH changes or
	// when any directory on it has a new mtime -- installing or removing
	// an executable changes its directory's -- and the mtimes are looked
	// at no more than once per pathRecheck, because the highlighter asks
	// on every display refresh.
	pathMu      sync.Mutex
	pathCmds    []string
	pathEnv     string               // the $PATH the cache was built from
	pathMtimes  map[string]time.Time // per PATH directory, at scan time
	pathChecked time.Time            // when the mtimes were last compared
	// cmdSet is the membership view of pathCmds plus shell builtins,
	// built in the same $PATH scan — the syntax highlighter's known/
	// unknown command check runs on every display refresh.
	cmdSet map[string]bool
}

// pathRecheck bounds how often the PATH directories' mtimes are compared
// with the cache's. A dozen stats is cheap, but not cheap enough to do on
// every keystroke's repaint, and a second is faster than anyone runs a
// newly installed command.
const pathRecheck = time.Second

func newCompleter(idents func() []string) *completer {
	return &completer{idents: idents}
}

// matches returns the word being completed (the run of non-space
// characters before the cursor) and the full-form candidates completing
// it, deduped and sorted. Both editor adapters share this; only the
// insertion shaping differs — chzyer wants the suffix after the typed
// word (Do), reeflective wants whole candidates (completeReef).
func (c *completer) matches(before string) (word string, out []string) {
	word = currentWord(before)
	if word == "" {
		// Nothing typed is nothing to complete -- except after cd, where
		// the directories here are a short, always-useful list.
		if c := cmdOf(before, word); c == "cd" || c == "pushd" {
			return "", dirsOnly(fileCandidates(""))
		}
		return "", nil
	}

	var cands []string
	switch {
	case strings.HasPrefix(word, "$"):
		// $HO<TAB>: the environment, which is what a $NAME in a shell word
		// reads. ${HO<TAB> completes inside the braces too.
		cands = envCandidates(word)
	case cmdOf(before, word) == "cd" || cmdOf(before, word) == "pushd":
		// A directory is the only thing cd can take, so a file in the list
		// is a wrong answer, not a longer one.
		cands = dirsOnly(fileCandidates(word))
	case pathShaped(word):
		cands = fileCandidates(word)
	case selectorShaped(word):
		cands = memberCandidates(word)
	case commandPosition(before, word):
		cands = append(cands, c.commands()...)
		cands = append(cands, shellexec.BuiltinNames()...)
		cands = append(cands, c.idents()...)
		cands = append(cands, goKeywords...)
	default:
		cands = append(cands, fileCandidates(word)...)
		cands = append(cands, c.idents()...)
	}

	seen := map[string]bool{}
	for _, cand := range cands {
		if !strings.HasPrefix(cand, word) || seen[cand] {
			continue
		}
		seen[cand] = true
		out = append(out, cand)
	}
	// All candidates share the word prefix, so full-string order equals
	// the suffix order the chzyer path historically presented.
	sort.Strings(out)
	return word, out
}

func (c *completer) Do(line []rune, pos int) ([][]rune, int) {
	word, matches := c.matches(string(line[:pos]))
	var out [][]rune
	for _, m := range matches {
		suffix := m[len(word):]
		if !strings.HasSuffix(m, "/") {
			suffix += " " // completed words are terminal; directories chain
		}
		out = append(out, []rune(suffix))
	}
	return out, len([]rune(word))
}

// currentWord is the run of non-space characters immediately before the
// cursor, where a backslash-escaped blank is part of the word: after a
// completion inserted `my\ file`, the word is all of it, not `file`.
func currentWord(before string) string {
	for i := len(before) - 1; i >= 0; i-- {
		if before[i] != ' ' && before[i] != '\t' {
			continue
		}
		// Count the backslashes in front of this blank: an odd number
		// escapes it.
		n := 0
		for j := i - 1; j >= 0 && before[j] == '\\'; j-- {
			n++
		}
		if n%2 == 0 {
			return before[i+1:]
		}
	}
	return before
}

// shellEscape backslash-escapes the characters a shell word cannot hold
// bare. A completed filename is inserted into a command line, and `my
// file.txt` inserted as is was two arguments (N-023). grsh's own {expr}
// braces are on the list too: an unescaped `{` in a filename would start
// a Go interpolation.
func shellEscape(name string) string {
	const special = " \t'\"\\$`{}()[]*?&;|<>#!"
	if !strings.ContainsAny(name, special) {
		return name
	}
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		if strings.IndexByte(special, name[i]) >= 0 {
			b.WriteByte('\\')
		}
		b.WriteByte(name[i])
	}
	return b.String()
}

// shellUnescape undoes shellEscape (and any backslash escape the user
// typed), for looking a typed word up on disk.
func shellUnescape(word string) string {
	if !strings.Contains(word, "\\") {
		return word
	}
	var b strings.Builder
	for i := 0; i < len(word); i++ {
		if word[i] == '\\' && i+1 < len(word) {
			i++
		}
		b.WriteByte(word[i])
	}
	return b.String()
}

// cmdOf returns the command word of the simple command the cursor is in,
// or "" when word is itself in command position.
func cmdOf(before, word string) string {
	if commandPosition(before, word) {
		return ""
	}
	rest := before[:len(before)-len(word)]
	for _, op := range []string{"|", "&&", "||", ";", "$("} {
		if i := strings.LastIndex(rest, op); i >= 0 {
			rest = rest[i+len(op):]
		}
	}
	f := strings.Fields(rest)
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

func dirsOnly(cands []string) []string {
	out := cands[:0]
	for _, c := range cands {
		if strings.HasSuffix(c, "/") {
			out = append(out, c)
		}
	}
	return out
}

// envCandidates completes $NAME (or ${NAME) from the environment.
func envCandidates(word string) []string {
	lead := "$"
	if strings.HasPrefix(word, "${") {
		lead = "${"
	}
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "" {
			continue
		}
		c := lead + name
		if lead == "${" {
			c += "}"
		}
		out = append(out, c)
	}
	return out
}

func pathShaped(word string) bool {
	return strings.ContainsRune(word, '/') ||
		strings.HasPrefix(word, ".") || strings.HasPrefix(word, "~")
}

// selectorShaped reports whether word is pkg.Partial for a registered
// package — `fmt.Pr` completes to fmt.Print/Printf/... . Checked before
// commandPosition: a selector at the start of a line is Go, not a command.
func selectorShaped(word string) bool {
	pkg, _, ok := strings.Cut(word, ".")
	return ok && stdlibreg.Has(pkg)
}

// memberCandidates returns pkg.Member forms for every member of word's
// package (prefix filtering happens in Do, like every other source).
func memberCandidates(word string) []string {
	pkg, _, _ := strings.Cut(word, ".")
	members := stdlibreg.Members(pkg)
	out := make([]string, 0, len(members))
	for _, m := range members {
		out = append(out, pkg+"."+m)
	}
	return out
}

// commandPosition reports whether word starts an input line or follows a
// pipe/logical operator — the places a command name goes.
func commandPosition(before, word string) bool {
	rest := strings.TrimSpace(before[:len(before)-len(word)])
	if rest == "" {
		return true
	}
	for _, op := range []string{"|", "&&", "||", ";", "$("} {
		if strings.HasSuffix(rest, op) {
			return true
		}
	}
	return false
}

// fileCandidates lists directory entries matching the word's base prefix.
// A leading ~ is expanded for the lookup but kept in the returned form.
// Directories complete with a trailing slash.
//
// The typed word may hold backslash escapes (it is a shell word); it is
// unescaped to look up, and each name is escaped on the way back, so the
// candidate inserted is a single shell word whatever the filename holds.
func fileCandidates(word string) []string {
	lookup := shellUnescape(word)
	if strings.HasPrefix(word, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			lookup = home + lookup[1:]
		}
	}
	dir, prefix := filepath.Split(lookup)
	scanDir := dir
	if scanDir == "" {
		scanDir = "."
	}
	entries, err := os.ReadDir(scanDir)
	if err != nil {
		return nil
	}
	// The directory part as the user TYPED it -- escapes, ~ and all --
	// is everything up to the last '/' (an escaped one is not possible:
	// a filename cannot contain '/').
	typedDir := word[:strings.LastIndexByte(word, '/')+1]
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if prefix == "" && strings.HasPrefix(name, ".") {
			continue // hidden files only when explicitly asked for
		}
		cand := typedDir + shellEscape(name)
		// os.DirEntry.IsDir does not follow a symlink, which would list
		// a link to a directory as a file; Stat does.
		if e.IsDir() || (e.Type()&os.ModeSymlink != 0 && isDir(filepath.Join(scanDir, name))) {
			cand += "/"
		}
		out = append(out, cand)
	}
	return out
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// commands returns the executable names on $PATH, rescanning when the
// cached scan is stale (see the completer struct).
func (c *completer) commands() []string {
	c.pathMu.Lock()
	defer c.pathMu.Unlock()
	if c.pathStale() {
		c.scanPath()
	}
	return c.pathCmds
}

// pathStale reports whether the PATH scan must be redone. Called with
// pathMu held.
func (c *completer) pathStale() bool {
	env := os.Getenv("PATH")
	if c.cmdSet == nil || env != c.pathEnv {
		return true
	}
	now := time.Now()
	if now.Sub(c.pathChecked) < pathRecheck {
		return false
	}
	c.pathChecked = now
	for dir, was := range c.pathMtimes {
		fi, err := os.Stat(dir)
		var mt time.Time
		if err == nil {
			mt = fi.ModTime()
		}
		if !mt.Equal(was) {
			return true
		}
	}
	return false
}

// scanPath rebuilds the cache from $PATH. Called with pathMu held.
func (c *completer) scanPath() {
	env := os.Getenv("PATH")
	c.pathEnv, c.pathChecked = env, time.Now()
	c.pathMtimes = map[string]time.Time{}
	c.pathCmds = nil
	{
		seen := map[string]bool{}
		for _, dir := range filepath.SplitList(env) {
			// The mtime is read BEFORE the listing, so an install racing
			// the scan leaves a mtime newer than the one recorded and is
			// picked up on the next check rather than missed for good.
			var mt time.Time
			if fi, err := os.Stat(dir); err == nil {
				mt = fi.ModTime()
			}
			c.pathMtimes[dir] = mt
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				name := e.Name()
				if seen[name] {
					continue
				}
				info, err := e.Info()
				if err != nil || info.IsDir() || info.Mode()&0111 == 0 {
					continue
				}
				seen[name] = true
				c.pathCmds = append(c.pathCmds, name)
			}
		}
		for _, b := range shellexec.BuiltinNames() {
			seen[b] = true
		}
		c.cmdSet = seen
	}
}

// knownCommand reports whether name would resolve at a command position:
// a shell builtin, a $PATH executable, or an explicit path (contains '/')
// to an executable file. Aliases are the session's business — the caller
// checks those separately.
func (c *completer) knownCommand(name string) bool {
	if strings.ContainsRune(name, '/') {
		lookup := name
		if strings.HasPrefix(name, "~") {
			if home, err := os.UserHomeDir(); err == nil {
				lookup = home + name[1:]
			}
		}
		info, err := os.Stat(lookup)
		return err == nil && !info.IsDir() && info.Mode()&0111 != 0
	}
	c.commands() // ensure the $PATH scan is current
	c.pathMu.Lock()
	defer c.pathMu.Unlock()
	return c.cmdSet[name]
}
