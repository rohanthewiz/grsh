// Package interp is grsh's evaluator for the Go subset. It executes the
// __main body produced by the transform stage; shell fragments surface as
// __shell(n)/__capture(n) calls into shellexec.
//
// Two evaluators share the work. The tree-walker (evalStmt, eval1) is
// the definition of the language. compile.go turns the AST into Go
// closures that mirror the walker's cases one for one, and runs those for
// every statement it covers, handing the rest back to the walker.
// GRSH_INTERP=walk runs the walker alone.
package interp

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"strings"
	"sync/atomic"

	"github.com/rohanthewiz/grsh/internal/shellexec"
	"github.com/rohanthewiz/grsh/internal/shellparse"
	"github.com/rohanthewiz/serr"
)

// source is the parse a piece of AST came from: the fileset its positions
// index, and the column correction for the lines the transform rewrote.
//
// It exists because a script function outlives the input that defined it.
// Every Run gets a fresh fileset (one per script, per sourced file, per
// REPL input), and a token.Pos is only an offset into ITS fileset. So a
// function defined in one unit and called from a later one has a body
// whose positions mean nothing in the caller's fileset -- and at a prompt
// that is every function, since each is defined in an earlier input than
// the one that calls it. Errors raised inside them printed `:0:0:`.
//
//	unit 1   func boom(n int) int { return n / (n - n) }   <- body's Pos
//	unit 2   boom(3)                                          index fset 1
//
// Each Closure therefore carries the source it was created under, and
// callClosure installs it for the duration of the body (see there).
//
// A shared, session-long fileset would also keep positions valid, but a
// FileSet never forgets a file: a host that evaluates in a loop would grow
// it without bound. A per-unit fileset referenced from the closures that
// need it is collected with them.
type source struct {
	fset *token.FileSet
	// colFix maps (script line, emitted column) to the script's column;
	// nil means the two agree (see transform.ColEdit).
	colFix func(line, col int) int
	// name is the unit's file name as given to the parser ("<eval>" for
	// every REPL input, a path for a script). pos uses it to notice a
	// position in a DIFFERENT unit that happens to share the running
	// unit's name.
	name string
	// lits caches the value of each literal in this unit's AST, so its
	// text is parsed once rather than on every evaluation. See
	// Interp.literal for why it lives here.
	lits map[*ast.BasicLit]Value
	// text is the unit's SCRIPT source, when the caller supplied it, for
	// placing {expr} fragments (see fragmentAt); lines is it split, on
	// first use.
	text  string
	lines []string

	// funcs and loops are the unit's compiled code (compile.go), keyed by
	// the AST node it was built from, on the source for the reason lits
	// is: the code lives exactly as long as some closure still needs the
	// unit's nodes. funcs holds one *funcCode per function literal, shared
	// by every Closure made from it; loops holds the for and range loops
	// the walker reached and handed over. Both are bounded by
	// codeCacheMax, as lits is by litCacheMax.
	funcs map[*ast.FuncLit]*funcCode
	loops map[ast.Stmt]execFn
}

// line returns 1-based script line n of the unit, or "" when the text is
// unknown or n is out of range.
func (s *source) line(n int) string {
	if s == nil || s.text == "" {
		return ""
	}
	if s.lines == nil {
		s.lines = strings.Split(s.text, "\n")
	}
	if n < 1 || n > len(s.lines) {
		return ""
	}
	return s.lines[n-1]
}

type Interp struct {
	fset *token.FileSet
	// src is the source whose AST is currently being evaluated -- fset and
	// its companions, as one pointer a Closure can hold. fset stays a
	// field of its own because it is read on every position lookup and
	// several tests install one directly; the two are changed together,
	// by enter.
	src *source
	// run is the source of the Run in progress (the innermost one, when a
	// `source` builtin nests them). It differs from src exactly while a
	// closure from another unit is executing.
	run *source
	// anonByName interns anonymous struct types by their spelling, and
	// anonByNode caches each `struct{...}` AST node's type; see anonStruct.
	anonByName map[string]*StructType
	anonByNode map[*ast.StructType]*StructType
	// structBySig interns every struct type this interpreter builds by its
	// signature, so an identical re-declaration of P IS the first P rather
	// than a twin of it (N-008); see buildStructType. Per interpreter
	// rather than global for the reason anonByName is: a type is a binding
	// in a session's world, and two sessions sharing a *StructType would
	// tie together state that has no business being shared.
	structBySig map[string]*StructType
	// id tells this interpreter's StructTypes from another's (see
	// StructType.home and structIn). A number rather than a pointer
	// back to the Interp, because the process-wide owner tables in
	// store.go keep the first StructType of every shape alive forever,
	// and a pointer there would keep its whole interpreter alive too.
	id uint64
	// foreignOwner -> foreignLocal is structIn's one-entry cache: the last
	// storage owner from ANOTHER interpreter that resolved to this one's
	// struct of the same shape.
	foreignOwner, foreignLocal *StructType
	// lastReturn is the return statement that most recently ran, so an
	// error assigning its values to named results (N-051) is positioned
	// at the return rather than nowhere. One store per return; read only
	// on that error path.
	lastReturn *ast.ReturnStmt
	// lastSig is the declared result list of the call that most recently
	// returned, recorded by callClosure and callReflect. The multi-value
	// rule (multivalue.go) reads it straight after evaluating a call that
	// yielded 2+ values somewhere one is wanted, to learn whether the last
	// result is DECLARED error -- which the values cannot say, since a nil
	// error and a nil pointer are the same untyped nil. One store per call.
	lastSig resultSig
	// declaring is the struct type whose fields are being resolved right
	// now, if any, so a field of type *Name (or []*Name, map[K]*Name)
	// can point at the struct it is a field of -- `type Node struct {
	// Next *Node }`. Nothing else may name a type before its declaration
	// finishes; see typeOf's *ast.StarExpr case for why a pointer can.
	declaring *StructType

	// loopLimit caps the iterations of one `for` loop; 0 is no cap.
	//
	// It used to be a constant 100M, from before Ctrl+C could stop a
	// running loop, when it was the only way out of `for {}` (N-045). Now
	// that an interrupt reaches every loop head it mostly just failed a
	// legitimate long computation -- 100M iterations is about 11s -- so the
	// default is none, as in Go and bash, and a host with no keyboard to
	// press Ctrl+C on (and no Interrupt to call) sets one.
	loopLimit int

	// label is the pending label of a LabeledStmt, in transit to the
	// statement it names; see takeLabel.
	label   string
	sh      *shellexec.State
	tab     []*shellparse.CmdList
	globals *Env

	// frames is the stack of live function calls' frames, held by value
	// so that pushing one is an append into storage the previous calls
	// already grew, with no allocation (see pushFrame).
	frames []frame

	// retBuf is the return slot of the call whose body is running, as long
	// as the results it declares, or nil when that call has none (see
	// newCallScope). `return a, b` writes its values there instead of
	// allocating a []Value to carry them. callClosure sets it around the
	// body, saving the caller's, and the return statement TAKES it
	// (takeRet), so each slot is handed out once, and the slice returned
	// over it is never written again.
	retBuf []Value

	// callChain is the live stack of script-level function names, one
	// entry per active closure call -- so its length IS the call depth,
	// which is what the runaway-recursion limit tests. errChain holds
	// that stack rendered for an error already in flight; see
	// callClosure for why it is captured and attached at different
	// points.
	callChain []string
	errChain  string

	// exprCache holds parsed {expr} interpolation fragments keyed by
	// (src, line). Entries carry positions in fset, so the cache is valid
	// only for the current Run and is reset whenever fset is replaced.
	// It is bounded at exprCacheMax entries (see call.go).
	exprCache map[string]ast.Expr

	// panics is the stack of errors being unwound through deferred calls
	// that a recover() may stop; see panicCtx. Empty except while a
	// recoverable error is running some frame's defers.
	panics []*panicCtx

	// walkOnly turns the compiled evaluator off (compile.go), leaving
	// every node to the tree-walker. It exists to check the compiler
	// against the walker it replaces: GRSH_INTERP=walk runs any test or
	// script both ways, and TestCompiledMatchesWalker does so in-process.
	walkOnly bool
}

