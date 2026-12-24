package builtins

import (
	"fmt"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func newTestExecution() *Execution {
	registry := NewRegistry()
	return newTestExecutionForSession(NewSession(registry, NoHost()))
}

func newTestExecutionForSession(session *Session) *Execution {
	return session.NewExecution(task.NewContext(), nil)
}

// testWizardProgrammer is the programmer setProgrammerWizard gives a context
// that has none.
const testWizardProgrammer types.ObjID = 90

// setProgrammerWizard sets the wizard flag of ctx's programmer in the live
// store, creating the store and the programmer object when the fixture has
// none; a context with no programmer gets testWizardProgrammer. Wizard
// authority is read live from the flag, so a test that needs a wizard
// programmer must give it a real object. A fixture failure panics so that
// helpers without a testing.TB can use it.
func setProgrammerWizard(ctx *task.Context, wizard bool) {
	if ctx.Programmer < 0 {
		if !wizard {
			return
		}
		ctx.Programmer = testWizardProgrammer
	}
	if ctx.Store == nil {
		ctx.Store = dbstore.NewStore()
	}
	if !ctx.Store.DirectTxn().Valid(ctx.Programmer) {
		if err := ctx.Store.Add(dbstore.NewObject(ctx.Programmer, ctx.Programmer)); err != nil {
			panic(fmt.Sprintf("add programmer #%d: %v", ctx.Programmer, err))
		}
	}
	if ctx.Store.DirectTxn().IsWizard(ctx.Programmer) == wizard {
		return
	}
	if ec := ctx.Store.DirectTxn().SetObjectFlag(ctx.Programmer, dbstore.FlagWizard, wizard); ec != types.E_NONE {
		panic(fmt.Sprintf("set wizard flag on #%d: %v", ctx.Programmer, ec))
	}
}

func configureTestHost(session *Session, configure func(*Host)) {
	host := session.Host()
	configure(&host)
	session.ConfigureHost(host)
}
