package store

import (
	"fmt"
	"maps"
	"math/rand"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// Toast looks only at the definitions ancestors and descendants have now
// (db_add_propdef, db_rename_propdef, db_properties.cc), so a name one task
// takes from an ancestor is free for a descendant in the same task. Each case
// runs one operation per publication on one store and all of them in a single
// transaction on another, and the two stores must end the same.

type movedStep func(tx *StoreTxn) types.ErrorCode

func movedAdd(id types.ObjID, name string, value int64) movedStep {
	return func(tx *StoreTxn) types.ErrorCode {
		return tx.DefineProperty(id, name, NewProperty(types.NewInt(value), 0, PropRead|PropWrite, false, true))
	}
}

func movedDelete(id types.ObjID, name string) movedStep {
	return func(tx *StoreTxn) types.ErrorCode { return tx.DeleteDefinedProperty(id, name) }
}

// movedRename makes the checks set_property_info makes before it renames.
func movedRename(id types.ObjID, from, to string) movedStep {
	return func(tx *StoreTxn) types.ErrorCode {
		if from != to {
			if _, ec := tx.FindProperty(id, to); ec == types.E_NONE || tx.HasDefinedPropertyInDescendants(id, to) {
				return types.E_INVARG
			}
		}
		return tx.RenameProperty(id, from, to)
	}
}

func movedSet(id types.ObjID, name string, value int64) movedStep {
	return func(tx *StoreTxn) types.ErrorCode { return tx.SetPropertyValue(id, name, types.NewInt(value)) }
}

func movedClear(id types.ObjID, name string) movedStep {
	return func(tx *StoreTxn) types.ErrorCode { return tx.ClearPropertyOverride(id, name) }
}

func movedCreate(parent types.ObjID) movedStep {
	return func(tx *StoreTxn) types.ErrorCode {
		_, ec := tx.CreateObject([]types.ObjID{parent}, 0, false)
		return ec
	}
}

type movedFixture struct {
	s                                 *Store
	root, left, right, child, grandch types.ObjID
	next                              types.ObjID // the id the next create takes
}

// newMovedFixture builds root (a, b) over left, right (z), and child of both
// left and right (x) with an override of a, over grandch.
func newMovedFixture(t *testing.T, withAnon bool) movedFixture {
	t.Helper()
	s := oneBodyStore(t)
	d := s.DirectTxn()
	f := movedFixture{s: s}
	f.root = mustCreate(t, d, 0, false)
	mustDefine(t, d, f.root, "a", 1)
	mustDefine(t, d, f.root, "b", 2)
	f.left = mustCreate(t, d, f.root, false)
	f.right = mustCreate(t, d, 0, false)
	mustDefine(t, d, f.right, "z", 3)
	child, ec := d.CreateObject([]types.ObjID{f.left, f.right}, 0, false)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	f.child = child
	mustDefine(t, d, f.child, "x", 4)
	mustSet(t, d, f.child, "a", 5)
	f.grandch = mustCreate(t, d, f.child, false)
	mustSet(t, d, f.grandch, "z", 6)
	f.next = f.grandch + 1
	if withAnon {
		anon := mustCreate(t, d, f.child, true)
		mustSet(t, d, anon, "x", 7)
	}
	return f
}

func movedState(s *Store) string {
	out := ""
	show := func(obj *Object) {
		names := slices.Sorted(maps.Keys(maps.Collect(obj.properties.all())))
		out += fmt.Sprintf("anon=%v parents=%v order=%q defs=%d:", obj.anonymous, obj.parents, obj.propOrder, obj.propDefsCount)
		for _, name := range names {
			p, _ := obj.properties.lookup(name)
			value := p.value
			if p.clear {
				value = types.None
			}
			out += fmt.Sprintf(" %s=%v owner=%d perms=%v clear=%v defined=%v;", name, value, p.owner, p.perms, p.clear, p.defined)
		}
		out += "\n"
	}
	for id := types.ObjID(0); id <= s.maxObjectID(); id++ {
		obj := s.liveObjectLocked(id)
		if !validLiveObject(obj) {
			continue
		}
		out += fmt.Sprintf("#%d ", id)
		show(obj)
		for _, anonID := range obj.anonymousChildren.ids() {
			show(s.liveObjectLocked(anonID))
		}
	}
	return out
}

func checkMoved(t *testing.T, name string, steps func(f movedFixture) []movedStep) {
	t.Helper()
	for _, withAnon := range []bool{false, true} {
		serial := newMovedFixture(t, withAnon)
		var want []types.ErrorCode
		for _, step := range steps(serial) {
			want = append(want, step(serial.s.DirectTxn()))
		}
		for _, route := range renameRoutes[1:] {
			t.Run(fmt.Sprintf("%s/%s/anonymous=%v", name, route.name, withAnon), func(t *testing.T) {
				f := newMovedFixture(t, withAnon)
				route.run(t, f.s, func(tx *StoreTxn) types.ErrorCode {
					for i, step := range steps(f) {
						if got := step(tx); got != want[i] {
							t.Fatalf("step %d = %s, want %s", i, got, want[i])
						}
					}
					return types.E_NONE
				})
				if got, want := movedState(f.s), movedState(serial.s); got != want {
					t.Errorf("one transaction:\n%sone operation at a time:\n%s", got, want)
				}
			})
		}
	}
}

func TestPropertyDefinitionMovesToDescendant(t *testing.T) {
	for name, steps := range map[string]func(f movedFixture) []movedStep{
		"delete_add": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedAdd(f.child, "A", 9)}
		},
		"delete_add_set": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedAdd(f.left, "a", 9), movedSet(f.left, "a", 10), movedSet(f.grandch, "a", 11)}
		},
		"delete_add_grandchild": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedAdd(f.grandch, "a", 9)}
		},
		"second_parent": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.right, "z"), movedAdd(f.child, "z", 9)}
		},
		"rename_add": func(f movedFixture) []movedStep {
			return []movedStep{movedRename(f.root, "a", "c"), movedAdd(f.child, "a", 9)}
		},
		"delete_rename": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedRename(f.child, "x", "a")}
		},
		"rename_rename_swap": func(f movedFixture) []movedStep {
			return []movedStep{movedRename(f.root, "a", "c"), movedRename(f.child, "x", "a"), movedRename(f.root, "c", "x")}
		},
		"add_then_delete_again": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedAdd(f.child, "a", 9), movedDelete(f.child, "a")}
		},
		"add_then_rename_away": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedAdd(f.child, "a", 9), movedRename(f.child, "a", "d")}
		},
		"down_two_levels": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.root, "a"), movedAdd(f.child, "a", 9), movedDelete(f.child, "a"), movedAdd(f.grandch, "a", 10)}
		},
		"up_and_down": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.child, "x"), movedAdd(f.root, "x", 9), movedDelete(f.root, "x"), movedAdd(f.child, "x", 10)}
		},
		"refused_while_defined_above": func(f movedFixture) []movedStep {
			return []movedStep{movedAdd(f.child, "a", 9), movedRename(f.child, "x", "a"), movedDelete(f.root, "a"), movedAdd(f.child, "a", 9), movedAdd(f.root, "a", 1), movedRename(f.root, "b", "a")}
		},
		"created_child": func(f movedFixture) []movedStep {
			return []movedStep{movedCreate(f.left), movedDelete(f.root, "a"), movedAdd(f.next, "a", 9)}
		},
		"created_child_of_new_definition": func(f movedFixture) []movedStep {
			return []movedStep{movedAdd(f.root, "n", 8), movedCreate(f.left), movedDelete(f.root, "n"), movedAdd(f.next, "n", 9)}
		},
		"created_child_of_renamed_definition": func(f movedFixture) []movedStep {
			return []movedStep{movedDelete(f.right, "z"), movedRename(f.root, "b", "z"), movedCreate(f.child)}
		},
		"created_child_after_name_moved_up": func(f movedFixture) []movedStep {
			return []movedStep{movedRename(f.child, "x", "n"), movedRename(f.root, "a", "x"), movedCreate(f.child)}
		},
		"created_child_of_dropped_definition": func(f movedFixture) []movedStep {
			return []movedStep{movedAdd(f.root, "n", 8), movedCreate(f.left), movedDelete(f.root, "n")}
		},
	} {
		checkMoved(t, name, steps)
	}
}

