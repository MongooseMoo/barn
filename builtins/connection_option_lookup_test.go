package builtins

import (
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/types"
)

func TestNotifyBinaryIndependentOfOptionLock(t *testing.T) {
	conn := &stubConn{id: 7}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	setProgrammerWizard(ctx.Context, true)
	player := types.NewObj(7)
	for _, binary := range []int64{0, 1, 0, 1} {
		if got := builtinSetConnectionOption(ctx, []types.Value{player, types.NewStr("binary"), types.NewInt(binary)}); got.IsError() {
			t.Fatal(got)
		}
		mu := &ctx.Session.runtime.connectionOptions.mu
		mu.Lock()
		done := make(chan types.Result, 1)
		go func() {
			done <- builtinNotify(ctx, []types.Value{player, types.NewStr("~41")})
		}()
		select {
		case got := <-done:
			mu.Unlock()
			want := "~41"
			if binary != 0 {
				want = "A"
			}
			if got.IsError() || len(conn.sent) != 1 || conn.sent[0] != want {
				t.Fatalf("notify binary %d = %v, sent %v", binary, got, conn.sent)
			}
			conn.sent = conn.sent[:0]
		case <-time.After(2 * time.Second):
			mu.Unlock()
			<-done
			t.Fatal("notify blocked behind the session option lock")
		}
	}
	ctx.Session.ForgetConnectionOptions(7)
	if ctx.Session.ConnectionOptionTruthy(7, "binary") {
		t.Fatal("binary flag survived disconnect")
	}
}

func TestSingleConnectionOptionReadsPreserveValues(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}})
	setProgrammerWizard(ctx.Context, true)
	expected := map[string]types.Value{
		"binary": types.NewInt(0), "hold-input": types.NewInt(0),
		"client-echo": types.NewInt(1), "disable-oob": types.NewInt(0),
		"keep-alive": types.NewMap([][2]types.Value{
			{types.NewStr("enabled"), types.NewInt(0)},
			{types.NewStr("idle"), types.NewInt(300)},
			{types.NewStr("interval"), types.NewInt(120)},
			{types.NewStr("count"), types.NewInt(5)},
		}),
		"flush-command": types.NewStr(".flush"),
		"intrinsic-commands": types.NewList([]types.Value{
			types.NewStr(".program"), types.NewStr("PREFIX"), types.NewStr("SUFFIX"),
			types.NewStr("OUTPUTPREFIX"), types.NewStr("OUTPUTSUFFIX"),
		}),
	}
	for _, stored := range []bool{false, true} {
		if stored {
			ctx.Session.setConnectionOption(7, nil, "binary", types.NewInt(1))
			ctx.Session.setConnectionOption(7, nil, "flush-command", types.NewStr(".clear"))
			expected["binary"] = types.NewInt(1)
			expected["flush-command"] = types.NewStr(".clear")
		}
		for name, want := range expected {
			args := []types.Value{types.NewObj(7), types.NewStr(name)}
			for _, got := range []types.Result{admitTestBuiltin("connection_option", ctx, args), admitTestBuiltin("connection_options", ctx, args)} {
				if got.IsError() || !got.Val.Equal(want) {
					t.Fatalf("stored=%v option %q = %+v, want %v", stored, name, got, want)
				}
			}
			if got := ctx.Session.ConnectionOptionTruthy(7, name); got != want.Truthy() {
				t.Fatalf("stored=%v option %q truthiness=%v", stored, name, got)
			}
		}
		args := []types.Value{types.NewObj(7), types.NewStr("missing")}
		for _, got := range []types.Result{admitTestBuiltin("connection_option", ctx, args), admitTestBuiltin("connection_options", ctx, args)} {
			if !got.IsError() || got.Error != types.E_INVARG {
				t.Fatalf("missing option = %+v, want E_INVARG", got)
			}
		}
		if ctx.Session.ConnectionOptionTruthy(7, "missing") {
			t.Fatal("missing option was truthy")
		}
		if ctx.Session.ConnectionOptionTruthy(8, "binary") {
			t.Fatal("another player's defaults inherited this player's override")
		}
	}
}

