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

// began is where a job began, for one that a resume has started in the middle.
//
//	attempt 1   a && b &   a is running at the end, and b is lost
//	attempt 2       b &    "done" was said of a, so this is what is started
//	attempt 3       b &    if b was running at the end of 2, only b is in doubt
//
// Without it, "start it again" would run a for a second time in attempt 3, after
// somebody has said that it is done (N-107).
//
// It is a fact in the run table like lost, for the same reasons. But it is written
// by goLive, in the transaction that makes the run live, which is before the job
// starts anything. So it is there after a kill -9 as well.
type began struct {
	At int `json:"at"` // the pipeline it began with, 0 if that is the first one
	// Front is what comes before that, with its operator: `a &&`. The operator
	// counts, since b was the next one because of it. In `a || b &` it would not be.
	Front string `json:"front"`
}

// beganFact is how the facts begin that say where a job began. The number of its
// event follows.
const beganFact = "began "

func beganKey(seq int64) string { return beganFact + strconv.FormatInt(seq, 10) }

// value is the fact, which is empty for a job that began at its beginning.
func (b began) value() (string, error) {
	if b.At == 0 {
		return "", nil
	}
	v, err := json.Marshal(b)
	return string(v), err
}

// after returns what text, all or the first part of a job, has behind b.Front. ok is
// false if it does not begin like that, so that it is not a job that can begin where
// this one did. The texts can be compared as in startsLike.
func (b began) after(text string) (rest string, ok bool) {
	if b.At == 0 {
		return text, true
	}
	return strings.CutPrefix(text, b.Front+" ")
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
