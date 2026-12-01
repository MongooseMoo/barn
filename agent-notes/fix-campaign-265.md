# Matched Mongoose benchmark baseline

## Goal

Verify the requested 1- and 16-player benchmark baseline and address any confirmed comparison-driver defect.

## Findings

#406 merged the only matching record found, `experiments/2026-10-04-bench-players-toast-vs-barn.md`. Both engines drove 1/16 over TCP on copies of the same source hash (489ff8d1…), but on separate Windows/WSL execution paths and without the real sound catalog. Its Barn 16-player cohort records a home command without terminal acknowledgement, despite the table showing zero failures. The current driver accepts one engine at a time. The distinct matrix tool drives its own evaluator workloads, not the requested closed-loop mix.

Current main() records connection failure in the level and prints BROKEN, then unconditionally returns success and deletes its disposable database. It also only attaches the accumulated levels after completing every cohort, so a late setup exception loses the earlier results. Make incomplete command cohorts visible as invalid in the summary and allow existing failed-run retention to keep the benchmark evidence.

## Verification and disposition

The regression drives the actual CLI reporting path with a mock broken warm-up connection. It uses a synthetic input and no sockets or live servers. The old driver returns 0 (`AssertionError: 0 != 1`). The fixed driver returns 1, labels the cohort invalid despite a zero measured-failure count, and preserves its disposable database and report. Focused output was `Ran 1 test ... OK`.

The current driver pins `/root/src/toaststunt-mongoose-login-20260917/build-release/moo`, a different path from the one in the old record. Its identity is recorded by hash and revision at startup. The fixture and current managed environment are required to produce comparable measurements. Keep #265 open. The two commands in the historical record are separate invocations and no common driver for both engines on this exact mix was found. No private fixture or server load was used for this repair.

## Paired command

The new `--engine both` runs both existing TCP backends in turn and uses the same terminal probe and shared operator-supplied source paths. It records separate executable identities, prepared hashes, cohorts and reports, and compares source and sound hashes, mix, levels and roster in `comparison.json`. A failed cleanup prevents launching the next engine. Its mock test passed for matching cohorts, a broken cohort, mismatched checkpoints, and failed cleanup. A valid real run on both actual engines remains to be collected. The backends remain split across Windows and WSL.

The single-engine command validates source/copy hashes and parses levels before entering its reporting try/finally. It can fail there without writing run.json. The paired driver therefore handles early exceptions, missing reports and incomplete metadata explicitly, keeps previous engine reports, and requires known cleanup before reusing the port. A reported cleanup error blocks the comparison regardless of the returned exit code.

The focused verification actually invokes the missing-source CLI with an absent synthetic path, then exercises later missing-report and missing-metadata cases with the earlier engine already reported. A zero-exit cleanup error is also checked. Three focused tests passed.
