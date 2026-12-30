package commitlog

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

type testWorld struct {
	t     *testing.T
	store *store.Store
	log   *Log
	path  string
	asked chan struct{} // a checkpoint was asked for
}

func newTestWorld(t *testing.T, options config.CommitLogOptions) *testWorld {
	t.Helper()
	w := &testWorld{t: t, store: store.NewStore(), path: filepath.Join(t.TempDir(), "world.db"), asked: make(chan struct{}, 100)}
	b := store.NewObjectBuilder(0)
	b.SetName("start")
	b.SetFlags(store.FlagUser | store.FlagWizard)
	if err := w.store.AddLoaded([]*store.ObjectBuilder{b}); err != nil {
		t.Fatal(err)
	}
	options.Enabled = true
	log, err := New(w.store, w.path, options, func() { w.asked <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	log.patience = 200 * time.Millisecond
	w.log = log
	t.Cleanup(func() { _ = log.Close() })
	return w
}

func (w *testWorld) checkpoint() {
	w.t.Helper()
	w.checkpointThen(func() {})
}

// checkpointThen runs then before the log's writer knows of the checkpoint.
func (w *testWorld) checkpointThen(then func(), tasks ...task.Snapshot) {
	w.t.Helper()
	c, err := format.BeginCheckpoint(w.path)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	r, err := w.log.cut()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := c.Capture(w.store, tasks, nil, nil); err != nil {
		w.t.Fatal(err)
	}
	then()
	w.log.signal()
	if err := c.Serialize(); err != nil {
		w.t.Fatal(err)
	}
	digest := c.Digest()
	if err := w.log.Bind(r, digest[:], c.Identities()); err != nil {
		w.t.Fatal(err)
	}
	if err := errors.Join(c.Publish(), w.log.Published(r)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *testWorld) name(name string) {
	w.t.Helper()
	tx := w.store.BeginSnapshotAfter(nil)
	defer tx.Release()
	if code := tx.SetObjectName(0, name); code != types.E_NONE {
		w.t.Fatal(code)
	}
	if code := tx.Commit(); code != types.E_NONE {
		w.t.Fatal(code)
	}
}

// settle waits until every change is on disk or the log has failed.
func (w *testWorld) settle() error {
	w.t.Helper()
	for end := time.Now().Add(20 * time.Second); w.log.Behind() != 0 && w.log.Err() == nil; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			w.t.Fatal("the log does not catch up")
		}
	}
	return w.log.Err()
}

func (w *testWorld) recovered() string {
	w.t.Helper()
	return w.recover(w.log.options).Objects[0].Name()
}

// recover closes the log and returns what a server that starts now would have.
func (w *testWorld) recover(options config.CommitLogOptions) *format.Database {
	w.t.Helper()
	if err := w.log.Close(); err != nil {
		w.t.Fatal(err)
	}
	options.Directory = Directory(w.path, options)
	database, err := format.LoadDatabase(w.path + ".new")
	if err != nil {
		w.t.Fatal(err)
	}
	if _, err := Recover(w.path+".new", options, database); err != nil {
		w.t.Fatal(err)
	}
	return database
}

// breakLog makes the next write fail.
func (w *testWorld) breakLog() {
	w.t.Helper()
	if err := w.log.file.exec("PRAGMA max_page_count = 1"); err != nil {
		w.t.Fatal(err)
	}
	w.name(strings.Repeat("too long for the file ", 100_000))
	if err := w.settle(); err == nil {
		w.t.Fatal("a full disk went unnoticed")
	}
}

func (w *testWorld) checkAsked() {
	w.t.Helper()
	select {
	case <-w.asked:
	case <-time.After(5 * time.Second):
		w.t.Fatal("no checkpoint was asked for")
	}
}

// When a write fails nothing more is saved, which is reported, until a
// checkpoint starts a new file.
func TestLogFullDisk(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	w.checkpoint()
	w.name("fits")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	w.breakLog()
	w.checkAsked()
	w.name("while nothing is saved")
	w.checkpoint()
	if err := w.log.Err(); err != nil {
		t.Fatalf("after a checkpoint: %v", err)
	}
	w.name("saved again")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	if got := w.recovered(); got != "saved again" {
		t.Errorf("recovered %q", got)
	}
}

// A change the store made without recording it is noticed by its clock value.
func TestLogMissingChange(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	w.checkpoint()
	w.name("recorded")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	w.store.SetChangeRecorder(nil)
	w.name("not recorded")
	w.store.SetChangeRecorder(w.log.record)
	w.name("recorded too")
	if err := w.settle(); err == nil {
		t.Fatal("the missing change went unnoticed")
	}
	w.checkAsked()
	w.checkpoint()
	w.name("recorded again")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	if got := w.recovered(); got != "recorded again" {
		t.Errorf("recovered %q", got)
	}
}

// A log over its size limit asks for the checkpoint that replaces it.
func TestLogAsksForCheckpointAtSizeLimit(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5, CheckpointMiB: 1})
	w.checkpoint()
	w.name("small")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	if len(w.asked) != 0 {
		t.Fatal("a checkpoint was asked for too early")
	}
	w.name(strings.Repeat("x", 2<<20))
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	w.checkAsked()
}

