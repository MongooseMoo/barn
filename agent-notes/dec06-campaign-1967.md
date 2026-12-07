<!-- codex-stop: 01a24dbb-3c40-7e51-8ded-1d761d9b8d03 -->
- [x] Implement and verify issue 1967 | Evidence: both focused regressions passed, and first-element benchmarks measured 16112 B/op and 23 allocs/op for every input size and both binding forms.
- [ ] Commit implementation
- [ ] Verify published PR checks

# Goal

Implement lazy string loops for Barn issue 1967.

# State

New lowering retains the source string and computes the byte length in constant time. The cursor tracks byte position, with the hidden key slot tracking character position for indexed loops. Previous checkpoint fingerprints retain their original lowering. Native export projects characters to a list, preserving Barn character boundaries in the native format.

# Decisions and why

The cursor, source, and character position remain ordinary locals, so in-memory continuation and checkpoint machinery retain them without a new serialized representation.

# Surprises

The opcode space is exhausted. The length-and-columns mode uses the existing iterator instruction's mode operand. Its two previous modes keep their original behavior.

First PR-head CI failed two checkpoint tests. The new loop bytecode uses 77 bytes instead of 79, and the declared-spelling fixture mixed a current instruction pointer with a historical program fingerprint. The fixture now runs and saves the actual historical program. Both tests and the lazy iteration regressions passed together.

# Next step

Publish the fixture correction and watch the resulting PR head.

# PR draft

Closes #1967

String loops retain the immutable source and decode one character per iteration. The byte cursor preserves raw invalid bytes and the indexed form binds one-based character positions. The prior compiled layout remains available for existing checkpoints.

The focused VM regressions cover source replacement, multibyte and invalid bytes, duplicate bindings, continue, and both checkpoint formats. At 64, 4096 and 65536 bytes, both early-return forms measured 16112 B/op and 23 allocs/op, matching direct indexing in the same run. The full traversal benchmarks also passed.
