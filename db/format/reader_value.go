package format

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/types"
)

// maxTrustedCount bounds initial allocations based only on an on-disk count.
// Successfully decoded items may grow collections and record sections past it.
const maxTrustedCount = 4096

// Bound recursive checkpoint structures on both load and save.
const maxCheckpointNesting = 1024

// Every empty list and every empty map read from a database is one shared
// value. List and map values are never modified, so sharing is not observable.
var (
	loadedEmptyList = types.NewEmptyList()
	loadedEmptyMap  = types.NewEmptyMap()
)

// readValue reads a MOO value from database format
func (database *Database) readValue(r *bufio.Reader) (types.Value, error) {
	return database.readNestedValue(r, 0)
}

func (database *Database) readNestedValue(r *bufio.Reader, depth int) (types.Value, error) {
	typeCode, err := readInt(r)
	if err != nil {
		return types.None, err
	}
	return database.readNestedValueAfterType(r, typeCode, depth)
}

func (database *Database) readValueAfterType(r *bufio.Reader, typeCode int) (types.Value, error) {
	return database.readNestedValueAfterType(r, typeCode, 0)
}

func (database *Database) readNestedValueAfterType(r *bufio.Reader, typeCode, depth int) (types.Value, error) {
	if depth > maxCheckpointNesting {
		return types.None, fmt.Errorf("checkpoint value nesting exceeds %d", maxCheckpointNesting)
	}
	version := database.Version
	switch typeCode {
	case 0: // INT
		val, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		return types.NewInt(int64(val)), nil

	case 1: // OBJ
		objID, err := readObjID(r)
		if err != nil {
			return types.None, err
		}
		return types.NewObj(objID), nil

	case 2: // STR
		line, err := readLineBytes(r)
		if err != nil {
			return types.None, err
		}
		return database.loadedStrBytes(bytes.TrimSuffix(line, []byte{'\n'})), nil

	case 3: // ERR
		errCode, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		// Toast writes the whole 64-bit number of its value union but only
		// ever assigns and reads the 32-bit error code in it, so the upper
		// half of the stored number is leftover memory.
		return types.NewErr(types.ErrorCode(int32(errCode))), nil

	case 4: // LIST
		count, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		if count < 0 {
			return types.None, fmt.Errorf("invalid list count %d", count)
		}
		if count == 0 {
			return loadedEmptyList, nil
		}
		if count <= 2 {
			first, err := database.readListElement(r, depth+1, 0, count)
			if err != nil {
				return types.None, err
			}
			if count == 1 {
				return types.NewSingletonList(first), nil
			}
			second, err := database.readListElement(r, depth+1, 1, count)
			if err != nil {
				return types.None, err
			}
			return types.NewList2(first, second), nil
		}
		// Do not trust the on-disk count as an allocation size beyond a small
		// bound. Building a longer result incrementally lets truncated or
		// corrupt input fail while reading an element instead of attempting an
		// attacker-controlled allocation.
		elements := make([]types.Value, 0, min(count, maxTrustedCount))
		for i := 0; i < count; i++ {
			element, err := database.readListElement(r, depth+1, i, count)
			if err != nil {
				return types.None, err
			}
			elements = append(elements, element)
		}
		// A loaded list is never appended to in place, so capacity left over
		// from growing it would stay allocated and unused.
		if len(elements) < cap(elements) {
			elements = append(make([]types.Value, 0, len(elements)), elements...)
		}
		return types.NewList(elements), nil

	case 5: // CLEAR
		return types.None, nil // Clear property marker

	case 6: // NONE
		return types.Unbound, nil // Native uninitialized runtime variable; distinct from INT zero and CLEAR.

	case 7: // CATCH (stack marker)
		val, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		return types.NewInt(int64(val)), nil

	case 8: // FINALLY (stack marker)
		val, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		return types.NewInt(int64(val)), nil

	case 9: // FLOAT
		line, err := readLineBytes(r)
		if err != nil {
			return types.None, err
		}
		val, err := parseCheckpointFloat(string(bytes.TrimSpace(line)))
		if err != nil {
			return types.None, err
		}
		return types.NewFloat(val), nil

	case 10: // MAP (v17)
		if version < 17 {
			return types.None, fmt.Errorf("MAP type requires version 17+")
		}
		count, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		if count < 0 {
			return types.None, fmt.Errorf("invalid map count %d", count)
		}
		if count == 0 {
			return loadedEmptyMap, nil
		}
		// As with lists, trust the file's count only up to a small bound and
		// grow past it as successfully decoded pairs arrive.
		pairs := make([][2]types.Value, 0, min(count, maxTrustedCount))
		for i := 0; i < count; i++ {
			key, err := database.readNestedValue(r, depth+1)
			if err != nil {
				return types.None, fmt.Errorf("read map pair %d of %d key: %w", i, count, err)
			}
			val, err := database.readNestedValue(r, depth+1)
			if err != nil {
				return types.None, fmt.Errorf("read map pair %d of %d value: %w", i, count, err)
			}
			pairs = append(pairs, [2]types.Value{key, val})
		}
		return types.NewMap(pairs), nil

	case 12: // ANON (anonymous object)
		// The saved id is the object's serialization id in this file only.
		objID, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		if database.log != nil {
			return database.log.anonymousValue(types.ObjID(objID)), nil
		}
		return types.NewAnon(store.LoadedAnonymousIdentity(types.ObjID(objID))), nil

	case 13: // WAIF
		if database.log != nil {
			return database.log.readWaif(r)
		}
		// WAIFs are saved as references ('r') or creations ('c').
		// Format: "{marker} {index}\n" where marker is 'r' or 'c'.
		line, err := r.ReadString('\n')
		if err != nil {
			return types.None, err
		}
		line = strings.TrimSpace(line)
		if len(line) < 1 {
			return types.None, fmt.Errorf("empty WAIF marker")
		}
		marker := line[0]

		if marker == 'r' {
			// Reference to previously saved WAIF.
			// Read the "." terminator line.
			if err := readWAIFTerminator(r); err != nil {
				return types.None, err
			}
			// Parse index from marker line: "r {index}"
			refIdx, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err != nil {
				return types.None, fmt.Errorf("parse WAIF ref index: %w", err)
			}
			if have := database.waifBase + len(database.savedWaifs); refIdx < 0 || refIdx >= have {
				return types.None, fmt.Errorf("WAIF ref index %d out of range (have %d)", refIdx, have)
			}
			if refIdx < len(database.scannedWaifs) {
				return database.scannedWaifs[refIdx], nil
			}
			return database.savedWaifs[refIdx].waif, nil

		} else if marker == 'c' {
			indexText, ok := strings.CutPrefix(line, "c ")
			if !ok {
				return types.None, fmt.Errorf("invalid WAIF creation marker")
			}
			wIdx := len(database.savedWaifs)
			index, err := strconv.Atoi(strings.TrimSpace(indexText))
			if err != nil {
				return types.None, fmt.Errorf("parse WAIF creation index: %w", err)
			}
			fileIdx := database.waifBase + wIdx
			if index != fileIdx {
				return types.None, fmt.Errorf("WAIF creation index %d, want %d", index, fileIdx)
			}
			// Creation — read full WAIF structure.
			class, err := readObjID(r)
			if err != nil {
				return types.None, err
			}
			owner, err := readObjID(r)
			if err != nil {
				return types.None, err
			}
			// propdefs_length (needed for sparse property storage)
			propdefsLen, err := readInt(r)
			if err != nil {
				return types.None, err
			}
			if propdefsLen < 0 {
				return types.None, fmt.Errorf("negative WAIF property definition count %d", propdefsLen)
			}

			// Register the WAIF in savedWaifs BEFORE reading properties.
			// Properties may contain references back to this WAIF (or to
			// WAIFs nested inside it), so it must be findable by index.
			// This matches Toast's order: saved_waifs[waif_count++] = w,
			// then read properties.
			database.loadedWaifCount++
			var waif types.Value
			if fileIdx < len(database.scannedWaifs) {
				waif = database.scannedWaifs[fileIdx]
			} else {
				waif = newLoadedWaif(class, owner, database.waifIdentities, fileIdx)
			}
			database.savedWaifs = append(database.savedWaifs, waifLoadData{
				waif: waif,
			})

			// Read property index→value pairs until -1 sentinel.
			propsByIndex := make(map[int]types.Value)
			for {
				propIdx, err := readInt(r)
				if err != nil {
					return types.None, err
				}
				if propIdx < 0 {
					break
				}
				val, err := database.readNestedValue(r, depth+1)
				if err != nil {
					return types.None, err
				}
				propsByIndex[propIdx] = val
			}
			// Read the "." terminator line.
			if err := readWAIFTerminator(r); err != nil {
				return types.None, err
			}

			// Update with the properties now that they're loaded.
			database.savedWaifs[wIdx] = waifLoadData{
				waif:         waif,
				propsByIndex: propsByIndex,
			}
			return waif, nil
		}
		return types.None, fmt.Errorf("unknown WAIF marker: %c", marker)

	case 14: // BOOL (v17)
		if version < 17 {
			return types.None, fmt.Errorf("BOOL type requires version 17+")
		}
		val, err := readInt(r)
		if err != nil {
			return types.None, err
		}
		return types.NewBool(val != 0), nil

	default:
		return types.None, fmt.Errorf("unsupported type code: %d", typeCode)
	}
}

// newLoadedWaif makes the WAIF a file defines at index, with the identity the
// file's sidecar gives it when there is one.
func newLoadedWaif(class, owner types.ObjID, identities []types.WaifIdentity, index int) types.Value {
	if index < len(identities) {
		return types.NewWaifWithIdentity(class, owner, identities[index])
	}
	return types.NewWaif(class, owner)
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

func (database *Database) readListElement(r *bufio.Reader, depth, index, count int) (types.Value, error) {
	element, err := database.readNestedValue(r, depth)
	if err != nil {
		return types.None, fmt.Errorf("read list element %d of %d: %w", index, count, err)
	}
	return element, nil
}

// parseCheckpointFloat reads a float as Toast's dbio_read_float does with
// strtod, which also accepts the inf, -inf, nan and -nan that glibc prints
// for a non-finite value. ParseFloat accepts all of those except a signed nan.
func parseCheckpointFloat(s string) (float64, error) {
	if len(s) == 4 && (s[0] == '-' || s[0] == '+') && strings.EqualFold(s[1:], "nan") {
		nan := math.NaN()
		if s[0] == '-' {
			nan = math.Copysign(nan, -1)
		}
		return nan, nil
	}
	return strconv.ParseFloat(s, 64)
}
