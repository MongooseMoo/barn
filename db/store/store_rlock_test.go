package store

import (
	"math"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

// These tests hold store.mu exclusively and require a call to finish anyway:
// a call that took store.mu.RLock would wait for the test to let go (#1259).

// finishesUnderStoreLock runs call while the test holds s.mu.Lock and fails
// when call does not return before the lock is released.
func finishesUnderStoreLock(t *testing.T, s *Store, what string, call func()) {
	t.Helper()
	done := make(chan struct{})
	s.mu.Lock()
	go func() {
		defer close(done)
		call()
	}()
	select {
	case <-done:
		s.mu.Unlock()
	case <-time.After(5 * time.Second):
		s.mu.Unlock()
		<-done
		t.Fatalf("%s waited for store.mu", what)
	}
}

func TestRenewAtStaleHotReadSkipsStoreLockWithoutHotRead(t *testing.T) {
	s, ids := immutFixture(t, 2)
	hotObj, obj := ids[0], ids[1]
	requireNone(t, "define hot", s.DirectTxn().DefineProperty(hotObj, "handle", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	requireNone(t, "define cold", s.DirectTxn().DefineProperty(obj, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	s.MarkHotProperty(hotObj, "handle")

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.ensureMeta().newReads = append(tx.ensureMeta().newReads[:0], propertyReadKey{objID: obj, name: propertyNameKey("p")})
	var next *StoreTxn
	finishesUnderStoreLock(t, s, "renewAtStaleHotRead on a read that is not hot", func() {
		next = tx.renewAtStaleHotRead()
	})
	if next != nil {
		t.Fatal("renewed a transaction that read nothing hot")
	}
}

func TestRenewAtStaleHotReadStillRenewsStaleHotRead(t *testing.T) {
	s, ids := immutFixture(t, 2)
	hotObj, obj := ids[0], ids[1]
	requireNone(t, "define hot", s.DirectTxn().DefineProperty(hotObj, "handle", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	requireNone(t, "define cold", s.DirectTxn().DefineProperty(obj, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	s.MarkHotProperty(hotObj, "handle")

	tx := s.BeginSnapshot(0)
	w := s.BeginSnapshot(0)
	requireNone(t, "write hot", w.SetPropertyValue(hotObj, "handle", types.NewInt(1)))
	requireNone(t, "commit hot", w.Commit())
	w.Release()

	// A cold read first: the stale hot read later in the same lookup set must
	// still renew.
	_, ec, same := tx.FindPropertyRenewing(obj, "p")
	requireNone(t, "cold read", ec)
	if same != tx {
		t.Fatal("cold read renewed the transaction")
	}
	view, ec, next := tx.FindPropertyRenewing(hotObj, "handle")
	requireNone(t, "hot read", ec)
	if next == tx {
		t.Fatal("stale hot read did not renew")
	}
	defer next.Release()
	if got := view.Value; !got.Equal(types.NewInt(1)) {
		t.Fatalf("renewed read = %v, want 1", got)
	}
}

func TestWaifCachedReadsAndWritesSkipStoreLock(t *testing.T) {
	s, _ := immutFixture(t, 0)
	waif := types.NewWaif(0, 0)
	waif.SetProperty("x", types.NewInt(1))

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if v, ok, ec := tx.WaifProperty(waif, "x"); ec != types.E_NONE || !ok || !v.Equal(types.NewInt(1)) {
		t.Fatalf("first read = %v %v %v", v, ok, ec)
	}

	finishesUnderStoreLock(t, s, "cached WAIF read and write", func() {
		if v, ok, ec := tx.WaifProperty(waif, "x"); ec != types.E_NONE || !ok || !v.Equal(types.NewInt(1)) {
			t.Errorf("cached read = %v %v %v", v, ok, ec)
		}
		if ec := tx.SetWaifProperty(waif, "x", types.NewInt(2)); ec != types.E_NONE {
			t.Errorf("cached write: %v", ec)
		}
		if replaced, ec := tx.ReplaceWaifProperty(waif, "missing", types.NewInt(3)); ec != types.E_NONE || replaced {
			t.Errorf("replace of an absent name = %v %v", replaced, ec)
		}
		if v, ok, ec := tx.WaifProperty(waif, "x"); ec != types.E_NONE || !ok || !v.Equal(types.NewInt(2)) {
			t.Errorf("read after write = %v %v %v", v, ok, ec)
		}
		if _, ok, ec := tx.WaifProperty(waif, "missing"); ec != types.E_NONE || ok {
			t.Errorf("absent name read ok=%v ec=%v", ok, ec)
		}
		props, ec := tx.WaifProperties(waif)
		if ec != types.E_NONE || len(props) != 1 || !props["x"].Equal(types.NewInt(2)) {
			t.Errorf("properties = %v %v", props, ec)
		}
	})

	// Another transaction still sees the published value until commit.
	other := s.BeginSnapshot(0)
	if v, _, _ := other.WaifProperty(waif, "x"); !v.Equal(types.NewInt(1)) {
		t.Fatalf("other txn saw %v before commit", v)
	}
	other.Release()
	requireNone(t, "commit", tx.Commit())
	after := s.BeginSnapshot(0)
	defer after.Release()
	if v, _, _ := after.WaifProperty(waif, "x"); !v.Equal(types.NewInt(2)) {
		t.Fatalf("after commit = %v, want 2", v)
	}
}

func TestWaifCachedLookupRejectsNonWaif(t *testing.T) {
	s, _ := immutFixture(t, 0)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, _, ec := tx.WaifProperty(types.NewInt(1), "x"); ec != types.E_INVARG {
		t.Fatalf("WaifProperty(int) = %v, want E_INVARG", ec)
	}
	if ec := tx.SetWaifProperty(types.NewInt(1), "x", types.NewInt(2)); ec != types.E_INVARG {
		t.Fatalf("SetWaifProperty(int) = %v, want E_INVARG", ec)
	}
}

func TestWritesTouchAnonSkipsStoreLockForNumberedWrites(t *testing.T) {
	s, ids := immutFixture(t, 1)
	obj := ids[0]
	requireNone(t, "define", s.DirectTxn().DefineProperty(obj, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	anon, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
	requireNone(t, "create anonymous", ec)

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	requireNone(t, "numbered write", tx.SetPropertyValue(obj, "p", types.NewInt(1)))
	writes := tx.writesByObject()
	var touches bool
	finishesUnderStoreLock(t, s, "writesTouchAnon on numbered writes", func() {
		touches = tx.writesTouchAnon(&writes)
	})
	if touches {
		t.Fatal("numbered write reported as anonymous")
	}

	// An anonymous-range id still answers by membership in s.anonObjects.
	anonWrites := writeSet{entries: []objectWrites{{id: obj}, {id: anon}}}
	if !tx.writesTouchAnon(&anonWrites) {
		t.Fatal("write to a live anonymous object not reported")
	}
	unknown := writeSet{entries: []objectWrites{{id: obj}, {id: anon + 1000}}}
	if tx.writesTouchAnon(&unknown) {
		t.Fatal("anonymous-range id not in anonObjects reported as anonymous")
	}
}

func TestAnonymousIdentityExhaustionPreservesRange(t *testing.T) {
	s, _ := immutFixture(t, 1)
	const last = types.ObjID(math.MaxInt64)
	s.AddAnonymous(NewObject(last-1, 0))
	id, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
	if id != last || ec != types.E_NONE {
		t.Fatalf("last anonymous create = %v %v, want %v E_NONE", id, ec, last)
	}
	clock := s.readTimestamp()
	if _, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0, true); ec != types.E_QUOTA {
		t.Fatalf("exhausted anonymous create = %v, want E_QUOTA", ec)
	}
	if s.readTimestamp() != clock {
		t.Fatal("failed anonymous creation advanced the publication clock")
	}
	if next := s.NextAnonymousID(); next != last {
		t.Fatalf("exhausted anonymous floor = %v, want %v", next, last)
	}
}
