<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and implement defensive verifier checks | Evidence: source-based confirmation and passing focused verifier tests for name tags, computed except slots and handler scopes, with compiler-output compatibility cases.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1446

## Goal

Verify required operand and handler metadata before bytecode execution.

## State

The existing verifier skips computed except-code operands and treats static name constants as generic pool indexes. The compiler writes computed clauses as local indexes and emits strings for property and verb names, including keyed property operations. Handler flow currently propagates operand height only. The compiler and VM distinguish ordinary TRY entry (handler installed) and exceptional entry (own handler/group removed). A cleanup terminator may legitimately run after its handler has been removed.

## Decisions and why

Check string names only for static property and verb operands, preserving the ordinary constant pool and dynamic name forms. Check narrow and wide computed except-code local slots before the metadata reaches a runtime handler. Propagate shared handler prefixes through verifier edges, leaving the exceptional edge outside its own TRY and requiring unwind depths to coincide with complete stack groups. Return and cleanup-tail behavior retain their separate paths. Tests are verifier-only and include real compiler output for nested exception and cleanup flows.

## Next step

[PR #1575](https://github.com/MongooseMoo/barn/pull/1575) is published. Verify PR checks, queued integration, and issue closure.

The first CI run found one old regression that required the historical invalid-depth snapshot to pass admission and reach runtime. Retain that fixture and assert the exact depth rejection at the snapshot validator, without running it. The repaired test passed. Existing checkpoint round trips retain normal restoration and Resume coverage for nested unwind transfers. Runtime defensive handling is untouched.
