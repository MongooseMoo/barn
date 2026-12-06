package format

import (
	"bufio"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// readFinalizations reads pending finalizations (v17)
func (database *Database) readFinalizations(r *bufio.Reader) error {
	// Format: "N values pending finalization"
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}

	var count int
	if _, err := fmt.Sscanf(line, "%d values pending finalization", &count); err != nil {
		return fmt.Errorf("parse pending finalization count: %w", err)
	}

	if count < 0 {
		return fmt.Errorf("invalid pending finalization count %d", count)
	}
	database.PendingFinalizations = make([]types.Value, 0, min(count, maxTrustedCount))
	for i := 0; i < count; i++ {
		val, err := database.readValue(r)
		if err != nil {
			return fmt.Errorf("read pending finalization %d: %w", i, err)
		}
		if val.Type() == types.TYPE_ANON && val.Obj() < 0 {
			continue
		}
		database.PendingFinalizations = append(database.PendingFinalizations, val)
	}
	return nil
}

// readClocks reads clocks section (obsolete)
func (database *Database) readClocks(r *bufio.Reader) error {
	line, err := readLine(r)
	if err != nil {
		return fmt.Errorf("read clocks count: %w", err)
	}
	fields := strings.Fields(line)
	if len(fields) != 2 || fields[1] != "clocks" {
		return fmt.Errorf("invalid clocks header %q", line)
	}
	count, err := strconv.Atoi(fields[0])
	if err != nil {
		return fmt.Errorf("parse clocks count: %w", err)
	}
	if count < 0 {
		return fmt.Errorf("invalid clocks count %d", count)
	}
	// Legacy clocks have three integer fields apiece. Their values are obsolete.
	for i := 0; i < count; i++ {
		line, err := readLine(r)
		if err != nil {
			return fmt.Errorf("read clock %d: %w", i+1, err)
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return fmt.Errorf("clock %d: expected three integer fields", i+1)
		}
		for _, field := range fields {
			if _, err := strconv.Atoi(field); err != nil {
				return fmt.Errorf("parse clock %d: %w", i+1, err)
			}
		}
	}
	return nil
}

// readQueuedTasks reads queued tasks
func (database *Database) readQueuedTasks(r *bufio.Reader) error {
	// Format: "N queued tasks"
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}

	// Parse count from "N queued tasks"
	var count int
	_, err = fmt.Sscanf(line, "%d queued tasks", &count)
	if err != nil {
		return fmt.Errorf("parse queued tasks count: %w", err)
	}

	if count < 0 {
		return fmt.Errorf("invalid queued task count %d", count)
	}
	database.QueuedTasks = make([]*QueuedTask, 0, min(count, maxTrustedCount))
	for i := 0; i < count; i++ {
		task, err := database.readQueuedTask(r)
		if err != nil {
			return fmt.Errorf("read queued task %d: %w", i, err)
		}
		database.QueuedTasks = append(database.QueuedTasks, task)
	}
	return nil
}

func (database *Database) readQueuedTask(r *bufio.Reader) (*QueuedTask, error) {
	header, err := r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read queued task header: %w", err)
	}

	var unused int
	task := &QueuedTask{Variables: make(map[string]types.Value)}
	if _, err := fmt.Sscanf(header, "%d %d %d %d", &unused, &task.FirstLine, &task.StartTime, &task.ID); err != nil {
		return nil, fmt.Errorf("parse queued task header %q: %w", strings.TrimSpace(header), err)
	}
	_ = unused

	if err := database.readQueuedTaskActivation(r, task); err != nil {
		return nil, err
	}
	vars, err := database.readRtEnv(r)
	if err != nil {
		return nil, err
	}
	task.Variables = vars

	for {
		line, err := readLine(r)
		if err != nil {
			return nil, fmt.Errorf("read queued task source: %w", err)
		}
		// readLine trims the line ending; an indented "." is a source line
		// (writeSourceLine), not the terminator.
		if line == "." {
			break
		}
		task.Code = append(task.Code, line)
	}

	return task, nil
}

