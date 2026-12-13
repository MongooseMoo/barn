package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func storeWithPrivateSlots(tb testing.TB, slots int) (*Store, types.ObjID, types.ObjID) {
	tb.Helper()
	s := NewStore()
	parent, child := loadedClass(tb, s, slots+1)
	seedPrivateSlots(tb, s, child, slots)
	return s, parent, child
}

func seedPrivateSlots(tb testing.TB, s *Store, child types.ObjID, slots int) {
	tb.Helper()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for i := 1; i <= slots; i++ {
		if ec := tx.SetPropertyValue(child, fmt.Sprintf("p%03d", i), types.NewInt(-int64(i))); ec != types.E_NONE {
			tb.Fatalf("seed slot %d: %v", i, ec)
		}
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		tb.Fatalf("commit seed: %v", ec)
	}
}

func checkPrivateSlotValue(t *testing.T, tx *StoreTxn, obj types.ObjID, name string, want int64) {
	t.Helper()
	value, ec := tx.PropertyValue(obj, name)
	if ec != types.E_NONE || !value.Equal(types.NewInt(want)) {
		t.Fatalf("%s = %v, %v; want %d", name, value, ec, want)
	}
}

func TestTxnPrivateSlotWriteSharesUnchangedSlots(t *testing.T) {
	s, _, obj := storeWithPrivateSlots(t, 64)
	old := s.load(obj)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	allow := func(PropertyView) error { return nil }
	for i, want := range []int64{901, 902, -1, 903} {
		prev, outcome, ec, err := tx.WriteLocalProperty(obj, "p001", types.NewInt(want), allow)
		wantPrev := []int64{-1, 901, 902, -1}[i]
		if err != nil || ec != types.E_NONE || outcome != LocalWriteDone || !prev.Equal(types.NewInt(wantPrev)) {
			t.Fatalf("write %d = %v, %v, %v, %v; want previous %d", i, prev, outcome, ec, err, wantPrev)
		}
		checkPrivateSlotValue(t, tx, obj, "p001", want)
		checkPrivateSlotValue(t, s.DirectTxn(), obj, "p001", -1)
	}
	staged := tx.object(obj)
	if staged.properties.s.set == old.properties.s.set || staged.properties.s.set.right != old.properties.s.set.right {
		t.Fatal("repeated writes should copy the edited path and share the untouched subtree")
	}
	if ec := tx.SetPropertyValue(obj, "p000", types.NewInt(900)); ec != types.E_NONE {
		t.Fatalf("set clear inherited slot: %v", ec)
	}
	checkPrivateSlotValue(t, tx, obj, "p000", 900)
	checkPrivateSlotValue(t, tx, obj, "p001", 903)
	checkPrivateSlotValue(t, tx, obj, "p064", -64)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p000", 0)
	tx.Release()
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p001", -1)
}

func TestTxnPrivateSlotWritesPreserveIsolation(t *testing.T) {
	s, parent, obj := storeWithPrivateSlots(t, 64)
	before := s.load(obj).properties.s.set
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	first := s.BeginSnapshot(0)
	defer first.Release()
	same := s.BeginSnapshot(0)
	defer same.Release()
	disjoint := s.BeginSnapshot(0)
	defer disjoint.Release()
	abort := s.BeginSnapshot(0)
	defer abort.Release()
	for _, write := range []struct {
		tx    *StoreTxn
		name  string
		value int64
	}{
		{first, "p001", 91}, {same, "p001", 92}, {disjoint, "p002", 93}, {abort, "p000", 94},
	} {
		if ec := write.tx.SetPropertyValue(obj, write.name, types.NewInt(write.value)); ec != types.E_NONE {
			t.Fatalf("stage %s: %v", write.name, ec)
		}
	}
	var visits int
	if ec := abort.VisitPropertyValues(obj, func(value types.Value) {
		if value.Equal(types.NewInt(94)) {
			visits++
		}
	}); ec != types.E_NONE || visits != 1 {
		t.Fatalf("VisitPropertyValues = %v, visits = %d; want one staged inherited override", ec, visits)
	}
	if clear, ec := s.DirectTxn().PropertyClearState(obj, "p000"); ec != types.E_NONE || !clear {
		t.Fatalf("live inherited property's clear flag = %v, %v", clear, ec)
	}
	if ec := first.Commit(); ec != types.E_NONE {
		t.Fatalf("first commit: %v", ec)
	}
	if after := s.load(obj).properties.s.set; after == before || after.right != before.right {
		t.Fatal("committed write should copy the edited path and share the untouched subtree")
	}
	if ec := disjoint.Commit(); ec != types.E_NONE {
		t.Fatalf("disjoint commit: %v", ec)
	}
	if ec := same.Commit(); ec != types.E_INVARG || !same.ValidationFailed() {
		t.Fatalf("same-slot commit = %v; want validation conflict", ec)
	}
	checkPrivateSlotValue(t, reader, obj, "p001", -1)
	checkPrivateSlotValue(t, reader, obj, "p002", -2)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p001", 91)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p002", 93)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p000", 0)
	checkPrivateSlotValue(t, s.DirectTxn(), parent, "p001", 1)
}

func TestTxnPrivateSlotClearPreservesPublishedOverride(t *testing.T) {
	s, _, obj := storeWithPrivateSlots(t, 64)
	reader, writer := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader.Release()
	defer writer.Release()
	before := s.load(obj).properties.s.set
	if ec := writer.ClearPropertyOverride(obj, "p001"); ec != types.E_NONE {
		t.Fatalf("stage clear: %v", ec)
	}
	checkPrivateSlotValue(t, writer, obj, "p001", 1)
	if ec := writer.Commit(); ec != types.E_NONE {
		t.Fatalf("commit clear: %v", ec)
	}
	if after := s.load(obj).properties.s.set; after == before || after.right != before.right {
		t.Fatal("clear should copy the edited path and share the untouched subtree")
	}
	checkPrivateSlotValue(t, reader, obj, "p001", -1)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p001", 1)
	if clear, ec := s.DirectTxn().PropertyClearState(obj, "p001"); ec != types.E_NONE || !clear {
		t.Fatalf("live clear state = %v, %v; want true, E_NONE", clear, ec)
	}
}

