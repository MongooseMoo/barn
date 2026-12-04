<!-- codex-stop: 01a22f24-8b8e-78a1-84b7-80b480d405be -->
- [x] Confirm and fix anonymous task activation persistence. | Evidence: focused typed, legacy, checkpoint and runtime activation tests pass.
- [ ] Publish, verify CI, merge and confirm issue disposition.

# Issue 1427

## Goal

Preserve anonymous receivers and verb definitions in checkpointed task activations.

## State

`readQueuedTaskActivation` decodes the typed receiver and definition
fields, then overwrites them with the raw activation integers. The
checkpoint writer emits object tags for raw definition IDs, including
anonymous ones. Task-only anonymous activation IDs also bypass the
existing checkpoint task-root mapping when held only as scalar IDs.

Use the typed queued fields when present and preserve legacy raw
fallback. Include scalar anonymous activation IDs in checkpoint capture,
then encode the serialization IDs as typed anonymous references. The
queued-task restore path also needs to carry that receiver into its
activation and execution context.

Pinned ToastStunt `src/execute.cc` reads typed receiver and definition
values for newer checkpoint versions and uses the old scalars otherwise.
Its anonymous verb call uses `NOTHING` for the raw numbered receiver.
The repaired writer emits the anonymous serialization reference in the
typed field and `NOTHING` in the numeric compatibility slot.

## Verification

The baseline returned raw integers over the typed references and
retained zero activation-only anonymous objects. The repaired file
roundtrip retains both typed references and both objects in queued and
suspended activations. Tests cover numeric fallback, the dump's
reconstructed queued activation, repeated roundtrip comparison, and the
restored VM and task call stack.

## Next step

Check merge compatibility, hand off the draft, and monitor CI.
