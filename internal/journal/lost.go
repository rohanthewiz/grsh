package journal

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// What a job had still to start when the run ended.
//
//	sleep 60 && ./deploy &       ./deploy is started by grsh, when the sleep is over
//	false                        errexit, and grsh leaves
//
// The row of the job has no end, so a resume has to ask what became of it. But only
// the sleep is in doubt. That ./deploy was not started is certain, and "done" is
// then said of the sleep: the job goes on with ./deploy (Verdict.From). Without
// this it would be taken as over, and the deployment would be missing from a run
// that has an ok at its end (N-106).
//
// It is a fact in the run table, and not a column of the events. So it needs no new
// format, and runs that are waiting to be resumed still can be. It is written when
// the jobs are settled, or by the signal handler. After a kill -9 there is none, and
// all of the job is in doubt.

// lost is a shellexec.Lost as it is kept.
type lost struct {
	Rest    string `json:"rest"`    // for people: `&& ./deploy &`. Empty if nothing is lost
	Before  string `json:"before"`  // what is in front of it: `sleep 60`
	At      int    `json:"at"`      // the first pipeline that is not started
	Running bool   `json:"running"` // the one before it was running, and is in doubt
	Due     bool   `json:"due"`     // something is to be started if that one went well
}

// lostFact is how the facts begin that say what is lost of a job. The number of its
// event follows.
const lostFact = "lost "

func lostKey(seq int64) string { return lostFact + strconv.FormatInt(seq, 10) }

var _ shellexec.JobWatcher = (*Journal)(nil) // which nothing else would check

// JobLost implements shellexec.JobWatcher.
func (j *Journal) JobLost(l shellexec.Lost) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.noteLost(l)
}

// noteLost is JobLost for a caller that has the lock.
func (j *Journal) noteLost(l shellexec.Lost) {
	e := j.open[l.Job]
	if e == nil || j.re != nil || !j.recording() {
		return // no row of this run is waiting for it
	}
	b, err := json.Marshal(lost{Rest: l.Rest(), Before: l.Before(), At: l.At, Running: l.Running, Due: l.Due() >= 0})
	if err == nil {
		err = j.setFacts(map[string]string{lostKey(e.Seq): string(b)})
	}
	if err != nil {
		j.stop(serr.Wrap(err, "op", "record what was not started of a job"))
		return
	}
	e.lost.Rest = l.Rest()
}

// JobKept implements shellexec.JobWatcher.
func (j *Journal) JobKept(job *shellexec.Step) {
	j.mu.Lock()
	defer j.mu.Unlock()
	e := j.open[job]
	if e == nil || e.lost.Rest == "" || !j.recording() {
		return
	}
	if err := j.setFacts(map[string]string{lostKey(e.Seq): ""}); err != nil {
		j.stop(err)
	}
	e.lost = lost{}
}

// certain reports whether nothing of the job is in doubt: it was stuck in opening a
// file, with nothing running.
func (l lost) certain() bool { return l.Rest != "" && !l.Running }

// startsLike reports whether a job with this text begins as the lost one did, with
// something after that, so that it can go on from there. An edit may have changed
// the rest, which is as good a reason as any for resuming.
//
// The texts can be compared, since both are Step.Line's: an && in an argument is in
// quotes.
func (l lost) startsLike(text string) bool {
	return l.Before == "" || strings.HasPrefix(text, l.Before+" && ") || strings.HasPrefix(text, l.Before+" || ")
}
