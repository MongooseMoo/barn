<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Verify existing census, tests and mechanism issues against original acceptance | Evidence: audit checked both raw cohorts, the failed same-fixture control, code and named checks.
- [x] Prepare and queue the matched 1/16-player timing comparison with private fixtures | Evidence: Windows overlay executable built, both source fingerprints matched, admission session registered and waiting.
- [x] Record verified results and remaining acceptance | Evidence: three isolated censuses are recorded and the follow-up verifies the historical idle pair, combined race check and managed conformance.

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

After all eight accepted #269 arms, the census admitted at 20:14 with
`load=0.27 workers=0 completed269=8 active269=0`. The first off arm
passed the Go test but recorded `uncaught=1` for the 16-player cohort
and peak unrelated Windows CPU of 28%. Its native verdict is invalid
and loaded. The raw result remains in the original evidence directory.
The private launcher separates runtime-wide uncaught telemetry from
submitted-command failures and reuses only matching fixture copies.
The next two retries had valid command outcomes and Windows CPU peaks of
27% and 28%. All three off trials contribute a descriptive census with no
idle performance claims. Both hot keys report `stale_at_read=n/a` with
tracking off. The optional overhead controller stopped during preflight so
the exact historical primary census comparison can use the next quiet slot.
That controller has accepted its pre-census master arm. Four census-arm
attempts were valid but loaded and remain excluded. The next attempt waits
in preflight. At 21:33 it recorded zero CI workers and Windows CPU at
22.97% mean and 31.96% peak, above the original limits.
The descriptive controller completed three tracking-on censuses at 21:44
and released the workstation. Each started with its own clean file sandbox
and finished both player levels with zero failed or unsettled commands,
runtime uncaught errors and census overflow. Windows load excludes all
three arms from the performance comparison. Complete 16-player tables of
106, 112 and 109 rows each have the same three keys above 5%. Both shared
delivery maps and the room-air cache have recorded fixes in Mongoose.
Private source receipts remain in `.tmp/266/arms` and the controller
directories. The original shared file sandbox is preserved separately in
private evidence. The historical pair and combined race test are recorded in
the follow-up to #2108. The accepted historical runs completed all 4,518
submitted commands. The three current censuses and historical pair cover
separate acceptance requirements.

## Mechanism issue drafts for the coordinator

The two shared delivery maps have one Mongoose event-delivery owner. Barn
#1682 fixed sibling fork admission separately. The completed world-side
change is documented in Mongoose's `events-no-shared-deliveries` task note,
event delivery notes and changelog entry 1432. No public issue for that
world-side change was found. File a follow-up only if the tracking-on
census identifies an outstanding mechanism.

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
