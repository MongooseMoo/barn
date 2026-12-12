package store

import (
	"context"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestRenumberReplacementInvalidatesInheritedPropertyRead(t *testing.T) {
	s := NewStore()
	if err := s.Add(NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	direct := s.DirectTxn()
	if ec := direct.DefineProperty(0, "rate", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	create := func(parent types.ObjID) types.ObjID {
		t.Helper()
		id, ec := direct.CreateObject([]types.ObjID{parent}, 0, false)
		if ec != types.E_NONE {
			t.Fatal(ec)
		}
		return id
	}
	branch := create(0)
	destination := create(branch)
	source := create(0)
	writer := s.BeginSnapshot(0)
	defer writer.Release()
	if ec := writer.SetPropertyValue(branch, "rate", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	grant, err := s.AcquireExclusive(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer grant.Release()
		if err := s.Recycle(destination); err != nil {
			t.Fatal(err)
		}
		if err := s.Renumber(source, destination); err != nil {
			t.Fatal(err)
		}
	}()
	if p, ec := writer.FindProperty(destination, "rate"); ec != types.E_NONE || p.Value != types.NewInt(2) {
		t.Fatalf("snapshot rate = %v, %v, want 2", p.Value, ec)
	}
	if p, ec := direct.FindProperty(destination, "rate"); ec != types.E_NONE || p.Value != types.NewInt(0) {
		t.Fatalf("replacement rate = %v, %v, want 0", p.Value, ec)
	}
	if ec := writer.Commit(); ec != types.E_INVARG || !hasConflict(writer.Conflicts(), ConflictProperty, destination, "rate") {
		t.Fatalf("commit = %v, conflicts = %+v; want stale inherited rate on the replaced object", ec, writer.Conflicts())
	}
	if p, ec := direct.FindProperty(branch, "rate"); ec != types.E_NONE || p.Value != types.NewInt(0) {
		t.Fatalf("branch rate after rejected commit = %v, %v, want 0", p.Value, ec)
	}
	retry := s.BeginSnapshot(0)
	defer retry.Release()
	if ec := retry.SetPropertyValue(branch, "rate", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if p, ec := retry.FindProperty(destination, "rate"); ec != types.E_NONE || p.Value != types.NewInt(0) {
		t.Fatalf("serial retry rate = %v, %v, want 0", p.Value, ec)
	}
	if ec := retry.Commit(); ec != types.E_NONE {
		t.Fatalf("serial retry commit = %v", ec)
	}
	if p, ec := direct.FindProperty(branch, "rate"); ec != types.E_NONE || p.Value != types.NewInt(2) {
		t.Fatalf("published branch rate = %v, %v, want 2", p.Value, ec)
	}
}
