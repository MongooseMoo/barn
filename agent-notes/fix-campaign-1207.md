<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Match the recorded outcome to the attached sample and the current producer. | Evidence: archived original F15153 and later F03268 reports and raw transcripts, and merged PR #1214.
- [x] Verify the ordinary error semantics and draft a repair or disposition. | Evidence: TestMapLiteralReportsInvalidKeyType reproduces the missing payload, verifies the corrected payload and checks indexed assignment.
- [ ] Monitor published hosted CI.

# Barn issue 1207

Correlate the reported differential and determine whether the reported behavior is already repaired.

Merged #1214 explicitly ties the original input hash to `locate_by_name("")`
in a catch code list: fixing the empty search removes the early E_RANGE.
It also records the exact remaining map-key error message and payload,
with a harmless single-probe reduction. The newest issue comment has a
different sample hash and reports float property-name E_TYPE versus E_RANGE.
The two archived differential records will establish which cases each
group contains before attributing the current issue to a producer.

Raw run 45906650714 identifies the original digest as probe F15153.
Toast's record is the full map key mismatch and Barn's record is E_RANGE.
Raw run 46643581119 identifies the newer digest as F03268, with the
distinct float property mismatch. The differential groups both under
the same pair of error codes even though their producers differ.

The compiler emits a zero-tick index-set for literal map insertion.
Ordinary indexed assignment emits a one- or two-tick index-set. Toast's
literal insertion reports expected map key types while its independent
indexed assignment emits bare E_TYPE. Using the existing prefix at
dispatch can distinguish the operations without changing bytecode or
invalidating checkpoint program identities.

The original focused case returned `{E_TYPE, "Type mismatch", 0}`.
After the repair it supplies the full recorded payload and message. The
indexed assignment case returns its previous bare E_TYPE in both versions.
The fixed test passed (`vm 0.227s`).

The later attachment's first map value ranges over the empty map produced
by an earlier reversed range. Pinned Toast source uses a none sentinel
for an empty map's first key; Barn uses a numeric fallback. This is a
likely reason the second case reaches float property access in Toast but
stops with E_RANGE in Barn. A separate exact oracle test is needed before
changing empty-map boundary semantics. This repair refers to #1207 and
keeps the issue open.
