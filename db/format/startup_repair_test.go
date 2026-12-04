package format

import (
	"fmt"
	"slices"
	"testing"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

func repairTestDatabase(ids ...types.ObjID) *Database {
	database := &Database{Objects: make(map[types.ObjID]*store.ObjectBuilder, len(ids))}
	for _, id := range ids {
		obj := store.NewObjectBuilder(id)
		obj.SetLocation(types.ObjNothing)
		database.Objects[id] = obj
	}
	return database
}

func assertRepairLogs(t *testing.T, database *Database, want []string) {
	t.Helper()
	if !slices.Equal(database.startupRepairLogs, want) {
		t.Fatalf("repair logs:\n got %q\nwant %q", database.startupRepairLogs, want)
	}
}

func TestStartupRepairKeepsReciprocalContainment(t *testing.T) {
	database := repairTestDatabase(0, 1, 2, 3, 4, 5)
	objects := database.Objects
	objects[0].SetContents([]types.ObjID{2, types.ObjNothing, 3, 5})
	objects[1].SetContents([]types.ObjID{2, 4, 5})
	objects[2].SetLocation(0)
	objects[3].SetLocation(0)
	objects[4].SetParents([]types.ObjID{1, types.ObjNothing, 0})
	objects[1].SetChildren([]types.ObjID{4, types.ObjNothing})
	objects[0].SetChildren([]types.ObjID{4})

	database.repairStartupIssues()

	if got := objects[0].Contents(); !slices.Equal(got, []types.ObjID{2, 3, 5}) {
		t.Errorf("#0 contents = %v, want [2 3 5]", got)
	}
	if got := objects[1].Contents(); !slices.Equal(got, []types.ObjID{4}) {
		t.Errorf("#1 contents = %v, want [4]", got)
	}
	if objects[2].Location() != 0 || objects[4].Location() != 1 || objects[0].Location() != types.ObjNothing {
		t.Errorf("locations #2=%d #4=%d #0=%d, want 0 1 -1", objects[2].Location(), objects[4].Location(), objects[0].Location())
	}
	if loc := objects[5].Location(); loc != 0 {
		t.Errorf("first container claim for #5 lost to #%d", loc)
	}
	if got := objects[4].Parents(); !slices.Equal(got, []types.ObjID{1, 0}) {
		t.Errorf("#4 parents = %v, want [1 0]", got)
	}
	if got := objects[1].Children(); !slices.Equal(got, []types.ObjID{4}) {
		t.Errorf("#1 children = %v, want [4]", got)
	}
}

func TestStartupRepairLeavesHierarchyAcyclic(t *testing.T) {
	for _, reverseOnly := range []bool{false, true} {
		t.Run(fmt.Sprintf("reverse-only=%v", reverseOnly), func(t *testing.T) {
			database := repairTestDatabase(0, 1, 2)
			objects := database.Objects
			objects[0].SetChildren([]types.ObjID{1, 2})
			objects[1].SetChildren([]types.ObjID{0})
			objects[0].SetContents([]types.ObjID{1, 2})
			objects[1].SetContents([]types.ObjID{0})
			objects[2].SetLocation(0)
			if !reverseOnly {
				objects[0].SetParents([]types.ObjID{1})
				objects[1].SetParents([]types.ObjID{0})
				objects[0].SetLocation(1)
				objects[1].SetLocation(0)
			}

			database.repairStartupIssues()

			for _, id := range []types.ObjID{0, 1} {
				obj := objects[id]
				if len(obj.Parents()) != 0 || obj.Location() != types.ObjNothing {
					t.Errorf("#%d kept a cycle link: parents=%v location=%d", id, obj.Parents(), obj.Location())
				}
			}
			if !slices.Equal(objects[0].Contents(), []types.ObjID{2}) || len(objects[1].Contents()) != 0 || objects[2].Location() != 0 {
				t.Errorf("contents #0=%v #1=%v, #2 location=%d, want [2] [] 0", objects[0].Contents(), objects[1].Contents(), objects[2].Location())
			}
			if !slices.Equal(objects[0].Children(), []types.ObjID{2}) || len(objects[1].Children()) != 0 || !slices.Equal(objects[2].Parents(), []types.ObjID{0}) {
				t.Errorf("children #0=%v #1=%v, #2 parents=%v, want [2] [] [0]", objects[0].Children(), objects[1].Children(), objects[2].Parents())
			}
			database.startupRepairLogs = nil
			database.repairStartupIssues()
			assertRepairLogs(t, database, nil)
		})
	}
}

func TestStartupRepairKeepsAcyclicParentLinks(t *testing.T) {
	database := repairTestDatabase(0, 1, 2, 3, 4)
	objects := database.Objects
	objects[0].SetParents([]types.ObjID{3, 1, 4})
	objects[1].SetParents([]types.ObjID{0})
	objects[2].SetParents([]types.ObjID{4, 0, 3})
	objects[0].SetChildren([]types.ObjID{1, 2})
	objects[1].SetChildren([]types.ObjID{0})
	objects[3].SetChildren([]types.ObjID{0, 2})
	objects[4].SetChildren([]types.ObjID{2, 0})

	database.repairStartupIssues()

	if got := objects[0].Parents(); !slices.Equal(got, []types.ObjID{3, 4}) {
		t.Errorf("cycle member #0 parents = %v, want [3 4]", got)
	}
	if got := objects[2].Parents(); !slices.Equal(got, []types.ObjID{4, 0, 3}) {
		t.Errorf("cycle feeder #2 parents = %v, want [4 0 3]", got)
	}
	if got := objects[0].Children(); !slices.Equal(got, []types.ObjID{2}) {
		t.Errorf("#0 children = %v, want [2]", got)
	}
	if got := objects[4].Children(); !slices.Equal(got, []types.ObjID{2, 0}) {
		t.Errorf("acyclic parent #4 children = %v, want [2 0]", got)
	}
	assertRepairLogs(t, database, []string{"Cycle in parent chain of #0", "Cycle in parent chain of #1"})
}

// An object that inherits from or is located in a cycle without being on it
// differs between the two checks: the parent check flags only cycle members,
// the location check flags every object whose chain reaches the cycle.
func TestRepairCyclesFlagsParentMembersAndLocationReachers(t *testing.T) {
	database := repairTestDatabase(0, 1, 2, 3, 4, 5)
	objects := database.Objects
	// Parents: #0 -> #1 -> #2 -> #1 and #3 -> #0; #4 is its own parent.
	objects[0].SetParents([]types.ObjID{1})
	objects[1].SetParents([]types.ObjID{2})
	objects[2].SetParents([]types.ObjID{1})
	objects[3].SetParents([]types.ObjID{0})
	objects[4].SetParents([]types.ObjID{4})
	// Locations: #0 in #1, #1 in #2, #2 in #1; #3 in #0; #4 in itself;
	// #5 in #0 is reached later, after #0's chain is settled.
	objects[0].SetLocation(1)
	objects[1].SetLocation(2)
	objects[2].SetLocation(1)
	objects[3].SetLocation(0)
	objects[4].SetLocation(4)
	objects[5].SetLocation(0)

	positions := database.buildObjectPositions()
	database.repairCycles(&positions)

	assertRepairLogs(t, database, []string{
		"Cycle in location chain of #0",
		"Cycle in parent chain of #1",
		"Cycle in location chain of #1",
		"Cycle in parent chain of #2",
		"Cycle in location chain of #2",
		"Cycle in location chain of #3",
		"Cycle in parent chain of #4",
		"Cycle in location chain of #4",
		"Cycle in location chain of #5",
	})
	if got := objects[0].Parents(); !slices.Equal(got, []types.ObjID{1}) {
		t.Fatalf("#0 parents = %v, want [#1] kept", got)
	}
	if got := objects[3].Parents(); !slices.Equal(got, []types.ObjID{0}) {
		t.Fatalf("#3 parents = %v, want [#0] kept", got)
	}
	for _, id := range []types.ObjID{1, 2, 4} {
		if got := objects[id].Parents(); got != nil {
			t.Fatalf("#%d parents = %v, want cleared", id, got)
		}
	}
	for id, obj := range objects {
		if obj.Location() != types.ObjNothing {
			t.Fatalf("#%d location = %d, want cleared", id, obj.Location())
		}
	}
}

// Acyclic diamonds and chains ending at #-1 or a missing object are not
// cycles, and the shared ancestors are visited once per pass.
func TestRepairCyclesLeavesAcyclicGraphs(t *testing.T) {
	database := repairTestDatabase(0, 1, 2, 3, 4)
	objects := database.Objects
	objects[3].SetParents([]types.ObjID{1, 2, 99})
	objects[1].SetParents([]types.ObjID{0})
	objects[2].SetParents([]types.ObjID{0, 0})
	objects[4].SetParents([]types.ObjID{3, 1})
	objects[4].SetLocation(3)
	objects[3].SetLocation(1)
	objects[2].SetLocation(1)
	objects[1].SetLocation(99)

	positions := database.buildObjectPositions()
	database.repairCycles(&positions)

	assertRepairLogs(t, database, nil)
	if objects[4].Location() != 3 || objects[1].Location() != 99 {
		t.Fatalf("locations changed: #4=%d #1=%d", objects[4].Location(), objects[1].Location())
	}
}

// A hub holding more members than smallRelationScan answers membership from
// its set, and repairs appended during the pass stay visible to it: a member
// listing the hub twice is repaired once.
func TestRepairTopDownHubMembership(t *testing.T) {
	const hub = types.ObjID(0)
	members := smallRelationScan * 3
	ids := []types.ObjID{hub}
	for id := types.ObjID(1); id <= types.ObjID(members); id++ {
		ids = append(ids, id)
	}
	database := repairTestDatabase(ids...)
	objects := database.Objects
	var want []string
	for _, id := range ids[1:] {
		objects[id].SetParents([]types.ObjID{hub, hub})
		objects[id].SetLocation(hub)
		if id%3 == 0 {
			want = append(want,
				fmt.Sprintf("#%d not in it's location's (#0) contents", id),
				fmt.Sprintf("#%d not in it's parent's (#0) children", id))
			continue
		}
		objects[hub].AppendChild(id)
		objects[hub].AppendContent(id)
	}

	positions := database.buildObjectPositions()
	database.repairTopDownInconsistencies(&positions)

	assertRepairLogs(t, database, want)
	if got := len(objects[hub].Children()); got != members {
		t.Fatalf("hub children = %d, want %d", got, members)
	}
	if got := len(objects[hub].Contents()); got != members {
		t.Fatalf("hub contents = %d, want %d", got, members)
	}
	for _, id := range ids[1:] {
		if !slices.Contains(objects[hub].Children(), id) || !slices.Contains(objects[hub].Contents(), id) {
			t.Fatalf("hub missing #%d", id)
		}
	}
}

// A child with more parents than smallRelationScan, listed twice in a
// parent's children, gets the parent appended once.
func TestRepairBottomUpLongParentList(t *testing.T) {
	const child = types.ObjID(0)
	parentCount := smallRelationScan * 2
	ids := []types.ObjID{child}
	var parents []types.ObjID
	for id := types.ObjID(1); id <= types.ObjID(parentCount); id++ {
		ids = append(ids, id)
		parents = append(parents, id)
	}
	database := repairTestDatabase(ids...)
	objects := database.Objects
	missing := types.ObjID(parentCount + 1)
	database.Objects[missing] = store.NewObjectBuilder(missing)
	objects[missing].SetLocation(types.ObjNothing)
	objects[missing].SetChildren([]types.ObjID{child, child})
	objects[child].SetParents(parents)
	for _, id := range parents {
		objects[id].AppendChild(child)
	}

	positions := database.buildObjectPositions()
	database.repairBottomUpInconsistencies(&positions)

	assertRepairLogs(t, database, []string{
		fmt.Sprintf("#%d not in it's child's (#0) parents", missing),
	})
	if got := objects[child].Parents(); len(got) != parentCount+1 || got[parentCount] != missing {
		t.Fatalf("child parents = %v, want %d entries ending in #%d", got, parentCount+1, missing)
	}
}

func TestRelationIndexPromotesMediumList(t *testing.T) {
	ids := make([]types.ObjID, 4096)
	for i := range ids {
		ids[i] = types.ObjID(3 * i)
	}
	positions := newObjectPositions(ids)
	for _, name := range []string{"sorted", "unsorted"} {
		t.Run(name, func(t *testing.T) {
			index := newRelationIndex(&positions)
			ownerPos := 0
			missing := smallRelationScan / 2
			last := smallRelationScan + 2
			members := slices.Clone(ids[1:missing])
			members = append(members, ids[missing+1:last+1]...)
			if name == "unsorted" {
				slices.Reverse(members)
			}
			if !index.contains(ownerPos, members, 1) {
				t.Fatal("relation lost an existing member")
			}
			set, indexed := index.entry(ownerPos)
			if !indexed || set.sortedMode != (name == "sorted") {
				t.Fatal("medium relation did not select its membership index")
			}
			if index.contains(ownerPos, members, missing) {
				t.Fatal("relation contains a missing member")
			}
			members = index.add(ownerPos, members, missing)
			if members[len(members)-1] != ids[missing] || !index.contains(ownerPos, members, missing) {
				t.Fatal("relation index missed the appended member")
			}
			if !index.contains(ownerPos, members, last) {
				t.Fatal("relation index lost a later member after a repair")
			}
		})
	}
}

func TestObjectPositionsLookupModes(t *testing.T) {
	cases := []struct {
		name      string
		ids       []types.ObjID
		wantDense bool
		wantMap   bool
	}{
		{name: "contiguous", ids: []types.ObjID{0, 1, 2, 3}},
		{name: "dense_gaps", ids: []types.ObjID{0, 2, 5, 10}, wantDense: true},
		{name: "sparse", ids: []types.ObjID{0, 10000, 100000}, wantMap: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			database := repairTestDatabase(tc.ids...)
			database.Objects[tc.ids[len(tc.ids)-1]].SetFlags(store.FlagInvalid)
			positions := database.buildObjectPositions()
			if (positions.dense != nil) != tc.wantDense || (positions.byID != nil) != tc.wantMap {
				t.Fatalf("mode dense=%t map=%t, want dense=%t map=%t",
					positions.dense != nil, positions.byID != nil, tc.wantDense, tc.wantMap)
			}
			if positions.count != len(tc.ids) {
				t.Fatalf("count = %d, want %d", positions.count, len(tc.ids))
			}
			for i, id := range tc.ids {
				if got := positions.idAt(i); got != id {
					t.Fatalf("idAt(%d) = %d, want %d", i, got, id)
				}
				pos, ok := positions.get(id)
				if !ok || pos != i || positions.objs[pos] != database.Objects[id] {
					t.Fatalf("get(%d) = (%d, %t), want (%d, true)", id, pos, ok, i)
				}
			}
			if _, ok := positions.get(-1); ok {
				t.Fatal("get(-1) unexpectedly succeeded")
			}
			if _, ok := positions.get(tc.ids[len(tc.ids)-1] + 1); ok {
				t.Fatal("get(max+1) unexpectedly succeeded")
			}
			if positions.isValidObject(types.ObjNothing) {
				t.Fatal("isValidObject(ObjNothing) = true, want false")
			}
			if positions.isValidObject(types.ObjAmbiguous) {
				t.Fatal("isValidObject(ObjAmbiguous) = true, want false")
			}
			if !positions.isValidObject(tc.ids[0]) {
				t.Fatalf("isValidObject(%d) = false, want true", tc.ids[0])
			}
			if positions.isValidObject(tc.ids[len(tc.ids)-1]) {
				t.Fatalf("isValidObject(invalid %d) = true, want false", tc.ids[len(tc.ids)-1])
			}
		})
	}
}