// frame holds per-function-call state (deferred calls).
//
// The panic/recover state is deliberately NOT here. Every call pushes a
// frame, and widening it from one slice to four fields for the sake of
// the rare call that panics cost ~30ns on every script function call
// (BenchmarkLoop/closure-call). It lives on Interp.panics instead, which
// is touched only while a recoverable error runs a frame's defers.
//
// A frame is a value in Interp.frames, not a pointer to one. It used to
// be allocated per call (`&frame{}`), one of the four allocations every
// script function call made, though most calls never defer anything and
// leave the frame empty. As a value, a call that defers nothing costs
// an append into a slice whose storage outer calls already grew; a call
// that does defer pays for its defers slice, as it did before.
type frame struct {
	defers []deferredCall
}

// panicCtx is one recoverable error unwinding through a frame's deferred
// calls -- what recover() looks for.
//
// depth is the len(in.frames) a deferred closure of that frame has while
// it runs: popFrame has already removed the panicking frame, and the
// deferred closure's own call pushes one, so depth = len(in.frames) + 1 at
// the moment popFrame records it. recover() succeeds only at exactly that
// depth, which is Go's "called directly by a deferred function" rule: a
// function the deferred one calls is one deeper, and its recover() is nil.
type panicCtx struct {
	err       error
	depth     int
	recovered bool
}

type deferredCall struct {
	node ast.Node
	fn   Value
	args []Value
	mark int64 // the journal's, in a recorded run; see shellexec.Cleanups
}

// strayBranch reports a labeled break or continue that unwound all the
// way out of a function body (or the script) without meeting the
// statement it names. go/parser does not resolve labels, so this is the
// only place a misspelled or out-of-scope one can be caught -- and it
// must be: dropped silently, `break outre` would end the loops it passed
// through and then carry on as if nothing had been asked.
//
// The unlabeled forms are left alone, as they always have been; a bare
// `break` outside any loop is a no-op here rather than an error.
func (in *Interp) strayBranch(at ast.Node, ctl control) error {
	if (ctl.kind == ctlBreak || ctl.kind == ctlContinue) && ctl.label != "" {
		return in.errAt(at, "label "+ctl.label+" is not defined on an enclosing for, range or switch")
	}
	return nil
}

// pushFrame opens the frame of a call about to run its body.
//
// It returns nothing, deliberately: a pointer into in.frames is valid
// only until the next push, which may move the slice, and every call the
// body makes pushes. The one writer, the defer statement, takes the top
// frame's address after evaluating its arguments and uses it at once.
func (in *Interp) pushFrame() {
	in.frames = append(in.frames, frame{})
}

// popFrame runs the frame's deferred calls in LIFO order. The first defer
// error surfaces unless the function body already failed.
//
// It is also where panic and recover meet. When the body failed with an
// error recover may stop (a panic(), or an interpreter runtime error such
// as division by zero) and there are defers to run, the error is pushed
// on in.panics while they run; a recover() in one of them takes it, and
// the frame then returns as if the body had finished normally:
//
//	body: 1/0 ──err──▶ popFrame ── push panicCtx{err, depth}
//	                      │
//	                      ├─ defer #2 runs ── recover() ─▶ recovered
//	                      ├─ defer #1 runs (sees no panic: already taken)
//	                      ▼
//	                 return recovered=true, nil
//	                 (callClosure then hands back zero results)
//
// In a recorded run that can be resumed, a failure that nothing can catch leaves
// the deferred calls undone (holds, in cleanups.go).
func (in *Interp) popFrame(bodyErr error) (recovered bool, err error) {
	// The frame is COPIED out and its slot cleared before any deferred
	// call runs. Each deferred call pushes a frame of its own into that
	// same slot, so the slot cannot still be the list being run. f's copy
	// of the defers slice is the only reference left, and clearing the
	// slot also drops the deferred closures and their arguments once they
	// have run, instead of keeping them alive past the top of the stack
	// until some later call happens to reuse the slot.
	top := len(in.frames) - 1
	f := in.frames[top]
	in.frames[top] = frame{}
	in.frames = in.frames[:top]
	if len(f.defers) == 0 {
		return false, bodyErr // nearly every call
	}
	if bodyErr != nil && in.holds(bodyErr, f.defers) {
		return false, bodyErr
	}
	err = bodyErr
	var pc *panicCtx
	if bodyErr != nil && recoverable(bodyErr) {
		pc = &panicCtx{err: bodyErr, depth: len(in.frames) + 1}
		in.panics = append(in.panics, pc)
		defer func() { in.panics = in.panics[:len(in.panics)-1] }()
	}
	// A deferred call that fails while the body has ALSO failed has its
	// own error dropped below -- so it must not leave behind a call chain
	// captured for an error nobody will ever see. Restoring what was in
	// flight keeps the surviving error's chain its own. A recovered error
	// has no chain to keep: nothing will ever render it.
	if bodyErr != nil {
		defer func(saved string) {
			if pc != nil && pc.recovered {
				in.errChain = ""
			} else {
				in.errChain = saved
			}
		}(in.errChain)
	}
	// bodyPending tracks whether err still IS the body's error. A flag
	// rather than `err == bodyErr`: errors are interfaces over arbitrary
	// types, and comparing two holding an uncomparable one panics.
	bodyPending := bodyErr != nil
	cleanups := in.sh.Cleanups()
	cleanedBefore := in.sh.Cleaned()
	for i := len(f.defers) - 1; i >= 0; i-- {
		d := f.defers[i]
		if err != nil {
			in.sh.SetCleaned(true) // it runs because of err, or in spite of it
		}
		var outer int64
		if cleanups != nil {
			outer = cleanups.Enter(d.mark)
		}
		var callErr error
		if cl, ok := d.fn.(*Closure); ok {
			_, callErr = in.callClosure(d.node, cl, d.args)
		} else {
			_, callErr = in.callReflect(d.node, d.fn, d.args, "deferred call")
		}
		if cleanups != nil {
			cleanups.Leave(outer)
		}
		// The recover happened in THIS deferred call: from here the body's
		// error is gone, and a later deferred call's failure is the
		// function's error, as a panic in a deferred call is in Go.
		if pc != nil && pc.recovered && bodyPending {
			err, bodyPending = nil, false
			in.sh.SetCleaned(cleanedBefore)
		}
		if err == nil {
			err = callErr
			// A cleanup that fails is a failure like any other, and the ones
			// that have not run yet are held. None of them can recover from
			// this one: that takes an error of the body's.
			if err != nil && i > 0 && in.holds(err, nil) {
				break
			}
		}
	}
	return pc != nil && pc.recovered, err
}

