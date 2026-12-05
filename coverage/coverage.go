// Package coverage implements the Mongoose ToastStunt fork's task-scoped verb
// line coverage: coverage_start() and coverage_stop() (fork src/execute.cc,
// bf_coverage_start, bf_coverage_stop and the coverage_* helpers before them).
//
// coverage_start() begins a recording owned by the calling task. A task forked
// while its parent records, and a suspended task resumed by a recording task,
// join that recording. coverage_stop() ends it for every member and reports,
// for each verb that ran, the lines its instructions came from. When the owner
// finishes, its recording ends with no report; any other member that finishes
// just leaves it.
//
// Barn runs task slices concurrently and may re-run a slice whose commit lost.
// A slice records into its own Recording, which joins the shared recording
// when the slice commits (Commit) and is dropped when it is re-run (Discard),
// so the result is that of the serial execution the commits describe.
package coverage

import (
	"math/bits"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/MongooseMoo/barn/bytecode"
	"github.com/MongooseMoo/barn/types"
)

// Registry holds the recordings of one runtime and which tasks belong to them.
// The zero value is ready to use.
type Registry struct {
	mu          sync.Mutex
	nextSession uint64
	// members maps a task ID to the recording it belongs to (Toast's
	// coverage_tasks).
	members map[int64]*session
	// count is len(members), read without the lock so a slice of a task that
	// records nothing does not take it.
	count atomic.Int64
}

// session is one recording: Toast's CoverageSession.
type session struct {
	id      uint64
	owner   int64
	closed  bool
	entries map[entryID]*entry
}

// entryID names the code one set of hits belongs to: a code installation and
// the "#OBJ:NAMES" key of the verb running it (Toast keys entries by program
// and key). Frames restored from a checkpoint have no installation.
type entryID struct {
	install *types.CodeInstall
	key     string
}

// entry holds the instructions executed in one verb's code, per program: the
// verb's own program and each fork body extracted from it (Toast's per-vector
// bits).
type entry struct {
	programs map[*bytecode.Program][]uint64
	// lines holds lines recorded with no instruction of their own: the
	// `except` line a caught error lands on.
	lines map[int]struct{}
}

func (e *entry) bits(program *bytecode.Program) []uint64 {
	if e.programs == nil {
		e.programs = make(map[*bytecode.Program][]uint64, 1)
	}
	bits := e.programs[program]
	if bits == nil {
		bits = make([]uint64, (len(program.Code)+63)/64)
		e.programs[program] = bits
	}
	return bits
}

// Recording is what one attempt of one task slice executed while its task
// belonged to a recording. It is owned by that attempt's goroutine.
type Recording struct {
	session *session
	entries map[entryID]*entry

	// The frame the last instruction came from, so a run of instructions in
	// one frame finds its bits without a map lookup.
	lastProgram *bytecode.Program
	lastInstall *types.CodeInstall
	lastLoc     types.ObjID
	lastNames   *string
	lastLen     int
	lastStored  string
	lastBits    []uint64
}

// Begin returns the recording a slice of taskID records into, or nil when the
// task belongs to none (Toast's coverage_select_task at the start of a run).
func (r *Registry) Begin(taskID int64) *Recording {
	if r == nil || r.count.Load() == 0 {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.members[taskID]; s != nil {
		return &Recording{session: s}
	}
	return nil
}

// Start begins a recording owned by taskID and returns what the task's
// current slice records into. A task that already belongs to a recording gets
// E_INVARG (bf_coverage_start).
func (r *Registry) Start(taskID int64) (*Recording, types.ErrorCode) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.members[taskID] != nil {
		return nil, types.E_INVARG
	}
	r.nextSession++
	s := &session{id: r.nextSession, owner: taskID, entries: make(map[entryID]*entry)}
	r.setLocked(taskID, s)
	return &Recording{session: s}, types.E_NONE
}

// Stop ends the recording taskID belongs to, for every member, and returns
// its report, merging current, the calling slice's own recording, first. A
// task that belongs to none gets E_INVARG (bf_coverage_stop).
func (r *Registry) Stop(taskID int64, current *Recording) (types.Value, types.ErrorCode) {
	r.mu.Lock()
	s := r.members[taskID]
	if s == nil {
		r.mu.Unlock()
		return types.Value{}, types.E_INVARG
	}
	if current != nil && current.session == s {
		mergeLocked(s, current)
	}
	r.closeLocked(s)
	r.mu.Unlock()
	current.Discard()
	return report(s), types.E_NONE
}

