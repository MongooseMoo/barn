<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Route all seven reported output quota exits through the configured behavior. | Evidence: All seven focused subtests failed with E_QUOTA before the fix and passed with both option values after it.
- [ ] Publish and verify exact-head PR CI.
- [ ] Verify two-parent queue merge and issue closure.

# Barn #1503 builtin quota handling

## Goal

Honor `max_concat_catchable` when the reported builtins exceed Barn's existing output limits.

## State

The two `mapdelete` forms, `mapmerge`, `encode_chars`, `decode_chars`, `graphemes`, and `implode` each turn a failed output limit check directly into `E_QUOTA`. `Execution.spaceResult` raises `E_QUOTA` when `max_concat_catchable` is true and otherwise returns the VM's uncatchable seconds-budget abort. Preserve the existing checks and their limits. The pinned Mongoose Toast `mapdelete` does not enforce a result quota, so its map result is outside this requested Barn policy change.

## Decisions and why

Exercise both flag settings through builtin dispatch with small ordinary values and small configured limits.

## Surprises

The list and scalar `mapdelete` forms have separate quota exits.

## Next step

Both the table-driven quota result test and the existing mapdelete pending-limit test pass (`ok github.com/MongooseMoo/barn/builtins 0.244s`). Publish the independent PR and monitor it.