// Changes made while the log closes are saved or left out, never missed.
func TestLogCloseWhileChanging(t *testing.T) {
	for range 20 {
		w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 1000})
		w.checkpoint()
		stop, stopped := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-stop:
					return
				default:
					w.name("changing")
				}
			}
		}()
		time.Sleep(2 * time.Millisecond)
		err := w.log.Close()
		close(stop)
		<-stopped
		if err != nil {
			t.Fatal(err)
		}
	}
}

// After a failure the log is of use again only once a checkpoint is published,
// not when that checkpoint starts.
func TestLogFailedCheckpointAfterFailure(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	w.checkpoint()
	w.breakLog()
	r, err := w.log.Rotate()
	if err != nil {
		t.Fatal(err)
	}
	<-r.ready
	w.name("follows a checkpoint that failed")
	if err := w.settle(); err == nil {
		t.Error("the log says that it saves changes, but no checkpoint starts its file")
	}
	w.checkpoint()
	w.name("follows a checkpoint")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	if got := w.recovered(); got != "follows a checkpoint" {
		t.Errorf("recovered %q", got)
	}
}

// A log that fails at every checkpoint does not ask for the next at once.
func TestLogDoesNotAskWithoutEnd(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	w.checkpoint()
	w.log.dir = filepath.Join(w.log.dir, "gone")
	for range 3 {
		r, err := w.log.Rotate()
		if err != nil {
			t.Fatal(err)
		}
		if err := w.log.Bind(r, []byte{1}, format.Identities{}); err == nil {
			t.Fatal("a file was made in a directory that does not exist")
		}
	}
	if len(w.asked) != 1 {
		t.Errorf("%d checkpoints were asked for, want 1", len(w.asked))
	}
}

// A connection that opened when a change went missing is in the next file.
func TestLogMissingChangeKeepsConnections(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	w.checkpoint()
	w.store.SetChangeRecorder(nil)
	w.name("not recorded")
	w.store.SetChangeRecorder(w.log.record)
	w.store.RecordConnection(store.ConnectionChange{ID: 7})
	if err := w.settle(); err == nil {
		t.Fatal("the missing change went unnoticed")
	}
	w.checkpoint()
	w.name("recorded")
	if n := len(w.recover(w.log.options).ActiveConnections); n != 1 {
		t.Errorf("%d connections, want 1", n)
	}
}

