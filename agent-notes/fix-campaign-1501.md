<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and fix both reported inspector defects. | Evidence: the inspector regression fails with a raw \xe7 byte before the fix and passes after it. The nested 1 MiB property benchmark fell from 11,594,556 B/op to 978 B/op over ten measured iterations.
- [ ] Publish an independent PR and verify its CI.
- [ ] Verify the queue merge has two parents and closes issue #1501.

# Barn object inspector property previews

## Goal

Fix Barn #1501 and take it through CI and the merge queue.

## State

The app's object-info option calls `DumpObjInfo` (`internal/app/app.go:285`). Each property is rendered at `internal/dbtool/dbtool.go:213-216` through `fmt.Sprintf`, which invokes `Value.String()` and fully renders nested lists and maps before slicing the result at byte 57. A valid multibyte string can produce invalid UTF-8 at that cut. A large collection can allocate a full literal just to discard nearly all of it.

## Decisions and why

Use a shared literal formatter that can stop when the preview is full, retaining the existing notation, byte budget and ellipsis. Use the map's existing literal traversal order. The lookup tree is a separate prerequisite for reading that order and can still be populated by an uncached map.

## Surprises

Barn strings allow raw non-UTF-8 bytes by design. The inspector fix must prevent splitting valid characters while preserving the existing raw literal behavior.

## Next step

Publish the independent PR and monitor its CI.
