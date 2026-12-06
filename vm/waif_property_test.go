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
			props, ec := tx.WaifProperties(container)
			if ec != types.E_NONE {
				t.Fatal(ec)
			}
			if _, exists := props["edge"]; exists {
				t.Error("enumerated map resurrected the old key")
			}
			if moved, exists := props["moved"]; exists != wantChild || (wantChild && !moved.Equal(child)) {
				t.Errorf("renamed value = %v, present %v; want child present = %v", moved, exists, wantChild)
			}
			if keep, ok := props["keep"]; !ok || !keep.Equal(types.NewInt(7)) {
				t.Errorf("unchanged value = %v, present %v", keep, ok)
			}

			props["edge"] = child
			delete(props, "moved")
			delete(props, "keep")
			if found, ec := containsWaif(tx, container, child); ec != types.E_NONE || found != wantChild {
				t.Errorf("staged containment = %v, %v; want %v", found, ec, wantChild)
			}
			if image, ec := tx.WaifProperties(container); ec != types.E_NONE || !image["keep"].Equal(types.NewInt(7)) {
				t.Errorf("mutating returned map changed the transaction image: %v, %v", image, ec)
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
