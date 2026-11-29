package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/MongooseMoo/barn/command"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/engine"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

// loginCommand returns the command do_login_command receives for a login-phase
// line, and false when the line is dropped (Toast tasks.cc do_login_task).
// Lines from other peers pass unchanged, including the empty line queued on
// connect (new_input_task(h->tasks, "", 0, 0)), so a do_login_command that
// returns a player without consuming input logs in at connect time.
func (s *InputProcessor) loginCommand(conn *Connection, line string) (string, bool) {
	if !s.isTrustedProxyConnection(conn) {
		return line, true
	}
	// A trusted proxy's blank lines, the connect-time one included, reach
	// do_login_command only when the listener's do_blank_command returns true.
	if line == "" {
		allowLogin, err := s.callDoBlankCommand(conn, line)
		if err != nil {
			slog.Warn("do_blank_command failed", slog.Any("err", err))
			return "", false
		}
		return line, allowLogin
	}
	if strings.HasPrefix(line, "PROXY") {
		return proxyCommandResult(conn, line), true
	}
	return line, true
}

// callDoLoginCommand calls #0:do_login_command with the given line.
// Returns the player ObjID if login succeeded, or a negative value on failure.
func (s *InputProcessor) callDoLoginCommand(conn *Connection, line string) (types.ObjID, error) {
	handler := conn.ListenerObject()
	if errCode := s.store.DirectTxn().ObjectExists(handler); errCode != types.E_NONE {
		return types.ObjID(-1), fmt.Errorf("listener object not found")
	}

	if !s.store.HasLocalVerb(handler, "do_login_command") {
		// Preserve the MOO login contract: when #0:do_login_command (the listener handler) does
		// not exist, do_login_task initializes result to TYPE_INT 0 and the verb
		// call leaves it unchanged (verified against toaststunt/src/tasks.cc:884). The login
		// predicate then fails because result is not a user object
		// (tasks.cc:921 `result.type == TYPE_OBJ && is_user(result.v.obj)`), so
		// the connection is NOT logged in — no player is assigned and MOO does
		// NOT substitute a default wizard. Return a negative ObjID (login refused).
		return types.ObjID(-1), nil
	}

	connID := types.ObjID(-conn.ID)

	words := command.CommandWordList(line)
	args := make([]types.Value, len(words))
	for i, word := range words {
		args[i] = types.NewStr(word)
	}

	result := s.runtime.CallVerbWithArgstr(handler, "do_login_command", args, connID, line)

	if result.Flow == types.FlowException {
		lines := task.FormatTraceback(result.CallStack, result.ErrorMessage())
		for _, line := range lines {
			_ = conn.Send(line)
		}
		return types.ObjID(-1), nil
	}

	if result.Val.Type() == types.TYPE_OBJ || result.Val.Type() == types.TYPE_ANON {
		playerID := result.Val.Obj()
		if playerID > 0 {
			hasPlayerFlag, errCode := s.store.DirectTxn().HasObjectFlag(playerID, dbstore.FlagUser)
			if errCode == types.E_NONE && hasPlayerFlag {
				return playerID, nil
			}
		}
	}

	// Check if switch_player was called during the verb execution
	currentPlayer := conn.GetPlayer()
	if currentPlayer > 0 {
		return currentPlayer, nil
	}

	return types.ObjID(-1), nil
}

// interpretLoginResult maps a completed do_login_command task result to a
// player ObjID (or a negative value when login did not succeed). It mirrors the
// tail of callDoLoginCommand and is used by the deferred (read()-resumable)
// login path, where the result arrives asynchronously after the task finishes.
func (s *InputProcessor) interpretLoginResult(conn *Connection, result types.Result) types.ObjID {
	if result.Flow == types.FlowException {
		lines := task.FormatTraceback(result.CallStack, result.ErrorMessage())
		for _, line := range lines {
			_ = conn.Send(line)
		}
		return types.ObjID(-1)
	}

	if result.Val.Type() == types.TYPE_OBJ || result.Val.Type() == types.TYPE_ANON {
		playerID := result.Val.Obj()
		if playerID > 0 {
			hasPlayerFlag, errCode := s.store.DirectTxn().HasObjectFlag(playerID, dbstore.FlagUser)
			if errCode == types.E_NONE && hasPlayerFlag {
				return playerID
			}
		}
	}

	// switch_player may have logged the connection in during verb execution.
	if currentPlayer := conn.GetPlayer(); currentPlayer > 0 {
		return currentPlayer
	}

	return types.ObjID(-1)
}

