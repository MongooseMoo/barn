<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify indexed read and setter behavior | Evidence: both index misses failed the list-version assertion and the setter privatized the object
- [x] Verify scoped regression and prepare draft | Evidence: focused race command passed ten repeats and body is at `G:/barn-sol-campaign/evidence/issue-1407/pr-body.md`
- [ ] Verify published checks and pinned isolation evidence

# Issue 1407

## Goal

Verify dependency recording for missing indexed verb reads and avoid staging edits after a failed indexed setter.

## State

`delete_verb` resolves numeric descriptors through `resolveVerbByIndexForRead` and the indexed `set_verb_code` path calls `SetVerbCodeByIndex`. Both transaction methods return `E_RANGE` before `markVerbScan` when the index is nonnegative and absent. `VerbByIndex` already records that observation. The setter invokes `mutableFacets` before validating the index, so `mutableFacetsOf` privatizes and clones the verb facet even for a rejected edit.

## Decisions and why

Record the list version before checking the upper bound, matching `VerbByIndex`. For successful writes, use `mutableFacetsOf` on the validated snapshot object before staging the code. The focused regression and the existing indexed staging test passed ten race-enabled repeats (`ok github.com/MongooseMoo/barn/db/store 2.516s`).

## Surprises

An always-invalid negative index does not depend on list shape. Preserve `E_INVIND` precedence and existing successful index semantics.

## Next step

Verify pinned Elle history and hosted CI for [PR #1628](https://github.com/MongooseMoo/barn/pull/1628). The focused acceptance case confirms that extending the verb list between the index miss and an independent staged write rejects the commit with `E_INVARG` and only `ConflictVerbScan` on the indexed object, for both methods. The independent write stays unpublished. The updated race run returned `ok github.com/MongooseMoo/barn/db/store 2.537s`. Open #1573 changes verb-scan metrics separately, and #1604 changes published verb backing for scalar or property commits. Neither adjusts these indexed transaction methods.