func TestConnectionOptionSnapshotsRemainIndependent(t *testing.T) {
	first, second := NewSession(NewRegistry(), NoHost()), NewSession(NewRegistry(), NoHost())
	for _, stored := range []bool{false, true} {
		if stored {
			first.setConnectionOption(7, nil, "binary", types.NewInt(1))
		}
		snapshot := first.getConnectionOptions(7)
		snapshot["binary"] = types.NewInt(99)
		delete(snapshot, "client-echo")
		if first.ConnectionOptionTruthy(7, "binary") != stored || !first.ConnectionOptionTruthy(7, "client-echo") {
			t.Fatal("snapshot mutation changed stored options")
		}
		if second.ConnectionOptionTruthy(7, "binary") {
			t.Fatal("option state leaked across sessions")
		}
		if got := first.getConnectionOptions(7)["binary"].Int(); got != int64(map[bool]int{false: 0, true: 1}[stored]) {
			t.Fatalf("snapshot mutation changed binary to %d", got)
		}
	}
}

func TestSingleConnectionOptionConcurrentReadsAndWrites(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}})
	setProgrammerWizard(ctx.Context, true)
	ctx.Session.setConnectionOption(7, nil, "binary", types.NewInt(0))
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(3)
	go func() {
		defer workers.Done()
		<-start
		for i := 0; i < 2000; i++ {
			ctx.Session.setConnectionOption(7, nil, "binary", types.NewInt(int64(i&1)))
		}
	}()
	for range 2 {
		go func() {
			defer workers.Done()
			<-start
			args := []types.Value{types.NewObj(7), types.NewStr("binary")}
			for i := 0; i < 2000; i++ {
				_ = ctx.Session.ConnectionOptionTruthy(7, "binary")
				got := admitTestBuiltin("connection_options", ctx, args)
				if got.IsError() || got.Val.Type() != types.TYPE_INT || got.Val.Int() < 0 || got.Val.Int() > 1 {
					t.Errorf("concurrent option = %+v", got)
					return
				}
			}
		}()
	}
	close(start)
	workers.Wait()
}

func TestConnectionOptionLifetimeOrdersMutationAndForget(t *testing.T) {
	session := NewSession(NewRegistry(), NoHost())
	const connectionID int64 = 91
	done := make(chan struct{})
	if !session.setConnectionOption(connectionID, done, "binary", types.NewInt(1)) {
		t.Fatal("live mutation was skipped")
	}
	close(done)
	if session.setConnectionOption(connectionID, done, "binary", types.NewInt(0)) || !session.ConnectionOptionTruthy(connectionID, "binary") {
		t.Fatal("closed lifetime changed its existing bag")
	}
	session.ForgetConnectionOptions(connectionID)
	if session.setConnectionOption(connectionID, done, "binary", types.NewInt(1)) {
		t.Fatal("closed lifetime reported a mutation after Forget")
	}
	if _, exists := session.runtime.connectionOptions.byConnection[connectionID]; exists {
		t.Fatal("closed lifetime recreated an option bag")
	}
}

type lifetimeOptionConn struct {
	stubConn
	done  <-chan struct{}
	wakes int
}

func (c *lifetimeOptionConn) Done() <-chan struct{} { return c.done }
func (c *lifetimeOptionConn) WakeInputReader()      { c.wakes++ }

type optionDrainRecorder struct{ calls int }

func (r *optionDrainRecorder) ForceInput(types.ObjID, string, bool, func()) {
	r.calls++
}

