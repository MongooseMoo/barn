package engine

import (
	"context"
	"time"

	"github.com/MongooseMoo/barn/internal/admission"
	"github.com/MongooseMoo/barn/metrics"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

func inputAdmissionKey(player types.ObjID) admission.Key {
	if player < 0 {
		return admission.Key{Group: admission.Anonymous, Class: admission.Input}
	}
	return admission.Key{Principal: int64(player), Class: admission.Input}
}

// answersPlayer reports whether t is a command, an eval or a login hook, for
// whose result someone waits at a connection.
func answersPlayer(t *task.State) bool {
	return t.FromCommand || t.LoginHook || t.IntrinsicEval && !t.IsForked
}

func backgroundAdmissionKey(t *Task) admission.Key {
	// The rest of a login hook that suspended, such as a web server answering a
	// request, goes on as its connection. Charged to the hook's programmer, it
	// waited behind everything else that programmer's code was doing.
	if t.LoginHook {
		key := inputAdmissionKey(t.Owner)
		key.Class, key.Command = admission.Background, true
		return key
	}
	programmer, frames := t.CallStackProgrammer(0)
	if frames == 0 {
		programmer = t.Programmer
	}
	// Work a player set off takes turns as that player. Charged to its
	// programmer, the forks of every player's commands shared one turn.
	if t.IsForked && t.ForkInfo != nil && t.ForkInfo.Player > 0 {
		programmer = t.ForkInfo.Player
	}
	// So does the rest of a command that suspended. Charged to its programmer,
	// it waited behind everything else that programmer's code was doing.
	if answersPlayer(&t.State) && t.Owner > 0 {
		programmer = t.Owner
	}
	// A command cannot resume until the first slice it readied has run.
	// Charge that work to its programmer and preserve the command's priority
	// until the scheduler releases the readier relation.
	return admission.Key{Principal: int64(programmer), Class: admission.Background, Command: answersPlayer(&t.State) || t.backlogMark.hurried.Load() || holdsCommand(t)}
}
func (s *Runtime) enterInput(player types.ObjID, system bool) (*admission.Scope, error) {
	ctx, key := s.inputAdmissionContext, inputAdmissionKey(player)
	if system {
		ctx = s.ctx
		key = admission.Key{Group: admission.System, Class: admission.Background, Command: true}
	}
	started := time.Now()
	scope, err := s.admission.Enter(ctx, key)
	metrics.ObserveRuntime(metrics.InputAdmission, metrics.Identity{This: int64(player)}, time.Since(started), 0)
	return scope, err
}
func (s *Runtime) CloseInputAdmission()            { s.closeInputAdmission() }
func (s *Runtime) AdmissionStats() admission.Stats { return s.admission.Snapshot() }

// Successful runtime shared acquisitions are visible under their task or hook.
// An admitted owner excludes the wait from its principal's execution service.
// waits, when not nil, also accumulates them for the task's timeline.
func sharedCommitWaitObserver(scope *admission.Scope, id metrics.Identity, waits *attemptWaits) func(time.Duration, bool) {
	return func(wait time.Duration, blocked bool) {
		observeSharedCommitWait(scope, id, waits, wait, blocked)
	}
}

func observeSharedCommitWait(scope *admission.Scope, id metrics.Identity, waits *attemptWaits, wait time.Duration, blocked bool) {
	metrics.ObserveRuntime(metrics.SharedCommitGate, id, wait, 0)
	if scope != nil {
		scope.Waited(wait)
	}
	if waits != nil {
		waits.shared.Add(int64(wait))
		if blocked {
			waits.blocked.Add(int64(wait))
		}
	}
}

// WithCheckpointBarrier captures tasks and store state at one cooperative
// boundary. The callback must not execute MOO hooks. It must own unversioned
// objects and register the checkpoint's historical view before releasing the
// barrier.
func (s *Runtime) WithCheckpointBarrier(write func() error) error {
	return s.withPausedWorld(s.ctx, PauseCheckpoint, write, func(resume func(), _ error) { resume() })
}

// HandOver runs give while no task runs, as WithCheckpointBarrier does. If give
// succeeds, another process has the world: no task runs here again, and the
// caller must stop the runtime. If it fails, tasks carry on.
func (s *Runtime) HandOver(ctx context.Context, give func() error) error {
	return s.withPausedWorld(ctx, PauseHandOver, give, func(resume func(), err error) {
		if err != nil {
			resume()
			return
		}
		s.cancel()
	})
}

func (s *Runtime) withPausedWorld(ctx context.Context, kind PauseKind, write func() error, done func(resume func(), err error)) (err error) {
	pause := s.beginPause(kind, time.Now())
	defer pause.finish()
	resume, err := s.admission.Pause(ctx)
	if err != nil {
		pause.giveUp()
		return err
	}
	defer func() { done(resume, err) }()
	s.lifecycle.SweepMu.Lock()
	defer s.lifecycle.SweepMu.Unlock()
	s.lifecycle.VMStartMu.Lock()
	defer s.lifecycle.VMStartMu.Unlock()
	pause.reached()
	return write()
}

func (s *Runtime) sliceContext(t *Task) (context.Context, context.CancelFunc) {
	parent := s.ctx
	if n := len(s.sliceParents); n != 0 {
		parent = s.sliceParents[uint64(t.ID)%uint64(n)]
	}
	ctx, cancel := context.WithCancel(parent)
	t.SetCancelFunc(cancel)
	return ctx, cancel
}

// enterBackground is called on an unclaimed task. Kill publishes cancellation
// before the wait and a final state check prevents resurrection at the lease.
func (s *Runtime) enterBackground(t *Task) (*admission.Scope, context.Context, context.CancelFunc, error) {
	ctx, cancel := s.sliceContext(t)
	started := time.Now()
	scope, err := s.admission.Enter(ctx, backgroundAdmissionKey(t))
	waited := time.Since(started)
	metrics.ObserveRuntime(metrics.BackgroundAdmission, taskRuntimeIdentity(t), waited, 0)
	s.timelineFor(t).noteAdmissionWait(waited)
	return scope, ctx, cancel, err
}

// Direct entry arguments have no published VM yet. Pin them before waiting so
// a quiescent sweep can proceed without losing anonymous or waif roots.
type admissionRoot struct{ runtime *Runtime }

func (s *Runtime) pinAdmissionRoots(obj types.ObjID, args []types.Value) *admissionRoot {
	r := &admissionRoot{runtime: s}
	if s.lifecycle.ExecutionStartObserver != nil {
		s.lifecycle.ExecutionStartObserver()
	}
	s.lifecycle.VMStartMu.Lock()
	defer s.lifecycle.VMStartMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.admissionRoots == nil {
		s.admissionRoots = make(map[*admissionRoot][]types.Value)
	}
	values := append([]types.Value{types.NewAnon(obj)}, args...)
	s.admissionRoots[r] = values
	return r
}
func (r *admissionRoot) release() {
	r.runtime.mu.Lock()
	defer r.runtime.mu.Unlock()
	delete(r.runtime.admissionRoots, r)
}

// Called under the runtime mutex and the collector's VM start barrier.
func (s *Runtime) collectAdmissionRoots(anon map[types.ObjID]struct{}, waifs *types.WaifSet) {
	for _, values := range s.admissionRoots {
		for _, value := range values {
			types.CollectAnonymousRefs(value, anon, true)
			if waifs != nil && value.MayHoldFinalizable() {
				found := types.NewWaifSet(nil)
				found.AddReachable(value, true)
				for _, w := range found.Values {
					waifs.Add(w)
				}
			}
		}
	}
}
