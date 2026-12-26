package journal

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/rohanthewiz/btypedb"
	"github.com/rohanthewiz/bytdb"
	"github.com/rohanthewiz/serr"
)

// Where a run is kept:
//
//	~/.grsh_runs/                          0700
//	  2026-1226-093105-release-k3f9/
//	    lock           flock, held for as long as the run is going on
//	    journal.db     bytdb: the tables run, events, held and superseded
//	    script.grsh    the script as it was last run
//	    sourced/       the files it sourced, 01-lib.grsh and so on
//	    out/17         what event 17 recorded, when that is too big for a row.
//	                   out/17.2 is that of the second attempt
//	    whole          empty, and removed if the recording stops before the run
//
// A run is one script from its start to its end, in as many attempts as that
// takes. Resuming one adds to its journal. The events from the resume point on
// are going to happen again, so their rows move to superseded, and nothing is
// deleted.
//
// whole is there because the usual reason to stop is a full disk, and then
// journal.db cannot be told either. It would look like the journal of a crash,
// with commands missing that were run. Removing a file takes no space.
//
// A database for each run, and not one for all of them, since bytdb is for one
// process at a time and two scripts may well run at once.
//
// The rules about who may touch journal.db follow from bytdb having no locks
// of its own, and from Open being a write: it cuts off a record that was only
// half written, which in a run that is going on is one being written now.
//
//	the run itself     has the lock, exclusively, from start to end
//	grsh runs          never opens it: it reads a copy (read.go)
//	grsh runs rm       takes the lock first, and so cannot remove a live run
//
// flock and not a pid in a file, because the kernel lets go of it however the
// process ends. That is also how a run that crashed is known: it has no end,
// and nobody has its lock.

const (
	dbFile     = "journal.db"
	lockFile   = "lock"
	wholeFile  = "whole"
	scriptFile = "script.grsh"
	sourcedDir = "sourced"
	outDir     = "out"

	runTable        = "run"        // key and value, one row for each fact about the run
	eventsTable     = "events"     // see eventColumns
	heldTable       = "held"       // see heldColumns
	supersededTable = "superseded" // the attempt, and then as events

	// format is the version of all this, so that a grsh can tell what it cannot
	// resume. 2 added what replaying needs: more event columns and two tables.
	// 3 added defer_at.
	format = 3

	// maxInline is the most that a row holds of a capture or a value. bytdb
	// keeps its data in memory, so more than that goes to a file in out/.
	maxInline = 64 << 10
	// maxMemory is about how much memory a run may take, rowMemory being what
	// a row costs besides its text and value: 80,000 rows of `[ a = a ]` took
	// 200 MB, garbage included. That makes some 200,000 events. A loop that
	// tests something until a second is over has as many in no time, and the
	// journal must not be what a script dies of. It stops recording instead.
	maxMemory = 512 << 20
	rowMemory = 2500
	// keepRuns is how many newer runs there have to be before one that is over
	// is deleted.
	keepRuns = 20
)

// eventColumns is one row for each event. The number is given out when the
// event begins, so the order is that of the script, and a `source` comes before
// the commands in the file. ended is null for what never finished.
var eventColumns = []bytdb.Column{
	{Name: "seq", Type: bytdb.TInt},
	{Name: "kind", Type: bytdb.TString},
	{Name: "file", Type: bytdb.TString},
	{Name: "line", Type: bytdb.TInt},
	{Name: "text", Type: bytdb.TString},        // for people: Step.Line, or the call
	{Name: "fingerprint", Type: bytdb.TString}, // for comparing: all of it, and cwd
	{Name: "cwd", Type: bytdb.TString},
	{Name: "started", Type: bytdb.TInt}, // microseconds since 1970, as is ended
	{Name: "ended", Type: bytdb.TInt},
	{Name: "status", Type: bytdb.TInt},
	{Name: "out", Type: bytdb.TString},     // a capture's text, or encodeValues
	{Name: "outfile", Type: bytdb.TString}, // where it is instead, if it is big

	// said is how many things the script's Go code has printed since the last
	// command. A resumed run says them no second time.
	{Name: "said", Type: bytdb.TInt},
	// until is for a `source`: the last event in the file. It is null for one
	// that did not get to the end of its file, since the script ended in it.
	{Name: "until", Type: bytdb.TInt},
	// defer_reg is for a command of a deferred call: the number of the event
	// that came next when the call was registered. null for the others.
	{Name: "defer_reg", Type: bytdb.TInt},
	// defer_at is for the same commands: the first event of the deferred call
	// that they are part of. See Run.safe.
	{Name: "defer_at", Type: bytdb.TInt},
}

// heldColumns is a row for each deferred call that has not run, in the order in
// which they will: the last one registered comes first.
var heldColumns = []bytdb.Column{
	{Name: "n", Type: bytdb.TInt},
	{Name: "file", Type: bytdb.TString},
	{Name: "line", Type: bytdb.TInt},
	{Name: "text", Type: bytdb.TString},
}

// Root is where the runs are, ~/.grsh_runs.
func Root() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", serr.New("there is no home directory to keep ~/.grsh_runs in")
	}
	return filepath.Join(home, ".grsh_runs"), nil
}

