package engine

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"github.com/MongooseMoo/barn/vm"
)

func beginShutdownForTest(t *testing.T, runtime *Runtime, exec *vm.VM) <-chan struct{} {
	t.Helper()
	method := reflect.ValueOf(runtime).MethodByName("BeginShutdown")
	if !method.IsValid() {
		t.Fatal("Runtime.BeginShutdown is missing")
	}
	arg := reflect.Zero(method.Type().In(0))
	if exec != nil {
		arg = reflect.ValueOf(exec)
	}
	results := method.Call([]reflect.Value{arg})
	if len(results) != 1 {
		t.Fatalf("BeginShutdown returned %d values, want one readiness channel", len(results))
	}
	ready, ok := results[0].Interface().(<-chan struct{})
	if !ok {
		t.Fatalf("BeginShutdown result has type %T, want <-chan struct{}", results[0].Interface())
	}
	return ready
}

func TestEmptyCompletionAvoidsGlobalScans(t *testing.T) {
	for _, name := range []string{"lifecycle", "scheduler"} {
		t.Run(name, func(t *testing.T) {
			rt := NewRuntime(dbstore.NewStore())
			defer rt.Stop()
			tk := newReadyTestTask(t, rt.registry, 901, 0)
			rt.populateContextDependencies(tk.Context)
			mu := &rt.scheduler.mu
			if name == "lifecycle" {
				mu = &rt.lifecycle.Mu
			}
			mu.Lock()
			done := make(chan error, 1)
			go func() { done <- rt.runTask(tk) }()
			select {
			case err := <-done:
				mu.Unlock()
				if err != nil || tk.GetState() != task.TaskCompleted || !tk.Result.Val.Equal(types.NewInt(1)) {
					t.Fatalf("task state %v, result %v, error %v", tk.GetState(), tk.Result, err)
				}
			case <-time.After(2 * time.Second):
				mu.Unlock()
				<-done
				t.Fatalf("fresh return 1 task waited for the %s mutex", name)
			}
		})
	}
}

func BenchmarkEmptyCompletionFinalization(b *testing.B) {
	rt := NewRuntime(dbstore.NewStore())
	defer rt.Stop()
	tk := NewTaskFull(901, 0, nil, 1000, 1)
	exec := &vm.VM{}
	b.ReportAllocs()
	for b.Loop() {
		rt.beginFinalizationProducer()
		finalize := &boundaryFinalization{task: tk, held: types.NewInt(1)}
		rt.settleCompletedTaskFinalizations(tk.Context, exec, 0, false, true, finalize)
		rt.recycleConfinedDead(tk.Context, finalize.deadValues())
		rt.flushDeferredGC()
		rt.finishFinalizationProducer()
	}
}

