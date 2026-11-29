# ci/split-jepsen-elle

## Goal
Split jepsen.yml and elle.yml PR/merge_group runs into matrix entries so each job finishes in ~6 min, no run dropped.

## State
Started.

## Findings
- Measured from job logs (queue runs 46246107214 / 46246107328, jobs 141293531445, 141293531458, 141293545391):
  - campaign: setup to 09:12:28 (~1.5 min: elle-cli 25 s, go build 12 s, lein do test,uberjar 47 s); main PR campaign run 09:12:28-09:19:03 = 395 s; transport-stall control 09:19:03-09:20:34 = 91 s.
  - stages: setup ~1.5 min (elle checkpoint go tests ~10 s, lein uberjar ~28 s); stage schedule 147 s; checkpoint-mixed-pair 42 s, checkpoint-drop-append 39 s, checkpoint-duplicate-append 37 s; pending-effect-retry 75 s; relationship-reads 82 s; verb-memo 83 s; hot-memo-guard 25 s.
  - elle: setup ~35 s; unittest + TestElleRecorder + clock-swap test 15 s; drop-append 4 s; lifecycle 6+7 s; held 18 s; hot-map-carry-after-prune 9 s; seeds ~18 s each; each FAULTS case ~13 s (21 faults ~280 s).
- Floor: the main PR campaign is ONE jepsen_checkpoint.py invocation of 395 s; with setup its matrix entry is ~7.5-8 min. It cannot reach 6 min without changing the run's arguments, which the job forbids. Moved `lein test` to the transport-stall entry to take ~20 s off the main entry's setup.
- No consumer of the artifact names outside the two workflows (grep: only docs/notes mention them).
- check_elle.py: `--cases LABEL...` (mutually exclusive with --replay/--fault), labels = CASES in run order: checkpoint-drop-append, lifecycle-healthy, lifecycle-finished-task-index, held, fault-hot-map-carry-after-prune, seeds (every --seeds seed), fault-<each FAULTS>. Default all. main() split into one function per case (CASE_RUNNERS). test_check_elle.py: selection tests + a test that elle.yml's matrix `cases:` lines name every case exactly once (red before elle.yml was sharded, green after).
- elle.yml: shards job (healthy+prechecks / faults-1 / faults-2), same shards in every mode (extended and dispatch run the identical case set; seeds come from run number, shared by shards). Summary job `isolation` keeps the required name. Artifacts per shard: elle-evidence-<sha>-<shard> (not merged).
- actionlint v1.7.12: elle.yml clean (errors reported only in alarm-investigate.yml / claude-fix.yml, unchanged pre-existing `$/` uses).
- jepsen.yml: campaign-runs matrix (campaign / transport-stall; `lein do test, uberjar` only in transport-stall, `lein uberjar` in campaign) and stage-runs matrix (schedule / checkpoint-controls [3 checkpoint controls + the elle checkpoint go tests] / effects-relationship [pending-effect-retry, relationship-reads] / memo [verb-memo, hot-memo-guard]). Every invocation's arguments unchanged; the extended branches stay inside the campaign and schedule parts, so extended mode runs the same invocations (split across the same jobs). Summary jobs `campaign` and `stages` keep the required names, `needs: [tested, <matrix>]`, `if: always() && needs.tested.outputs.hit != 'true'`, and fail unless the matrix result is success. `record` still needs [campaign, stages]. Artifacts per entry: jepsen-evidence-<sha>-<part>, jepsen-stage-evidence-<sha>-<part> (not merged).
- Expected PR wall clock per job from the measured step times: campaign ~8 min (single 395 s invocation, floor), transport-stall ~3 min, schedule ~4 min, checkpoint-controls ~3.5 min, effects-relationship ~4 min, memo ~3.5 min; elle shards ~2.5-3.5 min each.
- Summary behaviour change: if `tested` itself fails, the summary jobs now run and fail (before, the required jobs were skipped, which passes).
- docs/elle-isolation.md: documents --cases and that a new fault must be added to an elle.yml shard.
- Validation: actionlint v1.7.12 (no findings in jepsen.yml/elle.yml; 16 pre-existing findings in alarm-investigate.yml and claude-fix.yml; shellcheck not installed locally, so run: scripts were not shellchecked); zizmor 1.32.0 --offline: 7 help[self-repository] only, all on pre-existing `./.github/actions/...` uses lines; unittest 9 tests OK (python 3.7 and 3.13); jepsen_checkpoint.py --help parses on 3.13 (local python3 is 3.7, which rejects the file's pre-existing walrus operator at line 1067, unrelated to this change).

## State
Done; committed on ci/split-jepsen-elle, not pushed.

## Next step
Publish (push + PR) is the caller's. Watch the first PR run's job durations against the estimates above.
