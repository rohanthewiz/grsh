package tour

import (
	"os"
	"testing"
)

// TestMain lets the test binary be a worker.
//
// A worker is this executable started again with WorkerEnv set (see
// worker.go), and under `go test` "this executable" is the test binary.
// Without this hook every test would have to opt out of the real
// architecture with Options.InProcess, and the protocol that carries a
// student's whole session — output ordering, interrupts, progress,
// shutdown — would have no test at all.
//
// The dispatch has to happen before m.Run: a worker is not running tests,
// it is running one student's shell, and it must never print a test
// summary onto a terminal that belongs to a tour.
//
// So most tests here have no interpreter in their own process. noteEvaluator
// is for them.
func TestMain(m *testing.M) {
	if IsWorker() {
		os.Exit(RunWorkerProcess())
	}
	os.Exit(m.Run())
}

// noteEvaluator tells go test's cache that the results depend on GRSH_INTERP,
// which the workers inherit (interp.walkByDefault). A read in TestMain would
// be too early to be noted.
func noteEvaluator() { _ = os.Getenv("GRSH_INTERP") }
