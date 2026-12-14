package vm

import (
	"errors"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestWaifContainmentWalkPreservesOrderAndIdentity(t *testing.T) {
	store := dbstore.NewStore()
	tx := store.BeginSnapshot(0)
	defer tx.Release()

	target := types.NewWaif(0, 0)
	other := types.NewWaif(0, 0)
	other.SetProperty("self", other)

	foreignStore := dbstore.NewStore()
	foreign := types.NewWaif(0, 0)
	if ec := foreignStore.DirectTxn().SetWaifProperty(foreign, "held", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	list := func(values ...types.Value) types.Value { return types.NewList(values) }
	ordered := func(first, second types.Value) types.Value {
		return types.NewMap([][2]types.Value{
			{types.NewInt(2), second},
			{types.NewInt(1), first},
		})
	}
	for _, tc := range []struct {
		name  string
		value types.Value
		found bool
		code  types.ErrorCode
	}{
		{"nested map key", list(types.NewMap([][2]types.Value{{target, foreign}})), true, types.E_NONE},
		{"nested map value", ordered(list(other), list(target)), true, types.E_NONE},
		{"distinct cyclic WAIF", list(other, other), false, types.E_NONE},
		{"first entry error", ordered(foreign, target), false, types.E_INVARG},
		{"matching entry short circuits", ordered(target, foreign), true, types.E_NONE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if found, ec := containsWaif(tx, tc.value, target); found != tc.found || ec != tc.code {
				t.Errorf("containment = %v, %v; want %v, %v", found, ec, tc.found, tc.code)
			}
		})
	}
}

func TestWaifContainmentSparseMapAllocations(t *testing.T) {
	tx := dbstore.NewStore().BeginSnapshot(0)
	defer tx.Release()
	target := types.NewWaif(0, 0)
	pairs := make([][2]types.Value, 256)
	for i := range pairs {
		pairs[i] = [2]types.Value{types.NewInt(int64(i)), types.NewInt(1)}
	}
	pairs[42][1] = target
	base := types.NewMap(pairs)
	check := func() types.Value { return base.MapSet(types.NewInt(1), types.NewAnon(2)) }
	create := testing.AllocsPerRun(20, func() { _ = check() })
	walk := testing.AllocsPerRun(20, func() {
		if found, ec := containsWaif(tx, check(), target); !found || ec != types.E_NONE {
			t.Fatalf("containsWaif = %v, %v", found, ec)
		}
	})
	if walk > create {
		t.Fatalf("cold containment walk added %.0f allocations", walk-create)
	}
}

func TestWaifClassPropertySpellingStillValidatesEachLookup(t *testing.T) {
	s := dbstore.NewStore()
	direct := s.DirectTxn()
	class, ec := direct.CreateObject(nil, 0)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	for name, value := range map[string]int64{":value": 7, "::value": 9} {
		if ec := direct.DefineProperty(class, name, dbstore.NewProperty(types.NewInt(value), 0, dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	w := types.NewWaif(class, 0)
	vm := NewVM(s, nil)
	vm.Context = &task.Context{Store: s, StoreTxn: direct}
	read := func(name string, want int64) {
		t.Helper()
		if err := vm.getWaifProp(w, name); err != nil {
			t.Fatal(err)
		}
		if got := vm.Pop(); !got.Equal(types.NewInt(want)) {
			t.Errorf("%s = %v; want %d", name, got, want)
		}
	}
	read(":value", 9)
	read("value", 7)

	private := s.BeginSnapshot(0)
	defer private.Release()
	vm.Context.StoreTxn = private
	if ec := private.SetWaifProperty(w, "value", types.NewInt(11)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	read("VaLuE", 11)
	read(":value", 9)
	vm.Context.StoreTxn = direct
	read("value", 7)

	owned := s.BeginSnapshot(0)
	defer owned.Release()
	vm.Context.StoreTxn = owned
	if ec := owned.SetObjectName(class, "owned class"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for range 3 {
		read("value", 7)
	}
	if ec := owned.SetPropertyValue(class, ":value", types.NewInt(13)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for range 3 {
		read("value", 13)
	}
	if ec := owned.RenameProperty(class, ":value", ":local"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	var lookupErr MooError
	if err := vm.getWaifProp(w, "value"); !errors.As(err, &lookupErr) || lookupErr.Code != types.E_PROPNF {
		t.Errorf("read old class property name = %v; want E_PROPNF", err)
	}
	read("local", 13)

	tx := s.BeginSnapshot(0)
	defer tx.Release()
	vm.Context.StoreTxn = tx
	for range 4 {
		read("value", 7)
	}
	for name, want := range map[string]types.ErrorCode{"missing": types.E_PROPNF, "value": types.E_RECMOVE} {
		err := vm.setWaifProp(w, name, w)
		var mooErr MooError
		if !errors.As(err, &mooErr) || mooErr.Code != want {
			t.Errorf("assign %s with recursive value = %v; want %v", name, err, want)
		}
	}
	if ec := direct.RenameProperty(class, ":value", ":renamed"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.SetObjectName(class, "depends on the old property"); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_INVARG || !tx.ValidationFailed() {
		t.Errorf("commit after class rename = %v; want a validation conflict", ec)
	}
}