// Closure is a script-defined function value.
type Closure struct {
	Name string
	Fn   *ast.FuncLit
	Env  *Env

	// code is what Fn's body runs as, shared by every Closure made from
	// the same literal in the same unit: the parse Fn belongs to (src,
	// which used to be a field here) and the body compiled on the first
	// call (compile.go).
	//
	// It REPLACED src rather than joining it. A Closure is 80 bytes, the
	// top of its size class, and is allocated on every evaluation of a
	// `func(...){...}`; one more pointer would have moved each of those
	// into the 96-byte class. src is a property of the literal, not of
	// the instance, so it moved into the shared holder at no cost.
	//
	// nil for a Closure built by hand outside the evaluator (none are,
	// today): it then has no source, as a nil src had, and its body is
	// walked.
	code *funcCode

	// params is Fn's parameter list flattened to names, computed on the
	// first call and kept. It depends only on Fn, which never changes,
	// and rebuilding it was an allocation (more for several parameters,
	// as the slice grew) on every call of every script function.
	//
	// Fn's UNNAMED results follow the parameters in the same slice, from
	// index nIn on. They want the same treatment, a type resolved once and
	// kept, and a slice of their own would not fit: see code, above, for
	// what an 81st byte costs. nIn and the flags fill one word.
	params      []param
	paramsReady bool
	typesReady  bool   // params[:nIn] have typ resolved; see Interp.paramTypes
	outReady    bool   // params[nIn:] have; see Interp.resultTypes
	nIn         uint16 // see params

	resultsReady bool // named set; see namedResultList

	// named is Fn's NAMED results (Go names all or none), built on the
	// first call; nil when they are unnamed or absent, which is what
	// lets callClosure skip the named-result work with one nil check.
	// One pointer rather than the two slices inline, because a closure
	// is allocated per evaluation of its literal: inline they took
	// Closure from the 80-byte size class to 128, +48 B on every
	// `func(...){...}` a loop body builds.
	named *namedInfo
}

// namedInfo is a closure's named results: the flattened slots, and each
// slot's full declared type, resolved on the first call for building
// that call's zero values (see Interp.bindResults).
type namedInfo struct {
	params []param
	descs  []TypeDesc
}

// paramList returns the closure's flattened parameters, building them on
// first use. Not synchronized: closures are only ever called from the
// evaluator's goroutine.
func (c *Closure) paramList() []param {
	c.flatten()
	return c.params[:c.nIn]
}

// unnamedResults returns a slot per declared result, or none for a function
// whose results are named (namedResultList has those) or absent.
func (c *Closure) unnamedResults() []param {
	c.flatten()
	return c.params[c.nIn:]
}

func (c *Closure) flatten() {
	if c.paramsReady {
		return
	}
	c.paramsReady = true
	in, out := c.Fn.Type.Params, c.Fn.Type.Results
	if out != nil && len(out.List) > 0 && len(out.List[0].Names) > 0 {
		out = nil // named: namedResultList's
	}
	// Sized for both at once (a nil list has no fields), so that a literal
	// evaluated and called once per iteration pays one allocation here.
	c.params = make([]param, 0, in.NumFields()+out.NumFields())
	c.params = flattenParams(c.params, in)
	c.nIn = uint16(len(c.params))
	c.params = flattenParams(c.params, out)
}

// namedResultList returns the closure's named results, or nil when they
// are unnamed or absent. Built on first use.
func (c *Closure) namedResultList() *namedInfo {
	if !c.resultsReady {
		c.resultsReady = true
		if res := c.Fn.Type.Results; res != nil && len(res.List) > 0 && len(res.List[0].Names) > 0 {
			c.named = &namedInfo{params: flattenParams(make([]param, 0, res.NumFields()), res)}
		}
	}
	return c.named
}

// takeRet returns a slice for a return statement's n values: the running
// call's return slot when it is that size, and a new one otherwise.
//
// The slot is TAKEN: read, then cleared, so that it is handed out once and
// the slice over it belongs to whoever receives it. That is what makes it
// safe for callers to hold a returned slice, as they may (evalArgsFor). The
// slot is part of this call's own scope allocation, nothing else refers to
// it, and no later return can find it. It may be taken before the values are
// evaluated: a call made in between sets its own slot and puts back what it
// found, which is then the nil left here.
func (in *Interp) takeRet(n int) []Value {
	if b := in.retBuf; len(b) == n {
		in.retBuf = nil
		return b
	}
	return make([]Value, n)
}

// enter makes s the source positions are resolved against, returning the
// previous one so the caller can restore it. The {expr} fragment cache is
// keyed by text and line only and its entries hold positions in the
// fileset they were parsed into, so it cannot be shared across sources:
// the caller saves and restores in.exprCache alongside.
func (in *Interp) enter(s *source) (prev *source) {
	prev = in.src
	in.src = s
	if s != nil {
		in.fset = s.fset
	}
	return prev
}

// source is the parse c's body belongs to, or nil when unknown, in which
// case the body evaluates under whatever unit is current.
func (c *Closure) source() *source {
	if c.code == nil {
		return nil
	}
	return c.code.src
}

func (c *Closure) String() string {
	if c.Name != "" {
		return "func " + c.Name
	}
	return "func literal"
}

type ctlKind int

