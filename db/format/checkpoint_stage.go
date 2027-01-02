package format

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Checkpoint owns one output path from recovery through publication. Capture
// while world/task state is protected, then release that protection before
// Serialize and Publish perform file-only work. Call Close on every path.
// A handle is used by one goroutine at a time.
type Checkpoint struct {
	outPath, tempPath    string
	file                 *os.File
	database             hashedCheckpointFile
	view                 *checkpointView
	release              func()
	fs                   checkpointIO
	captureStarted       bool
	serializeStarted     bool
	serialized           bool
	publicationAttempted bool
	publishStarted       bool
	closed               bool
	// toastLoadable leaves Barn-frame tasks out at Capture (OmitBarnFrameTasks).
	toastLoadable bool
	omitted       []int64
	// saved is set by Reuse, and savedNext is what it becomes on publication.
	saved      *SavedText
	savedNext  SavedText
	reused     int
	identities Identities
}

// Digest returns the SHA-256 of the serialized database.
func (c *Checkpoint) Digest() [sha256.Size]byte { return c.database.digest }

// Identities are what the running server knows the things in a checkpoint by.
// The database file only numbers them; a commit log names them.
type Identities struct {
	Anonymous map[types.ObjID]types.ObjID // by its number in the file
	Waifs     []types.WaifIdentity        // in the order the file defines them
}

// Identities returns those of the serialized database.
func (c *Checkpoint) Identities() Identities { return c.identities }

type checkpointView struct {
	store       *store.CheckpointCapture
	state       persistedState
	connections []ActiveConnection
}

// OmitBarnFrameTasks makes Capture leave out every task whose frames are in
// Barn's own form, so ToastStunt can load the file. Each is logged and listed
// by Omitted. Off unless called before Capture; Barn's live checkpoints keep
// every task.
func (c *Checkpoint) OmitBarnFrameTasks() { c.toastLoadable = true }

// Omitted lists the tasks OmitBarnFrameTasks left out of this checkpoint.
func (c *Checkpoint) Omitted() []int64 { return append([]int64(nil), c.omitted...) }

// BeginCheckpoint recovers and reserves the ordinary checkpoint output.
func BeginCheckpoint(path string) (*Checkpoint, error) {
	return beginCheckpoint(path+".new", path+".tmp")
}

// BeginPanicCheckpoint reserves the independent emergency output namespace.
func BeginPanicCheckpoint(path string) (*Checkpoint, error) {
	return beginCheckpoint(path+".new.PANIC", path+".tmp.PANIC")
}

func beginCheckpoint(outPath, tempPath string) (*Checkpoint, error) {
	release, err := lockCheckpointWriter(outPath)
	if err != nil {
		return nil, err
	}
	fs := checkpointIO{rename: renameCheckpointFile, syncDirectory: syncParentDirectory}
	if err := recoverPublication(outPath, fs); err != nil {
		release()
		return nil, err
	}
	var file *os.File
	if tempPath == "" {
		file, err = os.CreateTemp(filepath.Dir(outPath), filepath.Base(outPath)+".dump-*")
		if err == nil {
			tempPath = file.Name()
		}
	} else {
		// An older Barn made its saved copies hard links, so a file it left here
		// can be the one just recovered to outPath. Never truncate it.
		if info, statErr := os.Lstat(tempPath); statErr == nil && info.Mode().IsRegular() {
			err = os.Remove(tempPath)
		}
		if err == nil {
			file, err = os.Create(tempPath)
		}
	}
	if err != nil {
		release()
		return nil, fmt.Errorf("create temp file: %w", err)
	}
	return &Checkpoint{outPath: outPath, tempPath: tempPath, file: file, release: release, fs: fs}, nil
}

// Capture freezes a consistent world and task view for later serialization.
// deferred are the runtime's candidates for finalization (store.CaptureCheckpoint).
func (c *Checkpoint) Capture(objectStore *store.Store, queuedTasks, suspendedTasks []task.Snapshot, activeConnections []ActiveConnection, deferred ...types.Value) error {
	if c.closed || c.captureStarted {
		return fmt.Errorf("checkpoint is closed or capture already started")
	}
	c.captureStarted = true
	if objectStore == nil {
		return fmt.Errorf("snapshot store is nil")
	}
	if c.toastLoadable {
		kept := make([]task.Snapshot, 0, len(suspendedTasks))
		for _, suspended := range suspendedTasks {
			if suspended.VM != nil && len(suspended.VM.Frames) != 0 && suspended.VM.Frames[0].Native == nil {
				slog.Warn("checkpoint for Toast leaves out a task in Barn's frame form",
					slog.Int64("task_id", suspended.ID),
					slog.String("verb", suspended.VerbName),
					slog.Int64("verbloc", int64(suspended.VerbLoc)))
				c.omitted = append(c.omitted, suspended.ID)
				continue
			}
			kept = append(kept, suspended)
		}
		suspendedTasks = kept
	}
	roots := taskSnapshotRoots(queuedTasks, suspendedTasks)
	c.view = &checkpointView{
		store:       objectStore.CaptureCheckpoint(roots, deferred...),
		state:       persistedState{queued: queuedTasks, suspended: suspendedTasks},
		connections: activeConnections,
	}
	isolationprobe.Pause(isolationprobe.CheckpointCapture, c.outPath, c.tempPath)
	return nil
}