func TestClosedOptionMutationSkipsWakeAndHeldDrain(t *testing.T) {
	const connectionID int64 = 91
	done := make(chan struct{})
	conn := &lifetimeOptionConn{stubConn: stubConn{id: connectionID}, done: done}
	ctx := ctxWithConnManager(&stubConnManager{conn: conn})
	setProgrammerWizard(ctx.Context, true)
	forcer := &optionDrainRecorder{}
	configureTestHost(ctx.Session, func(host *Host) { host.InputForcer = forcer })
	ctx.Session.setConnectionOption(connectionID, done, "hold-input", types.NewInt(1))
	if handled, _ := ctx.Session.HandleHeldInput(7, connectionID, "pending command", false); !handled {
		t.Fatal("live fixture failed to hold input")
	}
	close(done)
	ctx.Session.ForgetConnectionOptions(connectionID)
	for _, option := range []struct {
		name  string
		value int64
	}{{"binary", 1}, {"hold-input", 0}} {
		result := admitTestBuiltin("set_connection_option", ctx, []types.Value{
			types.NewObj(7), types.NewStr(option.name), types.NewInt(option.value),
		})
		// Toast bf_set_connection_option: `!h || h->disconnect_me` is E_INVARG.
		if result.Flow != types.FlowException || result.Error != types.E_INVARG {
			t.Fatalf("closed %s setter = %+v, want E_INVARG", option.name, result)
		}
	}
	if _, exists := ctx.Session.runtime.connectionOptions.byConnection[connectionID]; exists {
		t.Fatal("closed builtin recreated an option bag")
	}
	if conn.wakes != 0 || forcer.calls != 0 {
		t.Fatalf("skipped mutations performed wakes=%d, forced inputs=%d", conn.wakes, forcer.calls)
	}
	if lines := ctx.Session.drainHeldCommands(7); len(lines) != 1 || lines[0] != "pending command" {
		t.Fatalf("skipped mutation drained held commands: %q", lines)
	}
}

// Toast bf_set_connection_option (src/server.cc:2982-2988) checks permission
// before it looks the connection up.
func TestSetConnectionOptionChecksPermissionBeforeConnection(t *testing.T) {
	ctx := ctxWithConnManager(&stubConnManager{})
	ctx.Programmer = 5
	args := []types.Value{types.NewObj(7), types.NewStr("hold-input"), types.NewInt(1)}
	if result := admitTestBuiltin("set_connection_option", ctx, args); !result.IsError() || result.Error != types.E_PERM {
		t.Fatalf("nonwizard other unconnected = %+v, want E_PERM", result)
	}
	setProgrammerWizard(ctx.Context, true)
	if result := admitTestBuiltin("set_connection_option", ctx, args); !result.IsError() || result.Error != types.E_INVARG {
		t.Fatalf("wizard unconnected = %+v, want E_INVARG", result)
	}
}

var singleOptionBoolSink bool
var singleOptionResultSink types.Result
var connectionOptionsSnapshotSink map[string]types.Value

func TestSingleConnectionOptionScalarReadsDoNotAllocate(t *testing.T) {
	for _, config := range []struct {
		name      string
		stored    bool
		inherited string
		override  string
		wantFlush string
	}{
		{"default", false, ".flush", "", ".flush"},
		{"unrelated stored option", true, ".flush", "", ".flush"},
		{"inherited", false, ".clear", "", ".clear"},
		{"disabled", false, "", "", ""},
		{"explicit override", true, ".clear", ".discard", ".discard"},
	} {
		ctx := ctxWithConnManager(&stubConnManager{conn: &stubConn{id: 7}})
		setProgrammerWizard(ctx.Context, true)
		session := ctx.Session
		session.InitializeConnectionFlushCommand(7, config.inherited)
		if config.stored {
			session.setConnectionOption(7, nil, "binary", types.NewInt(1))
		}
		if config.override != "" {
			session.setConnectionOption(7, nil, "flush-command", types.NewStr(config.override))
		}
		if value, ok := session.getConnectionOption(7, "flush-command"); !ok || value.Type() != types.TYPE_STR || value.Str() != config.wantFlush {
			t.Fatalf("%s flush-command = %v, %v; want %q", config.name, value, ok, config.wantFlush)
		}
		if value := session.getConnectionOptions(7)["flush-command"]; value.Type() != types.TYPE_STR || value.Str() != config.wantFlush {
			t.Fatalf("%s flush-command in snapshot = %v; want %q", config.name, value, config.wantFlush)
		}
		for _, name := range []string{"binary", "hold-input", "client-echo", "disable-oob", "keep-alive", "flush-command", "missing"} {
			if allocs := testing.AllocsPerRun(100, func() { singleOptionBoolSink = session.ConnectionOptionTruthy(7, name) }); allocs != 0 {
				t.Errorf("%s option=%s allocs=%g, want zero", config.name, name, allocs)
			}
			args := []types.Value{types.NewObj(7), types.NewStr(name)}
			for _, getter := range []struct {
				name string
				call func(*Execution, []types.Value) types.Result
			}{{"connection_option", builtinConnectionOption}, {"connection_options", builtinConnectionOptions}} {
				if allocs := testing.AllocsPerRun(100, func() { singleOptionResultSink = getter.call(ctx, args) }); allocs != 0 {
					t.Errorf("%s %s(%s) allocs=%g, want zero", config.name, getter.name, name, allocs)
				}
			}
		}
		if allocs := testing.AllocsPerRun(100, func() { singleOptionBoolSink = session.heldInputEnabled(7) }); allocs != 0 {
			t.Errorf("%s held-input allocs=%g, want zero", config.name, allocs)
		}
	}
}

