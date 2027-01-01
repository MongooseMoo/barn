package builtins

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MongooseMoo/barn/config"

	"github.com/MongooseMoo/barn/internal/buildinfo"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// SYSTEM BUILTINS
// ============================================================================

// builtinGetenv implements getenv(name)
// Returns environment variable value or 0 if not found
// Requires wizard permissions
func builtinGetenv(ctx *Execution, args []types.Value) types.Result {
	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}

	varName := args[0].Str()
	value := os.Getenv(varName)
	if value == "" {
		// Check if the variable exists but is empty vs doesn't exist
		_, exists := os.LookupEnv(varName)
		if !exists && varName == "HOME" && runtime.GOOS == "windows" {
			// Conformance expects HOME to exist; emulate common Unix-style HOME on Windows.
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				value = home
				exists = true
			}
		}
		if !exists {
			return types.Ok(types.NewInt(0))
		}
	}

	limit := 0
	if ctx.Session != nil {
		limit = ctx.Session.maxStringConcatFor(ctx.Context)
	} else if ctx.Context != nil {
		limit = ctx.MaxStringConcat
	}
	encoded, ok := encodeEnvValue(value, limit)
	if !ok {
		return types.Err(types.E_QUOTA)
	}
	return types.Ok(types.NewStr(encoded))
}

// encodeEnvValue is encodeRawToBinaryBounded for a string. Printable ASCII
// other than '~' encodes to itself, so such a value is returned as it is.
func encodeEnvValue(value string, limit int) (string, bool) {
	for i := 0; i < len(value); i++ {
		if encodedByteSize(value[i]) != 1 {
			return encodeRawToBinaryBounded([]byte(value), limit)
		}
	}
	if limit > 0 && len(value) > limit {
		return "", false
	}
	return value, true
}

// builtinTaskLocal implements task_local()
// Returns the task-local storage for the current task
// Requires wizard permissions
func builtinTaskLocal(ctx *Execution, args []types.Value) types.Result {
	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	// ctx.Task must be set for task_local to work
	if ctx.Task == nil {
		// This should never happen in normal execution - return empty map as safe fallback
		return types.Ok(types.NewEmptyMap())
	}

	// Get task-local from task
	return types.Ok(ctx.Task.GetTaskLocal())
}

// builtinSetTaskLocal implements set_task_local(value)
// Sets the task-local storage for the current task
// Requires wizard permissions
func builtinSetTaskLocal(ctx *Execution, args []types.Value) types.Result {
	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	// ctx.Task must be set for set_task_local to work
	if ctx.Task == nil {
		// This should never happen in normal execution - return success silently
		return types.Ok(types.NewInt(0))
	}

	// Set task-local in task
	previous := ctx.Task.GetTaskLocal()
	ctx.Task.SetTaskLocal(args[0])
	ctx.releaseFinalizable(previous)
	return types.Ok(types.NewInt(0))
}

// builtinTaskID implements task_id()
// Returns the current task's ID
func builtinTaskID(ctx *Execution, args []types.Value) types.Result {
	if ctx.TaskID > 0 {
		return types.Ok(types.NewInt(ctx.TaskID))
	}
	if t := ctx.Task; t != nil && t.ID > 0 {
		return types.Ok(types.NewInt(t.ID))
	}
	// Top-level eval compatibility: task_id() is always a positive integer.
	return types.Ok(types.NewInt(1))
}

// builtinTicksLeft implements ticks_left()
// Returns the number of ticks remaining for the current task
func builtinTicksLeft(ctx *Execution, args []types.Value) types.Result {
	if ctx.TicksRemaining > 0 {
		return types.Ok(types.NewInt(ctx.TicksRemaining))
	}

	// Get from task if available (more accurate)
	if t := ctx.Task; t != nil {
		left := t.TicksLeft()
		if left > 0 {
			return types.Ok(types.NewInt(left))
		}
	}

	// Keep compatibility contract that this is a positive integer.
	return types.Ok(types.NewInt(1))
}

// builtinSecondsLeft implements seconds_left()
// Returns the number of seconds remaining for the current task
func builtinSecondsLeft(ctx *Execution, args []types.Value) types.Result {
	// Get from task if available
	if t := ctx.Task; t != nil {
		left := int64(t.SecondsLeft())
		return types.Ok(types.NewInt(max(0, left)))
	}

	// Default fallback (assume infinite time if no task)
	return types.Ok(types.NewInt(1000))
}

