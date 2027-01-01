package format

import (
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// anonymousStateBase is where the numbers that name anonymous objects in the
// saved state of create(), recreate() and recycle() begin, counting down
// (Toast objects.cc ANON_STATE_BASE). A permanent object is saved as its object
// number. An anonymous one is saved as this less one more than its number in
// the file, so this itself names the object of an invalid reference, #-1.
const anonymousStateBase = -1000

const stateObjectField = "oid = "

// anonymousValue is the anonymous object the file numbers id.
func (database *Database) anonymousValue(id types.ObjID) types.Value {
	if database.log != nil {
		return database.log.anonymousValue(id)
	}
	return types.NewAnon(store.LoadedAnonymousIdentity(id))
}

// anonymousState returns the number in the file of the anonymous object a saved
// builtin state names, or false when it names none.
func anonymousState(state string) (types.ObjID, bool) {
	_, number, _, ok := cutStateObject(state)
	if !ok || number > anonymousStateBase {
		return 0, false
	}
	return types.ObjID(anonymousStateBase - number - 1), true
}

// withAnonymousState is state naming the anonymous object numbered id.
func withAnonymousState(state string, id types.ObjID) string {
	before, _, after, ok := cutStateObject(state)
	if !ok {
		return state
	}
	return before + strconv.FormatInt(anonymousStateBase-(int64(id)+1), 10) + after
}

// cutStateObject splits a saved builtin state around its object number.
func cutStateObject(state string) (before string, number int64, after string, ok bool) {
	before, rest, found := strings.Cut(state, stateObjectField)
	if !found {
		return "", 0, "", false
	}
	after = strings.TrimLeft(rest, "-0123456789")
	number, err := strconv.ParseInt(rest[:len(rest)-len(after)], 10, 64)
	return before + stateObjectField, number, after, err == nil
}

// recyclingAnonymous returns the anonymous objects whose recycle() the tasks
// are in the middle of. Toast marks such an object FLAG_RECYCLED before it
// calls the object's recycle verb (objects.cc bf_recycle), and saves the mark.
// Barn holds it in the session instead (builtins Session.startRecycle). Without
// it Toast finishes the recycle() and then, when the last reference goes, frees
// the destroyed object's storage again and crashes (utils.cc complex_free_var).
func recyclingAnonymous(tasks []task.Snapshot) map[types.ObjID]struct{} {
	var recycling map[types.ObjID]struct{}
	add := func(object types.Value) {
		if !object.IsAnonymous() {
			return
		}
		if recycling == nil {
			recycling = make(map[types.ObjID]struct{})
		}
		recycling[object.Obj()] = struct{}{}
	}
	for index := range tasks {
		if tasks[index].VM == nil {
			continue
		}
		for _, frame := range tasks[index].VM.Frames {
			if frame.RecycleContinuation != nil {
				add(frame.RecycleContinuation.Object)
			}
			if frame.Native == nil {
				continue
			}
			for builtin := frame.Native.Builtin; builtin != nil; builtin = builtin.Inner {
				if builtin.Name == "recycle" {
					add(builtin.Anonymous)
				}
			}
		}
	}
	return recycling
}
