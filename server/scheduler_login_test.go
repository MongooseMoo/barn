package server

import (
	"testing"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/types"
)

func addTestObject(t *testing.T, store *dbstore.Store, id types.ObjID, flags dbstore.ObjectFlags) types.ObjID {
	t.Helper()
	b := dbstore.NewObjectBuilder(id)
	b.SetOwner(2)
	b.SetName("test")
	b.SetFlags(flags)
	if err := store.Add(b.Build()); err != nil {
		t.Fatalf("add object #%d: %v", id, err)
	}
	return id
}

func addTestVerb(store *dbstore.Store, objID types.ObjID, name string, code ...string) {
	store.AddVerb(objID, dbstore.NewVerb([]string{name}, 2,
		dbstore.VerbRead|dbstore.VerbExecute,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		code))
}

func TestDoLoginCommandDispatchesOnListenerWithArgstr(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagUser|dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	addTestObject(t, store, 3, dbstore.FlagUser)
	listener := addTestObject(t, store, 10, dbstore.FlagWizard)
	parent := addTestObject(t, store, 11, dbstore.FlagWizard)
	if code := store.ChangeParents(listener, []types.ObjID{parent}); code != types.E_NONE {
		t.Fatal(code)
	}

	addTestVerb(store, system, "do_login_command", "return #3;")
	addTestVerb(store, parent, "do_login_command",
		`if (length(args) == 2 && args[2] == "two words" && argstr == "connect \"two words\"")`,
		"  return #0;",
		"else",
		"  return #3;",
		"endif",
	)

	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	s := NewInputProcessor(store, rt)
	cm := NewConnectionManager(0)
	s.SetConnectionManager(cm)
	conn := cm.NewConnectionFromTransport(stubTransport{})
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetListener(10, 7789, true)

	s.dispatchLoginCommand(conn, types.ObjID(-conn.ID), `connect "two words"`)
	if player := conn.GetPlayer(); !conn.IsLoggedIn() || player != 0 {
		t.Fatalf("connection player = #%d, want #0 from inherited listener handler", player)
	}
}

func TestDoLoginCommandExplicitSwitchCompletesWithBanner(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	addTestObject(t, store, 3, dbstore.FlagUser)
	addTestVerb(store, 0, "do_login_command", "switch_player(player, #2);", "return #3;")
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	t.Cleanup(processor.Stop)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)
	transport := newRecordingTransport("client")
	conn := cm.NewConnectionFromTransport(transport)
	t.Cleanup(func() { _ = conn.Close() })
	processor.dispatchLoginCommand(conn, types.ObjID(-conn.ID), "connect wizard")
	if player := conn.GetPlayer(); !conn.IsLoggedIn() || player != 2 {
		t.Fatalf("connection player = #%d, want explicit #2", player)
	}
	lines := transport.writtenLines()
	banners := 0
	for _, line := range lines {
		if line == "*** Connected ***" {
			banners++
		}
	}
	if banners != 1 {
		t.Fatalf("connection output = %q, want one connected banner", lines)
	}
}

func TestLoginPlayerRunsOnlyListenerCreatedHookForNewPlayer(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	store.DirectTxn().DefineProperty(system, "created", dbstore.NewProperty(types.NewObj(types.ObjNothing), 2, dbstore.PropRead|dbstore.PropWrite, false, true))
	store.DirectTxn().DefineProperty(system, "connected", dbstore.NewProperty(types.NewObj(types.ObjNothing), 2, dbstore.PropRead|dbstore.PropWrite, false, true))
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	listener := addTestObject(t, store, 10, dbstore.FlagWizard)

	addTestVerb(store, listener, "user_created", "#0.created = args[1];")
	addTestVerb(store, listener, "user_connected", "#0.connected = args[1];")

	rt := engine.NewRuntime(store)
	s := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	s.SetConnectionManager(cm)
	conn := cm.NewConnectionFromTransport(stubTransport{})
	conn.SetListener(10, 7789, true)

	s.loginPlayer(conn, 2, true)

	createdVal, _ := store.DirectTxn().PropertyValue(system, "created")
	if (createdVal.Type() != types.TYPE_OBJ && createdVal.Type() != types.TYPE_ANON) || createdVal.Obj() != 2 {
		t.Fatalf("created hook value = %v, want #2", createdVal)
	}
	connectedVal, _ := store.DirectTxn().PropertyValue(system, "connected")
	if (connectedVal.Type() != types.TYPE_OBJ && connectedVal.Type() != types.TYPE_ANON) || connectedVal.Obj() != types.ObjNothing {
		t.Fatalf("connected hook value = %v, want unchanged #-1", connectedVal)
	}
}

