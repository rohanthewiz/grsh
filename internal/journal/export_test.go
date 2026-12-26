package journal

import (
	"maps"
	"reflect"
	"slices"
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
