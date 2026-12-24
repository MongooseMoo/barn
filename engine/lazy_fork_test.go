package engine

import (
	"testing"

	"github.com/MongooseMoo/barn/bytecode"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// The timed loop from #2530. Each operation queues a fresh batch of timers.
const delayedForkLoop = "for i in [1..300] fork (100) x = 1; endfork endfor"

func TestDelayedForksWaitWithoutVM(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	defer rt.Stop()
	out := rt.Eval(0, []string{"fork parent (0)", "t = ftime(1);", delayedForkLoop,
		"#0.write_value = ftime(1) - t;", "endfork", "return parent;"})
	if out.Result.Flow != types.FlowReturn || rt.ProcessReadyTasks() != 1 {
		t.Fatalf("creating timers: %+v", out)
	}
	timers := rt.taskManager.Unfinished()
	if len(timers) != 300 {
		t.Fatalf("got %d timers, want 300", len(timers))
	}
	for _, timer := range timers {
		if _, saved := timer.catalogContinuation(); !saved {
			t.Fatalf("catalog scan would skip timer %d", timer.ID)
		}
		if timer.VM() != nil || !timer.ForkNotStarted() || !taskIsConflictRetryable(timer) {
			t.Fatalf("timer %d: VM installed=%t, unstarted=%t, retryable=%t",
				timer.ID, timer.VM() != nil, timer.ForkNotStarted(), taskIsConflictRetryable(timer))
		}
	}
}

func TestWaitingForkEnvironment(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	defer rt.Stop()
	out := rt.Eval(0, []string{
		"marker = 73;",
		"fork child (0) return {marker, child}; endfork",
		"marker = 99; return child;",
	})
	if out.Result.Flow != types.FlowReturn {
		t.Fatalf("creating child: %+v", out)
	}
	id := out.Result.Val.Int()
	child := rt.GetTask(id)
	queued, suspended := rt.TaskSnapshots()
	if child == nil || len(queued) != 1 || queued[0].Fork == nil || len(suspended) != 0 {
		t.Fatalf("expected one queued fork, got %d queued, %d suspended", len(queued), len(suspended))
	}
	vars := child.ToQueuedTaskInfo(true).Get(11)
	for name, want := range map[string]int64{"marker": 73, "child": id} {
		got, ok := vars.MapGet(types.NewStr(name))
		saved := queued[0].Fork.Variables[name]
		if !ok || !got.Equal(types.NewInt(want)) || !saved.Equal(got) {
			t.Fatalf("%s: listed %v, saved %v, want %d", name, got, saved, want)
		}
	}
	if child.VM() != nil {
		t.Fatal("queue inspection or checkpoint created a VM")
	}
	want := types.NewList([]types.Value{types.NewInt(73), types.NewInt(id)})
	if rt.ProcessReadyTasks() != 1 || child.Result.Flow != types.FlowReturn || !child.Result.Val.Equal(want) {
		t.Fatalf("fork returned %+v, want %v", child.Result, want)
	}
}

func TestWaitingForkRoots(t *testing.T) {
	rt := NewRuntime(newBoundaryTestStore(t))
	defer rt.Stop()
	prog := compileTestProgram(t, rt.registry, "return {held, child};")
	parent := NewTaskFull(6100, 0, prog, 1000, 1)
	receiver := types.NewWaif(7, 3)
	id := rt.CreateForkedTask(&parent.State, &types.ForkInfo{
		Body:  &bytecode.ForkBody{Parent: prog, Length: len(prog.Code)},
		Delay: 100, ThisValue: receiver,
		VarName: "child",
		Variables: map[string]types.Value{
			"held":  types.NewList([]types.Value{types.NewAnon(42)}),
			"child": types.NewAnon(43), // replaced by the integer task ID
		},
	})
	check := func(refs map[types.ObjID]struct{}, waifs []types.Value, ok bool) {
		t.Helper()
		if _, held := refs[42]; !ok || !held || len(refs) != 1 || len(waifs) != 1 || !waifs[0].Identical(receiver) {
			t.Fatalf("waiting fork roots: anon=%v waifs=%v ok=%t", refs, waifs, ok)
		}
	}
	check(rt.collectAllGCRefs())
	check(rt.collectSiblingGCRefs(&parent.State))
	refs, ok := rt.collectExplicitGlobalGCSiblingRefs(&parent.State)
	if _, held := refs[42]; !ok || !held || len(refs) != 1 {
		t.Fatalf("global GC roots: %v, want only 42, ok=%t", refs, ok)
	}
	child := rt.GetTask(id)
	child.Kill()
	refs, waifs, ok := rt.collectAllGCRefs()
	if !ok || len(refs) != 0 || len(waifs) != 0 || child.VM() != nil {
		t.Fatalf("killed timer: anon=%v waifs=%v ok=%t VM installed=%t", refs, waifs, ok, child.VM() != nil)
	}
}

func BenchmarkQueueDelayedForks(b *testing.B) {
	for b.Loop() {
		b.StopTimer()
		store := dbstore.NewStore()
		if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
			b.Fatal(err)
		}
		rt := NewRuntime(store)
		b.StartTimer()
		out := rt.Eval(0, []string{delayedForkLoop, "return 1;"})
		b.StopTimer()
		if out.Result.Flow != types.FlowReturn || rt.taskManager.Len() != 300 {
			b.Fatalf("queued %d tasks: %+v", rt.taskManager.Len(), out)
		}
		rt.Stop()
		b.StartTimer()
	}
	b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*300), "ns/fork")
}