const (
	ctlNone ctlKind = iota
	ctlBreak
	ctlContinue
	ctlReturn
	// ctlFallthrough is a case clause ending in `fallthrough`. Only
	// runCaseBody produces it and only runCasesFrom consumes it, so it
	// never travels further than the switch it belongs to.
	ctlFallthrough
)

type control struct {
	kind ctlKind
	vals []Value
	// label names the statement a break or continue is aimed at; "" for
	// the plain forms, which target the innermost loop (or switch).
	label string
}

// takeLabel returns the label attached to the statement about to run and
// clears it. A LabeledStmt sets in.label immediately before dispatching to
// the for/range/switch it wraps, and that statement takes it first thing
// -- so the label names exactly one statement and cannot leak into a loop
// nested inside it, or into one that merely happens to run next.
func (in *Interp) takeLabel() string {
	l := in.label
	in.label = ""
	return l
}

// passes reports whether a break or continue is addressed to some OTHER
// statement than the one named mine, and so must keep unwinding. An
// unlabeled one is always for the innermost statement that can take it.
func (c control) passes(mine string) bool {
	return c.label != "" && c.label != mine
}

// SetLoopLimit caps the iterations of any one `for` loop; n <= 0 removes
// the cap (the default). See Interp.loopLimit.
func (in *Interp) SetLoopLimit(n int) { in.loopLimit = max(n, 0) }

// New makes an interpreter whose scripts read and write sh.IO.
func New(sh *shellexec.State, builtinFns map[string]any) *Interp {
	g := NewEnv(nil)
	for k, v := range builtinFns {
		g.Define(k, v)
	}
	return &Interp{sh: sh, globals: g, id: interpIDs.Add(1), walkOnly: walkByDefault()}
}

// WrapBuiltins puts wrap's result in the place of each builtin function, for a
// session that is going to be recorded. It is for before the first script runs:
// afterwards a script may have bound one of these names itself.
func (in *Interp) WrapBuiltins(fns map[string]any, wrap func(name string, fn any) any) {
	for name, fn := range fns {
		in.globals.Define(name, wrap(name, fn))
	}
}

// interpIDs numbers interpreters from 1, so the zero StructType.home --
// a StructType built outside buildStructType, as some tests do -- never
// matches a live interpreter and always takes structIn's lookup.
var interpIDs atomic.Uint64

// AddTab appends shell fragments to the side table, returning the base
// index they were registered at (transform emits absolute indices).
func (in *Interp) AddTab(frags []*shellparse.CmdList) int {
	base := len(in.tab)
	in.tab = append(in.tab, frags...)
	return base
}

// Run executes the __main body of a transformed file against the global
// scope. Top-level `name := func(...)` statements are hoisted first so
// forward references and mutual recursion work.
//
// Run is RE-ENTRANT. `source` inside a running script calls back into it
// through the session (shellexec's SourceFn -> Session.RunFile), on this
// same interpreter -- which is the point: the sourced file defines into
// the same globals. What must not be shared is the state keyed to a
// particular parse:
//
//	fset       positions in the outer file mean nothing in another fset
//	exprCache  entries carry positions in fset, so it moves with it
//	errChain   an error unwinding through the outer script is in flight
//	           while a defer that sources runs
//
// Each is saved and restored around the nested run. Before that, a
// sourced file left the caller pointing at the SUB-file's fileset for the
// rest of the script, and every position reported after the source --
// errAt, and the {expr} line remap -- resolved against a file the node
// did not come from, printing `loc[:0:1]`.
//
// The frame stack and the call chain need no such care: both are pushed
// and popped symmetrically, and the recursion limit counting across a
// source is right -- those frames are genuinely on the stack.
func (in *Interp) Run(fset *token.FileSet, f *ast.File) error {
	return in.RunUnit(fset, f, nil)
}

// RunUnit is Run with the transform's column correction attached: colFix
// maps (script line, column in the emitted Go) to the script's own column,
// so an error on a line the transform rewrote still points at the right
// character. nil means the emitted columns are already the script's.
func (in *Interp) RunUnit(fset *token.FileSet, f *ast.File, colFix func(line, col int) int) error {
	return in.RunUnitSource(fset, f, colFix, "")
}

// RunUnitSource is RunUnit given the unit's script text as well, which
// lets an error inside a {expr} fragment of a shell line report the
// column it is at in the script rather than in the fragment (N-043).
func (in *Interp) RunUnitSource(fset *token.FileSet, f *ast.File, colFix func(line, col int) int, text string) error {
	outer, outerSrc, outerRun := in.fset, in.src, in.run
	outerCache, outerChain := in.exprCache, in.errChain
	defer func() {
		in.fset, in.src, in.run = outer, outerSrc, outerRun
		in.exprCache, in.errChain = outerCache, outerChain
	}()

	unit := &source{fset: fset, colFix: colFix, text: text}
	if tf := fset.File(f.Pos()); tf != nil {
		unit.name = tf.Name()
	}
	in.fset, in.src, in.run = fset, unit, unit
	in.exprCache = nil // fragment positions belong to the previous fset
	in.errChain = ""   // nothing from a previous unit is in flight
	var body *ast.BlockStmt
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "__main" {
			body = fd.Body
		}
	}
	if body == nil {
		return serr.New("internal: transformed file has no __main")
	}
	for _, st := range body.List {
		if name, fl, ok := topFuncAssign(st); ok {
			in.globals.Define(name, &Closure{Name: name, Fn: fl, Env: in.globals, code: in.funcCodeFor(fl)})
		}
	}
	in.pushFrame()
	var runErr error
	// The top-level statements are compiled too (compile.go), one at a
	// time as they are reached. Each runs once, so compiling saves them
	// nothing, but it costs about what one walk does. What it buys is
	// that every statement of every script, test and REPL input goes
	// through ONE evaluator. Otherwise the tests that drive the
	// interpreter, nearly all of them top-level code, would exercise the
	// walker while the loops and functions of real scripts ran compiled.
	var c *compiler
	if !in.walkOnly {
		c = &compiler{src: unit}
	}
	for _, st := range body.List {
		if _, _, ok := topFuncAssign(st); ok {
			// Hoisted above, so nothing runs here. Its place in the unit
			// still counts as a Go statement finishing, as a bash function
			// definition sets $? to 0: `false` followed by a definition is
			// a unit whose last statement succeeded (N-027).
			in.sh.GoStmtSeq = in.sh.StatusSeq
			continue
		}
		var ctl control
		var err error
		if c != nil {
			ctl, err = c.stmt(st)(in, in.globals)
		} else {
			ctl, err = in.evalStmt(in.globals, st)
		}
		if err != nil {
			runErr = err
			break
		}
		if ctl.kind == ctlReturn {
			break // top-level return ends the script
		}
		if err := in.strayBranch(st, ctl); err != nil {
			runErr = err
			break
		}
	}
	// A recovered panic at top level ends the script normally, as one in
	// main does; the flag has no zero results to hand back here.
	_, err := in.popFrame(runErr)
	return err
}