// builtinExec implements exec(command [, input [, env]]) -> LIST
// Executes external command and returns {exit_code, stdout, stderr}
// Requires wizard permissions
func builtinExec(ctx *Execution, args []types.Value) types.Result {
	// Parse command
	var program string
	var cmdArgs []string

	cmd := args[0]
	switch cmd.Type() {
	case types.TYPE_LIST:
		// List form: {"program", "arg1", "arg2"}
		if cmd.Len() == 0 {
			return types.Err(types.E_INVARG)
		}
		if cmd.Get(1).Type() != types.TYPE_STR {
			return types.Err(types.E_INVARG)
		}
		program = cmd.Get(1).Str()
		cmdArgs = make([]string, cmd.Len()-1)
		for i := 2; i <= cmd.Len(); i++ {
			if cmd.Get(i).Type() != types.TYPE_STR {
				return types.Err(types.E_INVARG)
			}
			cmdArgs[i-2] = cmd.Get(i).Str()
		}
	case types.TYPE_STR:
		// String form: "command with args" - use shell
		program = "sh"
		cmdArgs = []string{"-c", cmd.Str()}
	default:
		return types.Err(types.E_TYPE)
	}

	if !validExecProgramPath(program) {
		return types.Raise(types.NewErr(types.E_INVARG), "Invalid path", types.NewInt(0))
	}

	environment := []string{"PATH=/bin:/usr/bin"}
	if len(args) == 3 {
		if args[2].Type() != types.TYPE_LIST {
			return types.Err(types.E_TYPE)
		}
		for _, value := range args[2].Elements() {
			if value.Type() != types.TYPE_STR {
				return types.Err(types.E_INVARG)
			}
			environment = append(environment, value.Str())
		}
	}
	var input []byte
	if len(args) >= 2 {
		if args[1].Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		var invalid bool
		input, invalid = decodeBinaryString(args[1].Str())
		if invalid || bytes.IndexByte(input, 0) >= 0 {
			return types.Err(types.E_INVARG)
		}
	}
	// The argument checks above use only caller input. Check authority before
	// resolving the program so a denied call cannot observe filesystem state.
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	resolvedPath, failureMessage := resolveExecProgram(program)
	if failureMessage != "" {
		return types.Raise(types.NewErr(types.E_INVARG), failureMessage, types.NewInt(0))
	}

	t := ctx.Task
	host := hostOf(ctx)
	if t != nil && host.TaskManager == nil {
		return types.Err(types.E_INVARG)
	}
	parent := host.RuntimeContext
	if parent == nil {
		parent = context.Background()
	}
	limit := defaultMaxStringConcat
	if ctx.Context != nil {
		limit = ctx.MaxStringConcat
	}
	if ctx.Session != nil {
		if effective := ctx.Session.maxStringConcatFor(ctx.Context); effective > 0 {
			limit = effective
		}
	}

	// Every check that can fail without starting a process has passed. Only
	// now does exec cross the irreversible-effect boundary, so a failing exec
	// takes no commit gate and leaves the attempt re-runnable.
	if ctx.Context != nil {
		if !beginIrreversible(ctx, "exec") {
			return abortedAttempt()
		}
		ctx.IrreversibleSideEffect = true
	}

	if t == nil {
		// No task context (shouldn't happen in normal execution) — fall back to synchronous
		return execCommandWithContext(parent, resolvedPath, cmdArgs, input, environment, limit)
	}

	// Like Toast, exec has no time limit: the task waits until the child
	// exits, or until kill_task or runtime shutdown cancels this context.
	execCtx, execCancel := context.WithCancel(parent)
	if !t.SuspendExec(filepath.ToSlash(filepath.Join("executables", program)), execCancel) {
		execCancel()
		return types.Err(types.E_INVARG)
	}

	// Launch subprocess in background goroutine
	go func() {
		defer execCancel()
		started := time.Now()
		result := execCommandWithContext(execCtx, resolvedPath, cmdArgs, input, environment, limit)
		slog.Debug("external command completed", slog.Int64("task_id", t.ID),
			slog.String("command", program), slog.Duration("elapsed", time.Since(started)))

		// Deliver result to the task and transition it to Queued
		if result.IsNormal() {
			t.CompleteExec(result.Val)
		} else if result.Error == types.E_QUOTA {
			t.CompleteExec(types.NewErr(types.E_QUOTA))
		} else {
			// On exec error, deliver an error list so the MOO code sees a clean result
			// rather than propagating a Go-level error. Use exit code -1.
			errResult := []types.Value{
				types.NewInt(-1),
				types.NewStr(""),
				types.NewStr(""),
			}
			t.CompleteExec(types.NewList(errResult))
		}
	}()

	// Return FlowSuspend so the VM yields
	return types.Suspend(-1)
}

