<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify the queued display gap | Evidence: exact managed Toast case and local two-checkpoint baseline
- [x] Verify the display change and prepare the PR draft | Evidence: ten race-enabled repeats and body draft in the evidence directory
- [ ] Verify published checks

# Issue 1119

## Goal

Verify the queued line for a delayed fork restored from checkpoint while preserving its source header and runtime locations.

## State

The exact delayed-fork case passed all three Toast profiles in managed suite runs 44958382522 and 46431540166. Its first-restart queue assertion expects line 1 after a live fork reported line 6. The corresponding Barn diagnostic reported 6 after restart; current Barn proof run 46683530123 skips the gated case with `Requires feature: fork`. The restored task's synthetic activation reports the saved source line to `queued_tasks()`, while its actual compiled VM needs that source origin for executed locations. Before the patch, the focused two-checkpoint Barn fixture reported line 3 at both reads after restart. Both headers and the eventual `E_TYPE` traceback on line 4 were already correct.

## Decisions and why

Use a normal MOO delayed fork, production checkpoint writer and production load path. For a queued, unstarted source-restored fork, display line 1 in the task row. The live fork still lists its enclosing source line. The fixture now verifies line 1 after two real Barn checkpoint/restart cycles, both saved headers remain 3, and the eventual `E_TYPE` traceback remains at actual source line 4. The focused ten-repeat race run printed `ok github.com/MongooseMoo/barn/engine 8.657s`.

## Surprises

Open #1626 adjusts source header persistence and the re-save of a fork with a later first emitted instruction. The queued-list display can be repaired independently through the production source-restored `ForkInfo.Body == nil` representation. A new live fork must have a valid nonnil compiled body. Keep the display case confined to queued forks before execution.

## Next step

Publish the verified display repair as a partial outcome. Toast #110 records a different path where a restored fork runs and suspends before its next checkpoint. Its queued-fork comment infers second-save header 1 from the cache lookup; neither current managed row nor the comment is an exact second queued checkpoint experiment. Do not apply that inferred write behavior to Barn's saved source origin. #1626 preserves the real header; this patch only changes the displayed row. #1121 and #1120 still lack complete current admitted Barn receipts, and #1112's `fork` admission remains outstanding.
