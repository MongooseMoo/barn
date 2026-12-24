package builtins

import (
	"github.com/MongooseMoo/barn/config"
	"github.com/MongooseMoo/barn/types"
)

// builtinCoverageStart implements the Mongoose fork's coverage_start(): begin
// recording the verb lines this task, the tasks it forks and the suspended
// tasks it resumes execute (fork src/execute.cc bf_coverage_start). It needs
// a wizard (E_PERM) and refuses a task already recording (E_INVARG).
func builtinCoverageStart(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	registry := ctx.Session.Coverage()
	if registry.Contains(ctx.TaskID) {
		return types.Err(types.E_INVARG)
	}
	if !beginIrreversible(ctx, "coverage_start") {
		return abortedAttempt()
	}
	recording, errCode := registry.Start(ctx.TaskID)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	ctx.Coverage = recording
	ctx.IrreversibleSideEffect = true
	return types.Ok(types.NewInt(0))
}

// builtinCoverageStop implements the Mongoose fork's coverage_stop(): end the
// recording this task belongs to, for every task in it, and return a map from
// "#OBJ:VERBNAME" (the defining object and the verb's full name) to the
// sorted lines executed, with "!changed:#OBJ:VERBNAME" -> {} for code
// replaced while recorded (fork src/execute.cc bf_coverage_stop). It needs a
// wizard (E_PERM) and a recording to stop (E_INVARG).
func builtinCoverageStop(ctx *Execution, args []types.Value) types.Result {
	if !ctx.IsWizard() {
		return types.Err(types.E_PERM)
	}
	registry := ctx.Session.Coverage()
	if !registry.Contains(ctx.TaskID) {
		return types.Err(types.E_INVARG)
	}
	if !beginIrreversible(ctx, "coverage_stop") {
		return abortedAttempt()
	}
	report, errCode := registry.Stop(ctx.TaskID, ctx.Coverage)
	if errCode != types.E_NONE {
		return types.Err(errCode)
	}
	ctx.Coverage = nil
	ctx.IrreversibleSideEffect = true
	return types.Ok(report)
}

func coverageDescriptors() []Descriptor {
	// A recording lives outside the task's transaction, so a slice that
	// started or stopped one cannot be re-run.
	return []Descriptor{
		function("coverage_start", Ambient, builtinCoverageStart, 0, 0).withEffect(ImplementationOwned).withCapability(config.BarnExtensions),
		function("coverage_stop", Ambient, builtinCoverageStop, 0, 0).withEffect(ImplementationOwned).withCapability(config.BarnExtensions),
	}
}