// callDoBlankCommand calls #0:do_blank_command and returns whether login should proceed.
func (s *InputProcessor) callDoBlankCommand(conn *Connection, line string) (bool, error) {
	words := command.CommandWordList(line)
	args := make([]types.Value, len(words))
	for i, word := range words {
		args[i] = types.NewStr(word)
	}

	connID := types.ObjID(-conn.ID)
	result, err := s.runtime.RunServerVerbTaskWithArgstr(conn.ListenerObject(), "do_blank_command", args, connID, line, nil)
	if err != nil {
		if errors.Is(err, engine.ErrServerVerbNotFound) {
			return false, nil
		}
		return false, err
	}
	if result.Flow == types.FlowException || result.Flow == types.FlowSuspend {
		return false, nil
	}

	if result.Val.IsNone() {
		return false, nil
	}
	return result.Val.Truthy(), nil
}

// callDoCommand runs #handler:do_command(@words) as a real task and reports
// whether the command was handled. Mirrors Toast tasks.cc do_command_task: the
// hook runs through run_server_task_setting_id, and any outcome other than a
// normal false return — a truthy value, an uncaught error (the task machinery
// has already delivered the traceback), or a suspend (the task stays registered
// and resumes through the scheduler) — means the hook owns the command and the
// native parser must not run it again. onStart receives the hook's task ID so
// the connection can record it as the last input task, as Toast does.
func (s *InputProcessor) callDoCommand(handler types.ObjID, player types.ObjID, words []string, argstr string, onStart func(int64)) (bool, error) {
	args := make([]types.Value, len(words))
	for i, word := range words {
		args[i] = types.NewStr(word)
	}
	result, err := s.runtime.RunServerVerbTaskWithArgstr(handler, "do_command", args, player, argstr, onStart)
	if err != nil {
		if errors.Is(err, engine.ErrServerVerbNotFound) {
			return false, nil
		}
		// Only a hook that could not start (e.g. failed to compile) reaches
		// here; a MOO error inside the hook is a normal task outcome below.
		slog.Warn("do_command could not run",
			slog.Int64("player", int64(player)),
			slog.Any("err", err))
		return false, nil
	}

	switch result.Flow {
	case types.FlowSuspend, types.FlowException:
		return true, nil
	}
	if result.Val.IsNone() {
		return false, nil
	}
	return result.Val.Truthy(), nil
}

func (s *InputProcessor) callUserHook(handler types.ObjID, verbName string, player types.ObjID) {
	args := []types.Value{types.NewObj(player)}
	result, err := s.runtime.RunServerVerbTaskWithArgstr(handler, verbName, args, player, "", nil)
	if err != nil {
		return
	}
	if result.Flow == types.FlowException {
		if result.Error == types.E_VERBNF {
			return
		}
		slog.Warn("user hook error",
			slog.String("verb", verbName),
			slog.Int64("player", int64(player)),
			slog.String("error", types.NewErr(result.Error).String()))
		s.runtime.SendTracebackToPlayer(player, result, nil)
	}
}

// connectMessage returns the server_options.connect_msg value,
// falling back to "*** Connected ***" if not set.
func (s *InputProcessor) connectMessage() string {
	if val, ok := getServerOption(s.store.DirectTxn(), 0, "connect_msg"); ok {
		if val.Type() == types.TYPE_STR && val.Str() != "" {
			return val.Str()
		}
	}
	return "*** Connected ***"
}

