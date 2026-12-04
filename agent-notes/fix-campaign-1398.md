<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify quoted input routing and prior conformance evidence | Evidence: with OOB disabled, both real in-process routes incorrectly received the stripped line
- [x] Verify focused regression and prepare publication draft | Evidence: command and waiting-reader cases passed ten race-enabled repeats and body is at `G:/barn-sol-campaign/evidence/issue-1398/pr-body.md`
- [ ] Verify published checks

# Issue 1398

## Goal

Check input quote processing across the waiting reader and ordinary command paths.

## State

`processInput` strips the in-band quote from `InputEvent.Line` before it checks the OOB prefix and the connection's `disable-oob` option. Waiting tasks and `do_command` both consume that modified line. `takePendingInput` already classifies raw input first and preserves the quote with OOB disabled. The packaged `cmd_out_of_band_quote_prefix_unquotes_to_inband` asserts enabled quoting for ordinary text, and `connection_lifecycle_toast_oracle.yaml` covers the `disable-oob` routing option. The report's current Toast source references distinguish the quoted input channel before unquoting.

## Decisions and why

Determine OOB from the original line and transport flag. Strip the quote only on the ordinary path when OOB is enabled. Held input, waiting reader, login and command routing still run in the same order. The focused command and waiting-reader regression includes ordinary quoted text with OOB enabled and disabled, plus unquoted input. The ten-repeat race run returned `ok github.com/MongooseMoo/barn/server 4.132s`.

## Surprises

Open #1597 edits command tokenization, #1598 edits binary transport framing, and #1567 edits reader claim ownership. No same-file change. Preserve preexisting transport `IsOutOfBand` routing.

## Next step

Watch [PR #1634](https://github.com/MongooseMoo/barn/pull/1634). The test uses an in-process stub transport, one actual `read()` continuation, and the listener's ordinary `do_command` hook. It does not invoke a live service. An inert quoted payload with a marker at the start of its ordinary text exercises the classification order in both routes. In the prior code, stripping the quote exposed that marker to the OOB prefix check before any ordinary routing occurred.