// newRunDir makes the directory of a new run and takes its lock.
func newRunDir(root, script string, now time.Time) (dir string, lock *os.File, err error) {
	// Commands and captures have secrets in them. 0700 on the root is what
	// keeps them in, whatever the modes further down are.
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", nil, serr.Wrap(err, "op", "make the runs directory")
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", nil, serr.Wrap(err, "op", "make the runs directory private")
	}
	dir = filepath.Join(root, runID(script, now))
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", nil, serr.Wrap(err, "op", "make the run's directory")
	}
	// Waiting for the lock is right here. Nobody has a reason to hold it but a
	// `grsh runs` that is looking whether the run is alive, for an instant.
	lock, err = lockRun(dir, syscall.LOCK_EX)
	if err == nil {
		if err = os.WriteFile(filepath.Join(dir, wholeFile), nil, 0o600); err != nil {
			lock.Close()
		}
	}
	if err != nil {
		_ = os.RemoveAll(dir) // made above, with nothing of anybody's in it
		return "", nil, serr.Wrap(err, "op", "make the run's directory")
	}
	return dir, lock, nil
}

// idTime is how a run's name begins, as a time.Format layout.
const idTime = "2006-0102-150405"

// runID names a run so that the names sort by time and can be told apart:
// 2026-1226-093105-release-k3f9.
func runID(script string, now time.Time) string {
	return fmt.Sprintf("%s-%s-%s", now.Format(idTime), idName(script), strings.ToLower(rand.Text()[:4]))
}

// idName is the part of the name that is the script's.
func idName(script string) string {
	name := strings.TrimSuffix(filepath.Base(script), filepath.Ext(script))
	name = strings.Map(func(r rune) rune {
		if r == '.' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '-'
	}, name)
	if len(name) > 40 {
		name = name[:40]
	}
	return name
}

// lockRun opens a run's lock file and takes the lock, how being LOCK_EX or
// LOCK_SH, with LOCK_NB to fail rather than wait. Closing the file lets go.
func lockRun(dir string, how int) (*os.File, error) {
	// Go opens files close-on-exec, so no command of the script inherits this
	// one. If they did, a daemon it starts would keep the run alive forever.
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, serr.Wrap(err, "op", "open the run's lock")
	}
	for {
		err = syscall.Flock(int(f.Fd()), how)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, serr.Wrap(err, "op", "lock the run")
	}
	return f, nil
}

// syncPolicy is for createDB, which says why, and openDB. A test may change it.
var syncPolicy = btypedb.SyncEverySecond

// These are variables for the same reason. Making a database and closing it always
// wait for the disk, and that takes longer than all else in a test that has
// thousands of runs.
var (
	newDB   = createDB
	closeDB = (*bytdb.Engine).Close
)

// createDB makes the database of a new run.
//
// The sync policy is to fsync once a second. Measured on an M1, for a row:
//
//	                    insert    update    p99
//	fsync every row     3.0 ms    3.8 ms    4.1 ms
//	once a second       0.03 ms   0.04 ms   0.09 ms
//	never               0.03 ms   0.04 ms   0.08 ms
//
// An external command has two rows and takes about 1 ms to start at the least,
// so syncing them all would make a script of small commands several times as
// slow. And it would be for nothing when grsh crashes, or is killed: a row has
// reached the kernel by the time Insert returns. Only a power cut can lose
// rows, those of the last second.
func createDB(dir string) (*bytdb.Engine, error) {
	path := filepath.Join(dir, dbFile)
	db, err := bytdb.Open(path, btypedb.WithSyncPolicy(syncPolicy))
	if err != nil {
		return nil, serr.Wrap(err, "op", "create the journal")
	}
	// bytdb makes its file 0644. The directory is private already; this is for
	// the day somebody copies the file out of it with its mode.
	if err = os.Chmod(path, 0o600); err == nil {
		_, err = db.CreateTable(runTable, []bytdb.Column{
			{Name: "key", Type: bytdb.TString}, {Name: "value", Type: bytdb.TString},
		}, "key")
	}
	if err == nil {
		_, err = db.CreateTable(eventsTable, eventColumns, "seq")
	}
	if err == nil {
		_, err = db.CreateTable(heldTable, heldColumns, "n")
	}
	if err == nil {
		attempt := bytdb.Column{Name: "attempt", Type: bytdb.TInt}
		_, err = db.CreateTable(supersededTable, append([]bytdb.Column{attempt}, eventColumns...), "attempt", "seq")
	}
	if err != nil {
		_ = closeDB(db)
		return nil, serr.Wrap(err, "op", "create the journal")
	}
	return db, nil
}

// openDB opens the database of a run that is going to be resumed. The caller
// has its lock.
func openDB(dir string) (*bytdb.Engine, error) {
	db, err := bytdb.Open(filepath.Join(dir, dbFile), btypedb.WithSyncPolicy(syncPolicy))
	if err != nil {
		return nil, serr.Wrap(err, "op", "open the journal")
	}
	return db, nil
}

// saveSourced keeps a copy of a file that the script sources, next to the ones
// there are, and returns its name in the run's directory.
func saveSourced(dir, path string, text []byte) (string, error) {
	if err := os.MkdirAll(filepath.Join(dir, sourcedDir), 0o700); err != nil {
		return "", err
	}
	there, err := os.ReadDir(filepath.Join(dir, sourcedDir))
	if err != nil {
		return "", err
	}
	name := filepath.Join(sourcedDir, fmt.Sprintf("%02d-%s", len(there)+1, filepath.Base(path)))
	return name, os.WriteFile(filepath.Join(dir, name), text, 0o600)
}

// saveOut puts what event seq recorded in a file, and returns its name in the
// run's directory. The number is one that an earlier attempt may have used.
func saveOut(dir string, seq, attempt int64, b []byte) (string, error) {
	if err := os.MkdirAll(filepath.Join(dir, outDir), 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(outDir, strconv.FormatInt(seq, 10))
	if attempt > 1 {
		name += "." + strconv.FormatInt(attempt, 10)
	}
	return name, os.WriteFile(filepath.Join(dir, name), b, 0o600)
}
