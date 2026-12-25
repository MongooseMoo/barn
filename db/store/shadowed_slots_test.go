package store

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// slotModel is Toast's rule for property slots: an object has one slot for each
// definition of an ancestor, whatever its name (db_properties.cc).
type slotModel struct {
	parents map[types.ObjID][]types.ObjID
	defs    map[types.ObjID]map[int]string // definition number to name
	slots   map[types.ObjID]map[int]types.Value
	next    int
}

func (m *slotModel) order(id types.ObjID) []int {
	var found []int
	seen := make(map[types.ObjID]bool)
	var visit func(types.ObjID)
	visit = func(id types.ObjID) {
		if seen[id] {
			return
		}
		seen[id] = true
		found = append(found, slices.Sorted(maps.Keys(m.defs[id]))...)
		for _, parent := range m.parents[id] {
			visit(parent)
		}
	}
	visit(id)
	return found
}

func (m *slotModel) nameOf(def int) string {
	for _, defs := range m.defs {
		if name, ok := defs[def]; ok {
			return name
		}
	}
	return ""
}

func (m *slotModel) find(id types.ObjID, name string) int {
	for _, def := range m.order(id) {
		if m.nameOf(def) == name {
			return def
		}
	}
	return -1
}

// conflict reports whether two ancestors of id define one name.
func (m *slotModel) conflict(id types.ObjID) bool {
	seen := make(map[string]bool)
	for _, def := range m.order(id) {
		if name := m.nameOf(def); seen[name] {
			return true
		} else {
			seen[name] = true
		}
	}
	return false
}

// sync gives every object the slots of its ancestry, keeping those it has.
func (m *slotModel) sync() {
	for id := range m.parents {
		next := make(map[int]types.Value)
		for _, def := range m.order(id) {
			next[def] = m.slots[id][def]
		}
		m.slots[id] = next
	}
}

func (m *slotModel) read(id types.ObjID, name string) string {
	def := m.find(id, name)
	if def < 0 {
		return "none"
	}
	cleared := ""
	for m.slots[id][def] == (types.Value{}) {
		cleared = "~"
		next := slices.IndexFunc(m.parents[id], func(parent types.ObjID) bool { return slices.Contains(m.order(parent), def) })
		id = m.parents[id][next]
	}
	return m.slots[id][def].String() + cleared
}

func addChild(t *testing.T, s *Store, id types.ObjID, parents []types.ObjID) {
	t.Helper()
	if err := s.Add(NewObject(id, 0)); err != nil {
		t.Fatal(err)
	}
	if ec := s.ChangeParents(id, parents); ec != types.E_NONE {
		t.Fatal(ec)
	}
}

// Random property operations below two parents that define the same names give
// Toast's slots, in the task that runs them, after it commits, and through the
// store's own writer.
func TestSlotsOfOneNameFollowTheirDefinitions(t *testing.T) {
	const p, p2, k, c, g, h = types.ObjID(1), types.ObjID(2), types.ObjID(3), types.ObjID(4), types.ObjID(5), types.ObjID(6)
	names := []string{"q", "z"}
	for seed := range uint64(400) {
		random := rand.New(rand.NewPCG(seed, 1))
		s := NewStore()
		m := &slotModel{
			parents: map[types.ObjID][]types.ObjID{p: nil, p2: nil, k: nil, c: {p, p2, k}, g: {c}, h: {p2, g}},
			defs:    make(map[types.ObjID]map[int]string), slots: make(map[types.ObjID]map[int]types.Value),
		}
		for id := p; id <= h; id++ {
			addChild(t, s, id, m.parents[id])
			m.defs[id] = make(map[int]string)
		}
		m.sync()
		var log []string
		check := func(view *StoreTxn, when string) {
			t.Helper()
			for id := p; id <= h; id++ {
				for _, name := range names {
					got := "none"
					if prop, ec := view.FindProperty(id, name); ec == types.E_NONE {
						got = prop.Value.String()
						if cleared, _ := view.PropertyClearState(id, name); cleared {
							got += "~"
						}
					}
					if want := m.read(id, name); got != want {
						t.Fatalf("seed %d %s: #%d.%s = %s, want %s after\n%s", seed, when, id, name, got, want, strings.Join(log, "\n"))
					}
				}
			}
		}
		direct := seed%3 == 0
		tx := s.BeginSnapshot(0)
		for step := range 24 {
			view := tx
			if direct {
				view = s.DirectTxn()
			}
			id := []types.ObjID{p, p2, k, c, g, h}[random.IntN(6)]
			name := names[random.IntN(2)]
			value := types.NewInt(int64(step + 10))
			var ec types.ErrorCode
			switch random.IntN(7) {
			case 0, 1:
				if id >= c || m.find(id, name) >= 0 {
					continue
				}
				log = append(log, fmt.Sprintf("add #%d.%s = %v", id, name, value))
				ec = view.DefineProperty(id, name, Property{value: value, perms: PropRead})
				m.defs[id][m.next] = name
				m.sync()
				m.slots[id][m.next] = value
				m.next++
			case 2:
				def := m.find(id, name)
				if _, own := m.defs[id][def]; !own {
					continue
				}
				log = append(log, fmt.Sprintf("delete #%d.%s", id, name))
				ec = view.DeleteDefinedProperty(id, name)
				delete(m.defs[id], def)
				m.sync()
			case 3:
				other := names[0]
				if name == other {
					other = names[1]
				}
				def := m.find(id, name)
				if _, own := m.defs[id][def]; !own || m.find(id, other) >= 0 {
					continue
				}
				log = append(log, fmt.Sprintf("rename #%d.%s to %s", id, name, other))
				ec = view.RenameProperty(id, name, other)
				m.defs[id][def] = other
			case 4, 5:
				def := m.find(id, name)
				if def < 0 {
					continue
				}
				log = append(log, fmt.Sprintf("set #%d.%s = %v", id, name, value))
				ec = view.SetPropertyValue(id, name, value)
				m.slots[id][def] = value
			case 6:
				parents := [][]types.ObjID{{p, p2, k}, {p2, p}, {k, p2}, {p}, {k, p, p2}}[random.IntN(5)]
				old := m.parents[c]
				if ec := tx.Commit(); ec != types.E_NONE {
					t.Fatalf("seed %d commit: %v after\n%s", seed, ec, strings.Join(log, "\n"))
				}
				tx = s.BeginSnapshot(0)
				m.parents[c] = parents
				refused := m.conflict(c)
				if got, _ := tx.HasDuplicatePropertyInAncestry(parents); got != refused {
					t.Fatalf("seed %d: parents %v conflict = %v, want %v after\n%s", seed, parents, got, refused, strings.Join(log, "\n"))
				}
				if refused {
					m.parents[c] = old
					continue
				}
				log = append(log, fmt.Sprintf("chparents #4 %v", parents))
				ec = s.ChangeParents(c, parents)
				m.sync()
				tx = s.BeginSnapshot(0)
			}
			if ec != types.E_NONE {
				t.Fatalf("seed %d: %v after\n%s", seed, ec, strings.Join(log, "\n"))
			}
			if direct {
				tx = s.BeginSnapshot(0)
			}
			check(tx, "in the task")
			if random.IntN(3) == 0 {
				if ec := tx.Commit(); ec != types.E_NONE {
					t.Fatalf("seed %d commit: %v after\n%s", seed, ec, strings.Join(log, "\n"))
				}
				log = append(log, "commit")
				tx = s.BeginSnapshot(0)
				check(tx, "after the commit")
			}
		}
	}
}

