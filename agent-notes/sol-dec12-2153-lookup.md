<!-- codex-stop: 01a26c7e-2b5a-7b00-ac32-c4c734aee293 -->
- [x] Measure duplicate lookup costs on ordinary verb calls. | Evidence: paired store runs improve 8.62% static and 8.01% dynamic. Paired VM runs show no significant overall change.
- [x] Verify a faster lookup preserves receiver, verb, and wizard dependencies, or record why an improvement is unverified. | Evidence: focused store and engine race tests pass, including the monitored wizard-bit changes and staged verb changes.
- [ ] If publishing an improvement, run pinned isolation checks and watch required checks and merge.

# Barn #2153 verb-call lookup

## Goal

Reduce redundant store work during verb calls while preserving visibility,
authority, and the exact return or error produced by the existing path.

## State

The VM records receiver validity before lookup. It reads the selected
verb's owner wizard flag only once the code compiles and frame admission
succeeds. The static site carries the ordinary resolver's memo record.

The candidate reuses a marked verb from an immutable definer. The original
receiver and wizard reads keep their positions. Interleaved timings confirm
the store improvement and show no significant difference end to end. The
pinned checker is running.

## Decisions and why

Preserve those observation points and the original receiver's absent read
when it falls back to the object prototype. The stack and argument changes
are owned by the worker for the separate PR.

## Surprises

Receiver validity includes a scalar read. A successful ancestry scan only
supplies a verb-list/dispatch dependency and cannot replace that read.

## Next step

Finish the pinned checker and publish the verified store improvement.
