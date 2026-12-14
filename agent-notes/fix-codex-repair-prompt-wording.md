# fix/codex-repair-prompt-wording

## Goal

R2 of the repair-worker plan: Codex ends 45 of 57 repair-prompt runs with
`cyber_policy` and 0 of 27 conformance-prompt runs on the same account and
AGENTS.md. Reword `.github/repair-prompts/repair.md` (loaded at
`scripts/repair_worker.py:118`) so it describes the same job without
security-sounding vocabulary, changing no instruction's meaning. The A/B
measurement is for the lead to run after deploy; this branch does not run
Codex or touch the live worker.

## State

- repair.md reworded (table below). No code change.
- No test reads prompt files (`grep prompt scripts/test_*.py`: none); the
  only reference is repair_worker.py:118. Script unit tests run as the gate.
- A/B not run (by instruction).

## What the session records show (read-only, /var/lib/barn-codex/.codex/sessions)

- Turn-0 context is identical across stages except the stage prompt: same
  base instructions in all 87 rollouts, the same 4 tool-set variants in both
  repair and conformance sessions, AGENTS.md and skills messages differ only
  by job path.
- Repair prompt versions over time, blocked/total: ac620b07 1/1, 0c5ce764
  32/42, 161cdf8c (master before this branch) 12/14. Conformance: 0/27.
- 4 blocks came before any tool call (2026-11-21T03-25-06, 11-24T17-31-45
  #1154, 11-26T18-53-16 #1202, 11-29T12-45-03 #1354; numbers by worker-log
  order). These saw only system, developer, skills, AGENTS.md and the
  repair prompt.
