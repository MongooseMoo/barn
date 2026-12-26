package store

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/types"
)

func waifNumber(t *testing.T, tx *StoreTxn, w types.Value, want int64) {
	t.Helper()
	v, found, ec := tx.WaifProperty(w, "n")
	if ec != types.E_NONE || !found || v.Int() != want {
		t.Fatalf("WAIF n = %v, found %v, error %v; want %d", v, found, ec, want)
	}
}

func TestWaifProjectionDependencies(t *testing.T) {
	for _, scenario := range []string{"other ABA", "structure", "read", "renew", "boundary", "earlier cut"} {
		t.Run(scenario, func(t *testing.T) {
			s := atomicityFixture(t, 2)
			key := types.NewInt(1)
			data := types.NewMap([][2]types.Value{{key, types.NewInt(5)}})
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5)).SetProperty("data", data)
			tx := s.BeginSnapshot(0)
			defer func() { tx.Release() }()
			if _, ec := tx.WaifClass(w); ec != types.E_NONE {
				t.Fatal(ec)
			}
			captured, ok := tx.ProjectWaif(w, "data", nil, types.None, types.None, false)
			if !ok {
				t.Fatal("map read did not use projection")
			}
			tx.ObserveWaifKey(w, "data", captured, key, false)
			if image := tx.cachedWaifImage(w); image.whole || len(image.fields) != 0 || image.projection == nil {
				t.Fatal("expected only a projected read")
			}
			switch scenario {
			case "other ABA":
				waifNumber(t, tx, w, 5)
				requireNone(t, "change", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(6)))
				requireNone(t, "restore", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(5)))
			case "structure":
				replace := s.BeginSnapshot(0)
				defer replace.Release()
				_, ec := replace.WaifProperties(w)
				requireNone(t, "whole", ec)
				requireNone(t, "stage", replace.SetWaifProperty(w, "n", types.NewInt(6)))
				requireNone(t, "replace", replace.Commit())
			case "earlier cut":
				other := s.BeginSnapshot(0)
				defer other.Release()
				_, ec := tx.PropertyValue(0, "n")
				requireNone(t, "read", ec)
				mustSet(t, other, 0, "n", 2)
				requireNone(t, "other", other.Commit())
			default:
				if scenario == "renew" {
					next := tx.renewAtCurrentClock(nil)
					if next == nil {
						t.Fatal("renewal lost an unchanged projected field")
					}
					tx = next
				}
				if scenario == "boundary" {
					next, _, ec := tx.CommitAndRenewCarryingReads()
					requireNone(t, "boundary", ec)
					tx = next
				}
				requireNone(t, "change key", s.DirectTxn().SetWaifProperty(w, "data", data.MapSet(key, types.NewInt(7))))
			}
			mustSet(t, tx, 1, "n", 1)
			if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
				t.Fatalf("expected stale transaction to retry, got %v", ec)
			}
			if got, ec := s.DirectTxn().PropertyValue(1, "n"); ec != types.E_NONE || !got.Identical(types.NewInt(0)) {
				t.Fatalf("stale write escaped: %v %v", got, ec)
			}
		})
	}
}

