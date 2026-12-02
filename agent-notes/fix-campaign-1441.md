<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Measure the real property or scalar commit path | Evidence: baseline property commit with 64 verbs measured 4472 B/op and 24 allocs/op in seven samples
- [x] Verify ingestion ownership and reader isolation | Evidence: both corrected focused tests passed ten repeats, and the new test passed five race-enabled repeats
- [x] Draft the verified fix | Evidence: `G:/barn-sol-campaign/evidence/issue-1441/pr-body.md`
- [ ] Verify the published head matches the local commit
- [ ] Verify published pinned isolation and merge

# Issue 1441

## Goal

Remove the verb-list copy from property-only and scalar-only commits while preserving ownership of published data.

## State

`publishStagedLocked` selects `shareUnchanged` for these commits (`db/store/store_cow.go:427–430`). `ownImage` still calls `sharedVerbList` for each one (`db/store/store_cow.go:217`). The loader's `Store.Add` copies only non-verb state, and `Store.AddVerb` initially copies a verb value without detaching its names or source. In the new regression, mutating the input after either ingestion path changed the published view while leaving `NamesString` and `CodeKey` stale. A normal property transaction on the same object also published a different verb backing slice. The seven-run baseline used 4472 B/op and 24 allocations with 64 verbs and 3959 B/op and 22 allocations without verbs.

## Decisions and why

Detach verb inputs through the existing cloning helper during `Store.Add` and `Store.AddVerb`. New numbered objects created at runtime start with no verbs. Later verb-list and node mutations still use a private slice through `cloneObjectSharingVerbs` or `ownFacets`, then replace any edited node. The direct and staged verb-code setters copy source before publication, so the proof reset there can remain conservative. The unstaged constructor inputs and loader setters can still borrow until the store ingests them.

## Surprises

The verb-argument publication test used to expect `AddVerb` to borrow until the next metadata edit. It now asserts detachment at ingestion and checks both retained images after the caller mutates source and names. The new test also keeps a transaction open across property publication and a subsequent rename, preserving its old verb data. Open PRs #1359, #1582 and #1585 touch separate paths in the same files.

Seven sample property-only commits on Windows amd64 with one Go CPU measured 4472 to 3959 B/op and 24 to 22 allocs/op for 64 verbs. The zero-verb control stayed at 3959 B/op and 22 allocs/op. Median times were 5071 to 4449 ns/op for 64 verbs and 4613 to 3901 ns/op for the control. Timing moved in both cases, so the allocation result isolates the improvement. Raw logs are in `G:/barn-sol-campaign/evidence/issue-1441/`.

## Next step

Publish the checked patch. Capture the exact head's pinned Elle histories, manifests and witnesses. Verify hosted checks and merge when the comparison is available.
