package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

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
			if got, recorded := tx.scalarReads.get(receiver); !recorded || got != obj.scalarVersion {
				t.Fatalf("scalar read = %v (%t), want %v", got, recorded, obj.scalarVersion)
			}
			allowed := tc.want == types.E_NONE
			propVersion, propScanned := tx.propertyScans.get(receiver)
			verbVersion, verbScanned := tx.verbScans.get(receiver)
			if propScanned != allowed || verbScanned != allowed ||
				allowed && (propVersion != obj.propertyVersion || verbVersion != obj.verbVersion) {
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
