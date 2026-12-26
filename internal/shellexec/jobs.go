package shellexec

// Background jobs. A job is one and-or chain launched with a trailing &.
// Every word, alias, and redirect target is expanded synchronously at
// launch time (a deliberate deviation from bash's lazy subshell — grsh's
// interpreter is single-threaded), and every builtin stage is run and
// recorded then too (stage.go), then the pipelines start, wait, and
// short-circuit in a goroutine that touches no shell or interpreter
// state: only the job table, under its lock. Each pipeline runs in its
// own process group, so terminal Ctrl+C never reaches background jobs,
// and stdin comes from /dev/null so they cannot steal interactive input.

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/serr"
)

type JobState int

const (
	JobRunning JobState = iota
	JobStopped
	JobDone
)

// Job is one background and-or chain. All mutable fields are guarded by
// the owning JobTable's lock; Done is closed exactly once on completion.
// pgidSet closes when the process group exists (or the job finishes
// without ever starting a process) so Signal never races the launch.
type Job struct {
	ID      int
	Cmdline string
	Done    chan struct{}

	pgid      int
	pgidSet   chan struct{}
	readyOnce sync.Once
	// away closes when the job's first pipeline can do without this process:
	// every stage of it is started and has been fed, or the job is over.
	// pgidSet is too early for that, with a stage or more still to come.
	away     chan struct{}
	awayOnce sync.Once
	// held is the recorder's Verdict.After, nil for a job that starts at once.
	held     <-chan struct{}
	lost     bool // Settle has given up on it
	state    JobState
	status   int
	notified bool

	// Adopted jobs (a foreground pipeline suspended with ^Z). Background
	// (&) jobs are owned by their launch goroutine; adopted jobs are
	// waited on by whoever resumes them (fg inline, bg via a watcher).
	adopted      bool
	pids         []int       // not-yet-exited processes
	order        map[int]int // pid → pipeline position
	statuses     []int       // per-position statuses (filled as pids exit)
	pipefail     bool        // captured at suspension
	stopNotified bool        // "[N] Stopped" already shown
}

// JobInfo is a lock-free snapshot for builtins and notifications.
type JobInfo struct {
	ID      int
	Cmdline string
	State   JobState
	Status  int
	Pgid    int
}

type JobTable struct {
	mu   sync.Mutex
	jobs []*Job

	// last is the most recently launched background (&) job, kept for $!.
	// It is a separate pointer rather than "the newest entry in jobs"
	// because jobs is pruned as jobs are collected: after `sleep 5 &` and
	// `wait`, the table is empty but $! must still name that sleep.
	// Adopted (^Z-suspended) jobs do not set it -- bash's $! is the last
	// job *started in the background*, and a suspended foreground job
	// was not.
	last *Job
}

// LastPid returns the process-group leader's pid of the most recently
// launched background job, or 0 when there has been none (or it never
// managed to start a process).
//
// A job's processes are started by its own goroutine, so immediately
// after `cmd &` the pid may not exist yet. pgidSet closes as soon as the
// leader is running -- or the job finished without starting anything --
// so waiting on it here bounds the wait to one fork, the same window
// Signal already waits out. Without the wait, `cmd & echo $!` on one line
// would race the launch and usually print nothing.
func (t *JobTable) LastPid() int {
	t.mu.Lock()
	j := t.last
	t.mu.Unlock()
	if j == nil {
		return 0
	}
	<-j.pgidSet
	t.mu.Lock()
	defer t.mu.Unlock()
	return j.pgid
}

func NewJobTable() *JobTable { return &JobTable{} }

// Add registers a new job. IDs grow while any job is tracked and reset to
// 1 when the table drains, like bash.
func (t *JobTable) Add(cmdline string) *Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := 1
	for _, j := range t.jobs {
		if j.ID >= id {
			id = j.ID + 1
		}
	}
	j := &Job{ID: id, Cmdline: cmdline, Done: make(chan struct{}), pgidSet: make(chan struct{}), away: make(chan struct{})}
	t.jobs = append(t.jobs, j)
	return j
}

// markLast records j as the job $! refers to.
func (t *JobTable) markLast(j *Job) {
	t.mu.Lock()
	t.last = j
	t.mu.Unlock()
}

func (t *JobTable) setPgid(j *Job, pgid int) {
	t.mu.Lock()
	j.pgid = pgid
	t.mu.Unlock()
	j.readyOnce.Do(func() { close(j.pgidSet) })
}

