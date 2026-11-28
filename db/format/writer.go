package format

import (
	"bufio"
	"fmt"
	"github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
	"io"
	"math"
	"strconv"
	"strings"
)

// Type codes for MOO database format v17
const (
	TypeInt     = 0
	TypeObj     = 1
	TypeStr     = 2
	TypeErr     = 3
	TypeList    = 4
	TypeClear   = 5
	TypeNone    = 6
	TypeCatch   = 7 // Internal for exception handling
	TypeFinally = 8 // Internal for exception handling
	TypeFloat   = 9
	TypeMap     = 10
	TypeAnon    = 12
	TypeWaif    = 13
	TypeBool    = 14
)

// Writer handles serialization of MOO databases to v17 format
type Writer struct {
	w                 *bufio.Writer
	snapshot          store.Snapshot
	waifIndex         map[types.WaifIdentity]int
	waifIdentities    []types.WaifIdentity
	nextWaifID        int
	queuedTasks       []task.Snapshot
	suspendedTasks    []task.Snapshot
	interruptedTasks  []task.Snapshot
	activeConnections []ActiveConnection
}

// NewWriter creates a writer for database serialization
func NewWriter(w io.Writer, snapshot store.Snapshot) *Writer {
	return &Writer{
		w:          bufio.NewWriter(w),
		snapshot:   snapshot,
		waifIndex:  make(map[types.WaifIdentity]int),
		nextWaifID: 0,
	}
}

// Flush flushes the underlying buffer
func (w *Writer) Flush() error {
	return w.w.Flush()
}

// WriteDatabase writes a complete database to the writer
func (w *Writer) WriteDatabase() error {
	// 1. Version header
	if err := w.writeString("** LambdaMOO Database, Format Version 17 **"); err != nil {
		return fmt.Errorf("write version: %w", err)
	}

	// 2. Players section
	if err := w.writePlayers(); err != nil {
		return fmt.Errorf("write players: %w", err)
	}

	// 3. Pending finalizations (anonymous objects awaiting GC)
	if err := w.writeString(fmt.Sprintf("%d values pending finalization", len(w.snapshot.PendingFinalizations))); err != nil {
		return fmt.Errorf("write pending: %w", err)
	}
	for i, val := range w.snapshot.PendingFinalizations {
		if err := w.writeValue(val); err != nil {
			return fmt.Errorf("write pending finalization %d: %w", i, err)
		}
	}

	// 4. Clocks (obsolete, always 0)
	if err := w.writeString("0 clocks"); err != nil {
		return fmt.Errorf("write clocks: %w", err)
	}

	// 5. Queued tasks
	if err := w.writeQueuedTasks(); err != nil {
		return fmt.Errorf("write queued tasks: %w", err)
	}

	// 6. Suspended tasks
	if err := w.writeSuspendedTasks(); err != nil {
		return fmt.Errorf("write suspended tasks: %w", err)
	}

	// 7. Interrupted tasks
	if err := w.writeInterruptedTasks(); err != nil {
		return fmt.Errorf("write interrupted tasks: %w", err)
	}

	// 8. Active connections
	if err := w.writeActiveConnections(); err != nil {
		return fmt.Errorf("write connections: %w", err)
	}

	// 9. Regular objects
	if err := w.writeObjects(); err != nil {
		return fmt.Errorf("write objects: %w", err)
	}

	// 10. Anonymous objects (terminated by count of 0)
	if err := w.writeAnonymousObjects(); err != nil {
		return fmt.Errorf("write anonymous objects: %w", err)
	}

	// 11. Verb programs
	if err := w.writeVerbCodeSections(); err != nil {
		return fmt.Errorf("write verb programs: %w", err)
	}

	return w.Flush()
}

// --- Primitive writers ---

// writeInt writes an integer followed by newline
func (w *Writer) writeInt(i int) error {
	return w.writeInt64(int64(i))
}

