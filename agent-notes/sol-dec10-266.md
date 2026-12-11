<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Verify existing census, tests and mechanism issues against original acceptance | Evidence: audit checked both raw cohorts, the failed same-fixture control, code and named checks.
- [x] Prepare and queue the matched 1/16-player timing comparison with private fixtures | Evidence: Windows overlay executable built, both source fingerprints matched, admission session registered and waiting.
- [ ] Record verified results and remaining acceptance.

## Goal

Verify per-key conflict census and measure the cost of optional detailed
recording on the original Mongoose workload.

## State

The 06:46 tracked sample is a valid census and an ineligible idle overhead
sample. The same-fixture control failed home repair before measurement. The
08:35 archive changed live MOO definitions, and #1682 and #1904 changed other
experimental factors. The full comparison audit is in
`experiments/2026-12-11-mongoose-census-comparison-audit.md`.

#420's original tests cover typed kinds, multi-record validation, error-code
precedence and clean-path allocation. Current source still uses 63 retry
attempts before escalation. `TestCensusCountsATransactionOnce` covers repeat
boundary validation, `TestCensusIsBounded` covers the capped key table, and
`TestConflictReadTimingCoverage` covers a mixed tracked and untracked loss.
The original managed checks for #420 and #1657 report `SUCCESS`.

The Windows test executable built with Go 1.27.1. The local test-only overlay
adds loss, sole and grouped-occurrence counts and actual starting player-room
pairs to the receipts outside the measured intervals. It does not modify
store validation. Optional `BARN_MONGOOSE_STALE_READS` switches clock sampling
and accompanying diagnostic details together. The typed census remains
enabled in both modes, so the controlled series cannot measure the cost of
introducing the underlying census. The older pre-census runs in #420 were
loaded and had materially different catalog conditions.

## Measurement handoff

Command session 12008 is running the Empiricist admission controller. Its
receipt directory is `/root/.local/state/barn/issue-266-quiet.zeDvAf4p`.
The latest verified receipt says `load=5.38 workers=6 completed269=0 active269=1`.
It stages fixture copies only after #269 records all eight accepted arms and
its controller exits. Await six `exit=0 loaded=0` results in off/on/on/off/
off/on order. The matching script in `.tmp/266/summarize.py` verifies the
roster, catalog, fixture and binary identity, then reports player and
transaction denominators, paired rates, aborts and keys above 5%. Private
raw artifacts are preserved under `.tmp/266/arms` and the controller directory.
No eligible overhead result has been measured in this worktree yet.

## Mechanism issue drafts for the coordinator

**Avoid replacing a shared room-air cache map on each miss**

`#53591:room_air` reads the entire `air_seen` map on line 6 and publishes a
replacement on line 23. In the 08:35 archive it appeared in 1,032 of 5,736
lost commits, including 820 sole records. Verify whether separate entries
can be updated without serializing unrelated acoustic rooms. Preserve the
one-second expiry, incarnation check and 256-entry bound. Target the Mongoose
source repository. The event delivery maps are already covered by #1682.

**Attribute global verb memo generation losses to publication keys**

`validateVerbReadsLocked` treats a newer global dispatch shape timestamp as
stale for transactions that use the dispatch memo. The 08:35 draw had 1,228
such losses, including 535 sole. Record the publishing reason and determine
which cases affect the original dispatch path. Preserve lookup and ancestry
validation. The archived census does not establish which races are false.

**Attribute global property memo generation losses to property paths**

`validateReadsLocked` validates property memo users against one global
property shape timestamp. The 08:35 archive had 597 losses, including four
sole. Identify the publishing mutations and lookup paths behind the losses,
retaining definition and ancestry validation. #1235 covers replay lookup
cost, a separate mechanism.

**Attribute conflicting WAIF images to their class and publishing operation**

Ten WAIF rows exceeded 5% in the 08:35 census. The largest covered 672 of
5,736 losses, with 270 sole. The archived `say` and `look` loser rows have
`read_at=?` and no class, slot or publishing operation. Extend diagnostic
attribution enough to establish the producer without exposing runtime values
or choosing a concurrency change before the mechanism is known.

## PR draft

**Audit matched Mongoose conflict census evidence**

Record the available census and failed control attempts, explain the overlap
between per-key shares, and document the fixed-input optional-recording
comparison and its acceptance criteria. Refs #266.