// Two tasks that change one name on the two parents both change the child's
// slots of it, so the second to commit must run again.
func TestDefinitionsOfOneNameOnTwoParentsConflict(t *testing.T) {
	s := NewStore()
	for id := types.ObjID(1); id <= 3; id++ {
		var parents []types.ObjID
		if id == 3 {
			parents = []types.ObjID{1, 2}
		}
		addChild(t, s, id, parents)
	}
	first, second := s.BeginSnapshot(0), s.BeginSnapshot(0)
	for i, tx := range []*StoreTxn{first, second} {
		if ec := tx.DefineProperty(types.ObjID(i+1), "q", Property{value: types.NewInt(int64(i))}); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	if ec := first.Commit(); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := second.Commit(); ec == types.E_NONE {
		t.Fatal("both tasks committed; one definition's slot in the child is lost")
	}
}

// A child created while a task adds one name to both its parents gets both
// slots in order when the task's writes go live without validation.
func TestLateChildGetsBothSlotsInOrder(t *testing.T) {
	for range 20 {
		s := NewStore()
		addChild(t, s, 1, nil)
		addChild(t, s, 2, nil)
		tx := s.BeginSnapshot(0)
		for id, perms := range map[types.ObjID]PropertyPerms{1: PropRead, 2: PropWrite} {
			if ec := tx.DefineProperty(id, "q", Property{value: types.NewInt(int64(id)), perms: perms}); ec != types.E_NONE {
				t.Fatal(ec)
			}
		}
		addChild(t, s, 3, []types.ObjID{1, 2})
		if ec := tx.FlushStagedToLive(); ec != types.E_NONE {
			t.Fatal(ec)
		}
		slots := s.load(3).properties.named("q")
		if len(slots) != 2 || slots[0].perms != PropRead || slots[1].perms != PropWrite {
			t.Fatalf("slots of q = %+v, want the first parent's, then the second's", slots)
		}
	}
}

// A task that writes a slot, changes the object's parents and then clears the
// slot again can still commit what it read.
func TestClearAfterParentChangeCommits(t *testing.T) {
	s := NewStore()
	addChild(t, s, 1, nil)
	addChild(t, s, 2, nil)
	addChild(t, s, 3, []types.ObjID{1})
	if ec := s.DirectTxn().DefineProperty(1, "q", Property{value: types.NewInt(1)}); ec != types.E_NONE {
		t.Fatal(ec)
	}
	tx := s.BeginSnapshot(0)
	if ec := tx.SetPropertyValue(3, "q", types.NewInt(5)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := s.ChangeParents(3, []types.ObjID{2, 1}); ec != types.E_NONE {
		t.Fatal(ec)
	}
	for _, step := range []func() types.ErrorCode{
		func() types.ErrorCode { return tx.AdoptLiveRelationships(1, 2, 3) },
		func() types.ErrorCode { return tx.AdoptLiveVerbs(3) },
		func() types.ErrorCode { return tx.ReseedInheritedProperties(3, []types.ObjID{1}) },
		func() types.ErrorCode { return tx.ClearPropertyOverride(3, "q") },
	} {
		if ec := step(); ec != types.E_NONE {
			t.Fatal(ec)
		}
	}
	wantValue(t, tx, 3, "q", 1)
	// Only a task that writes something validates its reads.
	if ec := tx.SetPropertyValue(1, "q", types.NewInt(2)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := tx.Commit(); ec != types.E_NONE {
		t.Fatalf("commit = %s", ec)
	}
}
