package engine

import (
	"encoding/json"
	"errors"
	"expvar"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/buildinfo"
	"github.com/MongooseMoo/barn/internal/replay"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

const replayVersion = 1
const replaySizeLimit = 64 << 20

var replayOutcomes = expvar.NewMap("barn.replay_capture")

type replayStart struct {
	ID, Ticks                                             int64
	Player, Programmer, This, VerbLoc, Caller, Dobj, Iobj types.ObjID
	Verb, Argstr, Dobjstr, Prepstr, Iobjstr               string
	Args                                                  []string
	Source, Names                                         []string
	Wizard, Debug                                         bool
}

type replayBundle struct {
	Version                          int
	Revision, GoVersion              string
	Start                            replayStart
	PromoteNumbers, ValidIncarnation bool
	ProtectWaifSlots                 bool
	RespondToWaifs                   bool
	JSONDiagnostics                  bool
	OfflineURLCoding                 bool
	Capabilities                     config.Capabilities
	Options                          task.PendingServerOptions
	Images                           []dbstore.ReplayImage
	ReadIDs                          []types.ObjID
	Ambient                          []replay.Call
	Error                            types.ErrorCode
	Traceback                        []string
	Frames                           []replayFrame
	Ticks                            int64
}

type replayFrame struct {
	This, Player, Programmer, Caller, VerbLoc types.ObjID
	Verb, StoredVerb, Builtin, Source         string
	Line, BuiltinPC                           int
	ServerInitiated, Eval, Native             bool
}

type replayPlayback struct {
	allowed map[types.ObjID]struct{}
	tape    replay.Tape
	result  types.Result
	ticks   int64
	err     error
}

type replayAttempt struct {
	txn     *dbstore.StoreTxn
	reads   *dbstore.ReplayReads
	tape    replay.Tape
	options builtins.ReplayOptions
}

// EnableReplayCapture configures the runtime before serving any tasks.
func (s *Runtime) EnableReplayCapture(logDir string) error {
	if logDir == "" {
		return fmt.Errorf("replay capture requires a log directory")
	}
	dir := filepath.Join(logDir, "replay")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	s.replayDir = dir
	return nil
}

func (s *Runtime) beginReplayAttempt(t *Task, ctx *task.Context) *replayAttempt {
	if t.playback != nil {
		ctx.ReplayTape = &t.playback.tape
		return &replayAttempt{txn: ctx.StoreTxn, reads: ctx.StoreTxn.TraceReplayReads(t.playback.allowed)}
	}
	if t.replayStart == nil || t.VM() != nil {
		return nil
	}
	capture := &replayAttempt{
		txn: ctx.StoreTxn, reads: ctx.StoreTxn.TraceReplayReads(nil),
		options: s.session.ReplayOptions(),
	}
	ctx.ReplayTape = &capture.tape
	return capture
}

func (s *Runtime) captureReplay(t *Task, ctx *task.Context, capture *replayAttempt, result types.Result, ticks int64, committed, forked bool) {
	if s.replayDir == "" || result.Flow != types.FlowException || result.Unreported {
		return
	}
	refuse := func(reason string) {
		t.replayNote = "ineligible: " + reason
		replayOutcomes.Add(reason, 1)
	}
	switch {
	case !committed:
		refuse("commit failure")
	case result.Reason == types.ExceptionReasonSecondsBudget:
		refuse("seconds limit")
	case result.Reason != types.ExceptionReasonUnknown:
		refuse("native exception")
	case !t.FromCommand || t.IsForked:
		refuse("not foreground command")
	case capture == nil:
		refuse("resumed command")
	case ctx.LiveStoreMutated:
		refuse("live store mutation")
	case ctx.IrreversibleSideEffect || len(ctx.PendingEffects) != 0:
		refuse("external effects")
	case forked:
		refuse("forked child")
	case capture.txn != ctx.StoreTxn:
		refuse("renewed transaction")
	case capture.options != s.session.ReplayOptions():
		refuse("changed server options")
	case capture.txn.ReplayReadWaif():
		refuse("waif read")
	case capture.reads.ReadAnonymous():
		refuse("anonymous object read")
	case capture.tape.Err() != nil:
		refuse(capture.tape.Err().Error())
	default:
		images, err := capture.reads.Images()
		if err != nil {
			refuse("unsupported object image")
			return
		}
		info := buildinfo.Current()
		bundle := replayBundle{
			Version: replayVersion, Revision: info.Revision, GoVersion: info.GoVersion, Start: *t.replayStart,
			PromoteNumbers: s.options.PromoteNumbers, ValidIncarnation: s.options.ValidIncarnation,
			ProtectWaifSlots: s.options.ProtectWaifSlots, RespondToWaifs: s.options.RespondToWaifs,
			JSONDiagnostics: s.options.JSONDiagnostics, OfflineURLCoding: s.options.OfflineURLCoding,
			Capabilities: s.options.Capabilities(), Options: capture.options.Snapshot(),
			Images: images, Ambient: capture.tape.Calls, Error: result.Error,
			Traceback: replayTraceback(result), Ticks: ticks,
			Frames: replayFrames(result.CallStack),
		}
		bundle.ReadIDs = make([]types.ObjID, len(images))
		for i, image := range images {
			bundle.ReadIDs[i] = image.ID
		}
		path, err := s.writeReplayBundle(bundle)
		if err != nil {
			slog.Warn("replay capture failed", "task_id", t.ID, "err", err)
			refuse("bundle write failed")
			return
		}
		t.replayNote = path
		replayOutcomes.Add("captured", 1)
	}
}

func replayTraceback(result types.Result) []string {
	stack := types.ExpandBuiltinFrames(result.CallStack)
	slices.Reverse(stack)
	return task.FormatTraceback(stack, result.ErrorMessage())
}

func replayFrames(stack []types.ActivationFrame) []replayFrame {
	frames := make([]replayFrame, 0, len(stack))
	for _, frame := range stack {
		frames = append(frames, replayFrame{
			This: frame.This, Player: frame.Player, Programmer: frame.Programmer,
			Caller: frame.Caller, VerbLoc: frame.VerbLoc, Verb: frame.Verb,
			StoredVerb: frame.TracebackVerb(), Builtin: frame.BuiltinCaller, Source: frame.SourceLine,
			Line: frame.LineNumber, BuiltinPC: frame.BuiltinPC, ServerInitiated: frame.ServerInitiated,
			Eval: frame.IsEvalFrame, Native: frame.IsBuiltinFrame,
		})
	}
	return frames
}

func (s *Runtime) writeReplayBundle(bundle replayBundle) (string, error) {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	file, err := os.CreateTemp(s.replayDir, ".capture-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if err := os.Remove(file.Name()); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("failed to remove temporary replay bundle", "err", err)
		}
	}()
	err = json.NewEncoder(file).Encode(bundle)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	stat, err := os.Stat(file.Name())
	if err != nil {
		return "", err
	}
	if stat.Size() > replaySizeLimit {
		return "", fmt.Errorf("replay bundle exceeds size limit")
	}
	path := filepath.Join(s.replayDir, fmt.Sprintf("replay-%s-%d.json",
		time.Now().UTC().Format("20060102T150405.000000000Z"), bundle.Start.ID))
	if err := os.Rename(file.Name(), path); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(s.replayDir)
	if err != nil {
		return "", err
	}
	var bundles []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "replay-") && strings.HasSuffix(entry.Name(), ".json") {
			bundles = append(bundles, entry.Name())
		}
	}
	for _, old := range bundles[:max(0, len(bundles)-20)] {
		if err := os.Remove(filepath.Join(s.replayDir, old)); err != nil {
			return "", err
		}
	}
	return path, nil
}

