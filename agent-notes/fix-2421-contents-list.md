<!-- codex-stop: 01a29ade-079f-7993-8f87-b88978901140 -->
- [x] Resolve #2421 in an isolated Barn worktree and measure the reproduction. | Evidence: TestContentsListReuse went from 3 allocations per read to 0. BenchmarkContentsRead results below.
- [ ] Publish the branch and a PR against master.
- [ ] Obtain green required CI including pinned Elle and merge through the queue.
- [ ] Verify the two-parent merge and issue closure.

# Goal

Reuse the immutable MOO contents list until room membership or order changes.

## State

Branch fix/2421-contents-list in C:/Users/Q/code/barn-2421 starts at origin/master.
The original vm/op_property.go:769-773 and db/store/store_txn_relationships.go:478-484
copied IDs and rebuilt a list. ContentsValue now returns a lazily built list shared
by readers of the same contents. Each nonempty contents image has a separate
initialization record. Empty rooms reuse the existing empty list.

Windows amd64, Go 1.27.4, Ryzen 9 5950X, full Runtime.Eval including creation and moves.
Medians of three samples of three iterations with the same benchmark on both revisions.

| Objects | Reads | Before | After | Speedup |
| --- | --- | --- | --- | --- |
| 30 | 100000 | 111.07 ms | 21.80 ms | 5.1x |
| 300 | 50000 | 299.05 ms | 14.15 ms | 21.1x |

TestContentsListReuse, TestOrderedEdgesCurrentRoom and TestRenumberRefreshesContentsList
passed, covering private and published lists, stale read validation, wide moves
rebased on a changed room and renumbering.

## Decisions and why

Keep the copy-returning ID API for Go callers. Track the relationship on every VM
read, including hits. Benchmark the wizard's MOO program with both reported sizes.
No deployment or changes to other repositories.

## Surprises

The store copies object structs and rebases moves on current contents. A lazy
list must belong to the immutable sequence and survive shallow copies safely.

## Next step

Publish the PR, watch the seven required checks and follow the protected merge queue.
