package runner

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/rohanthewiz/grsh/internal/shellparse"
)

// sourcedFiles returns the function a classifier uses to look ahead into the
// files a script sources (Classifier.Sourced). It covers one unit of input.
//
// It runs before the script does, so it can only follow a path that is plain
// from the line: text, `~`, and $VARIABLES that are already set. For
// `source {dir}/lib.grsh`, or a file that the script writes or changes
// directory to reach, nothing is declared. The names then work only where a
// line is Go by its shape, as in `x := f()` and `echo {f()}`.
//
// Each file is read once. That is enough, as its names stay declared, and it
// is what ends a pair of files that source each other.
func (s *Session) sourcedFiles() func(line string) []string {
	seen := map[string]bool{}
	return func(line string) []string {
		// Nearly every shell line stops here, without being parsed twice.
		if !strings.Contains(line, "source") && !strings.Contains(line, ". ") {
			return nil
		}
		list, err := shellparse.Parse(line)
		if err != nil {
			return nil // the transform reports it
		}
		var srcs []string
		for _, item := range list.Items {
			for _, pipe := range item.Pipes {
				for _, cmd := range pipe.Cmds {
					path := sourcedPath(cmd.Words)
					if path == "" || seen[path] {
						continue
					}
					seen[path] = true
					if s.journal != nil {
						if b, ok := s.journal.Copy(path); ok {
							srcs = append(srcs, string(b))
							continue
						}
					}
					// Regular files only: reading a pipe or a terminal
					// would wait, and take what `source` is to read.
					if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
						continue
					}
					if b, err := os.ReadFile(path); err == nil {
						srcs = append(srcs, string(b))
					}
				}
			}
		}
		return srcs
	}
}

// sourcedPath returns the path in `source path` or `. path`, or "" when words
// is another command or the path is not known yet.
func sourcedPath(words []*shellparse.Word) string {
	if len(words) < 2 || len(words[0].Segs) != 1 {
		return ""
	}
	if cmd, ok := words[0].Segs[0].(shellparse.Lit); !ok || cmd.Text != "source" && cmd.Text != "." {
		return ""
	}
	var path strings.Builder
	for i, seg := range words[1].Segs {
		switch seg := seg.(type) {
		case shellparse.Lit:
			text := seg.Text
			if rest, ok := strings.CutPrefix(text, "~/"); ok && i == 0 && !seg.Quoted {
				home, err := os.UserHomeDir()
				if err != nil {
					return ""
				}
				text = home + "/" + rest
			}
			path.WriteString(text)
		case shellparse.EnvVar:
			val, ok := os.LookupEnv(seg.Name)
			if !ok {
				return "" // includes $1 and its like
			}
			path.WriteString(val)
		default:
			return ""
		}
	}
	return filepath.Clean(path.String())
}