// topFuncAssign matches `name := func(...) {...}` at the top level.
func topFuncAssign(st ast.Stmt) (string, *ast.FuncLit, bool) {
	as, ok := st.(*ast.AssignStmt)
	if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
		return "", nil, false
	}
	id, ok := as.Lhs[0].(*ast.Ident)
	if !ok {
		return "", nil, false
	}
	fl, ok := as.Rhs[0].(*ast.FuncLit)
	if !ok {
		return "", nil, false
	}
	return id.Name, fl, true
}

// earlierPrefix marks a position that lies in a different unit from the
// one being run but under the same file name. Only REPL inputs collide
// that way -- every one of them is "<eval>" -- and there the distinction
// matters: `<eval>:2:13` invites the reader (and the REPL's caret) to look
// at line 2 of what they just typed, when the failure is on line 2 of the
// function they defined some inputs ago. Script and sourced-file names are
// unique, so their positions need no qualifier.
const earlierPrefix = "earlier "

// pos renders a node's position as file:line[:col], in the SCRIPT's
// coordinates.
//
// Two corrections separate that from what go/token reports. The column is
// passed through the unit's colFix, because the transform changes the
// length of the lines it rewrites (see transform.ColEdit). And a column of
// zero -- go/token's "unknown" -- is left off rather than printed: `:0`
// reads as a real position that is simply wrong.
func (in *Interp) pos(n ast.Node) string {
	p := in.fset.Position(n.Pos())
	name, col := p.Filename, p.Column
	if in.src != nil {
		if in.src.colFix != nil {
			col = in.src.colFix(p.Line, col)
		}
		if in.run != nil && in.src != in.run && name == in.run.name {
			name = earlierPrefix + name
		}
	}
	if col <= 0 {
		return fmt.Sprintf("%s:%d", name, p.Line)
	}
	return fmt.Sprintf("%s:%d:%d", name, p.Line, col)
}

func (in *Interp) errAt(n ast.Node, msg string, kv ...string) error {
	return serr.New(msg, append([]string{"loc", in.pos(n)}, kv...)...)
}

func (in *Interp) wrapAt(n ast.Node, err error, kv ...string) error {
	return serr.Wrap(err, append([]string{"loc", in.pos(n)}, kv...)...)
}

