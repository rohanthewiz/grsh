package shellexec

import "errors"

// Deferred calls and a run that can be resumed.
//
// `defer rm -rf {tmp}` runs on the way out of a failure, as it should. But if
// the run is going to be resumed, what it removes is still needed: the commands
// that filled the directory are done and will not be run again. So a recorded
// run holds its cleanups when it fails, and they run when it is resumed and gets
// to its end, or when it is abandoned.
//
//	main()       open     defer rm -rf {tmp}    ◀── held
//	└─ pack()    open     defer umount {img}    ◀── held
//	   └─ tar    FAILS
//	build()      over     its deferred calls ran when it returned
//
// Only when nothing can catch the failure any more. A deferred function that is
// about to recover() is not a cleanup but part of what the script does, and an
// error that turns into a value or a status does not end anything:
//
//	can catch it                  Ctrl+C   exit, errexit   Go error, panic
//	recover() in a deferred func  no       no              yes
//	{expr} in a word              no       no              yes
//	sh(), capture()               no       yes             yes
//
// The interpreter asks (popFrame), since it is the one that has the frames, and
// the journal answers. What is in between is kept here.

// Cleanups is a Recorder that has a say in what happens to deferred calls.
type Cleanups interface {
	// Deferred is told about a deferred call when it is registered. text is for
	// people. It returns a mark for Enter.
	Deferred(at Loc, text string) (mark int64)
	// Enter says that the call with this mark is about to run. It is always the
	// last one registered that has not run yet. Leave gets what it returned,
	// when the call is over.
	Enter(mark int64) (outer int64)
	Leave(outer int64)
	// Hold is asked when a failure is final and there are deferred calls that
	// would run because of it. It reports whether to leave them undone.
	Hold() bool
}

// Cleanups is the Recorder, if it is one, or nil.
func (st *State) Cleanups() Cleanups {
	c, _ := st.Recorder.(Cleanups)
	return c
}

// unwind is the part of the State that is about an error on its way up.
type unwind struct {
	// exprs is how many {expr}s are being evaluated, and handOvers how many
	// calls of sh() and capture(), one inside another. An error that gets to
	// one of them goes no further.
	exprs, handOvers int
	// cleaned is set while an error is on its way up for which deferred calls
	// have run. If it gets to the top, the run cannot be resumed.
	cleaned bool
}

// Cleaned reports whether deferred calls have run because of the error that
// ended the script.
func (st *State) Cleaned() bool { return st.cleaned }

// SetCleaned changes that, and returns what it was.
func (st *State) SetCleaned(on bool) (was bool) {
	was, st.cleaned = st.cleaned, on
	return was
}

// EnterExpr is for the evaluation of a {expr} in a word, and what it returns is
// to be called with the error, if any:
//
//	done := st.EnterExpr()
//	v, err := ...
//	done(err)
//
// An error from it becomes the status 1 of the command the word is in, unless
// it is an exit or Ctrl+C (userErr).
func (st *State) EnterExpr() (done func(error)) {
	st.exprs++
	was := st.cleaned
	return func(err error) {
		st.exprs--
		if !Final(err) {
			st.cleaned = was
		}
	}
}

// EnterHandOver is the same for sh() and capture(), which hand the script
// whatever error there is.
func (st *State) EnterHandOver() (done func()) {
	st.handOvers++
	was := st.cleaned
	return func() {
		st.handOvers--
		st.cleaned = was
	}
}

// Caught reports whether something further out is going to take err as a value
// or a status: something other than a recover(), which the State knows nothing
// about.
func (st *State) Caught(err error) bool {
	switch {
	case errors.Is(err, ErrInterrupted):
		return false
	case Final(err):
		return st.handOvers > 0
	}
	return st.handOvers > 0 || st.exprs > 0
}

// Final reports whether err is one that Go code cannot recover() from: Ctrl+C,
// or an exit.
func Final(err error) bool {
	if errors.Is(err, ErrInterrupted) {
		return true
	}
	_, isExit := errors.AsType[ExitErr](err)
	return isExit
}