func TestLoginExpiresTemporaryConnectionID(t *testing.T) {
	store := dbstore.NewStore()
	addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	nextPlayer := addTestObject(t, store, 3, dbstore.FlagUser)
	processor := NewInputProcessor(store, engine.NewRuntime(store))
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	conn := cm.NewConnectionFromTransport(stubTransport{})
	tempID := types.ObjID(-conn.ID)

	if got := cm.GetConnection(tempID); got != conn {
		t.Fatalf("GetConnection(%d) before login = %v, want pre-login connection", tempID, got)
	}
	processor.loginPlayer(conn, player, false)
	if got := cm.GetConnection(tempID); got != nil {
		t.Errorf("GetConnection(%d) after login = %v, want nil", tempID, got)
	}
	if err := cm.SwitchPlayer(tempID, nextPlayer); err == nil {
		t.Error("SwitchPlayer accepted expired temporary ID")
	}
	if cm.GetConnection(player) != conn || cm.GetConnection(nextPlayer) != nil || conn.GetPlayer() != player {
		t.Fatal("switch with expired ID changed the connection identity or mapping")
	}

	if err := cm.SwitchPlayer(player, nextPlayer); err != nil {
		t.Fatalf("SwitchPlayer with current ID: %v", err)
	}
	if cm.GetConnection(player) != nil || cm.GetConnection(nextPlayer) != conn || conn.GetPlayer() != nextPlayer {
		t.Fatal("switch with current ID did not move the connection mapping")
	}
}

