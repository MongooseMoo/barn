package vm

import (
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A task depends on what a statement told it, not on everything the server
// looked at to answer. #5 and #6 are children of #4, which defines o, and #5
// holds its own value. The other task also writes #0, which this one writes, so
// this one cannot be ordered before it.
func TestNarrowReadPair(t *testing.T) {
	for _, c := range []struct {
		name, a, b string
		lose       bool
	}{
		{"valid-rename", "#0.notmap=valid(#5);", "#5.name=\"other\";", false},
		{"valid-owner", "#0.notmap=valid(#5);", "#5.owner=#4;", false},
		{"valid-recycled", "#0.notmap=valid(#5);", "recycle(#5);", true},
		{"valid-then-name", "#0.notmap=valid(#5); #0.lst={#5.name};", "#5.name=\"other\";", true},
		{"valid-then-owner", "#0.notmap=valid(#5); #0.lst={#5.owner};", "#5.owner=#4;", true},
		{"valid-then-flag", "#0.notmap=valid(#5); #0.lst={#5.f};", "#5.f=1;", true},
		{"valid-then-player", "#0.notmap=valid(#5); #0.lst={is_player(#5)};", "set_player_flag(#5,1);", true},
		{"value-rename", "#0.notmap=#5.o;", "#5.name=\"other\";", false},
		{"value-changed", "#0.notmap=#5.o;", "#5.o=9;", true},
		{"value-recycled", "#0.notmap=#5.o;", "recycle(#5);", true},
		{"write-rename", "#5.o=7;", "#5.name=\"other\";", false},
		{"write-recycled", "#5.o=7;", "recycle(#5);", true},
		{"respond-rename", "#0.notmap=typeof(respond_to(#5,\"x\"));", "#5.name=\"other\";", false},

		{"properties-value", "#0.lst=properties(#4);", "#4.o=9;", false},
		{"properties-add", "#0.lst=properties(#4);", "add_property(#4,\"p\",1,{#0,\"rw\"});", true},
		{"properties-delete", "#0.lst=properties(#4);", "delete_property(#4,\"o\");", true},
		{"properties-rename", "#0.lst=properties(#4);", "set_property_info(#4,\"o\",{#0,\"rw\",\"q\"});", true},
		{"properties-and-value", "#0.lst={properties(#4),#4.o};", "#4.o=9;", true},

		{"discard-value", "#4.o; #0.notmap=1;", "#4.o=9;", false},
		{"discard-computed", "p=\"o\"; #4.(p); #0.notmap=1;", "#4.o=9;", false},
		{"discard-type", "#4.o; #0.notmap=1;", "#4.o={1};", false},
		{"discard-clear", "#5.o; #0.notmap=1;", "clear_property(#5,\"o\");", true},
		{"discard-deleted", "#4.o; #0.notmap=1;", "delete_property(#4,\"o\");", true},
		{"discard-perms", "#4.o; #0.notmap=1;", "set_property_info(#4,\"o\",{#0,\"\"});", true},
		{"discard-owner", "#4.o; #0.notmap=1;", "set_property_info(#4,\"o\",{#4,\"rw\"});", true},
		{"discard-missing", "try #4.zz; except (E_PROPNF) #0.notmap=1; endtry", "add_property(#4,\"zz\",1,{#0,\"rw\"});", true},
		{"discard-then-value", "#4.o; #0.notmap=#4.o;", "#4.o=9;", true},
		{"value-then-discard", "#0.notmap=#4.o; #4.o;", "#4.o=9;", true},
		{"discard-then-write", "#4.o; #4.o=7;", "#4.o=9;", false},
		{"discard-then-add", "#4.o; #4.o=#4.o+1;", "#4.o=9;", false},
		{"discard-map-then-key", "#0.m; #0.m[8]=1;", "#0.m[9]=1;", false},
		{"discard-inherited", "#6.o; #0.notmap=1;", "#4.o=9;", false},
		{"discard-inherited-own", "#6.o; #0.notmap=1;", "#6.o=9;", true},
		{"discard-name", "#4.name; #0.notmap=1;", "#4.o=9;", false},
		{"discard-inherited-perms", "#6.o; #0.notmap=1;", "set_property_info(#4,\"o\",{#0,\"\"});", true},
		{"discard-inherited-deleted", "#6.o; #0.notmap=1;", "delete_property(#4,\"o\");", true},
		{"discard-reparented", "#6.o; #0.notmap=1;", "chparent(#6,#-1);", true},
		{"missing-slot-value", "try clear_property(#4,\"zz\"); except (ANY) #0.notmap=1; endtry", "#4.o=9;", false},
		{"missing-slot-added", "try clear_property(#4,\"zz\"); except (ANY) #0.notmap=1; endtry", "add_property(#4,\"zz\",1,{#0,\"rw\"});", true},
		{"add-other-value", "add_property(#4,\"p\",1,{#0,\"rw\"});", "#4.o=9;", false},
		{"add-same", "add_property(#4,\"p\",1,{#0,\"rw\"});", "add_property(#4,\"p\",2,{#0,\"rw\"});", true},
		{"add-same-below", "add_property(#4,\"p\",1,{#0,\"rw\"});", "add_property(#5,\"p\",2,{#0,\"rw\"});", true},
		{"assigned", "x=#4.o; #0.notmap=1;", "#4.o=9;", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := narrowReadStore(t)
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			runOn(t, s, a, c.a)
			runOn(t, s, b, c.b+" #0.bools=1;")
			if ec := b.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			if ec := a.Commit(); c.lose {
				if ec == types.E_NONE || !a.ValidationFailed() {
					t.Fatalf("wanted validation failure, got %v", ec)
				}
			} else if ec != types.E_NONE {
				t.Fatal(ec, a.Conflicts())
			}
		})
	}
}