func (in *Interp) evalStmt(env *Env, st ast.Stmt) (control, error) {
	// The Go-ran-last stamp (N-027, see shellexec.State.GoStmtSeq).
	//
	// Stamping when a statement STARTS gives the same answer as stamping
	// when it finishes cleanly, and it costs one load and one store with
	// no wrapper frame. Every case below returns, many of them as tail
	// calls, so a finish-side stamp needed a wrapper around this function,
	// and that wrapper cost ~3-8% on the loop benchmarks.
	//
	// Why the two agree: a statement that runs no shell leaves StatusSeq
	// where it stood, so its start stamp still matches when it finishes.
	// One that does run shell (a __shell, a $() capture, a {expr} calling
	// a command) moves StatusSeq past its own stamp, which is the same as
	// never having stamped. In
	//
	//	for _, f := range files { cp {f} dst; fmt.Println("copied", f) }
	//
	// the last Println starts after the last cp, so the stamp matches at
	// the end of the unit and Go had the last word. Drop the Println and
	// the last start is cp's own statement, which cp then moves past, so
	// the shell had it. A statement that fails returns an error, and
	// RunSource settles an errored unit before it reads the stamp.
	in.sh.GoStmtSeq = in.sh.StatusSeq

	// The interrupt check. Every statement passes through here, so this
	// is where a pending Ctrl+C becomes an error: straight-line code,
	// loop bodies and function bodies are all covered by one test, and
	// the cost on the path that matters is a single atomic load.
	//
	// Taking the request consumes it (see shellexec/interrupt.go). From
	// here ErrInterrupted unwinds as an ordinary error, which is what lets
	// each frame's deferred calls run on the way out instead of being
	// stopped by the same flag at their own first statement.
	if in.sh.Interrupted() && in.sh.TakeInterrupt() {
		return control{}, shellexec.ErrInterrupted
	}
	switch n := st.(type) {
	case *ast.EmptyStmt:
		return control{}, nil

	case *ast.ExprStmt:
		call, isCall := n.X.(*ast.CallExpr)
		if isCall {
			if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "__shell" {
				return in.runShellStmt(env, call)
			}
		}
		vals, err := in.evalExpr(env, n.X)
		if err != nil {
			return control{}, err
		}
		// A call in statement position discards its results, and that used
		// to include its error -- so `mayFail()` succeeded silently while
		// `v := mayFail()` on the same function aborted the script.
		//
		// The inconsistency was with grsh's OWN rule, not with Go's. Go
		// discards it here too, but Go also does not abort on the
		// assignment form; grsh does, deliberately, because a shell that
		// keeps going after a failure is the thing shells are criticised
		// for. Adding a variable to a call should not be what decides
		// whether a failure is noticed.
		//
		//	mayFail()          aborts
		//	v := mayFail()     aborts
		//	_ = mayFail()      ignored — naming it is the opt-out
		//	err := mayFail()   binds err, script decides
		//
		// $(...) is exempt for the reason it always was: a non-zero exit
		// is data there, reported through status().
		//
		// The cost of the rule is that a call whose PURPOSE is to build an
		// error -- a bare `errors.New("x")`, which does nothing either way
		// -- now aborts. There is no way to tell that apart from a call
		// that failed, and the shape is meaningless code in both languages.
		if isCall && !isCaptureCall(n.X) && len(vals) > 0 {
			// Mirrors assignRHS: a nil error arrives as an untyped nil
			// Value, so a successful assertion already means non-nil.
			if last, ok := vals[len(vals)-1].(error); ok && last != nil {
				return control{}, in.wrapAt(n.X, last)
			}
		}
		return control{}, nil

	case *ast.AssignStmt:
		return control{}, in.assign(env, n)

	case *ast.IncDecStmt:
		cur, err := in.eval1(env, n.X)
		if err != nil {
			return control{}, err
		}
		op := token.ADD
		if n.Tok == token.DEC {
			op = token.SUB
		}
		nv, err := in.binaryOp(n, op, cur, 1)
		if err != nil {
			return control{}, err
		}
		return control{}, in.setLValue(env, n.X, nv)

	case *ast.IfStmt:
		// The extra scope exists solely to hold `if v := f(); ...`, so it
		// is built only when there is an init to hold. A condition cannot
		// declare anything, so with no init the enclosing scope serves.
		scope := env
		if n.Init != nil {
			scope = NewEnv(env)
			if _, err := in.evalStmt(scope, n.Init); err != nil {
				return control{}, err
			}
		}
		cond, err := in.evalBool(scope, n.Cond)
		if err != nil {
			return control{}, err
		}
		// Body is always an *ast.BlockStmt and Else is always a block or
		// another if -- go/parser admits nothing else -- and each opens a
		// scope of its own on the way in. Wrapping here too added a link
		// that every identifier lookup below had to walk past and that
		// nothing was ever defined into.
		if cond {
			return in.evalStmt(scope, n.Body)
		}
		if n.Else != nil {
			return in.evalStmt(scope, n.Else)
		}
		return control{}, nil

	case *ast.BlockStmt:
		scope := NewEnv(env)
		for _, s := range n.List {
			ctl, err := in.evalStmt(scope, s)
			if err != nil || ctl.kind != ctlNone {
				return ctl, err
			}
		}
		return control{}, nil

	// A loop the walker reaches is handed to the compiled evaluator: a
	// loop is where a statement runs many times, so it is where compiling
	// pays for itself (compile.go). The prologue above has already run, so
	// the loop's compiled core starts at what evalFor/evalRange do first.
	// evalFor and evalRange stay as the walker's own versions, which
	// GRSH_INTERP=walk still runs, for checking the compiled ones.
	case *ast.ForStmt:
		if !in.walkOnly {
			return in.loopCode(n)(in, env)
		}
		return in.evalFor(env, n)

	case *ast.RangeStmt:
		if !in.walkOnly {
			return in.loopCode(n)(in, env)
		}
		return in.evalRange(env, n)

	case *ast.LabeledStmt:
		// `outer:` followed by a loop or switch. The label rides to that
		// statement in in.label; see takeLabel.
		//
		// Go also allows a label on any other statement (to break out of a
		// labeled block, or as a goto target). Those are refused rather
		// than ignored: a label that silently did nothing is the bug this
		// case exists to fix -- `continue outer` used to run as a plain
		// `continue`, on the inner loop, and print wrong answers.
		switch n.Stmt.(type) {
		case *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt, *ast.TypeSwitchStmt:
			in.label = n.Label.Name
			return in.evalStmt(env, n.Stmt)
		}
		return control{}, in.errAt(n, "label "+n.Label.Name+": a label is supported only on a for, range or switch statement")

	case *ast.BranchStmt:
		label := ""
		if n.Label != nil {
			label = n.Label.Name
		}
		switch n.Tok {
		case token.BREAK:
			return control{kind: ctlBreak, label: label}, nil
		case token.CONTINUE:
			return control{kind: ctlContinue, label: label}, nil
		case token.FALLTHROUGH:
			// The legal one -- last in an expression switch's clause -- is
			// taken by runCaseBody before it gets here.
			return control{}, in.errAt(n, "fallthrough statement out of place")
		}
		return control{}, in.errAt(n, n.Tok.String()+" is not supported yet")

	case *ast.ReturnStmt:
		var vals []Value
		multi := false
		if len(n.Results) == 1 {
			// Only these can yield several values, and all of them are
			// passed on: `return g()`. callClosure fits them to what the
			// function declares (fitReturn).
			switch ast.Unparen(n.Results[0]).(type) {
			case *ast.CallExpr, *ast.TypeAssertExpr:
				multi = true
			}
		}
		if multi {
			vs, err := in.evalExpr(env, n.Results[0])
			if err != nil {
				return control{}, err
			}
			vals = vs
		} else if len(n.Results) > 0 {
			vals = in.takeRet(len(n.Results))
			for i, r := range n.Results {
				v, err := in.eval1(env, r)
				if err != nil {
					return control{}, err
				}
				vals[i] = v
			}
		}
		// Recorded AFTER the results are evaluated, so a call inside
		// them (`return g()`) cannot leave its own return here. Read only
		// by callClosure, to position a failed named-result assignment.
		in.lastReturn = n
		return control{kind: ctlReturn, vals: vals}, nil

	case *ast.DeclStmt:
		return control{}, in.evalDecl(env, n)

	case *ast.SwitchStmt:
		return in.evalSwitch(env, n)

	case *ast.TypeSwitchStmt:
		return in.evalTypeSwitch(env, n)

	case *ast.DeferStmt:
		// Go semantics: callee and arguments evaluate now, call runs at
		// frame exit.
		fnV, err := in.eval1(env, n.Call.Fun)
		if err != nil {
			return control{}, err
		}
		args, err := in.evalArgsFor(env, n.Call, fnV, 0, exprText(n.Call.Fun))
		if err != nil {
			return control{}, err
		}
		if len(in.frames) == 0 {
			return control{}, in.errAt(n, "internal: defer outside a frame")
		}
		// Addressed only now, after the callee and arguments are
		// evaluated. Those may call functions, and each call's push can
		// move in.frames (frames are values; see frame).
		d := deferredCall{node: n.Call, fn: fnV, args: args}
		if c := in.sh.Cleanups(); c != nil {
			d.mark = c.Deferred(in.locOf(n), in.deferText(n))
		}
		f := &in.frames[len(in.frames)-1]
		f.defers = append(f.defers, d)
		return control{}, nil

	default:
		return control{}, in.errAt(st, fmt.Sprintf("%T is not supported yet", st))
	}
}

// clauseVars returns the names `for i := 0; ...` DECLARES, or nil.
//
// Only `:=` declares. `for i = 0; ...` assigns to a binding that already
// exists further out, and there is nothing per-iteration about a variable
// the loop does not own -- Go treats that form the old way too.
func clauseVars(n *ast.ForStmt) []string {
	as, ok := n.Init.(*ast.AssignStmt)
	if !ok || as.Tok != token.DEFINE {
		return nil
	}
	var names []string
	for _, lhs := range as.Lhs {
		if id, ok := lhs.(*ast.Ident); ok && id.Name != "_" {
			names = append(names, id.Name)
		}
	}
	return names
}