// The startup-repair messages and their order are a conformance contract.
func TestLoadDatabaseRepairLogOrder(t *testing.T) {
	tests := map[string][]string{
		"Broken3.db": {
			"Cycle in parent chain of #0",
			"Cycle in location chain of #0",
			"Cycle in parent chain of #1",
			"Cycle in location chain of #1",
			"Cycle in parent chain of #2",
			"Cycle in location chain of #2",
			"Cycle in parent chain of #3",
			"Cycle in location chain of #3",
			"#1 not in it's child's (#2) parents",
			"#1 not in it's child's (#3) parents",
		},
		"Broken4.db": {
			"#0 not in it's location's (#2) contents",
			"#0 not in it's parent's (#1) children",
			"#1 not in it's location's (#2) contents",
			"#2 not in it's parent's (#1) children",
			"#3 not in it's location's (#2) contents",
			"#3 not in it's parent's (#1) children",
		},
		"Broken5.db": {
			"#1 not in it's child's (#0) parents",
			"#1 not in it's child's (#2) parents",
			"#1 not in it's child's (#3) parents",
			"#2 not in it's content's (#3) location",
		},
	}
	for fixture, want := range tests {
		t.Run(fixture, func(t *testing.T) {
			database, err := LoadDatabase(startupRepairFixture(fixture))
			if err != nil {
				t.Fatalf("LoadDatabase failed: %v", err)
			}
			assertRepairLogs(t, database, want)
		})
	}
}
