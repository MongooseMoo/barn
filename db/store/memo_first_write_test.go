package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestFirstWriteMemo(t *testing.T) {
	for _, shadow := range []bool{false, true} {
		s, tx := memoUserTxn(t)
		lookTimes(t, tx, 1)
		if !tx.usedVerbMemo {
			t.Fatal("cold dispatch")
		}
		if ec := tx.SetPropertyValue(2, "p", types.NewInt(1)); ec != types.E_NONE {
			t.Fatal(ec)
		}
		if tx.usedVerbMemo || tx.verbScans.len() != 3 {
			t.Fatalf("shape clock=%v, scans=%v", tx.usedVerbMemo, tx.verbScans)
		}
		want := types.E_NONE
		if shadow {
			addVerbT(t, s, 1, []string{"look"}, VerbRead|VerbExecute)
			want = types.E_INVARG
		} else if _, ec := s.DirectTxn().CreateObject([]types.ObjID{0}, 0); ec != types.E_NONE {
			t.Fatal(ec)
		}
		if got := tx.Commit(); got != want {
			t.Fatalf("shadow=%v commit=%v want %v", shadow, got, want)
		}
	}
}

func TestFirstWriteMemoProperty(t *testing.T) {
	s := propMemoStore(t)
	warmPropMemo(t, s, 2, "p")
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if _, _, ec := tx.findProperty(2, "p"); ec != types.E_NONE || !tx.usedPropMemo {
		t.Fatalf("expected inherited hit, got %v", ec)
	}
	writeW(t, tx, 1)
	if tx.usedPropMemo || tx.propertyReads.len() < 3 {
		t.Fatalf("incomplete property path %v", tx.propertyReads)
	}
}