// persistenceSnapshot re-expresses a parsed queued task as the snapshot the
// writer serializes, without compiling it (engine/task_load.go owns execution
// restoration). The reader does not keep the variables' declaration order,
// so names are sorted. A header first line below 1, which the writer refuses,
// is written back as 1.
func (queued *QueuedTask) persistenceSnapshot() task.Snapshot {
	firstLine := queued.FirstLine
	if firstLine < 1 {
		firstLine = 1
	}
	variables := make(map[string]types.Value, len(queued.Variables))
	names := make([]string, 0, len(queued.Variables))
	for name, value := range queued.Variables {
		variables[name] = value
		names = append(names, name)
	}
	slices.Sort(names)
	storedVerb := queued.StoredVerb
	if storedVerb == "" {
		storedVerb = queued.Verb
	}
	return task.Snapshot{
		ID:            queued.ID,
		Owner:         queued.Player,
		State:         task.TaskQueued,
		StartTime:     time.Unix(queued.StartTime, 0),
		Programmer:    queued.Programmer,
		VerbLoc:       queued.VerbLoc,
		VerbName:      queued.Verb,
		This:          queued.This,
		ReadingPlayer: types.ObjNothing,
		CallStack: []types.ActivationFrame{{
			This:       queued.This,
			ThisValue:  queued.ThisValue,
			Player:     queued.Player,
			Programmer: queued.Programmer,
			VerbLoc:    queued.VerbLoc,
			Verb:       queued.Verb,
			StoredVerb: storedVerb,
		}},
		Fork: &task.ForkSnapshot{
			Variables:     variables,
			VariableNames: names,
			SourceLines:   slices.Clone(queued.Code),
			FirstLine:     firstLine,
		},
	}
}

func (database *Database) readQueuedTaskActivation(r *bufio.Reader, task *QueuedTask) error {
	if _, err := database.readValue(r); err != nil {
		return fmt.Errorf("read activation temp value: %w", err)
	}
	var hasThis, hasVerbLoc bool
	if database.Version >= 11 { // DBV_This
		if tempThis, err := database.readValue(r); err != nil {
			return fmt.Errorf("read activation this value: %w", err)
		} else {
			task.ThisValue = tempThis
			if id, ok := asObjID(tempThis); ok {
				task.This = id
				hasThis = true
			}
		}
	}
	if database.Version >= 13 { // DBV_Anon
		if tempVerbLoc, err := database.readValue(r); err != nil {
			return fmt.Errorf("read activation verb location: %w", err)
		} else if id, ok := asObjID(tempVerbLoc); ok {
			task.VerbLoc = id
			hasVerbLoc = true
		}
	}
	if database.Version >= 16 { // DBV_Threaded
		if _, err := r.ReadString('\n'); err != nil {
			return fmt.Errorf("read activation threaded flag: %w", err)
		}
	}

	line, err := r.ReadString('\n')
	if err != nil {
		return fmt.Errorf("read activation verbref: %w", err)
	}
	var thisObj, player, programmer, verbLoc types.ObjID
	var unused1, unused2, unused3, unused4, debug int
	if _, err := fmt.Sscanf(line, "%d %d %d %d %d %d %d %d %d",
		&thisObj, &unused1, &unused2, &player, &unused3, &programmer, &verbLoc, &unused4, &debug); err != nil {
		return fmt.Errorf("parse activation verbref %q: %w", strings.TrimSpace(line), err)
	}
	if !hasThis {
		task.This = thisObj
	}
	if database.Version < 11 { // DBV_This
		task.ThisValue = types.NewObj(thisObj)
	}
	task.Player = player
	task.Programmer = programmer
	if !hasVerbLoc {
		task.VerbLoc = verbLoc
	}
	task.Debug = debug != 0

	for i := 0; i < 4; i++ {
		if _, err := readLine(r); err != nil {
			return fmt.Errorf("read activation placeholder %d: %w", i, err)
		}
	}

	verb, err := readLine(r)
	if err != nil {
		return fmt.Errorf("read activation verb: %w", err)
	}
	task.Verb = verb
	verbname, err := readLine(r)
	if err != nil {
		return fmt.Errorf("read activation verb aliases: %w", err)
	}
	task.StoredVerb = verbname

	return nil
}

