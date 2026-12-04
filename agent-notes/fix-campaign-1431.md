<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm the absent versus explicit-empty sidecar reader contract with bounded writer fixtures. | Evidence: only the one-WAIF/header-only case was accepted incorrectly on the baseline.
- [ ] Publish the repair and compatibility checks.
- [ ] Pass CI, merge through the queue and verify issue closure.

# Barn issue 1431

## Goal

Reject an explicitly empty WAIF identity sidecar when the database declares WAIFs. Preserve the optional legacy sidecar and zero-WAIF checkpoint behavior.

## State

Wave 24 peers cleared ordinary CI with only their workstation Toast comparisons queued.

`db/format/reader.go:194-203` reads the optional sidecar, then compares counts only when the returned slice has elements. `waif_identity_sidecar.go:65-106` returns nil for the absent case and also for a valid header with nothing after it. This lets an existing sidecar skip the count comparison. The comparator should run for every successfully read sidecar, including zero records. The production reader already rejects a digest mismatch in the parser.

The baseline writer-backed regression reproduced the defect in the one-WAIF/header-only case. It loaded without an error. The populated sidecar, legacy missing sidecar, and explicit empty sidecar for a world with no WAIFs all passed.

The parser now returns a non-nil empty slice for a validated header without records. The absent-file path remains nil. The loader uses those distinct results to decide whether to check the count.

## Verification

The four bounded writer-backed cases passed three times after the fix. The populated checkpoint preserved the exact WAIF identity. A missing sidecar still loaded the legacy WAIF definition and the header-only sidecar was accepted for a world without WAIFs.
