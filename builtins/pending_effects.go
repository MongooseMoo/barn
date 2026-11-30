package builtins

import (
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/trace"
	"github.com/MongooseMoo/barn/types"
)

func enqueuePendingEffect(ctx *Execution, effect task.PendingEffect) {
	ctx.PendingEffects = append(ctx.PendingEffects, effect)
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

	for _, effect := range pending {
		switch effect.Kind {
		case task.PendingEffectNotification:
			note := effect.Notification
			conn := resolveConnection(ctx, note.Player)
			if conn == nil {
				continue
			}
			trace.Notify(note.Player)
			if err := conn.SendNotification(note); err != nil {
				setErr(types.E_INVARG)
			}
		case task.PendingEffectConnectionSwitch:
			cm := hostOf(ctx).ConnManager
			if cm == nil {
				setErr(types.E_INVARG)
				continue
			}
			sw := effect.ConnectionSwitch
			if err := cm.SwitchPlayer(sw.OldPlayer, sw.NewPlayer); err != nil {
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
		case task.PendingEffectAsyncStart:
			if effect.Start != nil {
				effect.Start()
			}
		}
	}
	if firstErr != types.E_NONE {
		ctx.Logger().Warn("deferred effect flush failed", "error", firstErr.String())
	}
}

func DiscardPendingEffects(ctx *Execution) {
	if ctx != nil && ctx.Context != nil {
		ctx.PendingEffects = nil
		ctx.ServerOptions = nil
		ctx.Coverage.Discard()
	}
}
