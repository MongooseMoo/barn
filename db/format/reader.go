package format

import (
	"bufio"
	"errors"
	"fmt"
	"github.com/MongooseMoo/barn/compiler"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
)

// Database represents a loaded MOO database
type Database struct {
	// DeclaredPrograms is the input dump's verb-program section count, including
	// empty programs. It permits coverage audits against loaded HasProgram verbs.
	DeclaredPrograms     int
	Version              int
	Objects              map[types.ObjID]*store.ObjectBuilder
	AnonymousObjs        []*store.ObjectBuilder
	Players              []types.ObjID
	RecycledObjs         []types.ObjID
	PendingFinalizations []types.Value
	QueuedTasks          []*QueuedTask
	SuspendedTasks       []*SuspendedTask
	ActiveConnections    []ActiveConnection
	startupRepairLogs    []string

	// savedWaifs tracks definitions for reference resolution and registration
	// in each Store constructed from this Database.
	// Index corresponds to the WAIF save index in the database file.
	savedWaifs []waifLoadData

	// scannedWaifs holds WAIFs made before this Database parses them, by index
	// in the file, and waifBase is the file index of savedWaifs[0]. Both are
	// set only for a run of objects parsed apart from the rest (readRun).
	scannedWaifs []types.Value
	waifBase     int

	// loadedStrings shares equal strings. It lives only for the parse.
	loadedStrings *loadedStringPool

	// open holds the collections around the value being read, outermost first.
	open []openValue

	// loadedSlots collects the property slots of the object being read. Each
	// object's builder copies what it keeps, so one serves the whole parse.
	loadedSlots store.LoadedSlots

	// loadedAnonymous indexes anonymous builders by their saved IDs while
	// attaching verb programs, without putting them in the numbered object map.
	loadedAnonymous map[types.ObjID]*store.ObjectBuilder

	// log is set while a commit log is applied to this Database.
	log *logReplay

	// propPool interns the shared property bases of the loaded objects. The
	// store keeps it so objects created later share the same bases.
	propPool *store.PropSharePool
}

// loadedStrBytes returns the string value for text, reusing the value made for
// an earlier equal string in this load. A loaded string value is never
// modified, so sharing it is not observable.
func (database *Database) loadedStrBytes(text []byte) types.Value {
	if database.loadedStrings == nil {
		database.loadedStrings = newLoadedStringPool()
	}
	return database.loadedStrings.value(text)
}

// waifLoadData holds a WAIF and its raw indexed properties during loading.
// After all objects are loaded, property names are resolved from the class ancestry.
type waifLoadData struct {
	waif         types.Value
	propsByIndex map[int]types.Value
}

// orderPlayers gives each player its place in the file's list of players.
// Players the list leaves out follow in number order.
func (database *Database) orderPlayers() {
	place := 0
	unplaced := make(map[types.ObjID]*store.ObjectBuilder)
	for id, b := range database.Objects {
		if b != nil && b.Flags().Has(store.FlagUser) {
			unplaced[id] = b
		}
	}
	order := func(ids []types.ObjID) {
		for _, id := range ids {
			if b := unplaced[id]; b != nil {
				delete(unplaced, id)
				place++
				b.SetPlayerOrder(place)
			}
		}
	}
	order(database.Players)
	order(slices.Sorted(maps.Keys(unplaced)))
}

// NewStoreFromDatabase creates a Store from a loaded database.
func (database *Database) NewStoreFromDatabase() (*store.Store, error) {
	if database.Version < compiler.CurrentLanguageVersion {
		for _, b := range database.Objects {
			b.SetLoadedLanguageVersion(database.Version)
		}
		for _, b := range database.AnonymousObjs {
			b.SetLoadedLanguageVersion(database.Version)
		}
	}
	database.orderPlayers()
	s := store.NewStore()
	if err := s.AddLoaded(slices.Collect(maps.Values(database.Objects))); err != nil {
		return nil, err
	}
	for _, id := range database.RecycledObjs {
		s.AddRecycledSlot(id)
	}
	// Nothing reads the store yet, so the loaded objects' slots can be moved
	// onto shared bases in place.
	s.ShareLoadedPropertySlots(database.propPool)
	// Ingest anonymous objects out-of-band. They are kept separate from the
	// regular numbered object space (never in the objects map, never at a regular
	// numeric id) and are assigned above-max serialization ids only at dump time,
	// matching ToastStunt's anonymous-object model.
	for _, b := range database.AnonymousObjs {
		if err := s.AddAnonymous(b.Build()); err != nil {
			return nil, fmt.Errorf("add loaded anonymous object #%d: %w", b.ID(), err)
		}
	}
	s.SetPendingFinalizations(database.PendingFinalizations)
	// WAIF definitions are shared by every reference restored by the reader.
	// Register each definition once so waif_stats() includes live loaded WAIFs.
	for _, loaded := range database.savedWaifs {
		s.RegisterWaif(loaded.waif.Class(), loaded.waif)
	}
	return s, nil
}

