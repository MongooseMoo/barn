package engine

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func TestReplayForegroundFailure(t *testing.T) {
	world := dbstore.NewStore()
	addServerVerbTestObject(t, world, 0, dbstore.FlagWizard)
	addServerVerbTestObject(t, world, 3, 0)
	txn := world.DirectTxn()
	if ec := txn.DefineProperty(0, "server_options", dbstore.NewProperty(types.NewObj(3), 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	if ec := txn.DefineProperty(3, "protect_abs", dbstore.NewProperty(types.NewInt(1), 0, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	world.AddVerb(0, dbstore.NewVerb([]string{"bf_abs"}, 0, dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, []string{"return 17;"}))
	parent := dbstore.NewObjectBuilder(1)
	parent.SetOwner(2)
	parent.SetProperty("amount", dbstore.NewProperty(types.NewInt(3), 2, dbstore.PropRead, false, true))
	parent.SetPropOrder([]string{"amount"})
	parent.SetPropDefsCount(1)
	if err := world.Add(parent.Build()); err != nil {
		t.Fatal(err)
	}
	player := dbstore.NewObjectBuilder(2)
	player.SetOwner(2)
	player.SetFlags(dbstore.FlagUser | dbstore.FlagWizard)
	player.SetParents([]types.ObjID{1})
	player.AppendVerb(dbstore.NewVerb([]string{"fail-normal"}, 2, dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "none", Prep: "none", That: "none"},
		[]string{`message = tostr(this.amount, " ", time(), " ", random(10), " ", valid(#999), " ", abs(-5));`,
			`this.amount = 8;`,
			`raise(E_INVARG, message);`}))
	if err := world.Add(player.Build()); err != nil {
		t.Fatal(err)
	}
	runtime := NewRuntime(world)
	defer runtime.Stop()
	runtime.Session().LoadProtectedBuiltinsFromStore(world)
	logDir := t.TempDir()
	if err := runtime.EnableReplayCapture(logDir); err != nil {
		t.Fatal(err)
	}
	cmd := command.ParseCommand("fail-normal")
	match := command.FindVerb(world, 2, 2, cmd)
	if match == nil {
		t.Fatal("command lookup failed")
	}
	if err := runtime.ExecuteVerbTaskSync(2, match, cmd, ""); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(logDir, "replay", "*.json"))
	if err != nil || len(files) != 1 {
		t.Fatalf("captured files: %v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := Replay(bytes.NewReader(data)); err != nil {
		t.Fatalf("replay: %v", err)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestReplayOfflineChild$", "-test.v")
	child.Dir = t.TempDir()
	child.Env = append(os.Environ(), "BARN_TEST_REPLAY_BUNDLE="+files[0])
	if output, err := child.CombinedOutput(); err != nil || !strings.Contains(string(output), "replay matched") {
		t.Fatalf("fresh offline process: %v: %s", err, output)
	}
	var original replayBundle
	if err := json.Unmarshal(data, &original); err != nil {
		t.Fatal(err)
	}
	if len(original.Ambient) != 4 || original.Ambient[0].Name != "time" || original.Ambient[1].Name != "random" {
		t.Fatalf("ambient tape does not start with time and random: %v", original.Ambient)
	}
	for _, tc := range []struct {
		name string
		edit func(*replayBundle)
		err  string
	}{
		{"removed inherited object", func(b *replayBundle) {
			b.Images = slices.DeleteFunc(slices.Clone(b.Images), func(i dbstore.ReplayImage) bool { return i.ID == 1 })
		}, "unrecorded read of object #1"},
		{"omitted runtime dependency", func(b *replayBundle) {
			b.Images = slices.DeleteFunc(slices.Clone(b.Images), func(i dbstore.ReplayImage) bool { return i.ID == 1 })
			b.ReadIDs = slices.DeleteFunc(slices.Clone(b.ReadIDs), func(id types.ObjID) bool { return id == 1 })
		}, "unrecorded read of object #1"},
		{"removed recorded absence", func(b *replayBundle) {
			b.Images = slices.DeleteFunc(slices.Clone(b.Images), func(i dbstore.ReplayImage) bool { return i.ID == 999 })
		}, "unrecorded read of object #999"},
		{"removed builtin", func(b *replayBundle) {
			b.Ambient = b.Ambient[:1]
		}, "unrecorded ambient builtin call 2"},
		{"removed builtin result", func(b *replayBundle) {
			b.Ambient = slices.Clone(b.Ambient)
			b.Ambient[1].Value = nil
		}, "unrecorded ambient builtin result at call 2"},
		{"changed builtin identity", func(b *replayBundle) {
			b.Ambient = slices.Clone(b.Ambient)
			b.Ambient[1].Name = "time"
		}, "different ambient builtin call 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bundle := original
			tc.edit(&bundle)
			modified, err := json.Marshal(bundle)
			if err != nil {
				t.Fatal(err)
			}
			if err := Replay(bytes.NewReader(modified)); err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Fatalf("replay error = %v, want %q", err, tc.err)
			}
		})
	}
}

func TestReplayOfflineChild(t *testing.T) {
	path := os.Getenv("BARN_TEST_REPLAY_BUNDLE")
	if path == "" {
		t.Skip("requires the parent rehearsal bundle")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := Replay(file); err != nil {
		t.Fatal(err)
	}
	t.Log("replay matched")
}

func TestReplayCaptureRefusesEffectsAndForks(t *testing.T) {
	for _, tc := range []struct {
		source, reason string
	}{
		{`server_log("ordinary replay fixture"); raise(E_INVARG);`, "external effects"},
		{`fork (60) return 0; endfork raise(E_INVARG);`, "forked child"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			world := dbstore.NewStore()
			addServerVerbTestObject(t, world, 2, dbstore.FlagUser|dbstore.FlagWizard)
			world.AddVerb(2, dbstore.NewVerb([]string{"fail-normal"}, 2, dbstore.VerbExecute|dbstore.VerbDebug,
				dbstore.VerbArgs{This: "none", Prep: "none", That: "none"}, []string{tc.source}))
			rt := NewRuntime(world)
			defer rt.Stop()
			dir := t.TempDir()
			if err := rt.EnableReplayCapture(dir); err != nil {
				t.Fatal(err)
			}
			cmd := command.ParseCommand("fail-normal")
			match := command.FindVerb(world, 2, 2, cmd)
			var id int64
			if err := rt.ExecuteVerbTaskSyncWithStart(2, match, cmd, "", func(started int64) { id = started }); err != nil {
				t.Fatal(err)
			}
			if got := rt.GetTask(id).replayNote; got != "ineligible: "+tc.reason {
				t.Errorf("reason = %q, want %q", got, tc.reason)
			}
			files, err := os.ReadDir(filepath.Join(dir, "replay"))
			if err != nil || len(files) != 0 {
				t.Fatalf("captured excluded failure: %v, %v", files, err)
			}
		})
	}
}

func TestReplayCaptureRefusalReasons(t *testing.T) {
	world := dbstore.NewStore()
	addServerVerbTestObject(t, world, 2, dbstore.FlagUser|dbstore.FlagWizard)
	if ec := world.DirectTxn().DefineProperty(2, ":amount", dbstore.NewProperty(types.NewInt(3), 2, dbstore.PropRead, false, true)); ec != types.E_NONE {
		t.Fatal(ec)
	}
	anonymous, ec := world.DirectTxn().CreateObject(nil, 2, true)
	if ec != types.E_NONE {
		t.Fatal(ec)
	}
	rt := NewRuntime(world)
	defer rt.Stop()
	dir := t.TempDir()
	if err := rt.EnableReplayCapture(dir); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		change      func(*testing.T, *Task, *task.Context, *types.Result)
		commit      bool
		omitCapture bool
	}{
		{"commit failure", nil, false, false},
		{"seconds limit", func(_ *testing.T, _ *Task, _ *task.Context, r *types.Result) {
			r.Reason = types.ExceptionReasonSecondsBudget
		}, true, false},
		{"native exception", func(_ *testing.T, _ *Task, _ *task.Context, r *types.Result) {
			r.Reason = types.ExceptionReasonTickBudget
		}, true, false},
		{"not foreground command", func(_ *testing.T, t *Task, _ *task.Context, _ *types.Result) {
			t.FromCommand = false
		}, true, false},
		{"resumed command", nil, true, true},
		{"live store mutation", func(_ *testing.T, _ *Task, ctx *task.Context, _ *types.Result) {
			ctx.LiveStoreMutated = true
		}, true, false},
		{"renewed transaction", func(_ *testing.T, _ *Task, ctx *task.Context, _ *types.Result) {
			ctx.StoreTxn = world.BeginSnapshot(0)
		}, true, false},
		{"changed server options", func(t *testing.T, _ *Task, _ *task.Context, _ *types.Result) {
			before := rt.session.ReplayOptions().Snapshot()
			t.Cleanup(func() { rt.session.RestoreReplayOptions(&before) })
			rt.session.RestoreReplayOptions(&task.PendingServerOptions{})
		}, true, false},
		{"waif read", func(t *testing.T, _ *Task, ctx *task.Context, _ *types.Result) {
			waif := types.NewWaif(2, 2)
			for range 2 {
				class, prop, syncErr, propErr := ctx.StoreTxn.FindWaifClassProperty(waif, ":amount", true)
				if syncErr != types.E_NONE || propErr != types.E_NONE || class != 2 || prop.Value.Int() != 3 {
					t.Fatalf("read WAIF amount from #%d = %v, %v / %v", class, prop.Value, syncErr, propErr)
				}
			}
		}, true, false},
		{"anonymous object read", func(t *testing.T, _ *Task, ctx *task.Context, _ *types.Result) {
			if ec := ctx.StoreTxn.ObjectExists(anonymous); ec != types.E_NONE {
				t.Fatal(ec)
			}
		}, true, false},
		{"identity-bearing ambient builtin", func(_ *testing.T, _ *Task, ctx *task.Context, _ *types.Result) {
			ctx.ReplayTape.Record("tostr", []types.Value{types.NewAnon(anonymous)}, types.Ok(types.NewStr("anonymous")))
		}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			command := NewTaskFull(1, 2, nil, 100, 0)
			command.FromCommand = true
			command.replayStart = &replayStart{}
			ctx := command.Context
			ctx.StoreTxn = world.BeginSnapshot(0)
			defer ctx.StoreTxn.Release()
			capture := rt.beginReplayAttempt(command, ctx)
			if tc.omitCapture {
				capture = nil
			}
			result := types.Err(types.E_INVARG)
			if tc.change != nil {
				tc.change(t, command, ctx, &result)
			}
			defer ctx.StoreTxn.Release()
			rt.captureReplay(command, ctx, capture, result, 1, tc.commit, false)
			if got := command.replayNote; got != "ineligible: "+tc.name {
				t.Errorf("reason = %q, want %q", got, tc.name)
			}
		})
	}
	entries, err := os.ReadDir(filepath.Join(dir, "replay"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused records = %v, %v", entries, err)
	}
}