// validExecProgramPath checks syntax without consulting the filesystem.
func validExecProgramPath(program string) bool {
	if program == "" || program[0] == '/' || strings.HasPrefix(program, "..") ||
		strings.Contains(program, "/.") || strings.Contains(program, "./") {
		return false
	}
	return runtime.GOOS != "windows" || (program[0] != '\\' && (len(program) < 2 || program[1] != ':') &&
		!strings.Contains(program, "\\.") && !strings.Contains(program, ".\\"))
}

// resolveExecProgram looks up a validated path in the executables directory.
// On failure it returns the MOO E_INVARG message.
func resolveExecProgram(program string) (path, failureMessage string) {
	var candidates []string
	if runtime.GOOS == "windows" {
		pathExt := os.Getenv("PATHEXT")
		if pathExt == "" {
			pathExt = ".COM;.EXE;.BAT;.CMD"
		}
		for ext := range strings.SplitSeq(pathExt, ";") {
			if ext != "" {
				candidates = append(candidates, program+ext)
			}
		}
	}

	failureMessage = "Does not exist"
	for _, candidate := range append(candidates, program) {
		fullPath := filepath.Join("executables", candidate)
		info, err := os.Stat(fullPath)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() {
			return fullPath, ""
		}
		failureMessage = "Is not a file"
	}
	return "", failureMessage
}

// execCommandWithContext runs a command with the given context and returns {exit_code, stdout, stderr}.
// The context controls cancellation (for kill_task).
func execCommandWithContext(ctx context.Context, program string, args []string, input []byte, environment []string, limit int) types.Result {
	var cmdProgram string
	var cmdArgs []string

	// On Windows, check if this is a batch file that needs cmd.exe
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(program)
		if strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".cmd") {
			// Run batch files through cmd.exe
			cmdProgram = "cmd.exe"
			// Build args: /c "path\to\file.bat" arg1 arg2
			cmdArgs = append([]string{"/c", program}, args...)
		} else {
			cmdProgram = program
			cmdArgs = args
		}
	} else {
		cmdProgram = program
		cmdArgs = args
	}

	// Create command with context
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, cmdProgram, cmdArgs...)
	// A descendant can keep an inherited pipe open after the direct child exits.
	cmd.WaitDelay = time.Second
	cmd.Env = environment

	stdout := execOutput{limit: limit, cancel: cancel}
	stderr := execOutput{limit: limit, cancel: cancel}
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	if stdout.overflow || stderr.overflow {
		return types.Err(types.E_QUOTA)
	}
	if ctx.Err() != nil {
		return types.Err(types.E_INVARG)
	}

	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			// Command not found or other error - return E_INVARG per spec
			return types.Err(types.E_INVARG)
		}
	}

	// Return {exit_code, stdout, stderr}
	result := []types.Value{
		types.NewInt(int64(exitCode)),
		types.NewStr(stdout.text.String()),
		types.NewStr(stderr.text.String()),
	}
	return types.Ok(types.NewList(result))
}

// execOutput retains the encoded bytes of one binary output stream.
type execOutput struct {
	text     strings.Builder
	limit    int
	cancel   context.CancelFunc
	overflow bool
}

func (out *execOutput) Write(data []byte) (int, error) {
	for i, b := range data {
		encodeByte(&out.text, b)
		if out.limit > 0 && out.text.Len() > out.limit {
			out.overflow = true
			out.cancel()
			return i + 1, fmt.Errorf("exec output exceeds string limit")
		}
	}
	return len(data), nil
}

// builtinTime implements time()
// Returns the current time as a Unix timestamp (seconds since epoch)
func builtinTime(ctx *Execution, args []types.Value) types.Result {
	return types.Ok(types.NewInt(time.Now().Unix()))
}

// builtinFtime implements ftime([time])
// Returns current time as float (seconds since epoch with fractional seconds)
// If an argument is provided, Toast returns its monotonic process clock.
var ftimeEpoch = time.Now()

