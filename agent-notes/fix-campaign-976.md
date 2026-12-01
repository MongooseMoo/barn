<!-- codex-stop: 01a22f24-b745-72b2-9d4b-a77840d02bf2 -->
- [x] Trace the two checker workflows and published evidence against issue #976 | Evidence: runs 46643581119 and 46640942231, and issue #1140.
- [x] Verify planted negative controls and document any remaining gap | Evidence: #1088's real-engine generated control and the focused synthetic counts-only report test.

# Barn issue 976

Verify existing generated and Mongoose differential checker workflows using source and public CI receipts.

Issue #976 is open. It requires generated worlds and issue reporting in the nightly cycle, a separate counts-only pinned Mongoose check, and a demonstrated planted difference in both. Merged PR #1088 introduced the checker. Current `fuzz.yml` runs the comparator in `worlds` on the retained and rotated `FuzzWorldCheckpointEffects` corpus and routes its failures through `fuzz_report.py`. The latest completed standalone Mongoose workflow is run 46646082773, but its workflow conclusion alone does not establish a new comparison because the job can reuse evidence.

Run 46643581119 job 142709988273 reports `ToastReadsBarnDatabase` success and a printed `outcome: success`. Issue #1140 was published by `app/github-actions` from run 45489928135 as a `ToastReadsBarnDatabase` divergence. Run 46640942231 job 142619960752 executed the separate pinned Mongoose comparison successfully, printing 287,626 objects, 869,095 records compared and zero Toast repairs. The workflow verifies the fixture hash and Toast pin/options, leaves the database and raw reports in runner temp, and withholds stderr once data may have been read.

The #1088 note records a planted synthetic object difference and a Barn-frame refusal in the real-engine checker. The Mongoose acceptance path has earlier genuine divergences recorded but no discovered dedicated planted-counts report regression. The ordinary CI Python suite can exercise `database_main` with a synthetic checker result and verify exit 1 plus counts-only output. This control is independent of the pinned Mongoose fixture.

The completed nightly world's summary was 977 ran, 977 compared, 0 failed. The #1088 note's Mongoose run 2 is a recorded end-to-end negative using the exact pinned fixture: 869,095 records compared, `outcome: divergence`, `{"P": 55}`, exit 1. Those differences occurred naturally. The new ordinary unit test plants a synthetic property mismatch at the reporting boundary, asserts status 1, and checks that stdout contains only the count and no supplied property values. The focused command ran one test and passed. No dedicated planted real-engine receipt for `database_main` was located. Leave #976 open if that specific experiment remains a separate acceptance requirement.
