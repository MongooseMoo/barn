package engine

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// A wizard's verb that sets its player variable gives that player to the verbs
// it calls. eval() takes the player of the verb that calls it, and ignores that
// verb's own reassignment.
func TestEvalUsesCallersPlayer(t *testing.T) {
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
	program := compileTestProgram(t, s.registry, `x = create(#-1);
add_verb(x, {#0, "rxd", "called"}, {"this", "none", "this"});
set_verb_code(x, "called", {"return {player, eval(\"return player;\")[2], eval(\"return callers()[1][5];\")[2]};"});
add_verb(x, {#0, "rxd", "caller"}, {"this", "none", "this"});
set_verb_code(x, "caller", {"player = this;", "return {@this:called(), eval(\"return player;\")[2]};"});
return x:caller();`)
	running := s.GetTask(s.CreateBackgroundTask(0, program, 0))
	makeTestWizard(running.Context, store)
	for pass := 0; pass < 8 && running.GetState() != task.TaskCompleted && running.GetState() != task.TaskKilled; pass++ {
		s.ProcessReadyTasks()
	}
	if got := running.Result; got.Flow != types.FlowReturn || got.Val.String() != "{#1, #1, #1, #0}" {
		t.Fatalf("flow %v value %v error %v, want {#1, #1, #1, #0}", got.Flow, got.Val, got.Error)
	}
}
