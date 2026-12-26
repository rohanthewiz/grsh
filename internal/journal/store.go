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
//	    journal.db     bytdb: the tables run and events
//	    script.grsh    the script as it was run
//	    sourced/       the files it sourced, 01-lib.grsh and so on
//	    out/17         what event 17 recorded, when that is too big for a row
//	    whole          empty, and removed if the recording stops before the run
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

	runTable    = "run"    // key and value, one row for each fact about the run
	eventsTable = "events" // see eventColumns

	// format is the version of all this. A later grsh can tell from it what it
	// cannot resume.
	format = 1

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
	return fmt.Sprintf("%s-%s-%s", now.Format(idTime), name, strings.ToLower(rand.Text()[:4]))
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
	db, err := bytdb.Open(path, btypedb.WithSyncPolicy(btypedb.SyncEverySecond))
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
	if err != nil {
		db.Close()
		return nil, serr.Wrap(err, "op", "create the journal")
	}
	return db, nil
}

// saveSource keeps a copy of a file of the script: the script itself when n is
// 0, and the n-th file it sourced after that.
func saveSource(dir, path string, text []byte, n int) error {
	name := scriptFile
	if n > 0 {
		if err := os.MkdirAll(filepath.Join(dir, sourcedDir), 0o700); err != nil {
			return err
		}
		name = filepath.Join(sourcedDir, fmt.Sprintf("%02d-%s", n, filepath.Base(path)))
	}
	return os.WriteFile(filepath.Join(dir, name), text, 0o600)
}

// saveOut puts what event seq recorded in a file, and returns its name in the
// run's directory.
func saveOut(dir string, seq int64, b []byte) (string, error) {
	if err := os.MkdirAll(filepath.Join(dir, outDir), 0o700); err != nil {
		return "", err
	}
	name := filepath.Join(outDir, strconv.FormatInt(seq, 10))
	return name, os.WriteFile(filepath.Join(dir, name), b, 0o600)
}
