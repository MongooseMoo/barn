package format

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/parallel"
	"github.com/MongooseMoo/barn/preposition"
	"github.com/MongooseMoo/barn/types"
)

// readPlayers reads the player list shared by all supported database versions.
func (database *Database) readPlayers(r *bufio.Reader) error {
	// Format: nplayers, player[0], player[1], ...
	count, err := readInt(r)
	if err != nil {
		return err
	}

	if count < 0 {
		return fmt.Errorf("invalid player count %d", count)
	}
	database.Players = make([]types.ObjID, 0, min(count, maxTrustedCount))
	for i := 0; i < count; i++ {
		objID, err := readObjID(r)
		if err != nil {
			return err
		}
		database.Players = append(database.Players, objID)
	}
	return nil
}

// readNum reads a number as Toast's dbio_read_num does: of a damaged line it
// takes the leading number, or 0, and logs it.
func readNum(r *bufio.Reader) (int64, error) {
	line, err := readLineBytes(r)
	if err != nil {
		return 0, err
	}
	n, _ := leadingNumber(bytes.TrimSpace(line))
	return n, nil
}

// readInt reads a count, or another number the rest of the file depends on. It
// too takes a leading number, but a line without one is an error.
func readInt(r *bufio.Reader) (int, error) {
	line, err := readLineBytes(r)
	if err != nil {
		return 0, err
	}
	n, err := leadingNumber(bytes.TrimSpace(line))
	if err != nil {
		return 0, fmt.Errorf("parse int: %w", err)
	}
	return int(n), nil
}

// leadingNumber returns the number text starts with, as strtoll does, and logs
// text that holds anything else. A number out of range becomes the nearest in
// range. Without a number it returns 0 and Atoi's error.
func leadingNumber(text []byte) (int64, error) {
	n, err := strconv.Atoi(string(text))
	if err == nil || errors.Is(err, strconv.ErrRange) {
		return int64(n), nil
	}
	warnBadNumber("DBIO_READ_NUM", text)
	end := 0
	if len(text) > 0 && (text[0] == '-' || text[0] == '+') {
		end++
	}
	for end < len(text) && '0' <= text[end] && text[end] <= '9' {
		end++
	}
	leading, leadingErr := strconv.Atoi(string(text[:end]))
	if leadingErr == nil || errors.Is(leadingErr, strconv.ErrRange) {
		return int64(leading), nil
	}
	return 0, err
}

// warnBadNumber logs a line that is not a number, as Toast does.
func warnBadNumber(reader string, line []byte) {
	slog.Warn(fmt.Sprintf("%s: Bad number: %q", reader, line), slog.String("src", "startup_repair"))
}

// readObjID reads an object ID (#N format or just N)
func readObjID(r *bufio.Reader) (types.ObjID, error) {
	line, err := readLineBytes(r)
	if err != nil {
		return 0, err
	}
	n, _ := leadingNumber(bytes.TrimPrefix(bytes.TrimSpace(line), []byte("#")))
	return types.ObjID(n), nil
}

// readLineBytes returns the next line, delimiter included, as ReadString does
// but without allocating when the line fits the reader's buffer. The bytes are
// valid only until the next read from r. Most lines of a database are short
// numbers, which the caller parses and drops.
func readLineBytes(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return line, err
	}
	// A line longer than the buffer: keep what was read and finish it.
	long := bytes.Clone(line)
	for err == bufio.ErrBufferFull {
		line, err = r.ReadSlice('\n')
		long = append(long, line...)
	}
	return long, err
}

// readLine returns a line without the newline, accepting a nonempty final line
// without a delimiter. Once no bytes remain, preserve EOF for required readers.
func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil && (err != io.EOF || len(line) == 0) {
		return "", err
	}
	return strings.TrimRight(line, "\n\r"), nil
}

// readDBString reads one string line: an object name or a property
// definition name. Like Toast's dbio_read_string (db_io.cc), it removes only
// the terminating newline and keeps every other byte, including leading and
// trailing spaces and a trailing carriage return, so the writer's
// name-plus-newline line reads back as the same name.
func readDBString(r *bufio.Reader) (string, error) {
	name, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(name, "\n"), nil
}

func argSpecFromCode(spec int) string {
	switch spec {
	case 0:
		return "none"
	case 1:
		return "any"
	case 2:
		return "this"
	default:
		return "none"
	}
}

func argSpecToCode(spec string) int {
	switch spec {
	case "none":
		return 0
	case "any":
		return 1
	case "this":
		return 2
	default:
		return 0
	}
}

