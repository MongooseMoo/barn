<!-- codex-stop: 01a2626f-104e-7011-9041-8076ffea49f4 -->
- [x] Verify WAIF missing-property diagnostics on managed Toast. | Evidence: the temporary YAML matched exact code, message and payload on read and write; canonical admission and the case passed, as archived in `.tmp/property-errors-toast.xml`.
- [x] Correct and verify all affected property error paths. | Evidence: baseline reproduced both missing payloads and the untyped built-in write error; focused candidate unit tests passed ten repeats (`ok github.com/MongooseMoo/barn/vm 0.558s`); managed Barn JUnit contains the unchanged WAIF case and canonical admission (`2 passed, 2 deselected`).
- [x] Commit the verified change and draft the PR. | Evidence: the commit contains this note, `vm/op_property.go`, and `vm/propnf_value_test.go`; the coordinator handoff includes the PR title and body.

## Goal

Fix typed property errors in #1960 and #1927.

## State

The fix converts all 13 untyped error sites present on the base and routes all three WAIF missing-property sites through the existing diagnostic path. The stock WSL oracle reports `E_PROPNF`, the message `Property not found: [[class = #N, owner = #M]].<name>` and `{waif, name}` for both read and write. Barn passes the unchanged managed case. The test also verifies preservation of the original mixed-case property spelling and WAIF identity in the payload.

## Decisions and why

Use the existing lazy `propertyNotFound` error for WAIF misses and retain the original diagnostic text for the untyped store errors while carrying their code directly.

## Surprises

PR #2018 refactors both WAIF operations and introduces `waifPropertyDescriptor`. Preserve its class access checks during integration and use `propertyNotFound(waif, propName)` for the descriptor's `E_PROPNF` arm and its no-store read fallback. Use typed constructors for retained WAIF store diagnostics. PR #2025 changes the built-in read guard and has no shared error transformation.

## Next step

Hand the commit to the coordinator for publication. Recheck the overlapping WAIF implementation after #2018 integrates.