func testSameListenerReconnectRunsUserReconnected(t *testing.T, switchBeforeLogin bool) {
	t.Helper()
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	listener := addTestObject(t, store, 10, dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(system, "hook_order", dbstore.NewProperty(types.NewList(nil), 2,
		dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("define hook_order: %v", errCode)
	}
	addTestVerb(store, listener, "user_connected", `#0.hook_order = {@#0.hook_order, "connected"};`)
	addTestVerb(store, listener, "user_reconnected", `#0.hook_order = {@#0.hook_order, "reconnected"};`)
	addTestVerb(store, listener, "user_client_disconnected", `#0.hook_order = {@#0.hook_order, "client_disconnected"};`)

	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)

	oldTransport := newRecordingTransport("first")
	first := cm.NewConnectionFromTransport(oldTransport)
	first.SetListener(listener, 7789, false)
	processor.loginPlayer(first, player, false)
	second := cm.NewConnectionFromTransport(stubTransport{})
	second.SetListener(listener, 7789, false)
	if switchBeforeLogin {
		if err := cm.SwitchPlayer(types.ObjID(-second.ID), player); err != nil {
			t.Fatalf("SwitchPlayer: %v", err)
		}
	}
	processor.loginPlayer(second, player, false)
	if switchBeforeLogin {
		processor.processInput(<-processor.inputQueue)
	}
	if !oldTransport.isClosed() {
		t.Fatal("reconnect left the old transport open")
	}
	processor.processDisconnect(command.InputEvent{ConnID: first.ID})

	got, errCode := store.DirectTxn().PropertyValue(system, "hook_order")
	if errCode != types.E_NONE {
		t.Fatalf("read hook_order: %v", errCode)
	}
	want := types.NewList([]types.Value{types.NewStr("connected"), types.NewStr("reconnected")})
	if !got.Equal(want) {
		t.Fatalf("hook order = %s, want %s", got.String(), want.String())
	}
	if active := cm.GetConnection(player); active != second {
		t.Fatalf("active connection = %v, want replacement %v", active, second)
	}
}

func TestSameListenerReconnectRunsUserReconnected(t *testing.T) {
	testSameListenerReconnectRunsUserReconnected(t, false)
}

func TestSameListenerReconnectAfterSwitchPlayerRunsUserReconnected(t *testing.T) {
	testSameListenerReconnectRunsUserReconnected(t, true)
}

func TestUserConnectedUsesServerInitiatedCallerFrame(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(system, "connected_frame", dbstore.NewProperty(types.NewList(nil), 2,
		dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("define connected_frame: %v", errCode)
	}
	addTestVerb(store, system, "user_connected", "#0.connected_frame = {this, player, caller, args, argstr};")

	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	processor.callUserHook(system, "user_connected", 2)

	got, errCode := store.DirectTxn().PropertyValue(system, "connected_frame")
	if errCode != types.E_NONE {
		t.Fatalf("read connected_frame: %v", errCode)
	}
	want := types.NewList([]types.Value{
		types.NewObj(system),
		types.NewObj(2),
		types.NewObj(types.ObjNothing),
		types.NewList([]types.Value{types.NewObj(2)}),
		types.NewStr(""),
	})
	if !got.Equal(want) {
		t.Fatalf("user_connected frame = %s, want %s", got.String(), want.String())
	}
}

func TestUserClientDisconnectedCannotResolveUnrelatedConnection(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	disconnectedPlayer := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	otherPlayer := addTestObject(t, store, 3, dbstore.FlagUser)
	if errCode := store.DirectTxn().DefineProperty(system, "disconnected_frames", dbstore.NewProperty(types.NewList(nil), 2,
		dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("define disconnected_frames: %v", errCode)
	}
	if _, errCode := store.AddVerb(system, dbstore.NewVerb([]string{"user_client_disconnected"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{
			"connection_info_succeeds = 1;",
			"try",
			"  connection_info(args[1]);",
			"except (E_INVARG)",
			"  connection_info_succeeds = 0;",
			"endtry",
			"#0.disconnected_frames = {@#0.disconnected_frames, {this, player, caller, args, argstr, connection_info_succeeds}};",
		})); errCode != types.E_NONE {
		t.Fatalf("add user_client_disconnected: %v", errCode)
	}

	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)

	disconnectedConn := cm.NewConnectionFromTransport(stubTransport{})
	if err := cm.SwitchPlayer(types.ObjID(-disconnectedConn.ID), disconnectedPlayer); err != nil {
		t.Fatalf("connect disconnected player: %v", err)
	}
	otherConn := cm.NewConnectionFromTransport(stubTransport{})
	if err := cm.SwitchPlayer(types.ObjID(-otherConn.ID), otherPlayer); err != nil {
		t.Fatalf("connect other player: %v", err)
	}

	processor.processDisconnect(command.InputEvent{ConnID: disconnectedConn.ID})
	if conn := cm.GetConnection(disconnectedPlayer); conn != nil {
		t.Fatalf("disconnected player still resolves to connection %v", conn)
	}

	got, errCode := store.DirectTxn().PropertyValue(system, "disconnected_frames")
	if errCode != types.E_NONE {
		t.Fatalf("read disconnected_frames: %v", errCode)
	}
	want := types.NewList([]types.Value{types.NewList([]types.Value{
		types.NewObj(system),
		types.NewObj(disconnectedPlayer),
		types.NewObj(types.ObjNothing),
		types.NewList([]types.Value{types.NewObj(disconnectedPlayer)}),
		types.NewStr(""),
		types.NewInt(0),
	})})
	if !got.Equal(want) {
		t.Fatalf("user_client_disconnected frames = %s, want %s", got.String(), want.String())
	}
}

func TestCrossListenerReconnectDisassociatesPlayerBeforeOldHook(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	oldHandler := addTestObject(t, store, 10, dbstore.FlagWizard)
	newHandler := addTestObject(t, store, 11, dbstore.FlagWizard)
	for _, name := range []string{"old_disconnect_frames", "new_connected_frames", "hook_order"} {
		if errCode := store.DirectTxn().DefineProperty(system, name, dbstore.NewProperty(types.NewList(nil), 2,
			dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("define %s: %v", name, errCode)
		}
	}
	if _, errCode := store.AddVerb(oldHandler, dbstore.NewVerb([]string{"user_client_disconnected"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{
			"connection_info_succeeds = 1;",
			"try",
			"  connection_info(args[1]);",
			"except (E_INVARG)",
			"  connection_info_succeeds = 0;",
			"endtry",
			"#0.old_disconnect_frames = {@#0.old_disconnect_frames, {this, player, caller, args, argstr, connection_info_succeeds}};",
			`#0.hook_order = {@#0.hook_order, "old_client"};`,
		})); errCode != types.E_NONE {
		t.Fatalf("add old disconnect hook: %v", errCode)
	}
	if _, errCode := store.AddVerb(newHandler, dbstore.NewVerb([]string{"user_connected"}, 2,
		dbstore.VerbRead|dbstore.VerbExecute|dbstore.VerbDebug,
		dbstore.VerbArgs{This: "this", Prep: "none", That: "this"},
		[]string{
			"info = connection_info(args[1]);",
			`#0.new_connected_frames = {@#0.new_connected_frames, {this, player, caller, args, argstr, info["source_port"]}};`,
			`#0.hook_order = {@#0.hook_order, "new_connected"};`,
		})); errCode != types.E_NONE {
		t.Fatalf("add new connected hook: %v", errCode)
	}

	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)
	setTestConnectionManager(rt.Session(), cm)

	oldTransport := newRecordingTransport("old")
	oldConn := cm.NewConnectionFromTransport(oldTransport)
	oldConn.SetListener(oldHandler, 7788, false)
	processor.loginPlayer(oldConn, player, false)
	newConn := cm.NewConnectionFromTransport(stubTransport{})
	newConn.SetListener(newHandler, 7789, false)
	processor.loginPlayer(newConn, player, false)
	if !oldTransport.isClosed() {
		t.Fatal("reconnect left the old transport open")
	}
	processor.processDisconnect(command.InputEvent{ConnID: oldConn.ID})

	oldFrames, errCode := store.DirectTxn().PropertyValue(system, "old_disconnect_frames")
	if errCode != types.E_NONE {
		t.Fatalf("read old_disconnect_frames: %v", errCode)
	}
	wantOldFrames := types.NewList([]types.Value{types.NewList([]types.Value{
		types.NewObj(oldHandler),
		types.NewObj(player),
		types.NewObj(types.ObjNothing),
		types.NewList([]types.Value{types.NewObj(player)}),
		types.NewStr(""),
		types.NewInt(0),
	})})
	if !oldFrames.Equal(wantOldFrames) {
		t.Fatalf("old disconnect frames = %s, want %s", oldFrames.String(), wantOldFrames.String())
	}

	newFrames, errCode := store.DirectTxn().PropertyValue(system, "new_connected_frames")
	if errCode != types.E_NONE {
		t.Fatalf("read new_connected_frames: %v", errCode)
	}
	wantNewFrames := types.NewList([]types.Value{types.NewList([]types.Value{
		types.NewObj(newHandler),
		types.NewObj(player),
		types.NewObj(types.ObjNothing),
		types.NewList([]types.Value{types.NewObj(player)}),
		types.NewStr(""),
		types.NewInt(7789),
	})})
	if !newFrames.Equal(wantNewFrames) {
		t.Fatalf("new connected frames = %s, want %s", newFrames.String(), wantNewFrames.String())
	}

	order, errCode := store.DirectTxn().PropertyValue(system, "hook_order")
	if errCode != types.E_NONE {
		t.Fatalf("read hook_order: %v", errCode)
	}
	wantOrder := types.NewList([]types.Value{types.NewStr("old_client"), types.NewStr("new_connected")})
	if !order.Equal(wantOrder) {
		t.Fatalf("hook order = %s, want %s", order.String(), wantOrder.String())
	}
	if got := cm.GetConnection(player); got != newConn {
		t.Fatalf("active connection = %v, want replacement %v", got, newConn)
	}
}

type reconnectRedirectProbe struct {
	stubTransport
	onRedirect func()
}

func (t reconnectRedirectProbe) WriteOutput(string, bool) error {
	t.onRedirect()
	return nil
}

func TestSameListenerReconnectRejectsDisplacedInputDuringRedirect(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	listener := addTestObject(t, store, 10, dbstore.FlagWizard)
	if errCode := store.DirectTxn().DefineProperty(system, "probe_count", dbstore.NewProperty(types.NewInt(0), 2,
		dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
		t.Fatalf("define probe_count: %v", errCode)
	}
	addTestVerb(store, listener, "do_out_of_band_command", "#0.probe_count = #0.probe_count + 1;")
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)

	var oldConn, replacement *Connection
	oldConn = cm.NewConnectionFromTransport(reconnectRedirectProbe{onRedirect: func() {
		if got := cm.GetConnection(player); got != replacement || oldConn.ctx.Err() != nil {
			t.Fatalf("during redirect, mapping = %v, old context = %v", got, oldConn.ctx.Err())
		}
		processor.processInput(command.InputEvent{ConnID: oldConn.ID, Player: player, Line: "#$#probe"})
		processor.processInput(command.InputEvent{ConnID: replacement.ID, Player: player, Line: "#$#probe"})
	}})
	oldConn.SetListener(listener, 7788, false)
	processor.loginPlayer(oldConn, player, false)
	oldConn.SetListener(listener, 7788, true) // print the redirect message
	replacement = cm.NewConnectionFromTransport(stubTransport{})
	replacement.SetListener(listener, 7788, false)
	processor.loginPlayer(replacement, player, false)

	got, errCode := store.DirectTxn().PropertyValue(system, "probe_count")
	if errCode != types.E_NONE || !got.Equal(types.NewInt(1)) {
		t.Fatalf("probe count = %v (%v), want 1 from the replacement", got, errCode)
	}
}

func TestCrossListenerReconnectDoesNotInstallClosedReplacement(t *testing.T) {
	store := dbstore.NewStore()
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	oldHandler := addTestObject(t, store, 10, dbstore.FlagWizard)
	newHandler := addTestObject(t, store, 11, dbstore.FlagWizard)
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)

	var oldConn, replacement *Connection
	oldConn = cm.NewConnectionFromTransport(reconnectRedirectProbe{onRedirect: func() {
		if got := cm.GetConnection(player); got != oldConn {
			t.Errorf("connection during redirect = %v, want old connection", got)
		}
		_ = replacement.Close()
	}})
	oldConn.SetListener(oldHandler, 7788, false)
	processor.loginPlayer(oldConn, player, false)
	oldConn.SetListener(oldHandler, 7788, true) // print the redirect message
	replacement = cm.NewConnectionFromTransport(stubTransport{})
	replacement.SetListener(newHandler, 7789, false)
	processor.loginPlayer(replacement, player, false)

	if got := cm.GetConnection(player); got != nil {
		t.Fatalf("player connection after replacement closed = %v, want nil", got)
	}
}

func TestCrossListenerReconnectClosesSupersededReplacement(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	oldHandler := addTestObject(t, store, 10, dbstore.FlagWizard)
	newHandler := addTestObject(t, store, 11, dbstore.FlagWizard)
	if ec := store.DirectTxn().DefineProperty(system, "disconnects", dbstore.NewProperty(types.NewInt(0), 0,
		dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("define disconnects: %v", ec)
	}
	addTestVerb(store, oldHandler, "user_client_disconnected", "#0.disconnects = #0.disconnects + 1;")
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)

	winning := cm.NewConnectionFromTransport(stubTransport{})
	old := cm.NewConnectionFromTransport(reconnectRedirectProbe{onRedirect: func() {
		if err := cm.SwitchPlayer(types.ObjID(-winning.ID), player); err != nil {
			t.Fatalf("publish another replacement: %v", err)
		}
	}})
	old.SetListener(oldHandler, 7788, false)
	processor.loginPlayer(old, player, false)
	old.SetListener(oldHandler, 7788, true) // print the redirect message
	abandonedTransport := newRecordingTransport("unused replacement")
	abandoned := cm.NewConnectionFromTransport(abandonedTransport)
	abandoned.SetListener(newHandler, 7789, false)
	processor.loginPlayer(abandoned, player, false)

	if got := cm.GetConnection(player); got != winning {
		t.Errorf("active connection = %v, want the published replacement", got)
	}
	if !abandonedTransport.isClosed() {
		t.Error("the superseded reconnect left its unused connection open")
	}
	if got, ec := store.DirectTxn().PropertyValue(system, "disconnects"); ec != types.E_NONE || got.Int() != 0 {
		t.Errorf("old listener disconnect hook count = %v (%v), want 0", got, ec)
	}
}

func TestSameListenerReconnectSkipsHookAfterReplacementChangesDuringBanner(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	player := addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	listener := addTestObject(t, store, 10, dbstore.FlagWizard)
	if ec := store.DirectTxn().DefineProperty(system, "reconnects", dbstore.NewProperty(types.NewInt(0), 0,
		dbstore.PropRead|dbstore.PropWrite, false, true)); ec != types.E_NONE {
		t.Fatalf("define reconnects: %v", ec)
	}
	addTestVerb(store, listener, "user_reconnected", "#0.reconnects = #0.reconnects + 1;")
	rt := engine.NewRuntime(store)
	t.Cleanup(rt.Stop)
	processor := NewInputProcessor(store, rt)
	cm := NewConnectionManager(7777)
	processor.SetConnectionManager(cm)

	old := cm.NewConnectionFromTransport(stubTransport{})
	old.SetListener(listener, 7788, false)
	processor.loginPlayer(old, player, false)
	winning := cm.NewConnectionFromTransport(stubTransport{})
	replacement := cm.NewConnectionFromTransport(reconnectRedirectProbe{onRedirect: func() {
		if err := cm.SwitchPlayer(types.ObjID(-winning.ID), player); err != nil {
			t.Fatalf("publish another replacement: %v", err)
		}
	}})
	replacement.SetListener(listener, 7788, true)
	processor.loginPlayer(replacement, player, false)

	if got := cm.GetConnection(player); got != winning {
		t.Errorf("active connection = %v, want the published replacement", got)
	}
	if got, ec := store.DirectTxn().PropertyValue(system, "reconnects"); ec != types.E_NONE || got.Int() != 0 {
		t.Errorf("superseded listener reconnect hook count = %v (%v), want 0", got, ec)
	}
}

func TestUserConnectedResumesAfterNestedSuspendWithPendingFork(t *testing.T) {
	store := dbstore.NewStore()
	system := addTestObject(t, store, 0, dbstore.FlagWizard)
	addTestObject(t, store, 2, dbstore.FlagUser|dbstore.FlagWizard)
	for _, name := range []string{"forked", "resumed", "continued"} {
		if errCode := store.DirectTxn().DefineProperty(system, name, dbstore.NewProperty(types.NewInt(0), 2,
			dbstore.PropRead|dbstore.PropWrite, false, true)); errCode != types.E_NONE {
			t.Fatalf("define %s: %v", name, errCode)
		}
	}

	addTestVerb(store, system, "yield_once",
		"suspend(0);",
		"#0.resumed = 1;",
	)
	addTestVerb(store, system, "user_connected",
		"fork (0)",
		"  #0.forked = 1;",
		"endfork",
		"#0:yield_once();",
		"#0.continued = 1;",
	)

	rt := engine.NewRuntime(store)
	processor := NewInputProcessor(store, rt)
	processor.callUserHook(system, "user_connected", 2)
	for range 4 {
		if rt.ProcessReadyTasks() == 0 {
			break
		}
	}

	for _, name := range []string{"forked", "resumed", "continued"} {
		value, errCode := store.DirectTxn().PropertyValue(system, name)
		if errCode != types.E_NONE {
			t.Fatalf("read %s: %v", name, errCode)
		}
		if value.Type() != types.TYPE_INT || value.Int() != 1 {
			t.Fatalf("%s = %v, want 1", name, value)
		}
	}
}
