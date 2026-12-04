<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Verify caller capture, remapping and restore. | Evidence: VM capture and restore, task root walk, frame codec, and pinned Toast source.
- [x] Verify ordinary suspend and resume behavior and draft the repair. | Evidence: TestCheckpointRestoresForkCaller fails on the original anonymous and WAIF paths and passes all three cases with the fix.
- [ ] Monitor published hosted CI.

# Barn issue 1396

Preserve non-numbered caller values across checkpoint and resume.

VM capture and restore already retain the optional typed caller. A fork
inherits it from its environment even when the body does not use the
`caller` variable. The task checkpoint root walk skips this field and the
Barn frame writer emits only the numeric caller. Live VM and popped-frame
root visitors skip the same field. Toast's pinned source sets SLOT_CALLER
from the calling activation's this and writes the entire runtime environment.
The regression compares Barn before and after a normal checkpoint using the
existing Barn-format checkpoint helper.

The Barn frame writer adds a typed-caller field in v3 records only when
needed. V1 and v2 still decode the numeric caller, and v3 preserves that
field and the numeric type validation in the overlapping metadata PR #1556.
Walking the typed value makes checkpoint capture retain the
anonymous object, rewrite its checkpoint identity, and include the WAIF in
the normal identity sidecar sequence. Live and popped-frame root visitors
now also account for the typed value.

Focused test: the anonymous and WAIF cases reload as the numbered stand-in
`#2` on the original code. The numbered case passes on both versions. With
the repair the anonymous caller resolves to its loaded object, the WAIF
keeps its identity, and the suspended driver resumes and returns 42.
`TestVMFrameMetadataCallerVersions` covers the v1 and v2 numeric fallback
and v3 typed primitive, rejects an absent or invalid v3 value, and checks
that v3 keeps the original numeric slot.
