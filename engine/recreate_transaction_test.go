package engine

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func TestTransactionalRecreateRetriesAndInitializesOnce(t *testing.T) {
	s := protectedRedirectStore(t)
	s.AddRecycledSlot(4)
	if ec := s.DirectTxn().DefineProperty(1, "counter", dbstore.NewProperty(types.NewInt(0), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for _, verb := range []struct{ name, code string }{
		{"initialize", "this.counter = this.counter + 1; this.token = new_waif();"},
		{"allocate", "n = next_recycled_object(); wait_for_peer(); return recreate(n, #1);"},
	} {
		if _, ec := s.AddVerb(1, dbstore.NewVerb([]string{verb.name}, 2, dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
			dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, []string{verb.code})); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	if ec := s.DirectTxn().DefineProperty(1, "token", dbstore.NewProperty(types.NewInt(0), 2, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	var arrivals atomic.Int32
	both := make(chan struct{})
	wait := builtins.BuiltinFunc(func(*builtins.Execution, []types.Value) types.Result {
		switch arrivals.Add(1) {
		case 1:
			select {
			case <-both:
			case <-time.After(5 * time.Second):
				t.Error("second allocator could not read the same hole")
			}
		case 2:
			close(both)
		}
		return types.Ok(types.None)
	})
	rt := newTestRuntimeWithWorkersAndBuiltins(t, s, config.Options{ProtectWaifSlots: true}, 2, testBuiltinSlot("wait_for_peer", 0, 0, nil, &wait))
	var wg sync.WaitGroup
	var results [2]types.Value
	for i := range results {
		wg.Go(func() {
			r, err := rt.RunServerVerbTask(1, "allocate", nil, 2)
			if err != nil || r.Flow != types.FlowReturn {
				t.Errorf("allocate = %+v, %v", r, err)
				return
			}
			results[i] = r.Val
		})
	}
	wg.Wait()
	if arrivals.Load() < 3 || results[0] == results[1] {
		t.Fatalf("allocators returned %v in %d attempts", results, arrivals.Load())
	}
	for _, v := range results {
		if v != types.NewObj(3) && v != types.NewObj(4) {
			t.Fatalf("unexpected ID %v", v)
		}
		if c, ec := s.DirectTxn().PropertyValue(v.ID(), "counter"); ec != types.E_NONE || c != types.NewInt(1) {
			t.Fatalf("%v.counter = %v, %v", v, c, ec)
		}
		if w, ec := s.DirectTxn().PropertyValue(v.ID(), "token"); ec != types.E_NONE || w.Type() != types.TYPE_WAIF || w.Class() != v.ID() {
			t.Fatalf("%v.token = %v, %v", v, w, ec)
		}
	}
	if n := s.WaifCountByOwner(2); n != 2 {
		t.Fatalf("registered %d WAIFs, want two winning initializations", n)
	}
	if holds := rt.GateHolds(); len(holds) != 0 {
		t.Fatalf("exclusive gate holds: %+v", holds)
	}
	t.Logf("results=%v attempts=%d conflicts=%d", results, arrivals.Load(), s.CommitConflicts())
}

func TestTransactionalRecreateProtectsWaifSlots(t *testing.T) {
	s := protectedRedirectStore(t)
	s.AddRecycledSlot(5)
	w := types.NewWaif(3, 4)
	s.RegisterWaif(3, w)
	rt := NewRuntimeWithOptions(s, config.Options{ProtectWaifSlots: true})
	defer rt.Stop()
	got := rt.EvalCommandOutput(2, "return {next_recycled_object(), `recreate(#3, #-1) ! E_INVARG', `recreate(#4, #-1) ! E_INVARG'};")
	runtime.KeepAlive(w)
	if got != "{1, {#5, E_INVARG, E_INVARG}}" {
		t.Fatal(got)
	}
}

// A coarse read has already taken the exclusive gate here. A subsequent
// reset changes the meaning of the earlier scan even without changing the
// tombstone. That earlier answer must survive this same task's reset.
func TestRecycledSlotReadBeforeOwnReset(t *testing.T) {
	for _, protect := range []bool{false, true} {
		rt := NewRuntimeWithOptions(protectedRedirectStore(t), config.Options{ProtectWaifSlots: protect})
		got := rt.EvalCommandOutput(2, "n = create(#-1); recycle(n); recycled_objects(); before = next_recycled_object(n); reset_max_object(); after = `next_recycled_object(n) ! ANY'; return {before == n, after, create(#-1) == n};")
		rt.Stop()
		if got != "{1, {1, E_INVARG, 1}}" {
			t.Fatalf("protect=%t: %s", protect, got)
		}
	}
}