// loginPlayer associates a connection with a player.
// Called on the runtime goroutine after a successful do_login_command.
func (s *InputProcessor) loginPlayer(conn *Connection, player types.ObjID, newlyCreated bool) {
	cm := s.connManager
	if cm == nil {
		return
	}

	cm.mu.Lock()
	if cm.connections[conn.ID] != conn || conn.ctx.Err() != nil {
		cm.mu.Unlock()
		return
	}

	// Remove negative ID mapping (used for pre-login notify())
	delete(cm.playerConns, types.ObjID(-conn.ID))

	// Check if player already connected
	alreadyLoggedIn := false
	reconnection := false
	var existingConn *Connection
	if ec, exists := cm.playerConns[player]; exists {
		if ec == conn {
			// switch_player() may already have installed this connection and
			// archived the connection it replaced. Preserve that replacement as
			// a reconnect instead of mistaking it for an ordinary first login.
			history := cm.playerConnHistory[player]
			if len(history) > 0 {
				existingConn = history[len(history)-1]
				reconnection = true
			} else {
				alreadyLoggedIn = true
			}
		} else {
			existingConn = ec
			reconnection = true
		}
	}

	crossListener := reconnection && existingConn.ListenerObject() != conn.ListenerObject()
	if reconnection {
		existingConn.setDisconnectHook("")
	}
	if !alreadyLoggedIn && !crossListener {
		conn.SetPlayer(player)
		conn.ConnectionTime = time.Now()
		cm.playerConns[player] = conn
	} else if alreadyLoggedIn && conn.ConnectionTime.IsZero() {
		conn.ConnectionTime = time.Now()
	}

	cm.mu.Unlock()

	// Trace login event
	if reconnection {
		trace.Connection("RECONNECT", conn.ID, player)
	} else {
		trace.Connection("LOGIN", conn.ID, player)
	}

	// Call hooks on the runtime goroutine.
	if alreadyLoggedIn {
		slog.Warn("already logged in via switch_player", slog.Int64("conn_id", conn.ID), slog.Int64("player", int64(player)))
		if conn.ListenerObject() == 0 || conn.PrintMessages() {
			_ = conn.Send(s.connectMessage())
		}
		if newlyCreated {
			s.callUserHook(conn.ListenerObject(), "user_created", player)
		}
		return
	}

	if reconnection {
		_ = existingConn.Send("*** Redirecting connection to new port ***")
		_ = existingConn.Close()
		hook := "user_reconnected"
		if crossListener {
			defer func() {
				cm.mu.Lock()
				abandoned := cm.connections[conn.ID] == conn && conn.ctx.Err() == nil &&
					cm.playerConns[conn.inputPlayer()] != conn
				if abandoned {
					conn.cancel()
				}
				cm.mu.Unlock()
				if abandoned {
					_ = conn.Close()
				}
			}()

			// The old listener's hook observes the player disassociated.
			// Keep that window limited to the hook, with no later overwrite
			// of any connection installed while it ran.
			cm.mu.Lock()
			if mapped := cm.playerConns[player]; mapped != nil && mapped != existingConn && mapped != conn {
				cm.mu.Unlock()
				return
			}
			delete(cm.playerConns, player)
			cm.mu.Unlock()
			s.callUserHook(existingConn.ListenerObject(), "user_client_disconnected", player)
			cm.mu.Lock()
			if cm.playerConns[player] != nil || cm.connections[conn.ID] != conn || conn.ctx.Err() != nil ||
				cm.playerConns[conn.inputPlayer()] == conn {
				cm.mu.Unlock()
				return
			}
			conn.SetPlayer(player)
			conn.ConnectionTime = time.Now()
			cm.playerConns[player] = conn
			cm.mu.Unlock()
			hook = "user_connected"
		}
		ownsPlayer := func() bool {
			cm.mu.Lock()
			defer cm.mu.Unlock()
			return cm.playerConns[player] == conn && conn.ctx.Err() == nil
		}
		if !ownsPlayer() {
			return
		}
		if conn.ListenerObject() == 0 || conn.PrintMessages() {
			_ = conn.Send(s.connectMessage())
			if !ownsPlayer() {
				return
			}
		}
		s.callUserHook(conn.ListenerObject(), hook, player)
	} else {
		if conn.ListenerObject() == 0 || conn.PrintMessages() {
			_ = conn.Send(s.connectMessage())
		}
		if newlyCreated {
			s.callUserHook(conn.ListenerObject(), "user_created", player)
		} else {
			s.callUserHook(conn.ListenerObject(), "user_connected", player)
		}
	}

	slog.Info("logged in", slog.Int64("conn_id", conn.ID), slog.Int64("player", int64(player)))
}

// isTrustedProxyConnection checks if a connection's IP is in the trusted
// proxies list of its listener's server options (Toast is_trusted_proxy).
func (s *InputProcessor) isTrustedProxyConnection(conn *Connection) bool {
	trustedProxies, ok := getServerOption(s.store.DirectTxn(), conn.ListenerObject(), "trusted_proxies")
	if !ok {
		return false
	}

	addr := conn.RemoteAddr()
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	ip := strings.Trim(host, "[]")
	if ip == "" {
		return false
	}

	return listContainsString(trustedProxies, ip)
}

// getServerOption looks up a server option from the server_options property.
func getServerOption(tx *dbstore.StoreTxn, listener types.ObjID, name string) (types.Value, bool) {
	serverOptions, err := tx.FindProperty(listener, "server_options")
	if err != types.E_NONE && listener != 0 {
		serverOptions, err = tx.FindProperty(0, "server_options")
	}
	if err != types.E_NONE {
		return types.None, false
	}

	if serverOptions.Value.Type() != types.TYPE_OBJ && serverOptions.Value.Type() != types.TYPE_ANON {
		return types.None, false
	}

	prop, err := tx.FindProperty(serverOptions.Value.Obj(), name)
	if err != types.E_NONE {
		return types.None, false
	}
	return prop.Value, true
}