func TestShutdownWaitsForProducerJoiningDuringPublication(t *testing.T) {
	rt := NewRuntime(dbstore.NewStore())
	defer rt.Stop()
	first, second := types.NewWaif(9, 3), types.NewWaif(9, 4)
	var got []types.Value
	rt.SetPendingFinalizationSink(func(values []types.Value) {
		if len(got) == 0 {
			if !rt.beginFinalizationProducer() {
				t.Fatal("second producer was not registered during publication")
			}
		}
		got = append(got, values...)
	})
	if !rt.beginFinalizationProducer() {
		t.Fatal("first producer was not registered before shutdown")
	}
	ready := rt.BeginShutdownWithRoots([]types.Value{first})
	rt.finishFinalizationProducer()
	select {
	case <-ready:
		t.Fatal("shutdown published while the second producer was active")
	default:
	}
	rt.BeginShutdownWithRoots([]types.Value{second})
	rt.finishFinalizationProducer()
	select {
	case <-ready:
		if len(got) != 2 || !got[0].Equal(first) || !got[1].Equal(second) {
			t.Fatalf("published roots %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("last producer failed to publish shutdown")
	}
}

func TestPublishedShutdownDoesNotTrackLateProducer(t *testing.T) {
	rt := NewRuntime(dbstore.NewStore())
	defer rt.Stop()
	<-rt.BeginShutdownWithRoots(nil)
	if rt.beginFinalizationProducer() {
		t.Fatal("producer registered after shutdown publication")
	}
	if got := rt.lifecycle.ActiveFinalizationProducers.Load(); got != 0 {
		t.Fatalf("publication already complete, still tracking %d producers", got)
	}
}

func TestBeginShutdownTransfersUnclaimedDeferredRoots(t *testing.T) {
	store := dbstore.NewStore()
	runtime := NewRuntime(store)
	t.Cleanup(runtime.Stop)
	waif := types.NewWaif(9, 3)
	runtime.AdoptPendingFinalizations([]types.Value{waif})
	var mu sync.Mutex
	var handedOff []types.Value
	runtime.SetPendingFinalizationSink(func(values []types.Value) {
		mu.Lock()
		handedOff = append(handedOff, values...)
		mu.Unlock()
	})

	ready := beginShutdownForTest(t, runtime, nil)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("shutdown roots were not published")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(handedOff) != 1 || !handedOff[0].Equal(waif) {
		t.Fatalf("shutdown handoff = %v, want WAIF root", handedOff)
	}
}

// Toast queues loaded pending values, runs #0:server_started, and only then
// enters the main loop that recycles them. A shutdown() from server_started
// therefore dumps every loaded value still pending, never recycled.
func TestHeldStartupFinalizationSurvivesFlushUntilReleased(t *testing.T) {
	store := newWaifRecycleStore(t, "recycle_called();")
	var recycleCalledBuiltin builtins.BuiltinFunc
	runtime := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("recycle_called", 0, 0, []int64{}, &recycleCalledBuiltin))
	t.Cleanup(runtime.Stop)
	recycled := 0
	recycleCalledBuiltin = func(*builtins.Execution, []types.Value) types.Result {
		recycled++
		return types.Ok(types.None)
	}

	waif := types.NewWaif(9, 3)
	runtime.HoldFinalizationUntilStarted()
	runtime.AdoptPendingFinalizations([]types.Value{waif})
	runtime.flushDeferredGC()
	if recycled != 0 {
		t.Fatalf("loaded WAIF recycled %d times before server_started returned", recycled)
	}

	runtime.ReleaseStartupFinalization()
	if recycled != 1 {
		t.Fatalf("loaded WAIF recycled %d times after release, want 1", recycled)
	}
}

func TestBeginShutdownCanonicalizesDeferredRoots(t *testing.T) {
	store := dbstore.NewStore()
	if err := store.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	tx := store.DirectTxn()
	newAnon := func() types.Value {
		t.Helper()
		id, ec := tx.CreateObject([]types.ObjID{0}, 0, true)
		if ec != types.E_NONE {
			t.Fatalf("create anonymous object: %v", ec)
		}
		return types.NewAnon(id)
	}
	taskOwnedAnon, capturedAnon, persistentAnon, orphanAnon := newAnon(), newAnon(), newAnon(), newAnon()
	persistentWaif, capturedWaif := types.NewWaif(0, 0), types.NewWaif(0, 0)
	for name, value := range map[string]types.Value{"anon": persistentAnon, "waif": persistentWaif} {
		if ec := tx.DefineProperty(0, name, dbstore.NewProperty(value, 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
			t.Fatalf("define %s: %v", name, ec)
		}
	}

	runtime := NewRuntime(store)
	t.Cleanup(runtime.Stop)
	runtime.HoldFinalizationUntilStarted()
	runtime.SetPendingFinalizationSink(store.AppendPendingFinalizations)
	ctx := task.NewContext()
	completed := NewTask(1, 0, 1000, 10)
	completed.SetState(task.TaskCompleted)
	exec := vm.NewVM(store, runtime.session)
	exec.Task = &completed.State
	exec.Push(capturedWaif)
	exec.Push(capturedAnon)
	runtime.deferPendingWaifs(ctx, []types.Value{persistentWaif}, exec)
	runtime.deferAnonGC(ctx, taskOwnedAnon.ID(), nil)
	runtime.deferAnonGC(ctx, persistentAnon.ID(), vm.NewVM(store, runtime.session))

	select {
	case <-runtime.BeginShutdown(nil):
	case <-time.After(time.Second):
		t.Fatal("shutdown roots were not published")
	}
	got := store.TakePendingFinalizations()
	for _, want := range []types.Value{capturedWaif, capturedAnon, orphanAnon} {
		found := false
		for _, root := range got {
			found = found || root.Equal(want)
		}
		if !found {
			t.Errorf("checkpoint pending roots %v omit %v", got, want)
		}
	}
	if len(got) != 3 {
		t.Errorf("checkpoint pending roots = %v, want only the captured WAIF and two orphan anonymous objects", got)
	}
}

func TestHeldStartupFinalizationIsHandedOffByShutdown(t *testing.T) {
	store := dbstore.NewStore()
	runtime := NewRuntime(store)
	t.Cleanup(runtime.Stop)
	var handedOff []types.Value
	runtime.SetPendingFinalizationSink(func(values []types.Value) { handedOff = append(handedOff, values...) })

	waif := types.NewWaif(9, 3)
	runtime.HoldFinalizationUntilStarted()
	runtime.AdoptPendingFinalizations([]types.Value{waif})
	runtime.flushDeferredGC()

	ready := beginShutdownForTest(t, runtime, nil)
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("shutdown roots were not published while finalization was held")
	}
	if len(handedOff) != 1 || !handedOff[0].Equal(waif) {
		t.Fatalf("shutdown handoff = %v, want the loaded WAIF", handedOff)
	}
}

// newWaifRecycleStore holds WAIF class #9, whose :recycle runs code as wizard #3.
func newWaifRecycleStore(t *testing.T, code string) *dbstore.Store {
	t.Helper()
	store := dbstore.NewStore()
	root := dbstore.NewObjectBuilder(9)
	root.SetOwner(3)
	root.SetFlags(dbstore.FlagWizard)
	if err := store.Add(root.Build()); err != nil {
		t.Fatalf("add WAIF class: %v", err)
	}
	wizard := dbstore.NewObjectBuilder(3)
	wizard.SetOwner(3)
	wizard.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
	if err := store.Add(wizard.Build()); err != nil {
		t.Fatalf("add recycle owner: %v", err)
	}
	verb := dbstore.NewVerb([]string{":recycle"}, 3,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{code})
	if _, errCode := store.AddVerb(9, verb); errCode != types.E_NONE {
		t.Fatalf("add recycle verb: %v", errCode)
	}
	return store
}

// A queued WAIF with no owning task (loaded, or queued by a suspend that
// pruned it from the task's ledger) has no other record, so a shutdown that
// lands mid-sweep must hand it off rather than drop it.
func TestDeferredWaifRecycleShutdownHandsOffUntaskedRemainder(t *testing.T) {
	store := newWaifRecycleStore(t, "recycle_returned(this); shutdown();")
	var recycleReturnedBuiltin builtins.BuiltinFunc
	runtime := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("recycle_returned", 1, 1, []int64{-1}, &recycleReturnedBuiltin))
	t.Cleanup(runtime.Stop)
	var recycled []types.Value
	recycleReturnedBuiltin = func(_ *builtins.Execution, args []types.Value) types.Result {
		recycled = append(recycled, args[0])
		return types.Ok(types.None)
	}
	readyResult := make(chan (<-chan struct{}), 1)
	configureTestHost(runtime.session, func(host *builtins.Host) {
		host.Shutdown = func(*builtins.Execution, string, bool) error {
			readyResult <- runtime.BeginShutdownWithRoots(nil)
			return nil
		}
	})
	first, second := types.NewWaif(9, 3), types.NewWaif(9, 3)
	runtime.AdoptPendingFinalizations([]types.Value{first, second})
	var handedOff []types.Value
	runtime.SetPendingFinalizationSink(func(values []types.Value) { handedOff = append(handedOff, values...) })

	runtime.flushDeferredGC()
	var ready <-chan struct{}
	select {
	case ready = <-readyResult:
	default:
		t.Fatal("shutdown hook did not receive a publication boundary")
	}
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("shutdown boundary did not publish after recycle returned")
	}
	if len(recycled) != 1 {
		t.Fatalf("recycled %v, want exactly one WAIF before shutdown", recycled)
	}
	want := first
	if recycled[0].Equal(first) {
		want = second
	}
	if len(handedOff) != 1 || !handedOff[0].Equal(want) {
		t.Fatalf("shutdown handoff = %v, want only the unrecycled WAIF %v", handedOff, want)
	}
}