func builtinFtime(ctx *Execution, args []types.Value) types.Result {
	if len(args) == 0 {
		now := time.Now()
		secs := float64(now.Unix()) + float64(now.Nanosecond())/1e9
		return types.Ok(types.NewFloat(secs))
	} else if len(args) == 1 {
		if args[0].Type() != types.TYPE_INT {
			return types.Err(types.E_TYPE)
		}
		return types.Ok(types.NewFloat(time.Since(ftimeEpoch).Seconds()))
	}
	return types.Err(types.E_ARGS)
}

// builtinCtime implements ctime([time])
// Converts a Unix timestamp to a human-readable string
func builtinCtime(ctx *Execution, args []types.Value) types.Result {
	timestamp := time.Now().Unix()
	if len(args) == 1 {
		if args[0].Type() == types.TYPE_INT {
			timestamp = args[0].Int()
		} else {
			return types.Err(types.E_TYPE)
		}
	}
	const maxCtime = int64(2147483647) * 31536000
	if timestamp < -maxCtime {
		return types.Err(types.E_INVARG)
	}
	if timestamp > maxCtime {
		timestamp = maxCtime
	}
	t := time.Unix(timestamp, 0)
	// MOO format matches Toast's ctime: "Sun Dec 26 22:30:00 2025 MST" — the
	// local timezone abbreviation is appended. Go's _2 gives a space-padded day.
	return types.Ok(types.NewStr(t.Format("Mon Jan _2 15:04:05 2006 MST")))
}

// builtinServerVersion implements server_version([key])
func builtinServerVersion(ctx *Execution, args []types.Value) types.Result {
	return serverVersion(ctx, args, serverBuild())
}

// serverBuild is the running executable's identity, which cannot change while
// it runs. buildinfo.Current parses the embedded module data on every call,
// so it is read once.
var serverBuild = sync.OnceValue(buildinfo.Current)