// One missing change is reported once, whatever arrived after it.
func TestLogMissingChangeReportedOnce(t *testing.T) {
	l := &Log{patience: 50 * time.Millisecond, ahead: make(map[uint64]uint64), complete: 1}
	l.arrived.L = &l.mu
	l.record(&store.Change{Clock: 3, Steps: 1})
	l.record(&store.Change{Clock: 4, Steps: 1})
	if _, _, err := l.take(3); err == nil {
		t.Fatal("the missing change went unnoticed")
	}
	if _, _, err := l.take(4); err != nil {
		t.Errorf("change 4 has arrived: %v", err)
	}
}

// The last changes are saved although the log closes as a checkpoint starts.
func TestLogCloseWithRotationPending(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 1000})
	w.checkpoint()
	pin, err := w.store.PinForLog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	w.name("last")
	w.log.mu.Lock() // the writer was busy, so that it sees both at once
	w.log.rotation = &Rotation{pin: pin, ready: make(chan struct{}), bind: make(chan binding)}
	w.log.mu.Unlock()
	if got := w.recovered(); got != "last" {
		t.Errorf("recovered %q", got)
	}
}

// What a damaged log still gives is not lost by a crash before the first
// checkpoint, and an earlier log set aside is not overwritten.
func TestLogDamageKeptUntilCheckpoint(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5, IgnoreDamage: true})
	w.checkpoint()
	for _, name := range []string{"good", "bad"} {
		w.name(name)
		if err := w.settle(); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.log.file.exec("UPDATE groups SET sum = x'00' WHERE number = 2"); err != nil {
		t.Fatal(err)
	}
	for start := range 2 {
		if got := w.recovered(); got != "good" {
			t.Errorf("start %d recovered %q", start+1, got)
		}
	}
	for range 2 {
		if err := os.WriteFile(filePath(w.log.dir, 9), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := setAside(filePath(w.log.dir, 9)); err != nil {
			t.Fatal(err)
		}
	}
	if kept, _ := filepath.Glob(filepath.Join(w.log.dir, "*9"+unusedSuffix+"*")); len(kept) != 2 {
		t.Errorf("kept %v, want 2 files", kept)
	}
}

// The first anonymous object of a server can be garbage that the checkpoint
// leaves out. Its end is not that of one the checkpoint has.
func TestLogFirstAnonymousObjectCollected(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	var made [2]types.ObjID
	for i := range made {
		id, code := w.store.DirectTxn().CreateObject([]types.ObjID{0}, 0, true)
		if code != types.E_NONE {
			t.Fatal(code)
		}
		made[i] = id
	}
	kept := store.NewProperty(types.NewAnon(made[1]), 0, store.PropRead, false, true)
	if code := w.store.DirectTxn().DefineProperty(0, "kept", kept); code != types.E_NONE {
		t.Fatal(code)
	}
	w.checkpoint()
	if err := w.store.DirectTxn().RecycleLiveObject(made[0]); err != nil {
		t.Fatal(err)
	}
	if n := len(w.recover(w.log.options).AnonymousObjs); n != 1 {
		t.Errorf("%d anonymous objects, want 1", n)
	}
}

// Changes made right after a checkpoint was taken are in the file that follows
// it, also those that leave the store's clock where it was. Here a task ends.
func TestLogChangesRightAfterCheckpoint(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 1000})
	w.checkpoint()
	const id = 7
	w.store.PutTaskRow(id, store.TaskRow{Status: store.TaskRowRunning})
	w.name("before")
	w.checkpointThen(func() {
		w.store.RemoveTaskRow(id)
		w.name("after")
	}, task.Snapshot{ID: id, StartTime: time.Now(), Fork: &task.ForkSnapshot{SourceLines: []string{"return 1;"}, FirstLine: 1}})
	database := w.recover(w.log.options)
	if got := database.Objects[0].Name(); got != "after" {
		t.Errorf("recovered %q", got)
	}
	if n := len(database.QueuedTasks); n != 0 {
		t.Errorf("%d tasks that had ended came back", n)
	}
}

