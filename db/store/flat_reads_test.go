package store

import (
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func BenchmarkRuntimeSnapshotReuse(b *testing.B) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		b.Fatal(err)
	}
	b.Run("ReadOnly", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tx := s.BeginSliceSnapshot(true)
			tx.Valid(0)
			tx.ReturnSliceSnapshot()
		}
	})
	b.Run("After", func(b *testing.B) {
		prev := s.BeginSnapshot(0)
		b.ReportAllocs()
		for b.Loop() {
			prev.Release()
			tx := s.BeginSnapshotAfter(prev)
			prev.ReturnSliceSnapshot()
			tx.Valid(0)
			prev = tx
		}
		prev.Release()
		prev.ReturnSliceSnapshot()
	})
	b.Run("CallVerbSnapshot", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			tx := s.BeginRuntimeSnapshot(false)
			tx.SetConflictLabel(0, "do_command")
			tx.SetCommitWaitObserver(func(time.Duration, bool) {})
			tx.Valid(0)
			tx.ReturnSliceSnapshot()
		}
	})
	b.Run("SplitIOSnapshot", func(b *testing.B) {
		base := s.BeginRuntimeSnapshot(false)
		defer base.ReturnSliceSnapshot()
		base.Release()
		control := &CommitControl{}
		b.ReportAllocs()
		for b.Loop() {
			tx := base.BeginSliceRenewal()
			tx.BindCommitControl(control)
			tx.SetConflictOrigin(0, 1)
			tx.Valid(0)
			tx.Release()
		}
	})
	b.Run("HotRenewal", func(b *testing.B) {
		tx := s.BeginRuntimeSnapshot(false)
		defer tx.ReturnSliceSnapshot()
		tx.Valid(0)
		b.ReportAllocs()
		for b.Loop() {
			tx = tx.renewAtCurrentClock(nil)
			if tx == nil || !tx.Valid(0) {
				b.Fatal("renewal lost valid object")
			}
		}
	})
}