func (database *Database) readRtEnv(r *bufio.Reader) (map[string]types.Value, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, fmt.Errorf("read runtime environment header: %w", err)
	}

	var count int
	if _, err := fmt.Sscanf(line, "%d variables", &count); err != nil {
		return nil, fmt.Errorf("parse runtime environment header %q: %w", strings.TrimSpace(line), err)
	}

	if count < 0 {
		return nil, fmt.Errorf("invalid runtime variable count %d", count)
	}
	vars := make(map[string]types.Value, min(count, maxTrustedCount))
	for i := 0; i < count; i++ {
		name, err := readLine(r)
		if err != nil {
			return nil, fmt.Errorf("read runtime variable %d name: %w", i, err)
		}
		value, err := database.readValue(r)
		if err != nil {
			return nil, fmt.Errorf("read runtime variable %q: %w", name, err)
		}
		vars[name] = value
	}
	return vars, nil
}

// readSuspendedTasks reads suspended tasks
func (database *Database) readSuspendedTasks(r *bufio.Reader) error {
	// Format: "N suspended tasks"
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}

	// Parse count from "N suspended tasks"
	var count int
	_, err = fmt.Sscanf(line, "%d suspended tasks", &count)
	if err != nil {
		return fmt.Errorf("parse suspended tasks count: %w", err)
	}

	if count < 0 {
		return fmt.Errorf("invalid suspended task count %d", count)
	}
	database.SuspendedTasks = make([]*SuspendedTask, 0, min(count, maxTrustedCount))
	for i := 0; i < count; i++ {
		suspended, err := database.readSuspendedTask(r)
		if err != nil {
			return fmt.Errorf("read suspended task %d: %w", i, err)
		}
		database.SuspendedTasks = append(database.SuspendedTasks, suspended)
	}
	return nil
}

// readNativeBuiltin retains the builtin name and the state which Toast's
// write_bi_func_data serialized. Conversion validates each builtin's state.
func (database *Database) readNativeBuiltin(r *bufio.Reader) (*task.NativeBuiltinSnapshot, error) {
	name, err := readLine(r)
	if err != nil {
		return nil, fmt.Errorf("read bi_func name: %w", err)
	}
	return database.readNativeBuiltinFor(r, strings.TrimSpace(name), 0)
}

func (database *Database) readNativeBuiltinFor(r *bufio.Reader, name string, depth int) (*task.NativeBuiltinSnapshot, error) {
	if depth > maxCheckpointNesting {
		return nil, fmt.Errorf("checkpoint builtin nesting exceeds %d", maxCheckpointNesting)
	}
	saved := &task.NativeBuiltinSnapshot{Name: name}
	switch name {
	case "create", "recreate", "recycle", "move":
		line, err := readLine(r)
		if err != nil {
			return nil, fmt.Errorf("read %s bi_func data: %w", name, err)
		}
		saved.State = line
	case "call_function":
		line, err := readLine(r)
		if err != nil {
			return nil, fmt.Errorf("read call_function bi_func data: %w", err)
		}
		const prefix = "bf_call_function data: fname = "
		if !strings.HasPrefix(line, prefix) {
			return nil, fmt.Errorf("malformed call_function bi_func data")
		}
		saved.State = line
		saved.Inner, err = database.readNativeBuiltinFor(r, strings.TrimSpace(strings.TrimPrefix(line, prefix)), depth+1)
		if err != nil {
			return nil, err
		}
	}
	return saved, nil
}

// readInterruptedTasks reads interrupted tasks
func (database *Database) readInterruptedTasks(r *bufio.Reader) error {
	// Format: "N interrupted tasks"
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}

	// Parse count from "N interrupted tasks"
	var count int
	_, err = fmt.Sscanf(line, "%d interrupted tasks", &count)
	if err != nil {
		return fmt.Errorf("parse interrupted tasks count: %w", err)
	}
	if count < 0 {
		return fmt.Errorf("invalid interrupted task count %d", count)
	}

	for i := 0; i < count; i++ {
		interrupted, err := database.readInterruptedTask(r)
		if err != nil {
			return fmt.Errorf("read interrupted task %d: %w", i, err)
		}
		database.SuspendedTasks = append(database.SuspendedTasks, interrupted)
	}
	return nil
}

