package journal

import (
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/rohanthewiz/btypedb"
	"github.com/rohanthewiz/bytdb"
	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// For the tests that need packages this one cannot import, being below them.

var ReadRun, RunIDs, NewRunDir, CreateDB, Prune = readRun, runIDs, newRunDir, createDB, prune

const KeepRuns = keepRuns

func (j *Journal) SetLimit(n int) { j.limit = n }

// Break makes every write fail from here on, as a full disk does.
func (j *Journal) Break() { _ = j.db.Close() }

func EffectOf(name string) string                              { return string(goEffects[name]) }
func EffectNames() []string                                    { return slices.Collect(maps.Keys(goEffects)) }
func BuiltinKind(name string) string                           { return string(builtinKinds[name]) }
func BuiltinKindNames() []string                               { return slices.Collect(maps.Keys(builtinKinds)) }
func Encode(v []reflect.Value) ([]byte, error)                 { return encodeValues(v) }
func Decode(t reflect.Type, b []byte) ([]reflect.Value, error) { return decodeValues(t, b) }

// Crash lets go of the run as kill -9 does: nothing more is written, and the
// lock is free.
func (j *Journal) Crash() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.release()
}

// Interrupted is what the signal handler does before the process dies.
func (j *Journal) Interrupted(sig syscall.Signal) { j.interrupted(sig) }

// SetExit replaces os.Exit.
func (j *Journal) SetExit(f func(int)) { j.exit = f }

func (j *Journal) State() *shellexec.State { return j.st }

// NoDisk leaves it to the kernel when to write to the disk, and leaves databases
// open, as kill -9 would. The garbage collector closes the files.
func NoDisk() {
	syncPolicy = btypedb.SyncNever
	closeDB = func(*bytdb.Engine) error { return nil }
	var empty []byte // one that has just been made
	newDB = func(dir string) (*bytdb.Engine, error) {
		path := filepath.Join(dir, dbFile)
		if empty == nil {
			db, err := createDB(dir)
			if err == nil {
				empty, err = os.ReadFile(path)
			}
			return db, err
		}
		if err := os.WriteFile(path, empty, 0o600); err != nil {
			return nil, err
		}
		return openDB(dir)
	}
}

// InDefer reports whether a deferred call is running.
func (j *Journal) InDefer() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.begun) > 0
}

// WaitJobs waits until every background job has its end recorded, or for two
// seconds.
func (j *Journal) WaitJobs() {
	for range 200 {
		j.mu.Lock()
		running := false
		for _, e := range j.open {
			running = running || e.Kind == string(kindJob)
		}
		j.mu.Unlock()
		if !running {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Cleaned reports whether deferred calls have run because of the failure.
func (r *Run) Cleaned() bool { return r.cleaned }

// Unstarted is what the run says is lost of a job.
func (e *Event) Unstarted() string { return e.lost.Rest }

// Began is what the run says was done of a job before it was started the last time.
func (e *Event) Began() string { return e.began.Front }

// Captured reports whether the command is in a $(...).
func (e *Event) Captured() bool { return e.captured() }

// SetBoot makes it look as if the machine had been started again.
func SetBoot(t *testing.T, id string) {
	was := bootID
	bootID = func() string { return id }
	t.Cleanup(func() { bootID = was })
}

// StartsProgram reports whether a step has more in it than builtins.
func StartsProgram(step *shellexec.Step) bool {
	return step.Background || len(programs(step)) > 0
}

// State is the session's, to put a Trace in.
func (p *Plan) State() *shellexec.State { return p.st }