func TestDeferredWaifRecycleShutdownReturnsBeforePublication(t *testing.T) {
	store := newWaifRecycleStore(t, "shutdown(); recycle_returned();")
	var recycleReturnedBuiltin builtins.BuiltinFunc
	runtime := newTestRuntimeWithBuiltins(t, store, testBuiltinSlot("recycle_returned", 0, 0, []int64{}, &recycleReturnedBuiltin))
	t.Cleanup(runtime.Stop)
	returned := make(chan struct{})
	var returnedOnce sync.Once
	recycleReturnedBuiltin = func(*builtins.Execution, []types.Value) types.Result {
		returnedOnce.Do(func() { close(returned) })
		return types.Ok(types.None)
	}
	readyResult := make(chan (<-chan struct{}), 1)
	configureTestHost(runtime.session, func(host *builtins.Host) {
		host.Shutdown = func(ctx *builtins.Execution, _ string, _ bool) error {
			var roots []types.Value
			if ctx.PendingFinalizations != nil {
				roots = ctx.PendingFinalizations()
			}
			readyResult <- runtime.BeginShutdownWithRoots(roots)
			return nil
		}
	})
	waif := types.NewWaif(9, 3)
	runtime.AdoptPendingFinalizations([]types.Value{waif})
	var handedOff []types.Value
	runtime.SetPendingFinalizationSink(func(values []types.Value) { handedOff = append(handedOff, values...) })

	runtime.flushDeferredGC()
	select {
	case <-returned:
	default:
		t.Fatal(":recycle did not continue after shutdown() returned")
	}
	var ready <-chan struct{}
	select {
	case ready = <-readyResult:
	default:
		t.Fatal("shutdown hook did not receive a publication boundary")
	}
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("shutdown boundary did not publish after recycle returned")
	}
	if len(handedOff) != 0 {
		t.Fatalf("already-recycled loaded root was handed off again: %v", handedOff)
	}
}
