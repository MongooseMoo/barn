<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix command selection for stored preposition aliases | Evidence: the database round-trip reproduced four wrong selections; fixed tests passed 20 race repetitions.
- [ ] Verify hosted CI and archive required evidence.

# Issue 1397

## Goal

Match normal command prepositions to the stored canonical aliases while preserving existing wildcard and fallback behavior.

## State

The production input processor calls command.FindVerb after parsing and resolving the player's objects. The database reader and set_verb_args store canonical slash-delimited spellings. The matcher instead parses a single alias, so canonical families reach the unknown-spec wildcard fallback. For the current behavior, stock Toast at the oracle manifest revision compares the parsed numeric spec with the verb's numeric spec or accepts PREP_ANY. The existing managed fixture checks a wrong preposition.

## Decisions

Dispatch will use the shared parser that recognizes both canonical and individual spellings and retain the existing wildcard for unknown and empty stored strings. Exercise the real database codec and ParsePlayerCommand/FindVerb on a disposable room. Cover nonmatching and no-preposition commands, aliases, and the existing fallback.

## Surprises

The focused managed Toast attempt selected capability admission and two existing command tests. Debian returned exit 1 with ConfigUpdateLanguage failing to open /etc/default/locale, and a separate stat probe reported Input/output error. No fresh local oracle result was collected. The fix addresses the existing numeric comparison contract and preserves conformance expectations.

## Next step

Publish and verify the normal hosted conformance and other checks.