func (t *JobTable) finish(j *Job, status int) {
	t.mu.Lock()
	j.state = JobDone
	j.status = status
	t.mu.Unlock()
	j.readyOnce.Do(func() { close(j.pgidSet) })
	j.setAway()
	close(j.Done)
}

func (j *Job) setAway() { j.awayOnce.Do(func() { close(j.away) }) }

// settleWait is how long Settle waits. A job is on its way in milliseconds, also
// on a busy machine. The one thing that takes longer is opening a fifo that has
// nobody at its other end, and that can take forever.
const settleWait = time.Second

// Settle waits until every job can go on without this process, which is about to
// end or to become another one. It returns the command lines of those that were
// not started in time, for a message.
//
//	launchJob ──▶ goroutine: open redirects, start stages, feed ──▶ away
//	    │                       ▲
//	    ▼                       └ the process ending here loses the job
//	next line ... end of script ──▶ Settle
//
// The wait is here and not in launchJob because of the fifo:
//
//	cat < fifo > out &
//	echo hi > fifo
//
// The job is stuck in opening its end until the script has got to its next line.
//
// Only the first pipeline of `a && b &` is waited for. The rest is lost if a is
// not done by then, since b is for the job's goroutine to start (N-104).
//
// A job that the recorder holds back is passed over: it is not certain that it
// may ever start. So is one that an earlier Settle has given up on.
func (t *JobTable) Settle() (lost []string) {
	t.mu.Lock()
	jobs := slices.Clone(t.jobs)
	t.mu.Unlock()
	late := time.After(settleWait) // for all of them together
	var timedOut bool
	for _, j := range jobs {
		if j.lost {
			continue
		}
		if j.held != nil {
			select {
			case <-j.held:
			default:
				continue
			}
		}
		if !timedOut {
			select {
			case <-j.away:
				continue
			case <-late:
				timedOut = true
			}
		}
		select {
		case <-j.away:
		default:
			j.lost = true
			lost = append(lost, j.Cmdline)
		}
	}
	return lost
}

// SettleJobs is Settle, and says on w what has been lost.
func (st *State) SettleJobs(w io.Writer) {
	for _, line := range st.Jobs.Settle() {
		fmt.Fprintf(w, "grsh: not started, as it still waits to open a file: %s\n", line)
	}
}

// Wait blocks until the job completes and returns its status.
func (t *JobTable) Wait(j *Job) int {
	<-j.Done
	t.mu.Lock()
	defer t.mu.Unlock()
	return j.status
}

// Snapshot returns the current jobs oldest-first.
func (t *JobTable) Snapshot() []JobInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]JobInfo, 0, len(t.jobs))
	for _, j := range t.jobs {
		out = append(out, JobInfo{ID: j.ID, Cmdline: j.Cmdline, State: j.state, Status: j.status, Pgid: j.pgid})
	}
	return out
}

// Running returns the jobs not yet finished, oldest-first.
func (t *JobTable) Running() []*Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []*Job
	for _, j := range t.jobs {
		if j.state != JobDone {
			out = append(out, j)
		}
	}
	return out
}

// All returns every tracked job, oldest-first.
func (t *JobTable) All() []*Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]*Job(nil), t.jobs...)
}

// Reap removes one collected job from the table without emitting a
// notification (wait/fg already reported its status to the caller).
func (t *JobTable) Reap(j *Job) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, cur := range t.jobs {
		if cur == j {
			t.jobs = append(t.jobs[:i], t.jobs[i+1:]...)
			return
		}
	}
}

// Find resolves a job spec: "%N" by id; "%%" or "%+" the newest job.
func (t *JobTable) Find(spec string) *Job {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.jobs) == 0 {
		return nil
	}
	switch spec {
	case "", "%%", "%+":
		return t.jobs[len(t.jobs)-1]
	}
	rest, ok := strings.CutPrefix(spec, "%")
	if !ok {
		return nil
	}
	for _, j := range t.jobs {
		if fmt.Sprint(j.ID) == rest {
			return j
		}
	}
	return nil
}