func serverVersion(ctx *Execution, args []types.Value, build buildinfo.Info) types.Result {
	if len(args) == 0 {
		return types.Ok(types.NewStr(build.String))
	}

	options := ctx.RuntimeOptions
	featureNames := options.FeatureNames()
	if ctx.Registry != nil {
		for feature := range ctx.Registry.Presence() {
			featureNames = append(featureNames, feature)
		}
		sort.Strings(featureNames)
	}
	featureValues := make([]types.Value, 0, len(featureNames))
	for _, feature := range featureNames {
		featureValues = append(featureValues, types.NewStr(feature))
	}
	features := types.NewList(featureValues)
	// Toast declares SAVE_FINISHED_TASKS (the default record limit) only in
	// builds that have finished_tasks(), and #-1 otherwise.
	saveFinishedTasks := types.NewObj(-1)
	if ctx.Registry != nil && ctx.Registry.Has("finished_tasks") {
		saveFinishedTasks = types.NewInt(DefaultFinishedTasksLimit)
	}
	optionInfo := types.NewList([]types.Value{
		versionPair("NETWORK_PROTOCOL", types.NewStr("NP_TCP")),
		versionPair("OUTBOUND_NETWORK", types.NewStr(boolOptionState(options.OutboundNetwork))),
		versionPair("PROMOTE_NUMBERS", types.NewStr(boolOptionState(options.PromoteNumbers))),
		versionPair("MAX_QUEUED_OUTPUT", types.NewInt(defaultMaxQueuedOutput)),
		versionPair("MAX_QUEUED_INPUT", types.NewInt(MaxQueuedInput)),
		versionPair("MAX_LINE_BYTES", types.NewInt(MaxLineBytes)),
		// Toast gives a macro defined as 0 this shape.
		versionPair("PLAYER_HUH", types.NewList([]types.Value{types.NewInt(0)})),
		// Barn integers are always 64-bit; Toast reports an undefined option as #-1.
		versionPair("ONLY_32_BITS", types.NewObj(-1)),
		versionPair("SAVE_FINISHED_TASKS", saveFinishedTasks),
		// Barn's own compiled defaults, declared under ToastStunt's options.h
		// names and in Toast's order. Toast declares the seconds limits as
		// integers.
		versionPair("DEFAULT_MAX_STACK_DEPTH", types.NewInt(defaultMaxStackDepth)),
		versionPair("DEFAULT_FG_TICKS", types.NewInt(defaultFgTicks)),
		versionPair("DEFAULT_BG_TICKS", types.NewInt(defaultBgTicks)),
		versionPair("DEFAULT_FG_SECONDS", types.NewInt(int64(defaultFgSeconds))),
		versionPair("DEFAULT_BG_SECONDS", types.NewInt(int64(defaultBgSeconds))),
		versionPair("DEFAULT_MAX_STRING_CONCAT", types.NewInt(defaultMaxStringConcat)),
		versionPair("MIN_STRING_CONCAT_LIMIT", types.NewInt(minStringConcatLimit)),
		versionPair("DEFAULT_MAX_LIST_VALUE_BYTES", types.NewInt(defaultMaxListValueBytes)),
		versionPair("MIN_LIST_VALUE_BYTES_LIMIT", types.NewInt(minListValueBytesLimit)),
		versionPair("DEFAULT_MAX_MAP_VALUE_BYTES", types.NewInt(defaultMaxMapValueBytes)),
		versionPair("MIN_MAP_VALUE_BYTES_LIMIT", types.NewInt(minMapValueBytesLimit)),
		versionPair("RUNTIME", types.NewStr(runtime.Version())),
		versionPair("ARCHITECTURE", types.NewStr(runtime.GOARCH)),
	})
	vcs, revision := build.VCS, build.Revision
	if vcs == "" {
		vcs = "unknown"
	}
	if revision == "" {
		revision = "unknown"
	}
	osName := runtime.GOOS
	switch osName {
	case "linux":
		osName = "Linux"
	case "darwin":
		osName = "Darwin"
	case "windows":
		osName = "Windows"
	}
	sourceInfo := types.NewList([]types.Value{
		versionPair("vcs", types.NewStr(vcs)),
		versionPair("commit", types.NewStr(revision)),
		versionPair("modified", types.NewStr(strconv.FormatBool(build.Modified))),
	})
	versionInfo := []types.Value{
		versionPair("major", types.NewInt(build.Major)),
		versionPair("minor", types.NewInt(build.Minor)),
		versionPair("release", types.NewInt(build.Patch)),
		versionPair("ext", types.NewStr(versionExtension(build))),
		versionPair("string", types.NewStr(build.String)),
		versionPair("os", types.NewStr(osName)),
		versionPair("features", features),
		versionPair("options", optionInfo),
		versionPair("source", sourceInfo),
	}
	all := types.NewList(versionInfo)

	if len(args) != 1 {
		return types.Err(types.E_ARGS)
	}

	if args[0].Type() != types.TYPE_STR {
		return types.Ok(all)
	}

	path := args[0].Str()
	if path == "" {
		return types.Ok(all)
	}
	// Barn historically accepted dot-separated option lookups. Keep that
	// established spelling while using ToastStunt's slash hierarchy internally.
	if strings.HasPrefix(path, "options.") {
		path = "options/" + strings.TrimPrefix(path, "options.")
	}
	if value, ok := lookupVersionPath(all, path); ok {
		return types.Ok(value)
	}
	return types.Err(types.E_INVARG)
}

func versionPair(name string, value types.Value) types.Value {
	return types.NewList([]types.Value{types.NewStr(name), value})
}

func versionExtension(build buildinfo.Info) string {
	version := strings.TrimPrefix(strings.TrimSpace(build.String), "v")
	core := fmt.Sprintf("%d.%d.%d", build.Major, build.Minor, build.Patch)
	if strings.HasPrefix(version, core) {
		return strings.TrimPrefix(version, core)
	}
	if build.Prerelease == "" {
		return ""
	}
	return "-" + build.Prerelease
}

func lookupVersionPath(root types.Value, path string) (types.Value, bool) {
	current := root
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if segment == "" {
			if i == len(segments)-1 && i > 0 {
				return current, true
			}
			return types.Value{}, false
		}
		if current.Type() != types.TYPE_LIST {
			return types.Value{}, false
		}

		found := false
		for _, entry := range current.Elements() {
			switch entry.Type() {
			case types.TYPE_STR:
				if entry.Str() == segment {
					current = entry
					found = true
				}
			case types.TYPE_LIST:
				pair := entry.Elements()
				if len(pair) == 2 && pair[0].Type() == types.TYPE_STR && pair[0].Str() == segment {
					current = pair[1]
					found = true
				}
			}
			if found {
				break
			}
		}
		if !found {
			return types.Value{}, false
		}
	}
	return current, true
}

func boolOptionState(v bool) string {
	if v {
		return "ON"
	}
	return "OFF"
}

