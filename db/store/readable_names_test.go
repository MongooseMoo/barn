package store

import (
	"fmt"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestSharedEnumerationLists(t *testing.T) {
	s, ids := immutFixture(t, 3)
	parent, a, b := ids[0], ids[1], ids[2]
	mustOK(t, s.ChangeParents(a, []types.ObjID{parent}))
	direct := s.DirectTxn()
	prop := NewProperty(types.NewInt(0), 0, PropRead, false, true)
	mustOK(t, direct.DefineProperty(parent, "first", prop))
	old := s.BeginSnapshot(0)
	defer old.Release()
	children, ec := direct.NumberedChildrenList(parent)
	mustOK(t, ec)
	props, ec := direct.ReadableProperties(parent, 0, true)
	mustOK(t, ec)
	again, ec := old.NumberedChildrenList(parent)
	mustOK(t, ec)
	names, ec := old.ReadableProperties(parent, 0, true)
	mustOK(t, ec)
	if !children.SharesStorage(again) || !props.SharesStorage(names) {
		t.Fatal("repeated reads rebuilt the lists")
	}
	if _, ok := old.childrenReads.get(parent); !ok {
		t.Fatal("missing children read")
	}
	if _, ok := old.propertyShapeScans.get(parent); !ok {
		t.Fatal("missing property scan")
	}
	if _, ec := old.ReadableProperties(parent, b, false); ec != types.E_PERM {
		t.Fatalf("cached names bypassed permissions: %v", ec)
	}
	mustOK(t, s.ChangeParents(b, []types.ObjID{parent}))
	mustOK(t, direct.DefineProperty(parent, "second", prop))
	for _, tx := range []*StoreTxn{direct, old} {
		want := 2
		if tx == old {
			want = 1
		}
		c, ec := tx.NumberedChildrenList(parent)
		mustOK(t, ec)
		p, ec := tx.ReadableProperties(parent, 0, true)
		mustOK(t, ec)
		if c.Len() != want || p.Len() != want {
			t.Fatalf("got %v and %v, want length %d", c, p, want)
		}
	}
}

func BenchmarkSharedEnumerationLists(b *testing.B) {
	s, ids := immutFixture(b, 401)
	parent := ids[0]
	for i := range 200 {
		if ec := s.DirectTxn().DefineProperty(parent, fmt.Sprintf("p%d", i), NewProperty(types.NewInt(0), 0, PropRead, false, true)); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	for _, id := range ids[1:] {
		if ec := s.ChangeParents(id, ids[:1]); ec != types.E_NONE {
			b.Fatal(ec)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	b.Run("children", func(b *testing.B) {
		for b.Loop() {
			if c, ec := tx.NumberedChildrenList(parent); ec != types.E_NONE || c.Len() != 400 {
				b.Fatal(ec, c.Len())
			}
		}
	})
	b.Run("properties", func(b *testing.B) {
		for b.Loop() {
			if p, ec := tx.ReadableProperties(parent, 0, true); ec != types.E_NONE || p.Len() != 200 {
				b.Fatal(ec, p.Len())
			}
		}
	})
}

func TestReadableNamesChecksAuthorityAndMarksScans(t *testing.T) {
	const receiver types.ObjID = 2
	const owner types.ObjID = 3
	b := NewObjectBuilder(receiver)
	b.SetOwner(owner)
	b.SetPropDefsCount(4)
	b.ResetProperties(map[string]Property{
		"Zebra":     NewProperty(types.None, owner, 0, false, true),
		"Inherited": NewProperty(types.None, owner, 0, true, false),
		"Alpha":     NewProperty(types.None, owner, 0, false, true),
	}, []string{"Zebra", "Inherited", "Missing", "Alpha"})
	b.AppendVerb(NewVerb([]string{"Look", "L*ook"}, owner, 0, VerbArgs{}, nil))
	b.AppendVerb(NewVerb([]string{"Check"}, owner, 0, VerbArgs{}, nil))
	store := NewStore()
	if err := store.Add(b.Build()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		programmer types.ObjID
		wizard     bool
		public     bool
		want       types.ErrorCode
	}{
		{"denied", 4, false, false, types.E_PERM},
		{"owner", owner, false, false, types.E_NONE},
		{"wizard", 4, true, false, types.E_NONE},
		{"public", 4, false, true, types.E_NONE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if ec := store.DirectTxn().SetObjectFlag(receiver, FlagRead, tc.public); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := store.BeginSnapshot(0)
			defer tx.Release()
			props, propCode := tx.ReadableProperties(receiver, tc.programmer, tc.wizard)
			verbs, verbCode := tx.ReadableVerbs(receiver, tc.programmer, tc.wizard)
			if propCode != tc.want || verbCode != tc.want {
				t.Fatalf("properties: %v, verbs: %v, want %v", propCode, verbCode, tc.want)
			}
			obj := tx.object(receiver)
			// A wizard reads whatever the owner and flags say.
			reads := &tx.scalarReads
			if tc.wizard {
				reads = &tx.existenceReads
			}
			if got, recorded := reads.get(receiver); !recorded || got != obj.scalarVersion {
				t.Fatalf("object read = %v (%t), want %v", got, recorded, obj.scalarVersion)
			}
			allowed := tc.want == types.E_NONE
			propVersion, propScanned := tx.propertyShapeScans.get(receiver)
			verbVersion, verbScanned := tx.verbScans.get(receiver)
			if propScanned != allowed || verbScanned != allowed ||
				allowed && (propVersion != obj.propertyShapeVersion || verbVersion != obj.verbVersion) {
				t.Fatalf("property scan %v (%t), verb scan %v (%t), allowed %t", propVersion, propScanned, verbVersion, verbScanned, allowed)
			}
			if !allowed {
				return
			}
			if want := types.NewList2(types.NewStr("Zebra"), types.NewStr("Alpha")); !props.Identical(want) {
				t.Fatalf("properties = %v, want %v", props, want)
			}
			if want := types.NewList2(types.NewStr("Look L*ook"), types.NewStr("Check")); !verbs.Identical(want) {
				t.Fatalf("verbs = %v, want %v", verbs, want)
			}
		})
	}
	tx := store.BeginSnapshot(0)
	defer tx.Release()
	if _, ec := tx.ReadableProperties(999, owner, false); ec != types.E_INVARG {
		t.Fatalf("missing receiver: properties returned %v", ec)
	}
	if _, ec := tx.ReadableVerbs(999, owner, false); ec != types.E_INVARG {
		t.Fatalf("missing receiver: verbs returned %v", ec)
	}
	if got, recorded := tx.scalarReads.get(999); !recorded || got != absentObjectRead {
		t.Fatalf("missing receiver read = %v (%t), want absent read", got, recorded)
	}
}
