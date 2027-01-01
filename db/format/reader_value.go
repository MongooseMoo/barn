package format

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/types"
)

// maxTrustedCount bounds initial allocations based only on an on-disk count.
// Successfully decoded items may grow collections and record sections past it.
const maxTrustedCount = 4096

// maxCheckpointNesting bounds the recursion over nested values. Go kills the
// server when a stack passes 1 GB; past this limit only the save fails. A list
// counts one level, a map two and a WAIF three, as their frames need, which
// leaves room for the deepest value max_list_value_bytes and
// max_map_value_bytes allow by default: about 2 million lists or 0.9 million
// maps. ToastStunt's stack ends near 50000.
const maxCheckpointNesting = 3_000_000

// maxBuiltinNesting bounds the recursion over the builtins call_function()
// was suspended in.
const maxBuiltinNesting = 100_000

// Every empty list and every empty map read from a database is one shared
// value. List and map values are never modified, so sharing is not observable.
var (
	loadedEmptyList = types.NewEmptyList()
	loadedEmptyMap  = types.NewEmptyMap()
)

// openValue is a LIST, MAP or WAIF whose contents are still being read.
type openValue struct {
	typeCode int
	// count is how many values a LIST or MAP holds (a pair is two), and read
	// how many of them have been read. first is a list's first value or the
	// key of the pair being read.
	count, read int
	first       types.Value
	second      types.Value // of a list of two, which needs no slice
	values      []types.Value
	pairs       [][2]types.Value
	// A WAIF's index in savedWaifs, its properties so far, and the index of
	// the one being read.
	waifIndex  int
	properties map[int]types.Value
	property   int
}

// readValue reads a MOO value from database format
func (database *Database) readValue(r *bufio.Reader) (types.Value, error) {
	typeCode, err := readNum(r)
	if err != nil {
		return types.None, err
	}
	return database.readValueAfterType(r, int(typeCode))
}

// readValueAfterType reads a value whose type code is already read. It keeps
// the collections it is inside in database.open instead of recursing, so a
// value may nest as deeply as the file says.
func (database *Database) readValueAfterType(r *bufio.Reader, typeCode int) (types.Value, error) {
	outside := len(database.open)
	value, opened, err := database.readValueStart(r, typeCode)
	if err != nil || !opened {
		return value, err
	}
	for {
		top := &database.open[len(database.open)-1]
		number, err := readNum(r)
		if err != nil {
			return types.None, top.wrap(err)
		}
		// In a WAIF the number is a property's index, or -1 after the last one.
		finished := top.typeCode == TypeWaif && number < 0
		if finished {
			if value, err = database.closeWaif(r, top); err != nil {
				return types.None, err
			}
		} else {
			if top.typeCode == TypeWaif {
				top.property = int(number)
				if number, err = readNum(r); err != nil {
					return types.None, err
				}
			}
			if value, opened, err = database.readValueStart(r, int(number)); err != nil {
				return types.None, top.wrap(err)
			}
			if opened {
				continue
			}
			finished = top.add(value)
			if finished {
				value = top.collection()
			}
		}
		// Give a finished collection to the one around it, which may finish
		// that one too.
		for finished {
			*top = openValue{}
			database.open = database.open[:len(database.open)-1]
			if len(database.open) == outside {
				return value, nil
			}
			top = &database.open[len(database.open)-1]
			if finished = top.add(value); finished {
				value = top.collection()
			}
		}
	}
}

// add adds the next value of o and reports whether it was the last one. Only
// its terminator ends a WAIF.
func (o *openValue) add(value types.Value) bool {
	switch {
	case o.typeCode == TypeWaif:
		o.properties[o.property] = value
		return false
	case o.typeCode == TypeMap && o.read%2 == 0:
		o.first = value
	case o.typeCode == TypeMap:
		o.pairs = append(o.pairs, [2]types.Value{o.first, value})
	case o.values != nil:
		o.values = append(o.values, value)
	case o.read == 0:
		o.first = value
	case o.count == 2:
		o.second = value
	default:
		// Do not trust the on-disk count as an allocation size beyond a small
		// bound. Building a longer result incrementally lets truncated or
		// corrupt input fail while reading an element instead of attempting an
		// attacker-controlled allocation.
		o.values = append(make([]types.Value, 0, min(o.count, maxTrustedCount)), o.first, value)
	}
	o.read++
	return o.read == o.count
}

// collection returns the finished LIST or MAP.
func (o *openValue) collection() types.Value {
	switch {
	case o.typeCode == TypeMap:
		return types.NewMap(o.pairs)
	case o.count == 1:
		return types.NewSingletonList(o.first)
	case o.count == 2:
		return types.NewList2(o.first, o.second)
	}
	// A loaded list is never appended to in place, so capacity left over
	// from growing it would stay allocated and unused.
	if len(o.values) < cap(o.values) {
		return types.NewList(append(make([]types.Value, 0, len(o.values)), o.values...))
	}
	return types.NewList(o.values)
}