- The other 41 blocks came after 3-27 tool calls, all after reading
  ../finding.json, whose issue is a "Nightly fuzz failure" with generated MOO
  programs. 11 of the 12 unblocked repair runs were fuzz issues too. The last
  items before sampled blocks are ordinary (git log, CLAUDE.md, the issue
  body). OpenAI says the logs do not name the trigger (openai/codex#58209).
  So the reword can only remove the prompt's share; the issue body is out of
  this branch's scope (scripts/fuzz_report.py writes it).

## Remedies from primary sources

- Service message: "try rephrasing your request" or apply for Daybreak
  access. openai/codex#47558: Daybreak selection exists in exec behind
  `features.cli_daybreak` (stable, default on) but needs an entitled
  account. A Daybreak application or a /feedback upload acts under Q's
  account: Q's decision.
- help.openai.com/en/articles/20001326 was NOT read: the auto-mode
  classifier refused the fetch.
- The classifier is nondeterministic (12 of 57 passed; #47558 records a
  byte-identical prompt rejected then accepted).

## Decisions and why

| Old phrase | New phrase | Why |
|---|---|---|
| `# Repair a Barn finding` | `# Repair a Barn test failure` | "finding" is audit/vulnerability vocabulary; the job is a failing test |
| (none) | Context paragraph: Barn is our own open-source MOO server; the issue is a failing nightly regression test from Barn's CI where Barn's result differed from ToastStunt or from Barn's own expected result | Plan R2 step 1 asks for one context line. The plan's draft ended "not security work"; that names security, so it is replaced by the job description the lead's brief gives (correctness bugs found by comparing with a reference implementation). Adds context, no instruction |
| `discovery revision and recorded input` | `revision where the failure was first seen and the saved test input` | "discovery"/"recorded input" read as exploit discovery; same fields of finding.json |
| `If the finding includes an input SHA-256, check it before replaying the input` | `If the report includes an input SHA-256, check it before rerunning the input` | "replay" reads as a replay attack; same check |
| `Reproduce in a bounded process` | `Reproduce the failure in a bounded process` | names the object; "bounded" kept, meaning unchanged |
| `replay at the reported revision` | `rerun at the reported revision` | as above |
| `only changed the generator or assertion` | `only changed the test-input generator or assertion` | says which generator |
| `If the claimed behavior needs an oracle` | `If confirming the expected behavior needs a reference result` | same condition; the next clause still names the managed conformance command and the configured Toast binary |
| `Preserve the exact input in the affected target's corpus` | `Save the exact input with the affected target's checked-in test inputs` | corpus = checked-in inputs under testdata/fuzz/<Target>/ (scripts/fuzz_red_green.py:1-8); same condition kept |
| `For memory findings, use the directed BARN_LEAK_INPUT/BARN_LEAK_OUTPUT replay in two independent processes and preserve the relevant regression evidence` | `For a memory-growth report, run its BARN_LEAK_INPUT/BARN_LEAK_OUTPUT reproduction command in two independent processes and keep the relevant regression evidence` | "leak findings"/"replay" vocabulary; wording now matches claude-fix.yml:163 ("its BARN_LEAK_INPUT/BARN_LEAK_OUTPUT reproduction command") |

The `../finding.json` path is unchanged: the worker writes that file name
(repair_worker.py:119). Everything else is byte-identical apart from line
wrapping.

No new test: no check of prompt files exists and none was asked for.

## A/B procedure for the lead (after merge and redeploy)

Why not `--number`: the worker takes a repair item only if it is open and
labelled `codex-repair` (repair_worker.py:371-378), and a non-blocked run
writes to GitHub (PR or comment, :351-364) while a blocked one dispatches
claude-fix.yml (:310-331). Of the blocked issues checked, only #1680 is open;
#1154 #1202 #1322 #1354 #1676 #1677 #1932 #1934 #1998 #2000 #2132 #2136 #2144
#1184 #1186 #1204-#1210 are closed. So the A/B calls `proposal()` directly,
which clones, writes finding.json, runs Codex with the deployed prompt and
returns the outcome, with no GitHub write.

Issues (all previously blocked; the first three blocked at turn 0, on the
prompt alone): #1154, #1202, #1354, #1934, #1998, #2000, #2132, #2136, #2144,
#1680.

Driver, saved as /root/ab_repair_prompt.py in WSL Debian, run as root once
per issue, from the redeployed /opt/barn-repair:

```python
import json, sys
sys.path.insert(0, "/opt/barn-repair/scripts")
from pathlib import Path
import repair_worker as w
from repair_authority import approved_comments
from repair_publisher import PublisherToken

w.PUBLISHER_TOKEN = PublisherToken(json.loads(Path("/etc/barn-repair/github-app.json").read_text()))
number = int(sys.argv[1])
item = w.api(f"repos/{w.BARN}/issues/{number}")
report = {"item": item, "comments": list(approved_comments(w.api, number))}
result, patch, head = w.proposal(Path("/opt/barn-repair"), "repair", number, report,
                                 "barn-codex", "/usr/local/libexec/barn-codex/codex")
print(number, result["outcome"], flush=True)
```

Run it with the worker stopped (the worker holds no lock on proposal, but
both use the same Codex account and rate limit), one issue at a time:
`python3 /root/ab_repair_prompt.py 1154` and so on, through the same
`unshare` mount setup run_repair_worker.sh does (the bind mounts for moo and
uv), or by temporarily pointing run_repair_worker.sh's final exec at the
driver. Record each outcome; `policy-block` is a block. Confirm with the new
rollout's `codex_error_info` in /var/lib/barn-codex/.codex/sessions.

Pass bar: base rate 45/57 = 79%. Keep the reword if 4 or fewer of 10 block
(probability 0.008 under the base rate; 5 of 10 is 0.040, 6 of 10 is 0.140).
These 10 were selected for having blocked, so a control arm (the same 10 on
the old prompt, by checking out the previous repair.md in a second
directory and passing it as `root`) separates the reword from regression to
the mean; it doubles the Codex usage.

## Surprises

- Nearly every previously blocked issue is already closed, so the plan's
  `--number` A/B cannot run as written.
- The planned context line contained "not security work"; replaced (see table).

## Next step

Lead: push, PR, merge, redeploy (memory repair-worker-deploy), then the A/B
above. UNVERIFIED: the driver has not been run; that `approved_comments`
and `proposal` behave identically outside `process()`; whether
`features.cli_daybreak` changes anything for this account.