// builtinServerLog implements server_log(message [, severity]).
// Logs a message to the server log. Requires wizard permissions.
func builtinServerLog(ctx *Execution, args []types.Value) types.Result {
	if len(args) < 1 {
		return types.Err(types.E_ARGS)
	}

	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	if args[0].Type() != types.TYPE_STR {
		return types.Err(types.E_TYPE)
	}
	const toastErrorLevel = 7
	var severity int64
	if len(args) == 2 {
		arg := args[1]
		if arg.Type() == types.TYPE_INT && arg.Int() >= 0 && arg.Int() <= toastErrorLevel {
			severity = arg.Int()
		} else if arg.Truthy() {
			severity = toastErrorLevel
		}
	}
	level := slog.LevelInfo
	switch severity {
	case 5:
		level = slog.LevelInfo + 2 // Notice falls between info and warning.
	case 6:
		level = slog.LevelWarn
	case toastErrorLevel:
		level = slog.LevelError
	}
	// Capture the activation now. The VM can reuse args and unwind this frame
	// before the slice commits.
	logger, message := ctx.Logger(), args[0].Str()
	return publishOnCommit(ctx, "server_log", nil, func() {
		logger.LogAttrs(context.Background(), level, message,
			slog.String("src", "server_log"), slog.Int64("toast_level", severity))
	})
}

// builtinLoadServerOptions implements load_server_options()
// Reloads server configuration from $server_options object.
// Reads properties like max_string_concat and caches them globally.
// Requires wizard permissions.
func builtinLoadServerOptions(ctx *Execution, args []types.Value) types.Result {
	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	// Load server options from $server_options object into global cache.
	ctx.Session.LoadServerOptionsForTask(ctx)
	// Refresh the protected-builtin flags from the same $server_options object,
	// mirroring Toast's load_server_protect_function_flags().
	ctx.Session.LoadProtectedBuiltinsForTask(ctx)

	// Toast's bf_load_server_options returns no_var_pack(): always 0, never a
	// count of what was loaded (functions.cc).
	return types.Ok(types.NewInt(0))
}

// builtinVerbCacheStats implements verb_cache_stats()
// Returns a compatibility structure where element 5 is a 17-int stats vector.
func builtinVerbCacheStats(ctx *Execution, args []types.Value) types.Result {
	store := ctx.Store

	if len(args) != 0 {
		return types.Err(types.E_ARGS)
	}
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	if !beginIrreversible(ctx, "verb_cache_stats") {
		return abortedAttempt()
	}
	ctx.IrreversibleSideEffect = true
	stats := store.ConsumeVerbCacheStats()
	statsVals := make([]types.Value, len(stats))
	for i, v := range stats {
		statsVals[i] = types.NewInt(v)
	}

	compat := []types.Value{
		types.NewInt(0),
		types.NewInt(0),
		types.NewInt(0),
		types.NewInt(0),
		types.NewList(statsVals),
	}
	return types.Ok(types.NewList(compat))
}

// builtinResetMaxObject implements reset_max_object()
// Recomputes max/high-water object IDs from current live objects.
func builtinResetMaxObject(ctx *Execution, args []types.Value) types.Result {
	if len(args) != 0 {
		return types.Err(types.E_ARGS)
	}
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	if res, ok := beforeCoarse(ctx, "reset_max_object"); !ok {
		return res
	}
	readTxn(ctx).ResetMaxObject()
	markLiveStoreMutated(ctx)
	return types.Ok(types.NewInt(0))
}

func builtinUsage(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	stats := readProcessUsage()
	loads := make([]types.Value, len(stats.loadAverage))
	for i, load := range stats.loadAverage {
		loads[i] = types.NewInt(load)
	}
	result := []types.Value{
		types.NewList(loads),
		types.NewFloat(stats.userSeconds),
		types.NewFloat(stats.systemSeconds),
		types.NewInt(stats.minorFaults), types.NewInt(stats.majorFaults),
		types.NewInt(stats.inputBlocks), types.NewInt(stats.outputBlocks),
		types.NewInt(stats.voluntarySwitches), types.NewInt(stats.involuntarySwitches),
		types.NewInt(stats.signals),
	}
	return types.Ok(types.NewList(result))
}

