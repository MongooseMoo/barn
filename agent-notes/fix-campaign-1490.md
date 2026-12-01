<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1490 with a focused regression. | Evidence: TestDeleteVerbPublishesNewImage reported a retained pointer before the fix and passed afterward.
- [ ] Publish the fix and verify green PR checks.
- [ ] Verify the two-parent merge and issue closure.

# Release deleted verb pointers

`Store.DeleteVerb` resolves the local verb and calls `deleteResolvedVerbLocked`, which republishes an object image and removes the verb through `deleteVerbAtIndex`. The helper also services transaction and commit replay deletion. The existing append at `db/store/store_verbs.go:287` shrinks the slice but leaves its former final slot populated. Deleting the only verb keeps its pointer in the new image's backing array. The new image should clear that slot while the prior published image retains its verb.

`slices.Delete` clears the removed tail slot and keeps the existing verb index rebuild. `go test ./db/store -run '^TestDeleteVerbPublishesNewImage$' -count=1` reported `published verbList backing slot 0 retains a verb after deletion` before the fix and returned `ok github.com/MongooseMoo/barn/db/store` after it.
