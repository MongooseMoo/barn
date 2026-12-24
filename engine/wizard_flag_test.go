package engine

import (
	"fmt"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// setTestWizardFlag sets id's wizard flag in store's live state. Wizard
// authority is read live from the programmer's flag, so a test that runs as a
// wizard (or not) sets the flag on its programmer. Granting adds the object
// when the store has none; clearing a missing object does nothing. A fixture
// failure panics so that helpers without a testing.TB can use it.
func setTestWizardFlag(store *dbstore.Store, id types.ObjID, wizard bool) {
	live := store.DirectTxn()
	if !live.Valid(id) {
		if !wizard {
			return
		}
		if err := store.Add(dbstore.NewObject(id, id)); err != nil {
			panic(fmt.Sprintf("add programmer #%d: %v", id, err))
		}
		live = store.DirectTxn()
	}
	if live.IsWizard(id) == wizard {
		return
	}
	if ec := live.SetObjectFlag(id, dbstore.FlagWizard, wizard); ec != types.E_NONE {
		panic(fmt.Sprintf("set wizard flag on #%d: %v", id, ec))
	}
}

// testWizardProgrammer is the programmer makeTestWizard gives a context that
// has none.
const testWizardProgrammer types.ObjID = 90

// makeTestWizard makes ctx's programmer a wizard in store, or in ctx.Store
// when store is nil (creating one when the context has none); a context with
// no programmer gets testWizardProgrammer. Call it before the task's snapshot
// begins, or the snapshot will not see the flag.
func makeTestWizard(ctx *task.Context, store *dbstore.Store) {
	if store == nil {
		if ctx.Store == nil {
			ctx.Store = dbstore.NewStore()
		}
		store = ctx.Store
	}
	if ctx.Programmer < 0 {
		ctx.Programmer = testWizardProgrammer
	}
	setTestWizardFlag(store, ctx.Programmer, true)
}
