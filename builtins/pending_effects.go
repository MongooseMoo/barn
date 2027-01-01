package builtins

import (
	"context"
	"log/slog"

	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

func enqueuePendingEffect(ctx *Execution, effect task.PendingEffect) {
	ctx.PendingEffects = append(ctx.PendingEffects, effect)
}

// publishOnCommit preserves call order with notify and other pending effects.
// Standalone calls have no transaction owner to drain the queue.
func publishOnCommit(ctx *Execution, builtin string, input *task.PendingInput, publish func()) types.Result {
	if ctx.Context == nil || ctx.StoreTxn == nil || ctx.StoreTxn.IsDirect() {
		if !beginIrreversible(ctx, builtin) {
			return abortedAttempt()
		}
		if ctx.Context != nil {
			ctx.IrreversibleSideEffect = true
		}
		publish()
		return types.Ok(types.NewInt(0))
	}
	// A predicted read-only slice hasn't recorded the reads that determine
	// what will be published. Rebuild them before allowing external output.
	if ctx.StoreTxn.RequireReadTracking() {
		ctx.ConflictRetryRequested = true
		return abortedAttempt()
	}
	enqueuePendingEffect(ctx, task.PendingEffect{Kind: task.PendingEffectAsyncStart, Start: publish, Input: input})
	return types.Ok(types.NewInt(0))
}

// LogOnCommit writes a server log record once the task's slice commits, in
// order with its other output. A FlowAbortAttempt result means the attempt is
// being abandoned. what names the caller for commit gate accounting.
func LogOnCommit(ctx *Execution, what string, level slog.Level, message string, attrs ...slog.Attr) types.Result {
	logger := ctx.Logger()
	return publishOnCommit(ctx, what, nil, func() {
		logger.LogAttrs(context.Background(), level, message, attrs...)
	})
}

// pendingServerOptions returns the task-local view of $server_options a task
// acquired by reloading before its writes committed, or nil when the
// session-wide cache applies. Readers of any server option consult it first so
// the reload takes effect for the loading task at once, as it does in Toast.
func pendingServerOptions(ctx *task.Context) *task.PendingServerOptions {
	if ctx == nil {
		return nil
	}
	if ctx.ServerOptions != nil {
		return ctx.ServerOptions
	}
	// An effect queued without deferServerOptions (tests build the queue by
	// hand) is still the task's view.
	for i := len(ctx.PendingEffects) - 1; i >= 0; i-- {
		if ctx.PendingEffects[i].Kind == task.PendingEffectServerOptions {
			return ctx.PendingEffects[i].ServerOptions
		}
	}
	return nil
}

// pendingBoot reports whether this task has called boot_player(player) in its
// current transaction; the boot itself is applied when the task commits.
func pendingBoot(ctx *Execution, player types.ObjID) bool {
	if ctx == nil || ctx.Context == nil {
		return false
	}
	for _, effect := range ctx.PendingEffects {
		if effect.Kind == task.PendingEffectBootPlayer && effect.BootPlayer == player {
			return true
		}
	}
	return false
}

// deferServerOptions records snapshot as the task's view and queues it for
// session-wide publication when the task commits.
func deferServerOptions(ctx *Execution, snapshot *task.PendingServerOptions) {
	ctx.ServerOptions = snapshot
	ctx.MaxStringConcat = snapshot.MaxStringConcat
	enqueuePendingEffect(ctx, task.PendingEffect{
		Kind:          task.PendingEffectServerOptions,
		ServerOptions: snapshot,
	})
}

// FlushPendingEffects replays commit-deferred effects in their original call order.
// It continues after an individual effect fails so a host failure cannot silently
// drop later calls. The task has already committed, so failures are logged instead
// of being converted into an uncatchable MOO error after successful completion.
func FlushPendingEffects(ctx *Execution) {
	if ctx == nil || ctx.Context == nil {
		return
	}
	ctx.Session.Coverage().Commit(ctx.Coverage)
	if len(ctx.PendingEffects) == 0 {
		return
	}
	pending := ctx.PendingEffects
	ctx.PendingEffects = nil
	// The committed options are published session-wide below; the task-local
	// view that bridged the gap is no longer needed.
	ctx.ServerOptions = nil
	firstErr := types.E_NONE
	setErr := func(errCode types.ErrorCode) {
		if firstErr == types.E_NONE {
			firstErr = errCode
		}
	}

	for i := 0; i < len(pending); i++ {
		effect := pending[i]
		switch effect.Kind {
		case task.PendingEffectNotification:
			// A run of notifications goes to each connection in one call, in
			// order, so the transport can write a command's output together.
			end := i + 1
			for end < len(pending) && pending[end].Kind == task.PendingEffectNotification {
				end++
			}
			publishNotifications(ctx, pending[i:end], setErr)
			i = end - 1
		case task.PendingEffectConnectionSwitch:
			cm := hostOf(ctx).ConnManager
			if cm == nil {
				setErr(types.E_INVARG)
				continue
			}
			sw := effect.ConnectionSwitch
			if err := cm.SwitchPlayerWithOptions(sw.OldPlayer, sw.NewPlayer, sw.Silent); err != nil {
				setErr(types.E_INVARG)
			}
		case task.PendingEffectBootPlayer:
			cm := hostOf(ctx).ConnManager
			if cm == nil {
				setErr(types.E_INVARG)
				continue
			}
			conn := resolveConnection(ctx, effect.BootPlayer)
			if conn == nil {
				continue
			}
			if err := cm.BootPlayer(effect.BootPlayer); err != nil {
				setErr(types.E_INVARG)
				continue
			}
			// Toast runs the disconnect pass (user_disconnected included) right
			// after the slice that called boot_player(), before any task's next
			// slice (server.cc main loop: run_ready_tasks, then the
			// disconnect_me pass at 931-944). Hold the booting task's next slice
			// until the disconnect has been processed.
			if signal, ok := conn.(interface{ Disconnected() <-chan struct{} }); ok && ctx.Task != nil {
				ctx.Task.HoldUntil(signal.Disconnected())
			}
		case task.PendingEffectServerOptions:
			snapshot := effect.ServerOptions
			ctx.Session.applyServerOptionsSnapshot(snapshot)
			if snapshot != nil && snapshot.ProtectedBuiltins != nil {
				ctx.Session.applyProtectedBuiltins(snapshot.ProtectedBuiltins)
			}
		case task.PendingEffectAsyncStart, task.PendingEffectConnectionOption:
			if effect.Start != nil {
				effect.Start()
			}
		}
	}
	if firstErr != types.E_NONE {
		ctx.Logger().Warn("deferred effect flush failed", "error", firstErr.String())
	}
}

// publishNotifications sends a run of committed notifications, grouped by
// player in first-appearance order with each player's notes kept in order.
func publishNotifications(ctx *Execution, run []task.PendingEffect, setErr func(types.ErrorCode)) {
	var players []types.ObjID
	notes := map[types.ObjID][]task.PendingNotification{}
	for _, effect := range run {
		note := effect.Notification
		if _, seen := notes[note.Player]; !seen {
			players = append(players, note.Player)
		}
		notes[note.Player] = append(notes[note.Player], note)
	}
	for _, player := range players {
		conn := resolveConnection(ctx, player)
		if conn == nil {
			continue
		}
		for range notes[player] {
			trace.Notify(player)
		}
		if err := conn.SendNotification(notes[player]...); err != nil {
			setErr(types.E_INVARG)
		}
	}
}

func DiscardPendingEffects(ctx *Execution) {
	if ctx != nil && ctx.Context != nil {
		ctx.PendingEffects = nil
		ctx.ServerOptions = nil
		ctx.Coverage.Discard()
	}
}