func prepFromCode(prep int) string {
	if value, ok := preposition.FromCode(prep); ok {
		if canonical, ok := value.Canonical(); ok {
			return canonical
		}
	}
	return "none"
}

func prepToCode(prep string) int {
	if value, ok := preposition.Parse(prep); ok {
		if code, ok := value.Code(); ok {
			return code
		}
	}
	return -1
}

// resolvePropertyNames resolves inherited property names after all objects are loaded.
// MOO databases store property values in order: first propDefsCount have names,
// the rest inherit names from ancestors in depth-first order.
//
// Each object's slots were read by position. Resolution reads only what does
// not change while it runs (every object's own definitions and parents), so
// objects are resolved in any order, on several processors, and each object's
// table is built once, already shared.
func (database *Database) resolvePropertyNames() {
	database.propPool = store.NewPropSharePool()
	objects := make([]*store.ObjectBuilder, 0, len(database.Objects)+len(database.AnonymousObjs))
	for _, obj := range database.Objects {
		if obj != nil {
			objects = append(objects, obj)
		}
	}
	for _, obj := range database.AnonymousObjs {
		if obj != nil {
			objects = append(objects, obj)
		}
	}

	// layoutAt[i] is where in named the object is that objects[i] shares its
	// slot names with.
	sources := slotNameSources{database: database, source: make(map[*store.ObjectBuilder]*store.ObjectBuilder, len(objects))}
	layoutAt := make([]int, len(objects))
	position := make(map[*store.ObjectBuilder]int)
	var named []*store.ObjectBuilder
	for i, obj := range objects {
		source := sources.of(obj)
		at, ok := position[source]
		if !ok {
			at = len(named)
			position[source] = at
			named = append(named, source)
		}
		layoutAt[i] = at
	}

	layouts := make([]*store.SlotLayout, len(named))
	parallel.Each(len(named), func() func(int) {
		pool := database.propPool.Fork()
		return func(i int) { layouts[i] = pool.Layout(distinctSlotNames(database.slotNames(named[i]))) }
	})
	parallel.Each(len(objects), func() func(int) {
		pool := database.propPool.Fork()
		return func(i int) { objects[i].ResolveLoadedSlots(layouts[layoutAt[i]], pool) }
	})
}

// slotNameSources finds, for each loaded object, the object whose slot names
// it has.
type slotNameSources struct {
	database *Database
	source   map[*store.ObjectBuilder]*store.ObjectBuilder
}

// of returns the object whose slot names obj has. An object that defines no
// properties and has one parent has exactly its parent's names when it has as
// many slots; most objects are such instances. Others have their own.
func (s *slotNameSources) of(obj *store.ObjectBuilder) *store.ObjectBuilder {
	if source, ok := s.source[obj]; ok {
		return source
	}
	source := obj
	s.source[obj] = obj // where a loop of parents ends
	if parents := obj.Parents(); obj.PropDefsCount() == 0 && len(parents) == 1 {
		if parent := s.database.ancestor(parents[0]); parent != nil && parent.LoadedSlotCount() == obj.LoadedSlotCount() {
			source = s.of(parent)
		}
	}
	s.source[obj] = source
	return source
}

// distinctSlotNames gives each slot whose name repeats an earlier slot's
// (case-insensitively) the name the store keeps a shadowed slot under. Two
// ancestors can define one name, and an object and its ancestor can in a
// damaged database. The earlier slot is the one lookups find (Toast
// db_properties.cc db_find_property); the others keep their values.
func distinctSlotNames(names []string) []string {
	seen := make(map[string]int, len(names))
	var distinct []string
	for i, name := range names {
		key := store.PropertyNameKey(name)
		rank := seen[key]
		seen[key]++
		if rank == 0 {
			continue
		}
		if distinct == nil {
			distinct = slices.Clone(names)
		}
		distinct[i] = store.ShadowedSlotName(name, rank)
	}
	if distinct == nil {
		return names
	}
	return distinct
}

// slotNames returns the name of each of obj's positional slots: its ancestry's
// definitions in order, cut to the number of slots it was loaded with, and
// padded with placeholders if the ancestry defines fewer.
func (database *Database) slotNames(obj *store.ObjectBuilder) []string {
	names := database.rawPropertyNames(obj)
	count := obj.LoadedSlotCount()
	if len(names) > count {
		return names[:count]
	}
	for i := len(names); i < count; i++ {
		names = append(names, inheritedSlotPlaceholder(i))
	}
	return names
}