// wrap says which value of o an error is about.
func (o *openValue) wrap(err error) error {
	switch {
	case o.typeCode == TypeList:
		return fmt.Errorf("read list element %d of %d: %w", o.read, o.count, err)
	case o.typeCode == TypeMap && o.read%2 == 0:
		return fmt.Errorf("read map pair %d of %d key: %w", o.read/2, o.count/2, err)
	case o.typeCode == TypeMap:
		return fmt.Errorf("read map pair %d of %d value: %w", o.read/2, o.count/2, err)
	}
	return err
}

// readValueStart reads what follows a type code: a whole value, or the start
// of a collection with contents, which it puts at the end of database.open.
func (database *Database) readValueStart(r *bufio.Reader, typeCode int) (_ types.Value, opened bool, _ error) {
	for typeCode == typeIter {
		// Toast takes the value that follows in its place.
		next, err := readNum(r)
		if err != nil {
			return types.None, false, err
		}
		typeCode = int(next)
	}
	switch typeCode {
	case TypeInt:
		n, err := readNum(r)
		return types.NewInt(n), false, err

	case TypeObj:
		objID, err := readObjID(r)
		return types.NewObj(objID), false, err

	case TypeStr:
		line, err := readLineBytes(r)
		if err != nil {
			return types.None, false, err
		}
		return database.loadedStrBytes(bytes.TrimSuffix(line, []byte{'\n'})), false, nil

	case TypeErr:
		// Toast writes the whole 64-bit number of its value union but only
		// ever assigns and reads the 32-bit error code in it, so the upper
		// half of the stored number is leftover memory.
		code, err := readNum(r)
		return types.NewErr(types.ErrorCode(int32(code))), false, err

	case TypeList:
		count, err := readInt(r)
		if err != nil {
			return types.None, false, err
		}
		if count < 0 {
			return types.None, false, fmt.Errorf("invalid list count %d", count)
		}
		if count == 0 {
			return loadedEmptyList, false, nil
		}
		database.open = append(database.open, openValue{typeCode: TypeList, count: count})
		return types.None, true, nil

	case TypeClear:
		return types.None, false, nil // Clear property marker

	case TypeNone:
		return types.Unbound, false, nil // Native uninitialized runtime variable; distinct from INT zero and CLEAR.

	case TypeCatch, TypeFinally: // stack markers
		n, err := readNum(r)
		return types.NewInt(n), false, err

	case TypeFloat:
		line, err := readLineBytes(r)
		if err != nil {
			return types.None, false, err
		}
		return types.NewFloat(parseCheckpointFloat(bytes.TrimSpace(line))), false, nil

	case TypeMap:
		count, err := readInt(r)
		if err != nil {
			return types.None, false, err
		}
		if count < 0 {
			return types.None, false, fmt.Errorf("invalid map count %d", count)
		}
		if count == 0 {
			return loadedEmptyMap, false, nil
		}
		// As with lists, trust the file's count only up to a small bound and
		// grow past it as successfully decoded pairs arrive.
		database.open = append(database.open, openValue{
			typeCode: TypeMap,
			count:    2 * min(count, math.MaxInt/2),
			pairs:    make([][2]types.Value, 0, min(count, maxTrustedCount)),
		})
		return types.None, true, nil

	case TypeAnon:
		// The saved id is the object's serialization id in this file only.
		objID, err := readNum(r)
		if err != nil {
			return types.None, false, err
		}
		return database.anonymousValue(types.ObjID(objID)), false, nil

	case TypeWaif:
		if database.log != nil {
			waif, err := database.log.readWaif(r)
			return waif, false, err
		}
		return database.readWaifStart(r)

	case TypeBool:
		n, err := readNum(r)
		return types.NewBool(n != 0), false, err
	}
	// Toast reads nothing more and takes the value for 0.
	slog.Warn(fmt.Sprintf("DBIO_READ_VAR: Unknown type (%d)", typeCode), slog.String("src", "startup_repair"))
	return types.NewInt(0), false, nil
}