// writeInt64 writes an int64 followed by newline
func (w *Writer) writeInt64(i int64) error {
	buf := strconv.AppendInt(w.w.AvailableBuffer(), i, 10)
	buf = append(buf, '\n')
	_, err := w.w.Write(buf)
	return err
}

// writeIntRaw writes an integer without newline
// writeFloat writes a float with %.19g format followed by newline
// This matches ToastStunt's DBL_DIG + 4 = 19 significant digits
func (w *Writer) writeFloat(f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("non-finite checkpoint float %g", f)
	}
	_, err := fmt.Fprintf(w.w, "%.19g\n", f)
	return err
}

// writeString writes a string followed by newline
func (w *Writer) writeString(s string) error {
	if strings.ContainsAny(s, "\r\n") {
		return fmt.Errorf("checkpoint string contains a carriage return or newline")
	}
	if _, err := w.w.WriteString(s); err != nil {
		return err
	}
	return w.w.WriteByte('\n')
}

// writeSourceLine writes one line of a verb, frame, or forked task's raw source,
// which precedes a "." terminator. Toast's reader ends a program at any line
// starting with "." (db_io.cc my_getc). Leading whitespace preserves the
// source semantics while preventing a dot-prefixed line from ending the
// program early. The reader already discards trailing CR on source lines.
func (w *Writer) writeSourceLine(line string) error {
	line = strings.TrimRight(line, "\r")
	if strings.HasPrefix(line, ".") {
		line = " " + line
	}
	return w.writeString(line)
}

// writeObjID writes an object ID followed by newline
func (w *Writer) writeObjID(id types.ObjID) error {
	return w.writeInt64(int64(id))
}

// writeBool writes a boolean as 1 or 0 followed by newline
func (w *Writer) writeBool(b bool) error {
	if b {
		return w.writeInt(1)
	}
	return w.writeInt(0)
}

// --- Value writers ---

// writeValue writes a type-tagged value (type code on its own line, then value)
func (w *Writer) writeValue(v types.Value) error {
	return w.writeNestedValue(v, 0)
}

func (w *Writer) writeNestedValue(v types.Value, depth int) error {
	if depth > maxCheckpointNesting {
		return fmt.Errorf("checkpoint value nesting exceeds %d", maxCheckpointNesting)
	}
	// The internal uninitialized-local sentinel reports TYPE_INT publicly,
	// but native runtime environments persist it as NONE without a payload.
	if v.IsUnbound() {
		return w.writeInt(TypeNone)
	}
	// None (the de-boxed nil sentinel) represents CLEAR (for clear properties).
	// IsNone MUST be checked before the Type() switch: None.Type() reports
	// TYPE_INT, so a tag switch alone would mis-serialize it as integer 0.
	if v.IsNone() {
		return w.writeInt(TypeClear)
	}

	switch v.Type() {
	case types.TYPE_INT:
		if err := w.writeInt(TypeInt); err != nil {
			return err
		}
		return w.writeInt64(v.Int())

	case types.TYPE_OBJ:
		if err := w.writeInt(TypeObj); err != nil {
			return err
		}
		return w.writeObjID(v.Obj())

	case types.TYPE_ANON:
		if err := w.writeInt(TypeAnon); err != nil {
			return err
		}
		return w.writeObjID(v.Obj())

	case types.TYPE_STR:
		if err := w.writeInt(TypeStr); err != nil {
			return err
		}
		return w.writeString(v.Str())

	case types.TYPE_ERR:
		if err := w.writeInt(TypeErr); err != nil {
			return err
		}
		return w.writeInt(int(v.Code()))

	case types.TYPE_LIST:
		if err := w.writeInt(TypeList); err != nil {
			return err
		}
		return w.writeListContents(v, depth)

	case types.TYPE_FLOAT:
		if err := w.writeInt(TypeFloat); err != nil {
			return err
		}
		return w.writeFloat(v.Float())

	case types.TYPE_MAP:
		if err := w.writeInt(TypeMap); err != nil {
			return err
		}
		return w.writeMapContents(v, depth)

	case types.TYPE_BOOL:
		if err := w.writeInt(TypeBool); err != nil {
			return err
		}
		return w.writeBool(v.Bool())

	case types.TYPE_WAIF:
		if err := w.writeInt(TypeWaif); err != nil {
			return err
		}
		return w.writeWaif(v, depth)

	default:
		// Unknown type - try to handle as None
		return w.writeInt(TypeNone)
	}
}

