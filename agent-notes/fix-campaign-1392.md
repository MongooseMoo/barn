<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Trace list range suffix calculation and normal behavior. | Evidence: current list range branch and bounds check, and prior ordinary-behavior tests.
- [x] Verify tiny lists and isolated bounded offset conversion, then draft the fix. | Evidence: both focused tests passed, including the separate integer-bound test.
- [ ] Monitor published hosted CI.

# Barn issue 1392

Bound the list range assignment suffix by the actual list length before converting it to an index.

`executeRangeSet` accepts a nonnegative end beyond the list length, per
`checkRangeSetBounds`. It then converts the end to int and adds one before
testing it in the suffix loop. A large valid input can wrap either conversion
or addition, so the actual suffix is not determined before copying. The
correct suffix is the portion after the end, clamped to the base length.
The string branch already derives a bounded suffix before slicing.
The pinned Toast source calculates a suffix length before copying in its
narrower representable range. Existing ordinary Barn tests pin end-past-list,
append, prepend, negative-start and negative-end behavior.

Clamp the end to `[0, length]` while it is still an int64. The copying loop
uses a zero-based offset below length, so conversion cannot wrap and its
one-based Get argument is also within the actual list. The same NewList
constructor continues to handle value metadata. Tiny ordinary replacements,
insertions, deletions, end-past-length and empty-base cases pass. Large end
values are tested only in the isolated pure offset helper. The focused VM
package reported `ok 0.181s`.

#1295 concerns copy/allocation costs and metadata across several list paths.
This offset remains available to any bulk-copy implementation there.
#1636 edits indexed assignment earlier in the same source file.