// loopCaptures reports whether anything in the loop could still be
// holding a clause variable's cell after its iteration ends.
//
// Two things can: a *ast.FuncLit, whose Closure retains the *Env, and
// `&` (N-005), whose pointer to a variable names the scope holding it. A
// value copied into a container is copied (structs included, since Round
// 6), so nothing else outlives the iteration.
//
// Any `&` counts, not only `&i`: the scan is syntactic and cheap, and an
// `&` the copy turns out not to need costs a scope per iteration, which
// is the price every closure-holding loop already pays.
//
// A third thing takes an address without writing `&`: a pointer-receiver
// method called on the clause variable, or on a struct inside it --
// `for c := (C{}); ...; { c.Keep() }` is Go's `(&c).Keep()`, and
// `w.In.Keep()` is `(&w.In).Keep()`. Whether `.Keep` is a pointer method
// is not syntax, so ptrMethodOnClause answers it from the value the
// clause variable holds now, when Init has run and before the first
// iteration (N-049). A struct's type cannot change under a typed `:=`,
// so the answer at the start is the answer for the whole loop.
//
// The whole ForStmt is scanned, not just the body, because a literal in
// the cond or the post captures exactly as one in the body does.
func (in *Interp) loopCaptures(n *ast.ForStmt, clause *Env) bool {
	found := false
	ast.Inspect(n, func(node ast.Node) bool {
		if found {
			return false
		}
		if _, ok := node.(*ast.FuncLit); ok || isAddrOf(node) || in.ptrMethodOnClause(node, clause) {
			found = true
			return false
		}
		return true
	})
	return found
}

// ptrMethodOnClause reports whether node is a call of a pointer-receiver
// method on storage that belongs to one of the loop's clause variables --
// the call that takes that variable's address implicitly.
//
// Only a script struct's declared methods matter. A registry value's
// pointer method runs on a reflect copy and hands the script nothing
// that names the binding, and a call through a pointer reaches storage
// the variable does not own. A func-typed FIELD called like a method
// (`c.OnDone()`) is a field, not a method, and is skipped before the
// method table is consulted -- that lookup builds a string.
//
// It runs once per loop start, for every call in the loop, so the cheap
// questions come first: an ordinary call's receiver is a package name or
// a variable from further out, and clauseStorage turns either away with
// one scan of the clause scope's few bindings.
func (in *Interp) ptrMethodOnClause(node ast.Node, clause *Env) bool {
	call, ok := node.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	sv, ok := clauseStorage(sel.X, clause).(*StructVal)
	if !ok || sv == nil {
		return false
	}
	if _, isField := sv.Type.Index[sel.Sel.Name]; isField {
		return false
	}
	cl, ok := in.lookupMethod(sv.Type.Name, sel.Sel.Name)
	return ok && methodHasPtrRecv(cl)
}

// clauseStorage is the value x names when x is storage INSIDE one of the
// clause scope's variables -- the variable itself, a struct field of it,
// or an array element of it, at any depth -- and nil otherwise.
//
// The walk stops at anything the variable only REFERS to. A slice's or a
// map's elements, and a pointer's target, are shared by every copy of
// the variable in Go too, so the per-iteration copy would not separate
// them and a method on one of them is no reason to make it. An array is
// the opposite: its elements are part of the value, and copy with it.
//
// An array element is read at index 0 whatever x indexes by: only its
// TYPE is wanted, and every element of an array has the same one.
func clauseStorage(x ast.Expr, clause *Env) Value {
	switch t := x.(type) {
	case *ast.ParenExpr:
		return clauseStorage(t.X, clause)
	case *ast.Ident:
		if i := clause.find(t.Name); i >= 0 {
			return clause.vars[i].val
		}
	case *ast.SelectorExpr:
		if sv, ok := clauseStorage(t.X, clause).(*StructVal); ok && sv != nil {
			if i, ok := sv.Type.Index[t.Sel.Name]; ok {
				return sv.Vals[i]
			}
		}
	case *ast.IndexExpr:
		if rv := reflect.ValueOf(clauseStorage(t.X, clause)); rv.Kind() == reflect.Array && rv.Len() > 0 {
			return fromStore(rv.Index(0))
		}
	}
	return nil
}

func (in *Interp) evalFor(env *Env, n *ast.ForStmt) (control, error) {
	// Taken before anything else runs: Init or Cond may call a function
	// containing loops of its own, and they must not see this one's label.
	label := in.takeLabel()

	// The clause scope holds the loop variable from `for i := 0; ...`. A
	// condition-only or bare for declares nothing, so it needs no scope.
	//
	// Under Go 1.22 semantics this scope is no longer where the body
	// reads i from -- it is the HOLDER that carries i between iterations,
	// each of which gets a cell of its own. See below.
	scope := env
	if n.Init != nil {
		scope = NewEnv(env)
		if _, err := in.evalStmt(scope, n.Init); err != nil {
			return control{}, err
		}
	}

	// Go 1.22 made the clause variable per-iteration, so three closures
	// made in three iterations observe three values. grsh used to declare
	// it once and share it -- pre-1.22 semantics, and an asymmetry with
	// range, which has always built a fresh scope per iteration.
	//
	// The copy is only taken when a closure could actually observe it.
	// With no func literal anywhere in the loop, nothing can outlive the
	// iteration that made it, so the shared cell is indistinguishable
	// from per-iteration cells -- and skipping the copy keeps the plain
	// loop at the allocation count TestLoopAllocationShape pins.
	var vars []string
	if n.Init != nil && in.loopCaptures(n, scope) {
		vars = clauseVars(n)
	}

	// first gates the post statement, which under this scheme runs at the
	// TOP of every iteration but the first rather than at the bottom of
	// each. That is not a stylistic rearrangement -- it is the whole
	// point. Running `i++` at the bottom would advance the cell the
	// iteration's own closures captured, and print 1 2 3 where Go prints
	// 0 1 2. Each iteration must increment ITS OWN copy, before its
	// condition is tested against it:
	//
	//	holder ─copy─> iter ─post─> ─cond─> ─body─> ─copy back─> holder
	//	                 ^                     ^
	//	                 the cell closures made here capture; it is
	//	                 never touched again once the body returns
	//
	// On the shared-cell path the two orders are identical: the sequence
	// is cond, body, post, cond, body, post either way.
	first := true
	for i := 0; ; i++ {
		if in.loopLimit > 0 && i >= in.loopLimit {
			return control{}, in.errAt(n, fmt.Sprintf("loop iteration limit exceeded (%d)", in.loopLimit))
		}
		// A loop with an EMPTY body runs no statements, so evalStmt's
		// interrupt check never fires inside it: `for {}` and
		// `for !ready() {}` would spin unstoppably. Checking at the head
		// covers them.
		if in.sh.Interrupted() && in.sh.TakeInterrupt() {
			return control{}, shellexec.ErrInterrupted
		}

		// iter parents to env rather than to scope because it re-declares
		// everything scope holds: scope is built fresh and only Init runs
		// in it, and Init declares only through the `:=` clauseVars reads.
		// So the lookup chain stays the depth it was.
		//
		// Each iteration's cell is a COPY of the holder's value, made the
		// way any store copies (copyOnStore), and keeps the holder's
		// declared type. Sharing the value was enough for an int, but a
		// struct is held by pointer: every iteration's cell would have
		// named one *StructVal, the post's `c.N++` would have written
		// through all of them, and a `&c` kept from iteration 0 would have
		// read the last iteration's fields (N-049). Without the type, a
		// capturing loop's `i = "s"` went through where the same loop
		// without a closure refused it.
		iter := scope
		if len(vars) > 0 {
			iter = NewEnv(env)
			for _, name := range vars {
				if i := scope.find(name); i >= 0 {
					b := &scope.vars[i]
					iter.DefineTyped(name, copyOnStore(b.val), b.typ)
				}
			}
		}

		// The post statement must not move the Go-ran-last stamp (see
		// evalStmt). It is loop machinery, not a statement of the script's,
		// and it always runs after the final body pass. Stamping it would
		// let `i++` erase the status of a command that ended the body.
		// bash's `for ((i=0;i<2;i++)); do false; done` leaves 1, and so
		// does this (N-027). The stamp is saved and restored around the
		// whole post, so this also covers a post like `x = step(x)`, which
		// runs a Go func whose own statements stamp as they start.
		if !first && n.Post != nil {
			stamp := in.sh.GoStmtSeq
			_, err := in.evalStmt(iter, n.Post)
			in.sh.GoStmtSeq = stamp
			if err != nil {
				return control{}, err
			}
		}
		first = false

		if n.Cond != nil {
			ok, err := in.evalBool(iter, n.Cond)
			if err != nil {
				return control{}, err
			}
			if !ok {
				break
			}
		}
		// n.Body is an *ast.BlockStmt, so evalStmt opens the fresh
		// per-iteration scope itself. Wrapping here as well allocated a
		// second Env -- and its map -- on EVERY iteration, for a scope no
		// declaration could ever reach: a `:=` in the body lands in the
		// block's scope, one level in.
		ctl, err := in.evalStmt(iter, n.Body)
		if err != nil {
			return control{}, err
		}
		// A labeled break or continue aimed at an ENCLOSING statement is
		// not this loop's to act on: it leaves the loop like a return
		// does and keeps unwinding until the statement that owns the
		// label takes it.
		//
		//	outer:
		//	for ... {            <- owns "outer": acts on it
		//	    for ... {        <- sees `continue outer`, passes it up
		//	        continue outer
		//
		// An unlabeled one, or one carrying this loop's own label, is
		// handled here exactly as before.
		if ctl.kind == ctlBreak {
			if ctl.passes(label) {
				return ctl, nil
			}
			break
		}
		if ctl.kind == ctlReturn {
			return ctl, nil
		}
		if ctl.kind == ctlContinue && ctl.passes(label) {
			return ctl, nil
		}

		// The copy back is what carries the iteration's final value into
		// the next one. It sits after the break and return checks because
		// the clause variable does not outlive the loop, so a value copied
		// back on the way out could never be read. `continue` DOES reach
		// it -- a continued iteration still advances the loop.
		for _, name := range vars {
			v, _ := iter.Get(name)
			scope.Set(name, v)
		}
	}
	return control{}, nil
}

