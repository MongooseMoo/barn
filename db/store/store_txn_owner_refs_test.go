package store

import (
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

func ownerRefsStore(t *testing.T) *Store {
	t.Helper()
	s := NewStore()
	b := NewObjectBuilder(1)
	b.SetOwner(1)
	mustOK(t, addErr(s.Add(b.Build())))
	return s
}

func addErr(err error) types.ErrorCode {
	if err != nil {
		return types.E_INVARG
	}
	return types.E_NONE
}

// Issue #2455: a recycled object that never owned anything must not cost a
// search of every object. Anonymous objects die in large batches, and a task
// can create and recycle many numbered ones.
func TestRecyclingObjectsThatOwnNothingSearchesNothing(t *testing.T) {
	s := ownerRefsStore(t)
	const n = 200
	anons := make([]types.ObjID, n)
	for i := range anons {
		id, ec := s.createAnonymous([]types.ObjID{1}, 1)
		mustOK(t, ec)
		anons[i] = id
	}
	for _, id := range anons {
		if err := s.Recycle(id); err != nil {
			t.Fatal(err)
		}
		if o, v, p := s.DirectTxn().OwnerReferences(id); len(o)+len(v)+len(p) != 0 {
			t.Fatalf("#%d owns %v %v %v", id, o, v, p)
		}
	}
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	for range n {
		id, ec := tx.CreateNumberedObject([]types.ObjID{1}, 1, false)
		mustOK(t, ec)
		if ec := tx.RecycleObject(id, nil); ec != types.E_NONE {
			t.Fatal(ec)
		}
		tx.OwnerReferences(id)
	}
	if got := s.owners.searches.Load(); got != 0 {
		t.Fatalf("%d recycles made %d full searches, want 0", 2*n, got)
	}
}

// Every way to give something an owner must be found when that owner dies,
// both by the transaction that did it and by a later one.
func TestOwnerReferencesFindsEveryAssignment(t *testing.T) {
	const x, owner = types.ObjID(2), types.ObjID(3)
	add := func(t *testing.T, s *Store, id types.ObjID, with func(*ObjectBuilder)) {
		t.Helper()
		b := NewObjectBuilder(id)
		b.SetOwner(1)
		if with != nil {
			with(b)
		}
		if err := s.Add(b.Build()); err != nil {
			t.Fatal(err)
		}
	}
	prop := func(owner types.ObjID, perms PropertyPerms) Property {
		return NewProperty(types.NewInt(1), owner, perms, false, true)
	}
	for _, tc := range []struct {
		name                 string
		load                 func(*ObjectBuilder)
		write                func(*testing.T, *StoreTxn)
		live                 func(*testing.T, *Store)
		objects, verbs, prop int
	}{
		{name: "loaded object owner", load: func(b *ObjectBuilder) { b.SetOwner(owner) }, objects: 1},
		{name: "loaded verb owner", load: func(b *ObjectBuilder) {
			b.AppendVerb(NewVerb([]string{"v"}, owner, VerbRead, VerbArgs{}, nil))
		}, verbs: 1},
		{name: "loaded property owner", load: func(b *ObjectBuilder) { b.SetProperty("p", prop(owner, PropRead)) }, prop: 1},
		{name: "loaded anonymous object", live: func(t *testing.T, s *Store) {
			b := NewObjectBuilder(LoadedAnonymousIdentity(7))
			b.SetOwner(owner)
			if err := s.AddAnonymous(b.Build()); err != nil {
				t.Fatal(err)
			}
		}, objects: 1},
		{name: "created object", write: func(t *testing.T, tx *StoreTxn) {
			_, ec := tx.CreateNumberedObject([]types.ObjID{1}, owner, false)
			mustOK(t, ec)
		}, objects: 1},
		{name: "created anonymous object", live: func(t *testing.T, s *Store) {
			_, ec := s.createAnonymous([]types.ObjID{1}, owner)
			mustOK(t, ec)
		}, objects: 1},
		{name: "recreated object", live: func(t *testing.T, s *Store) {
			if err := s.Recycle(x); err != nil {
				t.Fatal(err)
			}
			if err := s.Recreate(x, 1, owner); err != nil {
				t.Fatal(err)
			}
		}, objects: 1},
		{name: "object owner write", write: func(t *testing.T, tx *StoreTxn) { mustOK(t, tx.SetObjectOwner(x, owner)) }, objects: 1},
		{name: "defined property", write: func(t *testing.T, tx *StoreTxn) {
			mustOK(t, tx.DefineProperty(x, "p", prop(owner, PropRead)))
		}, prop: 1},
		{name: "property info write", write: func(t *testing.T, tx *StoreTxn) {
			mustOK(t, tx.DefineProperty(x, "p", prop(1, PropRead)))
			id := owner
			mustOK(t, tx.SetPropertyInfo(x, "p", &id, nil))
		}, prop: 1},
		{name: "chowned property of a child", write: func(t *testing.T, tx *StoreTxn) {
			mustOK(t, tx.DefineProperty(1, "c", prop(1, PropRead|PropChown)))
			_, ec := tx.CreateNumberedObject([]types.ObjID{1}, owner, false)
			mustOK(t, ec)
		}, objects: 1, prop: 1},
		{name: "added verb", live: func(t *testing.T, s *Store) {
			_, ec := s.AddVerb(x, NewVerb([]string{"v"}, owner, VerbRead, VerbArgs{}, nil))
			mustOK(t, ec)
		}, verbs: 1},
		{name: "verb info write", live: func(t *testing.T, s *Store) {
			_, ec := s.AddVerb(x, NewVerb([]string{"v"}, 1, VerbRead, VerbArgs{}, nil))
			mustOK(t, ec)
			mustOK(t, s.SetVerbInfo(x, "v", owner, VerbRead, []string{"v"}))
		}, verbs: 1},
		{name: "renumbered owner", live: func(t *testing.T, s *Store) {
			add(t, s, 9, nil)
			mustOK(t, s.DirectTxn().SetObjectOwner(x, 9))
			if err := s.Recycle(owner); err != nil {
				t.Fatal(err)
			}
			if err := s.Renumber(9, owner); err != nil {
				t.Fatal(err)
			}
		}, objects: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := ownerRefsStore(t)
			add(t, s, x, tc.load)
			add(t, s, owner, nil)
			check := func(when string, tx *StoreTxn) {
				t.Helper()
				o, v, p := tx.OwnerReferences(owner)
				if len(o) != tc.objects || len(v) != tc.verbs || len(p) != tc.prop || slices.Contains(o, owner) {
					t.Fatalf("%s: objects %v, verbs %v, properties %v", when, o, v, p)
				}
			}
			if tc.live != nil {
				tc.live(t, s)
			}
			if tc.write != nil {
				tx := s.BeginSnapshot(0)
				tc.write(t, tx)
				check("in the writing transaction", tx)
				mustOK(t, tx.Commit())
				tx.Release()
			}
			check("direct", s.DirectTxn())
			later := s.BeginSnapshot(0)
			defer later.Release()
			check("in a later snapshot", later)
		})
	}
}
