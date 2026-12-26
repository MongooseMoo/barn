package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// chparents() and renumber() change the live store at once, so a task that ran
// one cannot be re-run. Setting a property back to the value it had before must
// not make such a task lose its commit to itself: the suspend() raised E_INVARG.
func TestTaskKeepsItsReadsAcrossChparents(t *testing.T) {
	for _, code := range []string{
		`d.p = 5; chparents(d, {b}); d.p = 0; chparents(d, {a}); d.p = 5; x = d.p; d.q = 1; suspend(0); return d.p - x;`,
		`n = create(d); n.p = 5; chparents(d, {b}); n.p = 0; chparents(d, {a}); n.p = 5; x = n.p; d.q = 1; suspend(0); return n.p - x;`,
		`d.p = 5; o = renumber(d); o.p = 0; o = renumber(o); o.p = 5; x = o.p; o.q = 1; suspend(0); return o.p - x;`,
		`d.p = 5; chparents(d, {b}); d.p = 0; chparents(d, {a}); d.p = 5; d.p = 6; x = d.p; suspend(0); return d.p - x;`,
	} {
		t.Run(code, func(t *testing.T) {
			store := dbstore.NewStore()
			root := dbstore.NewObjectBuilder(0)
			root.SetOwner(0)
			root.SetLocation(types.ObjNothing)
			root.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
			if err := store.Add(root.Build()); err != nil {
				t.Fatal(err)
			}
			s := NewRuntime(store)
			defer s.Stop()
			run := func(code string) types.Result {
				t.Helper()
				running := s.GetTask(s.CreateBackgroundTask(0, compileTestProgram(t, s.registry, code), 0))
				makeTestWizard(running.Context, store)
				for pass := 0; pass < 100 && running.GetState() != task.TaskCompleted && running.GetState() != task.TaskKilled; pass++ {
					s.ProcessReadyTasks()
				}
				return running.Result
			}
			setup := run(`a = create(#-1); add_property(a, "p", 0, {a, "rw"}); add_property(a, "q", 0, {a, "rw"}); b = create(a); d = create(a); d.p = 0; return {a, b, d};`)
			if setup.Flow != types.FlowReturn {
				t.Fatalf("setup = %+v", setup)
			}
			got := run("a = #1; b = #2; d = #3; " + code)
			if got.Flow != types.FlowReturn || got.Val.String() != "0" {
				t.Errorf("flow %v value %v error %v, want 0", got.Flow, got.Val, got.Error)
			}
		})
	}
}