// A task that suspends right after a checkpoint and is resumed later has both
// in the file that follows the checkpoint.
func TestLogSuspendRightAfterCheckpoint(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 1000})
	w.checkpoint()
	const id = 7
	w.name("before")
	w.checkpointThen(func() {
		tx := w.store.BeginSnapshotAfter(nil)
		defer tx.Release()
		tx.StageTaskRow(id, store.TaskRow{Status: store.TaskRowSuspended, By: id})
		tx.StageTaskState(id, SavedTask{Snapshot: &task.Snapshot{
			ID: id, State: task.TaskSuspended, StartTime: time.Now(), ReadingPlayer: types.ObjNothing, VerbName: "suspended",
			VM: &task.VMSnapshot{MaxStackDepth: 50, Frames: []task.VMFrameSnapshot{{
				Program: bytecode.Program{Source: []string{"return 1;"}}, ThisValue: types.None, Verb: "suspended",
			}}},
		}})
		if errCode := tx.Commit(); errCode != types.E_NONE {
			t.Fatal(errCode)
		}
	})
	w.store.PutTaskRow(id, store.TaskRow{Status: store.TaskRowQueued, Value: types.NewInt(1)})
	w.name("after")
	database := w.recover(w.log.options)
	if n := len(database.SuspendedTasks); n != 1 {
		t.Errorf("%d saved tasks, want 1", n)
	}
}

// A WAIF of the checkpoint is known to the log by an identity the database file
// does not have. Changing one must not make another.
func TestLogNamesWaifsOfTheCheckpoint(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5})
	tx := w.store.DirectTxn()
	waifs := make([]types.Value, 20)
	for i := range waifs {
		waifs[i] = types.NewWaif(0, 0)
	}
	define := func(name string, value types.Value) {
		if code := tx.DefineProperty(0, name, store.NewProperty(value, 0, store.PropRead, false, true)); code != types.E_NONE {
			t.Fatal(code)
		}
	}
	define("all", types.NewList(waifs))
	define("picked", types.NewInt(0))
	w.checkpoint()
	if code := tx.SetPropertyValue(0, "picked", types.NewList([]types.Value{waifs[13], waifs[4], types.NewWaif(0, 0)})); code != types.E_NONE {
		t.Fatal(code)
	}
	object := w.recover(w.log.options).Objects[0]
	all, _ := object.Property("all")
	picked, _ := object.Property("picked")
	if picked.Value.Type() != types.TYPE_LIST || picked.Value.Len() != 3 {
		t.Fatalf("recovered %v", picked.Value)
	}
	for i, want := range []int{14, 5} {
		if picked.Value.Get(i+1).WaifIdentity() != all.Value.Get(want).WaifIdentity() {
			t.Errorf("WAIF %d of the checkpoint was recovered as another", want)
		}
	}
	for i := 1; i <= all.Value.Len(); i++ {
		if picked.Value.Get(3).WaifIdentity() == all.Value.Get(i).WaifIdentity() {
			t.Error("a new WAIF was recovered as one of the checkpoint")
		}
	}
}

// A log of the format before this one has no WAIF identities. It is refused, not
// used, not set aside, and not called damaged.
func TestLogOfOlderFormatIsRefused(t *testing.T) {
	w := newTestWorld(t, config.CommitLogOptions{IntervalMS: 5, IgnoreDamage: true})
	w.checkpoint()
	w.name("only in the log")
	if err := w.settle(); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{"ALTER TABLE file DROP COLUMN waifs", "UPDATE file SET format = 1"} {
		if err := w.log.file.exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.log.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := listFiles(w.log.dir)
	if err != nil {
		t.Fatal(err)
	}
	options := w.log.options
	options.Directory = w.log.dir
	database, err := format.LoadDatabase(w.path + ".new")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(w.path+".new", options, database); !errors.Is(err, errFormat) {
		t.Fatalf("Recover = %v, want errFormat", err)
	}
	if after, err := listFiles(w.log.dir); err != nil || !slices.Equal(before, after) {
		t.Errorf("log files %v became %v: %v", before, after, err)
	}
}
