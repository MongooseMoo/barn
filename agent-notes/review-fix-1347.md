# Barn #1347 review repair

## Goal

Exercise the writer-local property memo inside held Elle histories for inherited and absent properties.

## State

The private review found a coverage gap. The unit cases compare the exact store read sets, while the existing held Elle property observer reads its target once after writing the unrelated ledger. The writer memo files on the second lookup and first hits on the third. The repair gives the absent-property and inherited-override observers that third lookup and checks the memo hit on each attempt.

Seed 412 with 40 rounds recorded 687 writer memo hits and one committed observer for each held case. Pinned Elle returned `true` for append and register histories. The `property-shapes` and `property-reads` controls returned `false` with witnesses naming the absent-property and inherited-override rows respectively. Full evidence is in `/tmp/barn-pr1347-elle-seABnC` in WSL Debian.

## Decisions and why

Reuse the existing held definitions and their validation faults. Require each selected observer to use the writer memo before the mutator proceeds. Keep observations and expected history unchanged.

## Surprises

The held definitions already arrange an unrelated write and a competing property mutation. The existing assertion checks the warmed verb dispatch memo only.

## Next step

Verify the full pinned workflow in PR and merge queue CI.
