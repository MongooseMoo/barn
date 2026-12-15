# Nightly fuzz failure and the machine (2026-12-15)

## Goal

Q 2026-12-15: "Please diagnose the nightly fuzz failure and fix the machine.
Read notes about the machine/previous fixes". Done = cause of the latest red
nightly fuzz run stated with evidence, the machine (fuzz compute + automatic
repair worker) repaired and checked. Not included: push, PR, posts.

## State

- Latest finished cycle 49412168623 (dedicated-once, head b35963f5), red
  lanes FuzzCheckpointResumeEquivalence and ToastDifferential; acceptance
  success.
- FuzzCheckpointResumeEquivalence: "ExportNativeSnapshot: frame 0 (#0:): no
  held value for native operand kind 0 from *ir.PropertyExpr" = #1680. Fixed
  by #2252 (9c5b8080, 2026-12-14 23:10Z), which is NOT an ancestor of
  b35963f5. Current cycle 49528713744 (head 24bb8214, includes #2252):
  FuzzCheckpointResumeEquivalence success.
- ToastDifferential: 18 divergences, 4155 aborted on both, 15 toast crashed,
  79 unknown. Reported on #2178 (E_TYPE vs E_INVARG) and #2206 (callers()
  under eval). Most rows are function_info() order (Barn alphabetical, Toast
  registration order).
- Compute: runners mongoose-barn-fuzz-2..4 offline, guest listeners 2..4
  disabled+inactive. Deliberate: host unit rewritten 2026-12-02 06:03Z to
  -smp 6 -m 8192, MemoryMax=10G, CPUWeight=10 after the production host's
  global OOM; commit 3718568c "fuzzing shrank to a single runner",
  FUZZ_MAX_PARALLEL=1. One lane at a time = ~8h20m cycles. Not a fault.
  Repo .github/runner/barn-compute.service still says -smp 24 -m 32768,
  MemoryMax=36G: the tracked file does not match the live host.
- Repair machine: #2178 labelled repair-needs-attention after the old worker
  (pre-#2174) could not download the artifact (sandbox allowlist, finding R4
  of fuzz-repair-audit-dec12.md); never retried after #2174's fix.
  #2206 -> Claude PR #2207 parked needs-decision by the scope rule (removes 6
  lines of internal/dbtool/eval_test.go, no fuzz input).

- Repair worker (WSL pid 1528120) alive; /opt/barn-repair is 156 commits
  behind but no repair_* / claude-fix.yml / prompts change in between.
  fetch_inputs (repair_worker.py:127) now downloads
  fuzz-failure-ToastDifferential (artifact 16643576392 exists, not expired).
- Done: dispatched claude-fix.yml issue 2178 provider=codex (run
  49622157451 success, label codex-repair added), removed the stale
  repair-needs-attention label. Worker's first try failed at `go mod
  download` (connection reset by peer to proxy.golang.org); the label stays
  and the worker retries after 900 s (repair_worker.py:636).
- Worker log: 22 of 153 lines are stage failures, all transient network
  (GitHub 503, reset, TLS timeout). 40/40 curl to proxy.golang.org passed
  from WSL and Windows at 19:05Z. No machine change for it.
- Branch fix/fuzz-nightly-dec15: tracked barn-compute.service set to the live
  -smp 6 -m 8192 / MemoryMax=10G / CPUQuota=600%; README sizing paragraph
  rewritten. Live host also has a `systemctl set-property` drop-in
  (MemoryHigh=9G, CPUWeight=10) not tracked in the repo.

## Decisions and why

- Did not re-enable listeners 2..4 or resize the guest: the shrink protects
  the production host after a global OOM; restoring capacity is Q's call.
- #2207 stays needs-decision: the scope rule (automatic-machine.md) parks it
  for Q.

- fuzz_ops.py: GUEST_PROBE prints `enabled <slot> <is-enabled>`; a disabled
  listener and its runner are not problems; status shows "disabled on
  purpose". Fixture guest-probe-one-listener.txt captured from the live guest
  2026-12-15. test_fuzz_ops 11 OK. Live `status --host` -> "No problems
  seen"; `--json` parses (disabled [2, 3, 4]). Committed on the branch.

- Worker retry of #2178 logged "repair #2178: patch" and opened PR #2282
  (codex/issue-2178, "Preserve raw bytes in MOO match and rmatch patterns").
  The current cycle 49528713744 reported the same signature on #2178 at
  19:14Z, so ToastDifferential is still red on master until #2282 lands.

## Next step

#2282 goes through the worker's own conformance/check stages. #2207 waits on
Q (scope rule). Push/PR of fix/fuzz-nightly-dec15 not ordered.
