<!-- codex-stop: 01a2458b-dda5-7181-b600-1e7032591880 -->
- [x] Prepare the independent fixture correction. | Evidence: only the final coverage result read gains bounded polling in the fixture diff.
- [x] Run the managed coverage fixture with admission and record the result. | Evidence: 32 passed, including the formerly failing assertion and capability admission.

# Coverage child-result polling

The #1832 CI job observed 999, the fixture's initial sentinel. The final read is a separate eval, so its yield does not order it after the child from the owner eval. The previously verified Mongoose Toast oracle returns the required zero once the child writes. Poll the existing property for at most five seconds using the same harness mechanism as other local asynchronous fixtures. Keep setup, the expected value and cleanup unchanged.

The pinned suite selected `builtins/coverage.yaml` and capability admission with the CI Mongoose profile and Barn's `--promote-numbers`. The result was 32 passed, 2 deselected, with zero JUnit errors, failures or skipped cases. The JUnit and admission receipts are in `.tmp/coverage-poll.xml` and `.tmp/coverage-poll-admission.json`. The focused run required no production changes or new CI selector.
