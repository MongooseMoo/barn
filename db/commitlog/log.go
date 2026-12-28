// Package commitlog saves every change to the world between two checkpoints, so
// that a server that stops without warning comes back as it was moments before.
//
// The store hands each finished change to a Log (store.SetChangeRecorder). At
// every interval the Log takes all changes up to one moment and writes them as
// one group in one synced SQLite transaction. Recover applies whole groups to a
// loaded checkpoint, so a recovered world is the world of one moment.
package commitlog

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/db/format"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Directory returns where the log of the database at path is.
func Directory(path string, options config.CommitLogOptions) string {
	if options.Directory != "" {
		return options.Directory
	}
	return path + ".commitlog"
}

// SavedTask is what a store.TaskState holds for a Log.
type SavedTask struct {
	Snapshot *task.Snapshot
	Order    int64 // sorts tasks that start at the same time
}

const (
	// missingChangeTimeout is how long a change may take from its clock value to
	// its record. A longer wait means that something changed the world without
	// recording it.
	missingChangeTimeout = 10 * time.Second
	// checkpointRetry is how often a Log that cannot go on asks for the
	// checkpoint that lets it start again.
	checkpointRetry = 30 * time.Second
	// warnEvery limits how often the same warning is logged.
	warnEvery = 10 * time.Second
)

var errClosed = errors.New("the commit log is closed")

// Log records and writes the changes of one store.
type Log struct {
	store             *store.Store
	dir, run          string
	options           config.CommitLogOptions
	requestCheckpoint func()
	patience          time.Duration // missingChangeTimeout but in tests

	mu       sync.Mutex
	arrived  sync.Cond
	queue    []arrival
	cuts     int64     // rotations asked for so far
	oldest   time.Time // when the first change in queue arrived
	writing  time.Time // the same for the changes being written, or zero
	complete uint64    // every clock value up to here has arrived
	ahead    map[uint64]uint64
	failed   error // why nothing is being saved, until a checkpoint is published
	// based says that a published checkpoint starts the files being written.
	// failedAt is the last file made when the log last failed.
	based    bool
	failedAt int64
	closed   bool
	rotation *Rotation // asked for and not yet begun

	wake chan struct{}
	stop context.CancelFunc
	ctx  context.Context
	done chan struct{}

	// The rest belongs to the writing goroutine.
	file        *file
	encoder     *format.LogEncoder
	written     int64 // bytes in file
	asked       time.Time
	began       time.Time // when file was made
	whole       bool      // the next group is the first of its file
	last        int64
	sum         []byte
	number      int64
	begun       int64 // rotations dealt with; changes made after a later one wait
	connections map[int64]store.ConnectionChange
	batches     []store.FinalizationChange
	pending     *[]types.Value
}

// arrival is a change and how many rotations were asked for before it. A change
// need not move the store's clock, so the clock does not tell whether it was
// made before a checkpoint or right after it.
type arrival struct {
	*store.Change
	cuts int64
}

// New starts recording s, which must not have changed since it was loaded.
// Nothing is written before the first Rotate. requestCheckpoint must not block.
func New(s *store.Store, databasePath string, options config.CommitLogOptions, requestCheckpoint func()) (*Log, error) {
	if !slices.Contains(sql.Drivers(), "sqlite") {
		return nil, errors.New("COMMIT_LOG = 1 needs SQLite, which this build does not have")
	}
	dir := Directory(databasePath, options)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make the commit log directory: %w", err)
	}
	numbers, err := listFiles(dir)
	if err != nil {
		return nil, err
	}
	l := &Log{
		store: s, dir: dir, run: rand.Text(), options: options, requestCheckpoint: requestCheckpoint, patience: missingChangeTimeout,
		ahead: make(map[uint64]uint64), wake: make(chan struct{}, 1), done: make(chan struct{}),
		connections: make(map[int64]store.ConnectionChange),
	}
	if len(numbers) != 0 {
		l.number = numbers[len(numbers)-1]
	}
	l.arrived.L = &l.mu
	l.ctx, l.stop = context.WithCancel(context.Background())
	l.complete = s.SetChangeRecorder(l.record)
	go l.write()
	go l.watch()
	return l, nil
}

func (l *Log) record(c *store.Change) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c.Steps != 0 {
		l.ahead[c.Clock-c.Steps] = c.Clock
		for {
			next, ok := l.ahead[l.complete]
			if !ok {
				break
			}
			delete(l.ahead, l.complete)
			l.complete = next
		}
		l.arrived.Broadcast()
	}
	if len(l.queue) == 0 {
		l.oldest = time.Now()
	}
	l.queue = append(l.queue, arrival{c, l.cuts})
}

