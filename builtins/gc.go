package builtins

import (
	"github.com/MongooseMoo/barn/types"
)

// ============================================================================
// GARBAGE COLLECTION BUILTINS
// ============================================================================

// builtinRunGC implements run_gc() (wizard only; returns 0). Toast's
// bf_run_gc (garbage.cc) runs its anonymous-object cycle collector; it does
// not touch the allocator, so neither does this: a forced Go runtime.GC()
// here cost about a millisecond per call and freed nothing MOO can observe.
func builtinRunGC(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	if runGC := hostOf(ctx).RunGC; runGC != nil {
		aborted := false
		err := runGC(ctx, func() bool {
			if !beginIrreversible(ctx, "run_gc") {
				aborted = true
				return false
			}
			ctx.IrreversibleSideEffect = true
			return true
		})
		if aborted {
			return abortedAttempt()
		}
		if err != nil {
			return types.Err(types.E_INVARG)
		}
	}

	return types.Ok(types.NewInt(0))
}

// builtinGCStats implements gc_stats()
// Returns GC statistics map (wizard only)
// Returns map with color keys: green, yellow, black, gray, white, purple, pink
func builtinGCStats(ctx *Execution, args []types.Value) types.Result {
	// Check wizard permissions
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}

	measure := hostOf(ctx).AnonymousGCStats
	if measure == nil {
		return types.Err(types.E_QUOTA)
	}
	stats := measure()
	result := types.NewEmptyMap()
	result = result.MapSet(types.NewStr("green"), types.NewInt(stats.Green))
	result = result.MapSet(types.NewStr("yellow"), types.NewInt(stats.Yellow))
	result = result.MapSet(types.NewStr("black"), types.NewInt(stats.Black))
	result = result.MapSet(types.NewStr("gray"), types.NewInt(stats.Gray))
	result = result.MapSet(types.NewStr("white"), types.NewInt(stats.White))
	result = result.MapSet(types.NewStr("purple"), types.NewInt(stats.Purple))
	result = result.MapSet(types.NewStr("pink"), types.NewInt(stats.Pink))

	return types.Ok(result)
}

func gcDescriptors() []Descriptor {
	return []Descriptor{
		function("run_gc", Ambient, builtinRunGC, 0, 0).withEffect(ImplementationOwned),
		function("gc_stats", Ambient, builtinGCStats, 0, 0),
	}
}