func narrowReadStore(t *testing.T) *dbstore.Store {
	t.Helper()
	s := maphaskeyEquivalenceStore(t)
	for id := types.ObjID(4); id <= 6; id++ {
		b := dbstore.NewObjectBuilder(id)
		b.SetFlags(dbstore.FlagRead | dbstore.FlagWrite)
		if err := s.Add(b.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if ec := s.DirectTxn().SetObjectFlag(0, dbstore.FlagWizard, true); ec != types.E_NONE {
		t.Fatal(ec)
	}
	runOn(t, s, s.DirectTxn(), "chparent(#5,#4); chparent(#6,#4); add_property(#4,\"o\",1,{#0,\"rw\"}); #5.o=2;")
	return s
}

// An assignment does not read the value it replaces, so two tasks that only set
// one slot both commit and the later commit's value stays. want is #4.o after
// both; an empty want means the first task loses. A second task that also writes
// #0 cannot be ordered after one that ends up leaving #4.o alone.
func TestOverwritePair(t *testing.T) {
	for _, c := range []struct{ name, a, b, want string }{
		{"both-set", "#4.o=7;", "#4.o=9;", "7"},
		{"computed-name", "p=\"o\"; #4.(p)=7;", "#4.o=9;", "7"},
		{"other-types", "#4.o={7};", "#4.o=\"x\";", "{7}"},
		{"set-twice", "#4.o=7; #4.o=8;", "#4.o=9;", "8"},
		{"same-new-value", "#4.o=9;", "#4.o=9;", "9"},
		{"read-own", "#4.o=7; #0.notmap=#4.o;", "#4.o=9;", "7"},
		{"add-to-own", "#4.o=7; #4.o=#4.o+1;", "#4.o=9;", "8"},
		{"read-first", "x=#4.o; #4.o=7;", "#4.o=9;", ""},
		{"computed-from-old", "#4.o=#4.o*2;", "#4.o=9;", ""},
		{"unchanged-value", "#4.o=1; #0.notmap=1;", "#4.o=9; #0.bools=1;", ""},
		{"put-back", "#4.o=7; #4.o=1; #0.notmap=1;", "#4.o=9; #0.bools=1;", ""},
		{"put-back-later", "#4.o=7; #5.o=7; #0.notmap=1; #6.o=7; #4.o=1;", "#4.o=9; #0.bools=1;", ""},
		{"put-back-then-set", "#4.o=7; #4.o=1; #4.o=8;", "#4.o=9; #0.bools=1;", ""},
		{"permissions", "#4.o=7;", "set_property_info(#4,\"o\",{#0,\"r\"});", ""},
		{"owner", "#4.o=7;", "set_property_info(#4,\"o\",{#4,\"rw\"});", ""},
		{"deleted", "#4.o=7;", "delete_property(#4,\"o\");", ""},
		{"recycled", "#4.o=7;", "recycle(#4);", ""},
		{"inherited-slot", "#6.o=7;", "#6.o=9;", ""},
		{"cleared", "#5.o=7;", "clear_property(#5,\"o\");", ""},
		{"replaces-anonymous", "#4.o=7;", "#4.o=create(#-1,1);", ""},
		{"size-read", "x=object_bytes(#4); #4.o=7;", "#4.o={1,2,3};", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := narrowReadStore(t)
			a, b := s.BeginSnapshot(0), s.BeginSnapshot(0)
			defer a.Release()
			defer b.Release()
			runOn(t, s, a, c.a)
			runOn(t, s, b, c.b)
			if ec := b.Commit(); ec != types.E_NONE {
				t.Fatal(ec)
			}
			ec := a.Commit()
			if c.want == "" {
				if ec == types.E_NONE || !a.ValidationFailed() {
					t.Fatalf("wanted validation failure, got %v", ec)
				}
				return
			}
			if ec != types.E_NONE {
				t.Fatal(ec, a.Conflicts())
			}
			if got, _ := s.DirectTxn().PropertyValue(4, "o"); got.String() != c.want {
				t.Fatalf("#4.o = %v, want %s", got, c.want)
			}
		})
	}
}

// A slot set to another value and back holds what the task read, so the task
// keeps its work.
func TestReadHoldsWhenValueIsPutBack(t *testing.T) {
	for _, c := range []struct {
		name, setup, a string
		between        []string
		lose           bool
	}{
		{"int", "", "#0.notmap=#4.o;", []string{"#4.o=9;", "#4.o=1;"}, false},
		{"float", "#4.o=1.5;", "#0.notmap=#4.o;", []string{"#4.o=9;", "#4.o=1.5;"}, false},
		{"object", "#4.o=#5;", "#0.notmap=#4.o;", []string{"#4.o=9;", "#4.o=#5;"}, false},
		{"read-and-set", "", "#4.o=#4.o*2;", []string{"#4.o=9;", "#4.o=1;"}, false},
		{"unchanged-set", "", "#4.o=1; #0.notmap=1;", []string{"#4.o=9;", "#4.o=1;"}, false},
		{"other-type", "", "#0.notmap=#4.o;", []string{"#4.o=9;", "#4.o=1.0;"}, true},
		{"permissions", "", "#0.notmap=#4.o;", []string{"#4.o=9;", "#4.o=1; set_property_info(#4,\"o\",{#0,\"r\"});"}, true},
		{"inherited-value", "", "#0.notmap=#6.o;", []string{"#4.o=9;", "#4.o=1;"}, false},
		{"inherited-reparented", "", "#0.notmap=#6.o;", []string{"chparent(#6,#-1);", "chparent(#6,#5);"}, true},
		{"replaced-object", "", "#0.notmap=#6.o;", []string{"recycle(#6);", "recreate(#6,#4);"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := narrowReadStore(t)
			if c.setup != "" {
				runOn(t, s, s.DirectTxn(), c.setup)
			}
			a := s.BeginSnapshot(0)
			defer a.Release()
			runOn(t, s, a, c.a)
			for _, code := range c.between {
				b := s.BeginSnapshot(0)
				runOn(t, s, b, code+" #0.bools=max_object();")
				if ec := b.Commit(); ec != types.E_NONE {
					t.Fatal(ec)
				}
				b.Release()
			}
			if ec := a.Commit(); c.lose != (ec != types.E_NONE) {
				t.Fatal(ec, a.Conflicts())
			}
		})
	}
}

// A slot accepted at a mid-task publication because it was put back stays
// accepted when the task ends.
func TestPutBackValueHoldsAcrossPublication(t *testing.T) {
	s := narrowReadStore(t)
	tx := s.BeginSnapshot(0)
	runOn(t, s, tx, "#0.notmap=#4.o;")
	for _, code := range []string{"#4.o=9;", "#4.o=1;"} {
		other := s.BeginSnapshot(0)
		runOn(t, s, other, code)
		if ec := other.Commit(); ec != types.E_NONE {
			t.Fatal(ec)
		}
		other.Release()
	}
	next, _, ec := tx.CommitAndRenewCarryingReads()
	if ec != types.E_NONE {
		t.Fatal(ec, tx.Conflicts())
	}
	defer next.Release()
	runOn(t, s, next, "#0.lst={2};")
	if ec := next.Commit(); ec != types.E_NONE {
		t.Fatal(ec, next.Conflicts())
	}
}
