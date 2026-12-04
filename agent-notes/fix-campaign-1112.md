<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Compare live skip reasons with the supported profile and suite definitions | Evidence: run 46691620218 conformance-results JUnit and its pinned upstream conditions.
- [x] Add the independently shippable outbound-off lane and draft the repair | Evidence: CI workflow patch and successful actionlint and diff checks.
- [ ] Monitor published hosted CI.

# Barn issue 1112

Hosted follow-up: investigate failed shard 3 job 142838491552, retain the available raw outbound report and admission evidence, and verify a repaired run.

Repaired run 46706727392, job 142854968763, completed the outbound session with 5 tests, 0 failures, 0 errors, 0 skips. The saved admission report explicitly records `admission::option.OUTBOUND_NETWORK` passed with value false. The four cases are the two disabled loopback/option-map cases in network_matrix, the disabled three-argument options-map case, and the disabled permission case in open_network_connection_options. Original and repaired raw shard reports are retained in `G:/barn-sol-campaign/evidence/issue-1112/`.

The default shard, issue 423 repeats, and local regression step passed. Only the outbound step failed. Its JUnit shows one selected case, `test_capability_admission`, and one setup error: `invalid-comparison: feature option.OUTBOUND_NETWORK differs: oracle=True target=False`. This confirms the managed Barn emitted outbound disabled. The failed artifact has no admission JSON and logs report seven deselections. Shard construction uses packaged `_tests/…` positional selectors, which the launcher translates as part of collecting packaged tests. The new step will use that same interface and a separate matching Toast profile. The pinned suite already declares its stock Toast 64-bit outbound-off profile and runs it with `--no-outbound`.

Admit conformance tests whose feature requirements the selected Barn profile supports.

Run 44957650964 recorded 325 skipped of 14,182. Merged PR #1118 admitted seven feature names and held back both fork aliases because of four observed failures: delayed-fork source line after restart, same-task visibility after an exec task kill, and two load-sensitive suspended-VM restart cases. The manifest and its descriptor test still implement that hold. `agent-notes/fix-run-skipped-conformance-rows.md` records all four exact cases and errors.

Run 46691620218 reported 14,680 rows, zero failures, and 116 skips: 53 `fork`, 10 `forking`, 30 incompatible with `64bit`, 19 missing `named_log_file`, and four incompatible with `OUTBOUND_NETWORK`. The raw report is in `G:/barn-sol-campaign/evidence/issue-1112/conformance-results.xml`. `compiler/lower_control.go` emits the fork opcode, `vm/control.go` yields it, and `engine/task_factory.go` creates the child. Both labels describe the supported statement. A temporary declaration passed the focused manifest test. Publication is deferred until #1643, the open delayed-fork queue-line PR, lands. The other original failures have follow-ups in merged Barn #1128 and moo-conformance-tests #196. The fork-only trial was removed to keep this change independently shippable.

The existing profile `profiles/barn/outbound-off.conf` explicitly disables outbound networking. The independent patch adds a focused managed run under that profile via the existing packaged command. Its three suite files and admissible cases are pinned by the existing CI suite contract. It preserves canonical capability admission, uses a separate context and evidence paths, and leaves the default full-suite selection unchanged. The tests expect the ordinary MOO permission error with outbound networking off.

Before the named-log follow-up, the 19 named-log rows still needed a named-file/reopen server contract. The 32-bit rows remain inapplicable to this profile. Local Debian WSL returned `execvpe(/bin/true) failed: I/O error`; validation of the new managed run belongs to hosted CI.

# Named log acceptance follow-up

Review the remaining named logfile rows, their verified oracle contract, and managed harness support.

The pinned managed runner substitutes `{log}` with the server_dir's server.log. Suite #130 reports focused managed Toast validation with strict admission on the CI-pinned build. Its named rows require USR1 fallback to append a closing marker to the renamed file and a reopening marker to the original path; truthy, aborted and suspended hooks suppress it. USR2 remains a checkpoint request on unhandled signals. Barn #469 landed signal-hook handling, but its branch returns without a default USR1 action and --log-dir writes latest.jsonl. No separate named-log implementation issue surfaced. The managed runner also redirects stdout/stderr to the original server.log descriptor, so the named sink must own emitted logs in this profile to avoid writing to the rotated descriptor after reopen.

The optional flag selects an append-only text sink in place of stderr and keeps the separate JSON directory capture. The server owns the fallback callback and invokes it only after the existing hook disposition. Failure opening a replacement preserves the prior file. Windows opening, append behavior, JSON mirroring and signal-hook dispatch passed ten focused race repetitions (`ok .../logging 1.805s`, `ok .../server 3.973s`). The actual rename/reopen and managed admission run on POSIX; Windows itself rejects renaming an open descriptor. Next retain the hosted shard XML and prove all 19 named rows ran without skips.

Hosted run 46720561709 returned all seven rotation rows in shard 1 and all twelve signal-hook rows in shard 2 with no skips or failures and successful same-shard admission. Its outbound-off shard separately produced five passes including admission and recorded `OUTBOUND_NETWORK=false`. Archived XML and admission evidence are under `G:/barn-sol-campaign/evidence/issue-1112/named-46720561709/`. The standalone Build & unit job failed lint before running tests because the named logfile close error was unchecked. The cleanup now logs a close failure without masking a preceding run error or changing its exit code.

# Merge with master (2026-12-03)

Master had extended the shard-3 "Run local conformance regressions" script with the Mongoose coverage run (coverage.yaml under the promote-numbers profile) and added coverage-results.xml/coverage-admission.json to the shard upload. That collided with this branch's new outbound-disabled step and its upload entries. Resolution keeps master's coverage lines inside the regressions script, then this branch's separate outbound-disabled step, and uploads both artifact pairs. actionlint, gofmt, go vet, go build and go test for cmd/barn, logging, server, internal/app and the root package passed after the merge. Next: hosted CI on the merge commit, then the merge queue.
