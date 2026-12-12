<!-- codex-stop: 01a2627d-8a1c-7052-a4f0-8cfae170b0da -->
- [x] Check timing evidence and overlapping workflow PRs | Evidence: 48 successful shard-step receipts and review of all six overlapping open workflow/launcher diffs
- [x] Bound the packaged suite step and preserve available artifacts | Evidence: step timeout-minutes is 20; the existing always() artifact list already includes logs, admission evidence, and JUnit
- [x] Verify YAML, ordering, selection, and integration | Evidence: actionlint exit 0, parsed YAML equality after removing timeout, six scoped three-way workflow merges exit 0
- [x] Draft PR text | Evidence: title and body below

# Goal

Bound the existing packaged conformance step, preserving coverage and artifacts.

# Timing and overlap

The longest of 48 successful packaged-suite steps across all four shards
in 12 hosted PR and self-hosted merge-group runs took 256 seconds.
The cap of 20 minutes allows over four times that duration for a slow run.
The stuck hosted shard 3 had exceeded 73 minutes. The timeout applies to
the suite step only, leaving the existing artifact upload eligible.
The upload includes the shard selection and files that the suite
actually produced, including Barn logs and any JUnit or admission report.

Open PRs #2055, #2102, #2103, #2110, #2118, and #2121 touched the CI
workflow or launcher. None adds a cap to the packaged suite step.
The cross-engine launcher work in #2055 and the packaged launcher change
in #2102 use separate workflow hunks.

# PR draft

**Bound packaged conformance runs in CI**

Cap the existing packaged conformance suite step at 20 minutes.
The longest of 48 successful suite steps sampled across all four shards
took 256 seconds. The existing artifact upload runs after a timeout and
includes any logs, admission evidence, and reports the suite wrote.

Validated with actionlint and a parsed workflow comparison covering
test selection, failure handling, upload order, and artifact paths.
The workflow merges cleanly with each of the six open overlapping PRs.
