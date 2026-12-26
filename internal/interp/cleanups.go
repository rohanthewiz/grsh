package interp

import (
	"errors"
	"go/ast"
	"strings"

	"github.com/rohanthewiz/grsh/internal/shellexec"
)

// holds reports whether the deferred calls of a frame are to be left undone.
// err is what ends the frame, and own its deferred calls that could still
// recover from it. shellexec/cleanups.go has the reasons and the rules.
//
// It is asked once for each frame that err ends, and the answers agree. If err
// is final in the innermost frame it is so in all of them, since what could
// catch it is only ever further out, and was looked at. If it is not, and a
// deferred recover() then declines to take it, the cleanups of that frame have
// run. The ones further out must run as well, or the run would be half cleaned
// up, and neither fit to be resumed nor done with. Cleaned remembers that.
func (in *Interp) holds(err error, own []deferredCall) bool {
	c := in.sh.Cleanups()
	if c == nil || in.sh.Cleaned() || in.sh.Caught(err) {
		return false
	}
	if xe, ok := errors.AsType[shellexec.ExitErr](err); ok && xe.Code == 0 {
		return false // `exit 0` is an end like any other
	}
	if recoverable(err) {
		if mayRecover(own) {
			return false
		}
		for i := range in.frames {
			if mayRecover(in.frames[i].defers) {
				return false
			}
		}
	}
	return c.Hold()
}

// mayRecover reports whether one of the deferred calls has a recover() in it.
//
// Only directly in it. A recover() works when the deferred function itself
// calls it (recoverBuiltin), and so one in a function literal inside, or in a
// function that it calls, cannot stop anything.
func mayRecover(ds []deferredCall) bool {
	for _, d := range ds {
		cl, ok := d.fn.(*Closure)
		if !ok {
			continue // a Go function, which has no recover() of the script's
		}
		found := false
		ast.Inspect(cl.Fn.Body, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncLit:
				return false
			case *ast.CallExpr:
				if id, ok := n.Fun.(*ast.Ident); ok && id.Name == "recover" {
					found = true
				}
			}
			return !found
		})
		if found {
			return true
		}
	}
	return false
}

// deferText is a deferred call for people, in a list of cleanups that have not
// run. For a function literal it is what is inside, which is the part that says
// anything:
//
//	defer func() {
//	    rm -rf {tmp}          rm -rf {tmp}
//	}()
//	defer os.Remove(lock)     os.Remove(lock)
//
// It comes from the text of the script, since the AST of a shell line is a
// number in a table.
func (in *Interp) deferText(n *ast.DeferStmt) string {
	first := in.fset.Position(n.Pos()).Line
	if fl, ok := n.Call.Fun.(*ast.FuncLit); ok {
		var body []string
		for l := first + 1; l < in.fset.Position(fl.Body.Rbrace).Line; l++ {
			if s := strings.TrimSpace(in.src.line(l)); s != "" && !strings.HasPrefix(s, "#") && !strings.HasPrefix(s, "//") {
				body = append(body, s)
			}
		}
		if len(body) == 1 {
			return body[0]
		}
		if len(body) > 1 {
			return body[0] + " …"
		}
	}
	return strings.TrimPrefix(strings.TrimSpace(in.src.line(first)), "defer ")
}
