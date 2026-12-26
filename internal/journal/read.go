package journal

import (
	"cmp"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rohanthewiz/bytdb"
	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// Run is a recorded run as it is read back.
type Run struct {
	ID     string
	Script string
	Args   []string
	Cwd    string
	State  string // one of the outcomes, or one of the states below
	Status int    // what grsh exited with; meaningful once the run is over
	Error  string // the Go error it ended by, if it did
	// Stopped is why the recording ended before the run did, or "".
	Stopped string
	Started time.Time
	Ended   time.Time // zero for a run with no end
	Events  []Event
}

// The states of a run that has not written down how it ended.
const (
	stateRunning = "running" // somebody has its lock
	stateCrashed = "crashed" // nobody has: kill -9, or a power cut
	stateExec    = "exec"    // the script's last command was `exec`, and took over
	stateUnknown = "unknown" // the recording had stopped, and the end is missing too
)

// Event is one row of a run.
type Event struct {
	Seq         int64
	Kind        string
	Loc         shellexec.Loc
	Text        string
	Fingerprint string
	Cwd         string
	Started     time.Time
	Ended       time.Time // zero if it never ended
	Status      int
	Out         []byte
}

// Command reports whether the event is something the script did, and not a
// value that it read.
func (e *Event) Command() bool { return e.Kind != string(kindObserve) }

// runIDs lists the runs under root, newest first.
//
// The names begin with the time, to the second. Runs of the same second are
// told apart by when their lock was made, since `runs show` without a name has
// to mean the last one. The time in the name still comes first: it survives
// copying the directory to another machine, and the file's does not.
func runIDs(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil // nothing has been recorded yet
	}
	if err != nil {
		return nil, serr.Wrap(err, "op", "list the runs")
	}
	var ids []string
	made := map[string]time.Time{}
	for _, e := range entries {
		// By the lock that every run has, so that anything else somebody puts
		// in the directory is neither listed nor, later, removed.
		if fi, err := os.Stat(filepath.Join(root, e.Name(), lockFile)); err == nil && e.IsDir() {
			ids = append(ids, e.Name())
			made[e.Name()] = fi.ModTime() // nothing ever writes to it
		}
	}
	second := func(id string) string { return id[:min(len(id), len(idTime))] }
	slices.SortFunc(ids, func(a, b string) int {
		return cmp.Or(strings.Compare(second(b), second(a)), made[b].Compare(made[a]), strings.Compare(b, a))
	})
	return ids, nil
}

// alive reports whether the run's process is still there, which is whether
// anybody has the lock.
func alive(dir string) bool {
	f, err := lockRun(dir, syscall.LOCK_SH|syscall.LOCK_NB)
	if err != nil {
		return true // and if the lock cannot be read, hands off
	}
	f.Close()
	return false
}

