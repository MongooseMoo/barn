<!-- codex-stop: 01a2458b-dda5-7181-b600-1e7032591880 -->
- [x] Preserve the startup failure and capture the invalid home-read receiver privately. | Evidence: runtime eval reproduced E_INVIND with the receiver and validity in the private payload.
- [x] Verify the focused runtime regression. | Evidence: `TestMongooseHomeRepairReadRetainsInvalidReceiver` passed, including the unchanged missing-property fallback.

# Goodput startup home-read failure

The private Goodput bundles show E_INVIND in the home-repair eval before the first cohort. The pinned checkpoint has no numbered object with the invalid flag. Collect the loop-local receiver and immediate validity verdict only after the original property read raises E_INVIND. Keep the exception, the original error tuple, and the repair prerequisites. The existing workflow filters harness output for public logs and keeps the private failure bundle. The fixture repin work in #1907 changes the workflow and its driver and has no Go harness overlap.
