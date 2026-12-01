<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and disposition Barn #1475 | Evidence: Wide-frame reads measured 2,977.9 to 754.9 us/op, native writes 3 to 0 allocations/op, and focused duplicate-local and byte-for-byte writer tests passed.
- [ ] Verify PR checks on the reconciled head
- [ ] Verify merge and issue closure

# Barn #1475

## Goal

Confirm the reported behavior and deliver any repair through the merge queue.

## State

`readSuspendedTask` and the related checkpoint reader call `readVMFrame`, where every saved local scans every preceding declaration in `db/format/reader_vm.go:287–294`. Native and Barn v2 names do come from the environment, but the reader accepts duplicate names, whose last environment value is written into the first matching slot. Legacy Barn v1 names can be reordered or missing. The faster path must preserve these rules and existing temporaries.

The suspended VM, queued and interrupted task, and active connection writers repeatedly call fmt for records consisting primarily of decimal integers. The existing `Writer.numBuf` and primitive writers provide reusable storage. The exact field positions, spaces, signs, line endings, and string validation remain part of the format.

[PR #1548](https://github.com/MongooseMoo/barn/pull/1548) passed all 32 checks and entered the native merge queue.

## Decisions

Keep the small-input scan where either dimension has at most 16 entries. For a wide frame, index the first valid declaration slot for each exact name and assign the saved locals in their existing order. This supports both legacy declarations and native or Barn v2 frames, including accepted duplicate names. Use the reusable numeric scratch array for decimal records and share the common activation field encoder. Keep string validation on the interrupted-task status.

## Benchmark

Windows amd64, ten samples per revision at `-cpu 2 -benchtime 100ms`. A 1,024-local activation went from 2,977.9 to 754.9 us/op (-74.65%), with allocated bytes up 17.66% for the index. Writing the representative native frame went from 1,511.5 to 853.0 ns/op and from three to zero allocations.

## Next step

The queue removed the previous green PR for a merge conflict in the suspended-task writer. The reconciliation uses the shared timestamp-rounding helper from master in the reusable numeric writer. Both serialization choices and existing regression cases are retained. Verify CI on the reconciled head and re-enter the queue after runner recovery.
