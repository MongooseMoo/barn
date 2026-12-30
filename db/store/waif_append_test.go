package store

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/types"
)

var appendPlan = slotop.Plan{Kind: slotop.Append}

func appendProjected(t *testing.T, tx *StoreTxn, record types.Value, limit int) {
	t.Helper()
	view, ok := tx.ProjectProperty(1, "records", &appendPlan, types.None, types.None)
	if !ok {
		t.Fatal("the append was not projected")
	}
	_, ok, err := tx.WriteProjected(1, "records", &appendPlan, view.Value.Append(record), limit, func(PropertyView) error { return nil })
	if !ok || err != nil {
		t.Fatalf("the append was not staged for a merge: %v %v", ok, err)
	}
}

// waifAppendFixture has a list of one record under a size limit, and a function
// that makes further records of a given text length in a transaction.
func waifAppendFixture(t *testing.T) (*Store, types.Value, func(*StoreTxn, int) types.Value) {
	t.Helper()
	s := atomicityFixture(t, 2)
	direct := s.DirectTxn()
	for _, slot := range []string{":load", ":child"} {
		mustDefine(t, direct, 0, slot, 0)
	}
	record := func(tx *StoreTxn, n int) types.Value {
		w := types.NewWaif(0, 0)
		requireNone(t, "fill record", tx.SetWaifProperty(w, "load", types.NewStr(strings.Repeat("a", n))))
		return w
	}
	first := record(direct, 10)
	if ec := direct.DefineProperty(1, "records", NewProperty(types.NewList([]types.Value{first}), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	return s, first, record
}

// Two tasks that append a WAIF to one list both keep their work, as two that
// append a number do.
func TestConcurrentWaifAppendsMerge(t *testing.T) {
	s, _, record := waifAppendFixture(t)
	a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
	defer a.Release()
	defer b.Release()
	appendProjected(t, a, record(a, 20), 1<<20)
	appendProjected(t, b, record(b, 30), 1<<20)
	requireNone(t, "first append", a.Commit())
	requireNone(t, "second append", b.Commit())
	if list, _ := s.DirectTxn().PropertyValue(1, "records"); list.Len() != 3 {
		t.Fatalf("%d records, want 3", list.Len())
	}
}

// The merged list is measured as it is when it is published: with the other
// task's record, and with records that grew meanwhile. It commits exactly when it
// fits, and a refusal is a conflict that runs the task again.
func TestMergedWaifAppendKeepsTheSizeLimit(t *testing.T) {
	merged, refused := 0, 0
	for grown := 0; grown <= 60; grown += 20 {
		for headroom := -40; headroom <= 40; headroom++ {
			s, first, record := waifAppendFixture(t)
			b := s.BeginSnapshot(0)
			own := record(b, 30)
			list, _ := s.DirectTxn().PropertyValue(1, "records")
			direct := s.DirectTxn()
			full := list.Append(record(direct, 20)).Append(record(direct, 30))
			limit := direct.ValueBytes(full) + grown + headroom
			appendProjected(t, b, own, limit)
			a := s.BeginSnapshot(0)
			appendProjected(t, a, record(a, 20), 1<<20)
			requireNone(t, "first append", a.Commit())
			a.Release()
			requireNone(t, "growth", s.DirectTxn().SetWaifProperty(first, "load", types.NewStr(strings.Repeat("a", 10+grown))))
			ec := b.Commit()
			if ec == types.E_NONE {
				merged++
				now, _ := s.DirectTxn().PropertyValue(1, "records")
				if size := s.DirectTxn().ValueBytes(now); now.Len() != 3 || size > limit {
					t.Fatalf("grown %d headroom %d: %d records of %d bytes, limit %d", grown, headroom, now.Len(), size, limit)
				}
			} else if refused++; !b.ValidationFailed() {
				t.Fatalf("grown %d headroom %d: %v is not a conflict", grown, headroom, ec)
			}
			if headroom < 0 && ec == types.E_NONE || grown == 0 && headroom >= 0 && ec != types.E_NONE {
				t.Fatalf("grown %d headroom %d: commit gave %v", grown, headroom, ec)
			}
			b.Release()
		}
	}
	if merged == 0 || refused == 0 {
		t.Fatalf("merged %d, refused %d", merged, refused)
	}
}

// A record that holds another WAIF is not measured at commit: the task runs again.
func TestWaifAppendBesideNestedWaifRetries(t *testing.T) {
	s, first, record := waifAppendFixture(t)
	b := s.BeginSnapshot(0)
	defer b.Release()
	appendProjected(t, b, record(b, 30), 1<<20)
	a := s.BeginSnapshot(0)
	defer a.Release()
	appendProjected(t, a, record(a, 20), 1<<20)
	requireNone(t, "first append", a.Commit())
	direct := s.DirectTxn()
	requireNone(t, "nest", direct.SetWaifProperty(first, "child", record(direct, 1)))
	if ec := b.Commit(); ec == types.E_NONE || !b.ValidationFailed() {
		t.Fatalf("commit gave %v, want a conflict", ec)
	}
}