// WriteError is the file system's refusal of a checkpoint's text, such as a full
// disk. Nothing was published, and a new checkpoint may succeed later.
type WriteError struct{ Err error }

func (e *WriteError) Error() string { return e.Err.Error() }
func (e *WriteError) Unwrap() error { return e.Err }

// setCapture supplies an already materialized snapshot for a verified dump.
func (c *Checkpoint) setCapture(state persistedState, activeConnections []ActiveConnection) {
	c.view = &checkpointView{state: state, connections: activeConnections}
	isolationprobe.Pause(isolationprobe.CheckpointCapture, c.outPath, c.tempPath)
}

// snapshotWithTaskRoots snapshots objectStore with every task-persisted value as
// an anonymous reachability root, then rewrites those task values in place to
// the snapshot's anonymous serialization IDs. The caller owns the task slices.
func snapshotWithTaskRoots(objectStore *store.Store, queuedTasks, suspendedTasks []task.Snapshot) store.Snapshot {
	snapshot, rewriter := objectStore.SnapshotWithRoots(taskSnapshotRoots(queuedTasks, suspendedTasks))
	transformTaskSnapshotValues(queuedTasks, suspendedTasks, rewriter.Rewrite)
	return snapshot
}

func taskSnapshotRoots(queuedTasks, suspendedTasks []task.Snapshot) []types.Value {
	taskRoots := make([]types.Value, 0)
	transformTaskSnapshotValues(queuedTasks, suspendedTasks, func(value types.Value) types.Value {
		taskRoots = append(taskRoots, value)
		return value
	})
	return taskRoots
}

func transformTaskSnapshotValues(queuedTasks, suspendedTasks []task.Snapshot, transform func(types.Value) types.Value) {
	for index := range queuedTasks {
		transformCheckpointTaskValues(&queuedTasks[index], transform)
	}
	for index := range suspendedTasks {
		transformCheckpointTaskValues(&suspendedTasks[index], transform)
	}
}

func transformCheckpointTaskValues(snapshot *task.Snapshot, transform func(types.Value) types.Value) {
	snapshot.TransformPersistenceValues(transform)
	transformID := func(id *types.ObjID) {
		if *id < store.AnonymousIdentityBase {
			return
		}
		serial := transform(types.NewAnon(*id)).Obj()
		if serial < store.AnonymousIdentityBase {
			// Keep the anonymous identity range as a type marker for scalar
			// activation IDs until the writer emits the serialized reference.
			*id = store.LoadedAnonymousIdentity(serial)
		}
	}
	transformID(&snapshot.This)
	transformID(&snapshot.VerbLoc)
	if snapshot.VM == nil && len(snapshot.CallStack) > 0 {
		transformID(&snapshot.CallStack[0].This)
		transformID(&snapshot.CallStack[0].VerbLoc)
	}
	if snapshot.VM != nil {
		for index := range snapshot.VM.Frames {
			frame := &snapshot.VM.Frames[index]
			transformID(&frame.This)
			transformID(&frame.VerbLoc)
		}
	}
}

func checkpointActivationReference(id types.ObjID) types.Value {
	if id >= store.AnonymousIdentityBase {
		return types.NewAnon(id - store.AnonymousIdentityBase)
	}
	return types.NewObj(id)
}

func checkpointActivationReceiver(id types.ObjID, value types.Value) types.Value {
	// A reconstructed activation can carry an object value for its raw ID.
	// The captured scalar ID determines its anonymous serialization label.
	if value.IsNone() || (value.Type() == types.TYPE_OBJ && id >= store.AnonymousIdentityBase) {
		return checkpointActivationReference(id)
	}
	return value
}