// Signal delivers sig to the job's whole process group, waiting out the
// brief window between launch and the first process start.
func (t *JobTable) Signal(j *Job, sig syscall.Signal) error {
	<-j.pgidSet
	t.mu.Lock()
	pgid, state := j.pgid, j.state
	t.mu.Unlock()
	if state == JobDone {
		return serr.New("job has terminated")
	}
	if pgid == 0 {
		return serr.New("job has no process group")
	}
	return syscall.Kill(-pgid, sig)
}

// KillAll sends sig to every job not yet finished, and SIGCONT after it to
// any that is stopped -- a stopped process does not act on a catchable
// signal until it runs again, which is why bash's exit-time SIGHUP is
// followed by the same SIGCONT. It returns how many jobs were signalled.
//
// It exists for a session that is going away while it still has
// background jobs. Every pipeline gets its own process group (job control
// at a terminal, cancellation when embedded), so a job is NOT in its
// shell's group: whatever ends the shell's process -- or the shell's
// group -- leaves the job running, reparented to init. The tour was the
// case that showed it: `sleep 300 &` in a browser outlived the worker
// process that started it (N-013). Only the shell knows the job pgids,
// so the shell has to be the one to end them.
func (t *JobTable) KillAll(sig syscall.Signal) int {
	n := 0
	for _, j := range t.Running() {
		if t.Signal(j, sig) != nil {
			continue // finished in the meantime, or never got a group
		}
		n++
		if st, ok := t.stateOf(j); ok && st == JobStopped {
			_ = t.Signal(j, syscall.SIGCONT)
		}
	}
	return n
}

// AdoptStopped registers a suspended foreground pipeline as a Stopped
// job. The suspension message is printed by the suspender, so it is born
// already stop-notified.
func (t *JobTable) AdoptStopped(cmdline string, pgid int, pids []int, order map[int]int, statuses []int, pipefail bool) *Job {
	j := t.Add(cmdline)
	t.mu.Lock()
	j.pgid = pgid
	j.state = JobStopped
	j.adopted = true
	j.pids = pids
	j.order = order
	j.statuses = statuses
	j.pipefail = pipefail
	j.stopNotified = true
	t.mu.Unlock()
	j.readyOnce.Do(func() { close(j.pgidSet) })
	j.setAway() // it was a foreground pipeline, so all of it is running
	return j
}

func (t *JobTable) markRunning(j *Job) {
	t.mu.Lock()
	j.state = JobRunning
	t.mu.Unlock()
}

// markStopped flags a suspended job. notified=false queues a REPL
// announcement (a bg-resumed job hitting SIGTTIN); notified=true means
// the suspender already printed it (fg's own ^Z).
func (t *JobTable) markStopped(j *Job, notified bool) {
	t.mu.Lock()
	j.state = JobStopped
	j.stopNotified = notified
	t.mu.Unlock()
}

// Notifications drains completion messages for finished jobs (removing
// them) and stop announcements for newly stopped ones (which stay).
func (t *JobTable) Notifications() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var notes []string
	for _, j := range t.jobs {
		switch {
		case j.state == JobDone && !j.notified:
			j.notified = true
			notes = append(notes, doneLine(j.ID, j.status, j.Cmdline))
		case j.state == JobStopped && !j.stopNotified:
			j.stopNotified = true
			notes = append(notes, fmt.Sprintf("[%d]  Stopped    %s", j.ID, j.Cmdline))
		}
	}
	t.removeNotified()
	return notes
}

// reap removes finished jobs that have already been reported (after the
// jobs builtin lists them). Callers hold the lock via public methods.
func (t *JobTable) removeNotified() {
	kept := t.jobs[:0]
	for _, j := range t.jobs {
		if j.state == JobDone && j.notified {
			continue
		}
		kept = append(kept, j)
	}
	t.jobs = kept
}

// jobSafeWriter passes *os.File writers through (the kernel serializes
// those) and replaces anything else with /dev/null so a background
// goroutine never writes into a same-process buffer concurrently.
func jobSafeWriter(w io.Writer, closers *[]io.Closer) io.Writer {
	if w == nil {
		return nil
	}
	if f, ok := w.(*os.File); ok {
		return f
	}
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return nil
	}
	*closers = append(*closers, f)
	return f
}

func doneLine(id, status int, cmdline string) string {
	if status == 0 {
		return fmt.Sprintf("[%d]  Done       %s", id, cmdline)
	}
	return fmt.Sprintf("[%d]  Exit %-5d %s", id, status, cmdline)
}