func TestWaifSizeReaderPublishesOnlyWrittenFields(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{":n", ":other"} {
		requireNone(t, "define", s.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	}
	w := types.NewWaif(0, 0)
	requireNone(t, "seed", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(5)))
	_, ec := s.DirectTxn().SyncWaifProperties(w)
	requireNone(t, "sync", ec)
	reader, writer := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader.Release()
	defer writer.Release()
	waifNumber(t, reader, w, 5)
	if got := writer.ValueBytes(w); got != 88 {
		t.Fatalf("size before write = %d", got)
	}
	if ec := writer.SetWaifProperty(w, "other", types.NewInt(7)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := reader.SetWaifProperty(w, "n", types.NewInt(6)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := writer.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := reader.Commit(); ec != types.E_NONE {
		t.Fatalf("whole read invalidated unchanged n: %v", ec)
	}
	check := s.BeginSnapshot(0)
	defer check.Release()
	waifNumber(t, check, w, 6)
	if v, ok, ec := check.WaifProperty(w, "other"); !ok || ec != types.E_NONE || v.Int() != 7 {
		t.Fatalf("other lost: %v %v %v", v, ok, ec)
	}
	// The size check itself still depends on every field, even across
	// renewal. A concurrent update to n must invalidate a write to other.
	check.ValueBytes(w)
	next := check.renewAtCurrentClock(nil)
	if next == nil {
		t.Fatal("could not renew unchanged size observation")
	}
	defer next.Release()
	requireNone(t, "concurrent resize", s.DirectTxn().SetWaifProperty(w, "n", types.NewStr("changed")))
	requireNone(t, "stage other", next.SetWaifProperty(w, "other", types.NewInt(8)))
	if ec := next.Commit(); ec != types.E_INVARG || !next.ValidationFailed() {
		t.Fatalf("missed size dependency after renewal: %v", ec)
	}
}

func TestWaifQuotaBoundsAvoidsFalseConflictAndCatchesOverflow(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{":n", ":other"} {
		requireNone(t, "define", s.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	}
	requireNone(t, "define marker", s.DirectTxn().DefineProperty(0, "marker", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	w := types.NewWaif(0, 0)
	requireNone(t, "seed", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(5)))
	_, ec := s.DirectTxn().SyncWaifProperties(w)
	requireNone(t, "sync", ec)
	listWithWaif := types.NewList([]types.Value{w})
	baseSize := s.DirectTxn().ValueBytes(listWithWaif)

	// Case 1: Concurrent WAIF field mutation stays within the quota ceiling ->
	// reader's quota check does NOT cause a false whole-image conflict.
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	if !reader.ValueBytesWithin(listWithWaif, baseSize+1024) {
		t.Fatalf("ValueBytesWithin(%d) unexpectedly failed", baseSize+1024)
	}
	requireNone(t, "stage marker", reader.SetPropertyValue(0, "marker", types.NewInt(1)))
	requireNone(t, "small concurrent write", s.DirectTxn().SetWaifProperty(w, "other", types.NewStr("small")))
	if ec := reader.Commit(); ec != types.E_NONE {
		t.Fatalf("unrelated small WAIF update caused false quota conflict: %v", ec)
	}

	// Case 2: Concurrent WAIF field mutation pushes size past the quota ceiling ->
	// reader MUST fail validation and retry.
	reader2 := s.BeginSnapshot(0)
	defer reader2.Release()
	curSize := reader2.ValueBytes(listWithWaif)
	// Use a fresh snapshot without readAll so only quotaCeiling guards it.
	reader3 := s.BeginSnapshot(0)
	defer reader3.Release()
	if !reader3.ValueBytesWithin(listWithWaif, curSize+32) {
		t.Fatalf("ValueBytesWithin(%d) unexpectedly failed", curSize+32)
	}
	requireNone(t, "stage marker 2", reader3.SetPropertyValue(0, "marker", types.NewInt(2)))
	requireNone(t, "large concurrent write", s.DirectTxn().SetWaifProperty(w, "other", types.NewStr(string(make([]byte, 256)))))
	if ec := reader3.Commit(); ec != types.E_INVARG || !reader3.ValidationFailed() {
		t.Fatalf("missed quota ceiling overflow conflict: %v", ec)
	}
}

func TestWaifQuotaCacheInvalidationAndAliasedMultiplicity(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{":n", ":other"} {
		requireNone(t, "define", s.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	}
	requireNone(t, "define marker", s.DirectTxn().DefineProperty(0, "marker", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	w := types.NewWaif(0, 0)
	requireNone(t, "seed", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(5)))
	_, ec := s.DirectTxn().SyncWaifProperties(w)
	requireNone(t, "sync", ec)

	sub := types.NewList([]types.Value{w})
	aliased := types.NewList([]types.Value{sub, sub})

	// Case 1: Mutating a WAIF inside the same transaction must invalidate the
	// transaction's quotaSizes cache so a subsequent check observes the growth.
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	baseSub := tx.ValueBytes(sub)
	if !tx.ValueBytesWithin(sub, baseSub+64) {
		t.Fatalf("initial ValueBytesWithin failed")
	}
	requireNone(t, "grow waif in tx", tx.SetWaifProperty(w, "other", types.NewStr(string(make([]byte, 256)))))
	if tx.ValueBytesWithin(sub, baseSub+64) {
		t.Fatalf("stale quotaSizes cache missed intra-tx WAIF growth")
	}

	// Case 2: An aliased subcollection {sub, sub} counts w with multiplicity 2
	// so growing w by > (limit - size)/2 must be caught as a quota conflict.
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	aliasedSize := s.DirectTxn().ValueBytes(aliased)
	// Headroom is 100 bytes across 2 references => 50 bytes per reference.
	if !reader.ValueBytesWithin(aliased, aliasedSize+100) {
		t.Fatalf("aliased ValueBytesWithin failed")
	}
	requireNone(t, "stage marker", reader.SetPropertyValue(0, "marker", types.NewInt(3)))
	// Grow w by ~70 bytes (> 50 per ref, so 2*70 = 140 > 100 total headroom).
	requireNone(t, "concurrent aliased growth", s.DirectTxn().SetWaifProperty(w, "other", types.NewStr(string(make([]byte, 70)))))
	if ec := reader.Commit(); ec != types.E_INVARG || !reader.ValidationFailed() {
		t.Fatalf("aliased subcollection missed quota ceiling overflow: %v", ec)
	}
}

func TestWaifQuotaEdits(t *testing.T) {
	s := atomicityFixture(t, 1)
	requireNone(t, "define", s.DirectTxn().DefineProperty(0, ":data", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	w := types.NewWaif(0, 0)
	requireNone(t, "seed", s.DirectTxn().SetWaifProperty(w, "data", types.NewStr("payload")))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	const limit = 1 << 24
	list, m := types.NewSingletonList(w), types.NewEmptyMap().MapSet(w, w)
	if !tx.ValueBytesWithin(list, limit) || !tx.ValueBytesWithin(m, limit) {
		t.Fatal("initial measurement failed")
	}
	check := func(base, next, index, added types.Value, refs int) types.Value {
		t.Helper()
		if !tx.EditedValueBytesWithin(base, next, index, added, limit) {
			t.Fatal("edit rejected")
		}
		key, _ := types.CollectionKey(next)
		entry := tx.meta.quotaSizes[key]
		want := s.DirectTxn().ValueBytes(next)
		if entry == nil || entry.size != want || entry.totalRefs != refs {
			t.Fatalf("entry %+v, want %d bytes and %d references", entry, want, refs)
		}
		return next
	}
	for i := 1; i <= 40; i++ {
		key, added := types.NewInt(int64(i)), types.NewWaif(0, 0)
		list = check(list, list.Append(added), types.None, added, i+1)
		m = check(m, m.MapSet(key, added), key, added, i+2)
		for _, v := range []types.Value{list, m} {
			k, _ := types.CollectionKey(v)
			entry := tx.meta.quotaSizes[k]
			if entry.previous == nil || len(entry.waifs) != 1 {
				t.Fatalf("edit %d retained %d images instead of the added WAIF", i, len(entry.waifs))
			}
		}
	}
	pair := types.NewList2(w, w)
	branch := check(list, list.Set(2, pair), types.NewInt(2), pair, 42)
	m = check(m, m.MapSet(w, pair), w, pair, 43)
	m = check(m, m.MapSet(types.NewStr("KEY"), w), types.NewStr("KEY"), w, 44)
	m = check(m, m.MapSet(types.NewStr("key"), types.NewInt(1)), types.NewStr("key"), types.NewInt(1), 43)
	for _, v := range []types.Value{branch, list, m} {
		size := s.DirectTxn().ValueBytes(v)
		if !tx.ValueBytesWithin(v, size) || tx.ValueBytesWithin(v, size-1) {
			t.Fatalf("wrong boundary at %d", size)
		}
	}
	next := list.Append(w)
	before := s.DirectTxn().ValueBytes(next)
	requireNone(t, "grow", tx.SetWaifProperty(w, "data", types.NewStr(strings.Repeat("a", 100))))
	if tx.EditedValueBytesWithin(list, next, types.None, w, before+100) {
		t.Fatal("missed growth of the old occurrence after invalidation")
	}
}

func TestWaifQuotaEditDependencies(t *testing.T) {
	for _, target := range []string{"removed", "retained", "added"} {
		t.Run(target, func(t *testing.T) {
			s := atomicityFixture(t, 1)
			requireNone(t, "define", s.DirectTxn().DefineProperty(0, ":data", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
			removed, retained, added := types.NewWaif(0, 0), types.NewWaif(0, 0), types.NewWaif(0, 0)
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			base := types.NewList2(removed, retained)
			next := base.Set(1, added)
			if !tx.ValueBytesWithin(base, 1<<24) ||
				!tx.EditedValueBytesWithin(base, next, types.NewInt(1), added, 1<<24) ||
				!tx.ListBytesWithin([]types.Value{next}, types.ListVarOverhead+s.DirectTxn().ValueBytes(next)) {
				t.Fatal("edit did not fit")
			}
			requireNone(t, "stage", tx.SetPropertyValue(0, "n", types.NewInt(1)))
			w := map[string]types.Value{"removed": removed, "retained": retained, "added": added}[target]
			requireNone(t, "grow", s.DirectTxn().SetWaifProperty(w, "data", types.NewStr("larger")))
			ec := tx.Commit()
			if target == "removed" {
				requireNone(t, "removed WAIF must retain its original loose bound", ec)
			} else if ec != types.E_INVARG || !tx.ValidationFailed() {
				t.Fatalf("missed concurrent growth of %s WAIF: %v", target, ec)
			}
		})
	}
}

func TestWaifConcurrentFields(t *testing.T) {
	for _, scenario := range []string{"independent", "missing", "whole", "same", "ABA"} {
		t.Run(scenario, func(t *testing.T) {
			s := NewStore()
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5))
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			waifNumber(t, a, w, 5)
			key := "other"
			switch scenario {
			case "missing":
				if _, ok, ec := a.WaifProperty(w, key); ok || ec != types.E_NONE {
					t.Fatal(ok, ec)
				}
			case "whole":
				if _, ec := a.WaifProperties(w); ec != types.E_NONE {
					t.Fatal(ec)
				}
			case "same", "ABA":
				key = "n"
			}
			if ec := a.SetWaifProperty(w, "n", types.NewInt(6)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := b.SetWaifProperty(w, key, types.NewInt(7)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := b.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if scenario == "ABA" {
				if ec := s.DirectTxn().SetWaifProperty(w, key, types.NewInt(5)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			ec := a.Commit()
			if scenario != "independent" {
				if ec != types.E_INVARG || !a.ValidationFailed() {
					t.Fatalf("lost field observation: %v", ec)
				}
				return
			}
			if ec != types.E_NONE {
				t.Fatalf("disjoint override failed: %v", ec)
			}
			waifNumber(t, s.DirectTxn(), w, 6)
			if v, ok, ec := s.DirectTxn().WaifProperty(w, key); !ok || ec != types.E_NONE || v.Int() != 7 {
				t.Fatalf("lost concurrent field: %v %v %v", v, ok, ec)
			}
		})
	}
}

func TestWaifTransactionIsolationAndAbort(t *testing.T) {
	s := NewStore()
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5))
	a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer a.Release()
	defer b.Release()
	if ec := a.SetWaifProperty(w, "n", types.NewInt(6)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	waifNumber(t, a, w, 6)
	waifNumber(t, b, w, 5)
	if ec := b.SetWaifProperty(w, "n", types.NewInt(6)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if !b.HasWrites() {
		t.Fatal("WAIF-only transaction has no writes")
	}
	if ec := b.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	a.Release()
	waifNumber(t, s.DirectTxn(), w, 6)
}

func TestWaifValueSizeMemoIsPrivateToTheSnapshot(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	if ec := s.DirectTxn().DefineProperty(0, ":n", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("define WAIF slot: %v", ec)
	}
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5))
	list := types.NewList([]types.Value{w, w})
	m := types.NewMap([][2]types.Value{{types.NewInt(1), list}})
	check := func(tx *StoreTxn, value types.Value, want int) {
		t.Helper()
		if got := tx.ValueBytes(value); got != want {
			t.Errorf("value size = %d, want %d", got, want)
		}
	}

	writer := s.BeginSnapshot(0)
	if ec := writer.SetWaifProperty(w, "n", types.NewStr("hello")); ec != types.E_NONE {
		t.Fatal(ec)
	}
	check(writer, w, 94)
	check(writer, m, 292)
	if ec := writer.SetWaifProperty(w, "n", types.NewInt(0)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	check(writer, w, 88)
	check(writer, list, 220)
	check(writer, m, 292)

	reader := s.BeginSnapshot(0)
	check(reader, list, 208)
	check(reader, m, 280)
	reader.Release()
	writer.Release() // The larger memoized sizes must not survive the aborted attempt.

	retry := s.BeginSnapshot(0)
	defer retry.Release()
	check(retry, m, 280)
}

func TestWaifFirstReadUsesSnapshotAndMissingReadConflicts(t *testing.T) {
	s := NewStore()
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
	a := s.BeginSnapshot(0)
	defer a.Release()
	if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	waifNumber(t, a, w, 0)
	if _, found, ec := a.WaifProperty(w, "missing"); found || ec != types.E_NONE {
		t.Fatalf("missing property = %v, %v", found, ec)
	}
	if ec := a.SetWaifProperty(w, "missing", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := a.Commit(); ec == types.E_NONE || !a.ValidationFailed() {
		t.Fatalf("stale WAIF commit = %v, conflict %v", ec, a.ValidationFailed())
	}
}

func TestWaifForeignStoreRejected(t *testing.T) {
	a, b := NewStore(), NewStore()
	w := types.NewWaif(0, 0)
	if ec := a.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if _, _, ec := b.DirectTxn().WaifProperty(w, "n"); ec != types.E_INVARG {
		t.Fatalf("foreign store read = %v, want E_INVARG", ec)
	}
}

func TestWaifMixedObjectCommitAndFlushValidateBeforePublication(t *testing.T) {
	for _, boundary := range []struct {
		name string
		run  func(*StoreTxn) types.ErrorCode
	}{
		{"commit", (*StoreTxn).Commit}, {"flush", (*StoreTxn).FlushStagedToLive},
	} {
		t.Run(boundary.name, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			waifNumber(t, tx, w, 0)
			if ec := tx.SetObjectName(0, "private"); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := boundary.run(tx); ec != types.E_INVARG || !tx.ValidationFailed() {
				t.Fatalf("boundary = %v, conflict %v", ec, tx.ValidationFailed())
			}
			if got, ec := s.DirectTxn().ObjectName(0); ec != types.E_NONE || got == "private" {
				t.Fatalf("partial publication: %q, %v", got, ec)
			}
		})
	}
}

func TestWaifMixedPreflightFailurePublishesNeitherKind(t *testing.T) {
	s := NewStore()
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	lazySet(&tx.ensureStage().scalarWrites, 99, objectScalarWrite{nameSet: true, name: "missing"})
	if ec := tx.Commit(); ec != types.E_INVIND {
		t.Fatalf("commit = %v", ec)
	}
	waifNumber(t, s.DirectTxn(), w, 0)
}

func TestWaifOverlappingDiscardedAttemptsDoNotResurrect(t *testing.T) {
	s := NewStore()
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
	a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
	if ec := a.SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := b.SetWaifProperty(w, "n", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	a.Release()
	b.Release()
	waifNumber(t, s.DirectTxn(), w, 0)
}

func TestWaifRenewAndFlushRebaseOwnWritesAndCarryDependencies(t *testing.T) {
	for _, boundary := range []string{"renew", "flush"} {
		t.Run(boundary, func(t *testing.T) {
			s := NewStore()
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			tx := s.BeginSnapshot(0)
			defer func() { tx.Release() }()
			if ec := tx.SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if boundary == "renew" {
				next, published, ec := tx.CommitAndRenewCarryingReads()
				if ec != types.E_NONE || !published {
					t.Fatalf("renew = %v, %v", ec, published)
				}
				tx = next
			} else if ec := tx.FlushStagedToLive(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			waifNumber(t, tx, w, 1)
			if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(2)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := tx.SetWaifProperty(w, "other", types.NewInt(3)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
				t.Fatalf("carried conflict = %v, %v", ec, tx.ValidationFailed())
			}
		})
	}
}

func TestWaifHistoryReleasedAfterLastOldReader(t *testing.T) {
	s := NewStore()
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
	tx := s.BeginSnapshot(0)
	if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if len(s.waifs.history) != 1 {
		t.Fatalf("history tracked = %d", len(s.waifs.history))
	}
	waifNumber(t, tx, w, 0)
	tx.Release()
	if len(s.waifs.history) != 0 {
		t.Fatalf("history remains after release = %d", len(s.waifs.history))
	}
	if _, ok := w.WaifImageAt(s.waifs.domain, 0); ok {
		t.Fatal("obsolete version retained")
	}
}

func TestWaifSnapshotFreezesIdentityAndExternalAliases(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	mustDefine(t, s.DirectTxn(), 0, ":n", 0)
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(1))
	if ec := s.DirectTxn().DefineProperty(0, "w", NewProperty(w, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	snapshot, rewrite := s.SnapshotWithRoots([]types.Value{types.NewList([]types.Value{w, w})})
	if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	property, _ := snapshot.Objects[0].Property("w")
	frozen := property.Value
	if !frozen.Equal(w) {
		t.Fatal("checkpoint changed WAIF identity")
	}
	if got, _ := frozen.GetProperty("n"); got.Int() != 1 {
		t.Fatalf("snapshot changed to %v", got)
	}
	external := rewrite.Rewrite(types.NewList([]types.Value{w, w}))
	if external.Get(1) != frozen || external.Get(2) != frozen {
		t.Fatal("checkpoint aliases do not share one frozen payload")
	}
	frozen.SetProperty("n", types.NewInt(3)) // checkpoint payload is detached
	waifNumber(t, s.DirectTxn(), w, 2)
}

func TestWaifHistoricalChildrenRemainSemanticRootsUntilRelease(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	child := types.NewWaif(0, 0)
	parent := types.NewWaif(0, 0).SetProperty("child", child)
	if ec := s.DirectTxn().DefineProperty(0, "w", NewProperty(parent, 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := s.BeginSnapshot(0) // deliberately no WAIF property read
	if ec := s.DirectTxn().SetWaifProperty(parent, "child", types.NewInt(0)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	requireRoots(t, s, parent, child)
	tx.Release()
	requireRoots(t, s, parent)
}

func TestWaifHistoryBookkeepingDoesNotRetainPayload(t *testing.T) {
	s := NewStore()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	released := make(chan struct{})
	func() {
		w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
		w.AddWaifCleanup(func() { close(released) })
		if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		select {
		case <-released:
			return
		default:
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("weak history bookkeeping retained an unreachable WAIF")
}

func TestWaifHistoricalEdgeDoesNotRemoveCheckpointPendingRoot(t *testing.T) {
	s := oneBodyStore(t)
	mustDefine(t, s.DirectTxn(), 0, ":child", 0)
	child := types.NewWaif(0, 0)
	parent := types.NewWaif(0, 0).SetProperty("child", child)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := s.DirectTxn().SetWaifProperty(parent, "child", types.NewInt(0)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	s.SetPendingFinalizations([]types.Value{child})
	snapshot, _ := s.SnapshotWithRoots([]types.Value{parent})
	if len(snapshot.PendingFinalizations) != 1 || !snapshot.PendingFinalizations[0].Equal(child) {
		t.Fatalf("historical edge removed pending root: %v", snapshot.PendingFinalizations)
	}
	s.SetPendingFinalizations(nil)
	s.AppendPendingFinalizations([]types.Value{parent, child})
	if got := s.TakePendingFinalizations(); len(got) != 2 {
		t.Fatalf("historical edge removed queued root: %v", got)
	}
}

func TestWaifPublicationDoesNotMissLastReaderRelease(t *testing.T) {
	previousProcs := runtime.GOMAXPROCS(1)
	t.Cleanup(func() { runtime.GOMAXPROCS(previousProcs) })
	s := NewStore()
	reader := s.BeginSnapshot(0)
	readerTS := reader.readTS
	t.Cleanup(reader.Release)
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))

	// Ordinary builds race the two operations. The Elle probe forces the
	// reader to release after the publisher has sampled the history floor.
	floorSampled := make(chan struct{})
	var unblock func()
	if isolationprobe.Enabled {
		resume := make(chan struct{})
		isolationprobe.SetPause(func(point string, _ []string) {
			if point == "waif/floor-sampled" {
				close(floorSampled)
				<-resume
			}
		})
		t.Cleanup(func() { isolationprobe.SetPause(nil) })
		unblock = func() { close(resume) }
	}
	t.Cleanup(func() {
		if unblock != nil {
			unblock()
		}
	})
	published := make(chan types.ErrorCode, 1)
	go func() { published <- s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)) }()

	blockedIn := func(function string) bool {
		buffer := make([]byte, 256<<10)
		stack := string(buffer[:runtime.Stack(buffer, true)])
		for _, goroutine := range strings.Split(stack, "\n\n") {
			if strings.Contains(goroutine, t.Name()+".func") && strings.Contains(goroutine, function) && strings.Contains(goroutine, "Mutex.Lock") {
				return true
			}
		}
		return false
	}
	waitFor := func(description string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", description)
			}
			runtime.Gosched()
		}
	}
	if isolationprobe.Enabled {
		waitFor("publisher paused after advertising WAIF history", func() bool {
			select {
			case <-floorSampled:
				return true
			default:
				return false
			}
		})
		if !s.waifs.pending.Load() {
			t.Fatal("publisher did not advertise pending WAIF history")
		}
	}

	released := make(chan struct{})
	go func() { reader.Release(); close(released) }()
	waitFor("release completion or its pending-history prune", func() bool {
		select {
		case <-released:
			return true
		default:
		}
		return blockedIn("(*StoreTxn).release(")
	})
	if s.ActiveReadTransactions() != 0 || !reader.released.Load() {
		t.Fatal("reader did not deregister while publication was paused")
	}

	if unblock != nil {
		unblock()
		unblock = nil
	}
	select {
	case ec := <-published:
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("publisher did not finish")
	}
	select {
	case <-released:
	case <-time.After(5 * time.Second):
		t.Fatal("reader release did not finish")
	}
	if _, found := w.WaifImageAt(s.waifs.domain, readerTS); found {
		t.Error("last reader released, but its obsolete WAIF image remains")
	}
	if len(s.waifs.history) != 0 || s.waifs.pending.Load() {
		t.Errorf("last reader released, but history registry has %d entries, pending=%v", len(s.waifs.history), s.waifs.pending.Load())
	}
}

// commitRoutes runs a WAIF-dependent commit on each commit path: as it is, which
// is the decentralized path, and marked live-mutated, which is the coarse one.
var commitRoutes = []struct {
	name    string
	prepare func(*StoreTxn)
}{
	{"decentralized", func(*StoreTxn) {}},
	{"coarse", (*StoreTxn).MarkLiveMutated},
}

// A value write to an existing property slot must not move the object's property
// shape on either commit path, or every concurrent ancestry walk through the
// object fails validation.
func TestWaifDependentValueWriteKeepsPropertyShape(t *testing.T) {
	for _, route := range commitRoutes {
		t.Run(route.name, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			if ec := s.DirectTxn().DefineProperty(0, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			shape := s.liveObjectLocked(0).propertyShapeVersion
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			waifNumber(t, tx, w, 0)
			if ec := tx.SetPropertyValue(0, "p", types.NewInt(1)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			route.prepare(tx)
			if ec := tx.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			live := s.liveObjectLocked(0)
			if got, ec := s.DirectTxn().PropertyValue(0, "p"); ec != types.E_NONE || got.Int() != 1 {
				t.Fatalf("p = %v, %v; want 1", got, ec)
			}
			if live.propertyShapeVersion != shape {
				t.Fatalf("propertyShapeVersion moved %d -> %d on a value write", shape, live.propertyShapeVersion)
			}
		})
	}
}

// Both commit paths reshape verb dispatch only through verb edits or recycling. A
// WAIF-dependent value write must leave the memo clock alone, or every in-flight
// task that resolved a verb through the memo aborts.
func TestWaifDependentValueWriteKeepsVerbShape(t *testing.T) {
	for _, route := range commitRoutes {
		t.Run(route.name, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			if ec := s.DirectTxn().DefineProperty(0, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			verbShape := s.dispatch.shapeChangeTS.Load()
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			waifNumber(t, tx, w, 0)
			if ec := tx.SetPropertyValue(0, "p", types.NewInt(1)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			route.prepare(tx)
			if ec := tx.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if got := s.dispatch.shapeChangeTS.Load(); got != verbShape {
				t.Fatalf("dispatch.shapeChangeTS moved %d -> %d on a value write", verbShape, got)
			}
		})
	}
}

// A commit that reads or writes a WAIF takes the decentralized path, which holds
// store.mu shared, so it does not wait for readers holding it. The coarse path's
// exclusive lock would wait until the reader below lets go.
func TestWaifCommitDoesNotWaitForStoreReaders(t *testing.T) {
	for _, kind := range []string{"waif-write", "waif-read-object-write"} {
		t.Run(kind, func(t *testing.T) {
			s := NewStore()
			if err := s.Add(NewObject(0, 0)); err != nil {
				t.Fatal(err)
			}
			w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(0))
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			waifNumber(t, tx, w, 0)
			if kind == "waif-write" {
				if ec := tx.SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			} else if ec := tx.SetObjectName(0, "renamed"); ec != types.E_NONE {
				t.Fatal(ec)
			}

			s.mu.RLock()
			done := make(chan types.ErrorCode, 1)
			go func() { done <- tx.Commit() }()
			select {
			case ec := <-done:
				s.mu.RUnlock()
				if ec != types.E_NONE {
					t.Fatal(ec)
				}
			case <-time.After(2 * time.Second):
				s.mu.RUnlock()
				<-done
				t.Fatal("WAIF commit waited for a reader holding store.mu")
			}
			if kind == "waif-write" {
				waifNumber(t, s.DirectTxn(), w, 1)
			} else if got, ec := s.DirectTxn().ObjectName(0); ec != types.E_NONE || got != "renamed" {
				t.Fatalf("name = %q, %v", got, ec)
			}
		})
	}
}

// A WAIF write of the value the transaction already sees publishes nothing,
// as a property write of an Identical value does: a reader of the field stays
// valid, and the writer keeps its dependency on the value it saw.
func TestWaifSameValueWriteIsElided(t *testing.T) {
	s := atomicityFixture(t, 2)
	w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5))

	reader, writer := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader.Release()
	defer writer.Release()
	waifNumber(t, reader, w, 5)
	mustSet(t, reader, 1, "n", 1)
	requireNone(t, "same-value write", writer.SetWaifProperty(w, "n", types.NewInt(5)))
	if writer.hasWaifWrites() {
		t.Fatal("same-value write was staged")
	}
	mustCommit(t, writer)
	if ec := reader.Commit(); ec != types.E_NONE {
		t.Fatalf("reader lost to a same-value write: %v", ec)
	}

	// The eliding writer still depends on the value it saw.
	elider, other := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer elider.Release()
	defer other.Release()
	requireNone(t, "elided write", elider.SetWaifProperty(w, "n", types.NewInt(5)))
	mustSet(t, elider, 1, "n", 2)
	requireNone(t, "real write", other.SetWaifProperty(w, "n", types.NewInt(6)))
	mustCommit(t, other)
	if elider.Commit() != types.E_INVARG || !elider.ValidationFailed() {
		t.Fatal("elided write lost its dependency on the value it saw")
	}

	// A different value still publishes and still makes readers lose.
	reader2, writer2 := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader2.Release()
	defer writer2.Release()
	waifNumber(t, reader2, w, 6)
	mustSet(t, reader2, 1, "n", 3)
	requireNone(t, "changed write", writer2.SetWaifProperty(w, "n", types.NewInt(7)))
	mustCommit(t, writer2)
	if reader2.Commit() != types.E_INVARG {
		t.Fatal("reader survived a changed value")
	}
}

// A task that read one entry of a WAIF's map passes the boundary while another
// commit changes a different entry. The boundary carries that read as a read of
// the whole field, so it must carry the field version it validated.
func TestWaifEntryReadSurvivesBoundaryAfterOtherEntryChanged(t *testing.T) {
	for _, changed := range []int64{1, 2} {
		s := atomicityFixture(t, 2)
		key := types.NewInt(1)
		requireNone(t, "define", s.DirectTxn().DefineProperty(0, ":data", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
		w := types.NewWaif(0, 0)
		requireNone(t, "seed", s.DirectTxn().SetWaifProperty(w, "data", types.NewMap([][2]types.Value{{key, types.NewInt(5)}, {types.NewInt(2), types.NewInt(5)}})))
		tx := s.BeginSnapshot(0)
		defer func() { tx.Release() }()
		_, ec := tx.WaifClass(w)
		requireNone(t, "class", ec)
		captured, ok := tx.ProjectWaif(w, "data", nil, types.None, types.None, false)
		if !ok {
			t.Fatal("map read did not use projection")
		}
		tx.ObserveWaifKey(w, "data", captured, key, false)
		change := func(value int64) {
			t.Helper()
			data, _, ec := s.DirectTxn().WaifProperty(w, "data")
			requireNone(t, "read data", ec)
			requireNone(t, "write data", s.DirectTxn().SetWaifProperty(w, "data", data.MapSet(types.NewInt(changed), types.NewInt(value))))
		}
		change(6)
		next, _, ec := tx.CommitAndRenewCarryingReads()
		tx = next
		if changed == 1 {
			if ec == types.E_NONE {
				t.Fatal("boundary accepted a changed entry")
			}
			continue
		}
		requireNone(t, "boundary", ec)
		requireNone(t, "commit after the boundary", tx.validateReads())
		change(7)
		if tx.validateReads() == types.E_NONE {
			t.Fatal("a change after the boundary was not detected")
		}
	}
}

// Another commit may change a field of a WAIF this task has not read yet. The
// boundary accepts that, so a read after it must return the new value.
func TestWaifFieldFirstReadAfterBoundaryIsCurrent(t *testing.T) {
	s := atomicityFixture(t, 2)
	for _, name := range []string{":n", ":other"} {
		requireNone(t, "define", s.DirectTxn().DefineProperty(0, name, NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)))
	}
	w := types.NewWaif(0, 0)
	requireNone(t, "seed n", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(5)))
	requireNone(t, "seed other", s.DirectTxn().SetWaifProperty(w, "other", types.NewInt(5)))
	tx := s.BeginSnapshot(0)
	defer func() { tx.Release() }()
	_, _, ec := tx.WaifProperty(w, "other")
	requireNone(t, "read other", ec)
	requireNone(t, "change n", s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(6)))
	next, _, ec := tx.CommitAndRenewCarryingReads()
	requireNone(t, "boundary", ec)
	tx = next
	waifNumber(t, tx, w, 6)
	requireNone(t, "write", tx.SetWaifProperty(w, "n", types.NewInt(7)))
	requireNone(t, "commit", tx.Commit())
}
