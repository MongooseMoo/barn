<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix flat elseif nesting | Evidence: the valid flat MOO program failed before the fix and passes after, with saved layout equality and a distinct nested-depth regression.
- [ ] Publish and verify PR checks, merge and closure.

# Issue 1463

## Goal

Keep flat branches distinct from source nesting while compiling MOO conditionals.

## State

The parser parses elseif arms in one source nesting level but stores a right-linked chain of IfStmt nodes in Else. The reflected IR validator counts every link as another nesting level. A genuine else with a nested if has the same shape. Use explicit flat ElseIf storage and keep emitted code, source map, and visible AST behavior.

## Next step

[PR #1560](https://github.com/MongooseMoo/barn/pull/1560) is published. Verify PR checks and follow the queue through merge and issue closure.

The first build found two tests coupled to the prior IR representation. The depth test expected flat elseif to fail above the nesting limit. The database census compared exact shape after canonical formatting, which deliberately folds a sole nested else/if, and reported 19 differences. The repaired census retains canonical format/reparse and idempotence across every row, compares the common lowering, and also verifies exact IR round trips in source-aware mode. The checked-in census expectations are unchanged. The focused parser run passed.

## Decisions and why

The parser now stores elseif arms as siblings. Compiler and native layout visit those arms in their old code order. The validator still counts a genuine nested if and detects malformed IR arms instead of allowing a graph cycle through a sibling edge. The formatter and AST round trip distinguish explicit elseif arms from a nested if in an else body.

The bounded compiler control failed before the change with `Line 520: syntax error`. Afterward, the edited compiler, parser, IR and builtin tests passed, including comparisons against the old lowering's checkpoint fingerprint, line information, and native layout.

Public validation now also has regressions that require the first invalid name in an elseif condition or body to keep its recorded position. A condition one level beyond the nesting limit must fail both full and depth-only validation even when the first arm is valid. Both the new and existing direct IR tests passed ten repeats (`ok github.com/MongooseMoo/barn/ir 0.582s`). When this branch and #1616 meet, carry `ElseIf` into the typed walk at the anchor's depth. Retain the checks for malformed arm wrappers, the condition/body error order, and both siblings-versus-nested depth cases. Adapt the earlier private-walk test to the typed signature; the public regression needs no signature change.