// preparedCmd is a fully expanded command, ready to start asynchronously.
type preparedCmd struct {
	argv   []string
	env    []string // NAME=value prefix assignments, per-command environment
	redirs []resolvedRedir
	// rec is set for a builtin stage: it ran at launch and is played when
	// its pipeline's turn comes (stage.go).
	rec *recording
}

// launchJob expands the whole chain, registers the job, and starts the
// async runner. Expansion errors report bash-style (message + status 1)
// without creating a job.
func launchJob(st *State, ao *shellparse.AndOr, ev WordEvaluator, stdio Stdio) (int, error) {
	pipes := make([][]preparedCmd, 0, len(ao.Pipes))
	var names []string
	step := &Step{Ops: ao.Ops, Background: true, Loc: st.locOf(ev)}
	for _, pl := range ao.Pipes {
		prepared := make([]preparedCmd, 0, len(pl.Cmds))
		stages := make([]Stage, 0, len(pl.Cmds))
		for _, cmd := range pl.Cmds {
			argv, err := ExpandWords(st, cmd.Words, ev)
			if err != nil {
				return st.wordErr(stdio, err)
			}
			assigns, argv := splitAssignPrefix(argv)
			argv = expandAlias(st, argv)
			full := argv // with the `command` that is stripped below
			forced := false
			if len(argv) > 1 && argv[0] == "command" && !commandOption(argv) {
				argv, forced = argv[1:], true
			}
			if len(argv) == 0 {
				return st.wordErr(stdio, serr.New("empty command in background job"))
			}
			// Refused before the job exists, as in a pipeline. forced
			// says `command` was stripped above: it reaches $PATH as ever.
			if !forced && isRefused(argv[0]) {
				return st.refuseWord(stdio, argv[0])
			}
			// A builtin stage runs HERE, at launch, like every expansion:
			// the job's goroutine may touch no shell or interpreter state,
			// and history, type and alias all read it. That is also bash's
			// moment -- its subshell is forked at launch and sees the
			// shell as it was then. What it wrote is kept, not written:
			// the recording is played only if the chain reaches this
			// pipeline, so `false && type nosuch | cat &` prints nothing.
			var rec *recording
			if forced {
				// `command echo` is the program, here as anywhere.
			} else if stageBuiltin(argv[0], argv[1:]) {
				if rec, err = recordStage(st, argv); err != nil {
					return st.wordErr(stdio, err)
				}
			} else if isBuiltin(argv[0]) {
				return st.wordErr(stdio, refusedStage(argv[0], true))
			}
			var env []string
			if len(assigns) > 0 {
				env = append(os.Environ(), assigns...)
			}
			redirs, err := resolveRedirs(st, cmd.Redirs, ev)
			if err != nil {
				return st.wordErr(stdio, err)
			}
			prepared = append(prepared, preparedCmd{argv: argv, env: env, redirs: redirs, rec: rec})
			names = append(names, strings.Join(argv, " "))
			stages = append(stages, Stage{Assigns: assigns, Argv: full, redirs: redirs})
		}
		pipes = append(pipes, prepared)
		step.Pipes = append(step.Pipes, stages)
	}

	// The recorder is asked about the job as a whole, once, and here: the
	// launch is the last thing that happens on a goroutine it may be asked on.
	v, err := st.begin(step)
	if err != nil {
		return 1, err
	}
	job := st.Jobs.Add(strings.Join(names, " | ") + " &")
	st.Jobs.markLast(job) // $! names this job from here on
	if v.Skip {
		// A job that is over already, so that `wait %1` finds one and gets the
		// status. A job's output is never in a capture (runJob), so there is
		// none to hand back.
		st.Jobs.finish(job, v.Status)
		return 0, nil
	}
	job.held = v.After
	// The End is the job's to report, from its goroutine, and to the recorder
	// that saw it begin.
	var ended func(status int)
	if rec := st.Recorder; rec != nil {
		ended = func(status int) { rec.End(step, Result{Status: status}) }
	}
	// PipeFail is captured at launch, like the rest of the expansion.
	pipefail := st.PipeFail
	go func() {
		if v.After != nil {
			<-v.After
		}
		runJob(st.Jobs, job, pipes, ao.Ops, stdio, pipefail, ended)
	}()
	return 0, nil
}