// readInterruptedTask reads a complete interrupted reading task.
// Format: "<task_id> <status_string>\n" followed by a VM.
func (database *Database) readInterruptedTask(r *bufio.Reader) (*SuspendedTask, error) {
	header, err := readLine(r)
	if err != nil {
		return nil, fmt.Errorf("read task header: %w", err)
	}
	idText, status, found := strings.Cut(header, " ")
	if !found || strings.TrimSpace(status) == "" {
		return nil, fmt.Errorf("parse interrupted task header %q", header)
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse interrupted task id: %w", err)
	}

	taskLocal, err := database.readValue(r)
	if err != nil {
		return nil, fmt.Errorf("read task-local value: %w", err)
	}

	vmHeader, err := readLine(r)
	if err != nil {
		return nil, fmt.Errorf("read VM header: %w", err)
	}
	var top, rootVector, functionID, maxStack int
	if n, scanErr := fmt.Sscanf(vmHeader, "%d %d %d %d", &top, &rootVector, &functionID, &maxStack); scanErr != nil || n != 4 {
		return nil, fmt.Errorf("parse interrupted VM header %q", vmHeader)
	}
	if top < 0 || top == math.MaxInt {
		return nil, fmt.Errorf("invalid interrupted top activation %d", top)
	}

	vmSnapshot := &task.VMSnapshot{
		MaxStackDepth:    maxStack,
		Frames:           make([]task.VMFrameSnapshot, 0, min(top+1, maxTrustedCount)),
		NativeRootVector: rootVector,
		NativeFunctionID: functionID,
	}
	callStack := make([]types.ActivationFrame, 0, min(top+1, maxTrustedCount))
	for i := 0; i <= top; i++ {
		frame, activation, err := database.readVMFrame(r)
		if err != nil {
			return nil, fmt.Errorf("read activation %d: %w", i, err)
		}
		vmSnapshot.Frames = append(vmSnapshot.Frames, frame)
		callStack = append(callStack, activation)
	}

	root := callStack[0]
	// The load resumes an interrupted task with E_INTRPT, so it is no longer
	// reading: a later checkpoint writes it as a ready suspended task.
	return &SuspendedTask{Snapshot: task.Snapshot{
		ID:            id,
		Owner:         root.Player,
		State:         task.TaskQueued,
		StartTime:     time.Unix(0, 0),
		WakeValue:     types.NewErr(types.E_INTRPT),
		TaskLocal:     taskLocal,
		CallStack:     callStack,
		Programmer:    root.Programmer,
		VerbLoc:       root.VerbLoc,
		VerbName:      root.Verb,
		This:          root.This,
		ReadingPlayer: types.ObjNothing,
		VM:            vmSnapshot,
	}}, nil
}

// readActiveConnections reads active connections
func (database *Database) readActiveConnections(r *bufio.Reader) error {
	// Format: "N active connections" or "N active connections with listeners"
	line, err := r.ReadString('\n')
	if err != nil {
		return err
	}

	// Parse count - handle both "N active connections" and "N active connections with listeners"
	var count int
	if _, err := fmt.Sscanf(line, "%d active connections", &count); err != nil {
		return fmt.Errorf("parse active connections count from %q: %w", line, err)
	}

	if count < 0 {
		return fmt.Errorf("invalid active connection count %d", count)
	}
	withListeners := strings.Contains(line, "with listeners")
	database.ActiveConnections = make([]ActiveConnection, 0, min(count, maxTrustedCount))
	for i := 0; i < count; i++ {
		connectionLine, err := r.ReadString('\n')
		if err != nil {
			return fmt.Errorf("read connection %d: %w", i, err)
		}

		var player, listener int64
		if withListeners {
			if _, err := fmt.Sscanf(connectionLine, "%d %d", &player, &listener); err != nil {
				return fmt.Errorf("parse connection %d from %q: %w", i, connectionLine, err)
			}
		} else {
			if _, err := fmt.Sscanf(connectionLine, "%d", &player); err != nil {
				return fmt.Errorf("parse connection %d from %q: %w", i, connectionLine, err)
			}
		}
		database.ActiveConnections = append(database.ActiveConnections, ActiveConnection{
			Player:   types.ObjID(player),
			Listener: types.ObjID(listener),
		})
	}

	return nil
}