// readWaifStart reads a WAIF reference, or a WAIF's creation up to its
// properties. WAIFs are saved as references ('r') or creations ('c').
// Format: "{marker} {index}\n" where marker is 'r' or 'c'.
func (database *Database) readWaifStart(r *bufio.Reader) (_ types.Value, opened bool, _ error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return types.None, false, err
	}
	line = strings.TrimSpace(line)
	if len(line) < 1 {
		return types.None, false, fmt.Errorf("empty WAIF marker")
	}
	switch line[0] {
	case 'r':
		// Reference to previously saved WAIF.
		// Read the "." terminator line.
		if err := readWAIFTerminator(r); err != nil {
			return types.None, false, err
		}
		// Parse index from marker line: "r {index}"
		refIdx, err := strconv.Atoi(strings.TrimSpace(line[1:]))
		if err != nil {
			return types.None, false, fmt.Errorf("parse WAIF ref index: %w", err)
		}
		if have := database.waifBase + len(database.savedWaifs); refIdx < 0 || refIdx >= have {
			return types.None, false, fmt.Errorf("WAIF ref index %d out of range (have %d)", refIdx, have)
		}
		if refIdx < len(database.scannedWaifs) {
			return database.scannedWaifs[refIdx], false, nil
		}
		return database.savedWaifs[refIdx].waif, false, nil

	case 'c':
		indexText, ok := strings.CutPrefix(line, "c ")
		if !ok {
			return types.None, false, fmt.Errorf("invalid WAIF creation marker")
		}
		wIdx := len(database.savedWaifs)
		index, err := strconv.Atoi(strings.TrimSpace(indexText))
		if err != nil {
			return types.None, false, fmt.Errorf("parse WAIF creation index: %w", err)
		}
		fileIdx := database.waifBase + wIdx
		if index != fileIdx {
			return types.None, false, fmt.Errorf("WAIF creation index %d, want %d", index, fileIdx)
		}
		class, err := readObjID(r)
		if err != nil {
			return types.None, false, err
		}
		owner, err := readObjID(r)
		if err != nil {
			return types.None, false, err
		}
		// propdefs_length (needed for sparse property storage)
		propdefsLen, err := readInt(r)
		if err != nil {
			return types.None, false, err
		}
		if propdefsLen < 0 {
			return types.None, false, fmt.Errorf("negative WAIF property definition count %d", propdefsLen)
		}

		// Register the WAIF in savedWaifs BEFORE reading properties.
		// Properties may contain references back to this WAIF (or to
		// WAIFs nested inside it), so it must be findable by index.
		// This matches Toast's order: saved_waifs[waif_count++] = w,
		// then read properties.
		var waif types.Value
		if fileIdx < len(database.scannedWaifs) {
			waif = database.scannedWaifs[fileIdx]
		} else {
			waif = types.NewWaif(class, owner)
		}
		database.savedWaifs = append(database.savedWaifs, waifLoadData{waif: waif})
		database.open = append(database.open, openValue{typeCode: TypeWaif, waifIndex: wIdx, properties: make(map[int]types.Value)})
		return types.None, true, nil
	}
	return types.None, false, fmt.Errorf("unknown WAIF marker: %c", line[0])
}

// closeWaif reads the terminator of o and keeps the properties read for it.
func (database *Database) closeWaif(r *bufio.Reader, o *openValue) (types.Value, error) {
	if err := readWAIFTerminator(r); err != nil {
		return types.None, err
	}
	saved := &database.savedWaifs[o.waifIndex]
	saved.propsByIndex = o.properties
	return saved.waif, nil
}

func readWAIFTerminator(r *bufio.Reader) error {
	line, err := r.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read WAIF terminator: %w", err)
	}
	if strings.TrimRight(line, "\r\n") != "." {
		return fmt.Errorf("expected WAIF terminator '.'")
	}
	return nil
}

// skipValueAfterType consumes a value when the type code is already known.
// Used when the type code appears on the same line as other data. Keep this as
// a thin wrapper around the value reader so the two paths cannot disagree about
// the database wire format.
func (database *Database) skipValueAfterType(r *bufio.Reader, typeCode int) error {
	_, err := database.readValueAfterType(r, typeCode)
	return err
}

// parseCheckpointFloat reads a float as Toast's dbio_read_float does with
// strtod, which also accepts the inf, -inf, nan and -nan that glibc prints
// for a non-finite value, and a number out of range. ParseFloat accepts all
// of those except a signed nan.
func parseCheckpointFloat(line []byte) float64 {
	f, err := strconv.ParseFloat(string(line), 64)
	if err == nil || errors.Is(err, strconv.ErrRange) {
		return f
	}
	if len(line) == 4 && (line[0] == '-' || line[0] == '+') && bytes.EqualFold(line[1:], []byte("nan")) {
		if line[0] == '-' {
			return math.Copysign(math.NaN(), -1)
		}
		return math.NaN()
	}
	warnBadNumber("DBIO_READ_FLOAT", line)
	// Toast takes the longest number a damaged line starts with, or 0, and
	// reads no more than 39 bytes of it.
	for end := min(len(line), 39); end > 0; end-- {
		if f, err := strconv.ParseFloat(string(line[:end]), 64); err == nil || errors.Is(err, strconv.ErrRange) {
			return f
		}
	}
	return 0
}