// onOneBranch skips a step that would give a descendant of id a second
// ancestor defining name: a Barn object has one slot for a name.
func onOneBranch(id types.ObjID, name string, step movedStep) movedStep {
	return func(tx *StoreTxn) types.ErrorCode {
		if _, ec := tx.FindProperty(id, name); ec != types.E_NONE && tx.walkPropertyDescendants(id, false, func(_ types.ObjID, obj *Object) bool {
			prop, held := obj.properties.lookup(name)
			return held && !prop.defined
		}) {
			return types.E_INVARG
		}
		return step(tx)
	}
}

// Random sequences of definition changes, refused ones included, end the same
// in one transaction as one operation at a time.
func TestRandomPropertyDefinitionMoves(t *testing.T) {
	names := []string{"a", "b", "x", "z", "n"}
	for seed := int64(0); seed < 300; seed++ {
		checkMoved(t, fmt.Sprint(seed), func(f movedFixture) []movedStep {
			rng := rand.New(rand.NewSource(seed))
			ids := []types.ObjID{f.root, f.left, f.right, f.child, f.grandch}
			var steps []movedStep
			for range 12 {
				id, name, to := ids[rng.Intn(len(ids))], names[rng.Intn(len(names))], names[rng.Intn(len(names))]
				value := rng.Int63n(100)
				switch rng.Intn(9) {
				case 0, 1, 2:
					steps = append(steps, movedDelete(id, name))
				case 3, 4:
					steps = append(steps, onOneBranch(id, name, movedAdd(id, name, value)))
				case 5:
					steps = append(steps, onOneBranch(id, to, movedRename(id, name, to)))
				case 6:
					steps = append(steps, movedSet(id, name, value))
				case 7:
					steps = append(steps, movedClear(id, name))
				case 8:
					if len(ids) < 7 {
						steps = append(steps, movedCreate(id))
						ids = append(ids, f.next+types.ObjID(len(ids)-5))
					}
				}
			}
			return steps
		})
	}
}

// A definition another task committed on the descendant is never replaced.
func TestMovedPropertyDefinitionKeepsAnotherTasksDefinition(t *testing.T) {
	for _, flush := range []bool{false, true} {
		t.Run(fmt.Sprintf("flush=%v", flush), func(t *testing.T) {
			f := newMovedFixture(t, false)
			tx := f.s.BeginSnapshot(0)
			defer tx.Release()
			for i, step := range []movedStep{movedDelete(f.root, "a"), movedAdd(f.child, "a", 9)} {
				if ec := step(tx); ec != types.E_NONE {
					t.Fatalf("step %d: %s", i, ec)
				}
			}
			d := f.s.DirectTxn()
			for i, step := range []movedStep{movedDelete(f.root, "a"), movedAdd(f.child, "a", 20), movedAdd(f.right, "marker", 1)} {
				if ec := step(d); ec != types.E_NONE {
					t.Fatalf("other task step %d: %s", i, ec)
				}
			}
			var ec types.ErrorCode
			if flush {
				ec = tx.FlushStagedToLive()
			} else {
				ec = tx.Commit()
			}
			if ec == types.E_NONE {
				t.Fatal("replaced a definition another task committed")
			}
			wantValue(t, d, f.child, "a", 20)
		})
	}
}