func BenchmarkSingleConnectionOption(b *testing.B) {
	for _, state := range []string{"Default", "Stored"} {
		for _, operation := range []string{"Truthy", "Held", "Snapshot"} {
			b.Run(operation+state, func(b *testing.B) {
				session := NewSession(NewRegistry(), NoHost())
				configureTestHost(session, func(host *Host) { host.ConnManager = &stubConnManager{conn: &stubConn{id: 7}} })
				stored := state == "Stored"
				if stored {
					session.setConnectionOption(7, nil, "binary", types.NewInt(1))
					session.setConnectionOption(7, nil, "hold-input", types.NewInt(1))
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					switch operation {
					case "Truthy":
						singleOptionBoolSink = session.ConnectionOptionTruthy(7, "binary")
					case "Held":
						singleOptionBoolSink = session.heldInputEnabled(7)
					case "Snapshot":
						connectionOptionsSnapshotSink = session.getConnectionOptions(7)
					}
				}
				b.StopTimer()
				if operation == "Snapshot" {
					if len(connectionOptionsSnapshotSink) != 7 || connectionOptionsSnapshotSink["binary"].Truthy() != stored || !connectionOptionsSnapshotSink["client-echo"].Truthy() {
						b.Fatal("snapshot workload changed")
					}
				} else if singleOptionBoolSink != stored {
					b.Fatal("scalar workload changed")
				}
			})
		}
	}
}

// Exercise the ordinary consumers as well as the raw option-store lookup.
func BenchmarkConnectionOptionConsumers(b *testing.B) {
	for _, stored := range []bool{false, true} {
		state := "Default"
		if stored {
			state = "Stored"
		}
		for _, operation := range []string{"Notify", "Getter", "Input"} {
			b.Run(operation+state, func(b *testing.B) {
				conn := &stubConn{id: 7}
				ctx := ctxWithConnManager(&stubConnManager{conn: conn})
				setProgrammerWizard(ctx.Context, true)
				if stored {
					ctx.Session.setConnectionOption(7, nil, "binary", types.NewInt(1))
					ctx.Session.setConnectionOption(7, nil, "hold-input", types.NewInt(0))
				}
				notifyArgs := []types.Value{types.NewObj(7), types.NewStr("hello")}
				getterArgs := []types.Value{types.NewObj(7), types.NewStr("binary")}
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					switch operation {
					case "Notify":
						singleOptionResultSink = builtinNotify(ctx, notifyArgs)
						conn.sent = conn.sent[:0]
					case "Getter":
						singleOptionResultSink = builtinConnectionOptions(ctx, getterArgs)
					case "Input":
						singleOptionBoolSink, _ = ctx.Session.HandleHeldInput(7, 7, "hello", false)
					}
				}
				b.StopTimer()
				if operation == "Input" {
					if singleOptionBoolSink {
						b.Fatal("ordinary input was held")
					}
				} else if singleOptionResultSink.IsError() {
					b.Fatal(singleOptionResultSink)
				}
			})
		}
	}
}
