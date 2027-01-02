package store

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func scanTestStore(t *testing.T, objects int) *Store {
	t.Helper()
	s := NewStore()
	for i := range objects {
		obj := NewObject(types.ObjID(i), types.ObjID(i%3))
		obj.setName(fmt.Sprintf("Thing %d", i%4))
		if err := s.Add(obj); err != nil {
			t.Fatal(err)
		}
	}
	if code := s.DirectTxn().DefineProperty(0, "p", NewProperty(types.NewInt(0), 0, PropRead|PropWrite, false, true)); code != types.E_NONE {
		t.Fatal(code)
	}
	return s
}

// A scan answers as looking at each object in the same transaction does,
// whatever the transaction has staged and others have published since.
func TestDirectoryScansMatchTheTransactionsObjects(t *testing.T) {
	for seed := range uint64(60) {
		rng := rand.New(rand.NewPCG(seed, 9))
		s := scanTestStore(t, 24)
		if seed%2 == 0 {
			s.AddRecycledSlot(30)
		}
		edit := func(tx *StoreTxn) {
			id := types.ObjID(1 + rng.IntN(int(tx.MaxObject())))
			switch rng.IntN(5) {
			case 0:
				tx.SetObjectName(id, fmt.Sprintf("THING %d", rng.IntN(4)))
			case 1:
				tx.SetObjectOwner(id, types.ObjID(rng.IntN(3)))
			case 2:
				tx.RecycleObject(id, nil)
			case 3:
				if _, code := tx.CreateObject(nil, types.ObjID(rng.IntN(3))); code != types.E_NONE {
					t.Fatal(code)
				}
			case 4:
				if free, code := tx.NextRecycledID(0, false); code == types.E_NONE && free > 0 {
					tx.RecreateNumberedObject(free, types.ObjNothing, 1, false)
				}
			}
		}
		check := func(step int, tx *StoreTxn) {
			var owned, named, free []types.ObjID
			for id := types.ObjID(0); id <= tx.MaxObject(); id++ {
				obj := tx.object(id)
				if !validLiveObject(obj) {
					free = append(free, id)
					continue
				}
				if obj.owner == 1 {
					owned = append(owned, id)
				}
				if strings.Contains(strings.ToLower(obj.name), "thing 2") {
					named = append(named, id)
				}
			}
			for _, c := range []struct {
				name      string
				got, want []types.ObjID
			}{
				{"owned", tx.ObjectsOwnedBy(1, nil), owned},
				{"named", tx.ObjectIDsByNameSubstring("thing 2", false, nil), named},
				{"recycled", tx.RecycledObjects(nil), free},
			} {
				if !slices.Equal(c.got, c.want) {
					t.Fatalf("seed %d step %d: %s = %v, want %v", seed, step, c.name, c.got, c.want)
				}
			}
		}
		tx := s.BeginSnapshot(0)
		for step := range 12 {
			if rng.IntN(2) == 0 {
				edit(tx)
			} else {
				other := s.BeginSnapshot(0)
				edit(other)
				if code := other.Commit(); code != types.E_NONE {
					t.Fatal(code)
				}
				other.Release()
			}
			check(step, tx)
		}
		tx.Release()
		check(-1, s.DirectTxn())
	}
}

// A commit fails when another task's commit changed a scan's answer, and
// only then.
func TestDirectoryScanConflicts(t *testing.T) {
	scans := map[string]func(*StoreTxn){
		"owned":    func(tx *StoreTxn) { tx.ObjectsOwnedBy(1, nil) },
		"named":    func(tx *StoreTxn) { tx.ObjectIDsByNameSubstring("thing 1", false, nil) },
		"recycled": func(tx *StoreTxn) { tx.RecycledObjects(nil) },
	}
	create := func(owner types.ObjID, name string) func(*StoreTxn) types.ErrorCode {
		return func(tx *StoreTxn) types.ErrorCode {
			id, code := tx.CreateObject(nil, owner)
			if code != types.E_NONE {
				return code
			}
			return tx.SetObjectName(id, name)
		}
	}
	for _, change := range []struct {
		name  string
		apply func(*StoreTxn) types.ErrorCode
		stale string
	}{
		{"create match", create(1, "thing 1"), "owned named"},
		{"create other", create(2, "elsewhere"), ""},
		// #1 is owned by #1 and named Thing 1.
		{"recycle match", func(tx *StoreTxn) types.ErrorCode { code := tx.RecycleObject(1, nil); return code }, "owned named recycled"},
		{"recycle other", func(tx *StoreTxn) types.ErrorCode { code := tx.RecycleObject(2, nil); return code }, "recycled"},
		{"rename away", func(tx *StoreTxn) types.ErrorCode { return tx.SetObjectName(1, "gone") }, "named"},
		{"rename to match", func(tx *StoreTxn) types.ErrorCode { return tx.SetObjectName(2, "THING 1") }, "named"},
		{"rename within match", func(tx *StoreTxn) types.ErrorCode { return tx.SetObjectName(1, "another thing 1") }, ""},
		{"give away", func(tx *StoreTxn) types.ErrorCode { return tx.SetObjectOwner(1, 2) }, "owned"},
		{"give to owner", func(tx *StoreTxn) types.ErrorCode { return tx.SetObjectOwner(2, 1) }, "owned"},
		{"property", func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(0, "p", types.NewInt(3)) }, ""},
	} {
		for name, scan := range scans {
			t.Run(change.name+"/"+name, func(t *testing.T) {
				s := scanTestStore(t, 8)
				tx := s.BeginSnapshot(0)
				defer tx.Release()
				// The scan must not count the transaction's own objects as changes.
				if code := create(1, "thing 1")(tx); code != types.E_NONE {
					t.Fatal(code)
				}
				if code := tx.SetObjectName(4, "thing 1"); code != types.E_NONE {
					t.Fatal(code)
				}
				scan(tx)
				other := s.BeginSnapshot(0)
				defer other.Release()
				if code := change.apply(other); code != types.E_NONE {
					t.Fatal(code)
				}
				if code := other.Commit(); code != types.E_NONE {
					t.Fatal(code)
				}
				scan(tx)
				code := tx.Commit()
				if lost, want := code != types.E_NONE, strings.Contains(change.stale, name); lost != want || tx.ValidationFailed() != want {
					t.Fatalf("commit = %v, validation failed = %v, want a conflict: %v", code, tx.ValidationFailed(), want)
				}
			})
		}
	}
}