// Replay runs one bundle through the normal foreground slice executor in a
// private store. It compares that slice before any commit or completion hook.
func Replay(input io.Reader) error {
	limited := &io.LimitedReader{R: input, N: replaySizeLimit + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	var bundle replayBundle
	if err := decoder.Decode(&bundle); err != nil {
		return fmt.Errorf("read replay bundle: %w", err)
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || limited.N == 0 {
		return fmt.Errorf("invalid replay bundle size or trailing data")
	}
	info := buildinfo.Current()
	if bundle.Version != replayVersion || bundle.Revision != info.Revision || bundle.GoVersion != info.GoVersion {
		return fmt.Errorf("replay bundle has a different format or executable identity")
	}
	start := bundle.Start
	if start.ID <= 0 || start.Ticks <= 0 || start.Verb == "" || len(start.Source) == 0 || bundle.Ticks < 0 {
		return fmt.Errorf("invalid replay task start or tick count")
	}
	world, allowed, err := dbstore.StoreFromReplayImages(bundle.Images)
	if err != nil {
		return err
	}
	for i, id := range bundle.ReadIDs {
		if _, ok := allowed[id]; !ok {
			return fmt.Errorf("unrecorded read of object #%d", id)
		}
		if i > 0 && bundle.ReadIDs[i-1] >= id {
			return fmt.Errorf("invalid replay object read list")
		}
	}
	if len(bundle.ReadIDs) != len(allowed) {
		return fmt.Errorf("invalid replay object read list")
	}
	options := config.Options{
		PromoteNumbers: bundle.PromoteNumbers, ValidIncarnation: bundle.ValidIncarnation,
		ProtectWaifSlots:    bundle.ProtectWaifSlots,
		RespondToWaifs:      bundle.RespondToWaifs,
		JSONDiagnostics:     bundle.JSONDiagnostics,
		OfflineURLCoding:    bundle.OfflineURLCoding,
		BuiltinCapabilities: &bundle.Capabilities,
	}
	runtime := NewRuntimeWithOptions(world, options)
	defer runtime.Stop()
	runtime.session.RestoreReplayOptions(&bundle.Options)
	for i, call := range bundle.Ambient {
		if !runtime.registry.IsReplayAmbient(call.Name) || call.Args == nil || (!call.Raised && call.Error != types.E_NONE) {
			return fmt.Errorf("invalid ambient builtin call %d", i+1)
		}
		if call.Value == nil {
			return fmt.Errorf("unrecorded ambient builtin result at call %d", i+1)
		}
	}
	program, diagnostics := runtime.registry.Compiler().CompileMOO(start.Source)
	if len(diagnostics) > 0 {
		return fmt.Errorf("replay verb does not compile: %s", diagnostics[0].Error())
	}
	t := NewTaskFull(start.ID, start.Player, program, start.Ticks, 0)
	runtime.populateContextDependencies(t.Context)
	t.Context.Programmer = start.Programmer
	t.Programmer, t.This, t.VerbLoc, t.Caller = start.Programmer, start.This, start.VerbLoc, start.Caller
	t.VerbName, t.Argstr, t.Args = start.Verb, start.Argstr, start.Args
	t.Dobj, t.Iobj, t.Dobjstr, t.Prepstr, t.Iobjstr = start.Dobj, start.Iobj, start.Dobjstr, start.Prepstr, start.Iobjstr
	t.launchVerb = verbLaunchMetadata{names: start.Names, debug: start.Debug, set: true}
	t.FromCommand = true
	t.playback = &replayPlayback{allowed: allowed, tape: replay.Tape{Playback: true, Calls: bundle.Ambient}}
	t.SetState(task.TaskQueued)
	runtime.taskManager.RegisterTask(t)
	if err := runtime.runTask(t); err != nil {
		return err
	}
	if t.playback.err != nil {
		return t.playback.err
	}
	got := t.playback.result
	if got.Flow != types.FlowException || got.Error != bundle.Error {
		return fmt.Errorf("replay exception differs: got flow %d %v, want %v", got.Flow, got.Error, bundle.Error)
	}
	if !slices.Equal(replayTraceback(got), bundle.Traceback) {
		return fmt.Errorf("replay traceback differs")
	}
	if !slices.Equal(replayFrames(got.CallStack), bundle.Frames) {
		return fmt.Errorf("replay traceback frames differ")
	}
	if t.playback.ticks != bundle.Ticks {
		return fmt.Errorf("replay ticks differ: got %d, want %d", t.playback.ticks, bundle.Ticks)
	}
	return nil
}
