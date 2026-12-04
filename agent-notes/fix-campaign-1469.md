<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix the format contract defect with a bounded regression | Evidence: writer and legacy writer field types traced, and the focused test accepted both valid frame versions and rejected mistyped metadata.
- [ ] Publish and verify PR checks, merge and linked issue closure.

# Issue 1469

## Goal

Confirm the format defect and deliver the verified repair.

## State

The Barn v1 and v2 frame decoders read raw `Int()` or `Obj()` values for scalar and list metadata fields after checking only their containing shapes. Those accessors do not check the tag. The writer uses `NewInt` for program bytes and line positions, handler arguments and codes, pending error code, and move stage and position. It uses `NewObj` for numeric caller, saved object and programmer IDs and recycle IDs. The original v1 writer uses the same object tags for the shared frame IDs. Anonymous receivers retain their actual value separately in `SavedThisValue`.

## Next step

Publish the PR and verify all checks, merge, and issue closure.

## Decisions and why

Extend the existing frame shape check to validate the fields at its single decoder entry. Pending errors validate their own shared code field. Require the existing writer's exact object tag for raw numeric IDs in both frame versions. Keep actual saved receiver values and existing optional shapes intact. The existing format test was expanded with small synthetic field values and successful v1/v2 writer output, including continuations.