// Close stops recording. What is not on disk yet is written first, unless the
// log has failed.
func (l *Log) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	l.mu.Unlock()
	l.stop()
	<-l.done
	// Not before the last group: a change made meanwhile would look missing.
	l.store.SetChangeRecorder(nil)
	return l.Err()
}

// Err returns why nothing is being saved, or nil.
func (l *Log) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failed
}

// Behind returns how long the oldest change not yet on disk has waited, or zero
// if every change is on disk.
func (l *Log) Behind() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	since := l.writing
	if since.IsZero() {
		if len(l.queue) == 0 {
			return 0
		}
		since = l.oldest
	}
	return max(time.Since(since), 1) // a coarse clock may not have moved
}

// Rotation is a new log file that starts at the moment of a checkpoint.
type Rotation struct {
	pin    *store.LogPin
	number int64
	ready  chan struct{} // closed when the file exists or cannot be made
	err    error
	bind   chan binding
}

type binding struct {
	checkpoint []byte
	anonymous  map[types.ObjID]types.ObjID
	done       chan error
}

// Rotate starts a new file at this moment. Call it while no task runs, before
// the checkpoint is captured; it does not wait for the disk.
func (l *Log) Rotate() (*Rotation, error) {
	r, err := l.cut()
	if err == nil {
		l.signal()
	}
	return r, err
}

func (l *Log) cut() (*Rotation, error) {
	pin, err := l.store.PinForLog(l.ctx)
	if err != nil {
		return nil, err
	}
	r := &Rotation{pin: pin, ready: make(chan struct{}), bind: make(chan binding)}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.rotation != nil {
		pin.Release()
		return nil, errClosed
	}
	l.rotation = r
	l.cuts++
	return r, nil
}

func (l *Log) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

// Bind says which checkpoint r starts at, and returns when that is on disk.
// Only then may the checkpoint replace the one before it.
func (l *Log) Bind(r *Rotation, checkpoint []byte, anonymous map[types.ObjID]types.ObjID) error {
	select {
	case <-r.ready:
	case <-l.done:
		return errClosed
	}
	if r.err != nil {
		return r.err
	}
	b := binding{checkpoint, anonymous, make(chan error, 1)}
	select {
	case r.bind <- b:
		return <-b.done
	case <-l.done:
		return errClosed
	}
}

// Published deletes the files before r, whose checkpoint has replaced theirs.
func (l *Log) Published(r *Rotation) error {
	l.mu.Lock()
	recovered := r.number > l.failedAt && l.failed != nil
	if r.number > l.failedAt {
		l.based, l.failed = true, nil
	}
	l.mu.Unlock()
	if recovered {
		slog.Info("the commit log has started again")
	}
	numbers, err := listFiles(l.dir)
	if err != nil {
		return err
	}
	for _, number := range numbers {
		if number < r.number {
			err = errors.Join(err, removeFile(filePath(l.dir, number)))
		}
	}
	return errors.Join(err, syncDirectory(l.dir))
}

// write is the writing goroutine.
func (l *Log) write() {
	defer close(l.done)
	ticker := time.NewTicker(l.options.Interval())
	defer ticker.Stop()
	var current *Rotation
	for closing := false; !closing; {
		var bind chan binding
		if current != nil {
			bind = current.bind
		}
		select {
		case b := <-bind:
			err := errors.New("the commit log failed after this checkpoint was taken")
			if l.file != nil {
				if err = l.file.bind(b.checkpoint, b.anonymous); err != nil {
					l.fail(fmt.Errorf("bind the commit log to its checkpoint: %w", err))
				}
			}
			b.done <- err
			continue
		case <-l.ctx.Done():
			closing = true
		case <-l.wake:
		case <-ticker.C:
		}
		l.mu.Lock()
		rotation := l.rotation
		l.rotation = nil
		l.mu.Unlock()
		if rotation != nil {
			l.group(rotation.pin)
			l.begun++
			current = rotation
			l.begin(rotation)
			rotation.pin.Release()
			close(rotation.ready)
			if !closing {
				continue
			}
		}
		l.next()
	}
	if l.file != nil {
		if err := l.file.close(); err != nil {
			l.fail(err)
		}
	}
}

// next writes what has changed since the last group.
func (l *Log) next() {
	l.mu.Lock()
	idle, failed, based := len(l.queue) == 0, l.failed, l.based
	l.mu.Unlock()
	if failed == nil && !based && l.file != nil && time.Since(l.began) > checkpointRetry {
		failed = errors.New("no checkpoint that starts the log has been published")
	}
	if failed != nil {
		if time.Since(l.asked) > checkpointRetry {
			l.ask()
			slog.Error("changes are not being saved between checkpoints; asking for a checkpoint to start again", slog.Any("err", failed))
		}
	}
	if idle || l.file == nil && failed == nil {
		return
	}
	// The last group is written after the log was told to stop.
	pin, err := l.store.PinForLog(context.Background())
	if err != nil {
		l.fail(err)
		return
	}
	defer pin.Release()
	l.mu.Lock()
	rotating := l.rotation != nil
	l.mu.Unlock()
	if rotating {
		return // pin may hold a later moment than the checkpoint; write comes back at once
	}
	l.group(pin)
	if l.written > l.options.CheckpointBytes() && time.Since(l.asked) > checkpointRetry {
		slog.Info("the commit log has reached its size limit; asking for a checkpoint", slog.Int64("bytes", l.written))
		l.ask()
	}
}

