<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify reachable operand failures | Evidence: all four ordinary list expressions failed on the branch base
- [x] Verify operand accounting and preserved error values | Evidence: all four cases pass in ten race-enabled runs
- [x] Prepare publication draft | Evidence: `G:/barn-sol-campaign/evidence/issue-1410/pr-body.md`
- [ ] Verify published CI

# Issue 1410

## Goal

Verify VM operand accounting for ordinary language errors in non-debug verbs.

## State

Normal compiled list expressions with `#0.(name)`, `#0:(name)(4,5)`, `#0:(name)(@{4,5})`, and `#0:unused(@5)` failed the `{8, E_TYPE, 9}` check. The first, second and fourth returned scalar `E_TYPE`. The third returned `{4, 5, E_TYPE, 9}`. The dynamic handlers discard only the invalid name, and the named splice error discards only the assembled argument value. They leave the receiver and sometimes arguments beneath the error value. The verifier assigns those operands to the operation's inputs.

## Decisions and why

The existing managed runs recorded in `fix-nondebug-keyed-property.md` establish that a no-debug expression error leaves one error value and preserves surrounding list operands. The packaged verb-debug fixtures establish arithmetic, missing property and missing verb errors as values. This repair applies that existing VM contract to valid compiler-emitted reads and calls.

## Surprises

Dynamic assignment duplicates the RHS before the setter. A setter change needs the exact oracle result and must account for that preserved RHS. The ordinary compiler creates a zero-pair map and emits individual inserts, so there is no ordinary producer for the nonzero `MAKE_MAP` branch. Zero-result statement handling and loop unwinds need their own exact language evidence. The latest scoped managed WSL attempt is documented with the launcher I/O error in issue 1423's evidence. Keep this issue open for the unresolved cases.

## Next step

Publish and watch CI. The focused VM race test returned `ok github.com/MongooseMoo/barn/vm 2.338s`. Open #1614 changes the splice producer's diagnostics, #1594 changes unwind finalization, and #1359 changes frame bookkeeping. None changes this operand consumption.
