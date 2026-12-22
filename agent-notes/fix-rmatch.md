<!-- codex-stop: 01a29bfa-8186-79b3-84ac-469971ccebcf -->
- [x] Reproduce on stock WSL Toast and Barn, then fix reverse matching. | Evidence: 12 passed on Toast, 9 failed on Barn before the fix, 127 passed on Barn after the fix.
- [x] Push, open the PR and follow checks. | Evidence: Barn PR #2447 and suite PR #357 are open. Both gh pr checks watchers started.

# Goal

Fix Barn rmatch for #2426 and #2427.

## State

The stock WSL oracle passed all eleven rmatch_anchors cases and admission.
Unmodified Barn failed nine cases. The fixed build passed admission and the
126 selected cases across ten match and rmatch suites. Focused Go tests for
rmatch, the start map, scan bounds and regexp cache passed.
Additional Go cases for missing matches, alternatives, backreferences and
empty subjects passed in the focused TestBuiltinRmatch run.

## Decisions and why

Keep the shared MOO expectations in moo-conformance-tests so both servers run identical cases.
On master, builtins/strings.go:1099 hides the preceding character from ^ by
matching a suffix. Use the whole subject when a pattern needs left context.
At builtins/strings.go:1083 the reverse scan can accept a final empty match
even when $ is required and the first-byte map excludes zero. For these
patterns the time-bounded extended matcher checks for a character ahead or
position zero. The normal suffix scan stays available for independent patterns.
Keep the current suite pin. The companion branch lacks the pinned
create_lowers_empty_top_slot.yaml from the separate open suite PR #348.
Cover both issues directly in Barn's Go tests as well.

## Surprises

Toast admits the terminating zero for .*$ and [^x]*$. Its result for ^. on
abc is 1,1, correcting the old suffix-relative Go expectation.

## Next step

Follow both PRs through their final check results. Leave both open for review.
