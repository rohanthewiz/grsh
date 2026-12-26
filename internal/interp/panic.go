package interp

import (
	"errors"
	"fmt"
	"go/ast"
	"io"
	"reflect"
	"strings"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/serr"
)

// panic, recover, print, println, clear and new: the Go builtins that are
// not about containers. They used to be missing entirely, and since the
// classifier only treats a predeclared name in call position as Go,
// `panic("boom")` ran as a SHELL command and reported
// `panic(boom): command not found` -- after which the script carried on
// with status 127, the opposite of what a panic is for.
//
// How a panic is represented
//
// grsh has no goroutine stacks to unwind, but it already has the thing a
// panic needs: an error that unwinds every frame, running each frame's
// deferred calls on the way out (popFrame). A panic is therefore just an
// error of a recognisable type. recover() works by finding the error
// popFrame records while a frame's defers run (see panicCtx) and marking
// it taken. Interpreter runtime errors -- division by zero, an
// index out of range, a nil map write -- unwind the same way, so recover
// sees them too, which is what Go does with its runtime.Error panics.

// PanicErr is the error a script's panic(v) unwinds as. Val is the value
// handed to panic, and is what a recover() returns.
type PanicErr struct{ Val Value }

// Error renders the way Go's runtime prints an unrecovered panic: the
// value itself, or for an error value its message.
func (p PanicErr) Error() string {
	if e, ok := p.Val.(error); ok {
		return "panic: " + e.Error()
	}
	return "panic: " + fmt.Sprint(p.Val)
}

// RuntimeError is what recover() returns for an interpreter error that was
// not a panic() -- `1 / x` with x == 0. It carries the message without its
// position, as Go's runtime.Error carries none: a script that recovers and
// prints `r` wants the reason, and the position is the defer's, not the
// failure's, by the time it prints.
type RuntimeError struct{ msg string }

func (e RuntimeError) Error() string { return "runtime error: " + e.msg }

// recoverable reports whether recover() may stop err. Two kinds of error
// unwind the evaluator without being failures of the script's Go code,
// and recovering either would break a promise made elsewhere:
//
//   - ErrInterrupted is Ctrl+C. A deferred recover() that swallowed it
//     would make a loop with a recovering helper impossible to stop.
//   - ExitErr is `exit N`. It must reach the top with its status.
func recoverable(err error) bool { return !shellexec.Final(err) }

// Panicked is the value that panic() was given, for a journal that looks for
// the command an error came from. It is not called Unwrap on purpose. With that
// name `panic(err)`, for the err of an sh("exit 3"), would count as an exit.
func (p PanicErr) Panicked() any { return p.Val }

// recoveredValue is what recover() hands the script for err: the value a
// panic() was given, or a RuntimeError for any other interpreter error.
func recoveredValue(err error) Value {
	var p PanicErr
	if errors.As(err, &p) {
		return p.Val
	}
	return RuntimeError{msg: serr.WrapAsSErr(err).GetError().Error()}
}

// panicBuiltin evaluates panic(v). The error is positioned at the call, so
// an unrecovered panic reports `script.grsh:3:2: panic: boom` and exits
// with the status every other runtime error does.
func (in *Interp) panicBuiltin(env *Env, call *ast.CallExpr) ([]Value, error) {
	if len(call.Args) != 1 {
		return nil, in.errAt(call, "panic expects one argument")
	}
	v, err := in.eval1(env, call.Args[0])
	if err != nil {
		return nil, err
	}
	// panic(nil) is a runtime error of its own since Go 1.21, and
	// recover() returning nil for it would read as "no panic".
	if v == nil {
		v = RuntimeError{msg: "panic called with nil argument"}
	}
	return nil, in.wrapAt(call, PanicErr{Val: v})
}

// recoverBuiltin evaluates recover(). It returns nil -- doing nothing --
// unless it is called directly by a deferred function while the frame that
// deferred it is unwinding a recoverable error. That is Go's rule, and
// panicCtx.depth is how it is told apart from a recover() one call deeper.
// Only the innermost unwinding error is eligible: a deferred function
// that itself panics and recovers deals with its own panic first.
func (in *Interp) recoverBuiltin(call *ast.CallExpr) ([]Value, error) {
	if len(call.Args) != 0 {
		return nil, in.errAt(call, "recover expects no arguments")
	}
	if len(in.panics) == 0 {
		return []Value{nil}, nil
	}
	pc := in.panics[len(in.panics)-1]
	if pc.recovered || len(in.frames) != pc.depth {
		return []Value{nil}, nil
	}
	pc.recovered = true
	return []Value{recoveredValue(pc.err)}, nil
}

// printBuiltin evaluates print / println. Go's versions write to standard
// error, not standard output, and are meant for debugging; grsh keeps that
// so a script ported either way behaves the same. Values render through
// fmt rather than the runtime's own formatter (which prints floats as
// +1.500000e+000), a difference no one relies on. println separates its
// operands with spaces; print does not, also as in Go.
func (in *Interp) printBuiltin(env *Env, call *ast.CallExpr, ln bool) ([]Value, error) {
	args, err := in.evalArgs(env, call)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	for i, a := range args {
		if ln && i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(fmt.Sprint(a))
	}
	if ln {
		b.WriteByte('\n')
	}
	if in.sh.Recorder != nil { // as in callReflect
		defer func(outer shellexec.Loc) { in.sh.At = outer }(in.sh.At)
		in.sh.At = in.locOf(call)
	}
	_, _ = io.WriteString(in.sh.Err(), b.String())
	return nil, nil
}

// clearBuiltin evaluates clear(m) -- delete every entry -- or clear(s) --
// set every element to its zero value, length unchanged.
func (in *Interp) clearBuiltin(env *Env, call *ast.CallExpr) ([]Value, error) {
	if len(call.Args) != 1 {
		return nil, in.errAt(call, "clear expects one argument")
	}
	v, err := in.eval1(env, call.Args[0])
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, nil // clear on a nil map or slice is a no-op in Go
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Map:
		rv.Clear()
	case reflect.Slice:
		// reflect.Value.Clear zeroes a slice's elements, which for a slot
		// holding a script struct leaves a nil pointer; make() refuses to
		// hand those out for the same reason, so the slot gets a fresh
		// zero struct instead -- and an array-of-structs slot an array of
		// them, as make's fill does ([][2]P used to clear to nil structs
		// that failed on the first field read).
		//
		// The zeros are this interpreter's struct, not the storage
		// type's first owner (N-050, structIn).
		rv.Clear()
		if et := rv.Type().Elem(); needsZeroFill(et) {
			st := in.slotStruct(et)
			for i := 0; i < rv.Len(); i++ {
				rv.Index(i).Set(zeroStore(et, st))
			}
		}
	default:
		return nil, in.errAt(call, fmt.Sprintf("clear is not defined on %s", valTypeName(v)))
	}
	return nil, nil
}