func builtinMallocStats(ctx *Execution, args []types.Value) types.Result {
	samples := [...]metrics.Sample{
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/gc/heap/allocs:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/heap/allocs:objects"},
		{Name: "/gc/heap/frees:objects"},
		{Name: "/gc/heap/tiny/allocs:objects"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(samples[:])
	heapAlloc := samples[0].Value.Uint64()
	// ReadMemStats historically included tiny allocations in both counts.
	tinyAllocs := samples[5].Value.Uint64()
	result := []types.Value{
		types.NewInt(int64(heapAlloc)),
		types.NewInt(int64(samples[1].Value.Uint64())),
		types.NewInt(int64(samples[2].Value.Uint64())),
		types.NewInt(int64(samples[3].Value.Uint64() + tinyAllocs)),
		types.NewInt(int64(samples[4].Value.Uint64() + tinyAllocs)),
		types.NewInt(int64(heapAlloc)),
		types.NewInt(int64(uint32(samples[6].Value.Uint64()))),
	}
	return types.Ok(types.NewList(result))
}

func builtinMemoryUsage(ctx *Execution, args []types.Value) types.Result {
	stats, err := readProcessMemory()
	if err != nil {
		return types.Err(processMemoryErrorCode(err))
	}
	vals := []int64{
		stats.total, stats.resident, stats.shared, stats.text, stats.data,
	}
	out := make([]types.Value, len(vals))
	for i, v := range vals {
		out[i] = types.NewFloat(float64(v))
	}
	return types.Ok(types.NewList(out))
}

func builtinLogCacheStats(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	store, logger := ctx.Store, ctx.Logger()
	return publishOnCommit(ctx, "log_cache_stats", nil, func() { store.LogVerbCacheStats(logger) })
}

func builtinDbDiskSize(ctx *Execution, args []types.Value) types.Result {
	measure := hostOf(ctx).DatabaseDiskSize
	if measure == nil {
		return types.Raise(types.NewErr(types.E_QUOTA), "No database file(s) available", types.NewInt(0))
	}
	size, err := measure()
	if err != nil {
		return types.Raise(types.NewErr(types.E_QUOTA), "No database file(s) available", types.NewInt(0))
	}
	return types.Ok(types.NewInt(size))
}

// builtinDumpDatabase requests a checkpoint once the calling task's writes have
// committed. Toast's bf_dump_database only sets checkpoint_requested; its main
// loop runs #0:checkpoint_started and the dump after the task has returned, so
// the hooks and the dump always follow the caller's writes. Barn's server loop
// acts on a request at once, so the request is a commit-deferred effect: a
// request sent mid-task let the checkpoint_started hook commit before the
// caller, whose commit then lost validation with an uncatchable E_INVARG.
func builtinDumpDatabase(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	dump := hostOf(ctx).Checkpoint
	programmer := ctx.Programmer
	request := func() {
		// The "CHECKPOINTING" wording is Toast's and is asserted by the conformance
		// suite (server/dump_database.yaml): the message text is part of the contract,
		// so the structured attrs are additive rather than a replacement.
		slog.Info("CHECKPOINTING: dump_database() requested",
			slog.Int64("programmer", int64(programmer)))
		if dump != nil {
			if err := dump(); err != nil {
				slog.Error("dump_database() failed", slog.Any("err", err))
			}
		}
	}
	if txn := readTxn(ctx); txn == nil || txn.IsDirect() {
		// A direct transaction (the dbtool eval path) has no commit boundary to
		// defer to.
		request()
	} else {
		enqueuePendingEffect(ctx, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: request})
	}
	// Toast returns 0 whether or not the checkpoint succeeds.
	return types.Ok(types.NewInt(0))
}

func builtinBackgroundTest(ctx *Execution, args []types.Value) types.Result {
	delay := args[1].Int()
	if delay < 0 {
		return types.Err(types.E_INVARG)
	}
	if !threadedCallAllowed(ctx) {
		return types.Err(types.E_QUOTA)
	}
	if delay == 0 || !threadedCall(ctx) {
		return types.Ok(args[0])
	}
	if delay > math.MaxInt64/int64(time.Second) {
		return types.Err(types.E_INVARG)
	}
	caller := ctx.Task
	runtimeContext := hostOf(ctx).RuntimeContext
	if runtimeContext == nil {
		runtimeContext = context.Background()
	}
	duration := time.Duration(delay) * time.Second
	result := args[0]
	return runInBackground(ctx, func() types.Result {
		timer := time.NewTimer(duration)
		defer timer.Stop()
		select {
		case <-timer.C:
			return types.Ok(result)
		case <-caller.KillContext().Done():
			return types.Err(types.E_INTRPT)
		case <-runtimeContext.Done():
			return types.Err(types.E_INTRPT)
		}
	}, result)
}

func builtinShutdown(ctx *Execution, args []types.Value) types.Result {
	// ToastStunt's shutdown accepts an optional (message, panic) pair; the
	// permission check happens after argument validation.
	if len(args) > 2 {
		return types.Err(types.E_ARGS)
	}
	message := ""
	if len(args) >= 1 {
		if args[0].Type() != types.TYPE_STR {
			return types.Err(types.E_TYPE)
		}
		message = args[0].Str()
	}
	unclean := false
	if len(args) == 2 {
		unclean = args[1].Truthy()
	}
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	if shutdown := hostOf(ctx).Shutdown; shutdown != nil {
		// The host coordinates the gate itself. Mark the attempt before the
		// callback, which can begin shutdown even when it returns an error.
		if ctx.Context != nil {
			ctx.IrreversibleSideEffect = true
		}
		if err := shutdown(ctx, message, unclean); err != nil {
			return types.Err(types.E_INVARG)
		}
	}
	return types.Ok(types.NewInt(0))
}

func builtinReadStdin(ctx *Execution, args []types.Value) types.Result {
	t := ctx.Task
	if t == nil {
		return types.Err(types.E_INVARG)
	}
	stdin := hostOf(ctx).ProcessStdin
	if stdin == nil {
		return types.Err(types.E_INVARG)
	}
	mgr := taskManagerOf(ctx)
	if mgr == nil {
		return types.Err(types.E_INVARG)
	}
	t.SuspendIndefiniteWithWakeErrorValue()
	if !stdin.ReadLineAsync(t) {
		return types.Err(types.E_INVARG)
	}
	return types.Suspend(-1)
}

func systemDescriptors() []Descriptor {
	return []Descriptor{
		function("background_test", Ambient, builtinBackgroundTest, 2, 2, 2, 0).plainArityError().withCapability(config.BackgroundTasks),
		function("db_disk_size", Ambient, builtinDbDiskSize, 0, 0),
		function("dump_database", Ambient, builtinDumpDatabase, 0, 0),
		function("getenv", Ambient, builtinGetenv, 1, 1, 2).repeatable(),
		function("read_stdin", Ambient, builtinReadStdin, 0, 0).hidden().withEffect(Irreversible).withCapability(config.ProcessStdin),
		spellcheckDescriptor(),
		function("shutdown", Ambient, builtinShutdown, 0, 2, 2, -1).withEffect(ImplementationOwned),
		function("task_local", Ambient, builtinTaskLocal, 0, 0),
		function("set_task_local", Ambient, builtinSetTaskLocal, 1, 1, -1),
		function("task_id", Ambient, builtinTaskID, 0, 0).repeatable(),
		function("ticks_left", Ambient, builtinTicksLeft, 0, 0),
		function("seconds_left", Ambient, builtinSecondsLeft, 0, 0),
		function("usage", Ambient, builtinUsage, 0, 0),
		function("malloc_stats", Ambient, builtinMallocStats, 0, 0).plainArityError().withCapability(config.AllocatorStats),
		function("memory_usage", Ambient, builtinMemoryUsage, 0, 0),
		function("log_cache_stats", Ambient, builtinLogCacheStats, 0, 0).withEffect(ImplementationOwned),
		function("exec", Ambient, builtinExec, 1, 3, 4, 2, 4).withEffect(ImplementationOwned),
		function("server_log", Ambient, builtinServerLog, 1, 2, 2, -1).withEffect(ImplementationOwned),
		function("server_version", Ambient, builtinServerVersion, 0, 1, -1).repeatable(),
		function("time", Ambient, builtinTime, 0, 0).repeatable(),
		function("ftime", Ambient, builtinFtime, 0, 1, 0).repeatable(),
		function("ctime", Ambient, builtinCtime, 0, 1, 0).repeatable(),
		function("load_server_options", Ambient, builtinLoadServerOptions, 0, 0),
		function("verb_cache_stats", Ambient, builtinVerbCacheStats, 0, 0).withEffect(ImplementationOwned),
		function("reset_max_object", Ambient, builtinResetMaxObject, 0, 0).withEffect(ImplementationOwned),
	}
}