// rawPropertyNames builds an ordered list of all property names for an object
// by walking up the parent chain and collecting raw propdefs.
// Raw object state stores local propdefs in the first PropDefsCount entries.
func (database *Database) rawPropertyNames(obj *store.ObjectBuilder) []string {
	return propertyNamesSelfFirst(obj, database.ancestor)
}

// ancestor returns the object a parent id names during name resolution, the
// way the loaded store resolves it (store.Store.parentObjectLocked, which also
// names the slots a checkpoint writes): a valid numbered object only. Parents
// are never anonymous (Toast db_file.cc links an anonymous object only to
// valid numbered parents), so an anonymous object loaded under the same id is
// not an ancestor. Naming slots from it would put its definitions first on
// load while the next checkpoint writes the slots in the store's order,
// moving values between slots on every round trip.
func (database *Database) ancestor(id types.ObjID) *store.ObjectBuilder {
	if obj := database.Objects[id]; validLoadedObject(obj) {
		return obj
	}
	return nil
}

func validLoadedObject(obj *store.ObjectBuilder) bool {
	return obj != nil && !obj.Recycled() && !obj.Flags().Has(store.FlagInvalid)
}

func propertyNamesSelfFirst(obj *store.ObjectBuilder, parent func(types.ObjID) *store.ObjectBuilder) []string {
	var names []string
	visited := make(map[types.ObjID]bool)
	propertyNamesSelfFirstRecursive(obj, parent, &names, visited)
	return names
}

func propertyNamesSelfFirstRecursive(obj *store.ObjectBuilder, parent func(types.ObjID) *store.ObjectBuilder, names *[]string, visited map[types.ObjID]bool) {
	if obj == nil || visited[obj.ID()] {
		return
	}
	visited[obj.ID()] = true

	order := obj.PropOrder()
	localCount := obj.PropDefsCount()
	if localCount > len(order) {
		localCount = len(order)
	}
	for i := 0; i < localCount; i++ {
		*names = append(*names, order[i])
	}

	for _, parentID := range obj.Parents() {
		propertyNamesSelfFirstRecursive(parent(parentID), parent, names, visited)
	}
}

// resolveWaifProperties maps raw property indices to names for all loaded WAIFs.
func (database *Database) resolveWaifProperties() {
	type classLayout struct {
		names  []string
		layout *types.WaifLayout
	}
	layouts := make(map[types.ObjID]classLayout)
	for i, wd := range database.savedWaifs {
		// Retain the definition for Store registration; only the indexed
		// property scratch map is loading-only. wd keeps it for this pass.
		database.savedWaifs[i].propsByIndex = nil
		classObj := database.Objects[wd.waif.Class()]
		if classObj == nil {
			continue
		}

		// Collect ":" prefixed property names from the class ancestry.
		// These form the WAIF propdef list; index N in the DB maps to entry N.
		class, ok := layouts[classObj.ID()]
		if !ok {
			class.names = database.collectWaifPropNames(classObj)
			class.layout = types.NewWaifLayout(class.names)
			layouts[classObj.ID()] = class
		}
		// The WAIF is up to date with its class as saved. A definition deleted
		// and added again before the WAIF is used must still drop its value,
		// and first readers must not publish a change to bind loaded slots.
		wd.waif.SetLoadedWaifLayout(class.layout)

		for idx, val := range wd.propsByIndex {
			if idx < len(class.names) {
				// Strip the ":" prefix for storage in WaifValue; values are keyed
				// by the canonical (case-folded) property key.
				name := store.PropertyNameKey(strings.TrimPrefix(class.names[idx], ":"))
				if slices.ContainsFunc(class.names[:idx], func(earlier string) bool { return types.EqualFoldASCII(earlier, class.names[idx]) }) {
					// An earlier definition has the name, and reads find its
					// value (Toast waif.cc find_propval_offset).
					continue
				}
				wd.waif.SetProperty(name, val)
			}
		}
	}
}

// collectWaifPropNames returns an ordered list of ":" prefixed property names
// from an object's ancestry. This matches Toast's waif_propdefs construction.
func (database *Database) collectWaifPropNames(obj *store.ObjectBuilder) []string {
	allNames := database.slotNames(obj)
	var waifNames []string
	for _, name := range allNames {
		if strings.HasPrefix(name, ":") {
			waifNames = append(waifNames, name)
		}
	}
	return waifNames
}