func TestSliceInlineRuntimeRenewals(t *testing.T) {
	s := taskRowStore(t)
	base := s.BeginRuntimeSnapshot(false)
	if _, ec := base.PropertyValue(0, "scratch"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := base
	for range 8 {
		next := tx.renewAtCurrentClock(nil)
		if next == nil || next == tx || next == base || next.slot.owner != base.slot ||
			next.propertyReads.len() == 0 || s.ActiveReadTransactions() != 1 {
			t.Fatal("hot replacement lost tracking or ownership")
		}
		tx = next
	}
	tx, _, ec := tx.CommitAndRenewCarryingReads()
	if ec != types.E_NONE || tx.slot.owner != base.slot || base.propertyReads.len() == 0 {
		t.Fatalf("boundary lost original transaction: %v", ec)
	}
	mustSet(t, s.DirectTxn(), 0, "scratch", 101)
	for range 3 {
		if next := tx.renewAtCurrentClock(nil); next != nil || s.ActiveReadTransactions() != 1 {
			t.Fatal("failed renewal retained a reader or accepted stale observations")
		}
	}
	if ec := tx.validateReads(); ec != types.E_INVARG {
		t.Fatalf("lost carried property read: %v", ec)
	}
	// Only this goroutine borrows snapshots from this store.
	owner := base.slot
	suffixes := owner.renewals
	base.ReturnSliceSnapshot()
	if s.ActiveReadTransactions() != 0 || owner.owner != nil || owner.renewals != [2]*StoreTxn{} {
		t.Fatal("retained reader or renewal")
	}
	for _, suffix := range suffixes {
		if suffix == nil || suffix.slot != nil || suffix.store != nil {
			t.Fatal("suffix storage not returned")
		}
	}
}

func TestSliceInlineFlushDropsPropertyKeys(t *testing.T) {
	s := taskRowStore(t)
	tx := s.BeginRuntimeSnapshot(false)
	defer tx.ReturnSliceSnapshot()
	if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustSet(t, tx, 0, "scratch", 101)
	if tx.slot.property[0].key.name == "" {
		t.Fatal("missing property mark before flush")
	}
	if ec := tx.FlushStagedToLive(); ec != types.E_NONE || tx.slot.property[0].key.name != "" {
		t.Fatalf("live flush retained inline property key: %v", ec)
	}
}

func TestSliceInlinePromotionAndRelease(t *testing.T) {
	s := taskRowStore(t)
	tx := s.BeginSliceSnapshot(false)
	slot := tx.slot
	tx.SetConflictLabel(0, "hook")
	tx.SetCommitWaitObserver(func(time.Duration, bool) {})
	for id := range types.ObjID(readSetLinearMax) {
		tx.scalarReads.set(id, uint64(id)+1)
	}
	tx.scalarReads.set(0, 42)
	if tx.scalarReads.more != nil || tx.scalarReads.len() != readSetLinearMax {
		t.Fatal("early promotion")
	}
	tx.scalarReads.set(readSetLinearMax, 999)
	if tx.scalarReads.more == nil || tx.scalarReads.len() != readSetLinearMax+1 || tx.scalarReads.value(0) != 42 {
		t.Fatal("promotion lost entries")
	}
	for key := range tx.scalarReads.all {
		tx.scalarReads.remove(key)
	}
	if tx.scalarReads.len() != 0 {
		t.Fatal("missed removal")
	}
	if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if slot.objects[0].value == nil || slot.property[0].key.name == "" {
		t.Fatal("expected pointer-bearing entries")
	}
	tx.Release()
	slot.reset()
	if slot.tx.store != nil || slot.objects[0].value != nil || slot.property[0].key.name != "" || slot.tx.meta != nil {
		t.Fatal("retained snapshot")
	}
	if slot.meta.gateWait != nil || slot.meta.conflictLabel.Verb != "" {
		t.Fatal("retained hook callback or label")
	}
}

func TestSliceReadOnlyFallback(t *testing.T) {
	for _, what := range []string{"write", "external", "observed", "suspend", "boundary", "coarse", "clean"} {
		t.Run(what, func(t *testing.T) {
			s := taskRowStore(t)
			s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
			tx := s.BeginSliceSnapshot(true)
			defer tx.ReturnSliceSnapshot()
			tx.ReadOwnTaskRow(7)
			before, ec := tx.PropertyValue(0, "scratch")
			if ec != types.E_NONE || !tx.readOnlyMode || tx.propertyReads.len() != 0 || tx.meta != nil {
				t.Fatalf("unexpected tracking %v", ec)
			}
			status := TaskRowFinished
			switch what {
			case "write":
				mustSet(t, tx, 0, "scratch", 88)
			case "external":
				tx.NoteExternalRead(s.ExternalWrites())
			case "observed":
				s.TaskRow(7)
			case "suspend":
				status = TaskRowSuspended
			case "boundary":
				if next, published, ec := tx.CommitAndRenewCarryingReads(); next != tx || published || ec != types.E_INVARG {
					t.Fatalf("boundary passed %v", ec)
				}
			case "coarse":
				if ec := tx.FlushStagedToLive(); ec != types.E_INVARG {
					t.Fatalf("coarse passed %v", ec)
				}
			}
			tx.StageTaskRow(7, TaskRow{By: 7, Status: status})
			ec = tx.Commit()
			row, exists := s.TaskRow(7)
			if what == "clean" {
				if ec != types.E_NONE || exists || tx.ReadOnlyFallback() {
					t.Fatalf("clean reader failed %v", ec)
				}
				return
			}
			if ec != types.E_INVARG || !tx.ReadOnlyFallback() || !tx.ValidationFailed() || !exists || row.Status != TaskRowRunning {
				t.Fatalf("fallback %v row %+v", ec, row)
			}
			if after, ec := s.DirectTxn().PropertyValue(0, "scratch"); ec != types.E_NONE || after != before {
				t.Fatalf("write escaped: %v", after)
			}
		})
	}
}

func TestSliceReadOnlyGate(t *testing.T) {
	s := taskRowStore(t)
	tx := s.BeginSliceSnapshot(true)
	defer tx.ReturnSliceSnapshot()
	s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
	tx.ReadOwnTaskRow(7)
	tx.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
	grant, err := s.AcquireExclusive(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer grant.Release()
	if ec := tx.Commit(); ec != types.E_INVARG || !tx.ReadOnlyFallback() {
		t.Fatalf("finish during gate: %v", ec)
	}
	next := s.BeginSliceSnapshot(true)
	defer next.ReturnSliceSnapshot()
	if next.readOnlyMode {
		t.Fatal("exclusive gate should suppress speculation")
	}
}

func TestSliceInlineOwnership(t *testing.T) {
	s := taskRowStore(t)
	old := s.BeginSliceSnapshot(false)
	if !old.Valid(0) {
		t.Fatal("lost original snapshot")
	}
	old.Release()
	next := s.BeginSnapshotAfter(old)
	defer next.ReturnSliceSnapshot()
	old.ReturnSliceSnapshot()
	if !next.Valid(0) {
		t.Fatal("lost independent snapshot")
	}
}

func TestSliceReadOnlyCensusDisabled(t *testing.T) {
	s := taskRowStore(t)
	s.SetConflictCensusTracking(true)
	tx := s.BeginSliceSnapshot(true)
	defer tx.ReturnSliceSnapshot()
	if tx.readOnlyMode || tx.diag == nil {
		t.Fatal("census requires full tracking")
	}
}

func TestSliceInlineRenewal(t *testing.T) {
	s := taskRowStore(t)
	tx := s.BeginSliceSnapshot(false)
	if _, ec := tx.PropertyValue(0, "scratch"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	next, _, ec := tx.CommitAndRenewCarryingReads()
	tx.ReturnSliceSnapshot()
	defer next.Release()
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustSet(t, s.DirectTxn(), 0, "scratch", 101)
	if ec := next.validateReads(); ec != types.E_INVARG {
		t.Fatalf("lost read across release: %v", ec)
	}
}

// Issue #2455: a pooled snapshot whose earlier transaction cached thousands of
// objects made each players() call of a later, small task walk that capacity.
func TestSmallSliceDoesNotWalkAWideSlicesMaps(t *testing.T) {
	s := taskRowStore(t)
	const wide = 10000
	fill := func(tx *StoreTxn, n int) {
		for id := range types.ObjID(n) {
			tx.objects.set(id, nil)
			tx.scalarReads.set(id, 1)
		}
	}
	prev := s.BeginSnapshot(0)
	fill(prev, wide)
	prev.Release()

	tx := s.BeginSnapshotAfter(prev)
	fill(tx, readSetLinearMax)
	if tx.objects.more != nil || tx.scalarReads.more != nil {
		t.Fatal("a slice that fits inline storage walks the wide slice's map")
	}
	if w := tx.objects.wide; w == nil || w.room != wide {
		t.Fatalf("the wide slice's map was not kept for a later wide slice: %+v", w)
	}

	// One more entry takes the wide map. Its first walk replaces it, so the
	// walks after that cost what the slice holds.
	fill(tx, readSetLinearMax+1)
	if tx.objects.more == nil || tx.objects.wide == nil {
		t.Fatal("promotion did not take the wide map")
	}
	seen := 0
	for range tx.objects.all {
		seen++
	}
	if seen != readSetLinearMax+1 || tx.objects.len() != seen || tx.objects.wide != nil {
		t.Fatalf("after a walk of %d entries: len %d, wide map kept %t", seen, tx.objects.len(), tx.objects.wide != nil)
	}
	tx.Release()

	// scalarReads was never walked: release drops its map unwalked.
	var next StoreTxn
	next.takeStorage(tx)
	if next.scalarReads.wide != nil || next.scalarReads.more != nil {
		t.Fatal("a barely used wide map was kept")
	}
	if next.objects.more == nil || next.objects.len() != 0 {
		t.Fatal("the compacted map was not kept empty")
	}
}
