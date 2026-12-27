package vm

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// A task running alone never loses: whatever it reads and writes,
// in whatever order, and wherever it publishes part of its work, every commit
// succeeds and leaves what the same statements leave when each takes effect at
// once.
func TestLoneTaskNeverLoses(t *testing.T) {
	statements := []string{
		`#4.o=1;`, `#4.o=7;`, `#4.o={#5};`, `#4.o={};`, `#4.o=[1->2];`, `#4.o=#5.o;`,
		`#0.notmap=#4.o;`, `#0.lst={#4.o,#5.o};`, `#4.o;`, `#5.o=2;`, `#5.o=3;`, `#0.notmap=#5.o;`,
		`typeof(#4.o)==LIST && (#4.o=setadd(#4.o,#6));`, `typeof(#4.o)==LIST && (#4.o=setremove(#4.o,#6));`,
		`typeof(#4.o)==INT && (#4.o=#4.o+1);`, `typeof(#4.o)==INT && (#4.o=#4.o-1);`,
		`typeof(#4.o)==LIST && (#4.o={@#4.o,1});`, `if (typeof(#4.o)==LIST) #4.o=setadd(#4.o,#6); #4.o=setremove(#4.o,#6); endif`,
		`o=create(#4); if (typeof(#4.o)==LIST) #4.o=setadd(#4.o,o); endif`,
		`o=max_object(); if (valid(o)) if (typeof(#4.o)==LIST && !is_clear_property(#4,"o")) #4.o=setremove(#4.o,o); endif recycle(o); endif`,
		`o=create(#4); #4.o={o}; recycle(o); #4.o={};`, `"o" in properties(#5) && property_info(#5,"o");`,
		`o=create(#4); o.o=5; o.o=6;`, `o=max_object(); valid(o) && (o.o=8);`, `o=max_object(); valid(o) && clear_property(o,"o");`,
		`#4.o={create(#-1,1)};`, `#4.o={@typeof(#4.o)==LIST ? #4.o | {},create(#-1,1)};`, `#4.o; x=#4.o; typeof(x)==LIST && (#4.o=setadd(x,#6));`,
		`if (#4.o) #0.notmap=1; endif`, `#4.o || (#4.o=3);`, `#4.o && (#4.o=0);`, `#0.lst={!#4.o,#5.o>2};`, `if (!#5.o) #5.o=4; endif`,
		`clear_property(#5,"o");`, `#0.lst=properties(#4);`, `#0.notmap=object_bytes(#4)>0;`,
		`set_property_info(#4,"o",{#0,"rw"});`, `#0.notmap=is_clear_property(#5,"o");`,
		`#0.m[8]=1;`, `#0.m[9]=#4.o;`, `#0.notmap=#0.m;`, `#0.m=[1->1];`, `#0.notmap=maphaskey(#0.m,8);`,
	}
	const publish = "publish"
	state := func(s *dbstore.Store) string {
		var out []string
		for _, slot := range []struct {
			id   types.ObjID
			name string
		}{{4, "o"}, {5, "o"}, {0, "notmap"}, {0, "lst"}, {0, "m"}} {
			v, ec := s.DirectTxn().PropertyValue(slot.id, slot.name)
			out = append(out, fmt.Sprintf("#%d.%s=%v/%v", slot.id, slot.name, v, ec))
		}
		return strings.Join(out, " ")
	}
	seeds := int64(400)
	if testing.Short() {
		seeds = 50
	}
	for seed := range seeds {
		rng := rand.New(rand.NewSource(seed))
		var program []string
		for range 2 + rng.Intn(9) {
			if rng.Intn(6) == 0 {
				program = append(program, publish)
			} else {
				program = append(program, statements[rng.Intn(len(statements))])
			}
		}
		fail := func(what string, ec types.ErrorCode, tx *dbstore.StoreTxn) {
			t.Helper()
			t.Errorf("seed %d: %s = %v, conflicts %+v\n%s", seed, what, ec, tx.Conflicts(), strings.Join(program, "\n"))
		}
		s, plain := loneTaskStore(t), loneTaskStore(t)
		s.SetConflictCensusTracking(seed%2 == 0)
		tx := s.BeginSnapshot(0)
		lost := false
		for _, code := range program {
			if code != publish {
				runOn(t, s, tx, code)
				runOn(t, plain, plain.DirectTxn(), code)
				continue
			}
			next, _, ec := tx.CommitAndRenewCarryingReads()
			if lost = ec != types.E_NONE; lost {
				fail("publish", ec, tx)
				break
			}
			tx = next
		}
		if !lost {
			if ec := tx.Commit(); ec != types.E_NONE {
				fail("commit", ec, tx)
			} else if got, want := state(s), state(plain); got != want {
				t.Errorf("seed %d: got %s, want %s\n%s", seed, got, want, strings.Join(program, "\n"))
			}
		}
		tx.Release()
	}
}

func loneTaskStore(t *testing.T) *dbstore.Store {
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
