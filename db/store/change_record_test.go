package store

import (
	"slices"
	"sync"
	"testing"

	"github.com/MongooseMoo/barn/types"
)

// changeLog keeps the changes of a store and requires what any log needs of
// them.
type changeLog struct {
	s       *Store
	mu      sync.Mutex
	changes []*Change
	start   uint64
}

func recordChanges(s *Store) *changeLog {
	l := &changeLog{s: s, start: s.clock.Load()}
	s.SetChangeRecorder(func(c *Change) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.changes = append(l.changes, c)
	})
	return l
}

// take returns the changes since the last take, after requiring that they
// cover every clock value once and hold the image of each changed object the
// store has now.
func (l *changeLog) take(t *testing.T) []*Change {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	end := l.s.clock.Load()
	taken := make(map[uint64]bool)
	images := make(map[types.ObjID]*Object)
	for _, c := range l.changes {
		for i := range c.Steps {
			if ts := c.Clock - i; taken[ts] || ts <= l.start || ts > end {
				t.Errorf("clock value %d recorded twice or outside %d..%d", ts, l.start, end)
			} else {
				taken[ts] = true
			}
		}
		for _, o := range c.Objects {
			if old := images[o.ID]; old == nil || o.Image == nil || objectVersion(old) <= objectVersion(o.Image) {
				images[o.ID] = o.Image
			}
		}
	}
	if len(taken) != int(end-l.start) {
		t.Errorf("recorded %d of %d clock values", len(taken), end-l.start)
	}
	for id, image := range images {
		if image != l.s.loadImage(id) {
			t.Errorf("#%d: recorded image is not the live one", id)
		}
	}
	changes := l.changes
	l.changes, l.start = nil, end
	return changes
}

func (l *changeLog) one(t *testing.T) *Change {
	t.Helper()
	changes := l.take(t)
	if len(changes) != 1 {
		t.Fatalf("%d changes, want 1", len(changes))
	}
	return changes[0]
}

func changedIDs(c *Change) []types.ObjID {
	var ids []types.ObjID
	for _, o := range c.Objects {
		ids = append(ids, o.ID)
	}
	slices.Sort(ids)
	return ids
}

func changeStore(t *testing.T) (*Store, *changeLog) {
	t.Helper()
	s := NewStore()
	for id := types.ObjID(0); id < 4; id++ {
		if err := s.Add(NewObject(id, 0)); err != nil {
			t.Fatal(err)
		}
	}
	return s, recordChanges(s)
}

func TestRecordsPathsOutsideCommit(t *testing.T) {
	s, log := changeStore(t)
	none := func(ec types.ErrorCode) {
		t.Helper()
		requireNone(t, "change", ec)
	}
	none(s.ChangeParents(2, []types.ObjID{1}))
	if got := changedIDs(log.one(t)); !slices.Equal(got, []types.ObjID{1, 2}) {
		t.Errorf("chparent recorded %v", got)
	}
	none(s.DirectTxn().DefineProperty(1, "p", Property{value: types.NewInt(1)}))
	if got := changedIDs(log.one(t)); !slices.Equal(got, []types.ObjID{1, 2}) {
		t.Errorf("a property defined on #1 recorded %v, want its child #2 too", got)
	}
	if _, ec := s.AddVerb(1, Verb{names: []string{"v"}, lowerNames: []string{"v"}}); ec != types.E_NONE {
		t.Fatal(ec)
	}
	added := log.one(t)
	if image := added.Objects[0].Image; len(image.verbList) != 1 {
		t.Errorf("recorded image of an added verb has %d verbs", len(image.verbList))
	}
	none(s.SetVerbInfo(1, "v", 0, 0, []string{"w"}))
	none(s.SetVerbArgs(1, "w", VerbArgs{}))
	none(s.DeleteVerb(1, "w"))
	if got := len(log.take(t)); got != 3 {
		t.Errorf("%d changes for three verb edits", got)
	}
	if err := s.Renumber(3, 9); err != nil {
		t.Fatal(err)
	}
	if c := log.one(t); c.MaxObject == nil || *c.MaxObject != 3 {
		t.Errorf("renumber recorded max_object %v, want 3", c.MaxObject)
	}
	if err := s.Recycle(1); err != nil {
		t.Fatal(err)
	}
	if err := s.Recreate(1, 0, 0); err != nil {
		t.Fatal(err)
	}
	log.take(t)
}