func (in *Interp) evalRange(env *Env, n *ast.RangeStmt) (control, error) {
	label := in.takeLabel() // before n.X is evaluated; see evalFor
	x, err := in.eval1(env, n.X)
	if err != nil {
		return control{}, err
	}
	// iterate runs one iteration body; the bool result means "keep going".
	var ret control
	// Whether the clause declares decides whether each iteration needs a
	// scope, and it cannot change between iterations -- so decide once,
	// outside the loop, rather than re-deriving it from the AST every
	// time round.
	declares := rangeVarsDeclare(n)
	iterate := func(k, v Value) (bool, error) {
		// A fresh scope per iteration is what gives `for _, v := range`
		// closures a v of their own -- Go 1.22 semantics, which the
		// for-clause above now matches too. Range got there first, and the
		// two disagreeing was the pin that Round 6 settled; both are still
		// pinned in scope_test.go, now for agreeing.
		//
		// It earns that allocation only when there is a binding to put in
		// it: the `for i, v = range` form assigns to bindings that already
		// exist further out, and `for range xs` binds nothing at all.
		//
		// Note the gate is NOT the for-clause's capture scan. Range always
		// pays, because it declares into the scope on every iteration
		// anyway -- there is no cheaper shared-cell path here to fall back
		// to, which is why this side never had the question.
		scope := env
		if declares {
			scope = NewEnv(env)
		}
		if err := in.bindRangeVar(scope, n.Key, n.Tok, k); err != nil {
			return false, err
		}
		if err := in.bindRangeVar(scope, n.Value, n.Tok, v); err != nil {
			return false, err
		}
		ctl, err := in.evalStmt(scope, n.Body)
		if err != nil {
			return false, err
		}
		switch ctl.kind {
		case ctlBreak:
			// Stop iterating either way; a break labeled for an outer
			// statement is additionally handed back so it keeps going.
			if ctl.passes(label) {
				ret = ctl
			}
			return false, nil
		case ctlContinue:
			if ctl.passes(label) {
				ret = ctl
				return false, nil
			}
		case ctlReturn:
			ret = ctl
			return false, nil
		}
		return true, nil
	}
	if err := in.rangeOver(n, x, iterate); err != nil {
		return control{}, err
	}
	return ret, nil
}

func (in *Interp) bindRangeVar(scope *Env, e ast.Expr, tok token.Token, v Value) error {
	if e == nil {
		return nil
	}
	id, ok := e.(*ast.Ident)
	if !ok {
		return in.errAt(e, "range variable must be an identifier")
	}
	if id.Name == "_" {
		return nil
	}
	// The range variable is a storage location too: `for _, v := range xs`
	// over a slice of structs binds a COPY each iteration, so writing to
	// v.Field does not reach back into xs -- which is what Go does, and
	// the reason `for i := range xs { xs[i].F = 1 }` is the spelling that
	// mutates.
	v = copyOnStore(v)
	if tok == token.DEFINE {
		scope.Define(id.Name, v)
		return nil
	}
	if !scope.Set(id.Name, v) {
		return in.errAt(e, "undefined: "+id.Name)
	}
	return nil
}

// rangeVarsDeclare reports whether a range clause introduces a binding:
// `:=` with at least one variable that is not blank. The `=` form targets
// existing bindings and `for range x` names nothing, and neither needs a
// scope to put a name in.
func rangeVarsDeclare(n *ast.RangeStmt) bool {
	if n.Tok != token.DEFINE {
		return false
	}
	return namesABinding(n.Key) || namesABinding(n.Value)
}

// namesABinding is true for a real identifier -- not nil, not blank.
func namesABinding(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	return ok && id.Name != "_"
}
