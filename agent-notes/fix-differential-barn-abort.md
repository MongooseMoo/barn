# fix/differential-barn-abort

## Goal

The Toast differential (scripts/fuzz_differential.py) counts a probe both
engines abort as "aborted on both", including Barn's real tick/seconds abort
line, so those probes stop making every run inconclusive. Programs Toast
crashes on stay out of the public job log until the upstream Toast fix lands.

## State

- ABORTED only knew Toast's "=> *Aborted*". Barn prints "Error: E_MAXREC" for
  its tick or seconds abort (internal/dbtool/dbtool.go resultLine; vm/vm.go
  tickLimitResult and secondsLimitResult return out of the VM loop past every
  except clause). Fuzz run 48941805156's barn_raw.txt: 4834 "Error: E_MAXREC",
  no "=> *Aborted*". So 2122 Toast-aborted and 707 Toast-crashed probes were
  "unknown" and the run was inconclusive. The unit tests fed Barn a fake
  "=> *Aborted*".
- Fixed: BARN_ABORTED = ABORTED + ("Error: E_MAXREC",), used for the Barn record.
  Tests now use the real Barn line.
- The report printed to stdout (tee'd to the public job log and campaign.log)
  withholds the program and choice bytes of rows Toast crashed on; report.md
  and results.json (artifact) keep them. A placeholder keeps the ```moo block,
  so scripts/fuzz_report.py still files a Barn recovered panic on such a row
  as its own divergence class, without the program.

- A row where Toast panicked (CRASHED, exit 134 with "*** PANIC:") and Barn
  has a result is kind "toast crashed": its own report section, a summary
  count (toast_crashed_pairs and a "- Toast crashed with a Barn result" line),
  neither compared nor inconclusive. The known Toast crashes are upstream bugs
  reported privately and must not keep the differential red. Toast TIMED_OUT
  and KILLED rows with a Barn result stay "aborted on toast" (inconclusive). A
  Barn recovered panic on a crashed row is still a divergence.
- corpus1 retained representatives + `return 1 + 2;`: exit 0, success,
  {"aborted on both": 13, "match": 1, "toast crashed": 6}. corpus1 alone is
  still inconclusive only because it has zero completed comparisons.

## Decisions and why

- Only "Error: E_MAXREC" counts as a Barn abort. Every other E_MAXREC (frame
  depth vm/vm.go MaxStackDepth, engine/call_verb.go, pcre, raise()) goes
  through the normal error path and is caught by the probe's
  `except e (ANY)`, printing a "raised" record. Toast prints "=> *Aborted*"
  for both an uncaught error and a tick abort (server.cc emergency_mode,
  OUTCOME_ABORTED), so there is no Toast distinction to preserve. Any other
  top-level Barn "Error: E_X" stays "unknown": an error escaping except ANY
  would be a Barn defect.
- Choice bytes are withheld too: cmd/moo-fuzz-source renders the program from
  them.

## Surprises

- On Windows, `python -m unittest discover -s scripts` fails in
  test_bench_players, test_cross_engine_checkpoint, test_jepsen_checkpoint,
  test_mongoose_barn_process and test_mongoose_error_capture. None of them
  imports fuzz_differential or fuzz_report; not investigated here.

## Next step

Lead pushes and opens the PR. Upstream Toast fixes (decompile.cc END_CATCH,
MAPINSERT none key, #0 recycled verb call) are separate work.