// runJob executes the prepared chain in the background: && / || logic on
// local statuses only, final status recorded in the job table. ended, if not
// nil, is told that status first.
func runJob(jt *JobTable, job *Job, pipes [][]preparedCmd, ops []shellparse.LogicOp, stdio Stdio, pipefail bool, ended func(status int)) {
	// Only real files (terminal, redirected file) are safe for concurrent
	// writes; in capture/buffer contexts the job's output is discarded —
	// use explicit redirection to keep it.
	var sanitized []io.Closer
	stdio.Out = jobSafeWriter(stdio.Out, &sanitized)
	stdio.Err = jobSafeWriter(stdio.Err, &sanitized)
	defer closeAll(sanitized)

	status := 0
	for i, pl := range pipes {
		if i > 0 {
			if ops[i-1] == shellparse.AndOp && status != 0 {
				continue
			}
			if ops[i-1] == shellparse.OrOp && status == 0 {
				continue
			}
		}
		status = runPreparedPipeline(jt, job, pl, stdio, pipefail)
	}
	// Before finish, which is what lets a `wait` return: when the script goes
	// on, the job's end has been recorded.
	if ended != nil {
		ended(status)
	}
	jt.finish(job, status)
}

// runPreparedPipeline mirrors runPipes for pre-expanded commands, adding
// job-control process semantics: the pipeline runs in its own process
// group and reads stdin from /dev/null.
func runPreparedPipeline(jt *JobTable, job *Job, cmds []preparedCmd, stdio Stdio, pipefail bool) int {
	n := len(cmds)
	execs := make([]*exec.Cmd, n)
	statuses := make([]int, n)
	var parentFiles []io.Closer
	var allClosers []io.Closer
	defer func() { closeAll(allClosers) }()

	devnull, err := os.Open(os.DevNull)
	if err != nil {
		fmt.Fprintf(stdio.Err, "grsh: %v\n", err)
		return 126
	}
	allClosers = append(allClosers, devnull)

	builtin := make([]bool, n)
	for i, pc := range cmds {
		if pc.rec != nil {
			builtin[i] = true // execs[i] stays nil, as in runPipes
			continue
		}
		execs[i] = exec.Command(pc.argv[0], pc.argv[1:]...)
		execs[i].Env = pc.env // nil inherits the process environment
	}
	wiring, err := wireStages(n, builtin, Stdio{In: devnull, Out: stdio.Out, Err: stdio.Err})
	if err != nil {
		fmt.Fprintf(stdio.Err, "grsh: %v\n", err)
		return 126
	}

	for i, pc := range cmds {
		if len(pc.redirs) == 0 {
			continue
		}
		sio, closers, err := applyResolved(pc.redirs, wiring.sios[i])
		allClosers = append(allClosers, closers...)
		if err != nil {
			wiring.abort()
			fmt.Fprintf(stdio.Err, "grsh: %s\n", userText(err))
			return 1
		}
		wiring.sios[i] = sio
	}

	// The builtin stages ran at launch; play what they wrote now that
	// this pipeline's turn has come. Their stderr lands on the job's
	// stderr from the job's goroutine -- a real file (jobSafeWriter), so
	// the kernel serializes it, and the shell is the terminal's
	// foreground group here, so the write is never a background one.
	for i, pc := range cmds {
		if pc.rec != nil {
			statuses[i] = pc.rec.play(wiring.sios[i], wiring.pipeOut[i], &wiring.feeding)
			wiring.pipeOut[i] = nil // its feeder owns it now
		}
	}
	parentFiles = wiring.parentFiles

	started := make([]bool, n)
	pgid := 0
	for i, c := range execs {
		if c == nil {
			continue // a builtin stage, already played
		}
		c.Stdin, c.Stdout, c.Stderr = wiring.sios[i].In, wiring.sios[i].Out, wiring.sios[i].Err
		c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
		if err := c.Start(); err != nil {
			statuses[i], _ = externalStatus(stdio, cmds[i].argv[0], err)
			continue
		}
		started[i] = true
		if pgid == 0 {
			pgid = c.Process.Pid // leader; the rest join its group
			jt.setPgid(job, pgid)
		}
	}
	closeAll(parentFiles)
	go func() {
		wiring.feeding.Wait()
		job.setAway()
	}()

	for i, c := range execs {
		if !started[i] {
			continue
		}
		if err := c.Wait(); err != nil {
			statuses[i], _ = externalStatus(stdio, cmds[i].argv[0], err)
		}
	}
	return pipelineStatus(statuses, pipefail)
}
