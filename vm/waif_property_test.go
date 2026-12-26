package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"

	"github.com/MongooseMoo/barn/types"
)

func TestWaifWizardAndProgrammerIntrinsicsAreFalse(t *testing.T) {
	waif := types.NewWaif(10, 1)
	for _, property := range []string{"wizard", "programmer"} {
		t.Run(property, func(t *testing.T) {
			machine := NewVM(nil, nil)
			if err := machine.getWaifProp(waif, property); err != nil {
				t.Fatalf("getWaifProp(%q) failed: %v", property, err)
			}
			value := machine.Pop()
			if value.Type() != types.TYPE_INT || value.Int() != 0 {
				t.Fatalf("waif.%s = %v, want integer 0", property, value)
			}
		})
	}
}

func TestWaifPropertyRespectsClassAccess(t *testing.T) {
	for _, tc := range []struct {
		name       string
		perms      dbstore.PropertyPerms
		programmer types.ObjID
		wizard     bool
		read       bool
		write      bool
	}{
		{name: "private stranger", programmer: 3},
		{name: "public read", perms: dbstore.PropRead, programmer: 3, read: true},
		{name: "public write", perms: dbstore.PropWrite, programmer: 3, write: true},
		{name: "class property owner", programmer: 1, read: true, write: true},
		{name: "chown class property owner", perms: dbstore.PropChown, programmer: 1},
		{name: "chown waif owner", perms: dbstore.PropChown, programmer: 2, read: true, write: true},
		{name: "wizard", programmer: 3, wizard: true, read: true, write: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := dbstore.NewStore()
			for id := types.ObjID(0); id < 4; id++ {
				if err := s.Add(dbstore.NewObject(id, id)); err != nil {
					t.Fatal(err)
				}
			}
			direct := s.DirectTxn()
			if ec := direct.DefineProperty(0, ":value", dbstore.NewProperty(types.NewInt(10), 1, tc.perms, false, true)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			defaultWaif, overrideWaif := types.NewWaif(0, 2), types.NewWaif(0, 2)
			if ec := direct.SetWaifProperty(overrideWaif, "value", types.NewInt(20)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			setTestWizardFlag(s, tc.programmer, tc.wizard)
			tx := s.BeginSnapshot(0)
			t.Cleanup(tx.Release)
			machine := NewVM(s, nil)
			machine.Context = &task.Context{Store: s, StoreTxn: tx, Programmer: tc.programmer}
			for _, instance := range []struct {
				name string
				waif types.Value
				want int64
			}{{"default", defaultWaif, 10}, {"override", overrideWaif, 20}} {
				t.Run(instance.name, func(t *testing.T) {
					err := machine.getWaifProp(instance.waif, "value")
					if tc.read {
						if err != nil || !machine.Pop().Equal(types.NewInt(instance.want)) {
							t.Fatalf("authorized read failed: %v", err)
						}
					} else if errorCode(err) != types.E_PERM {
						t.Fatalf("read error = %v, want E_PERM", err)
					}
					err = machine.setWaifProp(instance.waif, "value", types.NewInt(30))
					if tc.write {
						if got, held, ec := tx.WaifProperty(instance.waif, "value"); err != nil || ec != types.E_NONE || !held || !got.Equal(types.NewInt(30)) {
							t.Fatalf("authorized write: value=%v present=%t store=%v err=%v", got, held, ec, err)
						}
					} else if errorCode(err) != types.E_PERM {
						t.Fatalf("write error = %v, want E_PERM", err)
					} else if value, held, ec := tx.WaifProperty(instance.waif, "value"); ec != types.E_NONE || held != (instance.name == "override") || held && !value.Equal(types.NewInt(instance.want)) {
						t.Fatalf("denied write changed instance slot: value=%v present=%t store=%v", value, held, ec)
					}
				})
			}
		})
	}
}

func TestWaifOverrideWriteConflictsWithPermissionChange(t *testing.T) {
	s := dbstore.NewStore()
	if err := s.Add(dbstore.NewObject(0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(dbstore.NewObject(1, 1)); err != nil {
		t.Fatal(err)
	}
	direct := s.DirectTxn()
	if ec := direct.DefineProperty(0, ":value", dbstore.NewProperty(types.NewInt(10), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	waif := types.NewWaif(0, 0)
	if ec := direct.SetWaifProperty(waif, "value", types.NewInt(20)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := s.BeginSnapshot(0)
	t.Cleanup(tx.Release)
	machine := NewVM(s, nil)
	machine.Context = &task.Context{Store: s, StoreTxn: tx, Programmer: 1}
	if err := machine.setWaifProp(waif, "value", types.NewInt(30)); err != nil {
		t.Fatal(err)
	}
	readOnly := dbstore.PropRead
	if ec := direct.SetPropertyInfo(0, ":value", nil, &readOnly); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
		t.Fatalf("commit = %v, validation failed=%t", ec, tx.ValidationFailed())
	}
	if value, held, ec := direct.WaifProperty(waif, "value"); ec != types.E_NONE || !held || !value.Equal(types.NewInt(20)) {
		t.Fatalf("committed value=%v present=%t store=%v, want 20", value, held, ec)
	}
}

func TestWaifPropertyFollowsClassLifecycle(t *testing.T) {
	s := dbstore.NewStore()
	direct := s.DirectTxn()
	parent, ec := direct.CreateObject(nil, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	class, ec := direct.CreateObject([]types.ObjID{parent}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	for id, name := range map[types.ObjID]string{parent: ":inherited", class: ":local"} {
		if ec := direct.DefineProperty(id, name, dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	waif := types.NewWaif(class, 0)
	s.RegisterWaif(class, waif)
	machine := NewVM(s, nil)
	machine.Context = &task.Context{Store: s, StoreTxn: direct}
	for _, name := range []string{"inherited", "local"} {
		if err := machine.setWaifProp(waif, name, types.NewInt(10)); err != nil {
			t.Fatal(err)
		}
	}
	checkUnavailable := func(name string, want types.ErrorCode) {
		t.Helper()
		if err := machine.getWaifProp(waif, name); errorCode(err) != want {
			t.Errorf("read %s: %v, want %v", name, err, want)
		}
		if err := machine.setWaifProp(waif, name, types.NewInt(20)); errorCode(err) != want {
			t.Errorf("write %s: %v, want %v", name, err, want)
		}
	}
	if ec := s.ChangeParents(class, nil); ec != types.E_NONE {
		t.Fatal(ec)
	}
	checkUnavailable("inherited", types.E_PROPNF)
	if err := machine.getWaifProp(waif, "local"); err != nil || !machine.Pop().Equal(types.NewInt(10)) {
		t.Fatalf("retained override after reparent: %v", err)
	}
	if err := s.Recycle(class); err != nil {
		t.Fatal(err)
	}
	checkUnavailable("local", types.E_INVIND)
}

func TestWaifClassReadUsesStagedInheritedValue(t *testing.T) {
	s := dbstore.NewStore()
	direct := s.DirectTxn()
	parent, ec := direct.CreateObject(nil, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	class, ec := direct.CreateObject([]types.ObjID{parent}, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := direct.DefineProperty(parent, ":value", dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	waif := types.NewWaif(class, 0)
	s.RegisterWaif(class, waif)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	machine := NewVM(s, nil)
	machine.Context = &task.Context{Store: s, StoreTxn: tx}
	assertValue := func(want int64) {
		t.Helper()
		if err := machine.getWaifProp(waif, "value"); err != nil {
			t.Fatal(err)
		}
		if got := machine.Pop(); !got.Identical(types.NewInt(want)) {
			t.Fatalf("WAIF value = %v, want %d", got, want)
		}
	}
	assertValue(1)
	if ec := tx.SetPropertyValue(parent, ":value", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	assertValue(2)
	machine.Context.StoreTxn = direct
	assertValue(1)
}

func TestWaifContainmentSeesPrivateWrites(t *testing.T) {
	s := dbstore.NewStore()
	direct := s.DirectTxn()
	if obj, ec := direct.CreateObject(nil, 0); ec != types.E_NONE || obj != 0 {
		t.Fatalf("CreateObject = #%d, %v", obj, ec)
	}
	if ec := direct.DefineProperty(0, ":child", dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	machine := NewVM(s, nil)
	machine.Context = &task.Context{Store: s, StoreTxn: tx}
	a, b := types.NewWaif(0, 0), types.NewWaif(0, 0)
	if err := machine.setWaifProp(a, "child", b); err != nil {
		t.Fatal(err)
	}
	if err := machine.setWaifProp(b, "child", a); err == nil {
		t.Fatal("staged recursive containment was accepted")
	}
	if _, exists := a.GetProperty("child"); exists {
		t.Fatal("private containment write escaped before commit")
	}
}

func waifClassFixture(t *testing.T, names ...string) (*dbstore.Store, types.ObjID) {
	t.Helper()
	s := dbstore.NewStore()
	class, ec := s.DirectTxn().CreateObject(nil, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	for _, name := range names {
		if ec := s.DirectTxn().DefineProperty(class, name, dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	return s, class
}

// Two tasks each store one WAIF in the other. Neither sees the other's write,
// so the second to commit must run again and find the cycle.
func TestConcurrentWaifContainmentCannotFormCycle(t *testing.T) {
	s, class := waifClassFixture(t, ":child")
	a, b := types.NewWaif(class, 0), types.NewWaif(class, 0)
	store := func(target, value types.Value) *dbstore.StoreTxn {
		tx := s.BeginSnapshot(0)
		machine := NewVM(s, nil)
		machine.Context = &task.Context{Store: s, StoreTxn: tx}
		if err := machine.setWaifProp(target, "child", value); err != nil {
			t.Fatal(err)
		}
		return tx
	}
	first, second := store(a, b), store(b, a)
	defer first.Release()
	defer second.Release()
	if ec := first.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := second.Commit(); ec != types.E_INVARG || !second.ValidationFailed() {
		t.Fatalf("the write that closes the cycle committed: %v", ec)
	}
}

// A device's own changing numbers do not matter to a task that only stores the
// device in a list.
func TestStoringWaifIgnoresItsUnrelatedWrites(t *testing.T) {
	s, class := waifClassFixture(t, ":held", ":load")
	holder, device := types.NewWaif(class, 0), types.NewWaif(class, 0)
	if ec := s.DirectTxn().SetWaifProperty(device, "load", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	machine := NewVM(s, nil)
	machine.Context = &task.Context{Store: s, StoreTxn: tx}
	if err := machine.setWaifProp(holder, "held", types.NewList([]types.Value{device})); err != nil {
		t.Fatal(err)
	}
	if ec := s.DirectTxn().SetWaifProperty(device, "load", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("a change to the device's load made the store stale: %v", ec)
	}
}

func TestWaifPropertyWalksUseTheCompleteStagedImage(t *testing.T) {
	for _, mode := range []string{"delete", "rename"} {
		t.Run(mode, func(t *testing.T) {
			s := dbstore.NewStore()
			direct := s.DirectTxn()
			class, ec := direct.CreateObject(nil, 0)
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			for _, name := range []string{":edge", ":keep"} {
				if ec := direct.DefineProperty(class, name, dbstore.NewProperty(types.NewInt(0), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
					t.Fatal(ec)
				}
			}
			container, child := types.NewWaif(class, 0), types.NewWaif(class, 0)
			s.RegisterWaif(class, container)
			s.RegisterWaif(class, child)
			if ec := direct.SetWaifProperty(container, "edge", child); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := direct.SetWaifProperty(container, "keep", types.NewInt(7)); ec != types.E_NONE {
				t.Fatal(ec)
			}
			tx := s.BeginSnapshot(0)
			defer tx.Release()
			if found, ec := containsWaif(tx, container, child); ec != types.E_NONE || !found {
				t.Fatalf("initial containment = %v, %v; want true", found, ec)
			}

			switch mode {
			case "delete":
				ec = tx.DeleteDefinedProperty(class, ":edge")
			case "rename":
				ec = tx.RenameProperty(class, ":edge", ":moved")
			}
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			if _, ec := tx.SyncWaifProperties(container); ec != types.E_NONE {
				t.Fatal(ec)
			}
			wantChild := mode == "rename"
			property := func(name string) (types.Value, bool) {
				v, ok, ec := tx.WaifProperty(container, name)
				if ec != types.E_NONE {
					t.Fatal(ec)
				}
				return v, ok
			}
			if _, exists := property("edge"); exists {
				t.Error("the old key still has a value")
			}
			if moved, exists := property("moved"); exists != wantChild || (wantChild && !moved.Equal(child)) {
				t.Errorf("renamed value = %v, present %v; want child present = %v", moved, exists, wantChild)
			}
			if keep, ok := property("keep"); !ok || !keep.Equal(types.NewInt(7)) {
				t.Errorf("unchanged value = %v, present %v", keep, ok)
			}
			if found, ec := containsWaif(tx, container, child); ec != types.E_NONE || found != wantChild {
				t.Errorf("staged containment = %v, %v; want %v", found, ec, wantChild)
			}
		})
	}
}

func TestWaifRootCaptureIncludesCachedAndStagedImages(t *testing.T) {
	s := dbstore.NewStore()
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	oldChild, newChild := types.NewWaif(0, 0), types.NewWaif(0, 0)
	parent := types.NewWaif(0, 0).SetProperty("child", oldChild)
	if ec := tx.SetWaifProperty(parent, "child", types.NewList([]types.Value{newChild, types.NewAnon(77)})); ec != types.E_NONE {
		t.Fatal(ec)
	}
	machine := NewVM(s, nil)
	machine.Context = &task.Context{Store: s, StoreTxn: tx}
	var roots []types.Value
	CollectWaifsFromVM(machine, &roots)
	seen := types.NewWaifSet(roots)
	for _, value := range []types.Value{parent, oldChild, newChild} {
		if !seen.Has(value) {
			t.Fatalf("missing transaction root %v", value)
		}
	}
	anon := make(map[types.ObjID]struct{})
	CollectAnonymousRefsFromVM(machine, anon)
	if _, found := anon[77]; !found {
		t.Fatal("staged anonymous root missing")
	}
}
