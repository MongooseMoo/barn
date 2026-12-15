package store

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Concurrent anonymous writers may lose validation, but each must see an
// image at its snapshot and every successful increment must be preserved.
func TestConcurrentAnonObjectWritesSerialize(t *testing.T) {
	const (
		nIncrWriters   = 24 // >= 16 required; same-anon read-modify-write probe
		nScalarWriters = 8
		nReaders       = 16
		incrEach       = 150
		scalarEach     = 150
		readsEach      = 3000
	)

	store := NewStore()
	if err := store.Add(NewObject(0, 0)); err != nil {
		t.Fatalf("Add root failed: %v", err)
	}
	// Inheritable property the anon writes through its parent #0 (matches how the
	// coder's regression test and real MOO anon objects carry properties).
	if errCode := store.DirectTxn().DefineProperty(0, "counter", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("DefineProperty #0.counter failed: %v", errCode)
	}

	// ONE anonymous object, shared by every writer and reader.
	anon, ec := store.DirectTxn().CreateObject([]types.ObjID{0}, 0, true /*anonymous*/)
	if ec != types.E_NONE {
		t.Fatalf("CreateObject anonymous failed: %v", ec)
	}

	var wg sync.WaitGroup
	var stop atomic.Bool
	var successes atomic.Int64

	// Increment writers: same-anon read-modify-write under optimistic validation.
	for w := 0; w < nIncrWriters; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := 0; c < incrEach; c++ {
				tx := store.BeginSnapshot(0)
				cur, errCode := tx.PropertyValue(anon, "counter")
				if errCode != types.E_NONE {
					tx.Release()
					t.Errorf("tx.PropertyValue(anon, counter) = %v, unexpected", errCode)
					return
				}
				if cur.Type() != types.TYPE_INT {
					tx.Release()
					t.Errorf("counter value type = %T, want IntValue", cur)
					return
				}
				if errCode := tx.SetPropertyValue(anon, "counter", types.NewInt(cur.Int()+1)); errCode != types.E_NONE {
					tx.Release()
					t.Errorf("tx.SetPropertyValue(anon, counter) = %v, unexpected", errCode)
					return
				}
				errCode = tx.Commit()
				tx.Release()
				switch errCode {
				case types.E_NONE:
					successes.Add(1)
				case types.E_INVARG:
					// Legitimate optimistic conflict (stale read) — correct, not corruption.
				default:
					t.Errorf("tx.Commit() = %v, want E_NONE or E_INVARG; E_INVIND is the regression", errCode)
					return
				}
			}
		}()
	}

	// Scalar writers concurrently replace the same anonymous object's image.
	for w := 0; w < nScalarWriters; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := 0; c < scalarEach; c++ {
				tx := store.BeginSnapshot(0)
				if errCode := tx.SetObjectName(anon, "anon"); errCode != types.E_NONE {
					tx.Release()
					t.Errorf("tx.SetObjectName(anon) = %v, unexpected", errCode)
					return
				}
				errCode := tx.Commit()
				tx.Release()
				switch errCode {
				case types.E_NONE, types.E_INVARG:
					// success or legitimate conflict
				default:
					t.Errorf("scalar tx.Commit() = %v, want E_NONE or E_INVARG; E_INVIND is the regression", errCode)
					return
				}
			}
		}()
	}

	// Exercise direct and snapshot reads alongside the writers.
	for r := 0; r < nReaders; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < readsEach && !stop.Load(); i++ {
				_, _ = store.DirectTxn().PropertyValue(anon, "counter")
				_, _ = store.DirectTxn().ObjectName(anon)
				_ = store.DirectTxn().Valid(anon)
				tx := store.BeginSnapshot(0)
				_, propErr := tx.PropertyValue(anon, "counter")
				_, nameErr := tx.ObjectName(anon)
				tx.Release()
				if propErr != types.E_NONE || nameErr != types.E_NONE {
					t.Errorf("missing snapshot image: counter %v, name %v", propErr, nameErr)
					return
				}
			}
		}()
	}

	wg.Wait()
	stop.Store(true)

	// Invariant: every successful increment commit added exactly 1, and stale-read
	// commits aborted, so the final counter equals the success count. A lost update
	// (two successes reading the same value) would make final < successes.
	final, errCode := store.DirectTxn().PropertyValue(anon, "counter")
	if errCode != types.E_NONE {
		t.Fatalf("post-run PropertyValue(anon, counter) = %v, want E_NONE", errCode)
	}
	got := final.Int()
	want := successes.Load()
	if got != want {
		t.Fatalf("LOST UPDATE: final counter = %d, want %d (successful commits)", got, want)
	}
	if want == 0 {
		t.Fatalf("no commit succeeded (%d attempts each x %d writers) — probe did not exercise the path", incrEach, nIncrWriters)
	}
	t.Logf("%d successful increments, final counter=%d", want, got)
}