// Inherit makes child, a task parent just forked, a member of parent's
// recording (Toast's coverage_inherit_task from enqueue_forked_task).
func (r *Registry) Inherit(parent, child int64) {
	if r == nil || r.count.Load() == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.members[parent]; s != nil && r.members[child] == nil {
		r.setLocked(child, s)
	}
}

// Contains reports whether taskID currently belongs to a recording.
func (r *Registry) Contains(taskID int64) bool {
	if r == nil || r.count.Load() == 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.members[taskID] != nil
}

// ResumeSession identifies the recording that target will join on publication.
// A target in another recording cannot be resumed by a recording task. The
// caller holds the commit gate through task-row publication.
func (r *Registry) ResumeSession(resumer, target int64) (uint64, types.ErrorCode) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, other := r.members[resumer], r.members[target]
	if s == nil {
		return 0, types.E_NONE
	}
	if other != nil && other != s {
		return 0, types.E_INVARG
	}
	return s.id, types.E_NONE
}

// Adopt makes the target of a committed resume a member of the recording
// selected at the call. A recording that closed in the meantime stays closed.
func (r *Registry) Adopt(resumer, target int64, sessionID uint64) {
	if r == nil || sessionID == 0 || r.count.Load() == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.members[resumer]; s != nil && s.id == sessionID && r.members[target] == nil {
		r.setLocked(target, s)
	}
}

// Finished records that taskID ended or was killed. The owner's recording ends
// for every member with no report; any other member just leaves its recording
// (Toast's coverage_task_finished).
func (r *Registry) Finished(taskID int64) {
	if r == nil || r.count.Load() == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.members[taskID]
	switch {
	case s == nil:
	case s.owner == taskID:
		r.closeLocked(s)
	default:
		r.deleteLocked(taskID)
	}
}

// Commit adds what an attempt recorded to its recording, if that recording
// is still going, once the attempt has committed. The Recording stays usable
// for the rest of the slice.
func (r *Registry) Commit(current *Recording) {
	if r == nil || current == nil || len(current.entries) == 0 {
		return
	}
	r.mu.Lock()
	if !current.session.closed {
		mergeLocked(current.session, current)
	}
	r.mu.Unlock()
	current.clear()
}

// Discard drops what an attempt recorded, for an attempt whose commit failed
// or that is re-run.
func (current *Recording) Discard() {
	if current != nil {
		current.clear()
	}
}

func (current *Recording) clear() {
	current.entries = nil
	current.lastProgram = nil
	current.lastBits = nil
}

// Record notes that the instruction at ip of program ran in the activation of
// the verb named names defined on verbLoc, running code install. this is the
// activation's receiver value, for the anonymous-object rule below.
func (current *Recording) Record(program *bytecode.Program, ip int, verbLoc types.ObjID, names []string, storedVerb string, install *types.CodeInstall, this types.Value) {
	// Every program ends in a terminator the compiler or fork extraction added
	// after the source; Toast likewise skips its final OP_DONE, which maps past
	// the verb's last line.
	if ip >= len(program.Code)-1 {
		return
	}
	var namesData *string
	if len(names) > 0 {
		namesData = unsafe.SliceData(names)
	}
	if program == current.lastProgram && install == current.lastInstall && verbLoc == current.lastLoc &&
		namesData == current.lastNames && len(names) == current.lastLen && storedVerb == current.lastStored {
		if current.lastBits != nil {
			current.lastBits[ip>>6] |= 1 << (ip & 63)
		}
		return
	}
	current.lastProgram, current.lastInstall, current.lastLoc = program, install, verbLoc
	current.lastNames, current.lastLen, current.lastStored = namesData, len(names), storedVerb
	current.lastBits = nil
	// eval() has no defined verb to report, and Toast's vloc check skips a
	// verb defined on an anonymous object (its receiver, as one has no
	// children).
	if verbLoc < 0 || (this.IsAnonymous() && this.ID() == verbLoc) {
		return
	}
	current.lastBits = current.entryFor(verbLoc, names, storedVerb, install).bits(program)
	current.lastBits[ip>>6] |= 1 << (ip & 63)
}