func (l *Log) ask() {
	l.asked = time.Now()
	l.requestCheckpoint()
}

// fail stops saving until the next Rotate. The file is not written again: after
// a failed sync its unsynced part may be lost although a later sync succeeds.
func (l *Log) fail(err error) {
	slog.Error("the commit log failed; changes are not saved until the next checkpoint", slog.Any("err", err))
	if l.file != nil {
		if closing := l.file.close(); closing != nil {
			slog.Warn("closing the commit log", slog.Any("err", closing))
		}
	}
	l.file, l.encoder = nil, nil
	l.last, l.sum = 0, nil
	l.mu.Lock()
	l.failed, l.based, l.failedAt = err, false, l.number
	l.writing = time.Time{}
	l.mu.Unlock()
	if time.Since(l.asked) > checkpointRetry {
		l.ask()
	}
}

// begin makes the file that starts at r.
func (l *Log) begin(r *Rotation) {
	l.number++
	head := fileHeader{number: l.number, run: l.run, after: l.last, sum: l.sum}
	if l.file != nil {
		head.follows = l.file.head.number
	}
	next, err := createFile(l.dir, head)
	if err != nil {
		r.err = fmt.Errorf("start a commit log file: %w", err)
		l.fail(r.err)
		return
	}
	if l.file != nil {
		if err := l.file.close(); err != nil {
			// All of it was synced.
			slog.Warn("closing the commit log file before", slog.Any("err", err))
		}
	}
	r.number = l.number
	l.file, l.written, l.whole, l.began = next, 0, true, time.Now()
	l.encoder = format.NewLogEncoder(r.pin.WaifDefinitions())
}

// take removes from the queue the changes up to the moment clock, once all of
// them have arrived.
func (l *Log) take(clock uint64) ([]*store.Change, time.Time, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.complete < clock {
		late := false
		timer := time.AfterFunc(l.patience, func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			late = true
			l.arrived.Broadcast()
		})
		defer timer.Stop()
		for l.complete < clock && !late {
			l.arrived.Wait()
		}
		if l.complete < clock {
			// Later changes are complete again after the missing one.
			missing := l.complete + 1
			l.complete = clock
			for from, to := range l.ahead {
				if from < clock {
					delete(l.ahead, from)
					l.complete = max(l.complete, to)
				}
			}
			for next, ok := l.ahead[l.complete]; ok; next, ok = l.ahead[l.complete] {
				delete(l.ahead, l.complete)
				l.complete = next
			}
			l.writing = time.Now() // until fail says why
			return l.dequeue(func(arrival) bool { return true }), time.Time{}, fmt.Errorf("change %d of the world was not recorded", missing)
		}
	}
	l.writing = l.oldest
	return l.dequeue(func(c arrival) bool { return c.Clock <= clock }), l.writing, nil
}

// dequeue removes the wanted changes from the queue, but none made after a
// rotation that has not begun. The caller holds l.mu.
func (l *Log) dequeue(wanted func(arrival) bool) []*store.Change {
	taken := make([]*store.Change, 0, len(l.queue))
	var left []arrival
	for _, c := range l.queue {
		if c.cuts <= l.begun && wanted(c) {
			taken = append(taken, c.Change)
		} else {
			left = append(left, c)
		}
	}
	l.queue = left
	if left != nil {
		l.oldest = time.Now()
	}
	return taken
}

// group writes the changes up to the moment pin holds. Without a file it only
// remembers what the first group of the next one has to repeat.
func (l *Log) group(pin *store.LogPin) {
	changes, since, err := l.take(pin.Clock())
	if err != nil {
		// The next file repeats the connections and the finalization queue.
		l.gather(&format.LogGroup{}, changes)
		l.fail(err)
		return
	}
	group := &format.LogGroup{Clock: pin.Clock(), Time: time.Now()}
	l.gather(group, changes)
	if l.file == nil || len(changes) == 0 {
		l.saved()
		return
	}
	if l.whole {
		group.Whole = true
		group.Pending = l.pending
		group.Finalizations = l.batches
		group.Connections = nil
		for _, conn := range l.connections {
			group.Connections = append(group.Connections, conn)
		}
	}
	text, err := l.encoder.Encode(group, pin)
	if err != nil {
		l.fail(fmt.Errorf("encode changes: %w", err))
		return
	}
	if err := l.file.append(group.Clock, group.Time, text); err != nil {
		l.fail(fmt.Errorf("write changes: %w", err))
		return
	}
	l.whole = false
	l.written += int64(len(text))
	l.last, l.sum = l.file.last, l.file.sum
	if behind := time.Since(since); behind > l.options.WarnBehind() {
		slog.Warn("the commit log fell behind", slog.Duration("behind", behind), slog.Int("bytes", len(text)))
	}
	l.saved()
}

