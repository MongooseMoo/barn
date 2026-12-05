package vm

import (
	"github.com/MongooseMoo/barn/types"
)

type pendingWaifQueues uint8

const (
	waifPendingRelease pendingWaifQueues = 1 << iota
	waifPendingFinalization
)

// A drain invalidates this index. Rebuild both memberships lazily from the
// independently ordered queues when the running VM next sees a WAIF.
func (vm *VM) indexPendingWaifs() {
	vm.pendingWaifIDs = make(map[types.WaifIdentity]pendingWaifQueues, len(vm.PendingWaifs))
	for _, existing := range vm.PendingWaifs {
		vm.pendingWaifIDs[existing.WaifIdentity()] = waifPendingRelease
	}
	for _, existing := range vm.PendingFinalizations {
		if existing.Type() == types.TYPE_WAIF {
			vm.pendingWaifIDs[existing.WaifIdentity()] |= waifPendingFinalization
		}
	}
}

// TakePendingWaifs returns waifs whose frame references have gone out of scope.
func (vm *VM) TakePendingWaifs() []types.Value {
	if len(vm.PendingWaifs) == 0 {
		return nil
	}
	pending := append([]types.Value(nil), vm.PendingWaifs...)
	vm.PendingWaifs = nil
	vm.pendingWaifIDs = nil
	clear(vm.recentFinalizationCandidates[:])
	return pending
}

// CollectWaifsFromVM adds all waifs currently referenced by VM frames or stack.
func CollectWaifsFromVM(exec *VM, out *[]types.Value) {
	if exec == nil {
		return
	}
	set := types.NewWaifSet(*out)
	CollectWaifsFromVMInto(exec, set)
	*out = set.Values
}

// CollectWaifsFromVMInto records all waifs currently referenced by VM frames or
// stack in set. Callers walking several VMs share one set so the whole capture
// stays linear in the number of references.
func CollectWaifsFromVMInto(exec *VM, set *types.WaifSet) {
	if exec == nil {
		return
	}
	exec.visitValues(func(value types.Value, kind valueRootKind) {
		if kind == valueRootLive {
			set.AddReachable(value, true)
		}
	})
}
