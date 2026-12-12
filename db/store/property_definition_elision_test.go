package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestDefineRenameDeleteOnlyElidesAbsentDescendantSlots(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	parent := mustCreate(t, d, 0, false)
	a := mustCreate(t, d, parent, false)
	b := mustCreate(t, d, parent, false)
	child, ec := d.CreateObject([]types.ObjID{a, b}, 0, false)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	image := s.load(child)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	mustDefine(t, tx, parent, "probe", 1)
	mustSet(t, tx, child, "probe", 7)
	if ec := tx.RenameProperty(parent, "probe", "renamed"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if value, ec := tx.PropertyValue(child, "renamed"); ec != types.E_NONE || value.Int() != 7 {
		t.Fatalf("diamond child after rename = %v / %v, want 7", value, ec)
	}
	if ec := tx.DeleteDefinedProperty(parent, "renamed"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if tx.HasWrites() {
		t.Fatal("defined, renamed and deleted an unpublished slot but still staged writes")
	}
	mustCommit(t, tx)
	if got := s.load(child); got != image {
		t.Fatal("net-no-op on property subtree republished the child")
	}
}

func TestDefineDeleteKeepsPublishedDescendantDeletion(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	parent := mustCreate(t, d, 0, false)
	mustDefine(t, d, parent, "probe", 1)
	child := mustCreate(t, d, parent, false)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	if ec := tx.DeleteDefinedProperty(parent, "probe"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustDefine(t, tx, parent, "probe", 2)
	if ec := tx.DeleteDefinedProperty(parent, "probe"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustCommit(t, tx)
	if _, exists, ec := d.LocalProperty(child, "probe"); ec != types.E_NONE || exists {
		t.Fatalf("published child's slot still exists = %t / %v", exists, ec)
	}
}

func TestDefineDeleteElisionRetainsDescendantDependency(t *testing.T) {
	s := oneBodyStore(t)
	d := s.DirectTxn()
	parent := mustCreate(t, d, 0, false)
	child := mustCreate(t, d, parent, false)
	mustDefine(t, d, parent, "marker", 1)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	mustDefine(t, tx, parent, "probe", 1)
	if ec := tx.DeleteDefinedProperty(parent, "probe"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	mustDefine(t, d, child, "probe", 2)
	mustSet(t, tx, parent, "marker", 3)
	mustLose(t, tx, ConflictPropertyScan)
}