// saved notes that everything taken from the queue is dealt with.
func (l *Log) saved() {
	l.mu.Lock()
	l.writing = time.Time{}
	l.mu.Unlock()
}

// watch warns while a group takes too long, which the writer cannot do itself.
func (l *Log) watch() {
	ticker := time.NewTicker(l.options.WarnBehind())
	defer ticker.Stop()
	var warned time.Time
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
		}
		if behind := l.Behind(); l.Err() == nil && behind > l.options.WarnBehind() && time.Since(warned) > warnEvery {
			warned = time.Now()
			slog.Warn("the commit log is behind; a crash now would lose what happened since", slog.Duration("behind", behind))
		}
	}
}

// forget takes a WAIF whose :recycle verb has run out of what is repeated.
func (l *Log) forget(waif types.Value) {
	without := func(values []types.Value) []types.Value {
		if !slices.ContainsFunc(values, waif.Identical) {
			return values
		}
		return slices.DeleteFunc(slices.Clone(values), waif.Identical)
	}
	if l.pending != nil {
		pending := without(*l.pending)
		l.pending = &pending
	}
	for i := range l.batches {
		l.batches[i].Waifs = without(l.batches[i].Waifs)
	}
}

// gather puts the last state of everything that changed in group, and keeps
// up with the connections and the finalization queue.
func (l *Log) gather(group *format.LogGroup, changes []*store.Change) {
	objects := make(map[types.ObjID]int)
	tasks := make(map[int64]int)
	waifs := types.NewWaifSet(nil)
	at := func(id int64) *format.LogTask {
		i, ok := tasks[id]
		if !ok {
			i = len(group.Tasks)
			tasks[id] = i
			group.Tasks = append(group.Tasks, format.LogTask{ID: id})
		}
		return &group.Tasks[i]
	}
	// Two changes to one thing are recorded in the order they were made.
	for _, c := range changes {
		for _, object := range c.Objects {
			if i, ok := objects[object.ID]; ok {
				group.Objects[i] = object
				continue
			}
			objects[object.ID] = len(group.Objects)
			group.Objects = append(group.Objects, object)
		}
		for _, waif := range c.Waifs {
			waifs.Add(waif.Value)
		}
		if c.MaxObject != nil {
			group.MaxObject = c.MaxObject
		}
		for _, row := range c.Tasks {
			switch row.Status {
			case store.TaskRowFinished, store.TaskRowKilled:
				*at(row.ID) = format.LogTask{ID: row.ID, Gone: true}
			case store.TaskRowQueued:
				t := at(row.ID)
				t.Resumed, t.Wake = true, row.Value
			}
		}
		for _, state := range c.States {
			if slices.ContainsFunc(c.Tasks, func(row store.PublishedTaskRow) bool {
				return row.ID == state.ID && row.Status == store.TaskRowKilled
			}) {
				continue // forked and killed by one slice
			}
			saved := state.Saved.(SavedTask)
			*at(state.ID) = format.LogTask{ID: state.ID, State: saved.Snapshot, Order: saved.Order}
		}
		if c.Pending != nil {
			group.Pending, l.pending = c.Pending, c.Pending
		}
		for _, waif := range c.Recycled {
			group.Recycled = append(group.Recycled, waif)
			l.forget(waif)
		}
		if f := c.Finalization; f != nil {
			group.Finalizations = append(group.Finalizations, *f)
			if f.Settled {
				l.batches = slices.DeleteFunc(l.batches, func(b store.FinalizationChange) bool { return b.Batch <= f.Batch })
			} else {
				l.batches = append(l.batches, *f)
			}
		}
		if conn := c.Connection; conn != nil {
			group.Connections = append(group.Connections, *conn)
			if conn.Closed {
				delete(l.connections, conn.ID)
			} else {
				l.connections[conn.ID] = *conn
			}
		}
	}
	group.Waifs = waifs.Values
	// A row can change without a state worth a record, as when a command starts.
	group.Tasks = slices.DeleteFunc(group.Tasks, func(t format.LogTask) bool { return t.State == nil && !t.Gone && !t.Resumed })
}