func TestTxnPrivateSlotWriteSurvivesInheritedSlotDeletion(t *testing.T) {
	s := NewStore()
	parent, _ := loadedClass(t, s, 65)
	obj, ec := s.DirectTxn().CreateObject([]types.ObjID{parent}, 1)
	if ec != types.E_NONE {
		t.Fatalf("create child: %v", ec)
	}
	seedPrivateSlots(t, s, obj, 64)
	reader := s.BeginSnapshot(0)
	defer reader.Release()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.SetPropertyValue(obj, "p000", types.NewInt(90)); ec != types.E_NONE {
		t.Fatalf("stage inherited override: %v", ec)
	}
	if ec := tx.DeleteDefinedProperty(parent, "p001"); ec != types.E_NONE {
		t.Fatalf("delete parent definition: %v", ec)
	}
	checkPrivateSlotValue(t, tx, obj, "p000", 90)
	if _, ec := tx.PropertyValue(obj, "p001"); ec != types.E_PROPNF {
		t.Fatalf("read removed inherited slot = %v; want E_PROPNF", ec)
	}
	checkPrivateSlotValue(t, reader, obj, "p000", 0)
	checkPrivateSlotValue(t, reader, obj, "p001", -1)
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("commit: %v", ec)
	}
	checkPrivateSlotValue(t, reader, obj, "p000", 0)
	checkPrivateSlotValue(t, reader, obj, "p001", -1)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p000", 90)
	if _, ec := s.DirectTxn().PropertyValue(obj, "p001"); ec != types.E_PROPNF {
		t.Fatalf("read committed deletion = %v; want E_PROPNF", ec)
	}
}

func BenchmarkTxnPrivateSlotWrite(b *testing.B) {
	for _, slots := range []int{8, 64, 256, 1024} {
		for _, commit := range []bool{false, true} {
			mode := "stage"
			if commit {
				mode = "commit"
			}
			b.Run(fmt.Sprintf("%s/slots=%d", mode, slots), func(b *testing.B) {
				s, _, obj := storeWithPrivateSlots(b, slots)
				b.ReportAllocs()
				var value int64
				for b.Loop() {
					value++
					tx := s.BeginSnapshot(0)
					if ec := tx.SetPropertyValue(obj, "p001", types.NewInt(value)); ec != types.E_NONE {
						b.Fatalf("stage: %v", ec)
					}
					if commit {
						if ec := tx.Commit(); ec != types.E_NONE {
							b.Fatalf("commit: %v", ec)
						}
					}
					tx.Release()
				}
			})
		}
	}
}

func storeWithOverflowSlots(tb testing.TB, slots int) (*Store, types.ObjID) {
	tb.Helper()
	const id types.ObjID = 1
	s := NewStore()
	b := NewObjectBuilder(id)
	b.SetOwner(id)
	props := make(map[string]Property, slots)
	names := make([]string, slots)
	for i := range names {
		name := fmt.Sprintf("p%03d", i)
		props[name] = NewProperty(types.NewInt(int64(i)), id, PropRead|PropWrite, false, true)
		names[i] = name
	}
	b.ResetProperties(props, names)
	if err := s.Add(b.Build()); err != nil {
		tb.Fatal(err)
	}
	return s, id
}

func TestTxnOverflowSlotWritesPreserveSnapshots(t *testing.T) {
	s, obj := storeWithOverflowSlots(t, 1024)
	before := s.load(obj).properties.s.over
	reader, first, second := s.BeginSnapshot(0), s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer reader.Release()
	defer first.Release()
	defer second.Release()
	for i, write := range []*StoreTxn{first, second} {
		name := fmt.Sprintf("p%03d", i+1)
		if ec := write.SetPropertyValue(obj, name, types.NewInt(int64(91+i))); ec != types.E_NONE {
			t.Fatalf("stage %s: %v", name, ec)
		}
		checkPrivateSlotValue(t, write, obj, name, int64(91+i))
	}
	for _, write := range []*StoreTxn{first, second} {
		if ec := write.Commit(); ec != types.E_NONE {
			t.Fatalf("commit: %v", ec)
		}
		if after := s.load(obj).properties.s.over; after == before || after.right != before.right {
			t.Fatal("committed write should copy the edited path and share the untouched subtree")
		} else {
			before = after
		}
	}
	checkPrivateSlotValue(t, reader, obj, "p001", 1)
	checkPrivateSlotValue(t, reader, obj, "p002", 2)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p001", 91)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p002", 92)
	checkPrivateSlotValue(t, s.DirectTxn(), obj, "p999", 999)
}

func BenchmarkTxnOverflowSlotWrite(b *testing.B) {
	for _, slots := range []int{8, 64, 256, 1024} {
		b.Run(fmt.Sprintf("slots=%d", slots), func(b *testing.B) {
			s, obj := storeWithOverflowSlots(b, slots)
			b.ReportAllocs()
			value := int64(1)
			for b.Loop() {
				value++
				tx := s.BeginSnapshot(0)
				if ec := tx.SetPropertyValue(obj, "p001", types.NewInt(value)); ec != types.E_NONE {
					b.Fatalf("stage: %v", ec)
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					b.Fatalf("commit: %v", ec)
				}
				tx.Release()
			}
		})
	}
}
