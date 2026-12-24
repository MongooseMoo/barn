package trace

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/MongooseMoo/barn/types"
)

// Tracer records execution metadata. MOO payloads never cross this boundary.
type Tracer struct {
	enabled bool
	filters []string
	writer  io.Writer
	mu      sync.Mutex
	// buf is the record being formatted; guarded by mu. Records are built
	// here rather than through fmt, whose pooled printers can be dropped
	// (always under the race detector), so a record's allocations do not
	// depend on pool state.
	buf []byte
}

// verbRecord starts a record with prefix, the object, and the quoted verb
// name. The caller holds t.mu.
func (t *Tracer) verbRecord(prefix string, objID types.ObjID, verbName string) []byte {
	b := append(t.buf[:0], prefix...)
	b = strconv.AppendInt(b, int64(objID), 10)
	b = append(b, ':')
	return strconv.AppendQuote(b, verbName)
}

func appendObj(b []byte, obj types.ObjID) []byte {
	return strconv.AppendInt(append(b, '#'), int64(obj), 10)
}

// emit terminates the record and writes it in one call, keeping the grown
// buffer for the next record. The caller holds t.mu.
func (t *Tracer) emit(b []byte) {
	b = append(b, '\n')
	t.buf = b
	_, _ = t.writer.Write(b)
}

// Global tracer instance
var globalTracer *Tracer

// Init initializes the global tracer
func Init(enabled bool, filters []string, writer io.Writer) {
	if writer == nil {
		writer = os.Stderr
	}
	var patterns []string
	for _, filter := range filters {
		if pattern := strings.TrimSpace(filter); pattern != "" {
			patterns = append(patterns, pattern)
		}
	}
	globalTracer = &Tracer{
		enabled: enabled,
		filters: patterns,
		writer:  writer,
	}
}

// IsEnabled returns whether tracing is enabled
func IsEnabled() bool {
	if globalTracer == nil {
		return false
	}
	return globalTracer.enabled
}

// matchesFilter checks if a verb name matches any of the filter patterns
func (t *Tracer) matchesFilter(verbName string) bool {
	if len(t.filters) == 0 {
		return true // No filters = trace everything
	}

	for _, pattern := range t.filters {
		if matched, _ := filepath.Match(pattern, verbName); matched {
			return true
		}
	}
	return false
}

// VerbCall logs a verb call
func (t *Tracer) VerbCall(objID types.ObjID, verbName string, argCount int, player types.ObjID, caller types.ObjID) {
	if !t.enabled || !t.matchesFilter(verbName) {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	b := t.verbRecord("[TRACE] CALL #", objID, verbName)
	b = append(b, " argc="...)
	b = strconv.AppendInt(b, int64(argCount), 10)
	b = appendObj(append(b, " player="...), player)
	b = appendObj(append(b, " caller="...), caller)
	t.emit(b)
}

// VerbReturn logs the type of a verb result, never its value.
func (t *Tracer) VerbReturn(objID types.ObjID, verbName string, resultType types.TypeCode) {
	if !t.enabled || !t.matchesFilter(verbName) {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	b := t.verbRecord("[TRACE] RETURN #", objID, verbName)
	b = append(b, " type="...)
	b = append(b, resultType.String()...)
	t.emit(b)
}

// Exception logs an exception
func (t *Tracer) Exception(objID types.ObjID, verbName string, err types.ErrorCode) {
	if !t.enabled || !t.matchesFilter(verbName) {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	b := t.verbRecord("[TRACE] EXCEPTION #", objID, verbName)
	b = append(b, ' ')
	b = append(b, err.String()...)
	t.emit(b)
}

// Notify logs a notify() call
func (t *Tracer) Notify(player types.ObjID) {
	if !t.enabled {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	b := append(t.buf[:0], "[TRACE]   NOTIFY "...)
	t.emit(appendObj(b, player))
}

// Connection logs a connection event
func (t *Tracer) Connection(event string, connID int64, player types.ObjID) {
	if !t.enabled {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	b := append(t.buf[:0], "[TRACE] CONN "...)
	b = append(b, event...)
	b = append(b, " conn="...)
	b = strconv.AppendInt(b, connID, 10)
	b = appendObj(append(b, " player="...), player)
	t.emit(b)
}

// Global convenience functions

// VerbCall logs a verb call using the global tracer
func VerbCall(objID types.ObjID, verbName string, argCount int, player types.ObjID, caller types.ObjID) {
	if globalTracer != nil {
		globalTracer.VerbCall(objID, verbName, argCount, player, caller)
	}
}

// VerbReturn logs a verb return using the global tracer
func VerbReturn(objID types.ObjID, verbName string, resultType types.TypeCode) {
	if globalTracer != nil {
		globalTracer.VerbReturn(objID, verbName, resultType)
	}
}

// Exception logs an exception using the global tracer
func Exception(objID types.ObjID, verbName string, err types.ErrorCode) {
	if globalTracer != nil {
		globalTracer.Exception(objID, verbName, err)
	}
}

// Notify logs a notify() call using the global tracer
func Notify(player types.ObjID) {
	if globalTracer != nil {
		globalTracer.Notify(player)
	}
}

// Connection logs a connection event using the global tracer
func Connection(event string, connID int64, player types.ObjID) {
	if globalTracer != nil {
		globalTracer.Connection(event, connID, player)
	}
}
