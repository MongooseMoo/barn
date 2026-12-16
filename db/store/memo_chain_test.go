package store

import (
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func TestMemoChainInstructionAcrossStores(t *testing.T) {
	first, second := siteWorld(t), siteWorld(t)
	site := NewVerbCallSite()
	check := func(s *Store, want types.ObjID) {
		t.Helper()
		tx := s.BeginSliceSnapshot(false)
		defer tx.ReturnSliceSnapshot()
		if _, def, err := tx.FindCallableVerbAt(site, 2, "look"); err != nil || def != want {
			t.Fatalf("call-site lookup got #%d %v, want #%d", def, err, want)
		}
	}
	// Equal shape epochs do not imply equal paths. Only the second
	// world shadows the root verb on the receiver's own ancestry.
	addVerbT(t, first, 3, []string{"look"}, VerbRead|VerbExecute)
	addVerbT(t, second, 1, []string{"look"}, VerbRead|VerbExecute)
	check(first, 0)
	check(first, 0)
	if path := site.paths[0].Load(); path == nil || path.domain != first.dispatchDomain {
		t.Fatal("first store did not populate the shared instruction")
	}
	check(second, 1)
	check(first, 0)
	addVerbT(t, first, 1, []string{"look"}, VerbRead|VerbExecute)
	check(first, 1)
}

func TestMemoChainUnrelatedEdits(t *testing.T) {
	s := propMemoStore(t)
	addVerbT(t, s, 0, []string{"look"}, VerbRead|VerbExecute)
	read := func(tx *StoreTxn) {
		t.Helper()
		if _, def, err := tx.FindCallableVerb(2, "look"); err != nil || def != 0 {
			t.Fatalf("inherited verb: #%d, %v", def, err)
		}
		if _, _, err := tx.FindCallableVerb(2, "missing"); err == nil {
			t.Fatal("unexpected verb")
		}
		if v, ec := tx.PropertyValue(2, "p"); ec != types.E_NONE || v.Str() != "root" {
			t.Fatalf("inherited value: %v %v", v, ec)
		}
		if _, ec := tx.PropertyValue(2, "missing"); ec != types.E_PROPNF {
			t.Fatalf("absent property: %v", ec)
		}
	}
	warm := s.BeginSnapshot(0)
	read(warm)
	warm.Release()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	read(tx)
	if !tx.usedVerbMemo || !tx.usedPropMemo {
		t.Fatal("warmup did not take both memo paths")
	}
	addVerbT(t, s, 3, []string{"missing"}, VerbRead|VerbExecute)
	mustOK(t, s.DirectTxn().DefineProperty(3, "missing", NewProperty(types.NewInt(9), 0, PropRead, false, true)))
	if ec := tx.validateReads(); ec != types.E_NONE {
		t.Fatalf("other branch broke validation: %v %+v", ec, tx.meta.conflicts)
	}
	check := s.BeginSnapshot(0)
	defer check.Release()
	read(check)
	if !check.usedVerbMemo || !check.usedPropMemo || len(check.meta.verbMemoHits) != 2 || len(check.meta.propMemoHits) != 2 {
		t.Fatal("other branch discarded a shared path")
	}
	next := tx.renewAtCurrentClock(nil)
	if next == nil {
		t.Fatal("other branch stopped renewed reads")
	}
	defer next.Release()
	addVerbT(t, s, 1, []string{"missing"}, VerbRead|VerbExecute)
	mustOK(t, s.DirectTxn().SetPropertyValue(1, "p", types.NewStr("mid")))
	if ec := next.validateReads(); ec == types.E_NONE {
		t.Fatal("renewal lost inherited dependencies")
	}
	var verb, prop bool
	for _, c := range next.meta.conflicts {
		verb = verb || c.Kind == ConflictVerbShape && c.ObjID == 1
		prop = prop || c.Kind == ConflictPropertyMemoShape && c.ObjID == 1
	}
	if !verb || !prop {
		t.Fatalf("missing responsible ancestor in conflicts: %+v", next.meta.conflicts)
	}
	if stale := next.renewAtCurrentClock(nil); stale != nil {
		stale.Release()
		t.Fatal("accepted stale inherited dependencies")
	}
	fresh := s.BeginSnapshot(0)
	defer fresh.Release()
	if _, def, err := fresh.FindCallableVerb(2, "missing"); err != nil || def != 1 {
		t.Fatalf("new verb: #%d %v", def, err)
	}
	if v, ec := fresh.PropertyValue(2, "p"); ec != types.E_NONE || v.Str() != "mid" {
		t.Fatalf("new override: %v %v", v, ec)
	}
}

func TestMemoChainInvalidatedAncestor(t *testing.T) {
	s := propMemoStore(t)
	addVerbT(t, s, 0, []string{"look"}, VerbRead|VerbExecute)
	warm := s.BeginSnapshot(0)
	warm.FindCallableVerb(2, "look")
	warm.PropertyValue(2, "p")
	warm.Release()
	mustOK(t, s.DirectTxn().SetObjectFlag(1, FlagInvalid, true))
	next := s.BeginSnapshot(0)
	defer next.Release()
	if _, def, err := next.FindCallableVerb(2, "look"); err == nil {
		t.Fatalf("dispatch passed through invalid #1 to #%d", def)
	}
	if _, ec := next.PropertyValue(2, "p"); ec != types.E_PROPNF {
		t.Fatalf("property lookup passed through invalid #1: %v", ec)
	}
}

// A WAIF-only writer does not privatize a numbered object. It keeps the
// deferred ancestry checks until commit, including across a hot renewal.
func TestMemoChainWaifWriter(t *testing.T) {
	for _, path := range []string{"commit", "renew"} {
		for _, edit := range []string{"off path", "shadow", "clear flip", "parents", "invalid"} {
			t.Run(path+"/"+edit, func(t *testing.T) {
				s := propMemoStore(t)
				s.MarkHotProperty(3, "w")
				addVerbT(t, s, 0, []string{"look"}, VerbRead|VerbExecute)
				read := func(tx *StoreTxn) {
					t.Helper()
					if _, def, err := tx.FindCallableVerb(2, "look"); err != nil || def != 0 {
						t.Fatalf("inherited dispatch: #%d %v", def, err)
					}
					if v, ec := tx.PropertyValue(2, "p"); ec != types.E_NONE || v.Str() != "root" {
						t.Fatalf("inherited value: %v %v", v, ec)
					}
				}
				warm := s.BeginSnapshot(0)
				read(warm)
				warm.Release()
				w := types.NewWaif(0, 0).SetProperty("n", types.NewInt(5))
				tx := s.BeginSnapshot(0)
				defer func() { tx.Release() }()
				read(tx)
				mustOK(t, tx.SetWaifProperty(w, "n", types.NewInt(6)))
				if len(tx.owned) != 0 || !tx.usedPropMemo || !tx.usedVerbMemo {
					t.Fatal("expected a WAIF-only writer with both paths deferred")
				}
				switch edit {
				case "off path":
					addVerbT(t, s, 3, []string{"look"}, VerbRead|VerbExecute)
					mustOK(t, s.DirectTxn().DefineProperty(3, "p", NewProperty(types.NewInt(9), 0, PropRead, false, true)))
				case "shadow":
					addVerbT(t, s, 1, []string{"look"}, VerbRead|VerbExecute)
				case "clear flip":
					mustOK(t, s.DirectTxn().SetPropertyValue(1, "p", types.NewStr("mid")))
				case "parents":
					mustOK(t, s.ChangeParents(1, nil))
				case "invalid":
					mustOK(t, s.DirectTxn().SetObjectFlag(1, FlagInvalid, true))
				}
				if path == "renew" {
					commitValue(t, s, 3, "w", types.NewInt(7))
					v, ec, next := tx.FindPropertyRenewing(3, "w")
					mustOK(t, ec)
					renewed := next != tx
					tx = next
					if renewed != (edit == "off path") || renewed && v.Value.Int() != 7 {
						t.Fatalf("renewed=%v value=%v", renewed, v.Value)
					}
				}
				ec := tx.Commit()
				if edit == "off path" {
					mustOK(t, ec)
					waifNumber(t, s.DirectTxn(), w, 6)
				} else {
					if ec == types.E_NONE || !tx.ValidationFailed() {
						t.Fatalf("stale writer: %v", ec)
					}
					waifNumber(t, s.DirectTxn(), w, 5)
				}
			})
		}
	}
}