// RecordLine notes that line of the activation's verb ran with no instruction
// of its own: Toast's handler PUT/POP on an `except` line, which Barn's
// TRY_EXCEPT does as it catches. The arguments after line are Record's.
func (current *Recording) RecordLine(line int, verbLoc types.ObjID, names []string, storedVerb string, install *types.CodeInstall, this types.Value) {
	if line <= 0 || verbLoc < 0 || (this.IsAnonymous() && this.ID() == verbLoc) {
		return
	}
	e := current.entryFor(verbLoc, names, storedVerb, install)
	if e.lines == nil {
		e.lines = make(map[int]struct{})
	}
	e.lines[line] = struct{}{}
}

func (current *Recording) entryFor(verbLoc types.ObjID, names []string, storedVerb string, install *types.CodeInstall) *entry {
	name := storedVerb
	if name == "" {
		name = strings.Join(names, " ")
	}
	id := entryID{install: install, key: "#" + strconv.FormatInt(int64(verbLoc), 10) + ":" + name}
	if current.entries == nil {
		current.entries = make(map[entryID]*entry)
	}
	e := current.entries[id]
	if e == nil {
		e = &entry{}
		current.entries[id] = e
	}
	return e
}

func (r *Registry) setLocked(taskID int64, s *session) {
	if r.members == nil {
		r.members = make(map[int64]*session)
	}
	if r.members[taskID] == nil {
		r.count.Add(1)
	}
	r.members[taskID] = s
}

func (r *Registry) deleteLocked(taskID int64) {
	if _, ok := r.members[taskID]; ok {
		delete(r.members, taskID)
		r.count.Add(-1)
	}
}

// closeLocked ends s for every member (Toast's coverage_close).
func (r *Registry) closeLocked(s *session) {
	s.closed = true
	for taskID, member := range r.members {
		if member == s {
			r.deleteLocked(taskID)
		}
	}
}

func mergeLocked(s *session, current *Recording) {
	for id, recorded := range current.entries {
		e := s.entries[id]
		if e == nil {
			s.entries[id] = recorded
			continue
		}
		for program, bits := range recorded.programs {
			into := e.bits(program)
			for i, word := range bits {
				into[i] |= word
			}
		}
		for line := range recorded.lines {
			if e.lines == nil {
				e.lines = make(map[int]struct{})
			}
			e.lines[line] = struct{}{}
		}
	}
}

// report builds coverage_stop()'s map: each verb key to its executed lines in
// ascending order, and "!changed:KEY" to {} for code replaced while it was
// recorded or run from replaced code, whose lines no longer describe the verb.
func report(s *session) types.Value {
	lines := make(map[string]map[int]struct{})
	for id, e := range s.entries {
		if id.install.Replaced() {
			if lines["!changed:"+id.key] == nil {
				lines["!changed:"+id.key] = map[int]struct{}{}
			}
			continue
		}
		hits := lines[id.key]
		if hits == nil {
			hits = map[int]struct{}{}
			lines[id.key] = hits
		}
		for program, bits := range e.programs {
			addLines(hits, program, bits)
		}
		for line := range e.lines {
			hits[line] = struct{}{}
		}
	}
	pairs := make([][2]types.Value, 0, len(lines))
	for key, hits := range lines {
		sorted := make([]int, 0, len(hits))
		for line := range hits {
			sorted = append(sorted, line)
		}
		sort.Ints(sorted)
		values := make([]types.Value, len(sorted))
		for i, line := range sorted {
			values[i] = types.NewInt(int64(line))
		}
		pairs = append(pairs, [2]types.Value{types.NewStr(key), types.NewList(values)})
	}
	return types.NewMap(pairs)
}

// addLines adds the source line of every set instruction to hits, walking the
// program's line table once (Program.LineForIP for each set bit).
func addLines(hits map[int]struct{}, program *bytecode.Program, executed []uint64) {
	info := program.LineInfo
	next := 0
	line := 0
	for word, set := range executed {
		for set != 0 {
			bit := bits.TrailingZeros64(set)
			set &= set - 1
			ip := word<<6 | bit
			for next < len(info) && info[next].StartIP <= ip {
				line = info[next].Line
				next++
			}
			if line > 0 {
				hits[line] = struct{}{}
			}
		}
	}
}