// readRun reads a run, whatever state it is in, and changes nothing in it.
//
// It works on a copy of the database, always. For a run that is going on that
// is a must (see store.go). For the others it saves a set of rules about who
// may open what: two `grsh runs` at once, or one during a resume.
func readRun(root, id string) (*Run, error) {
	dir := filepath.Join(root, id)
	r := &Run{ID: id, State: stateCrashed}
	// The lock first and the copy after it. A run that ends in between is
	// shown with its end, which is true by then.
	if alive(dir) {
		r.State = stateRunning
	}
	tmp, err := os.MkdirTemp("", "grsh-runs-") // 0700
	if err != nil {
		return nil, serr.Wrap(err, "op", "copy the journal")
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, dbFile)
	if err := copyFile(filepath.Join(dir, dbFile), path); err != nil {
		if os.IsNotExist(err) {
			return r, nil // it is only just starting, or never got to
		}
		return nil, serr.Wrap(err, "op", "copy the journal", "run", id)
	}
	db, err := bytdb.Open(path, bytdb.WithSyncNever())
	if err != nil {
		return nil, serr.Wrap(err, "op", "read the journal", "run", id)
	}
	defer db.Close()
	tables := db.Tables()
	if slices.Contains(tables, runTable) {
		if err := r.readFacts(db); err != nil {
			return nil, err
		}
	}
	if slices.Contains(tables, eventsTable) {
		if err := r.readEvents(db, dir); err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(filepath.Join(dir, wholeFile)); os.IsNotExist(err) {
		r.Stopped = cmp.Or(r.Stopped, "the journal could not be written")
		if r.State == stateCrashed {
			r.State = stateUnknown
		}
	}
	if n := len(r.Events); r.State == stateCrashed && n > 0 {
		if last := r.Events[n-1]; last.Kind == string(kindExec) && last.Ended.IsZero() {
			r.State = stateExec
		}
	}
	return r, nil
}

func (r *Run) readFacts(db *bytdb.Engine) error {
	facts := map[string]string{}
	for row, err := range db.Scan(runTable) {
		if err != nil {
			return serr.Wrap(err, "op", "read the journal", "run", r.ID)
		}
		k, _ := row.Col("key").(string)
		facts[k], _ = row.Col("value").(string)
	}
	r.Script, r.Cwd, r.Error, r.Stopped = facts["script"], facts["cwd"], facts["error"], facts["stopped"]
	_ = json.Unmarshal([]byte(facts["args"]), &r.Args) // for show; none is no reason to fail
	r.Status, _ = strconv.Atoi(facts["status"])
	r.Started, r.Ended = microTime(facts["started"]), microTime(facts["ended"])
	if o := facts["outcome"]; o != "" {
		r.State = o
	}
	return nil
}

func microTime(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMicro(n)
}

func (r *Run) readEvents(db *bytdb.Engine, dir string) error {
	for row, err := range db.Scan(eventsTable) { // in order of seq, the key
		if err != nil {
			return serr.Wrap(err, "op", "read the journal", "run", r.ID)
		}
		str := func(col string) string { s, _ := row.Col(col).(string); return s }
		num := func(col string) int64 { n, _ := row.Col(col).(int64); return n }
		e := Event{Seq: num("seq"), Kind: str("kind"), Loc: shellexec.Loc{File: str("file"), Line: int(num("line"))},
			Text: str("text"), Fingerprint: str("fingerprint"), Cwd: str("cwd"),
			Started: time.UnixMicro(num("started")), Status: int(num("status")), Out: []byte(str("out"))}
		if end := num("ended"); end != 0 { // null while it runs
			e.Ended = time.UnixMicro(end)
		}
		if name := str("outfile"); name != "" {
			if e.Out, err = os.ReadFile(filepath.Join(dir, name)); err != nil {
				return serr.Wrap(err, "op", "read what a command printed", "run", r.ID)
			}
		}
		r.Events = append(r.Events, e)
	}
	return nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// findRun is the run that name stands for: its whole name, or the start or the
// end of one, if only one fits. The last four letters are enough as a rule.
func findRun(root, name string) (string, error) {
	ids, err := runIDs(root)
	if err != nil {
		return "", err
	}
	if slices.Contains(ids, name) {
		return name, nil
	}
	var fit []string
	for _, id := range ids {
		if name != "" && (strings.HasPrefix(id, name) || strings.HasSuffix(id, "-"+name)) {
			fit = append(fit, id)
		}
	}
	switch len(fit) {
	case 0:
		return "", serr.New("there is no run " + strconv.Quote(name))
	case 1:
		return fit[0], nil
	}
	return "", serr.New(strconv.Quote(name) + " fits more than one run: " + strings.Join(fit, ", "))
}

// removeRun deletes a run, unless it is going on.
func removeRun(root, id string) error {
	dir := filepath.Join(root, id)
	// Holding the lock while deleting keeps a resume from starting on it.
	lock, err := lockRun(dir, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return serr.New("run " + id + " is still going on")
	}
	defer lock.Close()
	if err := os.RemoveAll(dir); err != nil {
		return serr.Wrap(err, "op", "remove a run")
	}
	return nil
}

// prune deletes the runs that are over and have keepRuns newer ones. A run
// with no end stays until somebody removes it by hand: it crashed, and what it
// left behind is written down nowhere else.
//
// It is housekeeping at the end of somebody's script, so what goes wrong here
// is left for the next time.
func prune(root string) {
	ids, err := runIDs(root)
	if err != nil || len(ids) <= keepRuns {
		return
	}
	for _, id := range ids[keepRuns:] {
		if alive(filepath.Join(root, id)) {
			continue
		}
		if r, err := readRun(root, id); err == nil && !r.Ended.IsZero() {
			_ = removeRun(root, id)
		}
	}
}