func checkpointLegacyActivationID(id types.ObjID, value types.Value) types.ObjID {
	if value.IsAnonymous() {
		return types.ObjNothing
	}
	return id
}

// Serialize materializes the captured view, releases its history registration,
// then encodes and flushes it. No snapshot objects are retained for Publish.
func (c *Checkpoint) Serialize() error {
	if c.closed || c.view == nil || c.serializeStarted {
		return fmt.Errorf("checkpoint is closed, not captured or serialization already started")
	}
	c.serializeStarted = true
	view := c.view
	c.view = nil
	state := view.state
	if view.store != nil {
		defer view.store.Close()
		snapshot, rewriter, err := view.store.MaterializeForSerialization()
		view.store.Close()
		if err != nil {
			return fmt.Errorf("materialize database checkpoint: %w", err)
		}
		state.snapshot = snapshot
		transformTaskSnapshotValues(state.queued, state.suspended, rewriter.Rewrite)
		c.identities.Anonymous = rewriter.AnonymousIdentities()
	}
	hash := sha256.New()
	out := &countingWriter{w: io.MultiWriter(c.file, hash)}
	writer := NewWriter(out, state.snapshot)
	if c.saved != nil {
		last := c.saved.open(c.outPath)
		if last != nil {
			defer func() { _ = last.Close() }()
		}
		writer.reuse = newTextReuse(c.saved, last, out)
	}
	writer.SetTaskSnapshots(state.queued, state.suspended)
	writer.SetActiveConnections(view.connections)
	if err := writer.WriteDatabase(); err != nil {
		err = fmt.Errorf("write database: %w", err)
		if refused := (*os.PathError)(nil); errors.As(err, &refused) {
			return &WriteError{Err: err}
		}
		return err
	}
	// WriteDatabase has flushed every byte. Remember which file produced
	// the digest so a change between Serialize and Publish is rejected.
	info, err := c.file.Stat()
	if err != nil {
		return fmt.Errorf("stat serialized database: %w", err)
	}
	hash.Sum(c.database.digest[:0])
	c.database.info = info
	isolationprobe.Pause(isolationprobe.CheckpointSerialize, c.outPath, c.tempPath)
	c.identities.Waifs = writer.waifIdentities
	if writer.reuse != nil {
		c.savedNext = writer.reuse.next
		c.reused = int(writer.reuse.reused.Load())
		slog.Info("checkpoint text reused", slog.Int("objects", c.reused), slog.Int("remembered", writer.reuse.next.objects()))
	}
	c.serialized = true
	return nil
}

// Publish syncs and publishes only already serialized files. It never reads live
// store, task or connection state.
func (c *Checkpoint) Publish() error {
	return c.publish(nil)
}

func (c *Checkpoint) publish(validate func(string) error) error {
	if c.closed || !c.serialized || c.publishStarted {
		return fmt.Errorf("checkpoint is closed, not serialized or publication already started")
	}
	c.publishStarted = true
	if err := c.file.Sync(); err != nil {
		return &WriteError{Err: fmt.Errorf("sync temp file: %w", err)}
	}
	info, err := c.file.Stat()
	if err != nil {
		return fmt.Errorf("stat synced database: %w", err)
	}
	if !sameCheckpointFile(info, c.database.info) {
		return fmt.Errorf("checkpoint source changed after hashing: %s", c.tempPath)
	}
	c.database.info = info
	err = c.file.Close()
	c.file = nil
	if err != nil {
		return &WriteError{Err: fmt.Errorf("close temp file: %w", err)}
	}
	if validate != nil {
		if err := validate(c.tempPath); err != nil {
			return err
		}
	}
	isolationprobe.Pause(isolationprobe.CheckpointStaged, c.outPath, c.tempPath)
	// If the rename fails, the staged database is still a whole checkpoint. Keep it.
	c.publicationAttempted = true
	if err := publishCheckpointFile(c.outPath, c.tempPath, c.fs); err != nil {
		return err
	}
	if c.saved != nil {
		c.savedNext.info = c.database.info
		*c.saved = c.savedNext
	}
	return nil
}

// Close aborts unfinished staging and releases output ownership. It is idempotent
// and keeps the staged database after an attempted publication.
func (c *Checkpoint) Close() error {
	if c.closed {
		return nil
	}
	c.closed = true
	if c.view != nil {
		c.view.store.Close()
		c.view = nil
	}
	defer c.release()
	var err error
	if c.file != nil {
		err = c.file.Close()
		c.file = nil
	}
	if !c.publicationAttempted {
		if removeErr := os.Remove(c.tempPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}
