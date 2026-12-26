package journal

import "github.com/rohanthewiz/grsh/internal/shellexec"

// What each thing a script can call does to the world, or learns from it. A
// resumed run executes the script again from the top, and this is what decides
// which parts of it happen again:
//
//	class     on resume                      because
//	pure      call it                        the same arguments give the same result
//	observe   give the recorded value        the answer may have changed
//	act       do nothing, recorded result    it is done
//	process   call it                        it changes this process, a new one
//	print     say nothing                    it has been said
//	live      call it                        it reads what `process` ones rebuilt
//	shell     call it                        its commands are recorded one by one
//	sleep     do nothing                     the time has passed
//
// A plan (plan.go) goes by the same classes: it leaves out act and sleep.
//
// Every function has to be in here, by hand. There is no safe guess: taken for
// pure, a function that deletes files deletes them twice, and taken for act, one
// that sorts a slice leaves it unsorted. TestEveryFunctionHasAnEffect fails for
// one that was added to the registry and not to this list.
type effect string

const (
	pure    effect = "pure"
	observe effect = "observe"
	act     effect = "act"
	process effect = "process"
	print_  effect = "print"
	live    effect = "live"
	shell   effect = "shell"
	sleep   effect = "sleep"
)

// goEffects has the registry's functions as "pkg.Name", and the builtins
// (internal/builtins) by name alone.
var goEffects = index(map[effect][]string{
	pure: {
		"lines", "fields", "trim",
		"errors.New", "errors.Is", "errors.Unwrap", "errors.Join",
		"filepath.Join", "filepath.Base", "filepath.Dir", "filepath.Ext", "filepath.Clean", "filepath.Rel", "filepath.Match",
		"fmt.Sprintf", "fmt.Sprint", "fmt.Sprintln", "fmt.Errorf",
		"json.Marshal", "json.MarshalIndent", "json.Parse", "json.Valid",
		"math.Abs", "math.Ceil", "math.Floor", "math.Round", "math.Sqrt", "math.Pow", "math.Log", "math.Log2", "math.Log10",
		"math.Max", "math.Min", "math.Mod", "math.Inf", "math.NaN",
		"regexp.MatchString", "regexp.Compile", "regexp.MustCompile", "regexp.QuoteMeta",
		"serr.New", "serr.NewF", "serr.Wrap", "serr.WrapF", "serr.F", "serr.StringFromErr",
		// These three sort their argument in place, which has to happen again:
		// the slice is a new one.
		"sort.Strings", "sort.Ints", "sort.Float64s",
		"sort.StringsAreSorted", "sort.SearchStrings",
		"strconv.Atoi", "strconv.Itoa", "strconv.ParseFloat", "strconv.ParseBool", "strconv.FormatFloat", "strconv.Quote", "strconv.Unquote",
		"strings.Contains", "strings.ContainsAny", "strings.Count", "strings.EqualFold", "strings.Fields", "strings.HasPrefix",
		"strings.HasSuffix", "strings.Index", "strings.Join", "strings.LastIndex", "strings.Repeat", "strings.Replace",
		"strings.ReplaceAll", "strings.Split", "strings.SplitN", "strings.Title", "strings.ToLower", "strings.ToUpper",
		"strings.Trim", "strings.TrimLeft", "strings.TrimPrefix", "strings.TrimRight", "strings.TrimSpace", "strings.TrimSuffix",
		"strings.CutPrefix", "strings.CutSuffix", "strings.Cut",
		"time.Parse", "time.Unix",
	},
	observe: {
		"glob", "exists", "readFile", "readLine",
		"filepath.Glob",
		"os.ReadFile", "os.Getpid", "os.Hostname",
		"time.Now", "time.Since",
	},
	act: {
		"writeFile", "appendFile",
		"os.WriteFile", "os.Mkdir", "os.MkdirAll", "os.Remove", "os.RemoveAll", "os.Rename",
	},
	process: {
		"cd", "setenv", "errexit", "pipefail", "xtrace",
		"os.Setenv", "os.Unsetenv",
	},
	print_: {
		"fmt.Print", "fmt.Printf", "fmt.Println", "fmt.Fprint", "fmt.Fprintf", "fmt.Fprintln",
		"logger.Info", "logger.Debug", "logger.Warn", "logger.Err", "logger.LogErr",
	},
	live: {
		// The environment is live on purpose: a token that expired is the
		// commonest reason to resume, and the new one has to be seen.
		"env", "pwd", "args", "status", "ok",
		"os.Getenv", "os.Environ", "os.Getwd", "os.UserHomeDir", "os.TempDir",
		"filepath.Abs",
	},
	shell: {"sh", "capture"},
	sleep: {"time.Sleep"},
})

// kind is what an event is. The first six are steps of the shell, and the
// others are Go calls, and values that a command's words were made from.
type kind string

const (
	// kindRun is a pipeline with a program in it. It has a row from the moment
	// it starts, so that a crash leaves a row with no end: that command may or
	// may not have done its work.
	kindRun kind = "run"
	// kindJob is the same for a background job.
	kindJob kind = "job"
	// kindExec is `exec cmd`. It has no end if it works, since grsh is gone.
	kindExec kind = "exec"
	// kindQuick is a pipeline of nothing but builtins that print or test. It
	// has one row, at its end: it runs inside the shell, and there is no
	// stopping halfway.
	kindQuick kind = "quick"
	// kindShell is a builtin that changes the shell, or waits for its jobs. A
	// resumed run is a new shell, so these run again.
	kindShell kind = "shell"
	// kindSource is `source`, which runs again as well. The commands in the file
	// are events of their own, between its start and its end.
	kindSource kind = "source"

	kindObserve kind = "observe"
	kindAct     kind = "act"
)

// builtinKinds has every builtin of the shell. What is not in it is a program.
var builtinKinds = index(map[kind][]string{
	kindQuick: {"echo", "printf", "test", "[", "true", "false", ":", "pwd",
		"type", "history", "jobs", "command", "kill"},
	kindShell: {"cd", "export", "unset", "exit", "alias", "unalias",
		"wait", "fg", "bg", "pushd", "popd", "dirs"},
	kindSource: {"source", "."},
	kindExec:   {"exec"},
})

// index turns a list by class into a lookup by name.
func index[C ~string](byClass map[C][]string) map[string]C {
	out := map[string]C{}
	for c, names := range byClass {
		for _, n := range names {
			out[n] = c
		}
	}
	return out
}

// kindOf classifies a step. A pipeline is as weighty as its weightiest stage.
func kindOf(step *shellexec.Step) kind {
	if step.Background {
		return kindJob
	}
	k := kindQuick // a line of redirections alone, too: `> f` is over at once
	for _, stage := range step.Pipes[0] {
		argv := stage.Argv
		if len(argv) == 0 {
			continue
		}
		sk, isBuiltin := builtinKinds[argv[0]]
		switch {
		case !isBuiltin:
			return kindRun
		case argv[0] == "command" && len(argv) > 1 && argv[1][:min(1, len(argv[1]))] != "-":
			return kindRun // `command echo` is the program; `command -v` asks
		case argv[0] == "kill" && !hasJobSpec(argv[1:]):
			return kindRun // with a pid it is /bin/kill
		case sk != kindQuick:
			k = sk // alone in its pipeline: such a builtin cannot be a stage
		}
	}
	return k
}

func hasJobSpec(args []string) bool {
	for _, a := range args {
		if a != "" && a[0] == '%' {
			return true
		}
	}
	return false
}
