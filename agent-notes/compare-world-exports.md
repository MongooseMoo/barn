# Compare two worlds as the game itself exports them

Plan: "I bet we can use $porting_utils to make the prospect less scary. think specifically about upgrading the fuzz job with comparing two worlds as dumped from their in-world representations from the in-moo tooling?" and "Make it so!"

## Goal

Toast on a save, Barn on the same save, and Toast on Barn's save each export
their world through `$porting_utils:export()`, and all three must match.

- [x] The comparison tool passes its tests | `python -m unittest test_compare_world_exports` | Done when: OK
- [x] One command runs the three exports and the comparison | `python scripts/compare_world_exports.py` | Done when: it reports the live save's three worlds equal | Evidence: exit 0 on the pinned save, 3,150,254 records walked, both export pairs equal (164,848 and 165,032 records)
- [ ] The fuzz job runs it on generated worlds | `python scripts/toast_reads_barn_db.py worlds` | Done when: a cycle compares exports
- [x] CI runs it on the pinned Mongoose save | `gh pr checks --watch` | Done when: the check is green and prints only counts | Evidence: green, 3,150,254 records, both export pairs equal, only counts printed
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

`scripts/compare_world_exports.py` compares two export files. On a real save
(165,057 records, 819 MB each) it takes about 20 seconds.

## Decisions and why

- Records are compared as bytes. The one allowed difference is the numbering of
  WAIFs or anonymous objects of equal content that are keys of one map, which a
  server orders by memory address. The tool pairs the numbers, follows the
  pairs through the definitions, requires them to be one to one, and holds
  every record that mentions one to the pairing.
- Only counts are printed unless `--details` is given: an export of a live game
  holds players' data and this repository's logs are public.
- Barn must be built with `-tags aspell`; without it, calls to spellcheck() are
  rewritten to call_function() on load and the verbs differ.

- The census and Toast check waited for the workstation alone, though every host
  in PR_CHECKPOINT_RUNNER_LABELS holds the pinned dump. They use that pool now,
  and the three checks share `scripts/copy-pinned-fixture.sh`.

## Surprises

- Barn's export slowed as it went. A CPU profile gave 71% to measuring call
  arguments (`vm.checkArgList` to `StoreTxn.measureQuotaValue`) and 15% to
  `beginIrreversible` at file writes. Both walked the exporter's one map of all
  numbered WAIFs, again after every addition. Toast remembers a value's size
  until it changes; Barn remembers it only within a transaction, so a task that
  passes a large WAIF-holding value to a call walks it once per task. Measure
  that under live load in the rehearsal.
- The exporter now numbers values in tables of 1000 (`known_number`,
  `add_number`) and writes 200 records at a time (`flush_lines`).

- With the new exporter Barn finishes: 399 s against Toast's 208 s, and all
  111,676 objects, WAIFs and anonymous objects match. `barn eval` loads no
  tasks, so tasks are compared between Toast on the input and Toast on Barn's
  file.
- Barn's export peaked at 12 GB; the CI machines have 11 GB. `GOMEMLIMIT` is
  set for it (6 GiB being measured); a plain load works within 2 GiB.

## Design

`scripts/toast_reads_barn_db.py --exporter DB` adds the exports to the
existing check, for `database` and `worlds`. Generated worlds get the exporter
installed in both engines after the walk: its verbs are read out of DB, only
those `:export` reaches, and only three property values. The installing inputs
are removed from `--out` afterwards, because the fuzz job uploads that folder.

## Next step

Try it on the generated worlds and the real save. Then: re-pin the fixture in
goodput-series.yml to a save that holds the exporter, pass `--exporter` in
fuzz.yml and toast-reads-mongoose-checkpoint.yml, put the pinned save on the
fuzz guest (scripts/distribute_fixture.py GUESTS), push, open the PR.