// QueuedTask represents a task waiting to run
type QueuedTask struct {
	ID        int64
	StartTime int64
	This      types.ObjID
	// ThisValue is the activation's typed receiver (Toast's a->_this): an
	// object, anonymous object, WAIF or primitive value. Files older than
	// DBV_This store none, and it is the object This, as Toast reads them.
	ThisValue  types.Value
	Player     types.ObjID
	Programmer types.ObjID
	VerbLoc    types.ObjID
	Verb       string
	// StoredVerb is the activation's verbname line: the verb's stored names.
	StoredVerb string
	Variables  map[string]types.Value
	Code       []string
	// FirstLine is the header's first line number: the verb line on which
	// the fork body in Code began.
	FirstLine int
	// Debug is the debug flag the loaded fork runs with: whether the last
	// number on its activation line is nonzero. Toast and Barn write the
	// definer's type code there, so it is true for a file either wrote.
	Debug bool
}

// SuspendedTask represents a suspended task
type SuspendedTask struct {
	Snapshot task.Snapshot
}

// ActiveConnection is a player/listener pair saved at checkpoint time.
type ActiveConnection struct {
	Player   types.ObjID
	Listener types.ObjID
}

// ErrCheckpointRecoveryPending reports a checkpoint publication an older Barn
// was interrupted in, which a read-only load will not finish.
var ErrCheckpointRecoveryPending = errors.New("checkpoint publication journal present; start the server on this database to recover it")

// LoadDatabase reads a MOO database from file, first finishing any publication
// at path that an older Barn was interrupted in.
func LoadDatabase(path string) (*Database, error) {
	return loadDatabase(path, true)
}

// LoadDatabaseReadOnly reads a MOO database without changing any file. It
// refuses a database with a pending publication journal instead of recovering.
func LoadDatabaseReadOnly(path string) (*Database, error) {
	return loadDatabase(path, false)
}

func loadDatabase(path string, finishPublication bool) (*Database, error) {
	database, err := readSharedCheckpoint(path)
	if finishPublication && errors.Is(err, ErrCheckpointRecoveryPending) {
		release, lockErr := lockCheckpointWriter(path)
		if lockErr != nil {
			return nil, lockErr
		}
		defer release()
		if err := recoverPublication(path, checkpointIO{rename: renameCheckpointFile, syncDirectory: syncParentDirectory}); err != nil {
			return nil, err
		}
		database, err = readCheckpointDatabase(path, false)
	}
	if err != nil {
		return nil, err
	}
	for _, msg := range database.startupRepairLogs {
		slog.Warn(msg, slog.String("src", "startup_repair"))
	}
	return database, nil
}

func readSharedCheckpoint(path string) (*Database, error) {
	releasePath, err := lockCheckpointPath(path)
	if err != nil {
		return nil, err
	}
	defer releasePath()
	releaseFile, err := openCheckpointFileLock(path, false)
	if err != nil {
		return nil, err
	}
	if releaseFile == nil {
		database, readErr := readCheckpointDatabase(path, true)
		// A writer may create the persistent lock during the first read.
		// If so, discard that result and reload under the shared lock.
		releaseFile, err = openCheckpointFileLock(path, false)
		if err != nil {
			return nil, err
		}
		if releaseFile == nil {
			return database, readErr
		}
	}
	defer releaseFile()
	return readCheckpointDatabase(path, true)
}

func readCheckpointDatabase(path string, readOnly bool) (*Database, error) {
	if readOnly {
		_, err := os.Lstat(path + checkpointJournalSuffix)
		if err == nil {
			return nil, fmt.Errorf("%s: %w", path+checkpointJournalSuffix, ErrCheckpointRecoveryPending)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s: %w", path+checkpointJournalSuffix, err)
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	defer f.Close()

	reader := bufio.NewReaderSize(f, checkpointBufferSize)
	return parseDatabase(reader)
}

// HeaderVersion returns the format version a database's first line names, and
// whether the reader loads that version. It matches the complete line so
// numeric prefixes cannot select a format.
func HeaderVersion(header string) (int, bool) {
	switch header {
	case "** LambdaMOO Database, Format Version 4 **":
		return 4, true
	case "** LambdaMOO Database, Format Version 5 **":
		return 5, true
	case "** LambdaMOO Database, Format Version 17 **":
		return 17, true
	}
	return 0, false
}

// parseDatabase parses database from reader
func parseDatabase(r *bufio.Reader) (*Database, error) {
	database := &Database{
		Objects:       make(map[types.ObjID]*store.ObjectBuilder),
		loadedStrings: newLoadedStringPool(),
	}

	// Read header
	header, err := r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}
	header = strings.TrimSpace(header)
	version, ok := HeaderVersion(header)
	if !ok {
		return nil, fmt.Errorf("unsupported database format: %s", header)
	}
	database.Version = version

	// Version-specific parsing
	switch database.Version {
	case 4:
		database, err = database.parseV4(r)
	case 5:
		database, err = database.parseV5(r)
	default:
		database, err = database.parseV17(r)
	}
	if err != nil {
		return nil, err
	}
	database.loadedStrings = nil
	database.loadedSlots = store.LoadedSlots{}
	database.loadedAnonymous = nil
	database.repairStartupIssues()
	// Name positional slots from the repaired hierarchy, the one the store
	// and every later checkpoint walk. Naming them first from the file's
	// parents, which repair may clear and rebuild in another order, moved
	// values between slots on the next round trip.
	database.resolvePropertyNames()
	database.resolveWaifProperties()
	return database, nil
}

func (database *Database) recordStartupRepair(msg string) {
	database.startupRepairLogs = append(database.startupRepairLogs, msg)
}