func TestRecordsAnonymousObjects(t *testing.T) {
	s, log := changeStore(t)
	id, ec := s.createAnonymous([]types.ObjID{1}, 0)
	requireNone(t, "create", ec)
	if c := log.one(t); len(c.Objects) != 2 || c.Objects[0].ID != id || c.Objects[0].Image == nil {
		t.Errorf("anonymous create recorded %v", changedIDs(c))
	}
	if err := s.Recycle(id); err != nil {
		t.Fatal(err)
	}
	if c := log.one(t); c.Objects[0].ID != id || c.Objects[0].Image != nil {
		t.Errorf("anonymous recycle recorded %v", changedIDs(c))
	}
}

func TestRecordsWaifWrites(t *testing.T) {
	s, log := changeStore(t)
	w := types.NewWaif(1, 0)
	s.RegisterWaif(1, w)
	if ec := s.DirectTxn().SetWaifProperty(w, "n", types.NewInt(1)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	c := log.one(t)
	if len(c.Waifs) != 1 || c.Waifs[0].Image != w.LatestWaifImage() {
		t.Errorf("direct WAIF write recorded %v", c.Waifs)
	}
}

// A commit is one change: objects and task rows together.
func TestRecordsCommitWithItsTaskRow(t *testing.T) {
	s, log := changeStore(t)
	requireNone(t, "define", s.DirectTxn().DefineProperty(1, "p", Property{value: types.NewInt(1)}))
	s.PutTaskRow(7, TaskRow{Status: TaskRowRunning})
	log.take(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	tx.ReadOwnTaskRow(7)
	requireNone(t, "set", tx.SetPropertyValue(1, "p", types.NewInt(2)))
	tx.StageTaskRow(7, TaskRow{By: 7, Status: TaskRowFinished})
	requireNone(t, "commit", tx.Commit())
	c := log.one(t)
	if c.Steps != 1 || len(c.Objects) != 1 || len(c.Tasks) != 1 || c.Tasks[0].Status != TaskRowFinished {
		t.Errorf("commit recorded %+v", c)
	}
}

func TestRecordsCreatedObject(t *testing.T) {
	s, log := changeStore(t)
	tx := s.BeginSnapshot(0)
	defer tx.Release()
	id, ec := tx.CreateObject([]types.ObjID{1}, 0, false)
	requireNone(t, "create", ec)
	requireNone(t, "commit", tx.Commit())
	c := log.one(t)
	if got := changedIDs(c); !slices.Equal(got, []types.ObjID{1, id}) || c.MaxObject == nil || *c.MaxObject != id {
		t.Errorf("create of #%d recorded %v and max_object %v", id, got, c.MaxObject)
	}
}

func TestRecordsConcurrentCommits(t *testing.T) {
	s, log := changeStore(t)
	for id := types.ObjID(0); id < 4; id++ {
		requireNone(t, "define", s.DirectTxn().DefineProperty(id, "p"+string(rune('0'+id)), Property{value: types.NewInt(0)}))
	}
	log.take(t)
	var wg sync.WaitGroup
	for id := types.ObjID(0); id < 4; id++ {
		wg.Go(func() {
			for i := range 200 {
				tx := s.BeginSnapshot(0)
				if ec := tx.SetPropertyValue(id, "p"+string(rune('0'+id)), types.NewInt(int64(i+1))); ec != types.E_NONE {
					t.Error(ec)
				}
				if ec := tx.Commit(); ec != types.E_NONE {
					t.Error(ec)
				}
				tx.Release()
			}
		})
	}
	wg.Wait()
	if got := len(log.take(t)); got != 800 {
		t.Errorf("%d changes, want 800", got)
	}
}

func TestRecordsHoldOfExclusiveGate(t *testing.T) {
	s, log := changeStore(t)
	grant, err := s.AcquireExclusive(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	requireNone(t, "chparent", s.ChangeParents(2, []types.ObjID{1}))
	requireNone(t, "chparent", s.ChangeParents(3, []types.ObjID{1}))
	grant.Release()
	requireNone(t, "chparent", s.ChangeParents(3, nil))
	c := log.take(t)
	if len(c) != 3 || c[0].Hold == 0 || c[0].Hold != c[1].Hold || c[2].Hold != 0 {
		t.Errorf("holds: %+v", c)
	}
}

// The clock cannot show that one of these is missing.
func TestRecordsChangesWithoutAClockStep(t *testing.T) {
	s, log := changeStore(t)
	clockless := func(name string) *Change {
		t.Helper()
		c := log.one(t)
		if c.Steps != 0 || c.Clock != s.clock.Load() {
			t.Errorf("%s: steps %d at %d", name, c.Steps, c.Clock)
		}
		return c
	}
	if err := s.Recycle(3); err != nil {
		t.Fatal(err)
	}
	log.take(t)
	s.ResetMaxObject()
	if c := clockless("reset_max_object"); c.MaxObject == nil || *c.MaxObject != 2 {
		t.Errorf("reset_max_object recorded %v", c.MaxObject)
	}
	if err := s.Recycle(2); err != nil {
		t.Fatal(err)
	}
	log.take(t)
	if !s.DirectTxn().DropEmptyTopSlot() {
		t.Fatal("top slot kept")
	}
	if c := clockless("top slot"); c.MaxObject == nil || *c.MaxObject != 1 {
		t.Errorf("top slot recorded %v", c.MaxObject)
	}
	s.AppendPendingFinalizations([]types.Value{types.NewWaif(1, 0)})
	if c := clockless("append pending"); c.Pending == nil || len(*c.Pending) != 1 {
		t.Errorf("append recorded %v", c.Pending)
	}
	s.TakePendingFinalizations()
	if c := clockless("take pending"); c.Pending == nil || len(*c.Pending) != 0 {
		t.Errorf("take recorded %v", c.Pending)
	}
	s.PutTaskRow(7, TaskRow{Status: TaskRowSuspended, By: 7})
	if c := clockless("put row"); len(c.Tasks) != 1 || c.Tasks[0].ID != 7 {
		t.Errorf("put row recorded %v", c.Tasks)
	}
	// A yield that leaves the row as it was still moved the task's stack.
	tx := s.BeginSnapshot(0)
	row, _ := tx.ReadOwnTaskRow(7)
	tx.StageTaskRow(7, row)
	requireNone(t, "yield", tx.Commit())
	tx.Release()
	if c := clockless("repeated yield"); len(c.Tasks) != 1 || c.Tasks[0].TaskRow != row {
		t.Errorf("repeated yield recorded %+v, want %+v", c.Tasks, row)
	}
	// A commit of rows alone.
	tx = s.BeginSnapshot(0)
	tx.ReadOwnTaskRow(7)
	tx.StageTaskRow(7, TaskRow{Status: TaskRowQueued, By: 7})
	requireNone(t, "row commit", tx.Commit())
	tx.Release()
	if c := clockless("row commit"); len(c.Tasks) != 1 || c.Tasks[0].Status != TaskRowQueued {
		t.Errorf("row commit recorded %v", c.Tasks)
	}
	s.RemoveTaskRow(7)
	if c := clockless("remove row"); len(c.Tasks) != 1 || c.Tasks[0].Status != TaskRowFinished {
		t.Errorf("remove recorded %v", c.Tasks)
	}
	s.RecordConnection(ConnectionChange{ID: 5, Player: 1})
	if c := clockless("connection"); c.Connection == nil || c.Connection.ID != 5 {
		t.Errorf("connection recorded %v", c.Connection)
	}
}