// writeListContents writes list contents without type tag (count + items)
func (w *Writer) writeListContents(l types.Value, depth int) error {
	length := l.Len()
	if err := w.writeInt(length); err != nil {
		return err
	}
	for i := 1; i <= length; i++ {
		if err := w.writeNestedValue(l.Get(i), depth+1); err != nil {
			return err
		}
	}
	return nil
}

// writeMapContents writes map contents without type tag (count + key/value pairs)
func (w *Writer) writeMapContents(m types.Value, depth int) error {
	pairs := m.Pairs()
	if err := w.writeInt(len(pairs)); err != nil {
		return err
	}
	for _, pair := range pairs {
		if err := w.writeNestedValue(pair[0], depth+1); err != nil {
			return err
		}
		if err := w.writeNestedValue(pair[1], depth+1); err != nil {
			return err
		}
	}
	return nil
}

// writeWaif writes a waif value
// First write of a waif is a definition ("c N"), subsequent writes are references ("r N")
func (w *Writer) writeWaif(waif types.Value, depth int) error {
	// Waifs have REFERENCE semantics: every later occurrence of the same waif
	// must serialize as a reference to the first, or aliases reload as
	// independent copies (conformance waif_dump_persistence pins this; the
	// reader resolves "r {index}" against write order). The durable identity is
	// the key, so restored views of the same waif also share one definition.
	identity := waif.WaifIdentity()
	if idx, ok := w.waifIndex[identity]; ok {
		if err := w.writeString(fmt.Sprintf("r %d", idx)); err != nil {
			return err
		}
		return w.writeString(".")
	}
	idx := w.nextWaifID
	w.nextWaifID++
	// Register BEFORE writing properties: a waif can reference itself (or a
	// cycle of waifs) through its own property values, mirroring the reader's
	// register-then-read order.
	w.waifIndex[identity] = idx
	w.waifIdentities = append(w.waifIdentities, identity)

	// Keep Toast's definition format byte-for-byte portable. Durable identities
	// are stored in the optional Barn sidecar by checkpoint.go.
	if err := w.writeString(fmt.Sprintf("c %d", idx)); err != nil {
		return err
	}
	classID := waif.Class()
	classObj := w.snapshot.Objects[classID]
	if classObj == nil || classObj.Recycled || classObj.Flags.Has(store.FlagInvalid) {
		classID = types.ObjNothing
		classObj = nil
	}
	if err := w.writeObjID(classID); err != nil {
		return err
	}
	if err := w.writeObjID(waif.Owner()); err != nil {
		return err
	}

	// Build WAIF propdef list from the class object's ":" prefixed properties.
	var waifPropNames []string
	if classObj != nil {
		for _, name := range w.snapshot.PropertyNames[classObj.ID] {
			if len(name) > 0 && name[0] == ':' {
				waifPropNames = append(waifPropNames, name)
			}
		}
	}

	if err := w.writeInt(len(waifPropNames)); err != nil {
		return err
	}

	// Write non-clear properties as index→value pairs in class propdef order.
	for idx, classPropName := range waifPropNames {
		val, ok := waif.GetProperty(store.PropertyNameKey(classPropName[1:]))
		if !ok {
			continue
		}
		if err := w.writeInt(idx); err != nil {
			return err
		}
		if err := w.writeNestedValue(val, depth+1); err != nil {
			return err
		}
	}

	// Terminator
	if err := w.writeInt(-1); err != nil {
		return err
	}
	// End marker
	return w.writeString(".")
}
